use serde::*;

fn deserialize_null_default<'de, D, T>(deserializer: D) -> Result<T, D::Error>
where
    T: Default + Deserialize<'de>,
    D: Deserializer<'de>,
{
    Ok(Option::deserialize(deserializer)?.unwrap_or_default())
}

#[derive(Serialize, Deserialize, Debug, PartialEq)]
pub struct Notification {
    #[serde(rename = "EventID", default)]
    pub event_id: String,

    #[serde(rename = "GUID", default)]
    pub guid: String,

    #[serde(rename = "Type")]
    pub notification_type: NotificationType,

    #[serde(rename = "Message", default)]
    pub message: String,

    #[serde(rename = "Title", default)]
    pub title: String,
    #[serde(rename = "Category", default)]
    pub category: String,

    #[serde(rename = "EventData", default)]
    pub data: serde_json::Value,

    #[serde(rename = "Expires", default)]
    pub expires: i64,

    #[serde(rename = "State", default)]
    pub state: String,

    #[serde(rename = "AvailableActions", default, deserialize_with = "deserialize_null_default")]
    pub actions: Vec<Action>,

    #[serde(rename = "SelectedActionID", default)]
    pub selected_action_id: String,

    #[serde(rename = "ShowOnSystem", default)]
    pub show_on_system: bool,
}

#[derive(Serialize, Deserialize, Debug, PartialEq)]
pub struct Action {
    #[serde(rename = "ID", default)]
    pub id: String,

    #[serde(rename = "Text", default)]
    pub text: String,

    #[serde(rename = "Type", default)]
    pub action_type: String,

    #[serde(rename = "Payload", default)]
    pub payload: serde_json::Value,

    #[serde(rename = "Visibility", default)]
    pub visibility: String, // "" - default, "detailed" - only show if the notification is expanded
}

#[derive(Serialize, Deserialize, Debug, PartialEq, Eq, Clone, Copy)]
pub struct NotificationType(i32);

#[allow(dead_code)]
pub const INFO: NotificationType = NotificationType(0);

#[allow(dead_code)]
pub const WARN: NotificationType = NotificationType(1);

#[allow(dead_code)]
pub const PROMPT: NotificationType = NotificationType(2);

#[allow(dead_code)]
pub const ERROR: NotificationType = NotificationType(3);

