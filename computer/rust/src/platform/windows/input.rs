//! Windows synthetic input injection (`SendInput` with `MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK`,
//! `MOUSEEVENTF_WHEEL`/`MOUSEEVENTF_HWHEEL`, `KEYEVENTF_SCANCODE`, `KEYEVENTF_UNICODE`), the key
//! names, and the watch for the stop shortcut of the local user: a passive low-level
//! `WH_KEYBOARD_LL` hook, which reads `!LLKHF_INJECTED`, and the same keys as a hot key.
//!
//! Never logs typed text.

use crate::backend::PanicHotkey;
#[cfg(target_os = "windows")]
use crate::backend::SharedHotkey;
use crate::platform::action::{Button, Modifier};
use crate::platform::windows::capture::VirtualDesktopBounds;
use crate::session::InputPermit;
#[cfg(target_os = "windows")]
use crate::stop::StopSignal;

/// The flag of a low-level keyboard hook for a key that a program sent.
pub const LLKHF_INJECTED: u32 = 0x0000_0010;
pub const VK_ESCAPE: u32 = 0x1B;

/// Returns the pixel that holds a point of the desktop.
///
/// The check of the receiving window, the accessibility action and the injected pointer must
/// use the same pixel. A rounded one could be the first pixel of the next window.
#[must_use]
pub fn desktop_pixel((x, y): (f64, f64)) -> (i32, i32) {
    (x.floor() as i32, y.floor() as i32)
}

/// Normalizes physical desktop pixel `(x, y)` inside `vd` (supporting negative multi-monitor
/// origins and mixed DPI) to the Win32 `MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK`
/// `0..=65535` integer range.
///
/// Windows does not document how it converts the value back. The smallest value of the pixel is
/// correct for a division by 65536 that drops the fraction, and for one by 65535 that drops or
/// rounds it.
#[must_use]
pub fn normalize_virtual_desktop_coord(x: f64, y: f64, vd: VirtualDesktopBounds) -> (i32, i32) {
    let normalize = |pixel: i32, origin: i32, size: i32| {
        let size = i64::from(size.max(1));
        let offset = (i64::from(pixel) - i64::from(origin)).clamp(0, size);
        // The sum before the division rounds up.
        ((offset * 65_536 + size - 1) / size).min(65_535) as i32
    };
    let (x, y) = desktop_pixel((x, y));
    (
        normalize(x, vd.origin_x, vd.width),
        normalize(y, vd.origin_y, vd.height),
    )
}

/// Reports whether an event of the keyboard hook is the stop shortcut `chord`, pressed by the local
/// user. No other key of the local user, also not Escape alone, ends the remote control.
#[must_use]
pub const fn is_local_stop_shortcut(
    flags: u32,
    vk_code: u32,
    ctrl_down: bool,
    alt_down: bool,
    shift_down: bool,
    chord: PanicHotkey,
) -> bool {
    flags & LLKHF_INJECTED == 0
        && vk_code == VK_ESCAPE
        && chord.matches(ctrl_down, alt_down, shift_down)
}

/// Replaces an installed hook. The new one exists before the end of the old one, so no key press is
/// missed.
///
/// # Errors
/// Returns the error of `install`. The old hook then stays.
fn renew_hook<H>(hook: &mut H, install: impl FnOnce() -> Result<H, String>) -> Result<(), String> {
    *hook = install()?;
    Ok(())
}

/// The stop shortcuts that Windows watches as hot keys.
///
/// A hot key needs no hook. It works also after Windows removed the hook, until the next
/// `renew_hook`.
#[derive(Debug, Default)]
struct HotKeys {
    registered: Vec<PanicHotkey>,
}

impl HotKeys {
    /// Registers `Ctrl+Alt+Escape` and the `configured` shortcut, and removes each other one. `set`
    /// registers a hot key for `true` and removes it for `false`, and returns whether Windows did
    /// it.
    ///
    /// Another program can own the same keys, and Windows itself owns `Ctrl+Shift+Escape`. Only the
    /// hook sees these, and each further call tries again.
    fn update(&mut self, configured: PanicHotkey, mut set: impl FnMut(PanicHotkey, bool) -> bool) {
        let wanted = [PanicHotkey::ControlAlt, configured];
        self.registered
            .retain(|chord| wanted.contains(chord) || !set(*chord, false));
        for chord in wanted {
            if !self.registered.contains(&chord) && set(chord, true) {
                self.registered.push(chord);
            }
        }
    }
}

/// Watches for the stop shortcut of the local user on a thread with a Win32 message loop. It never
/// blocks or changes a key of another program, except that Windows gives a registered hot key to no
/// other one.
#[cfg(target_os = "windows")]
pub struct NativeWindowsHookMonitor {
    thread: super::message_thread::MessageThread,
}

/// The installed keyboard hook. Its drop removes the hook.
#[cfg(target_os = "windows")]
struct InstalledHook(windows_sys::Win32::UI::WindowsAndMessaging::HHOOK);

