//! What the local control indicator shows. Nothing here depends on the operating system.

use crate::backend::PanicHotkey;
use crate::proto::leapmux::computer_ipc::v1::UpdateOverlayRequest;

#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct IndicatorState {
    pub visible: bool,
    pub private_entry: bool,
    pub controller_label: String,
    pub panic_hotkey: PanicHotkey,
}

impl IndicatorState {
    /// Returns whether the indicator needs to change.
    pub fn apply(&mut self, req: &UpdateOverlayRequest) -> bool {
        let visible = req.active_control || req.private_entry;
        if self.visible == visible
            && self.private_entry == req.private_entry
            && self.controller_label == req.controller_label
        {
            return false;
        }
        self.visible = visible;
        self.controller_label.clone_from(&req.controller_label);
        self.private_entry = req.private_entry;
        true
    }

    pub const fn hide(&mut self) {
        self.visible = false;
        self.private_entry = false;
    }

    fn title(&self, who: &str) -> String {
        if self.private_entry {
            "LeapMux · Private Entry".into()
        } else {
            format!("LeapMux · {who} in control")
        }
    }

    /// Keep the shortcut readable even when the name is long. On a very narrow display
    /// drop the instructions before giving up the chord itself.
    fn fit(&self, space: i32, measure: impl Fn(&str, Weight) -> i32) -> (String, String) {
        let name = self.controller_label.trim();
        let name = if name.is_empty() { "Agent" } else { name };
        let key = self.panic_hotkey.key_names();
        let mut shortcut = format!("{key} to stop");
        let minimum = measure(&self.title("…"), Weight::Semibold);
        if minimum + measure(&shortcut, Weight::Regular) > space {
            key.clone_into(&mut shortcut);
        }
        let available = space - measure(&shortcut, Weight::Regular);
        let width = |s: &str| measure(s, Weight::Semibold);
        if available < minimum {
            return (ellipsize("LeapMux", available, width), shortcut);
        }
        let who = ellipsize(name, available, |s| width(&self.title(s)));
        (self.title(&who), shortcut)
    }
}

fn ellipsize(text: &str, space: i32, measure: impl Fn(&str) -> i32) -> String {
    if measure(text) <= space {
        return text.to_owned();
    }
    if measure("…") > space {
        return String::new();
    }
    let ends: Vec<_> = text.char_indices().map(|(i, _)| i).collect();
    let count = ends.partition_point(|&i| measure(&format!("{}…", &text[..i])) <= space);
    format!("{}…", &text[..ends[count - 1]])
}

pub mod theme {
    include!(concat!(env!("OUT_DIR"), "/indicator.rs"));
}

#[derive(Clone, Copy, PartialEq, Eq)]
pub enum Weight {
    Regular = 400,
    Semibold = 600,
}

/// A text run in the system font. The native renderer returns the width in pixels.
/// When the caller supplies a buffer, draw white on black in 32-bit pixels, centered
/// vertically. Only the intensity of the first channel matters.
pub trait Lettering {
    fn run(&self, text: &str, weight: Weight, font: Font, pixels: Option<&mut [u32]>) -> i32;
}

#[derive(Clone, Copy)]
pub struct Font {
    pub size: f64,
    pub tracking: f64,
    pub height: i32,
}

/// Pixel coordinates relative to the top left of the selected display.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Rect {
    pub x: i32,
    pub y: i32,
    pub width: i32,
    pub height: i32,
}

pub struct Indicator {
    pub border: i32,
    pub accent: [u8; 3],
    pub label: Rect,
    /// Pixels in premultiplied ARGB order, with blue in the low byte.
    pub pixels: Vec<u32>,
    #[cfg(any(test, target_os = "macos"))]
    pub text: String,
}

