//! The one rule that compares a text of a caller with recognized text.
//!
//! A caller types a text as it expects it, and a recognition cannot give each character of the
//! screen exactly. So the comparison ignores what the eye or a model cannot separate:
//!
//! - the case, and a space that only the wanted text has, because the models can lose one
//! - the form of a quote and of a dash, and the width of a letter
//! - `l` and `I` at the start of a word, as in `lmx` and `Imx`. Inside a word, and for a wanted text
//!   of one or two characters, they stay different: `If` is not in `self`, and `In` is not `ln`.
//!
//! `1` is not `l` and `0` is not `O`, because `10` would then be in `allow`.
//!
//! A space or the end of a line on the screen separates two words. So `Saved` is not in `Save` above
//! `Delete`. Chinese and Japanese have no such spaces, and a Korean word can continue in the next line.

use std::collections::BTreeSet;
use std::ops::Range;

use crate::proto::leapmux::v1::ComputerRect;
use crate::recognition::RecognizedLine;

/// A wanted text with fewer characters must have the same `l` and `I`.
const MIN_LENGTH_WITH_LOOK_ALIKES: usize = 3;

/// Why a part of a line has no single place.
#[derive(Debug, PartialEq, Eq)]
pub enum NoPart {
    Absent,
    /// The places of the part, as in `part`.
    Repeated(Vec<Range<usize>>),
}

/// A character of a text that is no space.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
struct Sign {
    character: char,
    /// The index of the character, or of its line, in the compared text.
    index: usize,
    /// The character before it is no letter and no digit.
    starts_word: bool,
    gap: Gap,
}

/// What is between a character and the one before it.
#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
enum Gap {
    None,
    Space,
    LineEnd,
}

impl Gap {
    /// Reports whether the characters beside this gap of the screen belong to two words.
    fn separates(self, before: char, after: char) -> bool {
        let is_beside =
            |is_of_script: fn(char) -> bool| is_of_script(before) || is_of_script(after);
        before.is_alphanumeric()
            && after.is_alphanumeric()
            && match self {
                Self::None => false,
                Self::Space => !is_beside(is_chinese_or_japanese),
                Self::LineEnd => !is_beside(is_chinese_or_japanese) && !is_beside(is_hangul),
            }
    }
}

#[must_use]
pub fn is_chinese_or_japanese(character: char) -> bool {
    matches!(character, '\u{3040}'..='\u{30ff}' | '\u{3400}'..='\u{9fff}')
}

#[must_use]
pub fn is_hangul(character: char) -> bool {
    matches!(character, '\u{ac00}'..='\u{d7a3}' | '\u{1100}'..='\u{11ff}' | '\u{3130}'..='\u{318f}')
}

/// Finds the only place where `line` holds `wanted`, as a range of its characters. An exact part
/// wins over one that is only similar, so `Run` is not the `run` of the same line.
pub fn part(line: &str, wanted: &str) -> Result<Range<usize>, NoPart> {
    let exact = places(&signs(line), &signs(wanted), |a, b| {
        a.character == b.character
    });
    let mut found = if exact.is_empty() {
        similar_places(&folded(line), &folded(wanted))
    } else {
        exact
    };
    match found.len() {
        0 => Err(NoPart::Absent),
        1 => Ok(found.remove(0)),
        _ => Err(NoPart::Repeated(found)),
    }
}

/// Returns the indices of the lines that hold `wanted`. `lines` has the order of a reader. A text can
/// continue in the line below, and each line that it touches then counts. An empty text is in no line.
pub fn lines_with(lines: &[RecognizedLine], wanted: &str) -> Vec<usize> {
    let wanted = folded(wanted);
    let signs: Vec<_> = lines.iter().map(|line| folded(&line.text)).collect();
    let mut found = BTreeSet::new();
    for first in 0..lines.len() {
        // The line and the ones below it, with one more sign than a text that begins in it can need.
        let (mut text, mut next) = (Vec::new(), Some(first));
        while let Some(index) = next.filter(|_| text.len() < signs[first].len() + wanted.len()) {
            text.extend(signs[index].iter().map(|sign| Sign { index, ..*sign }));
            next = line_below(lines, index);
        }
        let places = similar_places(&text, &wanted);
        // A text that begins in a line below is found from there.
        for place in places.iter().filter(|place| place.start == first) {
            found.extend(
                text.iter()
                    .map(|sign| sign.index)
                    .filter(|index| place.contains(index)),
            );
        }
    }
    found.into_iter().collect()
}

