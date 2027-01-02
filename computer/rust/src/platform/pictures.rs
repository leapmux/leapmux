//! The rules for the pictures of a stream. Nothing here depends on the operating system.

#[cfg(any(target_os = "linux", target_os = "windows", test))]
use std::borrow::Cow;

use crate::flow::{EncoderTier, FlowController, MAX_TARGET_FPS, MIN_TARGET_FPS};
use crate::proto::leapmux::v1::{ComputerDisplay, MediaCodec, MediaStreamConfig, MediaVideoFrame};

/// Decodes a PNG image into `(rgba, width, height)` using pure-Rust `png`.
///
/// # Errors
/// Returns an error string if PNG decoding fails.
pub fn decode_png_to_rgba(png_bytes: &[u8]) -> Result<(Vec<u8>, u32, u32), String> {
    let mut decoder = png::Decoder::new(std::io::Cursor::new(png_bytes));
    decoder.set_transformations(png::Transformations::EXPAND | png::Transformations::STRIP_16);
    let mut reader = decoder
        .read_info()
        .map_err(|e| format!("PNG header read failed: {e}"))?;
    // A viewer supplies the PNG. Check its decoded dimensions before allocating pixels.
    let (width, height) = reader.info().size();
    if width > crate::flow::MAX_ENCODED_SIDE || height > crate::flow::MAX_ENCODED_SIDE {
        return Err("The selected picture is too large".into());
    }
    let mut buf = vec![0_u8; reader.output_buffer_size()];
    let info = reader
        .next_frame(&mut buf)
        .map_err(|e| format!("PNG frame decode failed: {e}"))?;
    let bytes = &buf[..info.buffer_size()];
    let rgba = match info.color_type {
        png::ColorType::Rgba => {
            buf.truncate(info.buffer_size());
            buf
        }
        png::ColorType::Rgb => {
            let mut out = Vec::with_capacity((info.width as usize) * (info.height as usize) * 4);
            for chunk in bytes.as_chunks::<3>().0 {
                out.extend_from_slice(&[chunk[0], chunk[1], chunk[2], 255]);
            }
            out
        }
        png::ColorType::Grayscale => {
            let mut out = Vec::with_capacity((info.width as usize) * (info.height as usize) * 4);
            for &g in bytes {
                out.extend_from_slice(&[g, g, g, 255]);
            }
            out
        }
        png::ColorType::GrayscaleAlpha => {
            let mut out = Vec::with_capacity((info.width as usize) * (info.height as usize) * 4);
            for chunk in bytes.as_chunks::<2>().0 {
                out.extend_from_slice(&[chunk[0], chunk[0], chunk[0], chunk[1]]);
            }
            out
        }
        other @ png::ColorType::Indexed => {
            return Err(format!("unsupported PNG color type {other:?}"));
        }
    };
    Ok((rgba, info.width, info.height))
}

/// The bitrate of a small stream, such as the one of the low tier.
pub const LOW_TIER_KBPS: u32 = 1_500;

/// The highest frame rate that a viewer asks for.
#[must_use]
pub fn highest_frame_rate(config: &MediaStreamConfig) -> u32 {
    u32::try_from(config.max_fps)
        .ok()
        .filter(|fps| *fps > 0)
        .map_or(30, |fps| fps.clamp(MIN_TARGET_FPS, MAX_TARGET_FPS))
}

/// The bitrate of a stream with this configuration, whose pictures have the size `picture`. It does
/// not follow the present rate, which falls during congestion: `FlowController::live_bitrate` lowers
/// the bitrate then.
///
/// The bitrate grows with the side of a picture and not with its area. Four times the pixels of a
/// desktop needed 2.4 times the data (scrolled text, `VideoToolbox`, 1512x982 and 3024x1964).
#[must_use]
pub fn stream_bitrate_kbps(config: &MediaStreamConfig, picture: (u32, u32)) -> u32 {
    /// For a picture of at most `FULL_HD` pixels.
    const KBPS_PER_FRAME: f64 = 120.0;
    const FULL_HD: f64 = 1920.0 * 1080.0;
    if FlowController::select_tier(config.max_width, config.max_fps) == EncoderTier::Low {
        return LOW_TIER_KBPS;
    }
    let pixels = f64::from(picture.0) * f64::from(picture.1);
    let growth = (pixels / FULL_HD).sqrt().max(1.0);
    let kbps = f64::from(highest_frame_rate(config)) * KBPS_PER_FRAME * growth;
    (kbps.round() as u32).clamp(1_000, 8_000)
}

