// Prevents additional console window on Windows in release, DO NOT REMOVE!!
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use std::time::Duration;

use tauri::{AppHandle, Emitter, Listener, Manager, RunEvent, WindowEvent};

// Library crates
mod portapi;
mod service;

#[cfg(target_os = "linux")]
mod xdg;

// Linux-only workarounds for WebKitGTK/NVIDIA/Wayland crashes.
// Kept in its own module so it can be adjusted or removed independently.
#[cfg(target_os = "linux")]
mod linux_graphics_workarounds;

// Windows-only: compile-time guard for the patched tao dependency (random UI
// crash fix, issues #2185 / #2255) and a debug-only stress test for it.
#[cfg(target_os = "windows")]
mod windows_tao_patch;

// App modules
mod cli;
mod config;
mod portmaster;
mod traymenu;
mod window;
mod commands;
mod relaunch;

use log::{debug, error, info};
use portmaster::PortmasterExt;
use tauri_plugin_log::RotationStrategy;
use traymenu::setup_tray_menu;
use window::create_debounced_window_state_saver;
use tauri_plugin_window_state::{AppHandleExt, StateFlags};

#[macro_use]
extern crate lazy_static;

const FALLBACK_TO_OLD_UI_EXIT_CODE: i32 = 77;

// Window state configuration: save all properties except visibility to avoid 
// interference with the "--background" command line argument
pub(crate) const WINDOW_STATE_FLAGS_TO_SAVE: StateFlags = StateFlags::from_bits_truncate(
    StateFlags::all().bits() & !StateFlags::VISIBLE.bits()
);
// Default timeout for debounced window state saving
const WINDOW_STATE_SAVE_TIMEOUT: Duration = Duration::from_secs(3);

struct WsHandler {
    handle: AppHandle,
    background: bool,

    is_first_connect: bool,
    notifications: bool,
    prompts: bool,
    task: Option<tauri::async_runtime::JoinHandle<()>>,
}

impl portmaster::Handler for WsHandler {
    fn name(&self) -> String {
        "main-handler".to_string()
    }

    fn on_connect(&mut self, cli: portapi::client::PortAPI) {
        info!("connection established");

        // If an restart-ui-process was observed before disconnect (e.g. on upgrade),
        // relaunch the UI process now that the core is reachable again.
        if self.handle.portmaster().consume_restart_ui_proc_requested() {
            info!("restart-ui-process pending, relaunching UI process");
            match relaunch::request_ui_relaunch() {
                Ok(()) => {
                    self.handle.exit(0);
                    return;
                }
                Err(err) => {
                    error!("failed to relaunch UI process after upgrade: {}", err);
                    error!("continuing with current UI process");
                }
            }
        }

        self.is_first_connect = false;

        // Serialize with tray clicks and second launches. Reconnecting must not
        // reopen a closed dashboard or reload one the user is working in.
        let handle = self.handle.clone();
        if let Err(err) = self.handle.run_on_main_thread(move || {
            if !handle.portmaster().is_reachable() {
                return;
            }
            // Load the dashboard if it was requested, or if the connection was lost
            // before it had loaded.
            let needs_loading = match handle.get_webview_window("main") {
                Some(_) => !handle.portmaster().is_dashboard_loaded(),
                None => handle.portmaster().get_show_after_bootstrap(),
            };
            if needs_loading {
                if let Err(err) = window::create_main_window(&handle) {
                    error!("failed to create main window: {}", err);
                    return;
                }
            }
            if let Err(err) = window::close_splash_window(&handle) {
                error!("failed to close splash window: {}", err);
            }
        }) {
            error!("failed to schedule dashboard: {}", err);
        }

        let prompt_session = window::begin_prompt_session(&self.handle);
        let handle = self.handle.clone();
        let (notifications, prompts) = (self.notifications, self.prompts);
        self.task = Some(tauri::async_runtime::spawn(async move {
            tokio::join!(
                traymenu::tray_handler(cli.clone(), handle.clone()),
                portmaster::notifications::notification_handler(
                    cli,
                    handle,
                    prompt_session,
                    notifications,
                    prompts,
                ),
            );
        }));
    }