/// Returns the index of the line that continues the line at `index`, such as in a wrapped text. Another
/// column can be beside both of them, and its lines are then between them.
fn line_below(lines: &[RecognizedLine], index: usize) -> Option<usize> {
    let upper = lines[index].bounds;
    let is_below = |lower: &ComputerRect| {
        lower.y + lower.height / 2.0 > upper.y + upper.height
            && lower.x < upper.x + upper.width
            && upper.x < lower.x + lower.width
    };
    let (below, line) = (index + 1..)
        .zip(&lines[index + 1..])
        .find(|(_, line)| is_below(&line.bounds))?;
    // A larger distance is between two texts.
    (line.bounds.y < upper.y + 2.0 * upper.height).then_some(below)
}

/// Finds `wanted` in `text`, both in the form of `folded`.
fn similar_places(text: &[Sign], wanted: &[Sign]) -> Vec<Range<usize>> {
    let has_look_alikes = wanted.len() >= MIN_LENGTH_WITH_LOOK_ALIKES;
    places(text, wanted, |a, b| {
        a.character == b.character
            || has_look_alikes
                && a.starts_word
                && b.starts_word
                && matches!((a.character, b.character), ('l', 'i') | ('i', 'l'))
    })
}

/// Finds `wanted` in `text`. Each place is the range from the index of its first character to the
/// one after the index of its last character.
fn places(
    text: &[Sign],
    wanted: &[Sign],
    is_equal: impl Fn(Sign, Sign) -> bool,
) -> Vec<Range<usize>> {
    if wanted.is_empty() {
        return Vec::new();
    }
    text.windows(wanted.len())
        .filter(|part| part.iter().zip(wanted).all(|(a, b)| is_equal(*a, *b)))
        .filter(|part| {
            let mut pairs = part.windows(2).zip(&wanted[1..]);
            pairs.all(|(pair, wanted)| {
                let (before, after) = (pair[0], pair[1]);
                wanted.gap != Gap::None || !after.gap.separates(before.character, after.character)
            })
        })
        .map(|part| part[0].index..part[part.len() - 1].index + 1)
        .collect()
}

/// The characters of `text` without the spaces.
fn signs(text: &str) -> Vec<Sign> {
    let (mut starts_word, mut gap) = (true, Gap::LineEnd);
    let mut signs = Vec::new();
    for (index, character) in text.chars().enumerate() {
        if character.is_whitespace() {
            gap = gap.max(Gap::Space);
        } else {
            signs.push(Sign {
                character,
                index,
                starts_word,
                gap,
            });
            gap = Gap::None;
        }
        starts_word = !character.is_alphanumeric();
    }
    signs
}

/// The characters of `text` in the form that the comparison uses.
fn folded(text: &str) -> Vec<Sign> {
    signs(text)
        .into_iter()
        .flat_map(|sign| {
            let (character, count) = fold(sign.character);
            std::iter::repeat_n(Sign { character, ..sign }, count)
        })
        .collect()
}

