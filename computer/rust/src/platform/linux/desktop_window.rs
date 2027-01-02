//! The windows of a controlled desktop, in the form that X11 and Sway share.

use crate::proto::leapmux::v1::{ComputerRect, ComputerWindow};

/// A window of the desktop. Each list of them holds the visible windows in front-to-back
/// order, and then the hidden ones.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct DesktopWindow {
    /// `bounds` is the complete area on the screen, with the title bar.
    pub info: ComputerWindow,
    /// The area of the application without the title bar. The accessibility positions of the
    /// application start at its origin.
    pub content: Option<ComputerRect>,
    /// The regions that limit where the window receives the pointer, each one as a list of areas.
    /// A point outside one of them, such as in the shadow that GTK draws around a window, reaches
    /// the window below. Without a region, the complete window receives the pointer.
    pub input_regions: Vec<Vec<ComputerRect>>,
    /// False for a window without pixels on the screen, such as a minimized one.
    pub visible: bool,
    /// False for a menu, a tooltip, or another window that no user selects.
    pub is_application: bool,
}

/// Returns the name of the program of a process. It identifies a window that gives no identity of
/// its own.
#[must_use]
pub fn process_name(pid: u32) -> Option<String> {
    let name = std::fs::read_to_string(format!("/proc/{pid}/comm")).ok()?;
    let name = name.trim();
    (!name.is_empty()).then(|| name.into())
}

/// Returns the windows that a user of the desktop can select, also the minimized ones.
pub fn applications(windows: &[DesktopWindow]) -> impl Iterator<Item = &DesktopWindow> {
    windows.iter().filter(|window| window.is_application)
}

/// Returns the visible application windows that `is_owner` accepts, the one with the focus first.
#[cfg(target_os = "linux")]
pub fn windows_of(
    windows: &[DesktopWindow],
    is_owner: impl Fn(&ComputerWindow) -> bool,
) -> Vec<&DesktopWindow> {
    let mut found: Vec<_> = applications(windows)
        .filter(|window| window.visible && is_owner(&window.info))
        .collect();
    found.sort_by_key(|window| !window.info.focused);
    found
}

/// Returns the visible application window that has the focus, or the topmost one when none has it.
/// An X11 desktop without a window manager gives the focus to no window.
#[must_use]
pub fn front_window(
    windows: &[DesktopWindow],
    is_candidate: impl Fn(&DesktopWindow) -> bool,
) -> Option<&DesktopWindow> {
    let candidates =
        || applications(windows).filter(|window| window.visible && is_candidate(window));
    candidates()
        .find(|window| window.info.focused)
        .or_else(|| candidates().next())
}

/// Reports whether a visible window receives the pointer at a point of the desktop space.
fn receives_pointer(window: &DesktopWindow, (x, y): (f64, f64)) -> bool {
    let holds = |area: &ComputerRect| {
        x >= area.x && x < area.x + area.width && y >= area.y && y < area.y + area.height
    };
    window.visible
        && window.info.bounds.as_ref().is_some_and(holds)
        && window
            .input_regions
            .iter()
            .all(|region| region.iter().any(holds))
}

/// Returns the topmost visible window at a point of the desktop space.
#[must_use]
pub fn topmost_at(windows: &[DesktopWindow], point: (f64, f64)) -> Option<&DesktopWindow> {
    windows
        .iter()
        .find(|window| receives_pointer(window, point))
}

/// Returns the topmost visible application window at a point of the desktop space.
#[must_use]
pub fn application_at(windows: &[DesktopWindow], point: (f64, f64)) -> Option<&DesktopWindow> {
    applications(windows).find(|window| receives_pointer(window, point))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn window(window_id: &str, x: f64, width: f64) -> DesktopWindow {
        DesktopWindow {
            info: ComputerWindow {
                window_id: window_id.into(),
                bounds: Some(ComputerRect {
                    x,
                    y: 0.0,
                    width,
                    height: 800.0,
                }),
                ..Default::default()
            },
            visible: true,
            is_application: window_id != "menu",
            ..Default::default()
        }
    }

    #[test]
    fn the_topmost_application_receives_an_accessibility_action() {
        let mut minimized = window("minimized", 0.0, 1280.0);
        minimized.visible = false;
        let windows = [
            window("menu", 0.0, 100.0),
            window("dialog", 50.0, 100.0),
            window("editor", 0.0, 1280.0),
            minimized,
        ];
        let id_at = |x| application_at(&windows, (x, 5.0)).map(|hit| hit.info.window_id.as_str());
        assert_eq!(id_at(60.0), Some("dialog"));
        assert_eq!(id_at(10.0), Some("editor"));
        assert_eq!(id_at(1280.0), None);
        let top = topmost_at(&windows, (60.0, 5.0)).unwrap();
        assert_eq!(top.info.window_id, "menu");
        assert_eq!(applications(&windows).count(), 3);
    }

    #[test]
    fn the_front_window_has_the_focus_or_is_the_topmost_one() {
        let mut windows = [
            window("menu", 0.0, 100.0),
            window("dialog", 50.0, 100.0),
            window("editor", 0.0, 1280.0),
        ];
        let front = |windows: &[DesktopWindow], is_candidate: fn(&DesktopWindow) -> bool| {
            front_window(windows, is_candidate).map(|window| window.info.window_id.clone())
        };
        assert_eq!(front(&windows, |_| true).as_deref(), Some("dialog"));
        windows[2].info.focused = true;
        assert_eq!(front(&windows, |_| true).as_deref(), Some("editor"));
        // The window with the focus is on another display.
        let is_dialog = |window: &DesktopWindow| window.info.window_id == "dialog";
        assert_eq!(front(&windows, is_dialog).as_deref(), Some("dialog"));
        windows[2].visible = false;
        assert_eq!(front(&windows, |_| true).as_deref(), Some("dialog"));
    }
}