#[cfg(target_os = "windows")]
impl InstalledHook {
    /// Installs the hook for all threads of the desktop. The calling thread must run a message
    /// loop, because Windows calls `keyboard_hook` on it.
    fn install() -> Result<Self, String> {
        use windows_sys::Win32::System::LibraryLoader::GetModuleHandleW;
        use windows_sys::Win32::UI::WindowsAndMessaging::{SetWindowsHookExW, WH_KEYBOARD_LL};

        // SAFETY: `keyboard_hook` lives in this executable, which stays loaded, and the module
        // handle refers to it. Windows can refuse a hook for all threads without a module.
        let hook = unsafe {
            SetWindowsHookExW(
                WH_KEYBOARD_LL,
                Some(keyboard_hook),
                GetModuleHandleW(std::ptr::null()),
                0,
            )
        };
        if hook.is_null() {
            return Err(format!(
                "Windows refused the keyboard hook: {}",
                std::io::Error::last_os_error()
            ));
        }
        Ok(Self(hook))
    }
}

#[cfg(target_os = "windows")]
impl Drop for InstalledHook {
    fn drop(&mut self) {
        use windows_sys::Win32::UI::WindowsAndMessaging::UnhookWindowsHookEx;
        // SAFETY: `install` stored a valid hook handle, and only this drop removes it.
        unsafe { UnhookWindowsHookEx(self.0) };
    }
}

/// The shortcut that the hook and the hot keys watch for.
#[cfg(target_os = "windows")]
pub static STOP_SHORTCUT: SharedHotkey = SharedHotkey::new();

/// The ID and the interval of the timer that installs the hook again and updates the hot keys.
///
/// Windows removes a hook whose thread answered too late, such as after the computer slept, and it
/// tells nobody.
#[cfg(target_os = "windows")]
const WATCH_TIMER_ID: usize = 1;
#[cfg(target_os = "windows")]
const WATCH_INTERVAL_MS: u32 = 1_000;

/// What watches for the stop shortcut. It belongs to the thread of `window`.
#[cfg(target_os = "windows")]
struct StopShortcutWatch {
    hook: InstalledHook,
    hot_keys: HotKeys,
    window: windows_sys::Win32::Foundation::HWND,
}

#[cfg(target_os = "windows")]
impl StopShortcutWatch {
    /// Registers or removes one hot key of `window`. Its ID is the number of the shortcut.
    fn set_hot_key(
        window: windows_sys::Win32::Foundation::HWND,
        chord: PanicHotkey,
        is_wanted: bool,
    ) -> bool {
        use windows_sys::Win32::UI::Input::KeyboardAndMouse::{
            RegisterHotKey, UnregisterHotKey, MOD_ALT, MOD_CONTROL, MOD_NOREPEAT, MOD_SHIFT,
        };

        let modifiers = match chord {
            PanicHotkey::ControlAlt => MOD_CONTROL | MOD_ALT,
            PanicHotkey::ControlShift => MOD_CONTROL | MOD_SHIFT,
            PanicHotkey::ControlAltShift => MOD_CONTROL | MOD_ALT | MOD_SHIFT,
        };
        let id = chord as i32;
        // SAFETY: The window belongs to this thread, as both calls require.
        unsafe {
            if is_wanted {
                RegisterHotKey(window, id, modifiers | MOD_NOREPEAT, VK_ESCAPE) != 0
            } else {
                UnregisterHotKey(window, id) != 0
            }
        }
    }

    fn update_hot_keys(&mut self) {
        let window = self.window;
        self.hot_keys
            .update(STOP_SHORTCUT.get(), |chord, is_wanted| {
                Self::set_hot_key(window, chord, is_wanted)
            });
    }
}

#[cfg(target_os = "windows")]
impl Drop for StopShortcutWatch {
    fn drop(&mut self) {
        for chord in self.hot_keys.registered.drain(..) {
            Self::set_hot_key(self.window, chord, false);
        }
    }
}

#[cfg(target_os = "windows")]
thread_local! {
    /// The state of the hook thread, for its window procedure.
    static STOP_SHORTCUT_WATCH: std::cell::RefCell<Option<StopShortcutWatch>> =
        const { std::cell::RefCell::new(None) };

    /// What the hook thread presses. Windows calls the hook without an argument for it. It is not in
    /// `STOP_SHORTCUT_WATCH`, because Windows can call the hook while the timer changes that value.
    static STOP_SIGNAL: std::cell::OnceCell<StopSignal> = const { std::cell::OnceCell::new() };
}

/// Ends the sessions. Windows removes a hook that answers late, so nothing here waits.
#[cfg(target_os = "windows")]
fn press_stop_signal() {
    STOP_SIGNAL.with(|signal| {
        if let Some(signal) = signal.get() {
            signal.press();
        }
    });
}

/// Ends the watch before the drop of its window.
#[cfg(target_os = "windows")]
struct InstalledWatch {
    _window: super::message_thread::OwnedWindow,
}

#[cfg(target_os = "windows")]
impl Drop for InstalledWatch {
    fn drop(&mut self) {
        drop(STOP_SHORTCUT_WATCH.take());
    }
}

