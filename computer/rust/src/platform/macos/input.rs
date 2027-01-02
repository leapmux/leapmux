//! macOS synthetic input injection (`CGEvent`), `NSPasteboard` save/paste/restore fallback, and a
//! passive `CGEventTap` that watches for the stop shortcut.
//!
//! Never logs typed text or clipboard contents. Unit tests exercise only pure logic
//! and never post live `CGEvent`s or mutate the host clipboard.

use std::ffi::c_void;
use std::sync::Arc;
use std::time::{Duration, Instant};

use crate::backend::BackendError;
use crate::held_inputs::{HeldInput, HeldInputs};
use crate::platform::action::{Button, Modifier, PointerPhase};
use crate::platform::clipboard::ClipboardText;
use crate::platform::macos::bridge::{self, LmxInputMonitor};
use crate::platform::macos::keyboard::{key_stroke, modifier_of, KeyStroke, KeyboardLayout};
use crate::platform::text::type_in_parts;
use crate::platform::tracked_input::InputPort;
use crate::session::InputPermit;
use crate::stop::StopSignal;

/// Custom `CGEventSourceUserData` tag attached to every LeapMux-injected `CGEvent`
/// so the monitor of the stop shortcut ignores our own synthetic events.
pub const LEAPMUX_SYNTHETIC_EVENT_TAG: i64 = 0x4C4D_5843_5553_4531; // "LMXCUSE1"

/// Character threshold above which bulk text entry uses save/paste/restore clipboard fallback.
pub const PASTE_FALLBACK_CHAR_THRESHOLD: usize = 240;

/// The time and the distance in points within which two presses are a double click. The time is
/// the default of macOS. The distance is a little longer than for a mouse,
/// because one pixel of a small viewer covers several points.
const MULTI_CLICK_INTERVAL: Duration = Duration::from_millis(500);
const MULTI_CLICK_DISTANCE: f64 = 8.0;

const K_CG_MOUSE_EVENT_CLICK_STATE: u32 = 1;
const K_CG_EVENT_SOURCE_USER_DATA: u32 = 42;
const K_CG_HID_EVENT_TAP: u32 = 0;
const K_CG_EVENT_MOUSE_MOVED: u32 = 5;

pub(super) const K_CG_EVENT_FLAG_SHIFT: u64 = 0x0002_0000;
const K_CG_EVENT_FLAG_CONTROL: u64 = 0x0004_0000;
pub(super) const K_CG_EVENT_FLAG_ALTERNATE: u64 = 0x0008_0000;
pub(super) const K_CG_EVENT_FLAG_COMMAND: u64 = 0x0010_0000;

#[repr(C)]
#[derive(Clone, Copy, Debug)]
struct CgPoint {
    x: f64,
    y: f64,
}

#[link(name = "CoreFoundation", kind = "framework")]
extern "C" {
    fn CFRelease(cf: *const c_void);
}

#[link(name = "CoreGraphics", kind = "framework")]
extern "C" {
    fn CGEventCreateMouseEvent(
        source: *const c_void,
        mouse_type: u32,
        mouse_cursor_position: CgPoint,
        mouse_button: u32,
    ) -> *mut c_void;
    fn CGEventCreateKeyboardEvent(
        source: *const c_void,
        virtual_key: u16,
        key_down: bool,
    ) -> *mut c_void;
    fn CGEventCreateScrollWheelEvent2(
        source: *const c_void,
        units: u32,
        wheel_count: u32,
        wheel1: i32,
        wheel2: i32,
        wheel3: i32,
    ) -> *mut c_void;
    fn CGEventSetIntegerValueField(event: *mut c_void, field: u32, value: i64);
    fn CGEventSetFlags(event: *mut c_void, flags: u64);
    #[cfg(test)]
    fn CGEventSourceCreate(state_id: i32) -> *mut c_void;
    #[cfg(test)]
    fn CGEventGetFlags(event: *const c_void) -> u64;
    fn CGEventKeyboardSetUnicodeString(
        event: *mut c_void,
        string_length: usize,
        unicode_string: *const u16,
    );
    fn CGEventPost(tap: u32, event: *mut c_void);
}

