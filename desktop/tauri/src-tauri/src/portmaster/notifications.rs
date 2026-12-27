use crate::portapi::client::*;
use crate::portapi::message::*;
use crate::portapi::models::notification::*;
use crate::portapi::types::*;
use log::error;
use serde_json::json;
use tauri::async_runtime;

use std::collections::HashMap;
use std::time::Duration;
use tauri::AppHandle;
use tokio::sync::mpsc::Receiver;

const RESUBSCRIBE_DELAY: Duration = Duration::from_secs(1);

/// Tracks active `filter:prompt` records and their expiry timestamps so the
/// prompt WebView is only alive while at least one unexpired prompt is pending.
#[derive(Default)]
pub(crate) struct PromptTracker {
    pending: HashMap<String, i64>,
}

impl PromptTracker {
    pub(crate) fn is_active_prompt(n: &Notification) -> bool {
        n.notification_type == PROMPT
            && n.event_id.starts_with("filter:prompt")
            && (n.state == "active" || n.state.is_empty())
            && n.selected_action_id.is_empty()
    }

    pub(crate) fn apply(&mut self, key: &str, n: &Notification, now_secs: i64) {
        if Self::is_active_prompt(n) && (n.expires <= 0 || n.expires > now_secs) {
            self.pending.insert(key.to_string(), n.expires);
        } else {
            self.pending.remove(key);
        }
    }

    pub(crate) fn remove(&mut self, key: &str) {
        self.pending.remove(key);
    }

    pub(crate) fn prune_expired(&mut self, now_secs: i64) {
        self.pending
            .retain(|_, expires| *expires <= 0 || *expires > now_secs);
    }

    pub(crate) fn next_expiry(&self) -> Option<i64> {
        self.pending.values().copied().filter(|t| *t > 0).min()
    }

    pub(crate) fn next_delay(&self, now_millis: i64) -> Option<Duration> {
        let expiry_secs = self.next_expiry()?;
        // Add a small margin past the whole-second boundary so Utc::now().timestamp()
        // is guaranteed to be >= expiry_secs when the timer wakes up.
        let target_millis = expiry_secs.saturating_mul(1000).saturating_add(50);
        let wait_millis = target_millis.saturating_sub(now_millis).max(1) as u64;
        Some(Duration::from_millis(wait_millis))
    }

    pub(crate) fn is_empty(&self) -> bool {
        self.pending.is_empty()
    }
}

pub async fn notification_handler(
    cli: PortAPI,
    app: AppHandle,
    prompt_session: u64,
    notifications: bool,
    prompts: bool,
) {
    if !notifications && !prompts {
        return;
    }
    // The core reports an error and ends the subscription if we connect before
    // its notifications module has started.
    while !cli.is_closed() {
        match cli
            .request(Request::QuerySubscribe("query notifications:".into()))
            .await
        {
            Ok(rx) => {
                handle_subscription(rx, &cli, &app, prompt_session, notifications, prompts).await
            }
            Err(err) => error!("failed to subscribe to notifications: {}", err),
        }
        tokio::time::sleep(RESUBSCRIBE_DELAY).await;
    }
}

/// Handles notifications until the subscription ends.
async fn handle_subscription(
    mut rx: Receiver<Response>,
    cli: &PortAPI,
    app: &AppHandle,
    prompt_session: u64,
    notifications: bool,
    prompts: bool,
) {
    // Keep one window for the entire set, including records returned by the
    // initial query. An update can extend a prompt or answer it in another UI.
    let mut tracker = PromptTracker::default();
    loop {
        let was_empty = tracker.is_empty();
        let delay = tracker.next_delay(chrono::Utc::now().timestamp_millis());
        let mut sync_snapshot_empty = false;
        tokio::select! {
            _ = tokio::time::sleep(delay.unwrap_or_default()), if delay.is_some() => {}
            msg = rx.recv() => match msg {
                None => return,
                Some(Response::Done) => {
                    // Initial snapshot complete: if empty, ensure any stale
                    // prompt window from a prior connection is closed.
                    sync_snapshot_empty = prompts && tracker.is_empty();
                }
                Some(Response::Delete(key)) => {
                    tracker.remove(&key);
                }
                Some(Response::Ok(key, payload) | Response::New(key, payload) | Response::Update(key, payload)) => {
                    match payload.parse::<Notification>() {
                        Ok(n) => {
                            if prompts {
                                let now = chrono::Utc::now().timestamp();
                                tracker.apply(&key, &n, now);
                            }
                            if notifications && n.show_on_system && n.selected_action_id.is_empty() {
                                show_notification(cli, key, n).await;
                            }
                        }
                        Err(err) => error!("failed to parse notification: {}", err),
                    }
                }
                Some(Response::Error(err)) => {
                    error!("notification subscription failed: {}", err);
                    return;
                }
                _ => {}
            }
        }
        tracker.prune_expired(chrono::Utc::now().timestamp());
        if prompts && (was_empty != tracker.is_empty() || sync_snapshot_empty) {
            crate::window::request_prompt(app, prompt_session, !tracker.is_empty());
        }
    }
}