/// Returns the common form of a character, and how often it stands there.
fn fold(character: char) -> (char, usize) {
    // The wide forms of the ASCII characters have the same order as the normal ones.
    let narrow = match character {
        '\u{ff01}'..='\u{ff5e}' => {
            char::from_u32(u32::from(character) - 0xfee0).unwrap_or(character)
        }
        _ => character,
    };
    match narrow.to_lowercase().next().unwrap_or(narrow) {
        '…' | '⋯' => ('.', 3),
        '‘' | '’' | '‚' | '`' | '´' => ('\'', 1),
        '“' | '”' | '„' => ('"', 1),
        // The sign for a long vowel in Japanese has the form of a dash.
        '‐'..='―' | '−' | 'ー' => ('-', 1),
        '×' => ('x', 1),
        lower => (lower, 1),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Lines of the same height, each with its left edge, its top and its text.
    fn page(lines: &[(f64, f64, &str)]) -> Vec<RecognizedLine> {
        let line = |&(x, y, text): &(f64, f64, &str)| RecognizedLine {
            text: text.into(),
            bounds: ComputerRect {
                x,
                y,
                width: text.chars().map(|_| 8.0).sum(),
                height: 20.0,
            },
            ..Default::default()
        };
        lines.iter().map(line).collect()
    }

    /// Lines one below the other.
    fn column(lines: &[&str]) -> Vec<RecognizedLine> {
        let tops = (0..).map(|row| 18.0 * f64::from(row));
        let lines: Vec<_> = tops
            .zip(lines)
            .map(|(top, text)| (0.0, top, *text))
            .collect();
        page(&lines)
    }

    #[test]
    fn a_text_matches_what_a_recognition_cannot_separate() {
        let is_in = |line: &str, wanted: &str| lines_with(&column(&[line]), wanted) == [0];
        for (line, wanted) in [
            ("Run Tests", "run  tests"),
            ("请运行cargo test", "请运行 cargo test"),
            ("macOS:14(新)", "macOS：14（新）"),
            ("l'activer \"now\"", "l’activer “now”"),
            ("エラ—: 3", "エラー: 3"),
            ("Search files...", "files…"),
            ("Untitled x", "Untitled ×"),
            ("home > Imx > Imx-demo", "lmx-demo"),
            ("lmage 3", "Image"),
            // The models lose a space, and Chinese and Japanese have none.
            ("RunTests", "Run Tests"),
            ("저장안 함", "저장 안 함"),
            ("保 存", "保存"),
            ("保存 PDF", "保存PDF"),
            ("14 :30", "14:30"),
        ] {
            assert!(is_in(line, wanted), "{wanted:?} in {line:?}");
        }
        for (line, wanted) in [
            ("Save", "Safe"),
            ("저 정", "저장"),
            ("保在", "保存"),
            ("e", "é"),
            ("Save", "Save as"),
            // Signs that only look alike.
            ("please allow it", "10"),
            ("all", "11"),
            ("too", "00"),
            ("yourself", "If"),
            ("results", "Its"),
            ("In 3", "Ln"),
            // A space on the screen separates two words.
            ("Save Delete", "Saved"),
            ("Run Tests", "RunTests"),
            ("저장 안 함", "저장안"),
            ("will", "wiil"),
        ] {
            assert!(!is_in(line, wanted), "{wanted:?} in {line:?}");
        }
    }

    #[test]
    fn a_part_is_a_range_of_the_characters_of_its_line() {
        assert_eq!(part("File Edit View", "edit"), Ok(5..9));
        assert_eq!(part("File Edit View", "Edit View"), Ok(5..14));
        assert_eq!(part("变更已保存。继续", "保存"), Ok(3..5));
        assert_eq!(part("파일 편집 보기", "편집"), Ok(3..5));
        // Three dots in the text of the caller are one character of the line.
        assert_eq!(part("Open… now", "Open..."), Ok(0..5));
        assert_eq!(part("File Edit View", "Help"), Err(NoPart::Absent));
        assert_eq!(part("File Edit View", "  "), Err(NoPart::Absent));
        assert_eq!(part("", "File"), Err(NoPart::Absent));
        assert_eq!(part("File", "File Edit"), Err(NoPart::Absent));
    }

    #[test]
    fn a_repeated_part_gives_each_of_its_places() {
        assert_eq!(
            part("Run | Stop | run", "RUN"),
            Err(NoPart::Repeated(vec![0..3, 13..16]))
        );
    }

    #[test]
    fn an_exact_part_wins_over_a_similar_one() {
        assert_eq!(part("run Run", "Run"), Ok(4..7));
        assert_eq!(part("Imx lmx", "lmx"), Ok(4..7));
        assert_eq!(part("home > Imx", "lmx"), Ok(7..10));
        assert_eq!(part("Item 1", "1"), Ok(5..6));
    }

    #[test]
    fn a_text_can_cross_the_end_of_a_line() {
        let page = column(&[
            "All tests",
            "passed in 3 s",
            "保存更",
            "改吗？",
            "All done",
            "저장되",
            "었습니다",
        ]);
        let found = |wanted| lines_with(&page, wanted);
        assert_eq!(found("tests passed"), [0, 1]);
        assert_eq!(found("保存更改"), [2, 3]);
        assert_eq!(found("all"), [0, 4]);
        assert_eq!(found("passed"), [1]);
        assert_eq!(found("tests passed in 3 s 保存"), [0, 1, 2]);
        assert_eq!(found("저장되었습니다"), [5, 6]);
        assert_eq!(found("failed"), [0; 0]);
        assert_eq!(found(" "), [0; 0]);
        assert_eq!(lines_with(&[], "a"), [0; 0]);
    }

    #[test]
    fn two_labels_make_no_new_word() {
        let menu = column(&["Undo", "Next", "Connect", "Edit", "Save", "Delete"]);
        for wanted in ["Done", "Connected", "Saved"] {
            assert_eq!(lines_with(&menu, wanted), [0; 0], "{wanted}");
        }
        let toolbar = page(&[
            (0.0, 0.0, "Save"),
            (60.0, 0.0, "changes"),
            (140.0, 0.0, "保存"),
            (200.0, 0.0, "更改"),
        ]);
        for wanted in ["Savec", "Save changes", "保存更改"] {
            assert_eq!(lines_with(&toolbar, wanted), [0; 0], "{wanted}");
        }
    }

    #[test]
    fn a_wrapped_text_continues_beside_another_column() {
        let page = page(&[
            (0.0, 0.0, "Your changes will be"),
            (300.0, 2.0, "Right column one"),
            (0.0, 20.0, "lost if you close this"),
            (300.0, 22.0, "Right column two"),
            (0.0, 90.0, "another text"),
        ]);
        let found = |wanted| lines_with(&page, wanted);
        assert_eq!(found("will be lost"), [0, 2]);
        assert_eq!(found("column one right column"), [1, 3]);
        assert_eq!(found("will be right"), [0; 0], "the other column");
        assert_eq!(found("close this another"), [0; 0], "a text far below");
    }
}
