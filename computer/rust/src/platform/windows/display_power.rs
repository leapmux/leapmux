//! Keeps the display of Windows on while somebody watches it from remote.
//!
//! Windows turns the display off after some minutes without an input at the computer. Some monitors
//! disconnect then, and a session pauses when the displays change. A person who only watches sends no
//! input.
//!
//! The Worker keeps the computer itself awake (`wakelock_windows.go`), and this module only the
//! display.
//!
//! <https://learn.microsoft.com/windows/win32/api/winbase/nf-winbase-setthreadexecutionstate>

use std::io::{self, Write};

/// Keeps the display on, or ends that. Returns false when Windows refuses it.
type KeepOn = Box<dyn Fn(bool) -> bool>;

/// What LeapMux asked Windows for.
pub(super) struct DisplayPower {
    keep_on: KeepOn,
    is_watched: bool,
}

impl DisplayPower {
    /// Asks Windows.
    pub(super) fn system() -> Self {
        Self::new(Box::new(keep_display_on))
    }

    pub(super) const fn new(keep_on: KeepOn) -> Self {
        Self {
            keep_on,
            is_watched: false,
        }
    }

    /// Keeps the display on while somebody watches it. Call it only on the backend thread, because the
    /// request belongs to the thread, and Windows takes it back at the end of the thread.
    pub(super) fn set_watched(&mut self, is_watched: bool) {
        if is_watched == self.is_watched {
            return;
        }
        self.is_watched = is_watched;
        if !(self.keep_on)(is_watched) && is_watched {
            let _ = writeln!(
                io::stderr(),
                "leapmux-computer-use: Windows does not let LeapMux keep the display on, so it can turn off while somebody watches"
            );
        }
    }
}

#[cfg(target_os = "windows")]
fn keep_display_on(is_kept_on: bool) -> bool {
    use windows_sys::Win32::System::Power::{
        SetThreadExecutionState, ES_CONTINUOUS, ES_DISPLAY_REQUIRED,
    };

    let request = if is_kept_on { ES_DISPLAY_REQUIRED } else { 0 };
    // SAFETY: The call takes and returns only numbers.
    unsafe { SetThreadExecutionState(ES_CONTINUOUS | request) != 0 }
}

#[cfg(not(target_os = "windows"))]
const fn keep_display_on(_: bool) -> bool {
    false
}
