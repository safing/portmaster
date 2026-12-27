use log::{debug, error, warn};
use tauri::{
    image::Image, AppHandle, Listener, Manager, Result, Theme, UserAttentionType, WebviewUrl,
    WebviewWindow, WebviewWindowBuilder,
};
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use tauri_plugin_window_state::{AppHandleExt, StateFlags};

use crate::{portmaster::PortmasterExt, traymenu};

const LIGHT_PM_ICON: &[u8] = include_bytes!("../../../../assets/data/icons/pm_light_512.png");
const DARK_PM_ICON: &[u8] = include_bytes!("../../../../assets/data/icons/pm_dark_512.png");

// Windows only, see `do_before_any_window_create`.
#[cfg(target_os = "windows")]
const CUSTOM_ENVVAR_FOR_WEBVIEW_PROCESS: &str = "PORTMASTER_UI_WEBVIEW_PROCESS";

#[cfg(target_os = "windows")]
static UI_PROCESS_ENV_VAR_DEFINED_FLAG: AtomicBool = AtomicBool::new(false);

/// Either returns the existing "main" window or creates a new one.
///
/// The window is not automatically shown (i.e it starts hidden).
/// If a new main window is created (i.e. the tauri app was minimized to system-tray)
/// then the window will be automatically navigated to the Portmaster UI endpoint
/// if ::websocket::is_portapi_reachable returns true.
///
/// Either the existing or the newly created window is returned.
pub fn create_main_window(app: &AppHandle) -> Result<WebviewWindow> {
    let mut window = if let Some(window) = app.get_webview_window("main") {
        debug!("[tauri] main window already created");
        window
    } else {
        debug!("[tauri] creating main window");

        do_before_any_window_create(); // required operations before window creation
        let res = WebviewWindowBuilder::new(app, "main", WebviewUrl::App("index.html".into()))
            .title("Portmaster")
            .visible(false)
            .inner_size(1200.0, 700.0)
            .min_inner_size(800.0, 600.0)
            .zoom_hotkeys_enabled(true)
            .theme(Some(Theme::Dark))
            .on_page_load(|_window, _event| {
                debug!("[tauri] main window page loaded: {}", _event.url());
            })
            .on_navigation(|url| {
                debug!("[tauri] main window navigation event: {}", url);
                if url.as_str() == "about:blank" {
                    debug!("[tauri] blocking navigation to about:blank");
                    return false;
                }
                true
            })
            .build();

        do_after_window_created();
        match res {
            Ok(win) => {
                win.once("tauri://error", |event| {
                    error!("failed to open tauri window: {}", event.payload());
                });

                #[cfg(target_os = "linux")]
                {
                    // Workaround for KDE/Wayland environments on Linux:
                    // On KDE with Wayland, after hiding and showing the window,
                    // the title-bar buttons (close, minimize, maximize) may stop working.
                    // Toggling the resizable property appears to resolve this issue.
                    // Issue: https://github.com/safing/portmaster/issues/1909
                    // Additional info: https://github.com/tauri-apps/tauri/issues/6162#issuecomment-1423304398
                    let win_clone = win.clone();
                    win.on_window_event(move |event| {
                        if matches!(event, tauri::WindowEvent::Focused(true)) {
                            let _ = win_clone.set_resizable(false);
                            let _ = win_clone.set_resizable(true);
                        }
                    });
                }

                win
            }
            Err(err) => {
                error!("[tauri] failed to create main window: {}", err);

                return Err(err);
            }
        }
    };

    // If the window is not yet navigated to the Portmaster UI, do it now.
    may_navigate_to_ui(&mut window, false);
    set_window_icon(&window);

    #[cfg(debug_assertions)]
    if std::env::var("TAURI_SHOW_IMMEDIATELY").is_ok() {
        debug!("[tauri] TAURI_SHOW_IMMEDIATELY is set, opening window");

        if let Err(err) = window.show() {
            error!("[tauri] failed to show window: {}", err);
        }
    }

    Ok(window)
}

/// How long the prompt page may take to close itself before it is destroyed.
const PROMPT_CLOSE_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(2);

/// Desired visibility and session generation for the on-demand prompt window.
/// Serialized on the UI thread so callbacks from an older connection can never
/// open or close prompts belonging to a newer connection, and a prompt arriving
/// while close/destroy is still queued is recreated once Destroyed fires.
#[derive(Default)]
pub struct PromptWindow {
    generation: AtomicU64,
    wanted: AtomicBool,
    /// Counts created windows, so a close timeout only affects its own window.
    instance: AtomicU64,
}

