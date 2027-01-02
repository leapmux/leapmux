//! A thread with a Win32 message loop, for the input hooks, the session monitor, the clipboard
//! and the HUD, and the windows that receive its messages.

use std::sync::mpsc;
use std::thread::JoinHandle;
use std::time::{Duration, Instant};

use windows_sys::Win32::Foundation::{HMODULE, HWND};
use windows_sys::Win32::System::LibraryLoader::GetModuleHandleW;
use windows_sys::Win32::System::Threading::GetCurrentThreadId;
use windows_sys::Win32::UI::WindowsAndMessaging::{
    CreateWindowExW, DestroyWindow, DispatchMessageW, GetMessageW, PeekMessageW,
    PostThreadMessageW, RegisterClassW, TranslateMessage, HWND_MESSAGE, MSG, PM_NOREMOVE, WM_QUIT,
    WM_USER, WNDCLASSW, WNDPROC,
};

/// How long the end of a `MessageThread` waits for its thread.
const END_LIMIT: Duration = Duration::from_secs(2);

/// A running message loop. Its drop ends the loop, and waits up to `END_LIMIT` for the thread.
///
/// A call of the thread can wait for another application, such as the read of a clipboard whose
/// owner does not answer. Such a thread then ends with its call or with the process. The drop
/// must not wait for it, because the process would stay with the control indicator on the screen.
pub struct MessageThread {
    thread_id: u32,
    join: Option<JoinHandle<()>>,
}

impl MessageThread {
    /// Starts a thread, runs `setup` on it, and waits for the result.
    ///
    /// `setup` returns two values. The first one stays on the thread until the loop ends, and
    /// its drop then removes what `setup` installed. The second one goes to the caller.
    ///
    /// # Errors
    /// Returns the error of `setup`, or an error when the system starts no thread.
    pub fn start<S, R: Send + 'static>(
        name: &str,
        setup: impl FnOnce() -> Result<(S, R), String> + Send + 'static,
    ) -> Result<(Self, R), String> {
        let (report, started) = mpsc::sync_channel(1);
        let join = std::thread::Builder::new()
            .name(name.into())
            .spawn(move || run(setup, &report))
            .map_err(|err| format!("Windows started no thread for {name}: {err}"))?;
        let result = started
            .recv()
            .unwrap_or_else(|_| Err(format!("the thread {name} ended during its start")));
        match result {
            Ok((thread_id, value)) => Ok((
                Self {
                    thread_id,
                    join: Some(join),
                },
                value,
            )),
            Err(message) => {
                let _ = join.join();
                Err(message)
            }
        }
    }

    /// Reports whether the loop still runs. Without the loop, no hook and no window works.
    #[must_use]
    pub fn is_running(&self) -> bool {
        self.join.as_ref().is_some_and(|join| !join.is_finished())
    }
}

fn run<S, R>(
    setup: impl FnOnce() -> Result<(S, R), String>,
    report: &mpsc::SyncSender<Result<(u32, R), String>>,
) {
    // SAFETY: A zeroed MSG is a valid output buffer.
    let mut msg: MSG = unsafe { std::mem::zeroed() };
    // The call creates the message queue. `PostThreadMessageW` fails for a thread without one,
    // so a drop directly after the start could otherwise wait forever.
    // SAFETY: `msg` is writable, and a null window selects the messages of this thread.
    unsafe {
        PeekMessageW(
            &raw mut msg,
            std::ptr::null_mut(),
            WM_USER,
            WM_USER,
            PM_NOREMOVE,
        );
    }
    let installed = match setup() {
        Ok((installed, value)) => {
            // SAFETY: The call only returns the ID of this thread.
            let thread_id = unsafe { GetCurrentThreadId() };
            if report.send(Ok((thread_id, value))).is_err() {
                return;
            }
            installed
        }
        Err(message) => {
            let _ = report.send(Err(message));
            return;
        }
    };
    // SAFETY: `msg` is writable, and each dispatched message comes from this thread's queue.
    // The result is 0 for WM_QUIT and -1 for an error.
    unsafe {
        while GetMessageW(&raw mut msg, std::ptr::null_mut(), 0, 0) > 0 {
            TranslateMessage(&raw const msg);
            DispatchMessageW(&raw const msg);
        }
    }
    drop(installed);
}

impl Drop for MessageThread {
    fn drop(&mut self) {
        // SAFETY: The thread has a message queue since its start. The call fails only for a
        // thread that ended, and `join` then returns at once.
        unsafe { PostThreadMessageW(self.thread_id, WM_QUIT, 0, 0) };
        let Some(join) = self.join.take() else {
            return;
        };
        let deadline = Instant::now() + END_LIMIT;
        while !join.is_finished() {
            if Instant::now() >= deadline {
                return;
            }
            std::thread::sleep(Duration::from_millis(1));
        }
        let _ = join.join();
    }
}

/// Returns `text` in UTF-16 with a NUL at the end.
#[must_use]
pub fn wide(text: &str) -> Vec<u16> {
    text.encode_utf16().chain(std::iter::once(0)).collect()
}

