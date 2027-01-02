//! Windows interactive-session authority monitor:
//! - Real `WTSRegisterSessionNotification` message-only window (`HWND_MESSAGE`) catching
//!   `WM_WTSSESSION_CHANGE` (`WTS_CONSOLE_DISCONNECT`, `WTS_REMOTE_DISCONNECT`) on a dedicated Win32
//!   message-pump thread. A session without a connection pauses
//! - `OpenInputDesktop` + `GetUserObjectInformationW(UOI_NAME)` detecting the separate desktop of
//!   Windows for a permission (UAC), the lock and the sign-in, which interrupts a session
//!
//! Strictly operates inside the ordinary interactive user session — never switches sessions,
//! never installs a privileged Windows service, and never accesses Winlogon/UAC desktops.

#[cfg(target_os = "windows")]
use std::sync::atomic::{AtomicBool, Ordering};

use crate::proto::leapmux::v1::ComputerBlockedReason;

/// `WM_WTSSESSION_CHANGE` event codes.
pub const WTS_CONSOLE_CONNECT: u32 = 0x1;
pub const WTS_CONSOLE_DISCONNECT: u32 = 0x2;
pub const WTS_REMOTE_CONNECT: u32 = 0x3;
pub const WTS_REMOTE_DISCONNECT: u32 = 0x4;

/// Canonical name of the ordinary interactive Windows user desktop.
pub const ORDINARY_INPUT_DESKTOP_NAME: &str = "Default";

/// The message for the user while another desktop receives the input.
pub const SEPARATE_DESKTOP_MESSAGE: &str = "Windows shows its separate screen for a permission or for the lock. LeapMux has no picture of it, and continues after it";

/// Reports whether the desktop that receives input is the ordinary desktop of the user.
#[must_use]
pub const fn is_ordinary_desktop(accessible: bool, name: &str) -> bool {
    accessible && name.eq_ignore_ascii_case(ORDINARY_INPUT_DESKTOP_NAME)
}

/// Sampled Windows interactive session-authority signals.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct WindowsAuthoritySnapshot {
    pub wts_disconnected: bool,
    pub input_desktop_accessible: bool,
    pub input_desktop_name: String,
}

impl Default for WindowsAuthoritySnapshot {
    fn default() -> Self {
        Self {
            wts_disconnected: false,
            input_desktop_accessible: true,
            input_desktop_name: ORDINARY_INPUT_DESKTOP_NAME.into(),
        }
    }
}

/// Evaluation result of Windows session authority.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum WindowsAuthorityState {
    Authorized,
    /// Windows takes the picture and the input away until its separate desktop ends. The value is
    /// the message for the user.
    Interrupted(&'static str),
    /// A session pauses until the user hands control back.
    Blocked {
        reason: ComputerBlockedReason,
        message: String,
    },
}

impl WindowsAuthorityState {
    /// Returns the cause for `SessionCore::interrupt`.
    #[must_use]
    pub const fn interruption(&self) -> Option<&'static str> {
        match self {
            Self::Interrupted(message) => Some(message),
            Self::Authorized | Self::Blocked { .. } => None,
        }
    }
}

/// Reports whether a `WM_WTSSESSION_CHANGE` notification disconnects the session from its screen,
/// such as for another user. `None` means that the notification changes no connection.
#[must_use]
pub const fn is_disconnect(event: u32) -> Option<bool> {
    match event {
        WTS_CONSOLE_CONNECT | WTS_REMOTE_CONNECT => Some(false),
        WTS_CONSOLE_DISCONNECT | WTS_REMOTE_DISCONNECT => Some(true),
        _ => None,
    }
}

/// Live Win32 `HWND_MESSAGE` + `WTSRegisterSessionNotification` monitor running on a dedicated
/// background thread so console/RDP disconnect events are observed immediately.
#[cfg(target_os = "windows")]
pub struct NativeWtsSessionMonitor {
    thread: super::message_thread::MessageThread,
}

#[cfg(target_os = "windows")]
static GLOBAL_WTS_DISCONNECTED: AtomicBool = AtomicBool::new(false);

