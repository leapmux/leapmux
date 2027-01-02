//! Fast pre/post action framebuffer diffing for Computer Use action verification.

#[cfg(any(target_os = "linux", target_os = "macos", test))]
use std::time::Duration;

use crate::proto::leapmux::v1::{
    ComputerActionEffect, ComputerActionEffectStatus, ComputerDisplay, ComputerRect,
};

/// Threshold percentage above which an action's visual effect is `CONFIRMED`.
const CONFIRMED_CHANGED_PERCENT: f64 = 0.05;

/// How long the comparison after an action waits for a change of the desktop. An application needs
/// a moment for its reaction, and a compositor shows it one frame later.
#[cfg(any(target_os = "linux", target_os = "macos", test))]
pub const EFFECT_LIMIT: Duration = Duration::from_millis(150);

/// How long a desktop without any change must stay the same before an action counts as one without
/// an effect. The first picture of a new window, or of a character from another font, takes longer
/// than an ordinary change.
#[cfg(any(target_os = "linux", target_os = "macos", test))]
pub const NO_EFFECT_TIME: Duration = Duration::from_millis(500);

/// Per-channel delta tolerance to ignore minor subpixel/compression jitter.
const PIXEL_CHANNEL_DELTA_THRESHOLD: u8 = 8;

/// Immutable RGBA8 framebuffer snapshot used for fast pre/post action comparison.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct RgbaFrame {
    pub width: u32,
    pub height: u32,
    /// Tightly packed RGBA pixels (`width * height * 4` bytes).
    pub rgba: Vec<u8>,
}

impl RgbaFrame {
    #[must_use]
    pub fn solid(width: u32, height: u32, rgba_pixel: [u8; 4]) -> Self {
        let count = (width as usize).saturating_mul(height as usize);
        let mut rgba = Vec::with_capacity(count.saturating_mul(4));
        for _ in 0..count {
            rgba.extend_from_slice(&rgba_pixel);
        }
        Self {
            width,
            height,
            rgba,
        }
    }

    pub fn fill_rect(&mut self, x: u32, y: u32, w: u32, h: u32, pixel: [u8; 4]) {
        let max_x = x.saturating_add(w).min(self.width);
        let max_y = y.saturating_add(h).min(self.height);
        for py in y.min(self.height)..max_y {
            for px in x.min(self.width)..max_x {
                let idx = ((py as usize) * (self.width as usize) + (px as usize)) * 4;
                if idx + 4 <= self.rgba.len() {
                    self.rgba[idx..idx + 4].copy_from_slice(&pixel);
                }
            }
        }
    }
}

/// Compares the pictures of the complete `display` from before and after an action.
///
/// The result is UNVERIFIED when a picture is absent, or when its size differs from the size of
/// the display.
#[cfg(any(target_os = "linux", target_os = "windows", test))]
#[must_use]
pub fn action_diff(
    before: Option<RgbaFrame>,
    after: Option<RgbaFrame>,
    display: &ComputerDisplay,
) -> ComputerActionEffect {
    let shows_display = |picture: &RgbaFrame| {
        let is_same = |size, expected| size > 0 && u32::try_from(expected) == Ok(size);
        is_same(picture.width, display.physical_width)
            && is_same(picture.height, display.physical_height)
    };
    match (before.filter(shows_display), after.filter(shows_display)) {
        (Some(before), Some(after)) => compute_action_diff(&before, &after, display),
        _ => ComputerActionEffect {
            status: ComputerActionEffectStatus::Unverified as i32,
            ..Default::default()
        },
    }
}

