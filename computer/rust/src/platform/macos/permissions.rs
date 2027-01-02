//! macOS TCC permission diagnostics, and what ends or interrupts the use of this desktop.
//!
//! Uses `macos_bridge.m` to sample `CGSessionCopyCurrentDictionary` (`CGSSessionScreenIsLocked`,
//! `kCGSessionOnConsoleKey`), `CGDisplayIsAsleep`, the frontmost `NSRunningApplication`,
//! `CGPreflightScreenCaptureAccess`, and the Accessibility permission for all applications. Each
//! sample reads the present state, so no missed notification can leave an old one.
//!
//! A lock screen, a prompt and Secure Input are ordinary content of the desktop, so they end
//! nothing.

use std::path::Path;

use crate::macos_permissions::{ControlAccess, MacosVersion};
use crate::platform::macos::bridge;

/// Why a session has no picture although this Mac gives one for its desktop otherwise.
pub const LOCK_SCREEN_WITHOUT_PICTURE: &str =
    "macOS gives no picture of its lock screen. LeapMux continues after it";

/// Snapshot of macOS session-authority signals sampled from CoreGraphics and Accessibility.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct SessionAuthoritySnapshot {
    /// The lock screen is ordinary content. This only explains a capture without a picture.
    pub screen_locked: bool,
    pub on_console: bool,
    /// Every connected display sleeps.
    pub display_asleep: bool,
    /// 0 without an active application.
    pub frontmost_pid: i32,
    pub frontmost_bundle_id: String,
    pub frontmost_app_name: String,
    pub screen_recording_granted: bool,
    /// For all applications. A permission for single ones does not count.
    pub accessibility_granted: bool,
    /// Also true when the user permitted only single applications.
    pub accessibility_granted_for_some: bool,
}

impl SessionAuthoritySnapshot {
    fn take(mut raw: bridge::LmxAuthorityInfo) -> Self {
        let snapshot = Self {
            screen_locked: raw.screen_locked,
            on_console: raw.on_console,
            display_asleep: raw.display_asleep,
            frontmost_pid: raw.frontmost_pid,
            frontmost_bundle_id: bridge::cstr_to_string(raw.frontmost_bundle_id),
            frontmost_app_name: bridge::cstr_to_string(raw.frontmost_app_name),
            screen_recording_granted: raw.screen_recording_granted,
            accessibility_granted: raw.accessibility_granted,
            accessibility_granted_for_some: raw.accessibility_granted_for_some,
        };
        // SAFETY: The bridge allocated the strings of `raw`, and they are freed once here.
        unsafe { bridge::lmx_free_authority_info(&raw mut raw) };
        snapshot
    }

    #[must_use]
    pub const fn control_access(&self) -> ControlAccess {
        match (
            self.accessibility_granted,
            self.accessibility_granted_for_some,
        ) {
            (true, _) => ControlAccess::AllApplications,
            (false, true) => ControlAccess::SingleApplications,
            (false, false) => ControlAccess::Nothing,
        }
    }
}

/// The path of the app bundle that holds `program`, or `program` itself without a bundle.
#[must_use]
pub fn app_bundle(program: &Path) -> &Path {
    let bundle = program.ancestors().nth(3); // <bundle>/Contents/MacOS/<program>
    bundle
        .filter(|path| path.extension().is_some_and(|extension| extension == "app"))
        .unwrap_or(program)
}

/// The version of this macOS.
#[must_use]
pub fn macos_version() -> MacosVersion {
    let (mut major, mut minor) = (0, 0);
    // SAFETY: The call only writes the two numbers.
    unsafe { bridge::lmx_macos_version(&raw mut major, &raw mut minor) };
    (major, minor)
}

/// Samples the live session-authority signals of this desktop.
#[must_use]
pub fn sample_live_authority() -> SessionAuthoritySnapshot {
    // SAFETY: `lmx_macos_query_authority` returns an owned `LmxAuthorityInfo`, which `take` frees.
    SessionAuthoritySnapshot::take(unsafe { bridge::lmx_macos_query_authority() })
}

/// Returns why no session can use this desktop any more, or `None`. Somebody must hand control back
/// after it.
#[must_use]
pub fn lost_authority(snapshot: &SessionAuthoritySnapshot) -> Option<&'static str> {
    (!snapshot.on_console).then_some(
        "Another user uses this Mac now, or nobody is signed in, so LeapMux paused. Sign in to this desktop, then hand control back",
    )
}

pub const DISPLAY_ASLEEP: &str = "The display of this Mac sleeps. It wakes when somebody takes control or sends an action, and LeapMux continues then";

/// Returns why macOS takes the picture or the input away for a time, or `None`. A session
/// continues by itself after it.
///
/// Without the Accessibility permission, macOS drops the input of LeapMux and turns off the event
/// tap that watches for the stop shortcut. A sleeping display has no picture.
#[must_use]
pub fn interruption(snapshot: &SessionAuthoritySnapshot) -> Option<&'static str> {
    if !snapshot.accessibility_granted {
        Some("LeapMux Computer Use lost the permission to control all applications. Grant it again in System Settings > Privacy & Security. LeapMux continues then")
    } else if snapshot.display_asleep {
        Some(DISPLAY_ASLEEP)
    } else {
        None
    }
}

