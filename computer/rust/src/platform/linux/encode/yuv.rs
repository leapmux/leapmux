//! Conversion between RGBA and planar 4:2:0 YUV for the software codec.
//!
//! Both directions use the BT.709 matrix with the limited range. The software encoder writes
//! these properties into its stream, so a player applies the same matrix.

use crate::platform::media::{bt709_chroma, bt709_luma};

/// A picture in planar 4:2:0 YUV. The rows of each plane follow each other without a gap.
pub struct I420 {
    pub y: Vec<u8>,
    pub u: Vec<u8>,
    pub v: Vec<u8>,
}

/// Converts an RGBA picture with an even width and an even height. A color sample is the
/// average of its four pixels.
#[must_use]
pub fn rgba_to_i420(rgba: &[u8], width: usize, height: usize) -> I420 {
    let mut out = I420 {
        y: Vec::with_capacity(width * height),
        u: Vec::with_capacity(width * height / 4),
        v: Vec::with_capacity(width * height / 4),
    };
    for rows in rgba.chunks_exact(width * 4 * 2).take(height / 2) {
        let (upper, lower) = rows.split_at(width * 4);
        for row in [upper, lower] {
            out.y.extend(
                row.as_chunks::<4>()
                    .0
                    .iter()
                    .map(|&[r, g, b, _]| bt709_luma([r, g, b].map(i32::from))),
            );
        }
        let blocks = upper
            .as_chunks::<8>()
            .0
            .iter()
            .zip(lower.as_chunks::<8>().0);
        for (upper, lower) in blocks {
            let average = |channel: usize| {
                let sum = [
                    upper[channel],
                    upper[channel + 4],
                    lower[channel],
                    lower[channel + 4],
                ]
                .map(i32::from)
                .iter()
                .sum::<i32>();
                (sum + 2) >> 2
            };
            let [u, v] = bt709_chroma([average(0), average(1), average(2)]);
            out.u.push(u);
            out.v.push(v);
        }
    }
    out
}

/// Converts planar 4:2:0 YUV to tightly packed RGBA. A stride is the distance in bytes between
/// two rows of a plane.
#[must_use]
pub fn i420_to_rgba(
    planes: [&[u8]; 3],
    y_stride: usize,
    uv_stride: usize,
    width: usize,
    height: usize,
) -> Vec<u8> {
    let [y_plane, u_plane, v_plane] = planes;
    let mut rgba = Vec::with_capacity(width * height * 4);
    for row in 0..height {
        let y_row = &y_plane[row * y_stride..][..width];
        let color_start = row / 2 * uv_stride;
        for (column, &y) in y_row.iter().enumerate() {
            let y = 298 * (i32::from(y) - 16) + 128;
            let u = i32::from(u_plane[color_start + column / 2]) - 128;
            let v = i32::from(v_plane[color_start + column / 2]) - 128;
            let channel = |value: i32| (value >> 8).clamp(0, 255) as u8;
            rgba.extend_from_slice(&[
                channel(y + 459 * v),
                channel(y - 55 * u - 136 * v),
                channel(y + 541 * u),
                255,
            ]);
        }
    }
    rgba
}

#[cfg(test)]
mod tests {
    use super::*;

    /// The YUV values of a picture with one color.
    fn yuv(color: [u8; 3]) -> [u8; 3] {
        let [r, g, b] = color;
        let planes = rgba_to_i420(&[r, g, b, 255].repeat(4), 2, 2);
        assert_eq!(planes.y, [planes.y[0]; 4]);
        [planes.y[0], planes.u[0], planes.v[0]]
    }

    #[test]
    fn a_color_survives_both_conversions() {
        let levels = [0_u8, 64, 128, 200, 255];
        for r in levels {
            for g in levels {
                for b in levels {
                    let color = [r, g, b];
                    let i420 = rgba_to_i420(&[r, g, b, 255].repeat(16), 4, 4);
                    let rgba = i420_to_rgba([&i420.y, &i420.u, &i420.v], 4, 2, 4, 4);
                    assert_eq!(rgba.len(), 4 * 4 * 4);
                    for pixel in rgba.as_chunks::<4>().0 {
                        let distance = color.iter().zip(pixel).map(|(a, b)| a.abs_diff(*b));
                        assert!(distance.max() <= Some(4), "{color:?} became {pixel:?}");
                    }
                }
            }
        }
    }

    #[test]
    fn a_color_sample_is_the_average_of_four_pixels() {
        let red_and_blue = [[255, 0, 0, 255], [0, 0, 255, 255]].concat().repeat(2);
        let mixed = rgba_to_i420(&red_and_blue, 2, 2);
        let average = yuv([128, 0, 128]);
        assert_eq!([mixed.u[0], mixed.v[0]], [average[1], average[2]]);
    }

    #[test]
    fn padding_between_two_rows_is_not_part_of_the_picture() {
        let i420 = rgba_to_i420(&[10, 200, 90, 255].repeat(16), 4, 4);
        let pad = |plane: &[u8], width: usize| {
            plane
                .chunks(width)
                .flat_map(|row| [row, &[0xEE; 3]].concat())
                .collect::<Vec<_>>()
        };
        let (y, u, v) = (pad(&i420.y, 4), pad(&i420.u, 2), pad(&i420.v, 2));
        assert_eq!(
            i420_to_rgba([&y, &u, &v], 7, 5, 4, 4),
            i420_to_rgba([&i420.y, &i420.u, &i420.v], 4, 2, 4, 4)
        );
    }
}