/// Returns the pixels of a picture in the size `to`, without a copy when it has that size.
#[cfg(any(target_os = "linux", target_os = "windows", test))]
#[must_use]
pub fn resized(rgba: &[u8], from: (u32, u32), to: (u32, u32)) -> Cow<'_, [u8]> {
    if from == to {
        Cow::Borrowed(rgba)
    } else {
        Cow::Owned(crate::flow::resize_rgba(rgba, from.0, from.1, to.0, to.1))
    }
}

/// Returns the pixels of a picture in the size `to` with its own aspect ratio, without a copy when it
/// has that size. Black bars fill the rest.
///
/// One video file holds one picture size. A recording therefore keeps the size of its first picture
/// when somebody selects another display.
#[cfg(any(target_os = "linux", target_os = "windows", test))]
#[must_use]
pub fn fitted(rgba: &[u8], from: (u32, u32), to: (u32, u32)) -> Cow<'_, [u8]> {
    if from == to {
        return Cow::Borrowed(rgba);
    }
    let [from_width, from_height, width, height] =
        [from.0, from.1, to.0, to.1].map(|side| u64::from(side.max(1)));
    // The side that reaches the edge of `to` first decides the scale of both. macOS scales in its
    // bridge, and rounds to the nearest pixel also.
    let rounded = |product: u64, divisor: u64| ((product + divisor / 2) / divisor).max(1);
    let (image_width, image_height) = if from_width * height > from_height * width {
        (width, rounded(from_height * width, from_width))
    } else {
        (rounded(from_width * height, from_height), height)
    };
    let image = crate::flow::resize_rgba(
        rgba,
        from.0,
        from.1,
        image_width as u32,
        image_height as u32,
    );
    let [width, height, image_width, image_height] =
        [width, height, image_width, image_height].map(|side| side as usize);
    let mut pixels = [0, 0, 0, 255].repeat(width * height);
    let (left, top) = ((width - image_width) / 2, (height - image_height) / 2);
    let rows = pixels.chunks_exact_mut(width * 4).skip(top);
    for (row, image_row) in rows.zip(image.chunks_exact(image_width * 4)) {
        row[left * 4..][..image_row.len()].copy_from_slice(image_row);
    }
    Cow::Owned(pixels)
}

/// A JPEG picture as a frame of a stream.
#[must_use]
pub fn jpeg_frame(data: Vec<u8>, width: u32, height: u32) -> MediaVideoFrame {
    MediaVideoFrame {
        codec: MediaCodec::Jpeg as i32,
        keyframe: true,
        encoded_width: width as i32,
        encoded_height: height as i32,
        data,
        ..Default::default()
    }
}

/// Adds the number and the display to an encoded frame, which has the time of its capture.
#[must_use]
pub fn describe(display: &ComputerDisplay, frame: MediaVideoFrame, seq: u64) -> MediaVideoFrame {
    MediaVideoFrame {
        seq,
        source_width: display.physical_width,
        source_height: display.physical_height,
        logical_width: display.logical_width,
        logical_height: display.logical_height,
        display_id: display.display_id.clone(),
        ..frame
    }
}

