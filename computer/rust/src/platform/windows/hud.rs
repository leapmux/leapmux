//! Windows host-only HUD overlay: a layered, click-through, top-most window that
//! `WDA_EXCLUDEFROMCAPTURE` keeps out of each capture. It shows a Warm Precision border around
//! the work area of the controlled display and a label at the center of its top edge.

#[cfg(target_os = "windows")]
mod drawing;
#[cfg(target_os = "windows")]
mod stack;

use crate::backend::PanicHotkey;
use crate::platform::indicator::IndicatorState;
#[cfg(any(test, target_os = "windows"))]
use crate::platform::indicator::Rect;
use crate::proto::leapmux::computer_ipc::v1::UpdateOverlayRequest;
use crate::proto::leapmux::v1::ComputerDisplay;
#[cfg(target_os = "windows")]
use std::time::{Duration, Instant};

/// Win32 `SetWindowDisplayAffinity` flag excluding a window from DXGI/WGC/GDI screen capture.
pub const WDA_EXCLUDEFROMCAPTURE: u32 = 0x0000_0011;

/// The live HUD window on its own Win32 message loop thread.
#[cfg(target_os = "windows")]
struct NativeWindowsHudWindow {
    /// The window handle. The thread owns the window.
    hwnd: isize,
    is_capture_excluded: bool,
    changes: std::sync::Arc<stack::Changes>,
    /// The visible parts of the last bitmap submitted to Windows.
    painted: Option<Painted>,
    thread: super::message_thread::MessageThread,
}

#[cfg(target_os = "windows")]
impl NativeWindowsHudWindow {
    fn spawn() -> Result<Self, String> {
        use super::message_thread::{register_class, wide, MessageThread, OwnedWindow};
        use windows_sys::Win32::UI::WindowsAndMessaging::{
            CreateWindowExW, SetPropW, SetWindowDisplayAffinity, WS_EX_LAYERED, WS_EX_NOACTIVATE,
            WS_EX_TOOLWINDOW, WS_EX_TOPMOST, WS_EX_TRANSPARENT, WS_POPUP,
        };

        let (thread, handles) = MessageThread::start("lmx-win-hud", || {
            let class_name = wide("LeapMuxComputerHudClass");
            let module = register_class(&class_name, Some(stack::window_proc));
            let not_full_screen = wide("NonRudeHWND");
            // SAFETY: Standard Win32 layered click-through window with
            // `WDA_EXCLUDEFROMCAPTURE`. Each text ends with a NUL and outlives the calls.
            unsafe {
                // Without a title, the window is not in the window list of an agent.
                let hwnd = CreateWindowExW(
                    WS_EX_LAYERED
                        | WS_EX_TRANSPARENT
                        | WS_EX_TOPMOST
                        | WS_EX_TOOLWINDOW
                        | WS_EX_NOACTIVATE,
                    class_name.as_ptr(),
                    std::ptr::null(),
                    WS_POPUP,
                    0,
                    0,
                    0,
                    0,
                    std::ptr::null_mut(),
                    std::ptr::null_mut(),
                    module,
                    std::ptr::null(),
                );
                if hwnd.is_null() {
                    return Err(format!(
                        "Windows created no window for the control indicator: {}",
                        std::io::Error::last_os_error()
                    ));
                }
                let window = OwnedWindow(hwnd);
                // The window can cover the display. Without this property, Windows takes
                // it for a full-screen application and puts the taskbar behind it.
                SetPropW(
                    hwnd,
                    not_full_screen.as_ptr(),
                    std::ptr::without_provenance_mut(1),
                );
                let is_excluded = SetWindowDisplayAffinity(hwnd, WDA_EXCLUDEFROMCAPTURE) != 0;
                let (hooks, changes) = stack::Hooks::install();
                Ok(((hooks, window), (hwnd as isize, is_excluded, changes)))
            }
        })?;
        let (hwnd, is_capture_excluded, changes) = handles;
        Ok(Self {
            hwnd,
            is_capture_excluded,
            changes,
            painted: None,
            thread,
        })
    }

    fn show(&mut self, state: &IndicatorState, area: Rect, scale: f64) -> bool {
        use windows_sys::Win32::UI::WindowsAndMessaging::SWP_SHOWWINDOW;
        let Some(painted) = drawing::show(self.hwnd as _, state, area, scale) else {
            return false;
        };
        self.painted = Some(painted);
        self.set_visibility(SWP_SHOWWINDOW)
    }

    fn is_open(&self) -> bool {
        use windows_sys::Win32::UI::WindowsAndMessaging::IsWindow;
        self.thread.is_running()
            // SAFETY: Windows checks the handle.
            && unsafe { IsWindow(self.hwnd as _) != 0 }
    }

