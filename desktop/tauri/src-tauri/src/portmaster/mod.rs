/// This module contains a custom tauri plugin that handles all communication
/// with the angular app loaded from the portmaster api.
///
/// Using a custom-plugin for this has the advantage that all code that has
/// access to a tauri::Window or a tauri::AppHandle can get access to the
/// portmaster plugin using the Runtime/Manager extension by just calling
/// window.portmaster() or app_handle.portmaster().
///
/// Any portmaster related features (like changing a portmaster setting) should
/// live in this module.
///
/// Code that handles windows should NOT live here but should rather be placed
/// in the crate root.
// The commands module contains tauri commands that are available to Javascript
// using the invoke() and our custom invokeAsync() command.
pub mod commands;

// The websocket module spawns an async function on tauri's runtime that manages
// a persistent connection to the Portmaster websocket API and updates the tauri Portmaster
// Plugin instance.
pub mod websocket;

// The notification module manages system notifications from portmaster.
pub mod notifications;

use crate::portapi::{
    client::PortAPI, message::Payload, models::config::BooleanValue, types::Request,
};
use std::{
    collections::HashMap,
    sync::atomic::{AtomicBool, Ordering},
};

use log::{debug, error};
use std::sync::Mutex;
use tauri::{AppHandle, Manager, Runtime};

pub(crate) const PORTMASTER_BASE_URL: &str = "http://127.0.0.1:817/api/v1/";

pub trait Handler {
    fn on_connect(&mut self, cli: PortAPI);
    fn on_disconnect(&mut self);
    fn name(&self) -> String;
}

pub struct PortmasterInterface<R: Runtime> {
    #[allow(dead_code)]
    app: AppHandle<R>,

    // state allows the angular application to store arbitrary values in the
    // tauri application memory using the get_state and set_state
    // tauri::commands.
    state: Mutex<HashMap<String, String>>,

    // an atomic boolean that indicates if we're currently connected to
    // portmaster or not.
    is_reachable: AtomicBool,

    // holds the portapi client if any.
    api: Mutex<Option<PortAPI>>,

    // a vector of handlers that should be invoked on connect and disconnect of
    // the portmaster API.
    handlers: Mutex<Vec<Box<dyn Handler + Send>>>,

    // whether or not the angular application should call window.show after it
    // finished bootstrapping.
    should_show_after_bootstrap: AtomicBool,

    // whether the angular application has bootstrapped since the main window
    // was last navigated. If not, it is navigated again on reconnect.
    dashboard_loaded: AtomicBool,

    // Marks that a UI process restart event was observed (e.g. on upgrade) 
    // and the UI process should relaunch after the next successful reconnect.
    pending_restart: AtomicBool,
}

impl<R: Runtime> PortmasterInterface<R> {
    /// Returns a state stored in the portmaster plugin.
    pub fn get_state(&self, key: String) -> Option<String> {
        let map = self.state.lock();

        if let Ok(map) = map {
            map.get(&key).cloned()
        } else {
            None
        }
    }

    /// Adds a new state to the portmaster plugin.
    pub fn set_state(&self, key: String, value: String) {
        let map = self.state.lock();

        if let Ok(mut map) = map {
            map.insert(key, value);
        }
    }

    /// Reports wheter or not we're currently connected to the Portmaster API.
    pub fn is_reachable(&self) -> bool {
        self.is_reachable.load(Ordering::Relaxed)
    }

    /// Registers a new connection handler that is called on connect
    /// and disconnect of the Portmaster websocket API.
    pub fn register_handler(&self, mut handler: impl Handler + Send + 'static) {
        if let Ok(mut handlers) = self.handlers.lock() {
            // Initialize the handler with the current connection state.
            if let Some(api) = self.get_api() {
                debug!("already connected to Portmaster API, calling on_connect()");

                handler.on_connect(api);
            } else {
                debug!("not yet connected to Portmaster API, calling on_disconnect()");

                handler.on_disconnect();
            }

            handlers.push(Box::new(handler));
            debug!("number of registered handlers: {}", handlers.len());
        }
    }

    /// Returns the current portapi client.
    pub fn get_api(&self) -> Option<PortAPI> {
        if let Ok(api) = self.api.lock() {
            (*api).clone()
        } else {
            None
        }
    }

    /// Whether or not the angular application should call window.show after it
    /// finished bootstrapping.
    pub fn set_show_after_bootstrap(&self, show: bool) {
        self.should_show_after_bootstrap
            .store(show, Ordering::Relaxed);
    }

    /// Returns whether or not the angular application should call window.show
    /// after it finished bootstrapping.
    pub fn get_show_after_bootstrap(&self) -> bool {
        self.should_show_after_bootstrap.load(Ordering::Relaxed)
    }