impl Indicator {
    /// The work area and the safe area both start at the top edge. A menu bar beside a
    /// notch occupies the same strip, so only the larger inset counts.
    pub fn render(
        state: &IndicatorState,
        size: (i32, i32),
        scale: f64,
        insets: (i32, i32),
        letters: &impl Lettering,
        translucent: bool,
    ) -> Option<Self> {
        let scale = if scale.is_finite() {
            scale.clamp(1., 5.)
        } else {
            1.
        };
        let px = |points: f64| (points * scale).round() as i32;
        let (width, height) = size;
        let border = px(3.);
        let gap = px(8.);
        let padding = px(12.) + px(1.);
        let dot = px(8.);
        let h = px(28.);
        let space = width.saturating_sub(2 * (border + padding) + dot + gap);
        if space <= 0 || height < h + 2 * border {
            return None;
        }
        let font = Font {
            size: theme::FONT_SIZE * scale,
            tracking: theme::TRACKING * theme::FONT_SIZE * scale,
            height: h,
        };
        let measure = |s: &str, weight| letters.run(s, weight, font, None);
        let (title, shortcut) = state.fit(space - gap, measure);
        let key_width = measure(&shortcut, Weight::Regular);
        if key_width <= 0 || key_width > space {
            return None;
        }
        let title_width = measure(&title, Weight::Semibold);
        if !title.is_empty() && title_width <= 0 {
            return None;
        }
        let start = padding + dot + gap;
        let key_x = start + title_width + if title.is_empty() { 0 } else { gap };
        let w = key_x + key_width + padding;
        let label = Rect {
            x: (width - w) / 2,
            y: insets
                .0
                .max(insets.1)
                .max(0)
                .saturating_add(gap)
                .min(height - h - border),
            width: w,
            height: h,
        };
        let accent = if state.private_entry {
            theme::WARNING
        } else {
            theme::PRIMARY
        };
        let mut pixels = Vec::with_capacity((w * h) as usize);
        let radius = (theme::RADIUS * scale).min(f64::from(h) / 2.);
        let dot_radius = f64::from(dot) / 2.;
        let opacity = if translucent { 0.8 } else { 1.0 };
        let background = blend(theme::BACKGROUND, opacity, 0);
        for y in 0..h {
            let dy = f64::from(y) + 0.5 - f64::from(h) / 2.;
            for x in 0..w {
                let center = f64::from(x) + 0.5;
                let dx = center - center.clamp(radius, f64::from(w) - radius);
                let depth = radius - dx.hypot(dy);
                let edge = (depth + 0.5).clamp(0., 1.);
                let inner = (depth + 0.5 - scale).clamp(0., 1.);
                let dot = (dot_radius + 0.5 - (center - f64::from(padding) - dot_radius).hypot(dy))
                    .clamp(0., 1.);
                let mut pixel = blend(theme::BORDER, opacity * edge, 0);
                if inner > 0. {
                    pixel = mix(pixel, background, inner);
                }
                pixels.push(blend(accent, dot, pixel));
            }
        }
        for (text, x, run_width, weight) in [
            (&title, start, title_width, Weight::Semibold),
            (&shortcut, key_x, key_width, Weight::Regular),
        ] {
            if run_width == 0 {
                continue;
            }
            let mut mask = vec![0; (run_width * h) as usize];
            if letters.run(text, weight, font, Some(&mut mask)) != run_width {
                return None;
            }
            for (row, run) in pixels
                .chunks_exact_mut(w as usize)
                .zip(mask.chunks_exact(run_width as usize))
            {
                for (pixel, coverage) in row[x as usize..].iter_mut().zip(run) {
                    // A mask covers the surface, including its alpha. Multiplying the
                    // completed label by its opacity would also dim the text.
                    *pixel = blend(theme::FOREGROUND, f64::from(coverage & 255) / 255., *pixel);
                }
            }
        }
        Some(Self {
            border,
            accent,
            label,
            pixels,
            #[cfg(any(test, target_os = "macos"))]
            text: format!("{title} {shortcut}").trim_start().to_owned(),
        })
    }
}

fn blend([r, g, b]: [u8; 3], coverage: f64, base: u32) -> u32 {
    mix(base, u32::from_be_bytes([255, r, g, b]), coverage)
}