    fn on_disconnect(&mut self) {
        if let Some(task) = self.task.take() {
            task.abort();
            window::end_prompt_session(&self.handle);
        }

        // if we're not running in background and this was the first connection attempt
        // then display the splash-screen.
        //
        // Once we had a successful connection the splash-screen will not be shown anymore
        // unless the user explicitly asks to open the dashboard offline.
        if !self.background && self.is_first_connect {
            let _ = window::create_splash_window(&self.handle.clone());
            self.is_first_connect = false
        }
    }
}

fn show_webview_not_installed_dialog() -> i32 {
    use rfd::MessageDialog;

    let result = MessageDialog::new()
        .set_title("Portmaster")
        .set_description("Webkit is not installed. Please install it and run portmaster again")
        .set_buttons(rfd::MessageButtons::OkCancelCustom(
            "Go to install page".to_owned(),
            "Use old UI".to_owned(),
        ))
        .show();
    println!("{:?}", result);
    if let rfd::MessageDialogResult::Custom(result) = result {
        if result.eq("Go to install page") {
            _ = open::that("https://wiki.safing.io/en/Portmaster/Install/Webview");
            std::thread::sleep(Duration::from_secs(2));
            return 0;
        }
    }

    FALLBACK_TO_OLD_UI_EXIT_CODE
}