/// Owned passive `CGEventTap` that watches for the stop shortcut. Its thread presses the stop signal.
pub struct NativeInputMonitor {
    /// Never null. The drop of the monitor comes before the one of `_signal`.
    ptr: *mut LmxInputMonitor,
    /// The bridge has the address of the signal until the drop of the monitor.
    _signal: Box<StopSignal>,
}

/// # Safety
/// `signal` must be the pointer that `NativeInputMonitor` gave to the bridge.
unsafe extern "C" fn press_stop_signal(signal: *const c_void) {
    // SAFETY: The signal lives until the end of the thread that makes this call.
    unsafe { &*signal.cast::<StopSignal>() }.press();
}

impl NativeInputMonitor {
    /// Starts a listen-only `CGEventTap` ignoring events tagged with `LEAPMUX_SYNTHETIC_EVENT_TAG`.
    /// Returns `None` when macOS does not turn it on.
    #[must_use]
    pub fn start(signal: StopSignal) -> Option<Self> {
        Self::with_signal(signal, |context| {
            // SAFETY: Starts a read-only `kCGEventTapOptionListenOnly` tap on a background CFRunLoop
            // thread. `context` is the pointer for `press_stop_signal`, and it lives as long as the
            // monitor.
            unsafe {
                bridge::lmx_macos_input_monitor_start(
                    LEAPMUX_SYNTHETIC_EVENT_TAG,
                    press_stop_signal,
                    context,
                )
            }
        })
    }

    fn with_signal(
        signal: StopSignal,
        create: impl FnOnce(*const c_void) -> *mut LmxInputMonitor,
    ) -> Option<Self> {
        let signal = Box::new(signal);
        let ptr = create(std::ptr::from_ref(&*signal).cast());
        (!ptr.is_null()).then_some(Self {
            ptr,
            _signal: signal,
        })
    }

    /// Creates a monitor without an event tap. `is_off` states what macOS did with the tap.
    #[cfg(test)]
    pub fn synthetic(signal: StopSignal, is_off: bool) -> Self {
        Self::with_signal(signal, |context| {
            // SAFETY: Allocates a monitor that watches nothing, which `Drop` frees. `context` is as in
            // `start`.
            unsafe {
                bridge::lmx_macos_test_input_monitor_create(
                    LEAPMUX_SYNTHETIC_EVENT_TAG,
                    is_off,
                    press_stop_signal,
                    context,
                )
            }
        })
        .expect("the bridge creates the monitor")
    }

    /// Gives an event to the monitor, as its event tap does.
    #[cfg(test)]
    pub fn receive(&self, event: bridge::LmxInputEvent) {
        // SAFETY: The monitor is live.
        unsafe { bridge::lmx_macos_test_input_monitor_receive(self.ptr, event) };
    }

    pub fn set_panic_hotkey(&self, chord: crate::backend::PanicHotkey) {
        // SAFETY: The live monitor stores the chord atomically.
        unsafe { bridge::lmx_macos_input_monitor_set_hotkey(self.ptr, chord as u32) };
    }

    /// Reports whether macOS keeps the event tap off, so that nothing watches for the stop shortcut.
    #[must_use]
    pub fn is_off(&self) -> bool {
        // SAFETY: The monitor is live.
        unsafe { bridge::lmx_macos_input_monitor_is_off(self.ptr) }
    }
}

impl Drop for NativeInputMonitor {
    fn drop(&mut self) {
        // SAFETY: The bridge created the monitor, and it ends once here. No callback uses the signal
        // after the call.
        unsafe { bridge::lmx_macos_input_monitor_stop(self.ptr) };
    }
}

/// Returns true when typing `text` should prefer clipboard save/paste/restore over per-chunk `CGEvent`.
#[must_use]
pub fn should_use_paste_fallback(text: &str) -> bool {
    text.chars().count() > PASTE_FALLBACK_CHAR_THRESHOLD || text.contains('\n')
}

pub(super) fn modifier_flags(modifiers: &[Modifier]) -> u64 {
    modifiers.iter().fold(0, |flags, modifier| {
        flags
            | match modifier {
                Modifier::Control => K_CG_EVENT_FLAG_CONTROL,
                Modifier::Alt => K_CG_EVENT_FLAG_ALTERNATE,
                Modifier::Shift => K_CG_EVENT_FLAG_SHIFT,
                Modifier::Meta => K_CG_EVENT_FLAG_COMMAND,
            }
    })
}