/// The hidden window that receives the session notifications.
#[cfg(target_os = "windows")]
struct NotificationWindow(super::message_thread::OwnedWindow);

#[cfg(target_os = "windows")]
impl NotificationWindow {
    fn create(
        procedure: windows_sys::Win32::UI::WindowsAndMessaging::WNDPROC,
    ) -> Result<Self, String> {
        use windows_sys::Win32::System::RemoteDesktop::{
            WTSRegisterSessionNotification, NOTIFY_FOR_THIS_SESSION,
        };

        let window =
            super::message_thread::OwnedWindow::for_messages("LeapMuxWtsMonitorClass", procedure)?;
        // SAFETY: The window belongs to this thread.
        if unsafe { WTSRegisterSessionNotification(window.0, NOTIFY_FOR_THIS_SESSION) } == 0 {
            // Windows refuses this while its session services still start after a boot.
            return Err(format!(
                "Windows does not report the changes of the session: {}",
                std::io::Error::last_os_error()
            ));
        }
        Ok(Self(window))
    }
}

#[cfg(target_os = "windows")]
impl Drop for NotificationWindow {
    fn drop(&mut self) {
        use windows_sys::Win32::System::RemoteDesktop::WTSUnRegisterSessionNotification;
        // SAFETY: The window still exists.
        unsafe { WTSUnRegisterSessionNotification(self.0 .0) };
    }
}

#[cfg(target_os = "windows")]
impl NativeWtsSessionMonitor {
    /// Starts the background `HWND_MESSAGE` WTS notification listener.
    ///
    /// # Errors
    /// Returns an error when Windows refuses the window or the notifications.
    pub fn start() -> Result<Self, String> {
        use windows_sys::Win32::Foundation::{HWND, LPARAM, LRESULT, WPARAM};
        use windows_sys::Win32::UI::WindowsAndMessaging::{DefWindowProcW, WM_WTSSESSION_CHANGE};

        unsafe extern "system" fn wnd_proc(
            hwnd: HWND,
            msg: u32,
            wparam: WPARAM,
            lparam: LPARAM,
        ) -> LRESULT {
            if msg == WM_WTSSESSION_CHANGE {
                // Registration limits these notifications to the session of this process.
                if let Some(is_disconnected) = is_disconnect(wparam as u32) {
                    GLOBAL_WTS_DISCONNECTED.store(is_disconnected, Ordering::SeqCst);
                }
            }
            // SAFETY: Standard Win32 default window procedure.
            unsafe { DefWindowProcW(hwnd, msg, wparam, lparam) }
        }

        GLOBAL_WTS_DISCONNECTED.store(false, Ordering::SeqCst);
        let (thread, ()) = super::message_thread::MessageThread::start("lmx-wts-monitor", || {
            Ok((NotificationWindow::create(Some(wnd_proc))?, ()))
        })?;
        Ok(Self { thread })
    }

    /// Reports whether Windows can still deliver the notifications.
    #[must_use]
    pub fn is_running(&self) -> bool {
        self.thread.is_running()
    }

    /// Samples the latest WTS notification and the present input desktop.
    #[expect(
        clippy::unused_self,
        reason = "only a running monitor updates the state"
    )]
    #[must_use]
    pub fn sample_snapshot(&self) -> WindowsAuthoritySnapshot {
        let (input_desktop_accessible, input_desktop_name) = query_live_input_desktop();
        WindowsAuthoritySnapshot {
            wts_disconnected: GLOBAL_WTS_DISCONNECTED.load(Ordering::SeqCst),
            input_desktop_accessible,
            input_desktop_name,
        }
    }
}

