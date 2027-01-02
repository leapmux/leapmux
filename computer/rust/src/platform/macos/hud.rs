//! The control indicator of macOS: a click-through window with a border around the controlled
//! display and a pill that gives the controller and the stop shortcut.
//!
//! A capture leaves out each window of the companion itself, so the indicator is visible only on
//! the host.

use std::time::{Duration, Instant};

use crate::backend::PanicHotkey;
use crate::platform::indicator::{Font, Indicator, IndicatorState, Lettering, Weight};
use crate::platform::macos::bridge::{self, LmxHudWindow};
use crate::proto::leapmux::computer_ipc::v1::UpdateOverlayRequest;
use crate::proto::leapmux::v1::{ComputerDisplay, ComputerRect};

/// The time that the main thread has to put the indicator on the screen.
const SHOW_LIMIT: Duration = Duration::from_secs(5);

/// Returns the area of a display in the space of AppKit: points with y upward, from the bottom
/// left corner of the primary display. The desktop space has y downward from the top left one.
#[must_use]
pub fn indicator_area(display: &ComputerDisplay, displays: &[ComputerDisplay]) -> ComputerRect {
    let primary = displays
        .iter()
        .find(|other| other.primary)
        .unwrap_or(display);
    ComputerRect {
        x: f64::from(display.origin_x),
        y: primary.logical_height - f64::from(display.origin_y) - display.logical_height,
        width: display.logical_width,
        height: display.logical_height,
    }
}

struct SystemFont;
impl Lettering for SystemFont {
    fn run(&self, text: &str, weight: Weight, font: Font, pixels: Option<&mut [u32]>) -> i32 {
        let text = bridge::to_cstring_lossy(text);
        let (pointer, count) = pixels.map_or((std::ptr::null_mut(), 0), |buffer| {
            (buffer.as_mut_ptr(), buffer.len())
        });
        // SAFETY: The string and the optional pixel buffer outlive this synchronous call.
        unsafe {
            bridge::lmx_macos_hud_letters(
                text.as_ptr(),
                weight == Weight::Semibold,
                font.size,
                font.tracking,
                font.height,
                pointer,
                count,
            )
        }
    }
}

/// The control indicator, and what it shows.
pub struct MacHudOverlay {
    state: IndicatorState,
    area: ComputerRect,
    scale: f64,
    /// Since when the indicator must be on the screen, or `None` while it is hidden.
    shown_since: Option<Instant>,
    native: *mut LmxHudWindow,
}

impl MacHudOverlay {
    #[must_use]
    pub fn new() -> Self {
        // SAFETY: Returns an owned indicator, which `Drop` destroys. It opens no window yet.
        Self::with_native(unsafe { bridge::lmx_macos_hud_create() })
    }

    /// Creates an indicator that draws nothing. `native_state` returns what it would show.
    #[cfg(test)]
    #[must_use]
    pub fn synthetic() -> Self {
        // SAFETY: Returns an owned indicator without a window, which `Drop` destroys.
        Self::with_native(unsafe { bridge::lmx_macos_test_hud_create() })
    }

    fn with_native(native: *mut LmxHudWindow) -> Self {
        Self {
            state: IndicatorState::default(),
            area: ComputerRect::default(),
            scale: 1.,
            shown_since: None,
            native,
        }
    }

    /// Shows or hides the indicator on the display with the area `area`.
    pub fn apply(&mut self, req: &UpdateOverlayRequest, area: ComputerRect, scale: f64) {
        self.state.apply(req);
        self.area = area;
        self.scale = scale;
        self.shown_since = self
            .state
            .visible
            .then(|| self.shown_since.unwrap_or_else(Instant::now));
        self.sync_native();
    }

    /// Moves the indicator to the display that the session controls now.
    pub fn set_area(&mut self, area: ComputerRect, scale: f64) {
        self.area = area;
        self.scale = scale;
        self.sync_native();
    }

