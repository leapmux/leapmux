//! Finds the printed lines of a picture.

use rten::Model;
use rten_tensor::prelude::*;

use super::picture::{planes, Area};
use super::{load, Engine};
use crate::diff::RgbaFrame;

static MODEL: &[u8] = include_bytes!("../../models/lines.onnx");

/// The model needs a picture whose sides are multiples of this number.
const GRID: usize = 32;

/// The mean and the deviation of each color, in the order of the planes, from the training of the
/// model.
const MEAN: [f32; 3] = [0.485, 0.456, 0.406];
const DEVIATION: [f32; 3] = [0.229, 0.224, 0.225];

/// The model gets this number of pixels for one unit of the desktop space. With only one, it misses
/// every fifth label of one or two characters.
const DETAIL: f32 = 1.25;

/// The model gets at most about this number of pixels, as for a display of 2560x1440 units, because its
/// memory and its time grow with them. On a larger display, a text then has fewer pixels.
const MAX_PIXELS: f32 = 2560.0 * 1440.0 * DETAIL * DETAIL;

/// A pixel belongs to a line from this probability on.
const PIXEL_THRESHOLD: f32 = 0.2;
/// The mean of the probability that a line needs.
const LINE_THRESHOLD: f32 = 0.45;
/// The model marks only the middle of a line. The distance to its edge is this number, multiplied
/// by the area of the mark and divided by its circumference.
const GROWTH: f32 = 1.4;
/// The middles of the areas in a row differ by at most this part of their height.
const ROW_SHIFT: f32 = 0.3;
/// A mark with a smaller side is no text.
const MIN_MARK: usize = 3;

pub struct LineDetector(Model);

impl LineDetector {
    pub fn load() -> Result<Self, String> {
        load(MODEL).map(Self)
    }

    /// Returns the areas of the printed lines in reading order. `scale` is the number of pixels
    /// for one pixel of text of an ordinary size.
    pub fn find(
        &self,
        engine: &Engine,
        frame: &RgbaFrame,
        scale: f32,
    ) -> Result<Vec<Area>, String> {
        let (scale, width, height) = input_size(frame, scale);
        // The area can be larger than the picture, and the edge of the picture then repeats.
        let area = Area {
            left: 0.0,
            top: 0.0,
            right: width as f32 * scale,
            bottom: height as f32 * scale,
        };
        let input = planes(frame, area, width, height, |value, plane| {
            (value / 255.0 - MEAN[plane]) / DEVIATION[plane]
        });
        let output = engine.run(&self.0, [height, width], input)?;
        let map = output
            .data()
            .filter(|map| map.len() == width * height)
            .ok_or("the model for the lines gave a map of another size")?;
        let areas = marks(map, width, height)
            .filter_map(|mark| mark.area(scale, frame))
            .collect();
        Ok(in_reading_order(areas))
    }
}

/// Returns the number of pixels of the picture for one pixel of the input, and the width and the height
/// of the input.
fn input_size(frame: &RgbaFrame, scale: f32) -> (f32, usize, usize) {
    let all_pixels = frame.width as f32 * frame.height as f32;
    let scale = (scale / DETAIL).max((all_pixels / MAX_PIXELS).sqrt());
    let cells = |pixels: u32| {
        let size = (pixels as f32 / scale).round() as usize;
        size.max(1).next_multiple_of(GRID)
    };
    (scale, cells(frame.width), cells(frame.height))
}

/// A connected part of the map of the model. It is the middle of one printed line.
#[derive(Debug)]
struct Mark {
    left: usize,
    top: usize,
    right: usize,
    bottom: usize,
    probability: f32,
}

impl Mark {
    /// The area of the line in the picture, or `None` when the mark is no line.
    fn area(&self, scale: f32, frame: &RgbaFrame) -> Option<Area> {
        let (width, height) = (self.right - self.left, self.bottom - self.top);
        if width.min(height) < MIN_MARK || self.probability < LINE_THRESHOLD {
            return None;
        }
        let (width, height) = (width as f32, height as f32);
        let growth = GROWTH * width * height / (2.0 * (width + height));
        let area = Area {
            left: ((self.left as f32 - growth) * scale).max(0.0),
            top: ((self.top as f32 - growth) * scale).max(0.0),
            right: ((self.right as f32 + growth) * scale).min(frame.width as f32),
            bottom: ((self.bottom as f32 + growth) * scale).min(frame.height as f32),
        };
        // The mark can lie in the part that repeats the edge.
        (area.width() >= 1.0 && area.height() >= 1.0).then_some(area)
    }
}