#[cfg(target_os = "windows")]
unsafe extern "system" fn keyboard_hook(
    code: i32,
    wparam: windows_sys::Win32::Foundation::WPARAM,
    lparam: windows_sys::Win32::Foundation::LPARAM,
) -> windows_sys::Win32::Foundation::LRESULT {
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{
        GetAsyncKeyState, VK_CONTROL, VK_MENU, VK_SHIFT,
    };
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        CallNextHookEx, KBDLLHOOKSTRUCT, WM_KEYDOWN, WM_SYSKEYDOWN,
    };

    if code >= 0 && lparam != 0 && matches!(wparam as u32, WM_KEYDOWN | WM_SYSKEYDOWN) {
        // SAFETY: `lparam` points to `KBDLLHOOKSTRUCT` when `code >= 0` in `WH_KEYBOARD_LL`.
        let info = unsafe { &*(lparam as *const KBDLLHOOKSTRUCT) };
        // SAFETY: The call only reads the current state of one key.
        let is_down = |key| unsafe { GetAsyncKeyState(i32::from(key)) as u16 & 0x8000 != 0 };
        if is_local_stop_shortcut(
            info.flags,
            info.vkCode,
            is_down(VK_CONTROL),
            is_down(VK_MENU),
            is_down(VK_SHIFT),
            STOP_SHORTCUT.get(),
        ) {
            press_stop_signal();
        }
    }
    // SAFETY: Always pass through passively to next hook.
    unsafe { CallNextHookEx(std::ptr::null_mut(), code, wparam, lparam) }
}

#[cfg(target_os = "windows")]
unsafe extern "system" fn watch_procedure(
    window: windows_sys::Win32::Foundation::HWND,
    message: u32,
    wparam: windows_sys::Win32::Foundation::WPARAM,
    lparam: windows_sys::Win32::Foundation::LPARAM,
) -> windows_sys::Win32::Foundation::LRESULT {
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        DefWindowProcW, PostQuitMessage, WM_HOTKEY, WM_TIMER,
    };

    match message {
        WM_HOTKEY => press_stop_signal(),
        WM_TIMER => STOP_SHORTCUT_WATCH.with_borrow_mut(|watch| {
            let Some(watch) = watch else {
                return;
            };
            if renew_hook(&mut watch.hook, InstalledHook::install).is_err() {
                // The end of the thread tells the backend that nobody watches.
                // SAFETY: The call only adds a message to the queue of this thread.
                unsafe { PostQuitMessage(0) };
                return;
            }
            watch.update_hot_keys();
        }),
        // SAFETY: The default procedure gets the arguments of this call.
        _ => return unsafe { DefWindowProcW(window, message, wparam, lparam) },
    }
    0
}

#[cfg(target_os = "windows")]
impl NativeWindowsHookMonitor {
    /// Installs the keyboard hook and the hot keys on a thread of their own, which presses `stop`.
    ///
    /// # Errors
    /// Returns an error when Windows refuses the window, the hook or the timer. A refused hot key is
    /// no error, because the hook sees the same keys.
    pub fn start(stop: StopSignal) -> Result<Self, String> {
        use windows_sys::Win32::UI::WindowsAndMessaging::SetTimer;

        let (thread, ()) =
            super::message_thread::MessageThread::start("lmx-win-ll-hooks", move || {
                STOP_SIGNAL.with(|signal| {
                    let _ = signal.set(stop);
                });
                let window = super::message_thread::OwnedWindow::for_messages(
                    "LeapMuxStopShortcutClass",
                    Some(watch_procedure),
                )?;
                let handle = window.0;
                let installed = InstalledWatch { _window: window };
                let mut watch = StopShortcutWatch {
                    hook: InstalledHook::install()?,
                    hot_keys: HotKeys::default(),
                    window: handle,
                };
                watch.update_hot_keys();
                STOP_SHORTCUT_WATCH.set(Some(watch));
                // SAFETY: The window belongs to this thread. Without a procedure, the timer sends
                // WM_TIMER to the window, and the end of the window stops it.
                if unsafe { SetTimer(handle, WATCH_TIMER_ID, WATCH_INTERVAL_MS, None) } == 0 {
                    return Err(format!(
                        "Windows started no timer for the stop shortcut: {}",
                        std::io::Error::last_os_error()
                    ));
                }
                Ok((installed, ()))
            })?;
        Ok(Self { thread })
    }

    /// Reports whether Windows can still deliver the stop shortcut.
    #[must_use]
    pub fn is_running(&self) -> bool {
        self.thread.is_running()
    }
}

/// What a key name of a browser identifies.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum KeyName {
    /// A key whose virtual-key code does not depend on the keyboard layout.
    VirtualKey(u16),
    /// A character whose key depends on the keyboard layout.
    Character(char),
}