impl PromptWindow {
    pub(crate) fn begin_session(&self) -> u64 {
        self.generation
            .fetch_add(1, Ordering::AcqRel)
            + 1
    }

    pub(crate) fn apply_request(&self, generation: u64, wanted: bool) -> bool {
        if self.generation.load(Ordering::Acquire) != generation {
            return false;
        }
        self.wanted
            .store(wanted, Ordering::Release);
        true
    }

    pub(crate) fn is_wanted(&self) -> bool {
        self.wanted.load(Ordering::Acquire)
    }
}

/// Starts a new connection session for prompt tracking and returns its generation ID.
///
/// Also closes a prompt window left over from the previous session: on a quick
/// reconnect, the close scheduled by the disconnect is already stale when it runs.
pub fn begin_prompt_session(app: &AppHandle) -> u64 {
    let generation = app.state::<PromptWindow>().begin_session();
    request_prompt(app, generation, false);
    generation
}

/// Ends the current prompt session (on disconnect) and schedules closing any open prompt window.
pub fn end_prompt_session(app: &AppHandle) {
    begin_prompt_session(app);
}

/// Serialize all window operations on the UI thread. A callback from a stale
/// connection generation must never supersede the active connection's state.
pub fn request_prompt(app: &AppHandle, generation: u64, wanted: bool) {
    let handle = app.clone();
    if let Err(err) = app.run_on_main_thread(move || {
        if !handle.state::<PromptWindow>().apply_request(generation, wanted) {
            return;
        }
        sync_prompt(&handle);
    }) {
        error!("failed to schedule prompt: {}", err);
    }
}

pub fn sync_prompt(app: &AppHandle) {
    let wanted = app.state::<PromptWindow>().is_wanted();
    let result = match (wanted, app.get_webview_window("prompt")) {
        (true, None) => create_prompt_window(app),
        (false, Some(win)) => {
            // Angular disconnects its API client, then destroys the window.
            // The user can't close this window, so don't depend on the page.
            // A closing page can't show new prompts, so finish even if one arrived:
            // the Destroyed event opens a new window for it.
            let handle = app.clone();
            let instance = app.state::<PromptWindow>().instance.load(Ordering::Acquire);
            tauri::async_runtime::spawn(async move {
                tokio::time::sleep(PROMPT_CLOSE_TIMEOUT).await;
                defer(&handle, move |app| {
                    if app.state::<PromptWindow>().instance.load(Ordering::Acquire) != instance {
                        return;
                    }
                    if let Some(win) = app.get_webview_window("prompt") {
                        warn!("prompt window did not close in time, destroying it");
                        let _ = win.destroy();
                    }
                });
            });
            win.close()
        }
        _ => return,
    };
    if let Err(err) = result {
        error!("failed to update prompt window: {}", err);
    }
}

fn create_prompt_window(app: &AppHandle) -> Result<()> {
    #[cfg(debug_assertions)]
    let url = {
        let mut url: url::Url = std::env::var("TAURI_PM_URL")
            .unwrap_or_else(|_| "http://127.0.0.1:4200".into())
            .parse().expect("invalid TAURI_PM_URL");
        url.set_path("/prompt");
        app.add_capability(include_str!("../capabilities/prompt.json")
            .replace("http://127.0.0.1:817", &url.origin().ascii_serialization()))?;
        url
    };
    #[cfg(not(debug_assertions))]
    let url = "http://127.0.0.1:817/ui/modules/portmaster/prompt".parse().unwrap();

    app.state::<PromptWindow>().instance.fetch_add(1, Ordering::AcqRel);
    do_before_any_window_create();
    let result = WebviewWindowBuilder::new(app, "prompt", WebviewUrl::External(url))
        .title("Portmaster Prompt")
        .always_on_top(true)
        .decorations(false)
        .minimizable(false)
        .maximizable(false)
        .resizable(false)
        .skip_taskbar(true)
        .closable(false)
        .center()
        .inner_size(600.0, 300.0)
        // On Windows, the shadow of an undecorated window adds a white frame.
        .shadow(false)
        .visible(false) // Angular shows the window once the profiles have loaded.
        .build();
    do_after_window_created();
    result.map(|_| ())
}

