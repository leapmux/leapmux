//! Windows: observe session lock (`WM_WTSSESSION_CHANGE` / `WTS_SESSION_LOCK`)
//! and suspend (`WM_POWERBROADCAST` / `PBT_APMSUSPEND`, including Modern
//! Standby via `RegisterSuspendResumeNotification`) via a hidden unshown Win32
//! message window on a dedicated background thread.

use std::panic::{catch_unwind, AssertUnwindSafe};
use std::ptr;
use std::sync::{Arc, OnceLock};
use std::thread;

use windows_sys::Win32::Foundation::{HWND, LPARAM, LRESULT, WPARAM};
use windows_sys::Win32::System::LibraryLoader::GetModuleHandleW;
use windows_sys::Win32::System::Power::{
    RegisterSuspendResumeNotification, UnregisterSuspendResumeNotification, HPOWERNOTIFY,
};
use windows_sys::Win32::System::RemoteDesktop::{
    WTSRegisterSessionNotification, WTSUnRegisterSessionNotification, NOTIFY_FOR_THIS_SESSION,
};
use windows_sys::Win32::UI::WindowsAndMessaging::{
    CreateWindowExW, DefWindowProcW, DestroyWindow, DispatchMessageW, GetMessageW, RegisterClassW,
    TranslateMessage, DEVICE_NOTIFY_WINDOW_HANDLE, MSG, PBT_APMSUSPEND, WM_POWERBROADCAST,
    WM_WTSSESSION_CHANGE, WNDCLASSW, WTS_SESSION_LOCK,
};

use crate::DesktopShell;

static SHELL: OnceLock<Arc<DesktopShell>> = OnceLock::new();

pub(crate) fn install(shell: Arc<DesktopShell>) {
    if SHELL.set(shell).is_err() {
        return;
    }

    if let Err(err) = thread::Builder::new()
        .name("leapmux-session-lock".to_string())
        .spawn(run_message_loop)
    {
        crate::shell_log!("failed to start the Windows session-lock thread: {err}");
    }
}

fn wide_null(s: &str) -> Vec<u16> {
    s.encode_utf16().chain(std::iter::once(0)).collect()
}

fn classify_window_message(msg: u32, wparam: WPARAM) -> Option<&'static str> {
    if msg == WM_WTSSESSION_CHANGE && wparam == WTS_SESSION_LOCK as usize {
        Some("screen_lock")
    } else if msg == WM_POWERBROADCAST && wparam == PBT_APMSUSPEND as usize {
        Some("sleep")
    } else {
        None
    }
}

fn run_message_loop() {
    let class_name = wide_null("LeapMuxSessionLockWindow");
    let window_title = wide_null("LeapMux Session Lock Observer");

    // SAFETY: Win32 class registration, hidden window creation, WTS and power
    // notification registration, the message loop, and handle teardown run on a
    // single dedicated thread owned by this observer.
    unsafe {
        let hinstance = GetModuleHandleW(ptr::null());
        let wc = WNDCLASSW {
            lpfnWndProc: Some(wnd_proc),
            hInstance: hinstance,
            lpszClassName: class_name.as_ptr(),
            ..Default::default()
        };
        if RegisterClassW(&raw const wc) == 0 {
            crate::shell_log!("failed to register Windows session-lock window class");
            return;
        }

        // Hidden unshown top-level window (hwnd_parent = null, style = 0, never
        // ShowWindow'd): unlike HWND_MESSAGE, a hidden top-level window receives
        // broadcast WM_POWERBROADCAST messages in addition to
        // WM_WTSSESSION_CHANGE and RegisterSuspendResumeNotification events.
        let hwnd = CreateWindowExW(
            0,
            class_name.as_ptr(),
            window_title.as_ptr(),
            0,
            0,
            0,
            0,
            0,
            ptr::null_mut(),
            ptr::null_mut(),
            hinstance,
            ptr::null(),
        );
        if hwnd.is_null() {
            crate::shell_log!("failed to create Windows session-lock window");
            return;
        }

        let wts_registered = WTSRegisterSessionNotification(hwnd, NOTIFY_FOR_THIS_SESSION) != 0;
        if !wts_registered {
            crate::shell_log!("failed to register Windows WTS session-lock notification");
        }

        // Register for Modern Standby (S0ix) suspend/resume notifications in
        // addition to legacy S3 broadcasts so PBT_APMSUSPEND is delivered on
        // modern Windows systems.
        let power_notify: HPOWERNOTIFY =
            RegisterSuspendResumeNotification(hwnd, DEVICE_NOTIFY_WINDOW_HANDLE);
        if power_notify == 0 {
            crate::shell_log!("failed to register Windows suspend/resume notification");
        }

        let mut msg = MSG::default();
        while GetMessageW(&raw mut msg, ptr::null_mut(), 0, 0) > 0 {
            TranslateMessage(&raw const msg);
            DispatchMessageW(&raw const msg);
        }

        if power_notify != 0 {
            UnregisterSuspendResumeNotification(power_notify);
        }
        if wts_registered {
            WTSUnRegisterSessionNotification(hwnd);
        }
        DestroyWindow(hwnd);
    }
}

unsafe extern "system" fn wnd_proc(
    hwnd: HWND,
    msg: u32,
    wparam: WPARAM,
    lparam: LPARAM,
) -> LRESULT {
    let _ = catch_unwind(AssertUnwindSafe(|| {
        if let Some(reason) = classify_window_message(msg, wparam) {
            if let Some(shell) = SHELL.get() {
                super::spawn_notify_os_session_locked(shell.clone(), reason);
            }
        }
    }));
    // SAFETY: Windows calls this procedure with the arguments that the default one takes.
    unsafe { DefWindowProcW(hwnd, msg, wparam, lparam) }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn classify_window_message_maps_lock_and_suspend() {
        assert_eq!(
            classify_window_message(WM_WTSSESSION_CHANGE, WTS_SESSION_LOCK as usize),
            Some("screen_lock")
        );
        assert_eq!(
            classify_window_message(WM_POWERBROADCAST, PBT_APMSUSPEND as usize),
            Some("sleep")
        );
        assert_eq!(classify_window_message(WM_POWERBROADCAST, 0), None);
        assert_eq!(classify_window_message(WM_WTSSESSION_CHANGE, 0), None);
    }
}