/// Encodes an RGBA buffer into baseline JPEG bytes using pure-Rust `jpeg-encoder`.
///
/// # Errors
/// Returns an error string if dimensions exceed u16 or encoding fails.
pub fn encode_rgba_to_jpeg(
    rgba: &[u8],
    width: u32,
    height: u32,
    quality: u8,
) -> Result<Vec<u8>, String> {
    let w = u16::try_from(width).map_err(|_| "image width exceeds JPEG limit".to_string())?;
    let h = u16::try_from(height).map_err(|_| "image height exceeds JPEG limit".to_string())?;
    let mut out = Vec::new();
    let encoder = jpeg_encoder::Encoder::new(&mut out, quality.clamp(10, 100));
    encoder
        .encode(rgba, w, h, jpeg_encoder::ColorType::Rgba)
        .map_err(|e| format!("JPEG encode failed: {e}"))?;
    Ok(out)
}

/// Encodes the picture of a desktop as PNG, in the colors of sRGB and without its alpha.
///
/// The ordinary compression makes a page of text up to five times smaller than the fast one. For a
/// photo, it needs about ten times as long and saves nothing. So both encode a small part of the
/// picture first, and the better one then encodes all of it.
///
/// Linux and Windows always use the fast one: `media::encode_rgba_to_png`.
///
/// # Errors
/// Returns an error when `rgba` does not have the size of the picture.
#[cfg(any(target_os = "macos", test))]
pub fn encode_desktop_png(
    rgba: &[u8],
    width: u32,
    height: u32,
) -> Result<Vec<u8>, png::EncodingError> {
    use png::{Compression, FilterType};

    /// The sample holds this number of rows out of each `SAMPLE_INTERVAL` ones.
    const SAMPLE_ROWS: usize = 8;
    const SAMPLE_INTERVAL: usize = 128;

    let encode = |rgb: &[u8], height: u32, is_fast: bool| {
        let mut out = Vec::new();
        let mut encoder = png::Encoder::new(&mut out, width, height);
        encoder.set_color(png::ColorType::Rgb);
        encoder.set_depth(png::BitDepth::Eight);
        encoder.set_source_srgb(png::SrgbRenderingIntent::Perceptual);
        let (compression, filter) = if is_fast {
            (Compression::Fast, FilterType::Paeth)
        } else {
            (Compression::Default, FilterType::NoFilter)
        };
        encoder.set_compression(compression);
        encoder.set_filter(filter);
        encoder.write_header()?.write_image_data(rgb)?;
        Ok::<_, png::EncodingError>(out)
    };
    let (pixels, _) = rgba.as_chunks::<4>();
    let rgb: Vec<u8> = pixels
        .iter()
        .flat_map(|[r, g, b, _]| [*r, *g, *b])
        .collect();
    let row = width as usize * 3;
    let sample: Vec<_> = rgb
        .chunks_exact((row * SAMPLE_ROWS).max(1))
        .step_by(SAMPLE_INTERVAL / SAMPLE_ROWS)
        .flatten()
        .copied()
        .collect();
    let is_fast = match sample.len().checked_div(row) {
        // A small picture needs little time in any case.
        None | Some(0) => false,
        Some(rows) => {
            let small = encode(&sample, rows as u32, false)?.len();
            // The longer time must save at least a fifth.
            small * 5 > encode(&sample, rows as u32, true)?.len() * 4
        }
    };
    encode(&rgb, height, is_fast)
}

#[cfg(test)]
pub(super) mod tests {
    use super::*;
    use crate::platform::media::{decode_png_to_rgba, encode_rgba_to_png};

    /// Gives the same numbers in each run, without a relation between two neighbors.
    pub(in crate::platform) fn random() -> impl Iterator<Item = u32> {
        // The generator `xorshift32`.
        std::iter::successors(Some(1_u32), |last| {
            let next = last ^ (last << 13);
            let next = next ^ (next >> 17);
            Some(next ^ (next << 5))
        })
    }