pub fn create_splash_window(app: &AppHandle) -> Result<WebviewWindow> {
    if let Some(window) = app.get_webview_window("splash") {
        let _ = window.show();
        Ok(window)
    } else {

        do_before_any_window_create(); // required operations before window creation
        let window = WebviewWindowBuilder::new(app, "splash", WebviewUrl::App("index.html".into()))
            .center()
            .closable(false)
            .focused(true)
            .resizable(false)
            .visible(true)
            .title("Portmaster")
            .inner_size(600.0, 250.0)
            .zoom_hotkeys_enabled(true)
            .build();
        do_after_window_created();
        let window = window?;
        set_window_icon(&window);

        let _ = window.request_user_attention(Some(UserAttentionType::Informational));

        Ok(window)
    }
}

pub fn close_splash_window(app: &AppHandle) -> Result<()> {
    if let Some(window) = app.get_webview_window("splash") {
        let _ = window.hide();
        return window.destroy();
    }
    Ok(())
}

#[tauri::command]
pub fn close_dashboard(window: WebviewWindow) -> Result<()> {
    if window.label() != "main" {
        return Err(tauri::Error::WindowNotFound);
    }
    window.portmaster().set_show_after_bootstrap(false);
    window.destroy()
}

pub fn set_window_icon(window: &WebviewWindow) {
    let _ = match traymenu::get_theme_mode() {
        dark_light::Mode::Light => window.set_icon(Image::from_bytes(DARK_PM_ICON).unwrap()),
        _ => window.set_icon(Image::from_bytes(LIGHT_PM_ICON).unwrap()),
    };
}

/// This function must be called before any window is created.
///
/// WINDOWS ONLY (no-op on other platforms):
///
/// Temporarily sets the environment variable `PORTMASTER_UI_WEBVIEW_PROCESS` to "true".
/// This ensures that any child process (i.e., the WebView process) spawned during window creation
/// will inherit this environment variable. This allows portmaster-core to detect that the process
/// is a child WebView of the main process (see `IsPortmasterUi` in `service/process/profile.go`).
///
/// IMPORTANT: After each window build attempt, you must call `do_after_window_created()` to remove
/// the environment variable from the main process environment.
/// This ensures that any subsequent child processes (such as those created by "open external" functionality)
/// will not inherit this environment variable, correctly indicating that they are not part of the
/// Portmaster UI WebView process.
///
/// Why Windows only: portmaster-core evaluates the variable only on Windows, and Windows is the
/// only platform where changing the process environment is thread-safe (other threads are already
/// running at this point).
pub fn do_before_any_window_create() {
    // Windows only, see the doc comment above.
    #[cfg(target_os = "windows")]
    {
        UI_PROCESS_ENV_VAR_DEFINED_FLAG.store(true, Ordering::SeqCst);
        std::env::set_var(CUSTOM_ENVVAR_FOR_WEBVIEW_PROCESS, "true");
    }
}

/// This function must be called after each window build attempt.
///
/// WINDOWS ONLY (no-op on other platforms), see `do_before_any_window_create`:
///
/// Removes the `PORTMASTER_UI_WEBVIEW_PROCESS` environment variable from the main process.
/// This ensures that only the child WebView process has the variable set, and the main process
/// does not retain it.
pub fn do_after_window_created() {
    // Windows only, see `do_before_any_window_create`.
    #[cfg(target_os = "windows")]
    {
        let flag_was_set = UI_PROCESS_ENV_VAR_DEFINED_FLAG.compare_exchange(
            true, false, Ordering::SeqCst, Ordering::SeqCst
        ).is_ok();

        if flag_was_set {
            std::env::remove_var(CUSTOM_ENVVAR_FOR_WEBVIEW_PROCESS);
        }
    }
}

/// WebView2 creation can deadlock inside synchronous Windows callbacks
/// (in particular the single-instance plugin's WM_COPYDATA handler).
/// Always queue a fresh event, even when invoked on the main thread.
pub fn defer(app: &AppHandle, f: impl FnOnce(&AppHandle) + Send + 'static) {
    let handle = app.clone();
    tauri::async_runtime::spawn(async move {
        let app = handle.clone();
        if let Err(err) = handle.run_on_main_thread(move || f(&app)) {
            error!("failed to schedule window operation: {}", err);
        }
    });
}

pub fn request_open(app: &AppHandle) {
    defer(app, |app| {
        if let Err(err) = open_window(app) {
            error!("failed to open dashboard: {}", err);
        }
    });
}

/// Remember an explicit open even when the core is still starting.
pub fn open_window(app: &AppHandle) -> Result<WebviewWindow> {
    app.portmaster().set_show_after_bootstrap(true);
    if let Some(win) = app.get_webview_window("main") {
        if win.is_minimized()? {
            win.unminimize()?;
        }
        win.show()?;
        win.set_focus()?;
        set_window_icon(&win);
        Ok(win)
    } else if app.portmaster().is_reachable() {
        create_main_window(app)
    } else {
        create_splash_window(app)
    }
}