fn main() {
    // Must run first: adjusts the process environment before any GTK/EGL/WebKit
    // initialisation and before any thread exists. The logger is not ready yet,
    // so the returned messages are logged from the setup hook below.
    #[cfg(target_os = "linux")]
    let graphics_workaround_messages = linux_graphics_workarounds::apply();

    relaunch::run_relaunch_helper_if_requested();

    if tauri::webview_version().is_err() {
        std::process::exit(show_webview_not_installed_dialog());
    }

    let cli_args = cli::parse(std::env::args());

    // TODO(vladimir): Support for other log targets?
    #[cfg(target_os = "linux")]
    let log_target = tauri_plugin_log::Target::new(tauri_plugin_log::TargetKind::Stdout);
    // let log_target = if let Some(data_dir) = cli_args.data {
    //     tauri_plugin_log::Target::new(tauri_plugin_log::TargetKind::Folder {
    //         path: Path::new(&format!("{}/logs/app2", data_dir)).into(),
    //         file_name: None,
    //     })
    // } else {
    // };

    // TODO(vladimir): Permission for logs/app2 folder are not guaranteed. Use the default location for now.
    #[cfg(target_os = "windows")]
    let log_target = if let Some(_) = cli_args.data {
        tauri_plugin_log::Target::new(tauri_plugin_log::TargetKind::LogDir { file_name: None })
    } else {
        tauri_plugin_log::Target::new(tauri_plugin_log::TargetKind::Stdout)
    };

    // Create a single HTTP client that:
    // - Pools and reuses connections for better performance
    // - Is exposed to UI through 'send_tauri_http_request()' command
    // - Such requests execute directly from the Tauri app binary, not from the WebView process
    let http_client = commands::tauri_http::create_http_client();

    let app = tauri::Builder::default()
        // make HTTP client accessible in commands ('send_tauri_http_request()')
        .manage(http_client) 
        .plugin(tauri_plugin_websocket::init())
        // Shell plugin for open_external support
        .plugin(tauri_plugin_shell::init())
        // Initialize Logging plugin.
        .plugin(
            tauri_plugin_log::Builder::default()
                .level(cli_args.log_level)
                .rotation_strategy(RotationStrategy::KeepAll)
                .clear_targets()
                .target(log_target)
                .build(),
        )
        // Clipboard support
        .plugin(tauri_plugin_clipboard_manager::init())
        // Dialog (Save/Open) support
        .plugin(tauri_plugin_dialog::init())
        // OS Version and Architecture support
        .plugin(tauri_plugin_os::init())
        // Initialize save windows state plugin.
        .plugin(tauri_plugin_window_state::Builder::default()
            // Don't save visibility state, so it will not interfere with "--background" command line argument 
            .with_state_flags(WINDOW_STATE_FLAGS_TO_SAVE) 
            // Don't save splash window state
            .with_denylist(&["splash", "prompt"])
            .build())
        // Single instance guard
        .plugin(tauri_plugin_single_instance::init(|app, argv, _cwd| {
            if !cli::parse(argv).background {
                window::request_open(app);
            }
        }))
        // Notification support
        .plugin(tauri_plugin_notification::init())
        .invoke_handler(tauri::generate_handler![
            portmaster::commands::get_app_info,
            portmaster::commands::get_service_manager_status,
            portmaster::commands::start_service,
            portmaster::commands::get_state,
            portmaster::commands::set_state,
            portmaster::commands::should_show,
            window::close_dashboard,
            commands::tauri_http::send_tauri_http_request,
            commands::open_dir::open_dir,
        ])
        // Setup the app an any listeners
        .setup(move |app| {
            #[cfg(target_os = "linux")]
            for msg in &graphics_workaround_messages {
                info!("{}", msg);
            }

            setup_tray_menu(app)?;

            // Debug builds only, enabled with --verify-tao-patch; no-op otherwise.
            #[cfg(target_os = "windows")]
            windows_tao_patch::maybe_start_handle_clone_stress_test(app.handle());

            portmaster::setup(app.handle().clone());
            // Handle cli flags:
            app.portmaster()
                .set_show_after_bootstrap(!cli_args.background);

            // prepare a custom portmaster plugin handler that will show the splash-screen
            // (if not in --background) and launch the tray-icon handler.
            let handler = WsHandler {
                handle: app.handle().clone(),
                background: cli_args.background,
                is_first_connect: true,
                notifications: cli_args.with_notifications,
                prompts: cli_args.with_prompts,
                task: None,
            };

            // Set flags and register exactly once before the first connection.
            app.manage(window::PromptWindow::default());
            app.portmaster().register_handler(handler);
            portmaster::websocket::start_websocket_thread(app.handle().clone());

            // Setup window state saving on move/resize events with debouncing
            let save_trigger = create_debounced_window_state_saver(app, 
                WINDOW_STATE_FLAGS_TO_SAVE, 
                WINDOW_STATE_SAVE_TIMEOUT);
            let tx_move = save_trigger.clone();
            let tx_resize = save_trigger;
            app.listen_any("tauri://move",   move |_event| { let _ = tx_move.try_send(()); });
            app.listen_any("tauri://resize", move |_event| { let _ = tx_resize.try_send(()); });

            Ok(())
        })
        .any_thread()
        .build(tauri::generate_context!())
        .expect("error while running tauri application");

    app.run(|handle, e| {
        match e {
            RunEvent::WindowEvent { label, event, .. } => {
                if label == "prompt" && matches!(event, WindowEvent::Destroyed) {
                    // A new request can arrive while close/destroy is still queued.
                    if !portmaster::websocket::is_shutting_down() {
                        window::defer(handle, window::sync_prompt);
                    }
                }
                if label != "main" {
                    return;
                }

                if matches!(event, WindowEvent::Destroyed) {
                    // An explicit open can arrive while destroy() is still queued.
                    if !portmaster::websocket::is_shutting_down()
                        && handle.portmaster().get_show_after_bootstrap()
                    {
                        window::request_open(handle);
                    }
                    return;
                }

                // Angular owns the close confirmation and calls close_dashboard
                // when confirmed. Destroy bypasses this close-request hook.
                if let WindowEvent::CloseRequested { api, .. } = event {
                    debug!(
                        "window (label={}) close request received, forwarding to user-interface.",
                        label
                    );

                    // Manually save the window state on close attempt. 
                    // This ensures the state is saved since we prevent the close event.
                    let _ = handle.save_window_state(WINDOW_STATE_FLAGS_TO_SAVE);

                    api.prevent_close();
                    if let Some(window) = handle.get_webview_window(label.as_str()) {
                        let result = window.emit("exit-requested", "");
                        if let Err(err) = result {
                            error!("failed to emit event: {}", err);
                        }
                    } else {
                        error!("window was None");
                    }
                }
            }
            // Tauri requests an implicit exit when the last window is destroyed.
            // Explicit exits from the tray, core shutdown, and upgrades have a code.
            RunEvent::ExitRequested { code: None, api, .. } => api.prevent_exit(),
            RunEvent::ExitRequested { code: Some(_), .. } => {
                debug!("Application exit requested, shutting down websocket");
                portmaster::websocket::shutdown_websocket();
            }
            _ => {}
        }
    });
}
