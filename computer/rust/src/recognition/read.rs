//! Reads the characters of a printed line.
//!
//! The general model knows Chinese, Japanese and the languages with Latin letters. The Korean model
//! knows Hangul and Latin letters. A page is usually in one language, so the model of the last line
//! reads first, and the other one reads only what the first one cannot.

use rten::Model;
use rten_tensor::prelude::*;

use super::picture::{planes, Area};
use super::{load, Engine};
use crate::diff::RgbaFrame;
use crate::text_match::{is_chinese_or_japanese, is_hangul};

static GENERAL_MODEL: &[u8] = include_bytes!("../../models/general.onnx");
static GENERAL_CHARACTERS: &str = include_str!("../../models/general.yml");
static KOREAN_MODEL: &[u8] = include_bytes!("../../models/korean.onnx");
static KOREAN_CHARACTERS: &str = include_str!("../../models/korean.yml");

/// The height of a line that the models take.
const LINE_HEIGHT: usize = 48;
/// The models give one step for this number of columns.
const STEP: usize = 8;
/// The width of a long line for the models, as a part of its real width. This saves a quarter of the
/// time, and running text stays as exact.
const LONG_LINE_WIDTH: f32 = 0.75;
/// A line up to this number of times wider than high has its real width. It is usually a label, which
/// loses a letter in the smaller width now and then.
const SHORT_LINE: f32 = 12.0;

/// A reading with this mean confidence is right, and a single character needs the second one.
const SURE: f32 = 0.9;
const SURE_CHARACTER: f32 = 0.5;
/// A line with a smaller mean confidence is an icon or a picture. PaddleOCR drops it also.
const MIN_CONFIDENCE: f32 = 0.5;
/// An icon gives at most this number of characters.
const MAX_ICON: usize = 2;

/// In the real width, a character covers the columns up to this distance from its middle: half a wide
/// character.
const REACH: f32 = LINE_HEIGHT as f32 / 2.0;
/// A column has ink from this part of the strongest contrast of the line on.
const INK: f32 = 0.4;
/// In the real width, this number of columns with ink, and without a character, is an unread character.
const UNREAD_COLUMNS: f32 = 8.0;
/// The first and the last rows can show the line above and the line below.
const MARGIN: usize = 4;

/// One character, and its place in the picture.
#[derive(Clone, Debug, PartialEq)]
pub struct Glyph {
    pub character: char,
    /// From 0 to 1.
    pub confidence: f32,
    pub left: f32,
    pub right: f32,
}

impl Glyph {
    fn middle(&self) -> f32 {
        f32::midpoint(self.left, self.right)
    }
}

/// The mean confidence, or 0 without a glyph.
pub fn confidence<'a>(glyphs: impl IntoIterator<Item = &'a Glyph>) -> f32 {
    let (sum, count) = glyphs.into_iter().fold((0.0, 0.0), |(sum, count), glyph| {
        (sum + glyph.confidence, count + 1.0)
    });
    if count > 0.0 {
        sum / count
    } else {
        0.0
    }
}

pub struct LineReader {
    general: CharacterModel,
    korean: CharacterModel,
    /// The last line has Hangul.
    korean_first: bool,
}

impl LineReader {
    pub fn load() -> Result<Self, String> {
        Ok(Self {
            general: CharacterModel::load(GENERAL_MODEL, GENERAL_CHARACTERS)?,
            korean: CharacterModel::load(KOREAN_MODEL, KOREAN_CHARACTERS)?,
            korean_first: false,
        })
    }

    /// Returns the characters of the line in `area`, or `None` when it shows no text.
    pub fn read(
        &mut self,
        engine: &Engine,
        frame: &RgbaFrame,
        area: Area,
    ) -> Result<Option<Vec<Glyph>>, String> {
        let line = LinePicture::new(frame, area);
        let glyphs = if self.korean_first {
            let korean = self.korean.read(engine, &line)?;
            // The Korean model confuses the accents of the other languages without a doubt.
            if has_hangul(&korean) && line.is_complete(&korean) {
                Some(korean)
            } else {
                choose(self.general.read(engine, &line)?, korean, area.height())
            }
        } else {
            let general = self.general.read(engine, &line)?;
            if line.is_complete(&general) {
                Some(general)
            } else {
                let korean = self.korean.read(engine, &line)?;
                choose(general, korean, area.height())
            }
        };
        let Some(glyphs) = glyphs.filter(|glyphs| confidence(glyphs) >= MIN_CONFIDENCE) else {
            return Ok(None);
        };
        self.korean_first = has_hangul(&glyphs);
        let glyphs = spread(with_spaces(glyphs, area.height()), area);
        Ok((!glyphs.is_empty()).then_some(glyphs))
    }
}

/// The picture of one line, as the models take it.
struct LinePicture {
    area: Area,
    /// The part of the real width that the picture has.
    squeeze: f32,
    width: usize,
    planes: Vec<f32>,
}

