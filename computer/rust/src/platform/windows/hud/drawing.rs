//! Windows expects premultiplied BGRA pixels in a top-down device-independent bitmap.

use super::Painted;
use crate::platform::indicator::{Font, Indicator, IndicatorState, Lettering, Rect, Weight};
use crate::proto::leapmux::v1::ComputerDisplay;
use std::ptr::{null, null_mut, NonNull};
use windows_sys::Win32::Foundation::{HWND, POINT, SIZE};
use windows_sys::Win32::Graphics::Gdi::{
    CreateCompatibleDC, CreateDIBSection, CreateFontW, DeleteDC, DeleteObject, ExtTextOutW,
    GdiFlush, GetMonitorInfoW, GetTextExtentExPointW, MonitorFromPoint, SelectObject, SetBkColor,
    SetTextColor, AC_SRC_ALPHA, ANTIALIASED_QUALITY, BITMAPINFO, BITMAPINFOHEADER, BLENDFUNCTION,
    CLIP_DEFAULT_PRECIS, DEFAULT_CHARSET, DIB_RGB_COLORS, FF_SWISS, HDC, MONITORINFO,
    MONITOR_DEFAULTTONULL, OUT_DEFAULT_PRECIS,
};
use windows_sys::Win32::UI::WindowsAndMessaging::{UpdateLayeredWindow, ULW_ALPHA};

/// Temporarily selects a 32-bit bitmap into the memory DC.
fn bitmap(dc: HDC, size: SIZE, draw: impl FnOnce(NonNull<u32>) -> bool) -> bool {
    // SAFETY: The dimensions are positive pixel counts. A top-down 32-bit DIB has no
    // padding. The callback uses the pixels only until the original bitmap is restored.
    unsafe {
        let mut info: BITMAPINFO = std::mem::zeroed();
        info.bmiHeader.biSize = std::mem::size_of::<BITMAPINFOHEADER>() as u32;
        info.bmiHeader.biWidth = size.cx;
        info.bmiHeader.biHeight = -size.cy;
        info.bmiHeader.biPlanes = 1;
        info.bmiHeader.biBitCount = 32;
        let mut pixels = null_mut();
        let dib = CreateDIBSection(
            dc,
            &raw const info,
            DIB_RGB_COLORS,
            &raw mut pixels,
            null_mut(),
            0,
        );
        if dib.is_null() {
            return false;
        }
        let Some(pixels) = NonNull::new(pixels.cast::<u32>()) else {
            DeleteObject(dib);
            return false;
        };
        let previous = SelectObject(dc, dib);
        let ok = !previous.is_null() && draw(pixels);
        SelectObject(dc, previous);
        DeleteObject(dib);
        ok
    }
}

struct SystemFont(HDC);

impl Lettering for SystemFont {
    fn run(&self, text: &str, weight: Weight, font: Font, pixels: Option<&mut [u32]>) -> i32 {
        if text.is_empty() {
            return 0;
        }
        let dc = self.0;
        let units: Vec<u16> = text.encode_utf16().collect();
        let mut advances = vec![0; units.len()];
        let face = super::super::message_thread::wide("Segoe UI");
        // SAFETY: The memory DC lives for the whole call. The font name ends in NUL, and
        // the text and advances have one entry per UTF-16 unit. Restore the old font before
        // deleting the new one. GdiFlush finishes all writes before the read of the DIB.
        unsafe {
            let handle = CreateFontW(
                -(font.size.round() as i32),
                0,
                0,
                0,
                weight as i32,
                0,
                0,
                0,
                DEFAULT_CHARSET.into(),
                OUT_DEFAULT_PRECIS.into(),
                CLIP_DEFAULT_PRECIS.into(),
                ANTIALIASED_QUALITY.into(),
                FF_SWISS.into(),
                face.as_ptr(),
            );
            if handle.is_null() {
                return 0;
            }
            let previous = SelectObject(dc, handle);
            let mut size = SIZE { cx: 0, cy: 0 };
            let measured = !previous.is_null()
                && GetTextExtentExPointW(
                    dc,
                    units.as_ptr(),
                    units.len() as i32,
                    i32::MAX,
                    null_mut(),
                    advances.as_mut_ptr(),
                    &raw mut size,
                ) != 0;
            // GDI takes integral advances. Round the accumulated tracking so that the
            // fraction of a pixel per character is not lost.
            let mut x = 0;
            for (i, advance) in advances.iter_mut().enumerate() {
                let next = *advance + (f64::from(i as u32 + 1) * font.tracking).round() as i32;
                *advance = next - x;
                x = next;
            }
            let drawn = measured
                && x > 0
                && pixels.is_none_or(|buffer| {
                    let dimensions = SIZE {
                        cx: x,
                        cy: font.height,
                    };
                    buffer.len() == (x * font.height) as usize
                        && bitmap(dc, dimensions, |bits| {
                            bits.as_ptr().write_bytes(0, buffer.len());
                            SetBkColor(dc, 0);
                            SetTextColor(dc, 0x00ff_ffff);
                            if ExtTextOutW(
                                dc,
                                0,
                                (font.height - size.cy) / 2,
                                0,
                                null(),
                                units.as_ptr(),
                                units.len() as u32,
                                advances.as_ptr(),
                            ) == 0
                                || GdiFlush() == 0
                            {
                                return false;
                            }
                            bits.as_ptr()
                                .copy_to_nonoverlapping(buffer.as_mut_ptr(), buffer.len());
                            true
                        })
                });
            SelectObject(dc, previous);
            DeleteObject(handle);
            if drawn {
                x
            } else {
                0
            }
        }
    }
}

