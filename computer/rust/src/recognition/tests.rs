//! Tests with the real models, which the executable contains.
//!
//! Chrome drew the pictures of `testdata/recognition`, with a text of 13 to 15 pixels and the fonts
//! DejaVu, Liberation and Noto, except for `label`. `text.json` holds their texts: the three sentences of each language,
//! the lines of the two pages with more than one language, the labels of four pages with a mail list,
//! cards and tables, and each label of the desktop with its rectangle (left, top, right,
//! bottom).

use std::sync::{Mutex, PoisonError};
use std::time::{Duration, Instant};

use serde_json::Value;

use super::*;
use crate::text_match;

fn texts(group: &str) -> Value {
    let all: Value =
        serde_json::from_str(include_str!("../../testdata/recognition/text.json")).unwrap();
    all[group].clone()
}

fn strings(list: &Value) -> Vec<&str> {
    let list = list.as_array().unwrap();
    list.iter().map(|text| text.as_str().unwrap()).collect()
}

pub fn picture(name: &str) -> RgbaFrame {
    let path = format!(
        "{}/testdata/recognition/{name}.png",
        env!("CARGO_MANIFEST_DIR")
    );
    let mut decoder = png::Decoder::new(std::fs::File::open(&path).expect(&path));
    decoder.set_transformations(png::Transformations::normalize_to_color8());
    let mut reader = decoder.read_info().unwrap();
    let mut pixels = vec![0; reader.output_buffer_size()];
    let info = reader.next_frame(&mut pixels).unwrap();
    pixels.truncate(info.buffer_size());
    RgbaFrame {
        width: info.width,
        height: info.height,
        rgba: pixels
            .chunks_exact(info.color_type.samples())
            .flat_map(|pixel| match *pixel {
                [red, green, blue, ..] => [red, green, blue, 255],
                [grey, ..] => [grey, grey, grey, 255],
                [] => unreachable!("a pixel has a sample"),
            })
            .collect(),
    }
}

/// A display that `frame` shows completely, with `scale` pixels for one unit.
pub fn display(frame: &RgbaFrame, scale: f64) -> ComputerDisplay {
    ComputerDisplay {
        logical_width: f64::from(frame.width) / scale,
        logical_height: f64::from(frame.height) / scale,
        scale_factor: scale,
        ..Default::default()
    }
}

/// Recognizes one picture at a time. Each recognition uses several processors and 300 MB, and the
/// tests of this crate run side by side.
pub fn read_alone(frame: &RgbaFrame, display: &ComputerDisplay) -> Result<Recognition, String> {
    static RUNNING: Mutex<()> = Mutex::new(());
    let _running = RUNNING.lock().unwrap_or_else(PoisonError::into_inner);
    let mut recognition = Recognition::default();
    read_lines(frame, display, &mut |line| recognition.lines.push(line))?;
    Ok(recognition)
}

fn read(frame: &RgbaFrame) -> Recognition {
    read_alone(frame, &display(frame, 1.0)).unwrap()
}

fn text(recognition: &Recognition) -> String {
    let lines: Vec<_> = recognition.lines.iter().map(|l| l.text.as_str()).collect();
    lines.join("\n")
}

/// The share of the characters of `expected` that `found` holds, in percent. It counts neither the
/// spaces nor the form of a quote nor the width of a sign, and it counts `l`, `I` and `1`.
fn exactness(expected: &str, found: &str) -> f64 {
    let plain = |text: &str| -> Vec<char> {
        text.chars()
            .filter(|character| !character.is_whitespace())
            .map(|character| match character {
                '\u{ff01}'..='\u{ff5e}' => char::from_u32(character as u32 - 0xfee0).unwrap(),
                '‘' | '’' => '\'',
                '“' | '”' => '"',
                _ => character,
            })
            .collect()
    };
    let (expected, found) = (plain(expected), plain(found));
    // The distance of Levenshtein, one row after the other.
    let mut row: Vec<usize> = (0..=found.len()).collect();
    for (index, a) in expected.iter().enumerate() {
        let mut diagonal = std::mem::replace(&mut row[0], index + 1);
        for (column, b) in found.iter().enumerate() {
            let replaced = diagonal + usize::from(a != b);
            diagonal = row[column + 1];
            row[column + 1] = replaced.min(diagonal + 1).min(row[column] + 1);
        }
    }
    100.0 - 100.0 * row[found.len()] as f64 / expected.len() as f64
}