/// Returns the connected parts of `map` whose probability is high enough.
fn marks(map: &[f32], width: usize, height: usize) -> impl Iterator<Item = Mark> + '_ {
    let mut seen = vec![false; map.len()];
    let mut open = Vec::new();
    (0..map.len()).filter_map(move |start| {
        if seen[start] || map[start] <= PIXEL_THRESHOLD {
            return None;
        }
        let mut mark = Mark {
            left: width,
            top: height,
            right: 0,
            bottom: 0,
            probability: 0.0,
        };
        let mut pixels = 0_u32;
        seen[start] = true;
        open.push(start);
        while let Some(pixel) = open.pop() {
            let (x, y) = (pixel % width, pixel / width);
            mark.left = mark.left.min(x);
            mark.top = mark.top.min(y);
            mark.right = mark.right.max(x + 1);
            mark.bottom = mark.bottom.max(y + 1);
            mark.probability += map[pixel];
            pixels += 1;
            for y in y.saturating_sub(1)..(y + 2).min(height) {
                for x in x.saturating_sub(1)..(x + 2).min(width) {
                    let next = y * width + x;
                    if !seen[next] && map[next] > PIXEL_THRESHOLD {
                        seen[next] = true;
                        open.push(next);
                    }
                }
            }
        }
        mark.probability /= pixels as f32;
        Some(mark)
    })
}

/// Orders the areas from the top to the bottom, and from the left to the right inside a row. So the
/// lines of two columns alternate. Each line has its place, and a table stays readable.
fn in_reading_order(mut areas: Vec<Area>) -> Vec<Area> {
    areas.sort_by(|a, b| a.top.total_cmp(&b.top));
    let mut rows: Vec<Vec<Area>> = Vec::new();
    for area in areas {
        match rows.iter_mut().find(|row| are_in_one_row(row[0], area)) {
            Some(row) => row.push(area),
            None => rows.push(vec![area]),
        }
    }
    rows.into_iter().flat_map(joined).collect()
}

/// Reports whether two areas stand beside each other, as the words of a line do. A large text is in no
/// row with the small lines beside it, because two of them can stand there, one above the other.
fn are_in_one_row(a: Area, b: Area) -> bool {
    let (low, high) = (a.height().min(b.height()), a.height().max(b.height()));
    high < 1.5 * low && (a.middle() - b.middle()).abs() < ROW_SHIFT * low
}

/// Orders the areas of a row, and joins the ones that overlap. The model sometimes splits one line
/// at a space. Each area holds its margin already, so two labels beside each other do not overlap.
fn joined(mut row: Vec<Area>) -> Vec<Area> {
    row.sort_by(|a, b| a.left.total_cmp(&b.left));
    let mut lines: Vec<Area> = Vec::with_capacity(row.len());
    for area in row {
        match lines.last_mut() {
            Some(last) if area.left < last.right => {
                last.top = last.top.min(area.top);
                last.right = last.right.max(area.right);
                last.bottom = last.bottom.max(area.bottom);
            }
            _ => lines.push(area),
        }
    }
    lines
}

#[cfg(test)]
mod tests {
    use super::*;

    fn area(left: f32, top: f32) -> Area {
        Area {
            left,
            top,
            right: left + 50.0,
            bottom: top + 20.0,
        }
    }

    #[test]
    fn a_large_display_costs_at_most_as_much_as_one_of_2560x1440() {
        let size = |width, height, scale| {
            let frame = RgbaFrame {
                width,
                height,
                rgba: Vec::new(),
            };
            input_size(&frame, scale)
        };
        let normal = size(2560, 1440, 1.0);
        assert_eq!(normal, (0.8, 3200, 1824));
        // The same text with twice the pixels.
        assert_eq!(size(5120, 2880, 2.0), (1.6, 3200, 1824));
        for (width, height) in [(3840, 2160), (7680, 4320), (20_000, 1000)] {
            let (_, width, height) = size(width, height, 1.0);
            assert!(width * height < 6_000_000, "{width}x{height}");
        }
        assert_eq!(size(1, 1, 1.0), (0.8, GRID, GRID));
    }