/// Registers a window class of this executable, and returns the module that owns it.
/// `class_name` ends with a NUL. A class that an earlier window registered has the same
/// procedure, so a second registration fails without an effect.
pub fn register_class(class_name: &[u16], procedure: WNDPROC) -> HMODULE {
    // SAFETY: `class_name` ends with a NUL and outlives the calls. `procedure` lives in this
    // executable, which stays loaded.
    unsafe {
        let module = GetModuleHandleW(std::ptr::null());
        let class = WNDCLASSW {
            style: 0,
            lpfnWndProc: procedure,
            cbClsExtra: 0,
            cbWndExtra: 0,
            hInstance: module,
            hIcon: std::ptr::null_mut(),
            hCursor: std::ptr::null_mut(),
            hbrBackground: std::ptr::null_mut(),
            lpszMenuName: std::ptr::null(),
            lpszClassName: class_name.as_ptr(),
        };
        RegisterClassW(&raw const class);
        module
    }
}

/// A window of the calling thread. Its drop destroys the window, so drop it on the same thread.
pub struct OwnedWindow(pub HWND);

impl OwnedWindow {
    /// Creates a window that nobody sees and that only receives messages.
    ///
    /// # Errors
    /// Returns an error when Windows creates no window.
    pub fn for_messages(class_name: &str, procedure: WNDPROC) -> Result<Self, String> {
        let class_name = wide(class_name);
        let module = register_class(&class_name, procedure);
        // SAFETY: `class_name` ends with a NUL and outlives the call.
        let window = unsafe {
            CreateWindowExW(
                0,
                class_name.as_ptr(),
                std::ptr::null(),
                0,
                0,
                0,
                0,
                0,
                HWND_MESSAGE,
                std::ptr::null_mut(),
                module,
                std::ptr::null(),
            )
        };
        if window.is_null() {
            return Err(format!(
                "Windows created no message window: {}",
                std::io::Error::last_os_error()
            ));
        }
        Ok(Self(window))
    }
}

impl Drop for OwnedWindow {
    fn drop(&mut self) {
        // SAFETY: This thread created the window, and nothing else destroys it.
        unsafe { DestroyWindow(self.0) };
    }
}

#[cfg(test)]
mod tests {
    use std::cell::RefCell;
    use std::rc::Rc;

    use windows_sys::Win32::Foundation::{LPARAM, LRESULT, WPARAM};
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        DefWindowProcW, PostMessageW, PostQuitMessage, WM_APP,
    };

    use super::*;
    use crate::test_limit::run_with_limit;

    const WM_END_LOOP: u32 = WM_APP + 1;
    const WM_BLOCK: u32 = WM_APP + 2;

    thread_local! {
        static ANSWER: RefCell<Option<mpsc::Receiver<()>>> = const { RefCell::new(None) };
    }

    unsafe extern "system" fn procedure(
        window: HWND,
        message: u32,
        wparam: WPARAM,
        lparam: LPARAM,
    ) -> LRESULT {
        match message {
            // SAFETY: The call only adds a message to the queue of this thread.
            WM_END_LOOP => unsafe { PostQuitMessage(0) },
            WM_BLOCK => {
                let _ = ANSWER.take().map(|answer| answer.recv());
            }
            // SAFETY: The default procedure gets the arguments of this call.
            _ => return unsafe { DefWindowProcW(window, message, wparam, lparam) },
        }
        0
    }

    /// Starts a thread with a window. The message `WM_BLOCK` makes it wait for `answer`.
    fn start(answer: Option<mpsc::Receiver<()>>) -> (MessageThread, isize) {
        MessageThread::start("lmx-test", move || {
            let window = OwnedWindow::for_messages("LeapMuxTestClass", Some(procedure))?;
            ANSWER.set(answer);
            let handle = window.0 as isize;
            Ok((window, handle))
        })
        .unwrap()
    }

    fn post(window: isize, message: u32) {
        // SAFETY: The window lives as long as its thread, which the caller owns.
        assert_ne!(unsafe { PostMessageW(window as HWND, message, 0, 0) }, 0);
    }

    #[test]
    fn the_start_returns_the_value_or_the_error_of_the_setup() {
        run_with_limit(|| {
            let (thread, value) = MessageThread::start("lmx-test", || Ok(((), 7))).unwrap();
            assert_eq!(value, 7);
            assert!(thread.is_running());

            let refused: Result<(MessageThread, ()), String> =
                MessageThread::start("lmx-test", || Err::<((), ()), _>("refused".into()));
            assert_eq!(refused.err().as_deref(), Some("refused"));
        });
    }

    #[test]
    fn a_drop_directly_after_the_start_ends_the_thread_and_drops_its_state() {
        struct State(mpsc::Sender<()>);
        impl Drop for State {
            fn drop(&mut self) {
                self.0.send(()).unwrap();
            }
        }

        run_with_limit(|| {
            let (sender, dropped) = mpsc::channel();
            let (thread, ()) = MessageThread::start("lmx-test", || {
                // The state stays on its thread, so it does not have to be `Send`.
                Ok(((State(sender), Rc::new(())), ()))
            })
            .unwrap();
            drop(thread);
            assert_eq!(dropped.try_recv(), Ok(()));
        });
    }

    #[test]
    fn a_loop_that_ends_is_reported() {
        run_with_limit(|| {
            let (thread, window) = start(None);
            assert!(thread.is_running());
            post(window, WM_END_LOOP);
            while thread.is_running() {
                std::thread::sleep(Duration::from_millis(1));
            }
        });
    }

    #[test]
    fn a_thread_that_another_application_holds_does_not_hold_the_end_of_the_companion() {
        run_with_limit(|| {
            let (application, answer) = mpsc::channel();
            let (thread, window) = start(Some(answer));
            post(window, WM_BLOCK);
            drop(thread);
            drop(application);
        });
    }
}