fn mix(a: u32, b: u32, f: f64) -> u32 {
    let (a, b) = (a.to_le_bytes(), b.to_le_bytes());
    u32::from_le_bytes(std::array::from_fn(|i| {
        (f64::from(a[i]) * (1. - f) + f64::from(b[i]) * f).round() as u8
    }))
}

#[cfg(test)]
mod tests {
    use super::*;

    struct Fixed;
    impl Lettering for Fixed {
        fn run(&self, text: &str, _weight: Weight, font: Font, pixels: Option<&mut [u32]>) -> i32 {
            let width = (f64::from(text.chars().count() as u32) * font.size * 0.5).ceil() as i32;
            if let Some(pixels) = pixels {
                // One stroke in the middle of each text run, with a half-covered edge.
                let middle = pixels.len() / 2 + width as usize / 2;
                pixels[middle] = 255;
                pixels[middle + 1] = 128;
            }
            width
        }
    }

    #[test]
    fn the_text_shows_the_controller_and_the_stop_shortcut() {
        let mut state = IndicatorState {
            panic_hotkey: PanicHotkey::ControlShift,
            ..Default::default()
        };
        assert!(!state.visible);
        let request = |name: &str, private_entry| UpdateOverlayRequest {
            active_control: true,
            controller_label: name.into(),
            private_entry,
            ..Default::default()
        };
        let picture = |s: &IndicatorState| {
            Indicator::render(s, (1440, 900), 1., (0, 0), &Fixed, true).unwrap()
        };
        state.apply(&request("Agent", false));
        assert!(state.visible);
        let control = picture(&state);
        assert_eq!(
            control.text,
            if cfg!(target_os = "macos") {
                "LeapMux · Agent in control ⌃⇧Esc to stop"
            } else {
                "LeapMux · Agent in control Ctrl+Shift+Esc to stop"
            }
        );
        state.panic_hotkey = PanicHotkey::ControlAlt;
        state.apply(&request("", false));
        let keys = state.panic_hotkey.key_names();
        assert_eq!(
            picture(&state).text,
            format!("LeapMux · Agent in control {keys} to stop")
        );
        state.apply(&request("Agent", true));
        let private = picture(&state);
        assert_eq!(
            private.text,
            format!("LeapMux · Private Entry {keys} to stop")
        );
        let theme: serde_json::Value =
            serde_json::from_str(include_str!("../../../../contracts/theme-default.json")).unwrap();
        for (image, key) in [(control, "--primary"), (private, "--warning")] {
            let [r, g, b] = image.accent;
            assert_eq!(theme["dark"][key], format!("rgb({r} {g} {b})"));
            let at =
                |x: usize, y: usize| image.pixels[y * image.label.width as usize + x].to_be_bytes();
            assert_eq!(at(17, 14), [255, r, g, b]);
            assert_eq!(at(0, 0), [0; 4]);
            for (y, color) in [(0, theme::BORDER), (14, theme::BACKGROUND)] {
                let [alpha, r, g, b] = at(40, y);
                assert_eq!(alpha, 204);
                assert_eq!([r, g, b], color.map(|c| ((u16::from(c) * 4 + 2) / 5) as u8));
            }
        }
        state.hide();
        assert!(!state.visible && !state.private_entry);
        state.apply(&UpdateOverlayRequest {
            private_entry: true,
            ..Default::default()
        });
        assert!(state.visible);
    }

    /// WCAG relative luminance of an sRGB pixel.
    fn luminance(rgb: [u8; 3]) -> f64 {
        let [r, g, b] = rgb.map(|channel| {
            let c = f64::from(channel) / 255.;
            if c <= 0.04045 {
                c / 12.92
            } else {
                ((c + 0.055) / 1.055).powf(2.4)
            }
        });
        0.2126 * r + 0.7152 * g + 0.0722 * b
    }