    fn visible(&self) -> bool {
        use windows_sys::Win32::UI::WindowsAndMessaging::IsWindowVisible;
        // SAFETY: Windows checks the handle.
        unsafe { IsWindowVisible(self.hwnd as _) != 0 }
    }

    /// EnumWindows visits top-level windows from front to back. Only a window that
    /// overlaps an edge or the label can obscure the indicator.
    fn covered(&self) -> bool {
        let Some(painted) = &self.painted else {
            return false;
        };
        let mut covered = false;
        let _ = super::accessibility::for_each_visible_window(|hwnd| {
            if hwnd as isize == self.hwnd {
                return false;
            }
            covered = drawing::visible_frame(hwnd).is_some_and(|r| painted.overlaps(r));
            !covered
        });
        covered
    }

    fn hide(&self) {
        use windows_sys::Win32::UI::WindowsAndMessaging::SWP_HIDEWINDOW;

        self.set_visibility(SWP_HIDEWINDOW);
    }

    /// Shows or hides the window and keeps it above fullscreen applications.
    ///
    /// `ShowWindow` cannot do this. Its first call in a process ignores its argument and uses the
    /// `STARTUPINFO` of the program that started the companion. The Worker starts the companion
    /// with a hidden console, so the first control would have no visible indicator.
    fn set_visibility(
        &self,
        visibility: windows_sys::Win32::UI::WindowsAndMessaging::SET_WINDOW_POS_FLAGS,
    ) -> bool {
        use windows_sys::Win32::Foundation::HWND;
        use windows_sys::Win32::UI::WindowsAndMessaging::{
            SetWindowPos, HWND_TOPMOST, SWP_NOACTIVATE, SWP_NOMOVE, SWP_NOSIZE,
        };

        let unchanged = SWP_NOACTIVATE | SWP_NOMOVE | SWP_NOSIZE;
        // SAFETY: The message thread owns the handle. The flags leave its position and size unchanged.
        unsafe {
            SetWindowPos(
                self.hwnd as HWND,
                HWND_TOPMOST,
                0,
                0,
                0,
                0,
                unchanged | visibility,
            ) != 0
        }
    }
}

/// Windows host-only HUD state.
#[derive(Default)]
pub struct WindowsHudOverlay {
    pub state: IndicatorState,
    /// Where the HUD is, or `None` before the first control.
    pub display: Option<ComputerDisplay>,
    #[cfg(target_os = "windows")]
    native: Option<NativeWindowsHudWindow>,
    /// After a failed recreation no window thread is left to receive another event.
    #[cfg(target_os = "windows")]
    retry_at: Option<Instant>,
}