/// If the Portmaster Websocket database API is reachable the window will be navigated
/// to the HTTP endpoint of Portmaster to load the UI from there.
///
/// Note that only happens if the window URL does not already point to the PM API.
///
/// In #[cfg(debug_assertions)] the TAURI_PM_URL environment variable will be used
/// if set.
/// Otherwise or in release builds, it will be navigated to http://127.0.0.1:817.
pub fn may_navigate_to_ui(win: &mut WebviewWindow, force: bool) {
    win.app_handle().portmaster().set_dashboard_loaded(false);

    if !win.app_handle().portmaster().is_reachable() && !force {
        error!("[tauri] portmaster API is not reachable, not navigating");

        return;
    }
    if force || win.label().eq("main") {
        #[cfg(debug_assertions)]
        if let Ok(target_url) = std::env::var("TAURI_PM_URL") {
            debug!("[tauri] navigating to {}", target_url);

            _ = win.navigate(target_url.parse().unwrap());

            return;
        }

        #[cfg(debug_assertions)]
        {
            // Only for dev build
            // Allow connection to http://localhost:4200
            let capabilities = include_str!("../capabilities/default.json")
                .replace("http://127.0.0.1:817", "http://127.0.0.1:4200");
            let _ = win.add_capability(capabilities);
            debug!("[tauri] navigating to http://127.0.0.1:4200");
            _ = win.navigate("http://127.0.0.1:4200".parse().unwrap());
        }

        #[cfg(not(debug_assertions))]
        {
            _ = win.navigate("http://127.0.0.1:817".parse().unwrap());
        }
    } else {
        error!(
            "not navigating to user interface: current url: {}",
            win.url().unwrap().as_str()
        );
    }
}

/// Creates a debounced window state saver that waits for a quiet period before saving.
///
/// Returns a sender that can be used to trigger save events. Multiple rapid events
/// will be debounced - only saving after the specified timeout with no new events.
///
/// # Example
/// ```rust
/// let save_trigger = create_debounced_window_state_saver(app, state_flags, Duration::from_secs(5));
/// let _ = save_trigger.try_send(()); // Trigger a save (will be debounced)
/// ```
pub fn create_debounced_window_state_saver(
    app: &tauri::App, 
    state_flags: StateFlags,
    debounce_timeout: std::time::Duration,
) -> tokio::sync::mpsc::Sender<()> {
    
    let app_handle = app.handle().clone();
    let (tx, mut rx) = tokio::sync::mpsc::channel::<()>(10);
    
    // Spawn debouncer task - saves state after the specified timeout following the last event
    tauri::async_runtime::spawn(async move {
        loop {
            if rx.recv().await.is_none() {
                break; // Channel closed
            }

            loop {
                match tokio::time::timeout(debounce_timeout, rx.recv()).await {
                    Ok(Some(_)) => {                        
                        continue; // Received another event within timeout period, restart the timer
                    }
                    Ok(None) => {                        
                        return; // Channel closed
                    }
                    Err(_) => {
                        // Timeout: specified duration passed without new events, save state
                        if let Err(e) = app_handle.save_window_state(state_flags) {
                            debug!("Failed to save window state: {}", e);
                        } 
                        break; // Exit inner loop and wait for next event
                    }
                }
            }
        }
    });

    tx
}

#[cfg(test)]
mod tests {
    use super::PromptWindow;

    #[test]
    fn prompt_window_ignores_stale_generation_requests() {
        let state = PromptWindow::default();
        let gen1 = state.begin_session();
        assert!(state.apply_request(gen1, true));
        assert!(state.is_wanted());

        // Disconnect starts a new session generation; stale callbacks from gen1 must not apply.
        let gen2 = state.begin_session();
        assert!(state.apply_request(gen2, false));
        assert!(!state.is_wanted());

        // Late open or close from gen1 is rejected.
        assert!(!state.apply_request(gen1, true));
        assert!(!state.is_wanted());

        // Reconnect starts gen3; late disconnect cleanup from gen2 cannot close gen3's prompt.
        let gen3 = state.begin_session();
        assert!(state.apply_request(gen3, true));
        assert!(state.is_wanted());
        assert!(!state.apply_request(gen2, false));
        assert!(state.is_wanted());
    }
}