/// Reads a key name, or a single character. The case of a letter has no effect, so `Ctrl+P`
/// does not press Shift.
fn parse_key(key: &str) -> Option<KeyName> {
    let mut characters = key.chars();
    if let (Some(character), None) = (characters.next(), characters.next()) {
        return match character {
            // The code of a letter or a digit is its ASCII code.
            ' ' | '0'..='9' | 'A'..='Z' => Some(KeyName::VirtualKey(character as u16)),
            'a'..='z' => Some(KeyName::VirtualKey(character.to_ascii_uppercase() as u16)),
            _ if character.is_control() => None,
            _ => Some(KeyName::Character(character)),
        };
    }
    let name = key.trim().to_ascii_lowercase();
    let code = match name.as_str() {
        "backspace" => 0x08,
        "tab" => 0x09,
        "enter" | "return" => 0x0D,
        "shift" => 0x10,
        "ctrl" | "control" => 0x11,
        "alt" | "option" => 0x12,
        "escape" | "esc" => 0x1B,
        "space" => 0x20,
        "pageup" => 0x21,
        "pagedown" => 0x22,
        "end" => 0x23,
        "home" => 0x24,
        "left" | "arrowleft" => 0x25,
        "up" | "arrowup" => 0x26,
        "right" | "arrowright" => 0x27,
        "down" | "arrowdown" => 0x28,
        "insert" => 0x2D,
        "delete" => 0x2E,
        "win" | "meta" | "super" | "cmd" | "command" => 0x5B,
        _ => {
            const VK_F1: u16 = 0x70;
            let number: u16 = name.strip_prefix('f')?.parse().ok()?;
            return (1..=24)
                .contains(&number)
                .then(|| KeyName::VirtualKey(VK_F1 + number - 1));
        }
    };
    Some(KeyName::VirtualKey(code))
}

/// Returns the modifiers of the shift state that `VkKeyScanExW` reports, or `None` for a state
/// that needs another key, such as a Japanese one.
fn shift_state_modifiers(shift_state: u8) -> Option<Vec<Modifier>> {
    if shift_state > 7 {
        return None;
    }
    let mut modifiers = vec![Modifier::Shift, Modifier::Control, Modifier::Alt];
    let mut bit = 1;
    modifiers.retain(|_| {
        let is_set = shift_state & bit != 0;
        bit <<= 1;
        is_set
    });
    Some(modifiers)
}

/// Adds the prefix of an extended key to the scan code of a navigation key or a Windows key.
///
/// The numeric keypad has a key with the same function and the same low byte. Without the
/// prefix, that key is pressed, and it types a digit while Num Lock is on.
const fn with_extended_prefix(virtual_key: u16, scan_code: u16) -> u16 {
    match virtual_key {
        0x21..=0x28 | 0x2D | 0x2E | 0x5B if scan_code != 0 => 0xE000 | (scan_code & 0xFF),
        _ => scan_code,
    }
}

/// A key press: the position of the key, and the modifiers that its character needs.
#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct KeyStroke {
    /// The scan code, with 0xE0 in the high byte for an extended key. It identifies the key also
    /// after a change of the keyboard layout, and a virtual-key code does not.
    pub scan_code: u16,
    pub modifiers: Vec<Modifier>,
}

/// Finds the key for a key name or a character on the keyboard layout of the window that
/// receives the input.
#[cfg(target_os = "windows")]
#[must_use]
pub(crate) fn key_stroke(key: &str) -> Option<KeyStroke> {
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{
        GetKeyboardLayout, MapVirtualKeyExW, VkKeyScanExW, MAPVK_VK_TO_VSC_EX,
    };
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        GetForegroundWindow, GetWindowThreadProcessId,
    };

    let name = parse_key(key)?;
    // SAFETY: The calls take no pointer that Windows writes to. The thread ID 0, which a missing
    // window gives, selects the layout of this thread.
    let layout = unsafe {
        GetKeyboardLayout(GetWindowThreadProcessId(
            GetForegroundWindow(),
            std::ptr::null_mut(),
        ))
    };
    let (virtual_key, shift_state) = match name {
        KeyName::VirtualKey(virtual_key) => (virtual_key, 0),
        KeyName::Character(character) => {
            let mut units = [0; 2];
            let &mut [unit] = character.encode_utf16(&mut units) else {
                return None;
            };
            // SAFETY: A lookup without a pointer. The result is -1 for a character without a key.
            let result = unsafe { VkKeyScanExW(unit, layout) };
            if result == -1 {
                return None;
            }
            let [virtual_key, shift_state] = result.to_le_bytes();
            (u16::from(virtual_key), shift_state)
        }
    };
    // SAFETY: A lookup without a pointer. The result is 0 for a code without a key.
    let scan_code =
        unsafe { MapVirtualKeyExW(u32::from(virtual_key), MAPVK_VK_TO_VSC_EX, layout) } as u16;
    Some(KeyStroke {
        scan_code: Some(with_extended_prefix(virtual_key, scan_code)).filter(|code| *code != 0)?,
        modifiers: shift_state_modifiers(shift_state)?,
    })
}

/// Gives each key of a test an invented scan code.
#[cfg(not(target_os = "windows"))]
#[must_use]
pub(crate) fn key_stroke(key: &str) -> Option<KeyStroke> {
    let (virtual_key, shift_state) = match parse_key(key)? {
        KeyName::VirtualKey(virtual_key) => (virtual_key, 0),
        KeyName::Character(character) => (character as u16, u8::from("?+".contains(character))),
    };
    Some(KeyStroke {
        scan_code: with_extended_prefix(virtual_key, virtual_key),
        modifiers: shift_state_modifiers(shift_state)?,
    })
}