impl LinePicture {
    fn new(frame: &RgbaFrame, area: Area) -> Self {
        let proportion = area.width() / area.height();
        let squeeze = if proportion <= SHORT_LINE {
            1.0
        } else {
            LONG_LINE_WIDTH
        };
        let width = LINE_HEIGHT as f32 * squeeze * proportion;
        let width = (width.ceil() as usize).next_multiple_of(STEP).max(2 * STEP);
        Self {
            area,
            squeeze,
            width,
            planes: planes(frame, area, width, LINE_HEIGHT, |value, _| {
                value / 127.5 - 1.0
            }),
        }
    }

    /// Reports whether `glyphs` are the complete text of the line.
    fn is_complete(&self, glyphs: &[Glyph]) -> bool {
        confidence(glyphs) >= SURE
            && glyphs
                .iter()
                .all(|glyph| glyph.confidence >= SURE_CHARACTER)
            && !self.has_unread_ink(glyphs)
    }

    /// Reports whether the line shows something at a place without a character. A model skips a
    /// character that it does not know, and it is sure about the rest of the line.
    fn has_unread_ink(&self, glyphs: &[Glyph]) -> bool {
        let green = &self.planes[LINE_HEIGHT * self.width..2 * LINE_HEIGHT * self.width];
        let contrast: Vec<f32> = (0..self.width)
            .map(|x| {
                let (low, high) = (MARGIN..LINE_HEIGHT - MARGIN)
                    .map(|y| green[y * self.width + x])
                    .fold((f32::MAX, f32::MIN), |(low, high), value| {
                        (low.min(value), high.max(value))
                    });
                high - low
            })
            .collect();
        let ink = contrast.iter().copied().fold(0.0, f32::max) * INK;
        let scale = self.width as f32 / self.area.width();
        // The glyphs are in the order of their place, so each column needs only the next two.
        let mut middles = glyphs
            .iter()
            .map(|glyph| (glyph.middle() - self.area.left) * scale)
            .peekable();
        let mut last = f32::NEG_INFINITY;
        let unread = contrast.iter().enumerate().filter(|&(x, contrast)| {
            let x = x as f32;
            while let Some(middle) = middles.next_if(|middle| *middle <= x) {
                last = middle;
            }
            let next = middles.peek().copied().unwrap_or(f32::INFINITY);
            *contrast > ink && (x - last).min(next - x) > REACH * self.squeeze
        });
        unread.count() as f32 >= UNREAD_COLUMNS * self.squeeze
    }
}

/// A model that reads a line, with its characters in the order of its classes.
struct CharacterModel {
    model: Model,
    characters: Vec<char>,
}

impl CharacterModel {
    fn load(model: &'static [u8], characters: &str) -> Result<Self, String> {
        Ok(Self {
            model: load(model)?,
            characters: read_characters(characters),
        })
    }

    fn read(&self, engine: &Engine, line: &LinePicture) -> Result<Vec<Glyph>, String> {
        let output = engine.run(&self.model, [LINE_HEIGHT, line.width], line.planes.clone())?;
        // Class 0 means that no character begins at a step.
        let classes = self.characters.len() + 1;
        let steps = output
            .data()
            .filter(|_| output.shape().last() == Some(&classes))
            .ok_or("a model for the characters has another number of characters than its list")?;
        let width = line.area.width() / (steps.len() / classes) as f32;
        let mut glyphs: Vec<Glyph> = Vec::new();
        let mut last = 0;
        for (step, probabilities) in steps.chunks_exact(classes).enumerate() {
            let (class, confidence) = most_probable(probabilities);
            let left = line.area.left + step as f32 * width;
            match glyphs.last_mut() {
                _ if class == 0 => {}
                Some(glyph) if class == last => {
                    glyph.right = left + width;
                    glyph.confidence = glyph.confidence.max(confidence);
                }
                _ => glyphs.push(Glyph {
                    character: self.characters[class - 1],
                    confidence,
                    left,
                    right: left + width,
                }),
            }
            last = class;
        }
        Ok(glyphs)
    }
}

/// Returns the class with the highest probability.
fn most_probable(probabilities: &[f32]) -> (usize, f32) {
    let mut best = (0, 0.0);
    for (class, &probability) in probabilities.iter().enumerate() {
        if probability > best.1 {
            best = (class, probability);
            // They add up to 1. Most steps end here with class 0.
            if probability > 0.5 {
                break;
            }
        }
    }
    best
}

