//! One page of decoded frames of a recording.

use std::io::{Read, Seek};
use std::time::Instant;

use super::fmp4::{Fmp4Index, Sample};
use super::CodecError;
use crate::platform::media::encode_rgba_to_jpeg;
use crate::platform::recording::{DecodePacing, DECODING_TOO_SLOW};
use crate::proto::leapmux::v1::MediaRecordedStill;

const JPEG_QUALITY: u8 = 85;

/// The access units to decode for one page, and the pictures that the page shows.
#[derive(Debug, PartialEq, Eq)]
pub struct PagePlan {
    /// The keyframe at or before the first picture of the page.
    first: usize,
    /// The pictures of the page.
    wanted: Vec<usize>,
}

impl PagePlan {
    /// The first picture is the first one at or after `start_offset_ms`. The plan is empty when
    /// no picture follows that time.
    pub fn new(samples: &[Sample], start_offset_ms: i64, max_frames: i32, target_fps: i32) -> Self {
        let mut pacing = DecodePacing::new(start_offset_ms, max_frames, target_fps);
        let wanted: Vec<usize> = (0..samples.len())
            .filter(|&index| pacing.takes(samples[index].offset_ms))
            .collect();
        let first = wanted.first().map_or(0, |&first| {
            samples[..=first]
                .iter()
                .rposition(|sample| sample.keyframe)
                .unwrap_or(0)
        });
        Self { first, wanted }
    }

    pub fn is_empty(&self) -> bool {
        self.wanted.is_empty()
    }
}

/// A session of an H.264 decoder. A picture can come out later than its access unit goes in, so
/// the decoder identifies each picture by the time of its access unit, and never by its order.
pub trait DecoderSession {
    /// Takes one access unit, and gives the pictures that are ready to `page`.
    ///
    /// # Errors
    /// Returns an error when the session cannot continue.
    fn push(
        &mut self,
        offset_ms: i64,
        access_unit: &[u8],
        page: &mut DecodedPage,
    ) -> Result<(), CodecError>;

    /// Gives the pictures that the decoder still holds to `page`. No access unit follows.
    ///
    /// # Errors
    /// Returns an error when the session cannot continue.
    fn finish(&mut self, page: &mut DecodedPage) -> Result<(), CodecError>;
}

/// The pictures of one page, as they come out of a decoder.
pub struct DecodedPage {
    missing: Vec<i64>,
    stills: Vec<MediaRecordedStill>,
}

impl DecodedPage {
    /// `wanted` has the time of each picture of the page.
    pub fn new(wanted: Vec<i64>) -> Self {
        Self {
            stills: Vec::with_capacity(wanted.len()),
            missing: wanted,
        }
    }

    /// Reports whether the page still needs the picture at `offset_ms`. A decoder converts only
    /// such a picture to RGBA.
    pub fn needs(&self, offset_ms: i64) -> bool {
        self.missing.contains(&offset_ms)
    }

    pub fn is_complete(&self) -> bool {
        self.missing.is_empty()
    }

    /// Adds the picture at `offset_ms` when the page needs it.
    ///
    /// # Errors
    /// Returns an error when the picture does not fit a JPEG image.
    pub fn add(
        &mut self,
        offset_ms: i64,
        rgba: &[u8],
        width: u32,
        height: u32,
    ) -> Result<(), CodecError> {
        let Some(position) = self
            .missing
            .iter()
            .position(|&missing| missing == offset_ms)
        else {
            return Ok(());
        };
        let image =
            encode_rgba_to_jpeg(rgba, width, height, JPEG_QUALITY).map_err(CodecError::Refused)?;
        self.missing.remove(position);
        self.stills.push(MediaRecordedStill {
            offset_ms,
            time_unix_ms: offset_ms,
            media_type: "image/jpeg".into(),
            image,
            ..Default::default()
        });
        Ok(())
    }

    /// The pictures in the order of their time.
    pub fn into_stills(mut self) -> Vec<MediaRecordedStill> {
        self.stills.sort_by_key(|still| still.offset_ms);
        for (position, still) in self.stills.iter_mut().enumerate() {
            still.index = position as i32;
        }
        self.stills
    }
}

