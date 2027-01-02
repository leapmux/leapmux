//! Recognizes the text of a picture of a desktop.
//!
//! The executable contains the models, which come from PP-OCR of PaddlePaddle, so a recognition
//! needs no other program, no language package and no connection. One model finds the printed lines
//! (`detect`), and two others read them (`read`). The selection between these two needs no
//! language from the caller.

#![expect(
    clippy::cast_precision_loss,
    reason = "an f32 holds each size and each position in a picture exactly"
)]

mod detect;
mod picture;
pub mod process;
mod read;

use std::num::NonZero;
use std::sync::Arc;

use rten::{Model, RunOptions, ThreadPool};
use rten_tensor::prelude::*;
use rten_tensor::{NdTensor, Tensor};

use crate::diff::RgbaFrame;
use crate::proto::leapmux::v1::{ComputerDisplay, ComputerRect};
use detect::LineDetector;
use picture::Area;
pub use process::recognize;
use read::{Glyph, LineReader};

/// A recognition uses at most this number of processors.
const MAX_THREADS: usize = 4;

/// One printed line, in the desktop space.
#[derive(Clone, PartialEq, prost::Message)]
pub struct RecognizedLine {
    #[prost(string, tag = "1")]
    pub text: String,
    /// From 0 to 1.
    #[prost(float, tag = "2")]
    pub confidence: f32,
    #[prost(message, required, tag = "3")]
    pub bounds: ComputerRect,
    /// The left edge of each character of `text`, and the right edge of the last one.
    #[prost(double, repeated, tag = "4")]
    pub edges: Vec<f64>,
}

/// The lines of a picture, from the top to the bottom, and from the left to the right in a row.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct Recognition {
    pub lines: Vec<RecognizedLine>,
    /// The recognition ended before the last line.
    pub truncated: bool,
}

/// Recognizes the text of `frame`, a picture of the complete `display`, in this process. It gives each
/// line to `take` as soon as it has it, in the order of `Recognition::lines`.
///
/// # Errors
/// Returns an error when the picture has another size than its pixels, or when a model fails.
fn read_lines(
    frame: &RgbaFrame,
    display: &ComputerDisplay,
    take: &mut dyn FnMut(RecognizedLine),
) -> Result<(), String> {
    let (width, height) = (frame.width as usize, frame.height as usize);
    if width == 0 || height == 0 || frame.rgba.len() != width * height * 4 {
        return Err(format!(
            "a picture of {width}x{height} pixels cannot have {} bytes",
            frame.rgba.len()
        ));
    }
    let engine = Engine::new();
    let areas = LineDetector::load()?.find(&engine, frame, text_scale(frame, display))?;
    let mut reader = LineReader::load()?;
    let to_desktop = Desktop::new(frame, display);
    for area in areas {
        if let Some(glyphs) = reader.read(&engine, frame, area)? {
            take(to_desktop.line(area, &glyphs));
        }
    }
    Ok(())
}

/// The models know text of an ordinary size, and this is the number of its pixels for one of theirs.
fn text_scale(frame: &RgbaFrame, display: &ComputerDisplay) -> f32 {
    let pixels_in_unit = if display.logical_width > 0.0 {
        f64::from(frame.width) / display.logical_width
    } else {
        1.0
    };
    // Windows gives the size of a display with a scale in pixels, and macOS gives it in units.
    pixels_in_unit.max(display.scale_factor) as f32
}

/// Converts positions in the picture of a display into the desktop space.
struct Desktop {
    origin: (f64, f64),
    /// The size of one pixel.
    unit: (f64, f64),
}

impl Desktop {
    fn new(frame: &RgbaFrame, display: &ComputerDisplay) -> Self {
        Self {
            origin: (f64::from(display.origin_x), f64::from(display.origin_y)),
            unit: (
                display.logical_width / f64::from(frame.width),
                display.logical_height / f64::from(frame.height),
            ),
        }
    }

    fn x(&self, x: f32) -> f64 {
        self.origin.0 + f64::from(x) * self.unit.0
    }

    fn line(&self, area: Area, glyphs: &[Glyph]) -> RecognizedLine {
        let mut edges: Vec<_> = glyphs.iter().map(|glyph| self.x(glyph.left)).collect();
        edges.push(self.x(area.right));
        RecognizedLine {
            text: glyphs.iter().map(|glyph| glyph.character).collect(),
            confidence: read::confidence(glyphs),
            bounds: ComputerRect {
                x: self.x(area.left),
                y: self.origin.1 + f64::from(area.top) * self.unit.1,
                width: f64::from(area.width()) * self.unit.0,
                height: f64::from(area.height()) * self.unit.1,
            },
            edges,
        }
    }
}

/// The threads of one recognition.
struct Engine(Arc<ThreadPool>);

impl Engine {
    fn new() -> Self {
        let processors = std::thread::available_parallelism().map_or(1, NonZero::get);
        Self(Arc::new(ThreadPool::with_num_threads(
            processors.min(MAX_THREADS),
        )))
    }

    /// Runs `model` with one input of the shape `[1, 3, height, width]`.
    fn run(&self, model: &Model, size: [usize; 2], input: Vec<f32>) -> Result<Tensor<f32>, String> {
        let [height, width] = size;
        let input = NdTensor::from_data([1, 3, height, width], input);
        let options = RunOptions::default().with_thread_pool(Some(self.0.clone()));
        model
            .run_one(input.view().into(), Some(options))
            .map_err(|error| format!("a model of the text recognition failed: {error}"))?
            .try_into()
            .map_err(|_| "a model of the text recognition gave no numbers".to_owned())
    }
}

fn load(model: &'static [u8]) -> Result<Model, String> {
    Model::load_static_slice(model)
        .map_err(|error| format!("a model of the text recognition is damaged: {error}"))
}

#[cfg(test)]
mod tests;
