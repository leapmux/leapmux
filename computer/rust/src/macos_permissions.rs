//! How a user gives LeapMux Computer Use its permissions in the System Settings of macOS.
//!
//! The name of the permission to control applications differs between the versions of macOS, and only
//! the companion knows the version and the answers of macOS. So the Worker, the app and the command
//! line show these texts, and have none of their own.

/// The version of macOS, such as `(27, 3)`.
pub type MacosVersion = (i32, i32);

/// The first version in which a user can permit the control of single applications.
const SINGLE_APPLICATIONS: MacosVersion = (27, 3);

/// What macOS permits LeapMux Computer Use to control.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ControlAccess {
    AllApplications,
    SingleApplications,
    Nothing,
}

/// The name of the permission to control applications in System Settings > Privacy & Security.
#[must_use]
pub const fn control_permission(version: MacosVersion) -> &'static str {
    match version {
        (..27, _) => "Accessibility",
        (27, ..3) => "Device Control and Data Access",
        _ => "System & App Protection Override",
    }
}

/// Give the path of the running bundle so the user can add it to an empty list.
fn add_help(app: &str) -> String {
    format!("If the list does not show it, click +, press ⇧⌘G, and enter {app}")
}

/// What the user must do until LeapMux Computer Use can control each application. Empty when it can.
#[must_use]
pub fn control_help(access: ControlAccess, version: MacosVersion, app: &str) -> String {
    let pane = format!(
        "System Settings > Privacy & Security > {}",
        control_permission(version)
    );
    match access {
        ControlAccess::AllApplications => String::new(),
        ControlAccess::SingleApplications => format!(
            "LeapMux Computer Use can control only the applications that you chose, and it needs all of them. In {pane}, select LeapMux Computer Use and click −. Then click +, choose LeapMux Computer Use again, and click Override System Protections"
        ),
        ControlAccess::Nothing if version >= SINGLE_APPLICATIONS => format!(
            "LeapMux Computer Use cannot control applications yet. In {pane}, click + and choose LeapMux Computer Use, not leapmux. Then click Override System Protections. Choose Apps is not enough, because LeapMux needs all applications"
        ),
        ControlAccess::Nothing => format!(
            "LeapMux Computer Use cannot control applications yet. In {pane}, turn on LeapMux Computer Use. {}",
            add_help(app)
        ),
    }
}

/// What the user must do until LeapMux Computer Use can record the screen. Empty when it can.
#[must_use]
pub fn screen_recording_help(is_granted: bool, app: &str) -> String {
    if is_granted {
        return String::new();
    }
    format!(
        "If the Screen Recording dialog appears, click Open System Settings. In Privacy & Security > Screen & System Audio Recording, turn on LeapMux Computer Use. Choose Quit & Reopen if macOS asks. {}",
        add_help(app)
    )
}

#[cfg(test)]
mod tests {
    use super::*;

    const APP: &str = "/Applications/Synthetic.app";

    #[test]
    fn the_permission_has_the_name_of_the_version() {
        for (version, name) in [
            ((14, 0), "Accessibility"),
            ((26, 9), "Accessibility"),
            ((27, 0), "Device Control and Data Access"),
            ((27, 2), "Device Control and Data Access"),
            ((27, 3), "System & App Protection Override"),
            ((28, 0), "System & App Protection Override"),
        ] {
            assert_eq!(control_permission(version), name, "{version:?}");
            for access in [ControlAccess::Nothing, ControlAccess::SingleApplications] {
                let help = control_help(access, version, APP);
                assert!(
                    help.contains(&format!("Privacy & Security > {name},")),
                    "{help}"
                );
            }
            assert_eq!(
                control_help(ControlAccess::AllApplications, version, APP),
                ""
            );
        }
    }

    #[test]
    fn the_help_gives_the_button_only_where_macos_has_it() {
        for (access, version, has_button) in [
            (ControlAccess::Nothing, (26, 0), false),
            (ControlAccess::Nothing, (27, 2), false),
            (ControlAccess::Nothing, (27, 3), true),
            (ControlAccess::SingleApplications, (27, 3), true),
        ] {
            let help = control_help(access, version, APP);
            assert_eq!(
                help.contains("Override System Protections"),
                has_button,
                "{help}"
            );
            // The menu of the newer versions shows LeapMux Computer Use.
            assert_eq!(help.ends_with(APP), !has_button, "{help}");
        }
        let single = control_help(ControlAccess::SingleApplications, (27, 3), APP);
        assert!(single.contains("only the applications that you chose"));
    }

    #[test]
    fn a_granted_permission_needs_no_help() {
        assert_eq!(screen_recording_help(true, APP), "");
        let help = screen_recording_help(false, APP);
        assert!(help.contains("Screen & System Audio Recording"), "{help}");
        assert!(help.contains("Open System Settings") && help.contains("Quit & Reopen"));
        assert!(help.ends_with(APP), "{help}");
    }
}