/// The `CGMouseButton`.
const fn button_number(button: Button) -> u32 {
    match button {
        Button::Left => 0,
        Button::Right => 1,
        Button::Middle => 2,
    }
}

/// The `CGEventType` of a press, a release or a drag.
const fn button_event_type(button: Button, phase: PointerPhase) -> u32 {
    let [down, up, drag] = match button {
        Button::Left => [1, 2, 6],
        Button::Right => [3, 4, 7],
        Button::Middle => [25, 26, 27],
    };
    match phase {
        PointerPhase::Down => down,
        PointerPhase::Up => up,
        PointerPhase::Drag => drag,
    }
}

/// Counts the presses of one button that are close in time and distance. macOS counts them only
/// for a real mouse, and an application reads a double click from the count of the event.
#[derive(Debug, Default)]
pub(super) struct ClickCounter {
    last: Option<Press>,
}

#[derive(Debug)]
struct Press {
    button: Button,
    point: (f64, f64),
    at: Instant,
    count: u16,
}

impl ClickCounter {
    /// Returns the count for a new press.
    pub(super) fn press(&mut self, button: Button, point: (f64, f64), now: Instant) -> u16 {
        let is_next = |last: &&Press| {
            last.button == button
                && now.saturating_duration_since(last.at) <= MULTI_CLICK_INTERVAL
                && (point.0 - last.point.0).hypot(point.1 - last.point.1) <= MULTI_CLICK_DISTANCE
        };
        let previous = self.last.as_ref().filter(is_next);
        let count = previous.map_or(1, |last| last.count.saturating_add(1));
        self.last = Some(Press {
            button,
            point,
            at: now,
            count,
        });
        count
    }

    /// Returns the count for the release or the drag of a pressed button, which is the one of its
    /// press.
    pub(super) fn pressed(&self, button: Button) -> u16 {
        let last = self.last.as_ref().filter(|last| last.button == button);
        last.map_or(1, |last| last.count)
    }
}

/// An input that a session sends to macOS.
#[derive(Clone, Copy, Debug, PartialEq)]
pub(super) enum InputEvent {
    Mouse {
        button: Button,
        /// `None` moves the pointer without a pressed button.
        phase: Option<PointerPhase>,
        point: (f64, f64),
        flags: u64,
        clicks: u16,
    },
    /// The distances have the signs of a DOM `WheelEvent`.
    Scroll {
        delta_x: f64,
        delta_y: f64,
        flags: u64,
    },
    Key {
        keycode: u16,
        is_down: bool,
        flags: u64,
    },
}

/// Tags `event`, so that the monitor of the stop shortcut ignores it, and posts it after `configure`.
/// Returns false for a null event, which the system could not create, and without the
/// Accessibility permission. macOS then drops each event, and reports no error.
fn post_tagged(event: *mut c_void, configure: impl FnOnce(*mut c_void)) -> bool {
    if event.is_null() {
        return false;
    }
    // SAFETY: The call only reads the permission of this process.
    let is_accepted = unsafe { bridge::lmx_macos_ax_is_trusted() };
    // SAFETY: `event` is a non-null CGEventRef that this function owns, and it releases it last.
    unsafe {
        if is_accepted {
            CGEventSetIntegerValueField(
                event,
                K_CG_EVENT_SOURCE_USER_DATA,
                LEAPMUX_SYNTHETIC_EVENT_TAG,
            );
            configure(event);
            CGEventPost(K_CG_HID_EVENT_TAP, event);
        }
        CFRelease(event);
    }
    is_accepted
}

/// Sends the input of the sessions. Each thread can use it.
#[derive(Clone)]
pub(super) struct InputSender(Arc<dyn Fn(&InputEvent) -> bool + Send + Sync>);

impl InputSender {
    /// Sends the input to macOS.
    pub(super) fn system() -> Self {
        Self::new(post)
    }

    pub(super) fn new(send: impl Fn(&InputEvent) -> bool + Send + Sync + 'static) -> Self {
        Self(Arc::new(send))
    }