/// Reads the list `character_dict` of the description of a model, which has one line for each
/// character. The last class of each model is the space, which is not in the list.
fn read_characters(description: &str) -> Vec<char> {
    description
        .lines()
        .skip_while(|line| line.trim() != "character_dict:")
        .skip(1)
        .map_while(|line| line.trim_start_matches(' ').strip_prefix("- "))
        .filter_map(|entry| {
            let quoted = ['\'', '"']
                .into_iter()
                .find_map(|quote| entry.strip_prefix(quote)?.strip_suffix(quote))
                .filter(|content| !content.is_empty());
            quoted.unwrap_or(entry).chars().next()
        })
        .chain([' '])
        .collect()
}

/// Selects the reading of a line that at least one model read incompletely. Returns `None` when the
/// line shows an icon.
fn choose(general: Vec<Glyph>, korean: Vec<Glyph>, height: f32) -> Option<Vec<Glyph>> {
    let has_same_place = |a: &Glyph, b: &Glyph| (a.middle() - b.middle()).abs() < height / 3.0;
    // The general model is surer where a line shows another script that looks like Hangul.
    let is_korean = korean
        .iter()
        .filter(|glyph| is_hangul(glyph.character))
        .any(|glyph| {
            let rivals = general
                .iter()
                .filter(|rival| rival.character != ' ' && has_same_place(rival, glyph));
            confidence(rivals) < glyph.confidence
        });
    let text = |glyphs: &[Glyph]| -> String { glyphs.iter().map(|g| g.character).collect() };
    let (general_text, korean_text) = (text(&general), text(&korean));
    let chosen = if is_korean {
        // The Korean model leaves out Chinese and Japanese characters.
        let missing = general.into_iter().filter(|glyph| {
            is_wide(glyph.character)
                && glyph.confidence >= SURE
                && !korean
                    .iter()
                    .any(|other| other.character != ' ' && has_same_place(glyph, other))
        });
        let mut glyphs: Vec<_> = missing.collect();
        glyphs.extend(korean);
        glyphs.sort_by(|a, b| a.middle().total_cmp(&b.middle()));
        glyphs
    } else {
        general
    };
    // Both models know Latin letters, digits and signs, so they read a real one alike. They see
    // another sign in an icon.
    let is_short = text(&chosen).chars().filter(|c| *c != ' ').count() <= MAX_ICON;
    let is_syllable = is_korean && chosen.iter().any(|g| is_hangul_syllable(g.character));
    let is_icon = is_short
        && confidence(&chosen) < SURE
        && !is_syllable
        && !looks_same(&general_text, &korean_text);
    (!is_icon).then_some(chosen)
}

/// Reports whether two models saw the same signs. A single sign has no neighbor, so neither of them
/// can separate the ones that look alike.
fn looks_same(a: &str, b: &str) -> bool {
    let shape = |text: &str| -> String {
        text.to_lowercase()
            .chars()
            .filter(|character| *character != ' ')
            .map(|character| match character {
                'i' | '1' | '|' => 'l',
                '0' => 'o',
                '×' => 'x',
                _ => character,
            })
            .collect()
    };
    shape(a) == shape(b)
}

fn has_hangul(glyphs: &[Glyph]) -> bool {
    glyphs.iter().any(|glyph| is_hangul(glyph.character))
}

fn is_hangul_syllable(character: char) -> bool {
    matches!(character, '\u{ac00}'..='\u{d7a3}')
}

/// Reports whether a character is as wide as its line is high.
fn is_wide(character: char) -> bool {
    is_chinese_or_japanese(character) || is_hangul(character)
}

/// Gives each gap exactly one space. The models leave out the space between two wide characters,
/// such as the one between the titles of two menus.
fn with_spaces(glyphs: Vec<Glyph>, height: f32) -> Vec<Glyph> {
    let mut spaced: Vec<Glyph> = Vec::with_capacity(glyphs.len());
    let mut has_gap = false;
    for glyph in glyphs {
        if glyph.character.is_whitespace() {
            has_gap = true;
            continue;
        }
        if let Some(last) = spaced.last() {
            let is_far = is_wide(last.character)
                && is_wide(glyph.character)
                && glyph.middle() - last.middle() > 1.25 * height;
            if has_gap || is_far {
                let middle = f32::midpoint(last.middle(), glyph.middle());
                spaced.push(Glyph {
                    character: ' ',
                    confidence: f32::midpoint(last.confidence, glyph.confidence),
                    left: middle,
                    right: middle,
                });
            }
        }
        has_gap = false;
        spaced.push(glyph);
    }
    spaced
}

/// A model marks only the middle of a character. This extends each one to the middle between it and
/// its neighbors.
fn spread(mut glyphs: Vec<Glyph>, area: Area) -> Vec<Glyph> {
    let middles: Vec<_> = glyphs.iter().map(Glyph::middle).collect();
    let borders = middles
        .windows(2)
        .map(|pair| f32::midpoint(pair[0], pair[1]));
    let mut left = area.left;
    for (glyph, right) in glyphs.iter_mut().zip(borders.chain([area.right])) {
        glyph.left = left;
        glyph.right = right;
        left = right;
    }
    glyphs
}