    #[test]
    fn both_texts_keep_their_contrast_and_clean_edges_over_white_and_black() {
        for translucent in [true, false] {
            let image = Indicator::render(
                &IndicatorState::default(),
                (1440, 900),
                1.,
                (0, 0),
                &Fixed,
                translucent,
            )
            .unwrap();
            let width = image.label.width as usize;
            let row = &image.pixels[width * 14..width * 15];
            // Skip the padding, the dot and its gap. Each run has exactly one
            // fully covered pixel, followed by the half-covered one.
            let text = &row[29..width - 13];
            let background = text[0];
            let strokes: Vec<_> = text
                .windows(3)
                .filter(|p| p[0] == background && p[1] != background)
                .collect();
            assert_eq!(strokes.len(), 2);
            for stroke in strokes {
                let ink = stroke[1];
                let edge = stroke[2];
                assert_eq!(ink >> 24, 255);
                assert_eq!(background >> 24, if translucent { 204 } else { 255 });
                for white in [false, true] {
                    // The native surfaces use premultiplied alpha.
                    let over = |pixel: u32| {
                        let [a, r, g, b] = pixel.to_be_bytes();
                        [r, g, b].map(|c| if white { c + (255 - a) } else { c })
                    };
                    let contrast =
                        (luminance(over(ink)) + 0.05) / (luminance(over(background)) + 0.05);
                    assert!(contrast >= 4.5, "{contrast} on white={white}");
                    assert_eq!(over(ink), theme::FOREGROUND);
                    for ((base, full), half) in
                        over(background).into_iter().zip(over(ink)).zip(over(edge))
                    {
                        assert!(half.abs_diff(base.midpoint(full)) <= 1);
                    }
                }
            }
        }
    }

    #[test]
    fn each_label_uses_only_the_width_of_its_text_and_spacing() {
        let mut state = IndicatorState {
            controller_label: "Viewer".into(),
            ..Default::default()
        };
        for scale in [1., 1.5, 2.] {
            let image =
                Indicator::render(&state, (1920, 1080), scale, (0, 0), &Fixed, true).unwrap();
            let keys = state.panic_hotkey.key_names();
            assert_eq!(
                image.text,
                format!("LeapMux · Viewer in control {keys} to stop")
            );
            let width = |s: &str| {
                (f64::from(s.chars().count() as u32) * theme::FONT_SIZE * scale / 2.).ceil() as i32
            };
            let content = width("LeapMux · Viewer in control") + width(&format!("{keys} to stop"));
            // Two strokes, two paddings, the dot and two gaps.
            let outside = 2 * scale.round() as i32 + (48. * scale) as i32;
            assert_eq!(image.label.width, content + outside);
            state.private_entry = true;
            let private =
                Indicator::render(&state, (1920, 1080), scale, (0, 0), &Fixed, true).unwrap();
            assert!(private.label.width < image.label.width);
            state.private_entry = false;
        }
    }

    #[test]
    fn the_label_clears_the_panel_and_the_notch_at_each_scale() {
        let state = IndicatorState {
            controller_label: "김민수".repeat(150),
            ..Default::default()
        };
        for (scale, border, h, top) in [(1., 3, 28, 48), (1.5, 5, 42, 52), (2., 6, 56, 56)] {
            for insets in [(26, 40), (40, 0)] {
                let image =
                    Indicator::render(&state, (1280, 900), scale, insets, &Fixed, true).unwrap();
                assert_eq!(
                    (image.border, image.label.height, image.label.y),
                    (border, h, top)
                );
                assert!(
                    image.text.starts_with("LeapMux · 김") && image.text.contains("… in control "),
                    "{}",
                    image.text
                );
                assert_eq!(image.label.x, (1280 - image.label.width) / 2);
                assert!(image.label.x >= border);
            }
        }
        for scale in [f64::NAN, 0., 1., 1.5, 2.] {
            let image =
                Indicator::render(&state, (320, 200), scale, (0, 0), &Fixed, false).unwrap();
            assert!(image.label.x >= image.border);
            assert!(image.text.contains(state.panic_hotkey.key_names()));
        }
        for size in [(0, 0), (1, 1), (320, 10), (-1, 500)] {
            assert!(Indicator::render(&state, size, 1., (0, 0), &Fixed, false).is_none());
        }
    }
}