    /// Sends an input of an action. Returns false when the system did not accept it, and after the stop
    /// shortcut.
    pub(super) fn send(&self, permit: &InputPermit, event: &InputEvent) -> bool {
        !permit.is_ended() && (self.0)(event)
    }

    /// Returns the function that releases a held input, which needs no permit.
    pub(super) fn release(&self) -> impl FnMut(HeldInput<'_, u16>) -> bool + Send + 'static {
        let send = Arc::clone(&self.0);
        move |input| {
            send(&match input {
                HeldInput::Key(_, keycode) => InputEvent::Key {
                    keycode: *keycode,
                    is_down: false,
                    flags: 0,
                },
                HeldInput::Button(button, point) => InputEvent::Mouse {
                    button,
                    phase: Some(PointerPhase::Up),
                    point,
                    flags: 0,
                    clicks: 1,
                },
            })
        }
    }
}

/// The input of one action. It sends no event for a modifier of the action, because macOS takes the
/// modifiers of an event from its flags.
pub(super) struct ActionPort<'a> {
    pub(super) sender: &'a InputSender,
    pub(super) permit: &'a InputPermit,
    /// The key that the action presses, on the present keyboard layout.
    pub(super) stroke: Option<KeyStroke>,
    /// The modifiers of the action.
    pub(super) flags: u64,
    pub(super) clicks: Clicks<'a>,
}

/// How an action counts its clicks.
pub(super) enum Clicks<'a> {
    /// A press is the next one of a viewer, who can click twice with two presses.
    OfViewer(&'a mut ClickCounter),
    /// The number of the presses of this action until now.
    OfAction(u16),
}

impl Clicks<'_> {
    fn press(&mut self, button: Button, point: (f64, f64)) -> u16 {
        match self {
            Self::OfViewer(counter) => counter.press(button, point, Instant::now()),
            Self::OfAction(count) => {
                *count += 1;
                *count
            }
        }
    }

    fn pressed(&self, button: Button) -> u16 {
        match self {
            Self::OfViewer(counter) => counter.pressed(button),
            Self::OfAction(count) => *count,
        }
    }
}

impl InputPort for ActionPort<'_> {
    /// The virtual keycode.
    type Code = u16;

    /// macOS posts an event completely, or not at all.
    const FAILED_PRESS_CAN_ARRIVE: bool = false;

    fn key_code(&mut self, _: &str) -> Option<u16> {
        self.stroke.map(|stroke| stroke.keycode)
    }

    fn send_key(&mut self, keycode: &u16, down: bool, held: &HeldInputs<u16>) -> bool {
        let event = InputEvent::Key {
            keycode: *keycode,
            is_down: down,
            flags: key_flags(*keycode, down, self.flags, held),
        };
        self.sender.send(self.permit, &event)
    }

    fn send_pointer(
        &mut self,
        point: (f64, f64),
        button: Button,
        down: Option<bool>,
        held: &HeldInputs<u16>,
    ) -> bool {
        // macOS has another event for a move while a button is down.
        let dragged = || {
            held.buttons()
                .find(|held| *held == button)
                .or_else(|| held.buttons().next())
        };
        let (button, phase, clicks) = match down {
            Some(true) => {
                let clicks = self.clicks.press(button, point);
                (button, Some(PointerPhase::Down), clicks)
            }
            Some(false) => (button, Some(PointerPhase::Up), self.clicks.pressed(button)),
            None => dragged().map_or((button, None, 0), |held| {
                (held, Some(PointerPhase::Drag), self.clicks.pressed(held))
            }),
        };
        let event = InputEvent::Mouse {
            button,
            phase,
            point,
            flags: self.flags | held_flags(held),
            clicks,
        };
        self.sender.send(self.permit, &event)
    }
}

