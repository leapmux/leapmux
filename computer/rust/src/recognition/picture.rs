//! Cuts a part out of a picture, in the form that the models take.

use crate::diff::RgbaFrame;

/// A rectangle in pixels of a picture.
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct Area {
    pub left: f32,
    pub top: f32,
    pub right: f32,
    pub bottom: f32,
}

impl Area {
    pub fn width(&self) -> f32 {
        self.right - self.left
    }

    pub fn height(&self) -> f32 {
        self.bottom - self.top
    }

    /// The vertical middle.
    pub fn middle(&self) -> f32 {
        f32::midpoint(self.top, self.bottom)
    }
}

/// The pixels of the source that give one pixel of the result, each with its part of it.
type Mix = Vec<(usize, f32)>;

/// How `size` pixels come from the range `start..end` of a row or a column with `limit` pixels. It
/// interpolates when the picture grows, and takes the mean when it shrinks. Outside of the picture,
/// its edge repeats.
fn mixes(start: f32, end: f32, size: usize, limit: usize) -> Vec<Mix> {
    let step = (end - start) / size as f32;
    (0..size)
        .map(|index| {
            let (from, to) = if step <= 1.0 {
                let middle = start + (index as f32 + 0.5) * step;
                (middle - 0.5, middle + 0.5)
            } else {
                let from = start + index as f32 * step;
                (from, from + step)
            };
            (from.floor() as i64..to.ceil() as i64)
                .map(|pixel| {
                    let part = (pixel as f32 + 1.0).min(to) - (pixel as f32).max(from);
                    let pixel = pixel.clamp(0, limit as i64 - 1) as usize;
                    (pixel, part / (to - from))
                })
                .collect()
        })
        .collect()
}

/// Returns `area` with the size `width` x `height`, as three planes: blue, green and red. `norm`
/// converts a value from 0 to 255 in the plane with the given number.
pub fn planes(
    frame: &RgbaFrame,
    area: Area,
    width: usize,
    height: usize,
    norm: impl Fn(f32, usize) -> f32,
) -> Vec<f32> {
    const RED_GREEN_BLUE: [usize; 3] = [2, 1, 0];
    let stride = frame.width as usize * 4;
    let columns = mixes(area.left, area.right, width, frame.width as usize);
    let rows = mixes(area.top, area.bottom, height, frame.height as usize);
    let mut planes = vec![0.0; 3 * width * height];
    let mut mixed = vec![[0.0_f32; 3]; width];
    for (y, row) in rows.iter().enumerate() {
        mixed.fill([0.0; 3]);
        for &(source, row_part) in row {
            let pixels = &frame.rgba[source * stride..(source + 1) * stride];
            for (sum, column) in mixed.iter_mut().zip(&columns) {
                for &(source, column_part) in column {
                    let pixel = &pixels[source * 4..source * 4 + 3];
                    for (sum, channel) in sum.iter_mut().zip(RED_GREEN_BLUE) {
                        *sum += row_part * column_part * f32::from(pixel[channel]);
                    }
                }
            }
        }
        for plane in 0..3 {
            let start = (plane * height + y) * width;
            for (value, sum) in planes[start..start + width].iter_mut().zip(&mixed) {
                *value = norm(sum[plane], plane);
            }
        }
    }
    planes
}
