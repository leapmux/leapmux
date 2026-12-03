//! Windows: observe session lock (`WM_WTSSESSION_CHANGE` / `WTS_SESSION_LOCK`)
//! and suspend (`WM_POWERBROADCAST` / `PBT_APMSUSPEND`) via a hidden unshown
//! Win32 message window on a dedicated background thread.

use std::panic::{catch_unwind, AssertUnwindSafe};
use std::ptr;
use std::sync::{Arc, OnceLock};
use std::thread;

use windows_sys::Win32::Foundation::{HWND, LPARAM, LRESULT, WPARAM};
use windows_sys::Win32::System::LibraryLoader::GetModuleHandleW;
use windows_sys::Win32::System::RemoteDesktop::{
    WTSRegisterSessionNotification, NOTIFY_FOR_THIS_SESSION,
};
use windows_sys::Win32::UI::WindowsAndMessaging::{
    CreateWindowExW, DefWindowProcW, DispatchMessageW, GetMessageW, RegisterClassW,
    TranslateMessage, MSG, PBT_APMSUSPEND, WM_POWERBROADCAST, WM_WTSSESSION_CHANGE, WNDCLASSW,
    WTS_SESSION_LOCK,
};

use crate::DesktopShell;

static SHELL: OnceLock<Arc<DesktopShell>> = OnceLock::new();

pub(crate) fn install(shell: Arc<DesktopShell>) {
    if SHELL.set(shell).is_err() {
        return;
    }

    let _ = thread::Builder::new()
        .name("leapmux-session-lock".to_string())
        .spawn(run_message_loop);
}

fn wide_null(s: &str) -> Vec<u16> {
    s.encode_utf16().chain(std::iter::once(0)).collect()
}

fn run_message_loop() {
    let class_name = wide_null("LeapMuxSessionLockWindow");
    let window_title = wide_null("LeapMux Session Lock Observer");

    // SAFETY: Win32 class registration, hidden window creation, WTS session
    // notification registration, and the standard message loop run on a single
    // dedicated thread owned by this observer.
    unsafe {
        let hinstance = GetModuleHandleW(ptr::null());
        let wc = WNDCLASSW {
            lpfnWndProc: Some(wnd_proc),
            hInstance: hinstance,
            lpszClassName: class_name.as_ptr(),
            ..Default::default()
        };
        if RegisterClassW(&wc) == 0 {
            crate::shell_log!("failed to register Windows session-lock window class");
            return;
        }

        // Hidden unshown top-level window (hwnd_parent = null, style = 0, never
        // ShowWindow'd): unlike HWND_MESSAGE, a hidden top-level window receives
        // broadcast WM_POWERBROADCAST messages in addition to
        // WM_WTSSESSION_CHANGE notifications.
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

        if WTSRegisterSessionNotification(hwnd, NOTIFY_FOR_THIS_SESSION) == 0 {
            crate::shell_log!("failed to register Windows WTS session-lock notification");
        }

        let mut msg = MSG::default();
        while GetMessageW(&mut msg, ptr::null_mut(), 0, 0) > 0 {
            TranslateMessage(&msg);
            DispatchMessageW(&msg);
        }
    }
}

unsafe extern "system" fn wnd_proc(
    hwnd: HWND,
    msg: u32,
    wparam: WPARAM,
    lparam: LPARAM,
) -> LRESULT {
    let _ = catch_unwind(AssertUnwindSafe(|| {
        if let Some(shell) = SHELL.get() {
            if msg == WM_WTSSESSION_CHANGE && wparam == WTS_SESSION_LOCK as usize {
                super::spawn_notify_os_session_locked(shell.clone(), "screen_lock");
            } else if msg == WM_POWERBROADCAST && wparam == PBT_APMSUSPEND as usize {
                super::spawn_notify_os_session_locked(shell.clone(), "sleep");
            }
        }
    }));
    DefWindowProcW(hwnd, msg, wparam, lparam)
}