#[cfg(target_os = "windows")]
use windows_sys::Win32::UI::Input::KeyboardAndMouse::{
    INPUT, KEYBD_EVENT_FLAGS, MOUSE_EVENT_FLAGS,
};

#[cfg(target_os = "windows")]
const fn mouse_input(dx: i32, dy: i32, data: i32, flags: MOUSE_EVENT_FLAGS) -> INPUT {
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{INPUT_0, INPUT_MOUSE, MOUSEINPUT};
    INPUT {
        r#type: INPUT_MOUSE,
        Anonymous: INPUT_0 {
            mi: MOUSEINPUT {
                dx,
                dy,
                mouseData: data as u32,
                dwFlags: flags,
                time: 0,
                dwExtraInfo: 0,
            },
        },
    }
}

/// `scan` is a scan code, or a UTF-16 unit with the flag `KEYEVENTF_UNICODE`.
#[cfg(target_os = "windows")]
const fn key_input(scan: u16, flags: KEYBD_EVENT_FLAGS) -> INPUT {
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{INPUT_0, INPUT_KEYBOARD, KEYBDINPUT};
    INPUT {
        r#type: INPUT_KEYBOARD,
        Anonymous: INPUT_0 {
            ki: KEYBDINPUT {
                wVk: 0,
                wScan: scan,
                dwFlags: flags,
                time: 0,
                dwExtraInfo: 0,
            },
        },
    }
}

/// Reports whether Windows queued every input. It also reports success for input that another
/// desktop or a program with higher rights then never receives.
#[cfg(target_os = "windows")]
fn send(inputs: &[INPUT]) -> bool {
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::SendInput;
    let count = inputs.len() as u32;
    // SAFETY: `inputs` holds `count` initialized values of the stated size.
    count == 0
        || unsafe { SendInput(count, inputs.as_ptr(), std::mem::size_of::<INPUT>() as i32) }
            == count
}

/// Injects a Win32 mouse event via `SendInput` with `MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK`.
#[must_use]
pub fn send_mouse_input(
    _: &InputPermit,
    (x, y): (f64, f64),
    desktop: VirtualDesktopBounds,
    button: Button,
    down: Option<bool>,
) -> bool {
    post_mouse(x, y, desktop, button, down)
}

/// Releases a button at a point, which needs no permit.
#[must_use]
pub fn release_button((x, y): (f64, f64), desktop: VirtualDesktopBounds, button: Button) -> bool {
    post_mouse(x, y, desktop, button, Some(false))
}

#[cfg(target_os = "windows")]
#[must_use]
fn post_mouse(
    x: f64,
    y: f64,
    vd: VirtualDesktopBounds,
    button: Button,
    down: Option<bool>,
) -> bool {
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{
        MOUSEEVENTF_ABSOLUTE, MOUSEEVENTF_LEFTDOWN, MOUSEEVENTF_LEFTUP, MOUSEEVENTF_MIDDLEDOWN,
        MOUSEEVENTF_MIDDLEUP, MOUSEEVENTF_MOVE, MOUSEEVENTF_RIGHTDOWN, MOUSEEVENTF_RIGHTUP,
        MOUSEEVENTF_VIRTUALDESK,
    };

    let (dx, dy) = normalize_virtual_desktop_coord(x, y, vd);
    let mut flags = MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK;
    flags |= match (button, down) {
        (_, None) => 0,
        (Button::Left, Some(true)) => MOUSEEVENTF_LEFTDOWN,
        (Button::Left, Some(false)) => MOUSEEVENTF_LEFTUP,
        (Button::Middle, Some(true)) => MOUSEEVENTF_MIDDLEDOWN,
        (Button::Middle, Some(false)) => MOUSEEVENTF_MIDDLEUP,
        (Button::Right, Some(true)) => MOUSEEVENTF_RIGHTDOWN,
        (Button::Right, Some(false)) => MOUSEEVENTF_RIGHTUP,
    };
    send(&[mouse_input(dx, dy, 0, flags)])
}

#[cfg(not(target_os = "windows"))]
#[must_use]
fn post_mouse(
    _x: f64,
    _y: f64,
    _vd: VirtualDesktopBounds,
    _button: Button,
    _down: Option<bool>,
) -> bool {
    false
}

/// Returns the position of the pointer on the desktop, or `None` when Windows refuses it.
#[cfg(target_os = "windows")]
#[must_use]
pub fn pointer_position() -> Option<(f64, f64)> {
    use windows_sys::Win32::Foundation::POINT;
    use windows_sys::Win32::UI::WindowsAndMessaging::GetCursorPos;

    let mut point = POINT { x: 0, y: 0 };
    // SAFETY: `point` is one writable structure.
    let is_known = unsafe { GetCursorPos(&raw mut point) } != 0;
    is_known.then(|| (point.x.into(), point.y.into()))
}

#[cfg(not(target_os = "windows"))]
#[must_use]
pub fn pointer_position() -> Option<(f64, f64)> {
    None
}