/// Sends an input to the system. Returns false when the system did not accept it.
fn post(event: &InputEvent) -> bool {
    match *event {
        InputEvent::Mouse {
            button,
            phase,
            point: (x, y),
            flags,
            clicks,
        } => {
            let event_type = phase.map_or(K_CG_EVENT_MOUSE_MOVED, |phase| {
                button_event_type(button, phase)
            });
            // SAFETY: The call returns an owned event or null.
            let event = unsafe {
                CGEventCreateMouseEvent(
                    std::ptr::null(),
                    event_type,
                    CgPoint { x, y },
                    button_number(button),
                )
            };
            post_tagged(event, |event| {
                // SAFETY: `post_tagged` passes the live event.
                unsafe {
                    CGEventSetIntegerValueField(
                        event,
                        K_CG_MOUSE_EVENT_CLICK_STATE,
                        i64::from(clicks),
                    );
                    CGEventSetFlags(event, flags);
                }
            })
        }
        InputEvent::Scroll {
            delta_x,
            delta_y,
            flags,
        } => {
            let (vertical, horizontal) = wheel_deltas(delta_x, delta_y);
            // SAFETY: The call returns an owned event or null. The unit 0 is a pixel.
            let event = unsafe {
                CGEventCreateScrollWheelEvent2(std::ptr::null(), 0, 2, vertical, horizontal, 0)
            };
            // SAFETY: `post_tagged` passes the live event.
            post_tagged(event, |event| unsafe { CGEventSetFlags(event, flags) })
        }
        InputEvent::Key {
            keycode,
            is_down,
            flags,
        } => {
            // SAFETY: The call returns an owned event or null.
            let event = unsafe { CGEventCreateKeyboardEvent(std::ptr::null(), keycode, is_down) };
            // SAFETY: `post_tagged` passes the live event.
            post_tagged(event, |event| unsafe { CGEventSetFlags(event, flags) })
        }
    }
}

/// Converts scroll distances with the signs of a DOM `WheelEvent`, where positive is right and
/// down, into the vertical and the horizontal wheel of a `CGEvent`, where positive is up and
/// left.
fn wheel_deltas(delta_x: f64, delta_y: f64) -> (i32, i32) {
    (-delta_y.round() as i32, -delta_x.round() as i32)
}

/// Types `text` in parts, or via `NSPasteboard` save/paste/restore fallback for long/multiline text.
/// Never logs `text`.
///
/// # Errors
/// As `type_in_parts`. The stop shortcut does not end a paste, because the application has the text
/// already.
pub fn post_text_smart(permit: &InputPermit, text: &str) -> Result<bool, BackendError> {
    if should_use_paste_fallback(text) {
        permit.check()?;
        let layout = KeyboardLayout::active();
        let c_text = bridge::to_cstring_lossy(text);
        // The bridge refuses to replace confidential content, so that text goes key by key.
        // SAFETY: `c_text` is a valid C string; saves & restores pasteboard around tagged Cmd+V.
        if key_stroke("v", &[Modifier::Meta], layout.as_ref()).is_some_and(|paste| unsafe {
            bridge::lmx_macos_paste_text_preserving_clipboard(
                c_text.as_ptr(),
                paste.keycode,
                LEAPMUX_SYNTHETIC_EVENT_TAG,
            )
        }) {
            return Ok(true);
        }
    }
    type_in_parts(permit, text, post_unicode_text)
}

/// Types a part of a text as characters, without their keys. Never logs `text`.
#[must_use]
fn post_unicode_text(text: &str) -> bool {
    let units: Vec<_> = text.encode_utf16().collect();
    [true, false].into_iter().all(|is_down| {
        // SAFETY: The call returns an owned event or null.
        let event = unsafe { CGEventCreateKeyboardEvent(std::ptr::null(), 0, is_down) };
        post_tagged(event, |event| {
            // SAFETY: `post_tagged` passes the live keyboard event.
            unsafe { set_unicode_text(event, &units) };
        })
    })
}

/// Sets the literal text of a keyboard event.
///
/// # Safety
/// The caller must supply a live keyboard event.
unsafe fn set_unicode_text(event: *mut c_void, units: &[u16]) {
    // SAFETY: The caller owns the event. The slice lives through the call.
    unsafe {
        // The event can inherit Command from Select All. Literal text uses no modifiers.
        CGEventSetFlags(event, 0);
        CGEventKeyboardSetUnicodeString(event, units.len(), units.as_ptr());
    }
}

/// Copies the text of the bridge, and frees it.
fn take_clipboard(mut raw: bridge::LmxClipboardText) -> ClipboardText {
    let content = ClipboardText {
        text: bridge::cstr_to_string(raw.text),
        is_confidential: raw.concealed,
    };
    // SAFETY: The bridge allocated `raw`, and it is freed once here.
    unsafe { bridge::lmx_free_clipboard_text(&raw mut raw) };
    content
}

