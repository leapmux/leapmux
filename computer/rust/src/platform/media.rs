//! Image and H.264 bitstream functions that need no operating system API.

#[cfg(any(target_os = "linux", test))]
use std::borrow::Cow;
use std::io::Cursor;

use super::h264::declare_no_reordering;
#[cfg(test)]
pub use super::pictures::decode_png_to_rgba;
pub use super::pictures::encode_rgba_to_jpeg;

/// Decodes a JPEG image into `(rgba, width, height)` using pure-Rust `jpeg-decoder`.
///
/// # Errors
/// Returns an error string if JPEG decoding fails.
pub fn decode_jpeg_to_rgba(jpeg: &[u8]) -> Result<(Vec<u8>, u32, u32), String> {
    let mut decoder = jpeg_decoder::Decoder::new(Cursor::new(jpeg));
    let pixels = decoder
        .decode()
        .map_err(|e| format!("JPEG decode failed: {e}"))?;
    let info = decoder
        .info()
        .ok_or_else(|| "JPEG metadata missing".to_string())?;
    let w = u32::from(info.width);
    let h = u32::from(info.height);
    let rgba = match info.pixel_format {
        jpeg_decoder::PixelFormat::RGB24 => {
            let mut out = Vec::with_capacity((w as usize) * (h as usize) * 4);
            for chunk in pixels.as_chunks::<3>().0 {
                out.extend_from_slice(&[chunk[0], chunk[1], chunk[2], 255]);
            }
            out
        }
        jpeg_decoder::PixelFormat::L8 => {
            let mut out = Vec::with_capacity((w as usize) * (h as usize) * 4);
            for &g in &pixels {
                out.extend_from_slice(&[g, g, g, 255]);
            }
            out
        }
        other => {
            return Err(format!("unsupported JPEG pixel format {other:?}"));
        }
    };
    Ok((rgba, w, h))
}

/// Encodes an RGBA buffer into PNG bytes using pure-Rust `png`.
///
/// # Errors
/// Returns an error string if PNG encoding fails.
pub fn encode_rgba_to_png(rgba: &[u8], width: u32, height: u32) -> Result<Vec<u8>, String> {
    let mut out = Vec::new();
    {
        let mut encoder = png::Encoder::new(&mut out, width, height);
        encoder.set_color(png::ColorType::Rgba);
        encoder.set_depth(png::BitDepth::Eight);
        let mut writer = encoder
            .write_header()
            .map_err(|e| format!("PNG header write failed: {e}"))?;
        writer
            .write_image_data(rgba)
            .map_err(|e| format!("PNG data write failed: {e}"))?;
    }
    Ok(out)
}

/// Encodes a picture for `SessionCore::emit_still_patch`: as JPEG with the given quality, or as PNG.
#[must_use]
pub fn encode_still(
    rgba: &[u8],
    (width, height): (u32, u32),
    jpeg_quality: Option<u8>,
) -> Option<(Vec<u8>, i32, i32)> {
    let image = match jpeg_quality {
        Some(quality) => encode_rgba_to_jpeg(rgba, width, height, quality),
        None => encode_rgba_to_png(rgba, width, height),
    };
    Some((image.ok()?, width as i32, height as i32))
}

/// The luma of an RGB color by the matrix of BT.709, from 16 to 235.
#[must_use]
pub const fn bt709_luma([r, g, b]: [i32; 3]) -> u8 {
    (((47 * r + 157 * g + 16 * b + 128) >> 8) + 16) as u8
}

/// The two color samples (Cb and Cr) of an RGB color by the matrix of BT.709, from 16 to 240.
#[must_use]
pub const fn bt709_chroma([r, g, b]: [i32; 3]) -> [u8; 2] {
    [
        (((-26 * r - 86 * g + 112 * b + 128) >> 8) + 128) as u8,
        (((112 * r - 102 * g - 10 * b + 128) >> 8) + 128) as u8,
    ]
}

/// The part of an RGBA picture that an H.264 encoder can take, with its size. The size is even,
/// because the encoder stores one color sample for each block of 2x2 pixels. An odd picture
/// loses its last column or row.
///
/// # Errors
/// Returns an error when `rgba` does not hold exactly `width * height` pixels, or when no block
/// of 2x2 pixels is in the picture.
#[cfg(any(target_os = "linux", test))]
pub fn even_frame(
    rgba: &[u8],
    width: usize,
    height: usize,
) -> Result<(Cow<'_, [u8]>, usize, usize), String> {
    if rgba.len() != width * height * 4 {
        return Err(format!(
            "the picture has {} bytes, but {width}x{height} pixels need {}",
            rgba.len(),
            width * height * 4
        ));
    }
    let (even_width, even_height) = (width & !1, height & !1);
    if even_width == 0 || even_height == 0 {
        return Err(format!(
            "a picture of {width}x{height} pixels is too small for H.264"
        ));
    }
    if even_width == width {
        let kept = &rgba[..even_width * even_height * 4];
        return Ok((Cow::Borrowed(kept), even_width, even_height));
    }
    let mut kept = Vec::with_capacity(even_width * even_height * 4);
    for row in rgba.chunks_exact(width * 4).take(even_height) {
        kept.extend_from_slice(&row[..even_width * 4]);
    }
    Ok((Cow::Owned(kept), even_width, even_height))
}