    /// The shortcut that stops the control now.
    #[must_use]
    pub const fn panic_hotkey(&self) -> PanicHotkey {
        self.state.panic_hotkey
    }

    pub fn set_panic_hotkey(&mut self, chord: PanicHotkey) {
        self.state.panic_hotkey = chord;
        self.sync_native();
    }

    /// Hides the indicator when the session ends or pauses.
    pub fn hide(&mut self) {
        self.shown_since = None;
        self.state.hide();
        self.sync_native();
    }

    /// Reports whether the indicator must be on the screen for longer than `SHOW_LIMIT` and is
    /// not there. The local user then cannot see that somebody controls the desktop.
    #[must_use]
    pub fn is_missing(&self, now: Instant) -> bool {
        self.shown_since
            .is_some_and(|since| now.saturating_duration_since(since) >= SHOW_LIMIT)
            // SAFETY: `self.native` lives until `Drop`.
            && !unsafe { bridge::lmx_macos_hud_is_shown(self.native) }
    }

    fn sync_native(&self) {
        if self.shown_since.is_none() {
            // SAFETY: `self.native` lives until `Drop`.
            unsafe { bridge::lmx_macos_hud_hide(self.native) };
            return;
        }
        let size = (
            (self.area.width * self.scale).round() as i32,
            (self.area.height * self.scale).round() as i32,
        );
        // AppKit knows the work area and the notch only on the main thread. The view adds
        // that inset when it draws the picture.
        let Some(image) =
            Indicator::render(&self.state, size, self.scale, (0, 0), &SystemFont, true)
        else {
            // SAFETY: The handle lives until Drop. Keep the missing-indicator timer running.
            unsafe { bridge::lmx_macos_hud_hide(self.native) };
            return;
        };
        let picture = bridge::LmxHudPicture {
            scale: self.scale,
            border: image.border,
            accent: image.accent,
            x: image.label.x,
            y: image.label.y,
            width: image.label.width,
            height: image.label.height,
            pixels: image.pixels.as_ptr(),
        };
        let text = bridge::to_cstring_lossy(&image.text);
        // SAFETY: `self.native` lives until `Drop`, and the call copies the text and pixels.
        unsafe {
            bridge::lmx_macos_hud_show(
                self.native,
                self.area.x,
                self.area.y,
                self.area.width,
                self.area.height,
                self.state.private_entry,
                text.as_ptr(),
                &raw const picture,
            );
        }
    }
}

impl Drop for MacHudOverlay {
    fn drop(&mut self) {
        // SAFETY: The bridge created `self.native`, and nothing uses it after this line. The
        // queued updates own a reference of their own.
        unsafe { bridge::lmx_macos_hud_destroy(self.native) };
    }
}

/// What the stand-in for the window shows, after each earlier update.
#[cfg(test)]
#[derive(Clone, Debug, PartialEq)]
pub struct NativeHudState {
    pub visible: bool,
    pub can_hide: bool,
    pub text: String,
    pub area: ComputerRect,
    /// The window takes no mouse event, no other process reads it, and Accessibility skips it.
    pub is_isolated: bool,
}

#[cfg(test)]
impl MacHudOverlay {
    /// Makes the window disappear, as when the main thread never showed it.
    pub fn lose_window(&mut self) {
        // SAFETY: `self.native` lives until `Drop`.
        unsafe { bridge::lmx_macos_hud_hide(self.native) };
        let _ = self.native_state();
        self.shown_since = Instant::now().checked_sub(SHOW_LIMIT);
    }

