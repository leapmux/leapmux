//! The windows and the applications of the desktop.

use super::bridge;
use crate::proto::leapmux::v1::{ComputerApp, ComputerRect, ComputerWindow};

/// `kCGNormalWindowLevel`: the ordinary windows of an application.
const NORMAL_LEVEL: i32 = 0;

/// A window that is on the screen. Each list of them is in front-to-back order.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct DesktopWindow {
    pub info: ComputerWindow,
    pub level: i32,
}

impl DesktopWindow {
    /// Reports whether the window is at the normal level, and no menu, panel or overlay.
    #[must_use]
    pub fn is_ordinary(&self) -> bool {
        self.level == NORMAL_LEVEL
    }
}

/// A running application.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct DesktopApp {
    pub info: ComputerApp,
    /// The application has a Dock icon. An agent or a helper has none.
    pub regular: bool,
}

/// Lists the windows on the screen at every level.
#[must_use]
pub fn list_windows(display_id: &str) -> Vec<DesktopWindow> {
    // SAFETY: `lmx_macos_list_windows` returns an owned `LmxWindowList` freed below.
    let mut raw = unsafe { bridge::lmx_macos_list_windows() };
    let items = if raw.items.is_null() {
        &[]
    } else {
        // SAFETY: `raw.items` points to `raw.count` initialized `LmxWindowInfo` items.
        unsafe { std::slice::from_raw_parts(raw.items, raw.count) }
    };
    let windows = items
        .iter()
        .map(|item| DesktopWindow {
            info: ComputerWindow {
                window_id: format!("win-{}", item.window_id),
                pid: item.pid,
                app_id: bridge::cstr_to_string(item.app_id),
                app_name: bridge::cstr_to_string(item.app_name),
                title: bridge::cstr_to_string(item.title),
                display_id: display_id.into(),
                bounds: Some(ComputerRect {
                    x: item.x,
                    y: item.y,
                    width: item.width,
                    height: item.height,
                }),
                focused: false,
                ..Default::default()
            },
            level: item.layer,
        })
        .collect();
    // SAFETY: `raw` was returned by `lmx_macos_list_windows` and is freed once here.
    unsafe { bridge::lmx_free_window_list(&raw mut raw) };
    windows
}

/// Lists the running applications, also those without a window.
#[must_use]
pub fn list_apps(keyboard_pid: i32) -> Vec<DesktopApp> {
    // SAFETY: `lmx_macos_list_apps` returns an owned `LmxAppList` freed below.
    let mut raw = unsafe { bridge::lmx_macos_list_apps(keyboard_pid) };
    let items = if raw.items.is_null() {
        &[]
    } else {
        // SAFETY: `raw.items` points to `raw.count` initialized `LmxAppInfo` items.
        unsafe { std::slice::from_raw_parts(raw.items, raw.count) }
    };
    let apps = items
        .iter()
        .map(|item| DesktopApp {
            info: ComputerApp {
                app_id: bridge::cstr_to_string(item.app_id),
                name: bridge::cstr_to_string(item.app_name),
                pid: item.pid,
                frontmost: false,
            },
            regular: item.regular,
        })
        .collect();
    // SAFETY: `raw` was returned by `lmx_macos_list_apps` and is freed once here.
    unsafe { bridge::lmx_free_app_list(&raw mut raw) };
    apps
}

/// Reports whether a window covers a point of the desktop space.
#[must_use]
pub fn covers(window: &ComputerWindow, (x, y): (f64, f64)) -> bool {
    window.bounds.is_some_and(|area| {
        x >= area.x && x < area.x + area.width && y >= area.y && y < area.y + area.height
    })
}

/// The windows that a user of the desktop can select.
pub fn application_windows(windows: &[DesktopWindow]) -> impl Iterator<Item = &ComputerWindow> {
    windows
        .iter()
        .filter(|window| window.is_ordinary())
        .map(|window| &window.info)
}

/// Reports whether the window of the control indicator is on the screen.
#[must_use]
pub fn shows_indicator(windows: &[DesktopWindow], companion_pid: i32) -> bool {
    windows
        .iter()
        .any(|window| window.info.pid == companion_pid)
}

/// Returns the focused window of the active application, to which the keyboard and the menu bar
/// belong. `front_app` stands for that application when it has no ordinary window.
#[must_use]
pub fn front_window(windows: &[DesktopWindow], front_app: ComputerWindow) -> ComputerWindow {
    windows
        .iter()
        .find(|window| window.info.focused)
        .map_or(front_app, |window| window.info.clone())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_window_match_uses_the_title_only_to_resolve_equal_rectangles() {
        let selected = |titles: &[&std::ffi::CStr]| {
            let names: Vec<_> = titles.iter().map(|title| title.as_ptr()).collect();
            // SAFETY: The strings and their array live through the call, which reads no windows.
            unsafe {
                bridge::lmx_macos_test_window_match(c"Form".as_ptr(), names.as_ptr(), names.len())
            }
        };
        assert_eq!(selected(&[]), -1);
        assert_eq!(selected(&[c"Other"]), 0);
        assert_eq!(selected(&[c"Other", c"Form - Chrome"]), 1);
        assert_eq!(selected(&[c"Form - Chrome", c"Form"]), 1);
        assert_eq!(selected(&[c"Form", c"Form"]), -1);
        assert_eq!(selected(&[c"Form - A", c"Form - B"]), -1);
        assert_eq!(selected(&[c"Other", c"Unrelated"]), -1);
        assert_eq!(selected(&[c"Formula", c"Other"]), -1);
        assert_eq!(selected(&[c"Formula", c"Form - Google Chrome"]), 1);
    }

    fn window(pid: i32, level: i32, focused: bool) -> DesktopWindow {
        DesktopWindow {
            info: ComputerWindow {
                pid,
                focused,
                ..Default::default()
            },
            level,
        }
    }

    #[test]
    fn an_active_application_without_a_window_still_owns_the_keyboard() {
        let finder = ComputerWindow {
            pid: 7,
            ..Default::default()
        };
        let front = |windows: &[DesktopWindow]| front_window(windows, finder.clone()).pid;
        assert_eq!(front(&[window(2, 20, false), window(1, 0, true)]), 1);
        assert_eq!(front(&[window(2, 20, false), window(1, 0, false)]), 7);
        assert_eq!(front(&[]), 7);
    }

    #[test]
    fn only_the_companion_shows_the_control_indicator() {
        const COMPANION: i32 = 9;
        assert!(shows_indicator(
            &[window(COMPANION, 1000, false), window(1, 0, true)],
            COMPANION
        ));
        assert!(!shows_indicator(&[window(1, 1000, true)], COMPANION));
        assert!(!shows_indicator(&[], COMPANION));
    }
}