/// Computes the visual diff between two pictures of the complete `display`. The changed area is
/// in the desktop space, which `ComputerRect` in `computer.proto` defines.
#[must_use]
pub fn compute_action_diff(
    before: &RgbaFrame,
    after: &RgbaFrame,
    display: &ComputerDisplay,
) -> ComputerActionEffect {
    let to_desktop = |area: ComputerRect| {
        let scale_x = display.logical_width / f64::from(after.width);
        let scale_y = display.logical_height / f64::from(after.height);
        ComputerRect {
            x: f64::from(display.origin_x) + area.x * scale_x,
            y: f64::from(display.origin_y) + area.y * scale_y,
            width: area.width * scale_x,
            height: area.height * scale_y,
        }
    };
    if before.width == 0 || before.height == 0 || after.width == 0 || after.height == 0 {
        return ComputerActionEffect {
            status: ComputerActionEffectStatus::None as i32,
            changed_percent: 0.0,
            changed_rect: None,
            ..Default::default()
        };
    }
    if before.width != after.width || before.height != after.height {
        return ComputerActionEffect {
            status: ComputerActionEffectStatus::Confirmed as i32,
            changed_percent: 100.0,
            changed_rect: Some(to_desktop(ComputerRect {
                x: 0.0,
                y: 0.0,
                width: f64::from(after.width),
                height: f64::from(after.height),
            })),
            ..Default::default()
        };
    }
    let total_pixels = (before.width as usize).saturating_mul(before.height as usize);
    let expected_len = total_pixels.saturating_mul(4);
    if before.rgba.len() < expected_len || after.rgba.len() < expected_len || total_pixels == 0 {
        return ComputerActionEffect {
            status: ComputerActionEffectStatus::Unverified as i32,
            changed_percent: 0.0,
            changed_rect: None,
            ..Default::default()
        };
    }

    let mut changed_pixels: usize = 0;
    let mut min_x = u32::MAX;
    let mut min_y = u32::MAX;
    let mut max_x = 0_u32;
    let mut max_y = 0_u32;

    for y in 0..before.height {
        let row_offset = (y as usize) * (before.width as usize) * 4;
        for x in 0..before.width {
            let idx = row_offset + (x as usize) * 4;
            let dr = before.rgba[idx].abs_diff(after.rgba[idx]);
            let dg = before.rgba[idx + 1].abs_diff(after.rgba[idx + 1]);
            let db = before.rgba[idx + 2].abs_diff(after.rgba[idx + 2]);
            if dr > PIXEL_CHANNEL_DELTA_THRESHOLD
                || dg > PIXEL_CHANNEL_DELTA_THRESHOLD
                || db > PIXEL_CHANNEL_DELTA_THRESHOLD
            {
                changed_pixels += 1;
                if x < min_x {
                    min_x = x;
                }
                if y < min_y {
                    min_y = y;
                }
                if x > max_x {
                    max_x = x;
                }
                if y > max_y {
                    max_y = y;
                }
            }
        }
    }

    if changed_pixels == 0 {
        return ComputerActionEffect {
            status: ComputerActionEffectStatus::None as i32,
            changed_percent: 0.0,
            changed_rect: None,
            ..Default::default()
        };
    }

    #[expect(
        clippy::cast_precision_loss,
        reason = "display pixel counts fit in f64"
    )]
    let changed_percent = (changed_pixels as f64 / total_pixels as f64) * 100.0;
    let status = if changed_percent >= CONFIRMED_CHANGED_PERCENT {
        ComputerActionEffectStatus::Confirmed as i32
    } else {
        ComputerActionEffectStatus::Unverified as i32
    };

    ComputerActionEffect {
        status,
        changed_percent,
        changed_rect: Some(to_desktop(ComputerRect {
            x: f64::from(min_x),
            y: f64::from(min_y),
            width: f64::from(max_x - min_x + 1),
            height: f64::from(max_y - min_y + 1),
        })),
        ..Default::default()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// A display at the origin, whose square picture has one pixel for each unit.
    fn display(size: u16) -> ComputerDisplay {
        ComputerDisplay {
            physical_width: size.into(),
            physical_height: size.into(),
            logical_width: size.into(),
            logical_height: size.into(),
            ..Default::default()
        }
    }

    #[test]
    fn the_changed_area_is_in_the_desktop_space() {
        let before = RgbaFrame::solid(200, 200, [10, 10, 10, 255]);
        let mut after = before.clone();
        after.fill_rect(100, 20, 30, 40, [250, 10, 10, 255]);
        // The second display, with two pixels for each unit.
        let display = ComputerDisplay {
            origin_x: 1280,
            origin_y: -50,
            ..display(100)
        };
        let area = |x, y, width, height| {
            Some(ComputerRect {
                x,
                y,
                width,
                height,
            })
        };
        let effect = compute_action_diff(&before, &after, &display);
        assert_eq!(effect.changed_rect, area(1330.0, -40.0, 15.0, 20.0));

        let resized = RgbaFrame::solid(50, 50, [10, 10, 10, 255]);
        let effect = compute_action_diff(&before, &resized, &display);
        assert_eq!(effect.changed_rect, area(1280.0, -50.0, 100.0, 100.0));
    }

    #[test]
    fn an_action_compares_two_pictures_of_the_complete_display() {
        let no_display = display(0);
        let display = ComputerDisplay {
            origin_x: -64,
            ..display(16)
        };
        let before = RgbaFrame::solid(16, 16, [0, 0, 0, 255]);
        let mut after = before.clone();
        after.fill_rect(0, 12, 4, 4, [255; 4]);
        let effect = action_diff(Some(before.clone()), Some(after.clone()), &display);
        assert_eq!(effect.status, ComputerActionEffectStatus::Confirmed as i32);
        assert!((effect.changed_percent - 6.25).abs() < f64::EPSILON);
        assert_eq!(
            effect.changed_rect,
            Some(ComputerRect {
                x: -64.0,
                y: 12.0,
                width: 4.0,
                height: 4.0
            })
        );
        let effect = action_diff(Some(before.clone()), Some(before.clone()), &display);
        assert_eq!(effect.status, ComputerActionEffectStatus::None as i32);

        let wide = || Some(RgbaFrame::solid(32, 16, [0, 0, 0, 255]));
        let empty = || Some(RgbaFrame::solid(0, 0, [0; 4]));
        for (before, after, display) in [
            (None, None, &display),
            (Some(before.clone()), None, &display),
            (None, Some(after.clone()), &display),
            (wide(), Some(after), &display),
            (Some(before), wide(), &display),
            (wide(), wide(), &display),
            (empty(), empty(), &display),
            (empty(), empty(), &no_display),
        ] {
            let effect = action_diff(before, after, display);
            assert_eq!(effect.status, ComputerActionEffectStatus::Unverified as i32);
            assert!(effect.changed_percent.abs() < f64::EPSILON);
            assert!(effect.changed_rect.is_none());
        }
    }

    #[test]
    fn identical_frames_report_none() {
        let a = RgbaFrame::solid(100, 100, [20, 30, 40, 255]);
        let b = a.clone();
        let effect = compute_action_diff(&a, &b, &display(100));
        assert_eq!(effect.status, ComputerActionEffectStatus::None as i32);
        assert!(effect.changed_percent.abs() < f64::EPSILON);
        assert!(effect.changed_rect.is_none());
    }

    #[test]
    fn sub_threshold_noise_is_ignored() {
        let a = RgbaFrame::solid(100, 100, [20, 30, 40, 255]);
        let b = RgbaFrame::solid(100, 100, [24, 33, 45, 255]);
        let effect = compute_action_diff(&a, &b, &display(100));
        assert_eq!(effect.status, ComputerActionEffectStatus::None as i32);
    }

    #[test]
    fn changed_region_reports_confirmed_and_exact_bounds() {
        let a = RgbaFrame::solid(100, 100, [10, 10, 10, 255]);
        let mut b = a.clone();
        b.fill_rect(20, 30, 10, 15, [250, 10, 10, 255]);
        let effect = compute_action_diff(&a, &b, &display(100));
        assert_eq!(effect.status, ComputerActionEffectStatus::Confirmed as i32);
        assert!((effect.changed_percent - 1.5).abs() < 1e-6);
        let rect = effect.changed_rect.unwrap();
        assert!((rect.x - 20.0).abs() < f64::EPSILON);
        assert!((rect.y - 30.0).abs() < f64::EPSILON);
        assert!((rect.width - 10.0).abs() < f64::EPSILON);
        assert!((rect.height - 15.0).abs() < f64::EPSILON);
    }

    #[test]
    fn tiny_single_pixel_change_reports_unverified() {
        let a = RgbaFrame::solid(100, 100, [10, 10, 10, 255]);
        let mut b = a.clone();
        b.fill_rect(5, 5, 1, 1, [250, 250, 250, 255]);
        let effect = compute_action_diff(&a, &b, &display(100));
        assert_eq!(effect.status, ComputerActionEffectStatus::Unverified as i32);
        assert!((effect.changed_percent - 0.01).abs() < 1e-6);
    }
}