    #[test]
    fn a_png_of_text_is_small_and_one_of_a_photo_is_fast() {
        const SIZE: (usize, usize) = (640, 400);
        /// The second byte of the data states the compression.
        fn compression(png: &[u8]) -> u8 {
            let data = png.windows(4).position(|name| name == b"IDAT").unwrap();
            png[data + 5]
        }
        // Each character has a cell of 8 x 16 pixels, and one of 26 forms.
        let letters: Vec<u32> = random().take(SIZE.0 / 8 * SIZE.1 / 16).collect();
        let text = (0..SIZE.0 * SIZE.1).flat_map(|place| {
            let (x, y) = (place % SIZE.0, place / SIZE.0);
            let form = letters[y / 16 * (SIZE.0 / 8) + x / 8] % 26 * 7_919;
            let is_dark = (2..13).contains(&(y % 16)) && form >> (x % 8 + y % 16 / 3) & 1 == 1;
            let tone = if is_dark { 30 } else { 250 };
            [tone, tone, tone, 255]
        });
        // A sky whose colors change slowly, with the noise of a camera.
        let noise = random().take(SIZE.0 * SIZE.1).enumerate();
        let photo = noise.flat_map(|(place, noise)| {
            let tone = (place % SIZE.0 / 8 + place / SIZE.0 / 4) as u8;
            let grain = noise.to_le_bytes().map(|noise| noise % 12);
            let sky = [40 + tone / 2, 60 + tone / 2, 70 + tone / 2];
            [sky[0] + grain[0], sky[1] + grain[1], sky[2] + grain[2], 255]
        });
        let (text, photo): (Vec<u8>, Vec<u8>) = (text.collect(), photo.collect());
        let (width, height) = (SIZE.0 as u32, SIZE.1 as u32);
        let encode = |rgba: &[u8]| {
            let png = encode_desktop_png(rgba, width, height).unwrap();
            assert_eq!(
                decode_png_to_rgba(&png).unwrap(),
                (rgba.to_vec(), width, height)
            );
            let fast = encode_rgba_to_png(rgba, width, height).unwrap();
            (compression(&png), png.len(), fast.len())
        };
        let (setting, size, fast) = encode(&text);
        assert!(
            setting == 0x9C && size * 2 < fast,
            "{setting:#x}, {size}, {fast}"
        );
        let (setting, size, fast) = encode(&photo);
        assert!(
            setting == 0x01 && size < fast,
            "{setting:#x}, {size}, {fast}"
        );
    }

    #[test]
    fn a_png_of_a_desktop_is_opaque_and_states_its_colors() {
        for (width, height) in [(1, 1), (3, 2), (1, 9)] {
            // ScreenCaptureKit leaves the alpha open.
            let rgba = [10, 20, 30, 0].repeat((width * height) as usize);
            let png = encode_desktop_png(&rgba, width, height).unwrap();
            assert!(png.windows(4).any(|name| name == b"sRGB"));
            let opaque = [10, 20, 30, 255].repeat((width * height) as usize);
            assert_eq!(decode_png_to_rgba(&png).unwrap(), (opaque, width, height));
        }
        for (rgba, width, height) in [(&[0; 4][..], 2, 1), (&[], 0, 0), (&[0; 400], 0, 1)] {
            assert!(encode_desktop_png(rgba, width, height).is_err());
        }
    }

    #[test]
    fn the_bitrate_follows_the_tier_and_the_requested_rate() {
        let config = |max_width, max_fps| MediaStreamConfig {
            max_width,
            max_height: 600,
            max_fps,
            ..Default::default()
        };
        let full_hd = (1920, 1080);
        let bitrate =
            |max_width, max_fps| stream_bitrate_kbps(&config(max_width, max_fps), full_hd);
        assert_eq!(bitrate(800, 60), LOW_TIER_KBPS);
        assert_eq!(bitrate(1920, 10), LOW_TIER_KBPS);
        assert_eq!(bitrate(1920, 20), 2_400);
        assert_eq!(bitrate(1920, 30), 3_600);
        assert_eq!(bitrate(1920, 60), 7_200);
        // A viewer that gives no valid rate gets 30 pictures in each second.
        for absent in [0, -1] {
            assert_eq!(bitrate(1920, absent), 3_600, "{absent}");
        }
        assert_eq!(bitrate(1920, i32::MAX), 7_200);
        let no_viewer = MediaStreamConfig::default();
        assert_eq!(stream_bitrate_kbps(&no_viewer, (0, 0)), 3_600);
    }

