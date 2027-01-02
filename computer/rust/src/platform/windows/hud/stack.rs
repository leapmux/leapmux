//! Windows can place another topmost window, including the taskbar, above the indicator.
//! Observe changes on the window thread. The backend handles a burst of events once, using
//! the current state so that an event queued before a handback cannot show a hidden indicator.

use std::io::{self, Write};
use std::sync::atomic::{AtomicU8, Ordering};
use std::sync::Arc;
use windows::Win32::Foundation::HWND;
use windows::Win32::UI::Accessibility::{SetWinEventHook, UnhookWinEvent, HWINEVENTHOOK};
use windows_sys::Win32::UI::WindowsAndMessaging::{
    EVENT_OBJECT_DESTROY, EVENT_OBJECT_HIDE, EVENT_OBJECT_LOCATIONCHANGE, EVENT_OBJECT_REORDER,
    EVENT_SYSTEM_FOREGROUND, EVENT_SYSTEM_MENUPOPUPEND, OBJID_WINDOW, WINEVENT_OUTOFCONTEXT,
    WINEVENT_SKIPOWNPROCESS,
};

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum Update {
    /// New content or recovery after a failed update needs a new bitmap.
    Redraw,
    /// An animation can move a window many times without changing the stack.
    Layout,
    /// A change of stacking order also requires a layout check.
    Stack,
}

#[derive(Default)]
pub(super) struct Changes(AtomicU8);

impl Changes {
    fn layout(&self) {
        self.0.fetch_or(1, Ordering::Relaxed);
    }

    fn stack(&self) {
        self.0.fetch_or(2, Ordering::Relaxed);
    }

    pub(super) fn take(&self) -> Option<Update> {
        match self.0.swap(0, Ordering::Relaxed) {
            0 => None,
            1 => Some(Update::Layout),
            _ => Some(Update::Stack),
        }
    }
}

thread_local! {
    // Out-of-context WinEvents run on the thread that installed the hook.
    static CHANGED: Arc<Changes> = Arc::default();
}

/// The shell broadcasts settings changes when it changes the work area. The monitor
/// and its DPI can change at the same time.
pub(super) unsafe extern "system" fn window_proc(
    hwnd: windows_sys::Win32::Foundation::HWND,
    message: u32,
    wparam: usize,
    lparam: isize,
) -> isize {
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        DefWindowProcW, WM_DISPLAYCHANGE, WM_DPICHANGED, WM_SETTINGCHANGE,
    };
    if matches!(message, WM_SETTINGCHANGE | WM_DPICHANGED | WM_DISPLAYCHANGE) {
        CHANGED.with(|pending| pending.layout());
    }
    // SAFETY: Windows supplied these arguments to the window procedure.
    unsafe { DefWindowProcW(hwnd, message, wparam, lparam) }
}

unsafe extern "system" fn changed(
    _: HWINEVENTHOOK,
    event: u32,
    hwnd: HWND,
    object: i32,
    _: i32,
    _: u32,
    _: u32,
) {
    // A transition to fullscreen need not change the foreground window. Ignore
    // movement of child controls, such as the caret of a text editor.
    if event == EVENT_OBJECT_LOCATIONCHANGE {
        use windows_sys::Win32::UI::WindowsAndMessaging::GetForegroundWindow;
        // SAFETY: Windows supplies the handle. No reference to the window is retained.
        let foreground = unsafe { GetForegroundWindow() };
        if object == OBJID_WINDOW && !foreground.is_null() && hwnd.0 == foreground {
            CHANGED.with(|pending| pending.layout());
        }
        return;
    }
    if event == EVENT_OBJECT_REORDER || event <= EVENT_SYSTEM_MENUPOPUPEND || object == OBJID_WINDOW
    {
        CHANGED.with(|pending| pending.stack());
    }
}

pub(super) struct Hooks(Vec<HWINEVENTHOOK>);

impl Hooks {
    pub(super) fn install() -> (Self, Arc<Changes>) {
        let mut hooks = Vec::new();
        for (first, last, flags) in [
            (
                EVENT_SYSTEM_FOREGROUND,
                EVENT_SYSTEM_MENUPOPUPEND,
                WINEVENT_OUTOFCONTEXT,
            ),
            // Include our own window. A caller can hide it on its owning thread.
            (
                EVENT_OBJECT_DESTROY,
                EVENT_OBJECT_HIDE,
                WINEVENT_OUTOFCONTEXT,
            ),
            (
                EVENT_OBJECT_LOCATIONCHANGE,
                EVENT_OBJECT_LOCATIONCHANGE,
                WINEVENT_SKIPOWNPROCESS,
            ),
            // Our own SetWindowPos must not start another recovery.
            (
                EVENT_OBJECT_REORDER,
                EVENT_OBJECT_REORDER,
                WINEVENT_SKIPOWNPROCESS,
            ),
        ] {
            // SAFETY: The callback lives until process exit. The message loop delivers
            // events on this thread, which also removes the hooks before it exits.
            let hook = unsafe { SetWinEventHook(first, last, None, Some(changed), 0, 0, flags) };
            if hook.is_invalid() {
                let _ = writeln!(
                    io::stderr(),
                    "leapmux-computer-use: Windows could not watch for control indicator changes ({first} to {last}): {}",
                    io::Error::last_os_error()
                );
            } else {
                hooks.push(hook);
            }
        }
        (Self(hooks), CHANGED.with(Arc::clone))
    }
}

impl Drop for Hooks {
    fn drop(&mut self) {
        for hook in self.0.drain(..) {
            // SAFETY: This thread installed the hook and removes it once.
            let _ = unsafe { UnhookWinEvent(hook) };
        }
    }
}

#[test]
fn an_indicator_layout_event_never_loses_a_stack_change() {
    let pending = Changes::default();
    pending.layout();
    pending.layout();
    assert_eq!(pending.take(), Some(Update::Layout));
    pending.stack();
    pending.layout();
    assert_eq!(pending.take(), Some(Update::Stack));
    assert_eq!(pending.take(), None);
}