#[test]
fn each_language_reads_at_least_98_percent_in_light_and_dark() {
    let languages = texts("languages");
    let languages = languages.as_object().unwrap();
    assert_eq!(languages.len(), 9);
    for (language, sentences) in languages {
        let expected = strings(sentences).concat();
        for theme in ["light", "dark"] {
            let found = text(&read(&picture(&format!("{language}-{theme}"))));
            let exactness = exactness(&expected, &found);
            assert!(
                exactness >= 98.0,
                "{language}-{theme}: {exactness:.1}%\n{found}"
            );
        }
    }
}

#[test]
fn a_page_with_all_languages_needs_no_selection_of_a_language() {
    let pages = texts("mixed");
    let found = text(&read(&picture("mixed")));
    let exactness = exactness(&strings(&pages).concat(), &found);
    assert!(exactness >= 99.0, "{exactness:.1}%\n{found}");
}

#[test]
fn a_line_with_two_languages_keeps_both() {
    let lines = texts("inline");
    let found = text(&read(&picture("inline")));
    let exactness = exactness(&strings(&lines).concat(), &found);
    assert!(exactness >= 98.0, "{exactness:.1}%\n{found}");
    // The general model alone leaves out each Hangul and is sure of the rest.
    for hangul in ["저장", "보내기", "클릭하세요", "한국어"] {
        assert!(found.contains(hangul), "{hangul}\n{found}");
    }
    for other in ["日本語", "中文", "設定", "Größe", "エラ"] {
        assert!(found.contains(other), "{other}\n{found}");
    }
}

/// A label with one wrong letter is a label that an agent cannot click. `sizes` has two small lines
/// beside each larger text.
#[test]
fn the_labels_of_a_page_with_many_layouts_are_complete() {
    for (page, labels) in texts("layouts").as_object().unwrap() {
        let recognition = read(&picture(&format!("layout-{page}")));
        let labels = strings(labels);
        let is_missing = |label: &&str| {
            let mut lines = recognition.lines.iter();
            lines.all(|line| text_match::part(&line.text, label) == Err(text_match::NoPart::Absent))
        };
        let missing: Vec<_> = labels.iter().copied().filter(is_missing).collect();
        // One label of the Korean page has two lines.
        assert!(
            labels.len() > 40 && missing.len() <= 2,
            "{page}: {missing:?}"
        );
    }
}

/// The picture has the fonts of macOS. In three quarters of its width, this label loses a letter.
#[test]
fn a_short_label_keeps_each_letter() {
    assert_eq!(text(&read(&picture("label"))), "Accessibility");
}

/// The companion keeps the lines that arrived before the time was over.
#[test]
fn each_line_arrives_as_soon_as_it_is_read() {
    let frame = picture("desktop");
    let mut times = Vec::new();
    read_lines(&frame, &display(&frame, 1.0), &mut |_| {
        times.push(Instant::now());
    })
    .unwrap();
    // To read a line takes more than a millisecond, and to give all lines away takes less.
    let duration = times[times.len() - 1] - times[0];
    assert!(
        duration > Duration::from_millis(1) * times.len() as u32,
        "{duration:?}"
    );
}