    #[test]
    fn a_larger_picture_gets_more_data_and_a_smaller_one_no_less() {
        let bitrate = |max_fps, picture| {
            let config = MediaStreamConfig {
                max_width: 1920,
                max_fps,
                ..Default::default()
            };
            stream_bitrate_kbps(&config, picture)
        };
        for (picture, expected) in [
            ((640, 480), 3_600),
            ((1512, 982), 3_600),
            // A MacBook, a 4K display, and the largest picture.
            ((3024, 1964), 6_093),
            ((3840, 2160), 7_200),
            ((4096, 2304), 7_680),
        ] {
            assert_eq!(bitrate(30, picture), expected, "{picture:?}");
        }
        assert_eq!(bitrate(60, (4096, 2304)), 8_000);
        assert_eq!(bitrate(10, (4096, 2304)), LOW_TIER_KBPS);
    }

    #[test]
    fn a_picture_of_another_size_fits_into_the_first_one_with_black_bars() {
        const WHITE: [u8; 4] = [255; 4];
        const BLACK: [u8; 4] = [0, 0, 0, 255];
        let fit = |from: (u32, u32), to: (u32, u32)| {
            let source = WHITE.repeat((from.0 * from.1) as usize);
            let pixels = fitted(&source, from, to);
            assert_eq!(pixels.len(), (to.0 * to.1 * 4) as usize);
            // The columns and the rows of the image, each as its start and its end.
            let (mut columns, mut rows) = ((to.0, 0), (to.1, 0));
            for (index, pixel) in pixels.as_chunks::<4>().0.iter().enumerate() {
                let (x, y) = (index as u32 % to.0, index as u32 / to.0);
                if *pixel == WHITE {
                    columns = (columns.0.min(x), columns.1.max(x + 1));
                    rows = (rows.0.min(y), rows.1.max(y + 1));
                } else {
                    assert_eq!(*pixel, BLACK);
                }
            }
            (columns, rows)
        };
        // A larger and a smaller picture with bars above and below, and with bars at the sides.
        assert_eq!(fit((200, 50), (100, 100)), ((0, 100), (37, 62)));
        assert_eq!(fit((20, 40), (80, 80)), ((20, 60), (0, 80)));
        // 66.7 rows become 67, and the larger bar is below.
        assert_eq!(fit((3, 2), (100, 100)), ((0, 100), (16, 83)));
        // The same aspect ratio needs no bar.
        assert_eq!(fit((50, 25), (100, 50)), ((0, 100), (0, 50)));
        // A picture that is almost a line keeps one row.
        assert_eq!(fit((1_000, 1), (100, 50)), ((0, 100), (24, 25)));

        let source = WHITE.repeat(4);
        assert!(matches!(
            fitted(&source, (2, 2), (2, 2)),
            Cow::Borrowed(pixels) if pixels == source
        ));
    }

    #[test]
    fn a_frame_describes_its_display() {
        let display = ComputerDisplay {
            display_id: "right".into(),
            logical_width: 960.0,
            logical_height: 540.0,
            physical_width: 1920,
            physical_height: 1080,
            ..Default::default()
        };
        let frame = MediaVideoFrame {
            captured_unix_us: 7,
            ..jpeg_frame(vec![1, 2], 640, 360)
        };
        let frame = describe(&display, frame, 5);
        assert_eq!((frame.seq, frame.captured_unix_us), (5, 7));
        assert_eq!((frame.encoded_width, frame.encoded_height), (640, 360));
        assert_eq!((frame.source_width, frame.source_height), (1920, 1080));
        assert_eq!((frame.display_id.as_str(), frame.data.len()), ("right", 2));
        assert!(frame.keyframe && frame.codec == MediaCodec::Jpeg as i32);
    }
}