/// Decodes the pictures of `plan`. A damaged picture is absent from the result. A page that takes
/// longer than `deadline` ends with the pictures until then.
///
/// # Errors
/// Returns an error when the file cannot be read, when the decoder fails, or when it gives none
/// of the pictures.
pub fn decode_page(
    file: &mut (impl Read + Seek),
    index: &Fmp4Index,
    plan: &PagePlan,
    decoder: &mut dyn DecoderSession,
    deadline: Instant,
) -> Result<Vec<MediaRecordedStill>, CodecError> {
    let Some(&last) = plan.wanted.last() else {
        return Ok(Vec::new());
    };
    let wanted = plan
        .wanted
        .iter()
        .map(|&wanted| index.samples[wanted].offset_ms);
    let mut page = DecodedPage::new(wanted.collect());
    let mut is_late = false;
    for sample in &index.samples[plan.first..=last] {
        is_late = Instant::now() >= deadline;
        if is_late {
            // The caller asks for the rest from the last picture of this page.
            break;
        }
        let access_unit = index
            .access_unit(file, sample)
            .map_err(CodecError::Refused)?;
        decoder.push(sample.offset_ms, &access_unit, &mut page)?;
    }
    if !page.is_complete() && !is_late {
        decoder.finish(&mut page)?;
    }
    let stills = page.into_stills();
    if stills.is_empty() {
        return Err(CodecError::Refused(if is_late {
            DECODING_TOO_SLOW.into()
        } else {
            "the decoder gave no picture of this page".into()
        }));
    }
    Ok(stills)
}

#[cfg(test)]
mod tests {
    use std::collections::VecDeque;
    use std::io::Cursor;

    use super::super::fmp4::fixture::{recording, Picture};
    use super::*;
    use crate::platform::media::decode_jpeg_to_rgba;

    /// A deadline that the decoding of a test does not reach.
    fn in_time() -> Instant {
        Instant::now() + std::time::Duration::from_secs(600)
    }

    /// A decoder whose pictures show the number of their access unit, and come out `delay`
    /// access units later.
    struct LateDecoder {
        delay: usize,
        held: VecDeque<(i64, u8)>,
        pushed: usize,
        damaged: Option<u8>,
    }

    impl LateDecoder {
        fn new(delay: usize) -> Self {
            Self {
                delay,
                held: VecDeque::new(),
                pushed: 0,
                damaged: None,
            }
        }

        fn release(&mut self, keep: usize, page: &mut DecodedPage) -> Result<(), CodecError> {
            while self.held.len() > keep {
                let Some((offset_ms, number)) = self.held.pop_front() else {
                    break;
                };
                if page.needs(offset_ms) && self.damaged != Some(number) {
                    let rgba = [number, number, number, 255].repeat(16 * 16);
                    page.add(offset_ms, &rgba, 16, 16)?;
                }
            }
            Ok(())
        }
    }

    impl DecoderSession for LateDecoder {
        fn push(
            &mut self,
            offset_ms: i64,
            access_unit: &[u8],
            page: &mut DecodedPage,
        ) -> Result<(), CodecError> {
            self.pushed += 1;
            let number = *access_unit.last().expect("an access unit has a payload");
            self.held.push_back((offset_ms, number));
            self.release(self.delay, page)
        }

        fn finish(&mut self, page: &mut DecodedPage) -> Result<(), CodecError> {
            self.release(0, page)
        }
    }

    /// A recording at 30 fps with a keyframe every 10 pictures. The last byte of each picture is
    /// its number.
    fn numbered_recording(count: u8) -> Cursor<Vec<u8>> {
        let pictures: Vec<Picture> = (0..count)
            .map(|number| {
                let keyframe = number % 10 == 0;
                let mut annex_b = vec![0, 0, 0, 1, if keyframe { 0x65 } else { 0x41 }];
                annex_b.resize(1_000, 0x55);
                annex_b.push(number + 1);
                Picture {
                    offset_ms: i64::from(number) * 33,
                    keyframe,
                    annex_b,
                }
            })
            .collect();
        Cursor::new(recording(&pictures))
    }

    /// The time and the number of each picture. The number comes from the pixels.
    fn numbers(stills: &[MediaRecordedStill]) -> Vec<(i64, u8)> {
        stills
            .iter()
            .map(|still| {
                let (rgba, _, _) = decode_jpeg_to_rgba(&still.image).unwrap();
                (still.offset_ms, rgba[0] - 1)
            })
            .collect()
    }