/// Probes the current Windows input desktop name via `OpenInputDesktop` + `GetUserObjectInformationW`.
/// Returns `(false, "")` when the active input desktop is a secure desktop (UAC/Winlogon/lock screen).
#[cfg(target_os = "windows")]
#[must_use]
pub fn query_live_input_desktop() -> (bool, String) {
    use windows_sys::Win32::System::StationsAndDesktops::{
        CloseDesktop, GetUserObjectInformationW, OpenInputDesktop, UOI_NAME,
    };

    const DESKTOP_READOBJECTS: u32 = 0x0001;
    // SAFETY: Read-only probe of current input desktop; fails with ERROR_ACCESS_DENIED on secure desktop.
    let desk = unsafe { OpenInputDesktop(0, 0, DESKTOP_READOBJECTS) };
    if desk.is_null() {
        return (false, String::new());
    }
    let mut buf = [0_u16; 128];
    let mut needed = 0_u32;
    // SAFETY: `desk` is valid and `buf` holds 256 bytes of UTF-16 output.
    let ok = unsafe {
        GetUserObjectInformationW(
            desk,
            UOI_NAME,
            buf.as_mut_ptr().cast::<std::ffi::c_void>(),
            (buf.len() * std::mem::size_of::<u16>()) as u32,
            &raw mut needed,
        )
    };
    // SAFETY: `desk` was returned by `OpenInputDesktop`.
    unsafe { CloseDesktop(desk) };
    if ok == 0 {
        return (false, String::new());
    }
    let nul = buf.iter().position(|&c| c == 0).unwrap_or(buf.len());
    (true, String::from_utf16_lossy(&buf[..nul]))
}

#[cfg(not(target_os = "windows"))]
#[must_use]
pub fn query_live_input_desktop() -> (bool, String) {
    (true, ORDINARY_INPUT_DESKTOP_NAME.into())
}

/// Evaluates `snapshot`. A pause is more important than an interruption, because only the user ends
/// it.
#[must_use]
pub fn evaluate_windows_authority(snapshot: &WindowsAuthoritySnapshot) -> WindowsAuthorityState {
    if snapshot.wts_disconnected {
        return WindowsAuthorityState::Blocked {
            reason: ComputerBlockedReason::SessionAuthorityLost,
            message: "The desktop session is disconnected, so LeapMux paused. Connect to it again, then hand control back".into(),
        };
    }
    if !is_ordinary_desktop(
        snapshot.input_desktop_accessible,
        &snapshot.input_desktop_name,
    ) {
        return WindowsAuthorityState::Interrupted(SEPARATE_DESKTOP_MESSAGE);
    }
    WindowsAuthorityState::Authorized
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_a_connection_to_the_screen_changes_with_a_notification() {
        // The values of `wtsapi32.h`: the console, a remote session, the logon and the lock.
        for (event, expected) in [
            (0x1, Some(false)),
            (0x2, Some(true)),
            (0x3, Some(false)),
            (0x4, Some(true)),
            (0x5, None),
            (0x6, None),
            (0x7, None),
            (0x8, None),
            (0x9, None),
            (0, None),
        ] {
            assert_eq!(is_disconnect(event), expected, "{event}");
        }
    }

    #[test]
    fn a_separate_desktop_interrupts_a_session_and_a_lost_connection_pauses_it() {
        let evaluate = |wts_disconnected, accessible, name: &str| {
            evaluate_windows_authority(&WindowsAuthoritySnapshot {
                wts_disconnected,
                input_desktop_accessible: accessible,
                input_desktop_name: name.into(),
            })
        };
        for name in ["Default", "default"] {
            assert_eq!(
                evaluate(false, true, name),
                WindowsAuthorityState::Authorized
            );
        }
        // Windows refuses the desktop for the lock and for UAC. The screen saver can have a desktop
        // that is accessible.
        for (accessible, name) in [(false, ""), (false, "Default"), (true, "Screen-saver")] {
            let state = evaluate(false, accessible, name);
            assert_eq!(state.interruption(), Some(SEPARATE_DESKTOP_MESSAGE));
            for technical in ["desktop", "Winlogon", "UAC", "hand control back"] {
                assert!(!SEPARATE_DESKTOP_MESSAGE.contains(technical));
            }
        }
        // Another user got the screen. Windows shows the separate desktop at the same time.
        for (accessible, name) in [(true, "Default"), (false, "")] {
            let state = evaluate(true, accessible, name);
            assert_eq!(state.interruption(), None);
            assert!(matches!(
                state,
                WindowsAuthorityState::Blocked {
                    reason: ComputerBlockedReason::SessionAuthorityLost,
                    message,
                } if message.contains("hand control back")
            ));
        }
    }
}