/// Reports whether the focused window can receive the wheel, by the value of
/// `SPI_GETMOUSEWHEELROUTING`. `None` means that Windows does not give the value.
///
/// Windows sends the wheel to the window under the pointer only for one value, which the setting
/// "Scroll inactive windows when hovering over them" selects. An older Windows without this
/// setting always uses the focused window.
#[must_use]
const fn wheel_can_reach_focus(routing: Option<u32>) -> bool {
    const ONLY_THE_WINDOW_UNDER_THE_POINTER: u32 = 2;
    !matches!(routing, Some(ONLY_THE_WINDOW_UNDER_THE_POINTER))
}

/// Reports whether the focused window can receive the wheel with the present setting of the user.
#[cfg(target_os = "windows")]
#[must_use]
pub fn wheel_reaches_focus() -> bool {
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        SystemParametersInfoW, SPI_GETMOUSEWHEELROUTING,
    };

    let mut routing = 0_u32;
    // SAFETY: The action writes one DWORD to `routing`, and ignores the second argument.
    let is_known =
        unsafe { SystemParametersInfoW(SPI_GETMOUSEWHEELROUTING, 0, (&raw mut routing).cast(), 0) }
            != 0;
    wheel_can_reach_focus(is_known.then_some(routing))
}

#[cfg(not(target_os = "windows"))]
#[must_use]
pub fn wheel_reaches_focus() -> bool {
    wheel_can_reach_focus(None)
}

/// Injects vertical/horizontal wheel scrolling via Win32 `SendInput` (`MOUSEEVENTF_WHEEL`/`HWHEEL`).
#[cfg(target_os = "windows")]
#[must_use]
pub fn send_mouse_scroll(permit: &InputPermit, dx: f64, dy: f64) -> bool {
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{MOUSEEVENTF_HWHEEL, MOUSEEVENTF_WHEEL};

    let mut inputs = Vec::new();
    // A positive value turns the vertical wheel up, and the horizontal one to the right.
    for (delta, flags) in [(-dy, MOUSEEVENTF_WHEEL), (dx, MOUSEEVENTF_HWHEEL)] {
        if delta.abs() > 0.01 {
            let units = (delta * 120.0 / 40.0).round() as i32;
            inputs.push(mouse_input(0, 0, units, flags));
        }
    }
    !permit.is_ended() && send(&inputs)
}

#[cfg(not(target_os = "windows"))]
#[must_use]
pub fn send_mouse_scroll(_: &InputPermit, _dx: f64, _dy: f64) -> bool {
    false
}

/// Presses or releases the key with the scan code of a `KeyStroke`.
#[must_use]
pub fn send_key_input(_: &InputPermit, scan_code: u16, key_down: bool) -> bool {
    post_key(scan_code, key_down)
}

/// Releases a key, which needs no permit.
#[must_use]
pub fn release_key(scan_code: u16) -> bool {
    post_key(scan_code, false)
}

#[cfg(target_os = "windows")]
#[must_use]
fn post_key(scan_code: u16, key_down: bool) -> bool {
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{
        KEYEVENTF_EXTENDEDKEY, KEYEVENTF_KEYUP, KEYEVENTF_SCANCODE,
    };

    let mut flags = KEYEVENTF_SCANCODE;
    if scan_code >> 8 == 0xE0 {
        flags |= KEYEVENTF_EXTENDEDKEY;
    }
    if !key_down {
        flags |= KEYEVENTF_KEYUP;
    }
    send(&[key_input(scan_code & 0xFF, flags)])
}

#[cfg(not(target_os = "windows"))]
#[must_use]
fn post_key(_scan_code: u16, _key_down: bool) -> bool {
    false
}

/// Reports whether the clipboard must carry a text. Typed characters are slow for a long text,
/// and an application can treat a typed line break as a command.
#[must_use]
pub fn needs_paste(text: &str) -> bool {
    text.len() > 256 || text.contains('\n')
}

/// What types one part of a text.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum TypedInput {
    /// A UTF-16 unit, without a key.
    Unit(u16),
    /// The Enter key. A browser ignores a line break that arrives as a character.
    Enter,
    /// The Tab key, for the same reason.
    Tab,
}

fn typed_inputs(text: &str) -> Vec<TypedInput> {
    text.encode_utf16()
        .map(|unit| match unit {
            0x09 => TypedInput::Tab,
            0x0A | 0x0D => TypedInput::Enter,
            _ => TypedInput::Unit(unit),
        })
        .collect()
}

/// Types a part of a text without the clipboard: each line break with the Enter key, each tab with the
/// Tab key, and everything else as characters. Never logs `text`.
#[cfg(target_os = "windows")]
#[must_use]
pub fn type_text(_: &InputPermit, text: &str) -> bool {
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{
        KEYEVENTF_KEYUP, KEYEVENTF_SCANCODE, KEYEVENTF_UNICODE,
    };

    const SCAN_CODE_OF_TAB: u16 = 0x0F;
    const SCAN_CODE_OF_ENTER: u16 = 0x1C;

    let inputs: Vec<_> = typed_inputs(text)
        .into_iter()
        .flat_map(|input| {
            let (scan, flags) = match input {
                TypedInput::Unit(unit) => (unit, KEYEVENTF_UNICODE),
                TypedInput::Enter => (SCAN_CODE_OF_ENTER, KEYEVENTF_SCANCODE),
                TypedInput::Tab => (SCAN_CODE_OF_TAB, KEYEVENTF_SCANCODE),
            };
            [
                key_input(scan, flags),
                key_input(scan, flags | KEYEVENTF_KEYUP),
            ]
        })
        .collect();
    send(&inputs)
}