    #[test]
    fn a_late_picture_keeps_the_time_of_its_access_unit() {
        let mut file = numbered_recording(40);
        let index = Fmp4Index::read(&mut file).unwrap();
        for delay in [0, 1, 4, 100] {
            for (start, count, fps) in [(12, 5, 30), (0, 3, 10), (37, 30, 30), (23, 1, 0)] {
                let plan = PagePlan::new(&index.samples, start * 33, count, fps);
                let mut decoder = LateDecoder::new(delay);
                let stills =
                    decode_page(&mut file, &index, &plan, &mut decoder, in_time()).unwrap();
                let step = if fps == 10 { 4 } else { 1 };
                let expected: Vec<_> = (0..)
                    .map(|i| start + i * step)
                    .take(plan.wanted.len())
                    .map(|n| (n * 33, n as u8))
                    .collect();
                assert_eq!(numbers(&stills), expected, "delay {delay}, start {start}");
                let positions: Vec<_> = stills.iter().map(|still| still.index).collect();
                assert_eq!(positions, (0..stills.len() as i32).collect::<Vec<_>>());
            }
        }
    }

    #[test]
    fn decoding_starts_at_the_last_keyframe_before_the_page() {
        let mut file = numbered_recording(40);
        let index = Fmp4Index::read(&mut file).unwrap();
        for (start, pushed) in [(25, 6), (30, 1), (39, 10)] {
            let plan = PagePlan::new(&index.samples, start * 33, 1, 0);
            let mut decoder = LateDecoder::new(4);
            decode_page(&mut file, &index, &plan, &mut decoder, in_time()).unwrap();
            assert_eq!(decoder.pushed, pushed, "start {start}");
        }
    }

    #[test]
    fn a_page_ends_at_its_limit_or_at_the_last_picture() {
        let mut file = numbered_recording(30);
        let index = Fmp4Index::read(&mut file).unwrap();
        let pictures = |start, count, fps| {
            PagePlan::new(&index.samples, start, count, fps)
                .wanted
                .len()
        };
        assert_eq!(pictures(0, 30, 30), 30);
        assert_eq!(pictures(0, 29, 30), 29);
        assert_eq!(pictures(29 * 33, 30, 30), 1);
        assert_eq!(pictures(29 * 33 + 1, 30, 30), 0, "after the last picture");
        assert_eq!(pictures(1_000_000, 1, 0), 0);
        assert_eq!(pictures(0, 1, 0), 1);
    }

    #[test]
    fn a_page_without_any_picture_is_an_error() {
        /// Accepts each access unit and gives nothing.
        struct SilentDecoder;
        impl DecoderSession for SilentDecoder {
            fn push(&mut self, _: i64, _: &[u8], _: &mut DecodedPage) -> Result<(), CodecError> {
                Ok(())
            }
            fn finish(&mut self, _: &mut DecodedPage) -> Result<(), CodecError> {
                Ok(())
            }
        }
        let mut file = numbered_recording(10);
        let index = Fmp4Index::read(&mut file).unwrap();
        let plan = PagePlan::new(&index.samples, 0, 5, 30);
        assert!(decode_page(&mut file, &index, &plan, &mut SilentDecoder, in_time()).is_err());
    }

    #[test]
    fn a_damaged_picture_is_absent_and_the_others_keep_their_time() {
        let mut file = numbered_recording(10);
        let index = Fmp4Index::read(&mut file).unwrap();
        let plan = PagePlan::new(&index.samples, 0, 4, 30);
        let mut decoder = LateDecoder::new(2);
        decoder.damaged = Some(2);
        let stills = decode_page(&mut file, &index, &plan, &mut decoder, in_time()).unwrap();
        assert_eq!(numbers(&stills), [(0, 0), (66, 2), (99, 3)]);
    }

    #[test]
    fn one_page_reads_less_than_two_keyframe_intervals() {
        /// Counts the bytes that the reader gives.
        struct CountingFile {
            file: Cursor<Vec<u8>>,
            read: usize,
        }
        impl Read for CountingFile {
            fn read(&mut self, buffer: &mut [u8]) -> std::io::Result<usize> {
                let count = self.file.read(buffer)?;
                self.read += count;
                Ok(count)
            }
        }
        impl Seek for CountingFile {
            fn seek(&mut self, position: std::io::SeekFrom) -> std::io::Result<u64> {
                self.file.seek(position)
            }
        }
        let recording = numbered_recording(100);
        let interval = recording.get_ref().len() / 10;
        let mut file = CountingFile {
            file: recording,
            read: 0,
        };
        let index = Fmp4Index::read(&mut file).unwrap();
        let plan = PagePlan::new(&index.samples, 55 * 33, 5, 30);
        decode_page(
            &mut file,
            &index,
            &plan,
            &mut LateDecoder::new(0),
            in_time(),
        )
        .unwrap();
        assert!(
            file.read < 2 * interval,
            "{} of {interval} bytes",
            file.read
        );
    }
}