/// The NAL units of an Annex B stream, without the start codes and the zero bytes between them.
pub fn annexb_nal_units(annex_b: &[u8]) -> impl Iterator<Item = &[u8]> {
    let mut starts = annex_b
        .windows(3)
        .enumerate()
        .filter(|(_, window)| *window == [0, 0, 1])
        .map(|(position, _)| position)
        .peekable();
    std::iter::from_fn(move || {
        let start = starts.next()? + 3;
        let end = starts.peek().copied().unwrap_or(annex_b.len());
        let unit = &annex_b[start..end];
        let length = unit
            .iter()
            .rposition(|&byte| byte != 0)
            .map_or(0, |i| i + 1);
        Some(&unit[..length])
    })
    .filter(|unit| !unit.is_empty())
}

/// The NAL units whose first byte `wanted` accepts, as one Annex B stream.
pub fn extract_annexb_nal_types(annex_b: &[u8], wanted: impl Fn(u8) -> bool) -> Vec<u8> {
    let mut out = Vec::new();
    for unit in annexb_nal_units(annex_b).filter(|unit| wanted(unit[0])) {
        out.extend_from_slice(&[0, 0, 0, 1]);
        out.extend_from_slice(unit);
    }
    out
}

/// Extracts SPS (NAL type 7) and PPS (NAL type 8) Annex-B units from an H.264 Annex-B bitstream.
#[must_use]
pub fn extract_annexb_sps_pps(annex_b: &[u8]) -> Vec<u8> {
    extract_annexb_nal_types(annex_b, |header| matches!(header & 0x1F, 7 | 8))
}