#[cfg(not(target_os = "windows"))]
#[must_use]
pub fn type_text(_: &InputPermit, _text: &str) -> bool {
    false
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn normalizes_negative_virtual_desktop_origin_to_0_65535() {
        let vd = VirtualDesktopBounds {
            origin_x: -1920,
            origin_y: -120,
            width: 3840,
            height: 1200,
        };
        assert_eq!(normalize_virtual_desktop_coord(-1920.0, -120.0, vd), (0, 0));
        assert_eq!(
            normalize_virtual_desktop_coord(1920.0, 1080.0, vd),
            (65_535, 65_535)
        );
        let (mid_x, mid_y) = normalize_virtual_desktop_coord(0.0, 480.0, vd);
        assert!((mid_x - 32_768).abs() <= 1);
        assert!((mid_y - 32_768).abs() <= 1);
    }

    #[test]
    fn a_normalized_position_returns_to_its_own_pixel() {
        for size in [1080, 1200, 1440, 1920, 2160, 2560, 3840, 4480, 5120, 7680] {
            let vd = VirtualDesktopBounds {
                origin_x: -1920,
                origin_y: 0,
                width: size,
                height: size,
            };
            for pixel in 0..size {
                let (x, y) = normalize_virtual_desktop_coord(
                    f64::from(pixel - 1920),
                    f64::from(pixel) + 0.9,
                    vd,
                );
                assert_eq!(x, y);
                assert_eq!((i64::from(x) * i64::from(size)) >> 16, i64::from(pixel));
                let position = f64::from(x) * f64::from(size) / 65_535.0;
                assert_eq!(position.floor() as i32, pixel, "{size}");
                assert_eq!(position.round() as i32, pixel, "{size}");
            }
        }
    }

    #[test]
    fn a_point_belongs_to_the_pixel_that_holds_it() {
        assert_eq!(desktop_pixel((99.9, 0.0)), (99, 0));
        assert_eq!(desktop_pixel((-0.1, -1.0)), (-1, -1));
    }

    #[test]
    fn only_the_stop_shortcut_of_the_local_user_ends_the_control() {
        use PanicHotkey::{ControlAlt, ControlShift};

        const KEY_A: u32 = 0x41;
        let stops = |flags, key, [ctrl, alt, shift]: [bool; 3], chord| {
            is_local_stop_shortcut(flags, key, ctrl, alt, shift, chord)
        };
        let ctrl_alt = [true, true, false];
        assert!(stops(0, VK_ESCAPE, ctrl_alt, ControlAlt));
        assert!(
            stops(0, VK_ESCAPE, ctrl_alt, ControlShift),
            "it always works"
        );
        assert!(stops(0, VK_ESCAPE, [true, false, true], ControlShift));
        // The flag 0x20 states that Alt is down.
        assert!(stops(0x20, VK_ESCAPE, ctrl_alt, ControlAlt));

        // The companion itself sent the key.
        assert!(!stops(LLKHF_INJECTED, VK_ESCAPE, ctrl_alt, ControlAlt));
        // An ordinary key, also Escape alone.
        for modifiers in [
            [false; 3],
            [true, false, false],
            [false, true, false],
            [true, false, true],
        ] {
            assert!(!stops(0, VK_ESCAPE, modifiers, ControlAlt), "{modifiers:?}");
        }
        assert!(!stops(0, KEY_A, ctrl_alt, ControlAlt));
        assert!(!stops(0, KEY_A, [false; 3], ControlAlt));
    }

    #[test]
    fn a_renewed_hook_exists_before_the_old_one_ends() {
        use std::cell::RefCell;

        struct Hook<'a>(u32, &'a RefCell<Vec<String>>);
        impl Drop for Hook<'_> {
            fn drop(&mut self) {
                self.1.borrow_mut().push(format!("end {}", self.0));
            }
        }

        let log = RefCell::new(Vec::new());
        let install = |number| {
            log.borrow_mut().push(format!("install {number}"));
            Ok(Hook(number, &log))
        };
        let mut hook = install(1).unwrap();
        renew_hook(&mut hook, || install(2)).unwrap();
        assert_eq!(*log.borrow(), ["install 1", "install 2", "end 1"]);
        let refused = renew_hook(&mut hook, || Err("refused".into()));
        assert_eq!(refused, Err("refused".into()));
        assert_eq!(hook.0, 2, "the old one still works");
    }

    #[test]
    fn the_hot_keys_follow_the_configured_shortcut() {
        use PanicHotkey::{ControlAlt, ControlAltShift, ControlShift};

        let mut keys = HotKeys::default();
        // Each step gives the configured shortcut, the one that another program owns, and the
        // requests to Windows.
        for (configured, foreign, requests) in [
            (ControlAlt, None, &[(ControlAlt, true)][..]),
            (ControlAlt, None, &[]),
            // Windows itself owns this one. The next step tries again.
            (ControlShift, Some(ControlShift), &[(ControlShift, true)]),
            (ControlShift, None, &[(ControlShift, true)]),
            (ControlShift, None, &[]),
            (
                ControlAltShift,
                None,
                &[(ControlShift, false), (ControlAltShift, true)],
            ),
            (ControlAlt, None, &[(ControlAltShift, false)]),
        ] {
            let mut log = Vec::new();
            keys.update(configured, |chord, is_wanted| {
                log.push((chord, is_wanted));
                Some(chord) != foreign
            });
            assert_eq!(log, requests, "{configured:?}");
        }
        assert_eq!(keys.registered, [ControlAlt]);
    }

    #[test]
    fn each_key_name_of_a_browser_has_its_virtual_key_code() {
        for (name, code) in [
            (" ", 0x20),
            ("Space", 0x20),
            ("Backspace", 0x08),
            ("Enter", 0x0D),
            ("Escape", 0x1B),
            ("PageUp", 0x21),
            ("PageDown", 0x22),
            ("End", 0x23),
            ("Home", 0x24),
            ("ArrowLeft", 0x25),
            ("ArrowDown", 0x28),
            ("Insert", 0x2D),
            ("Delete", 0x2E),
            ("F1", 0x70),
            ("F5", 0x74),
            ("f24", 0x87),
            ("Meta", 0x5B),
            ("a", 0x41),
            ("P", 0x50),
            ("7", 0x37),
        ] {
            assert_eq!(parse_key(name), Some(KeyName::VirtualKey(code)), "{name:?}");
        }
        for name in crate::platform::action::BROWSER_KEY_NAMES {
            assert!(
                matches!(parse_key(name), Some(KeyName::VirtualKey(_))),
                "{name:?}"
            );
        }
        for name in ["", "  ", "F0", "F25", "Fn", "Dead", "Unidentified", "\u{7}"] {
            assert_eq!(parse_key(name), None, "{name:?}");
        }
    }

    #[test]
    fn a_character_uses_the_keyboard_layout() {
        use Modifier::{Alt, Control, Shift};

        for character in ['-', '=', '[', ';', '/', '?', '+', '`', 'é', 'ß'] {
            assert_eq!(
                parse_key(&character.to_string()),
                Some(KeyName::Character(character))
            );
        }
        // The layout states which modifiers give the character.
        assert_eq!(shift_state_modifiers(0), Some(vec![]));
        assert_eq!(shift_state_modifiers(1), Some(vec![Shift]));
        // The right Alt key of a European keyboard is Control and Alt.
        assert_eq!(shift_state_modifiers(6), Some(vec![Control, Alt]));
        assert_eq!(shift_state_modifiers(8), None);
    }

    #[test]
    fn a_navigation_key_is_never_the_one_of_the_numeric_keypad() {
        // Home has the scan code E0 47, and 7 on the keypad has 47.
        assert_eq!(with_extended_prefix(0x24, 0x47), 0xE047);
        assert_eq!(with_extended_prefix(0x24, 0xE047), 0xE047);
        assert_eq!(with_extended_prefix(0x0D, 0x1C), 0x1C, "the main Enter key");
        assert_eq!(with_extended_prefix(0x24, 0), 0, "a layout without the key");
    }

    #[test]
    fn only_a_long_text_or_one_with_a_line_break_uses_the_clipboard() {
        assert!(!needs_paste("") && !needs_paste(&"a".repeat(256)));
        assert!(needs_paste(&"a".repeat(257)) && needs_paste("a\nb"));
    }

    #[test]
    fn a_typed_line_break_and_a_typed_tab_are_keys() {
        use TypedInput::{Enter, Tab, Unit};
        let unit = |character: char| Unit(character as u16);
        assert_eq!(
            typed_inputs("a\nb\nc\rd"),
            [
                unit('a'),
                Enter,
                unit('b'),
                Enter,
                unit('c'),
                Enter,
                unit('d')
            ]
        );
        assert_eq!(typed_inputs("\n\n"), [Enter, Enter]);
        assert_eq!(typed_inputs("\t😀"), [Tab, Unit(0xD83D), Unit(0xDE00)]);
        // The name and the password go into two fields.
        assert_eq!(typed_inputs("a\tb"), [unit('a'), Tab, unit('b')]);
        assert_eq!(typed_inputs(""), []);
    }

    #[test]
    fn the_wheel_reaches_only_the_window_under_the_pointer_with_one_setting() {
        // The focused window, the focused desktop application, and the window under the pointer.
        assert!(wheel_can_reach_focus(Some(0)) && wheel_can_reach_focus(Some(1)));
        assert!(!wheel_can_reach_focus(Some(2)));
        // An older Windows has no such setting, and a newer one can have another value.
        assert!(wheel_can_reach_focus(None) && wheel_can_reach_focus(Some(3)));
    }
}