#[test]
fn a_desktop_gives_its_labels_and_hardly_any_icon() {
    let labels = texts("desktop");
    let recognition = read(&picture("desktop"));
    let found = text(&recognition);
    let (mut missing, mut misplaced) = (Vec::new(), Vec::new());
    for label in labels.as_array().unwrap() {
        let wanted = label[0].as_str().unwrap();
        let [left, top, right, bottom] = [1, 2, 3, 4].map(|index| label[index].as_f64().unwrap());
        let line = recognition.lines.iter().find(|line| {
            let middle = line.bounds.y + line.bounds.height / 2.0;
            let is_same_row = (top..=bottom).contains(&middle);
            is_same_row
                && line.bounds.x < right
                && line.bounds.x + line.bounds.width > left
                && text_match::part(&line.text, wanted).is_ok()
        });
        let Some(line) = line else {
            missing.push(wanted);
            continue;
        };
        let part = text_match::part(&line.text, wanted).unwrap();
        let middle = f64::midpoint(line.edges[part.start], line.edges[part.end]);
        if !(left..=right).contains(&middle) {
            misplaced.push((wanted, middle, left, right));
        }
    }
    let icons: Vec<_> = recognition
        .lines
        .iter()
        .map(|line| line.text.as_str())
        .filter(|line| {
            !labels.as_array().unwrap().iter().any(|label| {
                let label = label[0].as_str().unwrap();
                text_match::part(line, label).is_ok()
            })
        })
        .collect();
    // The model misses a single digit now and then, and it takes `メ` beside an icon for `X`.
    assert!(missing.len() <= 2, "{missing:?}\n{found}");
    assert_eq!(misplaced, [], "misplaced");
    // The picture has 46 icons. The rest looks like a sign: a cross is an `X`, and a star is a `☆`.
    assert!(icons.len() <= 10, "{icons:?}");
}

#[test]
fn a_line_has_its_place_in_the_desktop_space() {
    let frame = picture("desktop");
    let (width, height) = (frame.width as usize, frame.height as usize);
    // The same display with twice the number of pixels, to the left of the primary one.
    let double = RgbaFrame {
        width: frame.width * 2,
        height: frame.height * 2,
        rgba: (0..height * 2)
            .flat_map(|y| (0..width * 2).map(move |x| (y / 2 * width + x / 2) * 4))
            .flat_map(|pixel| frame.rgba[pixel..pixel + 4].to_vec())
            .collect(),
    };
    let left_display = ComputerDisplay {
        origin_x: -1280,
        origin_y: 40,
        ..display(&double, 2.0)
    };
    let find = |recognition: &Recognition| {
        let line = recognition
            .lines
            .iter()
            .find(|line| line.text.contains("Install"));
        line.expect("the button").clone()
    };
    let button = find(&read(&frame));
    let moved = find(&read_alone(&double, &left_display).unwrap());
    for (moved, expected) in [
        (moved.bounds.x, button.bounds.x - 1280.0),
        (moved.bounds.y, button.bounds.y + 40.0),
        (moved.bounds.width, button.bounds.width),
        (moved.bounds.height, button.bounds.height),
        (moved.edges[3], button.edges[3] - 1280.0),
    ] {
        assert!((moved - expected).abs() <= 3.0, "{moved} and {expected}");
    }
    assert_eq!(button.edges.len(), button.text.chars().count() + 1);
    assert!(button.edges.is_sorted());
}

#[test]
fn a_display_with_a_scale_has_larger_text_on_each_system() {
    let frame = RgbaFrame::solid(3840, 1, [0; 4]);
    for (logical_width, scale_factor, scale) in [
        (1920.0, 2.0, 2.0), // macOS
        (3840.0, 2.0, 2.0), // Windows
        (3840.0, 1.5, 1.5),
        (3840.0, 1.0, 1.0), // Linux
        (0.0, 0.0, 1.0),
    ] {
        let display = ComputerDisplay {
            logical_width,
            scale_factor,
            ..Default::default()
        };
        assert_eq!(text_scale(&frame, &display), scale, "{display:?}");
    }
}

#[test]
fn a_picture_without_text_has_no_line() {
    for (width, height) in [(1, 1), (33, 7), (300, 200)] {
        let frame = RgbaFrame::solid(width, height, [30, 30, 30, 255]);
        assert_eq!(read(&frame), Recognition::default(), "{width}x{height}");
    }
}

#[test]
fn a_picture_that_does_not_fit_its_pixels_is_an_error() {
    let mut frame = RgbaFrame::solid(20, 10, [0; 4]);
    frame.rgba.pop();
    let empty = RgbaFrame::solid(0, 10, [0; 4]);
    for frame in [frame, empty] {
        let result = read_alone(&frame, &display(&frame, 1.0));
        assert!(result.unwrap_err().contains("bytes"));
    }
}