/// States in each keyframe that the encoder does not reorder pictures, and returns the access
/// unit with its parameter sets. The parameter sets are empty for an access unit without any.
///
/// Every encoder of the companion is configured without B-frames, but not every one says so. A
/// decoder then holds pictures back.
#[must_use]
pub fn without_reordering(access_unit: Vec<u8>) -> (Vec<u8>, Vec<u8>) {
    let parameter_sets = extract_annexb_sps_pps(&access_unit);
    if declare_no_reordering(&parameter_sets) == parameter_sets {
        return (access_unit, parameter_sets);
    }
    let mut declared = Vec::with_capacity(access_unit.len() + 16);
    for unit in annexb_nal_units(&access_unit) {
        // One call for each NAL unit, because the function needs the start code of this form.
        declared.extend(declare_no_reordering(&[&[0, 0, 0, 1], unit].concat()));
    }
    let parameter_sets = extract_annexb_sps_pps(&declared);
    (declared, parameter_sets)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn colors_have_their_bt709_values() {
        let yuv = |color| {
            let [cb, cr] = bt709_chroma(color);
            [bt709_luma(color), cb, cr]
        };
        assert_eq!(yuv([255, 0, 0]), [63, 102, 240]);
        assert_eq!(yuv([0, 255, 0]), [172, 42, 26]);
        assert_eq!(yuv([0, 0, 255]), [32, 240, 118]);
        assert_eq!(yuv([0, 0, 0]), [16, 128, 128]);
        assert_eq!(yuv([255, 255, 255]), [235, 128, 128]);
    }

    #[test]
    fn a_still_has_the_asked_format_and_the_size_of_its_picture() {
        let rgba = [200; 32 * 24 * 4];
        for (quality, signature) in [(None, &b"\x89PNG"[..]), (Some(92), &[0xFF, 0xD8])] {
            let (image, width, height) = encode_still(&rgba, (32, 24), quality).unwrap();
            assert!(image.starts_with(signature), "{quality:?}");
            assert_eq!((width, height), (32, 24));
        }
        // JPEG has no larger side than 65,535 pixels.
        assert_eq!(encode_still(&[], (70_000, 1), Some(92)), None);
    }

    #[test]
    fn a_jpeg_and_a_png_keep_the_size_and_the_pixels_of_a_picture() {
        let rgba = [200, 100, 50, 255].repeat(32 * 24);
        let jpeg = encode_rgba_to_jpeg(&rgba, 32, 24, 90).unwrap();
        let (decoded, width, height) = decode_jpeg_to_rgba(&jpeg).unwrap();
        assert_eq!((width, height), (32, 24));
        assert_eq!(decoded.len(), rgba.len());
        assert!(decoded.iter().zip(&rgba).all(|(a, b)| a.abs_diff(*b) < 8));

        let png = encode_rgba_to_png(&rgba, 32, 24).unwrap();
        assert_eq!(decode_png_to_rgba(&png).unwrap(), (rgba, 32, 24));
    }

    #[test]
    fn an_odd_picture_keeps_its_columns_in_every_row() {
        let (width, height) = (1_283, 9);
        let mut rgba = vec![0; width * height * 4];
        for row in rgba.chunks_exact_mut(width * 4) {
            row[640 * 4..641 * 4].fill(255);
        }
        let (even, even_width, even_height) = even_frame(&rgba, width, height).unwrap();
        assert_eq!((even_width, even_height), (1_282, 8));
        assert_eq!(even.len(), 1_282 * 8 * 4);
        for row in even.chunks_exact(even_width * 4) {
            assert_eq!(row.iter().position(|&byte| byte == 255), Some(640 * 4));
        }
    }

    #[test]
    fn an_even_width_needs_no_copy() {
        let rgba = vec![7; 4 * 3 * 4];
        let (even, width, height) = even_frame(&rgba, 4, 3).unwrap();
        assert!(matches!(even, Cow::Borrowed(_)));
        assert_eq!((even.len(), width, height), (4 * 2 * 4, 4, 2));
    }

    #[test]
    fn a_picture_with_another_length_or_without_a_block_is_refused() {
        for (length, width, height) in [(4 * 4 * 4 - 1, 4, 4), (4 * 4 * 4 + 4, 4, 4), (0, 0, 0)] {
            assert!(even_frame(&vec![0; length], width, height).is_err());
        }
        assert!(even_frame(&[0; 8 * 4], 1, 8).is_err());
        assert!(even_frame(&[0; 8 * 4], 8, 1).is_err());
    }

    #[test]
    fn nal_units_have_no_start_code_and_no_trailing_zero() {
        let stream = [
            0, 0, 0, 1, 0x67, 0x42, 0, 0x1E, // SPS, with a zero inside
            0, 0, 1, 0x68, 0xCE, // PPS, with the short start code
            0, 0, 0, 0, 1, 0x65, 0x88, 0, 0, // slice, with extra zeros around it
        ];
        let units: Vec<_> = annexb_nal_units(&stream).collect();
        assert_eq!(
            units,
            [&[0x67, 0x42, 0, 0x1E][..], &[0x68, 0xCE], &[0x65, 0x88]]
        );
        assert_eq!(
            extract_annexb_sps_pps(&stream),
            [0, 0, 0, 1, 0x67, 0x42, 0, 0x1E, 0, 0, 0, 1, 0x68, 0xCE]
        );
        for empty in [&[][..], &[0, 0], &[0, 0, 1], &[1, 2, 3, 4]] {
            assert_eq!(annexb_nal_units(empty).count(), 0);
        }
    }

    #[test]
    fn a_keyframe_states_that_no_picture_is_reordered() {
        // The SPS is one of VideoToolbox. The PPS has the short start code.
        let sps = [0x27, 0x64, 0x00, 0x1E, 0xAC, 0x56, 0x80, 0xA0, 0x33, 0x90];
        let declared = [
            0x27, 0x64, 0x00, 0x1E, 0xAC, 0x56, 0x80, 0xA0, 0x33, 0xA0, 0x1B, 0x41, 0x10, 0x8D,
            0x40,
        ];
        let (long, short) = ([0, 0, 0, 1], [0, 0, 1]);
        let (delimiter, pps, slice) = ([0x09, 0x10], [0x68, 0xCE], [0x65, 0x88, 0x84]);
        let access_unit = [
            &long[..],
            &delimiter,
            &long,
            &sps,
            &short,
            &pps,
            &long,
            &slice,
        ]
        .concat();
        let (changed, parameter_sets) = without_reordering(access_unit);
        assert_eq!(
            changed,
            [
                &long[..],
                &delimiter,
                &long,
                &declared,
                &long,
                &pps,
                &long,
                &slice
            ]
            .concat()
        );
        assert_eq!(parameter_sets, [&long[..], &declared, &long, &pps].concat());
        // A second call finds the statement, and a picture without an SPS needs none.
        assert_eq!(
            without_reordering(changed.clone()),
            (changed, parameter_sets)
        );
        let predicted = [&short[..], &[0x41, 0x9A, 0x00]].concat();
        assert_eq!(
            without_reordering(predicted.clone()),
            (predicted, Vec::new())
        );
    }
}