/// Reads the text of the clipboard. Never logs the content.
///
/// # Errors
/// Refuses content that its application marked as a secret.
pub fn read_clipboard() -> Result<String, BackendError> {
    // SAFETY: The bridge returns allocated strings, which `take_clipboard` frees.
    let raw = unsafe { bridge::lmx_macos_clipboard_read() };
    take_clipboard(raw).into_readable()
}

/// Writes UTF-8 string content to `NSPasteboard.generalPasteboard`. Never logs the content.
#[must_use]
pub fn write_clipboard(_: &InputPermit, text: &str) -> bool {
    let c_text = bridge::to_cstring_lossy(text);
    // SAFETY: `c_text` is a valid C string.
    unsafe { bridge::lmx_macos_clipboard_write(c_text.as_ptr()) }
}

/// Returns the flags of the modifiers that a session holds down. macOS takes the modifiers of an
/// event from its flags, and not from the keys that are down.
pub(super) fn held_flags(held: &HeldInputs<u16>) -> u64 {
    modifier_flags(&held.modifiers().collect::<Vec<_>>())
}

/// Returns the flags for the press or the release of a key: those of its chord, and those of the
/// held modifiers. A modifier has its own flag while it goes down, and not while it goes up.
fn key_flags(keycode: u16, is_down: bool, chord_flags: u64, held: &HeldInputs<u16>) -> u64 {
    let flags = chord_flags | held_flags(held);
    let own = modifier_of(keycode).map_or(0, |modifier| modifier_flags(&[modifier]));
    if is_down {
        flags | own
    } else {
        flags & !own
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::backend::PanicHotkey;
    use crate::proto::leapmux::v1::RpcErrorReason;

    #[test]
    fn unicode_text_after_select_all_has_no_command_modifier() {
        for down in [true, false] {
            // SAFETY: The test owns the event, never posts it and releases it once.
            let flags = unsafe {
                // kCGEventSourceStatePrivate isolates the test from the session keyboard.
                let source = CGEventSourceCreate(-1);
                assert!(!source.is_null());
                let event = CGEventCreateKeyboardEvent(source, 0, down);
                CFRelease(source);
                assert!(!event.is_null());
                CGEventSetFlags(
                    event,
                    K_CG_EVENT_FLAG_COMMAND
                        | K_CG_EVENT_FLAG_SHIFT
                        | K_CG_EVENT_FLAG_CONTROL
                        | K_CG_EVENT_FLAG_ALTERNATE,
                );
                set_unicode_text(event, &[u16::from(b'x')]);
                let flags = CGEventGetFlags(event);
                CFRelease(event);
                flags
            };
            assert_eq!(flags, 0);
        }
    }

    #[test]
    fn paste_fallback_activates_for_multiline_or_long_text() {
        assert!(!should_use_paste_fallback("short ascii"));
        assert!(should_use_paste_fallback("line1\nline2"));
        assert!(should_use_paste_fallback(
            &"x".repeat(PASTE_FALLBACK_CHAR_THRESHOLD + 1)
        ));
    }

    #[test]
    fn a_scroll_moves_the_content_in_the_direction_of_a_browser() {
        // Down and right in a browser. A positive wheel of macOS turns up and left.
        assert_eq!(wheel_deltas(30.0, 120.0), (-120, -30));
        assert_eq!(wheel_deltas(-30.4, -119.6), (120, 30));
        assert_eq!(wheel_deltas(0.0, 0.0), (0, 0));
    }

    fn clipboard(text: &str, concealed: bool) -> ClipboardText {
        let text = bridge::to_cstring_lossy(text);
        // SAFETY: The C string lives during the call, which reads an item of no pasteboard.
        take_clipboard(unsafe { bridge::lmx_macos_test_clipboard_text(text.as_ptr(), concealed) })
    }

    #[test]
    fn a_copied_secret_never_leaves_the_clipboard() {
        let ordinary = clipboard("hello", false);
        assert_eq!(ordinary.into_readable().unwrap(), "hello");

        let secret = clipboard("hunter2", true);
        assert_eq!(secret.text, "");
        let refused = secret.into_readable().unwrap_err();
        assert_eq!(refused.reason, RpcErrorReason::ComputerHostPaused);
    }

    #[test]
    fn a_paste_restores_every_type_of_the_clipboard() {
        // SAFETY: Copies items that belong to no pasteboard.
        assert!(unsafe { bridge::lmx_macos_test_clipboard_copy_keeps_every_type() });
    }

    #[test]
    fn a_stopped_monitor_has_no_callback_that_still_runs() {
        assert!(crate::test_limit::run_with_limit(|| {
            // SAFETY: The hook drives the callback from a synthetic source, without an event tap.
            unsafe { bridge::lmx_macos_test_input_monitor_stop_waits_for_the_callback() }
        }));
    }

    #[test]
    fn only_a_pressed_key_reaches_the_monitor() {
        const KEY_DOWN: u32 = 10;
        // SAFETY: The hook returns a constant.
        let watched = unsafe { bridge::lmx_macos_test_watched_events() };
        assert_eq!(watched, 1 << KEY_DOWN);
    }

    #[test]
    fn only_the_stop_shortcut_stops_the_control() {
        const ESCAPE: i64 = 0x35;
        const COMMAND: u64 = K_CG_EVENT_FLAG_COMMAND;
        let flags = [
            K_CG_EVENT_FLAG_CONTROL,
            K_CG_EVENT_FLAG_ALTERNATE,
            K_CG_EVENT_FLAG_SHIFT,
            COMMAND,
        ];
        for chord in [
            PanicHotkey::ControlAlt,
            PanicHotkey::ControlShift,
            PanicHotkey::ControlAltShift,
        ] {
            for set in 0..16_usize {
                let is_held = |index: usize| set & (1 << index) != 0;
                // Caps Lock changes no shortcut.
                let mask = (0..4)
                    .filter(|index| is_held(*index))
                    .fold(0x0001_0000, |mask, index| mask | flags[index]);
                let expected = !is_held(3) && chord.matches(is_held(0), is_held(1), is_held(2));
                // SAFETY: The function reads only its arguments.
                let stops = |key| unsafe { bridge::lmx_macos_is_stop_key(key, mask, chord as u32) };
                assert_eq!(stops(ESCAPE), expected, "{chord:?} {set:04b}");
                assert!(!stops(ESCAPE + 1));
            }
        }
    }

    #[test]
    fn only_a_press_by_the_local_user_is_a_local_stop() {
        const KEY_DOWN: u32 = 10;
        const KEY_UP: u32 = 11;
        const ESCAPE: i64 = 0x35;
        let chord = K_CG_EVENT_FLAG_CONTROL | K_CG_EVENT_FLAG_ALTERNATE;
        let stops = |event_type, tag, keycode, flags| {
            let event = bridge::LmxInputEvent {
                event_type,
                tag,
                keycode,
                flags,
            };
            // SAFETY: The function reads only its arguments.
            unsafe { bridge::lmx_macos_is_local_stop(event, LEAPMUX_SYNTHETIC_EVENT_TAG, 0) }
        };
        let own = LEAPMUX_SYNTHETIC_EVENT_TAG;
        assert!(!stops(KEY_DOWN, own, ESCAPE, chord));
        // A real device has the tag 0, and another program can have a tag of its own.
        for tag in [0, own + 1] {
            assert!(stops(KEY_DOWN, tag, ESCAPE, chord));
            assert!(!stops(KEY_DOWN, tag, ESCAPE, 0), "Escape alone");
            assert!(!stops(KEY_DOWN, tag, ESCAPE + 1, chord));
            assert!(!stops(KEY_UP, tag, ESCAPE, chord));
            assert!(!stops(K_CG_EVENT_MOUSE_MOVED, tag, ESCAPE, chord));
        }
    }

    #[test]
    fn a_monitor_presses_the_stop_signal_only_for_the_shortcut_of_the_local_user() {
        const KEY_DOWN: u32 = 10;
        // The end of a monitor waits for its thread.
        crate::test_limit::run_with_limit(|| {
            let signal = StopSignal::new();
            let monitor = NativeInputMonitor::synthetic(signal.clone(), false);
            monitor.set_panic_hotkey(PanicHotkey::ControlShift);
            let permit = signal.permit();
            let escape = |tag, flags| bridge::LmxInputEvent {
                event_type: KEY_DOWN,
                tag,
                keycode: 0x35,
                flags,
            };
            let control = K_CG_EVENT_FLAG_CONTROL;
            monitor.receive(escape(0, control));
            // LeapMux sent this one.
            let chord = control | K_CG_EVENT_FLAG_SHIFT;
            monitor.receive(escape(LEAPMUX_SYNTHETIC_EVENT_TAG, chord));
            assert!(!permit.is_stopped());
            for flags in [K_CG_EVENT_FLAG_ALTERNATE, K_CG_EVENT_FLAG_SHIFT] {
                let permit = signal.permit();
                monitor.receive(escape(0, control | flags));
                assert!(permit.is_stopped(), "{flags:#x}");
            }
        });
    }

    #[test]
    fn a_monitor_reports_that_macos_keeps_its_tap_off() {
        crate::test_limit::run_with_limit(|| {
            for is_off in [false, true] {
                let monitor = NativeInputMonitor::synthetic(StopSignal::new(), is_off);
                assert_eq!(monitor.is_off(), is_off);
            }
        });
    }

    #[test]
    fn close_presses_of_one_button_are_counted() {
        let start = Instant::now();
        let mut counter = ClickCounter::default();
        let mut press = |button, x, millis| {
            counter.press(button, (x, 50.0), start + Duration::from_millis(millis))
        };
        assert_eq!(press(Button::Left, 100.0, 0), 1);
        assert_eq!(press(Button::Left, 104.0, 200), 2);
        assert_eq!(press(Button::Left, 100.0, 700), 3);
        // Too late, too far, or another button.
        assert_eq!(press(Button::Left, 100.0, 1_201), 1);
        assert_eq!(press(Button::Left, 109.0, 1_300), 1);
        assert_eq!(press(Button::Right, 109.0, 1_400), 1);
        assert_eq!(press(Button::Left, 109.0, 1_500), 1);
        assert_eq!(press(Button::Left, 109.0, 1_600), 2);

        assert_eq!(counter.pressed(Button::Left), 2);
        assert_eq!(counter.pressed(Button::Middle), 1);
    }

    #[test]
    fn a_held_modifier_affects_a_click_and_a_key() {
        let mut held = HeldInputs::default();
        assert_eq!(held_flags(&held), 0);
        let (shift, command, letter) = (0x38, 0x37, 0x08);
        assert_eq!(key_flags(shift, true, 0, &held), K_CG_EVENT_FLAG_SHIFT);

        held.key_down("Shift", shift);
        held.key_down("c", letter);
        assert_eq!(held_flags(&held), K_CG_EVENT_FLAG_SHIFT);
        assert_eq!(
            key_flags(letter, true, K_CG_EVENT_FLAG_COMMAND, &held),
            K_CG_EVENT_FLAG_COMMAND | K_CG_EVENT_FLAG_SHIFT
        );
        // The release of a modifier reports the state without it.
        assert_eq!(key_flags(shift, false, 0, &held), 0);
        assert_eq!(key_flags(command, false, 0, &held), K_CG_EVENT_FLAG_SHIFT);
    }

    #[test]
    fn an_input_that_macos_does_not_accept_stays_held() {
        let mut held = HeldInputs::default();
        held.cursor = (100.0, 200.0);
        held.key_down("Meta", 0x37);
        held.key_down("Shift", 0x38);
        held.button_down(Button::Right);
        let sender = InputSender::new(|event| {
            assert!(matches!(
                event,
                InputEvent::Key { is_down: false, .. }
                    | InputEvent::Mouse {
                        button: Button::Right,
                        phase: Some(PointerPhase::Up),
                        point: (100.0, 200.0),
                        ..
                    }
            ));
            !matches!(event, InputEvent::Key { keycode: 0x37, .. })
        });
        held.release_all(sender.release());
        assert_eq!(held.key_names(), ["Meta"]);
        assert_eq!(held.buttons().count(), 0);
        held.release_overdue(InputSender::new(|_| true).release());
        assert!(held.is_empty());
    }
}