fn rectangle(r: windows_sys::Win32::Foundation::RECT) -> Rect {
    Rect {
        x: r.left,
        y: r.top,
        width: r.right - r.left,
        height: r.bottom - r.top,
    }
}

pub(super) fn window_area(hwnd: HWND) -> Option<Rect> {
    use windows_sys::Win32::UI::WindowsAndMessaging::GetWindowRect;
    // SAFETY: The OS checks the handle and writes the rectangle on success.
    unsafe {
        let mut area = std::mem::zeroed();
        (GetWindowRect(hwnd, &raw mut area) != 0).then(|| rectangle(area))
    }
}

/// GetWindowRect includes the invisible resize margin. DWM gives the visible frame.
pub(super) fn visible_frame(hwnd: HWND) -> Option<Rect> {
    use windows_sys::Win32::Foundation::RECT;
    use windows_sys::Win32::Graphics::Dwm::{DwmGetWindowAttribute, DWMWA_EXTENDED_FRAME_BOUNDS};
    // SAFETY: Windows validates the handle and writes a RECT on success.
    unsafe {
        let mut frame: RECT = std::mem::zeroed();
        if DwmGetWindowAttribute(
            hwnd,
            DWMWA_EXTENDED_FRAME_BOUNDS as u32,
            (&raw mut frame).cast(),
            std::mem::size_of::<RECT>() as u32,
        ) >= 0
        {
            return Some(rectangle(frame));
        }
    }
    window_area(hwnd)
}

/// A focused taskbar can stay above every ordinary topmost window, even after Start
/// closes. Keep all four edges inside this monitor's work area while it is reserved.
pub(super) fn area(display: &ComputerDisplay) -> Option<Rect> {
    use windows::Win32::UI::Shell::{SHAppBarMessage, ABM_GETSTATE, ABS_AUTOHIDE, APPBARDATA};
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        GetDesktopWindow, GetForegroundWindow, GetShellWindow,
    };
    let origin = POINT {
        x: display.origin_x,
        y: display.origin_y,
    };
    let mut data = APPBARDATA {
        cbSize: std::mem::size_of::<APPBARDATA>() as u32,
        ..Default::default()
    };
    // SAFETY: Both structures specify their size. The shell and the monitor queries
    // use their addresses only for the duration of the calls.
    unsafe {
        let mut monitor: MONITORINFO = std::mem::zeroed();
        monitor.cbSize = std::mem::size_of::<MONITORINFO>() as u32;
        if GetMonitorInfoW(
            MonitorFromPoint(origin, MONITOR_DEFAULTTONULL),
            &raw mut monitor,
        ) == 0
        {
            return None;
        }
        let front = GetForegroundWindow();
        let application =
            if front.is_null() || front == GetDesktopWindow() || front == GetShellWindow() {
                None
            } else {
                window_area(front)
            };
        let auto_hide = SHAppBarMessage(ABM_GETSTATE, &raw mut data) & ABS_AUTOHIDE as usize != 0;
        Some(super::indicator_area(
            rectangle(monitor.rcMonitor),
            rectangle(monitor.rcWork),
            auto_hide,
            application,
        ))
    }
}

pub(super) fn show(hwnd: HWND, state: &IndicatorState, area: Rect, scale: f64) -> Option<Painted> {
    let origin = POINT {
        x: area.x,
        y: area.y,
    };
    let size = SIZE {
        cx: area.width,
        cy: area.height,
    };
    // SAFETY: Windows validates the window handle. All structures outlive their calls.
    // The DC belongs to this function and the surface has cx * cy pixels.
    unsafe {
        let dc = CreateCompatibleDC(null_mut());
        if dc.is_null() {
            return None;
        }
        let image = Indicator::render(
            state,
            (size.cx, size.cy),
            scale,
            (0, 0),
            &SystemFont(dc),
            true,
        );
        let painted = image.and_then(|image| {
            bitmap(dc, size, |bits| {
                let width = size.cx as usize;
                let height = size.cy as usize;
                let pixels = std::slice::from_raw_parts_mut(bits.as_ptr(), width * height);
                let [r, g, b] = image.accent;
                let color = u32::from_be_bytes([255, r, g, b]);
                let border = image.border as usize;
                for (i, row) in pixels.chunks_exact_mut(width).enumerate() {
                    if i < border || i >= height - border {
                        row.fill(color);
                    } else {
                        row[..border].fill(color);
                        row[border..width - border].fill(0);
                        row[width - border..].fill(color);
                    }
                }
                let label = image.label;
                let start = label.y as usize * width + label.x as usize;
                for (row, source) in pixels[start..]
                    .chunks_mut(width)
                    .zip(image.pixels.chunks_exact(label.width as usize))
                {
                    row[..source.len()].copy_from_slice(source);
                }
                let blend = BLENDFUNCTION {
                    BlendOp: 0,
                    BlendFlags: 0,
                    SourceConstantAlpha: 255,
                    AlphaFormat: AC_SRC_ALPHA as u8,
                };
                let zero = POINT { x: 0, y: 0 };
                UpdateLayeredWindow(
                    hwnd,
                    null_mut(),
                    &raw const origin,
                    &raw const size,
                    dc,
                    &raw const zero,
                    0,
                    &raw const blend,
                    ULW_ALPHA,
                ) != 0
            })
            .then_some(Painted {
                area,
                border: image.border,
                label: image.label,
            })
        });
        DeleteDC(dc);
        painted
    }
}