#[cfg(target_os = "linux")]
pub async fn show_notification(cli: &PortAPI, key: String, n: Notification) {
    let mut notif = notify_rust::Notification::new();
    notif.body(&n.message);
    notif.timeout(notify_rust::Timeout::Never); // TODO(ppacher): use n.expires to calculate the timeout.
    notif.summary(&n.title);
    notif.icon("portmaster");

    for action in n.actions {
        if !action.visibility.is_empty() {
            continue
        }
        notif.action(&action.id, &action.text);
    }

    {
        let cli_clone = cli.clone();
        // wait_for_action blocks until the notification is answered or closed.
        // Don't let unanswered notifications use up the async runtime's workers.
        std::thread::spawn(move || {
            let res = notif.show();
            // TODO(ppacher): keep a reference of open notifications and close them
            // if the user reacted inside the UI:
            match res {
                Ok(handle) => {
                    handle.wait_for_action(|action| {
                        match action {
                            "__closed" => {
                                // timeout
                            }

                            value => {
                                let value = value.to_string().clone();

                                async_runtime::spawn(async move {
                                    let _ = cli_clone
                                        .request(Request::Update(
                                            key,
                                            Payload::Json(
                                                json!({
                                                    "SelectedActionID": value
                                                })
                                                .to_string(),
                                            ),
                                        ))
                                        .await;
                                });
                            }
                        }
                    })
                }
                Err(err) => {
                    error!("failed to display notification: {}", err);
                }
            }
        });
    }
}

#[cfg(target_os = "windows")]
pub async fn show_notification(cli: &PortAPI, key: String, n: Notification) {
    use tauri_winrt_notification::{Duration, Sound, Toast};

    let mut toast = Toast::new("io.safing.portmaster")
        .title(&n.title)
        .text1(&n.message)
        .sound(Some(Sound::Default))
        .duration(Duration::Long);

    for action in n.actions {
        if !action.visibility.is_empty() {
            continue
        }
        toast = toast.add_button(&action.text, &action.id);
    }
    {
        let cli = cli.clone();
        toast = toast.on_activated(move |action| -> windows::core::Result<()> {
            if let Some(value) = action {
                let cli = cli.clone();
                let key = key.clone();
                async_runtime::spawn(async move {
                    let _ = cli
                        .request(Request::Update(
                            key,
                            Payload::Json(
                                json!({
                                    "SelectedActionID": value
                                })
                                .to_string(),
                            ),
                        ))
                        .await;
                });
            } else {               
                error!("Notification clicked but no action associated.");
                // TODO(vladimir): If Action is None, the user clicked on the notification. Focus on the UI.
            }
            Ok(())
        });
    }
    if let Err(err) = toast.show() {
        error!("unable to send notification: {}", err);
    }
    // TODO(vladimir): keep a reference of open notifications and close them
    // if the user reacted inside the UI:
}

#[cfg(test)]
mod tests {
    use super::*;

    fn sample_prompt(event_id: &str, state: &str, selected_action_id: &str, expires: i64) -> Notification {
        Notification {
            event_id: event_id.to_string(),
            guid: "guid-1".to_string(),
            notification_type: PROMPT,
            message: "App wants to connect".to_string(),
            title: "Connection Prompt".to_string(),
            category: "Privacy Filter".to_string(),
            data: serde_json::Value::Null,
            expires,
            state: state.to_string(),
            actions: vec![],
            selected_action_id: selected_action_id.to_string(),
            show_on_system: false,
        }
    }