impl WindowsHudOverlay {
    /// Initializes the native `WDA_EXCLUDEFROMCAPTURE` layered HUD window on Windows.
    ///
    /// # Errors
    /// Returns an error if the window cannot be created or capture exclusion is not confirmed.
    #[cfg_attr(
        not(target_os = "windows"),
        expect(
            clippy::unused_self,
            clippy::unnecessary_wraps,
            reason = "only Windows has the window"
        )
    )]
    pub fn ensure_native(&mut self) -> Result<(), String> {
        #[cfg(target_os = "windows")]
        if self.native.as_ref().is_none_or(|window| !window.is_open()) {
            let window = NativeWindowsHudWindow::spawn()?;
            if !window.is_capture_excluded {
                return Err(
                    "Windows cannot hide the control indicator of LeapMux from the picture of the screen. LeapMux needs Windows 10 version 2004 or a later one"
                        .into(),
                );
            }
            self.native = Some(window);
        }
        Ok(())
    }

    /// Shows or hides the HUD on `display`, the one that the session controls.
    pub fn apply(&mut self, req: &UpdateOverlayRequest, display: &ComputerDisplay) {
        if self.state.apply(req) || self.display.as_ref() != Some(display) {
            self.set_display(display);
        }
    }

    /// Moves the HUD to the display that the session controls now.
    pub fn set_display(&mut self, display: &ComputerDisplay) {
        self.display = Some(display.clone());
        self.sync_native();
    }

    #[must_use]
    pub const fn panic_hotkey(&self) -> PanicHotkey {
        self.state.panic_hotkey
    }

    pub fn set_panic_hotkey(&mut self, chord: PanicHotkey) {
        if self.state.panic_hotkey != chord {
            self.state.panic_hotkey = chord;
            self.sync_native();
        }
    }

    pub fn hide(&mut self) {
        self.state.hide();
        self.sync_native();
    }

    /// Normal stacking changes are event-driven. Only failed recovery uses a deadline.
    #[cfg(target_os = "windows")]
    pub fn restore_if_needed(&mut self) {
        self.restore_at(Instant::now());
    }

    #[cfg(target_os = "windows")]
    fn restore_at(&mut self, now: Instant) {
        use std::io::{self, Write};
        if !self.state.visible {
            return;
        }
        let update = if let Some(deadline) = self.retry_at {
            if now < deadline {
                return;
            }
            stack::Update::Redraw
        } else {
            let Some(window) = &self.native else {
                return;
            };
            if window.thread.is_running() {
                let Some(change) = window.changes.take() else {
                    return;
                };
                change
            } else {
                stack::Update::Redraw
            }
        };
        if self.native.as_ref().is_none_or(|window| !window.is_open()) {
            self.native = None;
            if let Err(reason) = self.ensure_native() {
                self.failed(&reason);
                return;
            }
        }
        match self.present(update) {
            Ok(Some(action)) => {
                self.retry_at = None;
                let _ = writeln!(io::stderr(), "leapmux-computer-use: {action}");
            }
            Ok(None) => self.retry_at = None,
            Err(reason) => self.failed(reason),
        }
    }

    #[cfg(target_os = "windows")]
    fn failed(&mut self, reason: &str) {
        use std::io::{self, Write};
        self.retry_at = Some(Instant::now() + Duration::from_secs(2));
        let _ = writeln!(
            io::stderr(),
            "leapmux-computer-use: Windows could not restore the control indicator. {reason}"
        );
    }

    #[cfg(target_os = "windows")]
    fn present(&mut self, update: stack::Update) -> Result<Option<&'static str>, &'static str> {
        use windows_sys::Win32::UI::WindowsAndMessaging::SWP_SHOWWINDOW;
        let Some(display) = &self.display else {
            return Ok(None);
        };
        let Some(window) = &mut self.native else {
            return Ok(None);
        };
        let area = drawing::area(display).ok_or("The monitor has no work area")?;
        let hidden = !window.visible();
        let redraw = update == stack::Update::Redraw;
        if redraw || hidden || drawing::window_area(window.hwnd as _) != Some(area) {
            // UpdateLayeredWindow moves and replaces the bitmap in one operation. Do
            // not hide the window between fullscreen and the ordinary desktop.
            if !window.show(&self.state, area, display.scale_factor) {
                return Err("Windows did not show the new picture");
            }
            return Ok((hidden || redraw).then_some("LeapMux restored the control indicator"));
        }
        if update == stack::Update::Stack && window.covered() {
            if !window.set_visibility(SWP_SHOWWINDOW) {
                return Err("Windows did not raise the window");
            }
            return Ok(Some(
                "Another window covered the control indicator. LeapMux requested the top position",
            ));
        }
        Ok(None)
    }

    #[cfg(all(test, target_os = "windows"))]
    pub(super) fn hide_native_for_test(&self) {
        self.native.as_ref().expect("native indicator").hide();
    }

    #[cfg(all(test, target_os = "windows"))]
    pub(super) fn visible_for_test(&self) -> bool {
        self.native.as_ref().expect("native indicator").visible()
    }

    pub fn destroy(&mut self) {
        self.hide();
        #[cfg(target_os = "windows")]
        {
            self.native = None;
        }
    }

    #[cfg(target_os = "windows")]
    fn sync_native(&mut self) {
        if !self.state.visible {
            if let Some(window) = &self.native {
                self.retry_at = None;
                window.hide();
            }
        } else if let Err(reason) = self.present(stack::Update::Redraw) {
            self.failed(reason);
        } else if self.native.is_some() {
            self.retry_at = None;
        }
    }

    #[cfg(not(target_os = "windows"))]
    #[expect(clippy::unused_self, reason = "only Windows has the window")]
    const fn sync_native(&self) {}
}

#[cfg(any(test, target_os = "windows"))]
fn indicator_area(monitor: Rect, work: Rect, auto_hide: bool, front: Option<Rect>) -> Rect {
    if auto_hide || front == Some(monitor) {
        monitor
    } else {
        work
    }
}

/// Creates the real window on the desktop of the test machine.
#[cfg(all(test, target_os = "windows"))]
#[test]
fn the_indicator_is_visible_from_its_first_use_until_it_is_hidden() {
    crate::test_limit::run_with_limit(|| {
        let mut hud = WindowsHudOverlay::default();
        hud.ensure_native().unwrap();
        let window = |hud: &WindowsHudOverlay| hud.native.as_ref().unwrap().visible();
        assert!(!window(&hud));
        for scale in [1.0, 1.5, 2.0] {
            let display = ComputerDisplay {
                physical_width: 800,
                physical_height: 600,
                scale_factor: scale,
                ..Default::default()
            };
            hud.apply(
                &UpdateOverlayRequest {
                    active_control: true,
                    ..Default::default()
                },
                &display,
            );
            assert!(window(&hud));

            hud.hide();
            assert!(!window(&hud));
            hud.restore_if_needed();
            assert!(!window(&hud));
        }
    });
}