    #[test]
    fn the_lines_of_a_row_go_from_the_left_to_the_right() {
        let (title, left, right, below) = (
            area(0.0, 0.0),
            area(10.0, 34.0),
            area(200.0, 30.0),
            area(0.0, 60.0),
        );
        assert_eq!(
            in_reading_order(vec![below, right, left, title]),
            [title, left, right, below]
        );
        assert_eq!(in_reading_order(Vec::new()), []);
    }

    #[test]
    fn the_parts_of_a_split_line_become_one_line() {
        // `area` is 50 wide and 20 high.
        let whole = Area {
            right: 95.0,
            bottom: 22.0,
            ..area(0.0, 0.0)
        };
        assert_eq!(
            in_reading_order(vec![area(45.0, 2.0), area(0.0, 0.0)]),
            [whole]
        );
        // Two buttons beside each other, and an icon that touches a label.
        let icon = Area {
            top: -10.0,
            bottom: 30.0,
            ..area(90.0, 0.0)
        };
        let apart = [icon, area(0.0, 0.0), area(50.0, 0.0)];
        assert_eq!(in_reading_order(apart.to_vec()), apart);
    }

    /// As in a mail list: the initial of a sender, and the name above the subject.
    #[test]
    fn two_lines_beside_a_larger_text_stay_two_lines() {
        let of = |left, top, right, bottom| Area {
            left,
            top,
            right,
            bottom,
        };
        let initial = of(10.0, 69.0, 61.0, 121.0);
        let (name, subject) = (of(73.0, 77.0, 140.0, 95.0), of(73.0, 95.0, 162.0, 113.0));
        for shift in [-9.0, -4.0, 0.0, 4.0, 9.0] {
            let initial = of(10.0, 69.0 + shift, 61.0, 121.0 + shift);
            let lines = in_reading_order(vec![subject, initial, name]);
            assert_eq!(lines.len(), 3, "{shift}");
            let place = |area| lines.iter().position(|line| *line == area).unwrap();
            assert!(place(name) < place(subject), "{shift}");
        }
        assert_eq!(
            in_reading_order(vec![subject, name, initial]),
            [initial, name, subject]
        );
        // The label of a table row is in the middle of a cell with two lines.
        let label = of(0.0, 86.0, 60.0, 104.0);
        let lines = in_reading_order(vec![name, subject, label]);
        assert!(
            lines.contains(&name) && lines.contains(&subject),
            "{lines:?}"
        );
    }

    #[test]
    fn a_mark_is_one_connected_part_of_the_map() {
        let map: Vec<f32> = [
            "..........",
            ".999..99..",
            ".999...99.", // The corners of two pixels touch.
            "..........",
        ]
        .concat()
        .chars()
        .map(|pixel| if pixel == '9' { 0.9 } else { 0.1 })
        .collect();
        let found: Vec<_> = marks(&map, 10, 4)
            .map(|mark| (mark.left, mark.top, mark.right, mark.bottom))
            .collect();
        assert_eq!(found, [(1, 1, 4, 3), (6, 1, 9, 3)]);
        assert_eq!(marks(&[0.1; 40], 10, 4).count(), 0);
    }

    #[test]
    fn a_mark_grows_to_the_line_and_stays_inside_the_picture() {
        let frame = RgbaFrame::solid(200, 40, [0; 4]);
        let mark = |left, probability| Mark {
            left,
            top: 2,
            right: left + 40,
            bottom: 12,
            probability,
        };
        // 1.4 * 400 / 100 = 5.6
        let expected = Area {
            left: 28.8,
            top: 0.0,
            right: 131.2,
            bottom: 35.2,
        };
        let grown = mark(20, 0.9).area(2.0, &frame).unwrap();
        for (is, expected) in [
            (grown.left, expected.left),
            (grown.top, expected.top),
            (grown.right, expected.right),
            (grown.bottom, expected.bottom),
        ] {
            assert!((is - expected).abs() < 0.01, "{grown:?}");
        }
        assert_eq!(mark(20, 0.4).area(2.0, &frame), None, "too improbable");
        assert_eq!(
            mark(120, 0.9).area(2.0, &frame),
            None,
            "only in the repeated edge"
        );
    }
}