    #[test]
    fn parses_notification_with_null_actions_and_missing_optional_fields() {
        let raw = r#"{"EventID":"test:info","Type":0,"AvailableActions":null,"EventData":null}"#;
        let parsed: Notification = serde_json::from_str(raw).expect("notification should parse");
        assert_eq!(parsed.event_id, "test:info");
        assert_eq!(parsed.notification_type, INFO);
        assert!(parsed.actions.is_empty());
        assert_eq!(parsed.expires, 0);
        assert!(parsed.selected_action_id.is_empty());
    }

    #[test]
    fn tracks_multiple_prompts_until_last_is_answered_or_deleted() {
        let mut tracker = PromptTracker::default();
        let p1 = sample_prompt("filter:prompt-alpha", "active", "", 2000);
        let p2 = sample_prompt("filter:prompt-beta", "", "", 2100);

        tracker.apply("notifications:all/filter:prompt-alpha", &p1, 1000);
        assert!(!tracker.is_empty());

        tracker.apply("notifications:all/filter:prompt-beta", &p2, 1000);
        assert!(!tracker.is_empty());

        // Answering alpha leaves beta pending.
        let p1_answered = sample_prompt("filter:prompt-alpha", "responded", "allow-ip", 2000);
        tracker.apply("notifications:all/filter:prompt-alpha", &p1_answered, 1001);
        assert!(!tracker.is_empty());

        // Deleting beta clears the tracker.
        tracker.remove("notifications:all/filter:prompt-beta");
        assert!(tracker.is_empty());
    }

    #[test]
    fn ignores_expired_on_arrival_and_prunes_on_deadline() {
        let mut tracker = PromptTracker::default();
        let expired = sample_prompt("filter:prompt-old", "active", "", 999);
        tracker.apply("notifications:all/filter:prompt-old", &expired, 1000);
        assert!(tracker.is_empty());

        let live = sample_prompt("filter:prompt-live", "active", "", 1010);
        tracker.apply("notifications:all/filter:prompt-live", &live, 1000);
        assert!(!tracker.is_empty());
        assert_eq!(tracker.next_expiry(), Some(1010));
        assert_eq!(tracker.next_delay(1_000_500), Some(Duration::from_millis(9550)));

        tracker.prune_expired(1009);
        assert!(!tracker.is_empty());

        tracker.prune_expired(1010);
        assert!(tracker.is_empty());
        assert_eq!(tracker.next_expiry(), None);
    }

    #[test]
    fn update_extending_expiry_and_zero_expiry_behave_correctly() {
        let mut tracker = PromptTracker::default();
        let initial = sample_prompt("filter:prompt-ext", "active", "", 1010);
        tracker.apply("notifications:all/filter:prompt-ext", &initial, 1000);

        let extended = sample_prompt("filter:prompt-ext", "active", "", 1060);
        tracker.apply("notifications:all/filter:prompt-ext", &extended, 1005);
        tracker.prune_expired(1020);
        assert!(!tracker.is_empty());

        let sticky = sample_prompt("filter:prompt-sticky", "active", "", 0);
        tracker.apply("notifications:all/filter:prompt-sticky", &sticky, 1020);
        tracker.prune_expired(9_999_999);
        assert!(!tracker.is_empty());
        assert_eq!(tracker.next_expiry(), None);

        tracker.remove("notifications:all/filter:prompt-sticky");
        assert!(tracker.is_empty());
    }

    #[test]
    fn ignores_non_prompt_and_other_prompt_prefixes() {
        let mut tracker = PromptTracker::default();
        let mut info = sample_prompt("filter:prompt-fake", "active", "", 2000);
        info.notification_type = INFO;
        tracker.apply("notifications:all/filter:prompt-fake", &info, 1000);
        assert!(tracker.is_empty());

        let other_prompt = sample_prompt("spn:prompt-something", "active", "", 2000);
        tracker.apply("notifications:all/spn:prompt-something", &other_prompt, 1000);
        assert!(tracker.is_empty());
    }
}