#[cfg(any(test, target_os = "windows"))]
struct Painted {
    area: Rect,
    label: Rect,
    border: i32,
}
#[cfg(any(test, target_os = "windows"))]
impl Painted {
    fn overlaps(&self, window: Rect) -> bool {
        let x = window.x - self.area.x;
        let y = window.y - self.area.y;
        let right = x + window.width;
        let bottom = y + window.height;
        if window.width <= 0
            || window.height <= 0
            || x >= self.area.width
            || y >= self.area.height
            || right <= 0
            || bottom <= 0
        {
            return false;
        }
        x < self.border
            || y < self.border
            || right > self.area.width - self.border
            || bottom > self.area.height - self.border
            || (x < self.label.x + self.label.width
                && self.label.x < right
                && y < self.label.y + self.label.height
                && self.label.y < bottom)
    }
}

#[cfg(test)]
mod geometry_tests {
    use crate::platform::indicator::Rect;
    #[test]
    fn a_window_inside_the_border_does_not_cover_the_indicator() {
        let painted = super::Painted {
            area: Rect {
                x: -1920,
                y: 0,
                width: 1920,
                height: 1032,
            },
            label: Rect {
                x: 790,
                y: 8,
                width: 340,
                height: 28,
            },
            border: 3,
        };
        let touches = |x, y, width, height| {
            painted.overlaps(Rect {
                x,
                y,
                width,
                height,
            })
        };
        // The Windows Run dialog can report a change of stacking order for each key.
        assert!(!touches(-1904, 815, 400, 208));
        assert!(!touches(-1917, 36, 1914, 993));
        assert!(!touches(0, 0, 1920, 1080));
        assert!(!touches(-1920, 1032, 1920, 48));
        assert!(touches(-1918, 100, 10, 30));
        assert!(touches(-3, 100, 10, 30));
        assert!(touches(-600, 2, 300, 60));
        assert!(touches(-1917, 1029, 1, 1));
        assert!(touches(-960, 12, 10, 5));
        assert!(!touches(-960, 12, 0, 0));
    }

    #[test]
    fn the_indicator_uses_the_work_area_of_the_selected_display_unless_the_taskbar_is_hidden() {
        for (monitor, thickness) in [
            (
                Rect {
                    x: 0,
                    y: 0,
                    width: 1920,
                    height: 1080,
                },
                48,
            ),
            (
                Rect {
                    x: -2560,
                    y: -120,
                    width: 2560,
                    height: 1440,
                },
                72,
            ),
        ] {
            let other = Rect {
                x: monitor.x + monitor.width,
                ..monitor
            };
            for work in [
                Rect {
                    height: monitor.height - thickness,
                    ..monitor
                },
                Rect {
                    y: monitor.y + thickness,
                    height: monitor.height - thickness,
                    ..monitor
                },
                Rect {
                    x: monitor.x + thickness,
                    width: monitor.width - thickness,
                    ..monitor
                },
                Rect {
                    width: monitor.width - thickness,
                    ..monitor
                },
            ] {
                assert_eq!(
                    super::indicator_area(monitor, work, false, Some(other)),
                    work
                );
                assert_eq!(
                    super::indicator_area(monitor, work, false, Some(work)),
                    work
                );
                assert_eq!(
                    super::indicator_area(monitor, work, false, Some(monitor)),
                    monitor
                );
                assert_eq!(super::indicator_area(monitor, work, true, None), monitor);
            }
        }
    }
}

#[cfg(all(test, target_os = "windows"))]
#[test]
fn the_indicator_recovers_after_a_failed_recreation_without_another_event() {
    crate::test_limit::run_with_limit(|| {
        let mut hud = WindowsHudOverlay::default();
        hud.apply(
            &UpdateOverlayRequest {
                active_control: true,
                ..Default::default()
            },
            &ComputerDisplay {
                physical_width: 800,
                physical_height: 600,
                scale_factor: 1.,
                ..Default::default()
            },
        );
        hud.failed("The test simulates a failed recreation");
        let deadline = hud.retry_at.unwrap();
        hud.restore_at(deadline.checked_sub(Duration::from_millis(1)).unwrap());
        assert!(hud.native.is_none());
        // A handback during the failure must not cancel the recovery of the next control.
        hud.hide();
        hud.restore_at(deadline);
        assert!(hud.native.is_none());
        hud.apply(
            &UpdateOverlayRequest {
                active_control: true,
                ..Default::default()
            },
            &hud.display.clone().unwrap(),
        );
        hud.restore_at(deadline);
        assert!(hud.visible_for_test());
        assert!(hud.retry_at.is_none());
        hud.hide();
    });
}
