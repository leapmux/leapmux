//! Whether the main window can show what is behind it.
//!
//! `tauri.conf.json` creates the window transparent on every operating system,
//! so a pixel that the page leaves unpainted shows the desktop. The page
//! decides which pixels those are (`frontend/src/lib/seeThroughWindow.ts`), and
//! this answer tells it whether to leave any.

use tauri::WebviewWindow;

/// macOS and Windows always composite their windows.
#[cfg(not(target_os = "linux"))]
pub(crate) fn supported(_window: &WebviewWindow) -> bool {
    true
}

/// An X11 session can run without a compositor. An unpainted pixel is then
/// black, and not see-through. Wayland always composites.
///
/// GTK permits the call on the main thread alone, where Tauri runs a command
/// that is not `async`.
#[cfg(target_os = "linux")]
pub(crate) fn supported(window: &WebviewWindow) -> bool {
    use gtk::prelude::*;

    window
        .gtk_window()
        .ok()
        .and_then(|window| GtkWindowExt::screen(&window))
        .is_some_and(|screen| screen.is_composited())
}