/// macOS grants a permission to an application, so another process than `leapmux-computer-use`, such as
/// the Worker, cannot use the ones that the user granted.
#[must_use]
pub fn other_program_note(process_name: &str) -> Option<String> {
    (!process_name.contains("leapmux-computer-use")).then(|| {
        format!(
            "This program is {process_name:?}, and not leapmux-computer-use. macOS does not give it the permissions of LeapMux Computer Use"
        )
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    fn usable() -> SessionAuthoritySnapshot {
        SessionAuthoritySnapshot {
            on_console: true,
            screen_recording_granted: true,
            accessibility_granted: true,
            ..Default::default()
        }
    }

    #[test]
    fn only_the_end_of_the_login_ends_a_session() {
        assert_eq!(lost_authority(&usable()), None);
        let locked = SessionAuthoritySnapshot {
            screen_locked: true,
            frontmost_bundle_id: "com.apple.loginwindow".into(),
            ..usable()
        };
        let prompted = SessionAuthoritySnapshot {
            frontmost_bundle_id: "com.apple.SecurityAgent".into(),
            ..usable()
        };
        for ordinary in [locked, prompted] {
            assert_eq!(lost_authority(&ordinary), None, "{ordinary:?}");
            assert_eq!(interruption(&ordinary), None, "{ordinary:?}");
        }
        let other_user = SessionAuthoritySnapshot {
            on_console: false,
            ..usable()
        };
        assert!(lost_authority(&other_user)
            .unwrap()
            .contains("Another user"));
    }

    #[test]
    fn a_sleeping_display_and_a_lost_permission_interrupt_a_session() {
        assert_eq!(interruption(&usable()), None);
        for (accessibility_granted, display_asleep, text) in [
            (true, true, "sleeps"),
            (false, false, "lost the permission"),
            // The user must act for the permission, and the display can wake by itself.
            (false, true, "lost the permission"),
        ] {
            let snapshot = SessionAuthoritySnapshot {
                display_asleep,
                accessibility_granted,
                ..usable()
            };
            let message = interruption(&snapshot).unwrap();
            assert!(message.contains(text), "{message}");
            assert!(!message.contains("hand control back"), "{message}");
            assert_eq!(lost_authority(&snapshot), None);
        }
    }

    /// Reads a session dictionary of the window server: whether the session lost its authority, and
    /// whether the screen is locked. `None` stands for an absent key.
    fn session_state(dictionary: Option<(Option<bool>, Option<bool>)>) -> (bool, bool) {
        let (on_console, locked) = dictionary.unwrap_or_default();
        let value = |key: Option<bool>| key.map_or(-1, i32::from);
        // SAFETY: The hook reads only the dictionary that it builds from these arguments.
        let raw = unsafe {
            bridge::lmx_macos_test_session_dictionary(
                dictionary.is_some(),
                value(on_console),
                value(locked),
            )
        };
        let snapshot = SessionAuthoritySnapshot::take(raw);
        (lost_authority(&snapshot).is_some(), snapshot.screen_locked)
    }

    #[test]
    fn a_session_without_a_console_has_no_authority() {
        assert_eq!(session_state(None), (true, false));
        assert_eq!(session_state(Some((None, None))), (true, false));
        assert_eq!(session_state(Some((Some(false), None))), (true, false));
        assert_eq!(session_state(Some((Some(true), None))), (false, false));
        assert_eq!(
            session_state(Some((Some(true), Some(false)))),
            (false, false)
        );
        assert_eq!(session_state(Some((Some(true), Some(true)))), (false, true));
    }

    #[test]
    fn the_permission_is_asked_for_all_applications() {
        // SAFETY: The hook compares two constants.
        assert!(unsafe { bridge::lmx_macos_test_trust_options_are_the_ones_of_the_sdk() });
    }

    #[test]
    fn only_another_program_gets_a_note() {
        let note = other_program_note("leapmux").unwrap();
        assert!(note.contains("not leapmux-computer-use"), "{note}");
        assert_eq!(other_program_note("leapmux-computer-use"), None);
    }

    #[test]
    fn a_permission_for_single_applications_is_not_the_one_for_all() {
        for (granted, granted_for_some, access) in [
            (true, true, ControlAccess::AllApplications),
            (false, true, ControlAccess::SingleApplications),
            (false, false, ControlAccess::Nothing),
        ] {
            let snapshot = SessionAuthoritySnapshot {
                accessibility_granted: granted,
                accessibility_granted_for_some: granted_for_some,
                ..usable()
            };
            assert_eq!(snapshot.control_access(), access);
            assert_eq!(interruption(&snapshot).is_none(), granted);
        }
    }

    #[test]
    fn the_app_bundle_holds_the_program() {
        for bundle in [
            "/Applications/LeapMux Desktop.app/Contents/Helpers/LeapMux Computer Use.app",
            "/worker/LeapMux Computer Use.app",
        ] {
            let program = format!("{bundle}/Contents/MacOS/leapmux-computer-use");
            assert_eq!(app_bundle(Path::new(&program)), Path::new(bundle));
        }
        for alone in [
            "/work/target/debug/leapmux-computer-use",
            "leapmux-computer-use",
        ] {
            assert_eq!(app_bundle(Path::new(alone)), Path::new(alone));
        }
    }

    #[test]
    fn this_macos_has_a_version_that_leapmux_supports() {
        assert!(macos_version() >= (14, 0), "{:?}", macos_version());
    }
}
