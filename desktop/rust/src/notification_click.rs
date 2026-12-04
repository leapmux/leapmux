//! A click on a desktop notification brings the main window forward.
//!
//! The notification plugin reports a click on a notification itself as the
//! action `tap`, to each handler that `Notification::on_action` registers and
//! to each `onAction` listener of a webview. The webview's listener opens the
//! tab that the notification is about. This handler brings the window forward,
//! which a webview cannot do the same way for a hidden or minimized window:
//! `tray::show_main_window` holds the order and the Linux workaround that
//! this needs.
//!
//! The plugin reports nothing for a notification that it showed while no
//! handler and no listener existed, so `install` runs in `setup`, before the
//! webview loads. While a handler exists, the plugin keeps a thread for each
//! shown notification on macOS and Windows, which waits for the click. On
//! macOS the thread ends when the user clicks, closes, or clears the
//! notification.
//!
//! What reaches this handler differs by platform, as the plugin documents it:
//!
//! - macOS: a click, until the user closes or clears the notification.
//! - Windows: a click while the toast is on screen, and none after it moved to
//!   the Action Center.
//! - Linux: a click, when the notification server supports the `default`
//!   action of the Desktop Notifications Specification.

use tauri::AppHandle;
use tauri_plugin_notification::{ActionPerformed, NotificationExt};

/// The action with which the plugin reports a click on the notification
/// itself, as opposed to a click on one of its action buttons.
const CLICK_ACTION: &str = "tap";

/// Whether `performed` is a click on a notification itself.
fn is_click(performed: &ActionPerformed) -> bool {
    performed.action_id() == CLICK_ACTION
}

/// Bring the main window forward on each click on a notification of this app.
pub(crate) fn install(app: &AppHandle) -> Result<(), String> {
    let handle = app.clone();
    app.notification()
        .on_action(move |performed| {
            if is_click(performed) {
                crate::tray::show_main_window(&handle);
            }
        })
        .map_err(|err| format!("listen for clicks on notifications: {err}"))
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    /// The payload in the form that the plugin dispatches on desktop: the
    /// action, no input, and the notification as it was shown.
    fn performed(action_id: &str) -> ActionPerformed {
        serde_json::from_value(json!({
            "actionId": action_id,
            "inputValue": null,
            "notification": { "id": 7, "title": "Build failed", "extra": {} },
        }))
        .expect("the plugin's action payload deserializes")
    }

    #[test]
    fn a_click_on_the_notification_itself_is_a_click() {
        assert!(is_click(&performed("tap")));
    }

    #[test]
    fn a_click_on_an_action_button_is_not() {
        assert!(!is_click(&performed("reply")));
        assert!(!is_click(&performed("dismiss")));
        assert!(!is_click(&performed("")));
    }
}