    pub fn set_dashboard_loaded(&self, loaded: bool) {
        self.dashboard_loaded.store(loaded, Ordering::Relaxed);
    }

    pub fn is_dashboard_loaded(&self) -> bool {
        self.dashboard_loaded.load(Ordering::Relaxed)
    }

    /// Enables or disables the SPN.
    pub fn set_spn_enabled(&self, enabled: bool) {
        if let Some(api) = self.get_api() {
            let body: Result<Payload, serde_json::Error> = BooleanValue {
                value: Some(enabled),
            }
            .try_into();

            if let Ok(payload) = body {
                tauri::async_runtime::spawn(async move {
                    _ = api
                        .request(Request::Update("config:spn/enable".to_string(), payload))
                        .await;
                });
            }
        }
    }

    /// Send Shutdown request to portmaster
    pub fn trigger_shutdown(&self) {
        tauri::async_runtime::spawn(async move {
            let client = reqwest::Client::new();
            match client
                .post(format!("{}core/shutdown", PORTMASTER_BASE_URL))
                .send()
                .await
            {
                Ok(v) => {
                    debug!("shutdown request sent {:?}", v);
                }
                Err(err) => {
                    error!("failed to send shutdown request {}", err);
                }
            }
        });
    }

    pub fn set_resume(&self) {
        tauri::async_runtime::spawn(async move {
            let client = reqwest::Client::new();
            match client
                .post(format!("{}control/resume", PORTMASTER_BASE_URL))
                .send()
                .await
            {
                Ok(v) => {
                    debug!("resume request sent {:?}", v);
                }
                Err(err) => {
                    error!("failed to send resume request {}", err);
                }
            }
        });
    }


    pub fn set_pause(&self, duration_seconds: u64, spn_only: bool) {
        tauri::async_runtime::spawn(async move {
            let client = reqwest::Client::new();
            match client
                .post(format!("{}control/pause", PORTMASTER_BASE_URL))
                .json(&serde_json::json!({
                "duration": duration_seconds,
                "onlySPN": spn_only
            }))
                .send()
                .await
            {
                Ok(v) => {
                    debug!("pause request sent {:?}", v);
                }
                Err(err) => {
                    error!("failed to send pause request {}", err);
                }
            }
        });
    }

    /// Marks that a UI process restart has been requested.
    pub fn mark_restart_ui_proc_requested(&self) {
        self.pending_restart.store(true, Ordering::Release);
    }

    /// Returns whether a UI process restart was requested and clears the flag.
    pub fn consume_restart_ui_proc_requested(&self) -> bool {
        self.pending_restart.swap(false, Ordering::AcqRel)
    }

    /// Internal method to call all on_connect handlers
    fn on_connect(&self, api: PortAPI) {
        debug!("connection to portmaster established, calling handlers");

        self.is_reachable.store(true, Ordering::Relaxed);

        // store the new api client.
        {
            let mut guard = self.api.lock().unwrap();
            *guard = Some(api.clone());
        }

        if let Ok(mut handlers) = self.handlers.lock() {
            debug!("executing handler.on_connect()");

            for handler in handlers.iter_mut() {
                debug!("calling registered handler: {}", handler.name());
                handler.on_connect(api.clone());
            }
        } else {
            error!("failed to lock handlers")
        }
    }

    /// Internal method to call all on_disconnect handlers
    fn on_disconnect(&self) {
        self.is_reachable.store(false, Ordering::Relaxed);

        // clear the current api client reference.
        {
            let mut guard = self.api.lock().unwrap();
            *guard = None;
        }

        if let Ok(mut handlers) = self.handlers.lock() {
            for handler in handlers.iter_mut() {
                handler.on_disconnect();
            }
        }
    }
}

pub trait PortmasterExt<R: Runtime> {
    fn portmaster(&self) -> &PortmasterInterface<R>;
}

impl<R: Runtime, T: Manager<R>> PortmasterExt<R> for T {
    fn portmaster(&self) -> &PortmasterInterface<R> {
        self.state::<PortmasterInterface<R>>().inner()
    }
}

pub fn setup(app: AppHandle) {
    let interface = PortmasterInterface {
        app: app.clone(),
        state: Mutex::new(HashMap::new()),
        is_reachable: AtomicBool::new(false),
        handlers: Mutex::new(Vec::new()),
        api: Mutex::new(None),
        should_show_after_bootstrap: AtomicBool::new(true),
        dashboard_loaded: AtomicBool::new(false),
        pending_restart: AtomicBool::new(false),
    };

    app.manage(interface);
}