    #[must_use]
    pub fn native_state(&self) -> NativeHudState {
        // SAFETY: `self.native` is an indicator of `synthetic`, which lives until `Drop`.
        let raw = unsafe { bridge::lmx_macos_test_hud_state(self.native) };
        let state = NativeHudState {
            visible: raw.visible,
            can_hide: raw.can_hide,
            text: bridge::cstr_to_string(raw.text),
            area: ComputerRect {
                x: raw.x,
                y: raw.y,
                width: raw.width,
                height: raw.height,
            },
            is_isolated: !raw.takes_mouse_events && !raw.is_shared && !raw.is_accessible,
        };
        // SAFETY: The bridge allocated the text, and it is freed once here.
        unsafe { bridge::lmx_free_string(raw.text) };
        state
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const AREA: ComputerRect = ComputerRect {
        x: 1512.0,
        y: -98.0,
        width: 1920.0,
        height: 1080.0,
    };

    fn control(label: &str) -> UpdateOverlayRequest {
        UpdateOverlayRequest {
            active_control: true,
            controller_label: label.into(),
            ..Default::default()
        }
    }

    #[test]
    fn the_indicator_outlives_its_queued_updates_and_closes_its_window_once() {
        // SAFETY: The hook uses a queue of its own and a stand-in for the window.
        assert!(unsafe { bridge::lmx_macos_test_hud_outlives_its_queued_updates() });
    }

    #[test]
    fn the_indicator_takes_no_click_and_no_other_process_sees_it() {
        let mut hud = MacHudOverlay::synthetic();
        hud.apply(&control("Claude"), AREA, 1.);
        let state = hud.native_state();
        assert!(state.visible && state.is_isolated, "{state:?}");
        assert_eq!(state.area, AREA);
        assert_eq!(state.text, "LeapMux · Claude in control ⌃⌥Esc to stop");

        hud.hide();
        assert!(!hud.native_state().visible);
    }

    #[test]
    fn hide_others_must_leave_the_indicator_visible() {
        let mut hud = MacHudOverlay::synthetic();
        hud.apply(&control("Agent"), AREA, 1.);
        let state = hud.native_state();
        assert!(state.visible && !state.can_hide, "{state:?}");
    }

    #[test]
    fn a_visible_indicator_shows_a_new_stop_shortcut() {
        let mut hud = MacHudOverlay::synthetic();
        hud.set_panic_hotkey(PanicHotkey::ControlShift);
        assert!(!hud.native_state().visible);
        hud.apply(&control(""), AREA, 1.);
        hud.set_panic_hotkey(PanicHotkey::ControlAltShift);
        assert_eq!(
            hud.native_state().text,
            "LeapMux · Agent in control ⌃⌥⇧Esc to stop"
        );
    }

    #[test]
    fn an_indicator_that_does_not_appear_is_missing() {
        let mut hud = MacHudOverlay::synthetic();
        let later = Instant::now() + SHOW_LIMIT + Duration::from_secs(1);
        assert!(!hud.is_missing(later), "a hidden indicator is not missing");
        hud.apply(&control(""), AREA, 1.);
        assert!(!hud.is_missing(Instant::now()));
        let _ = hud.native_state();
        assert!(!hud.is_missing(later), "the main thread showed it");
        hud.lose_window();
        assert!(hud.is_missing(later));
    }

    #[test]
    fn the_indicator_covers_a_display_on_each_side_of_the_primary_one() {
        let display = |origin_x, origin_y, width, height, primary| ComputerDisplay {
            origin_x,
            origin_y,
            logical_width: width,
            logical_height: height,
            primary,
            ..Default::default()
        };
        let displays = [
            display(0, 0, 1512.0, 982.0, true),
            display(1512, 0, 1920.0, 1080.0, false),
            display(-1440, -900, 1440.0, 900.0, false),
        ];
        let areas = displays
            .each_ref()
            .map(|display| indicator_area(display, &displays));
        assert_eq!(
            areas.map(|area| (area.x, area.y)),
            [
                (0.0, 0.0),
                // Its top edge is level with the primary display, and it is 98 points higher.
                (1512.0, -98.0),
                (-1440.0, 982.0),
            ]
        );
        assert_eq!((areas[1].width, areas[1].height), (1920.0, 1080.0));
    }
}
