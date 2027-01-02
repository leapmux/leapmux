//! Pure-Rust reader of the fragmented MP4 recordings that `mediarecord/fmp4.go` writes.
//!
//! The index holds only the position and the time of each sample. A caller then reads the
//! samples that it needs, because a recording can have 500 MB.

use std::io::{Read, Seek, SeekFrom};
use std::ops::Range;

/// One picture of a recording.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Sample {
    pub offset_ms: i64,
    pub keyframe: bool,
    position: u64,
    size: u32,
}

/// The H.264 pictures of a recording, in the order of their time.
#[derive(Debug)]
pub struct Fmp4Index {
    /// The SPS and the PPS of the `avcC` box, in Annex B form.
    parameter_sets: Vec<u8>,
    pub samples: Vec<Sample>,
}

impl Fmp4Index {
    /// Reads the headers of the recording and skips its picture data.
    ///
    /// # Errors
    /// Returns an error when the file cannot be read or holds no picture.
    pub fn read(file: &mut (impl Read + Seek)) -> Result<Self, String> {
        let end = file.seek(SeekFrom::End(0)).map_err(read_error)?;
        let mut track = Track::default();
        let mut fragment = None;
        let mut samples = Vec::new();
        let mut position = 0;
        while let Some((kind, body)) = read_box_header(file, position, end)? {
            position = body.end;
            match &kind {
                b"moov" => track.read_moov(&read_range(file, body)?),
                b"moof" => {
                    fragment = Fragment::parse(&read_range(file, body)?, track.default_duration);
                }
                b"mdat" => {
                    if let Some(fragment) = fragment.take() {
                        fragment.locate(track.timescale, body, &mut samples);
                    }
                }
                _ => {}
            }
        }
        if samples.is_empty() {
            return Err("the recording holds no H.264 picture".into());
        }
        Ok(Self {
            parameter_sets: track.parameter_sets,
            samples,
        })
    }

    /// Reads the access unit of `sample` in Annex B form. The one of a keyframe starts with the
    /// parameter sets, so that a decoder can start there.
    ///
    /// # Errors
    /// Returns an error when the file cannot be read.
    pub fn access_unit(
        &self,
        file: &mut (impl Read + Seek),
        sample: &Sample,
    ) -> Result<Vec<u8>, String> {
        let end = sample.position + u64::from(sample.size);
        let avcc = read_range(file, sample.position..end)?;
        let mut annex_b = Vec::with_capacity(self.parameter_sets.len() + avcc.len());
        if sample.keyframe {
            annex_b.extend_from_slice(&self.parameter_sets);
        }
        avcc_to_annexb_into(&avcc, &mut annex_b);
        Ok(annex_b)
    }
}

/// The type of a box, and the positions of its body in the file.
type BoxHeader = ([u8; 4], Range<u64>);

fn read_error(error: std::io::Error) -> String {
    format!("the recording cannot be read: {error}")
}

/// Reads the type and the body range of the box at `position`. The result is `None` at the end
/// of the file, and also for a last box that a crash of the writer cut off.
fn read_box_header(
    file: &mut (impl Read + Seek),
    position: u64,
    end: u64,
) -> Result<Option<BoxHeader>, String> {
    if position + 8 > end {
        return Ok(None);
    }
    let header = read_range(file, position..position + 8)?;
    let box_end = match be_u32(&header, 0) {
        0 => end,
        size => position + u64::from(size),
    };
    if box_end < position + 8 || box_end > end {
        return Ok(None);
    }
    let kind = [header[4], header[5], header[6], header[7]];
    Ok(Some((kind, position + 8..box_end)))
}

fn read_range(file: &mut (impl Read + Seek), range: Range<u64>) -> Result<Vec<u8>, String> {
    file.seek(SeekFrom::Start(range.start))
        .map_err(read_error)?;
    let mut bytes = vec![0; (range.end - range.start) as usize];
    file.read_exact(&mut bytes).map_err(read_error)?;
    Ok(bytes)
}

/// The number at `offset`. The caller checked the length of `bytes`.
fn be_u32(bytes: &[u8], offset: usize) -> u32 {
    u32::from_be_bytes([
        bytes[offset],
        bytes[offset + 1],
        bytes[offset + 2],
        bytes[offset + 3],
    ])
}

/// The type and the body of each box in `data`, up to the first damaged one.
fn boxes(mut data: &[u8]) -> impl Iterator<Item = (&[u8], &[u8])> {
    std::iter::from_fn(move || {
        if data.len() < 8 {
            return None;
        }
        let size = be_u32(data, 0) as usize;
        if size < 8 || size > data.len() {
            return None;
        }
        let (current, rest) = data.split_at(size);
        data = rest;
        Some((&current[4..8], &current[8..]))
    })
}

/// The properties of the video track.
struct Track {
    timescale: u32,
    default_duration: u32,
    parameter_sets: Vec<u8>,
}

impl Default for Track {
    fn default() -> Self {
        Self {
            timescale: 90_000,
            default_duration: 3_000,
            parameter_sets: Vec::new(),
        }
    }
}

impl Track {
    fn read_moov(&mut self, data: &[u8]) {
        for (kind, body) in boxes(data) {
            match kind {
                b"trak" | b"mdia" | b"minf" | b"stbl" | b"mvex" => self.read_moov(body),
                b"mdhd" => {
                    let offset = if body.first() == Some(&1) { 20 } else { 12 };
                    if body.len() >= offset + 4 {
                        // A timescale of 0 is invalid, and `Fragment::locate` divides by it.
                        self.timescale = be_u32(body, offset).max(1);
                    }
                }
                b"trex" if body.len() >= 16 => {
                    let duration = be_u32(body, 12);
                    if duration > 0 {
                        self.default_duration = duration;
                    }
                }
                // The version and the number of entries come before the sample entries.
                b"stsd" if body.len() >= 8 => {
                    for (kind, entry) in boxes(&body[8..]) {
                        // The fields of a visual sample entry come before its boxes.
                        if matches!(kind, b"avc1" | b"avc3") && entry.len() >= 78 {
                            self.read_moov(&entry[78..]);
                        }
                    }
                }
                b"avcC" => avcc_parameter_sets_into(body, &mut self.parameter_sets),
                _ => {}
            }
        }
    }
}

/// Converts a sample with a length before each NAL unit to Annex B.
fn avcc_to_annexb_into(mut avcc: &[u8], out: &mut Vec<u8>) {
    while avcc.len() >= 4 {
        let length = be_u32(avcc, 0) as usize;
        let rest = &avcc[4..];
        if length == 0 || length > rest.len() {
            break;
        }
        out.extend_from_slice(&[0, 0, 0, 1]);
        out.extend_from_slice(&rest[..length]);
        avcc = &rest[length..];
    }
}

/// Appends the SPS and the PPS of an `avcC` box in Annex B form.
fn avcc_parameter_sets_into(avcc: &[u8], out: &mut Vec<u8>) {
    let mut bytes = avcc.iter().skip(5).copied();
    // The number of SPS has reserved bits, and the number of PPS has none.
    for count_mask in [0x1F, 0xFF] {
        let Some(count) = bytes.next() else { return };
        for _ in 0..count & count_mask {
            let (Some(high), Some(low)) = (bytes.next(), bytes.next()) else {
                return;
            };
            let length = usize::from(u16::from_be_bytes([high, low]));
            let unit: Vec<u8> = bytes.by_ref().take(length).collect();
            if unit.len() < length {
                return;
            }
            out.extend_from_slice(&[0, 0, 0, 1]);
            out.extend_from_slice(&unit);
        }
    }
}

struct FragmentSample {
    duration: u32,
    size: u32,
    keyframe: bool,
}

/// The samples of one `moof` box. Their data is in the `mdat` box after it.
struct Fragment {
    base_time: u64,
    samples: Vec<FragmentSample>,
}

impl Fragment {
    fn parse(moof: &[u8], default_duration: u32) -> Option<Self> {
        let mut base_time = 0;
        let mut default_duration = default_duration;
        let mut samples = Vec::new();
        for (_, traf) in boxes(moof).filter(|(kind, _)| *kind == b"traf") {
            for (kind, body) in boxes(traf) {
                match kind {
                    b"tfhd" if body.len() >= 8 => {
                        let flags = be_u32(body, 0);
                        let mut offset = 8;
                        if flags & 0x1 != 0 {
                            offset += 8;
                        }
                        if flags & 0x2 != 0 {
                            offset += 4;
                        }
                        if flags & 0x8 != 0 && offset + 4 <= body.len() {
                            default_duration = be_u32(body, offset);
                        }
                    }
                    b"tfdt" if body.len() >= 8 => {
                        base_time = if body[0] == 1 && body.len() >= 12 {
                            u64::from(be_u32(body, 4)) << 32 | u64::from(be_u32(body, 8))
                        } else {
                            u64::from(be_u32(body, 4))
                        };
                    }
                    b"trun" if body.len() >= 8 => {
                        parse_trun(body, default_duration, &mut samples);
                    }
                    _ => {}
                }
            }
        }
        (!samples.is_empty()).then_some(Self { base_time, samples })
    }

    /// Appends the position and the time of each sample that `mdat` holds completely.
    fn locate(self, timescale: u32, mdat: Range<u64>, out: &mut Vec<Sample>) {
        let mut time = self.base_time;
        let mut position = mdat.start;
        for sample in self.samples {
            let end = position + u64::from(sample.size);
            if end > mdat.end {
                break;
            }
            out.push(Sample {
                offset_ms: (u128::from(time) * 1_000 / u128::from(timescale)) as i64,
                keyframe: sample.keyframe,
                position,
                size: sample.size,
            });
            time += u64::from(sample.duration);
            position = end;
        }
    }
}

fn parse_trun(body: &[u8], default_duration: u32, samples: &mut Vec<FragmentSample>) {
    let flags = be_u32(body, 0);
    // The recorder writes the size of each sample. Without it, the number of samples has no
    // limit in the box, and a damaged one would use all of the memory.
    if flags & 0x200 == 0 {
        return;
    }
    let mut fields = body[8..]
        .as_chunks::<4>()
        .0
        .iter()
        .map(|&field| u32::from_be_bytes(field));
    let mut field = |flag: u32| {
        if flags & flag == 0 {
            Some(None)
        } else {
            fields.next().map(Some)
        }
    };
    let mut parse = || {
        let _data_offset = field(0x1)?;
        let first_flags = field(0x4)?;
        for index in 0..be_u32(body, 4) {
            let duration = field(0x100)?.filter(|&duration| duration > 0);
            let size = field(0x200)?.unwrap_or(0);
            let sample_flags = field(0x400)?.or(first_flags.filter(|_| index == 0));
            let _composition_offset = field(0x800)?;
            // Bit 16 of the flags marks a sample that is not a keyframe.
            let keyframe = sample_flags.map_or(index == 0, |flags| flags & 0x1_0000 == 0);
            samples.push(FragmentSample {
                duration: duration.unwrap_or(default_duration),
                size,
                keyframe,
            });
        }
        Some(())
    };
    // A box that ends before its last sample gives the samples before the end.
    let _ = parse();
}

#[cfg(test)]
pub(super) mod fixture {
    //! Writes recordings with the layout of `mediarecord/fmp4.go`.

    use crate::platform::media::annexb_nal_units;

    /// One access unit in Annex B form.
    pub struct Picture {
        pub offset_ms: i64,
        pub keyframe: bool,
        pub annex_b: Vec<u8>,
    }

    pub fn boxed(kind: &[u8], payload: &[u8]) -> Vec<u8> {
        let mut out = ((payload.len() + 8) as u32).to_be_bytes().to_vec();
        out.extend_from_slice(kind);
        out.extend_from_slice(payload);
        out
    }

    fn avcc(annex_b: &[u8]) -> Vec<u8> {
        annexb_nal_units(annex_b)
            .flat_map(|unit| [&(unit.len() as u32).to_be_bytes()[..], unit].concat())
            .collect()
    }

    /// The `moov` box of an H.264 track with 90,000 units in a second.
    pub fn moov(sps: &[u8], pps: &[u8]) -> Vec<u8> {
        let mut avcc = vec![1, 0x42, 0, 0x1E, 0xFF, 0xE1];
        avcc.extend_from_slice(&(sps.len() as u16).to_be_bytes());
        avcc.extend_from_slice(sps);
        avcc.push(1);
        avcc.extend_from_slice(&(pps.len() as u16).to_be_bytes());
        avcc.extend_from_slice(pps);
        let entry = boxed(b"avc1", &[vec![0; 78], boxed(b"avcC", &avcc)].concat());
        let stsd = boxed(b"stsd", &[vec![0, 0, 0, 0, 0, 0, 0, 1], entry].concat());
        let mut mdhd = vec![0; 24];
        mdhd[12..16].copy_from_slice(&90_000_u32.to_be_bytes());
        let minf = boxed(b"minf", &boxed(b"stbl", &stsd));
        let mdia = boxed(b"mdia", &[boxed(b"mdhd", &mdhd), minf].concat());
        boxed(b"moov", &boxed(b"trak", &mdia))
    }

    /// One `moof` and one `mdat` box. The last picture lasts 33 ms.
    pub fn fragment(pictures: &[Picture]) -> Vec<u8> {
        let mut tfdt = vec![1, 0, 0, 0];
        tfdt.extend_from_slice(&(pictures[0].offset_ms as u64 * 90).to_be_bytes());
        let mut trun = vec![0, 0, 0x07, 0x01];
        trun.extend_from_slice(&(pictures.len() as u32).to_be_bytes());
        trun.extend_from_slice(&[0; 4]);
        let mut data = Vec::new();
        for (index, picture) in pictures.iter().enumerate() {
            let end_ms = pictures
                .get(index + 1)
                .map_or(picture.offset_ms + 33, |next| next.offset_ms);
            let sample = avcc(&picture.annex_b);
            let flags = if picture.keyframe {
                0x200_0000
            } else {
                0x101_0000
            };
            for field in [
                (end_ms - picture.offset_ms) as u32 * 90,
                sample.len() as u32,
                flags,
            ] {
                trun.extend_from_slice(&u32::to_be_bytes(field));
            }
            data.extend_from_slice(&sample);
        }
        let tfhd = boxed(b"tfhd", &[0, 2, 0, 0, 0, 0, 0, 1]);
        let traf = [tfhd, boxed(b"tfdt", &tfdt), boxed(b"trun", &trun)].concat();
        let moof = boxed(b"moof", &boxed(b"traf", &traf));
        [moof, boxed(b"mdat", &data)].concat()
    }

    /// A recording whose fragments start at the keyframes. The parameter sets come from the first
    /// picture, or are synthetic when it has none.
    pub fn recording(pictures: &[Picture]) -> Vec<u8> {
        let parameter_set = |wanted: u8, synthetic: &'static [u8]| {
            annexb_nal_units(&pictures[0].annex_b)
                .find(|unit| unit[0] & 0x1F == wanted)
                .unwrap_or(synthetic)
        };
        let mut out = moov(
            parameter_set(7, &[0x67, 0x42, 0, 0x1E]),
            parameter_set(8, &[0x68, 0xCE, 0x38, 0x80]),
        );
        for group in pictures.chunk_by(|_, next| !next.keyframe) {
            out.extend(fragment(group));
        }
        out
    }
}

#[cfg(test)]
mod tests {
    use std::io::Cursor;

    use super::fixture::{boxed, fragment, moov, recording, Picture};
    use super::*;

    const SPS: &[u8] = &[0x67, 0x42, 0, 0x1E];
    const PPS: &[u8] = &[0x68, 0xCE, 0x38, 0x80];

    /// A picture whose NAL unit has `size` bytes.
    fn picture(offset_ms: i64, keyframe: bool, size: usize) -> Picture {
        let mut annex_b = vec![0, 0, 0, 1, if keyframe { 0x65 } else { 0x41 }];
        annex_b.resize(4 + size, 0x88);
        Picture {
            offset_ms,
            keyframe,
            annex_b,
        }
    }

    #[test]
    fn the_index_gives_each_picture_with_its_time() {
        let pictures = [
            picture(0, true, 40),
            picture(33, false, 7),
            picture(250, false, 9),
            picture(2_000, true, 30),
        ];
        let mut file = Cursor::new(recording(&pictures));
        let index = Fmp4Index::read(&mut file).unwrap();
        let times: Vec<_> = index
            .samples
            .iter()
            .map(|s| (s.offset_ms, s.keyframe))
            .collect();
        assert_eq!(times, [(0, true), (33, false), (250, false), (2_000, true)]);
        let parameter_sets = [&[0, 0, 0, 1], SPS, &[0, 0, 0, 1], PPS].concat();
        for (sample, picture) in index.samples.iter().zip(&pictures) {
            let expected = if sample.keyframe {
                [&parameter_sets, &picture.annex_b[..]].concat()
            } else {
                picture.annex_b.clone()
            };
            assert_eq!(index.access_unit(&mut file, sample).unwrap(), expected);
        }
    }

    #[test]
    fn a_fragment_that_a_crash_cut_off_ends_the_recording() {
        let complete = [moov(SPS, PPS), fragment(&[picture(0, true, 40)])].concat();
        let cut = fragment(&[picture(2_000, true, 40)]);
        for length in [0, 4, 8, 60, cut.len() - 1] {
            let file = [&complete[..], &cut[..length]].concat();
            let index = Fmp4Index::read(&mut Cursor::new(file)).unwrap();
            assert_eq!(
                index.samples.len(),
                1,
                "{length} bytes of the last fragment"
            );
        }
    }

    #[test]
    fn a_file_without_a_picture_is_refused() {
        for file in [vec![], vec![0; 8], b"no recording".to_vec(), moov(SPS, PPS)] {
            assert!(Fmp4Index::read(&mut Cursor::new(file)).is_err());
        }
    }

    #[test]
    fn a_damaged_header_reads_nothing_outside_its_box() {
        // Three samples in the header, and fields for only one of them.
        let mut trun = vec![0, 0, 0x02, 0, 0, 0, 0, 3];
        trun.extend_from_slice(&5_u32.to_be_bytes());
        let moof = boxed(b"moof", &boxed(b"traf", &boxed(b"trun", &trun)));
        let mdat = boxed(b"mdat", &[0, 0, 0, 1, 0x65]);
        let mut file = Cursor::new([moov(SPS, &[]), moof, mdat].concat());
        assert_eq!(Fmp4Index::read(&mut file).unwrap().samples.len(), 1);

        let mut parameter_sets = Vec::new();
        for length in 0..12 {
            let avcc = [1, 0x42, 0, 0x1E, 0xFF, 0xE1, 0, 9, 0x67, 1, 2, 3];
            avcc_parameter_sets_into(&avcc[..length], &mut parameter_sets);
        }
        assert_eq!(parameter_sets, [0; 0]);
    }

    #[test]
    fn a_track_without_a_time_scale_gives_its_picture() {
        let mut header = moov(SPS, PPS);
        let scale = 90_000_u32.to_be_bytes();
        let position = header.windows(4).position(|bytes| bytes == scale).unwrap();
        header[position..position + 4].fill(0);
        let file = [header, fragment(&[picture(0, true, 40)])].concat();
        let index = Fmp4Index::read(&mut Cursor::new(file)).unwrap();
        assert_eq!(index.samples.len(), 1);
    }

    /// Another program writes the short form of these boxes.
    #[test]
    fn a_short_start_time_and_an_open_last_box_give_their_picture() {
        let mut trun = vec![0, 0, 0x02, 0, 0, 0, 0, 1];
        trun.extend_from_slice(&9_u32.to_be_bytes());
        // Version 0 has a time of 32 bits. 180,000 units are 2 s.
        let tfdt = [[0; 4], 180_000_u32.to_be_bytes()].concat();
        let traf = [boxed(b"tfdt", &tfdt), boxed(b"trun", &trun)].concat();
        let moof = boxed(b"moof", &boxed(b"traf", &traf));
        let mut mdat = boxed(b"mdat", &[0, 0, 0, 5, 0x65, 1, 2, 3, 4]);
        // The size 0 means that the box goes to the end of the file.
        mdat[..4].fill(0);
        let mut file = Cursor::new([moov(SPS, PPS), moof, mdat].concat());
        let index = Fmp4Index::read(&mut file).unwrap();
        let times: Vec<_> = index
            .samples
            .iter()
            .map(|sample| sample.offset_ms)
            .collect();
        assert_eq!(times, [2_000]);
        let picture = index.access_unit(&mut file, &index.samples[0]).unwrap();
        assert!(picture.ends_with(&[0x65, 1, 2, 3, 4]));
    }

    #[test]
    fn a_damaged_number_of_samples_uses_no_memory() {
        // Without a flag, no sample has a field, so the length of the box limits nothing.
        for flags in [0_u32, 0x4, 0x800] {
            let mut trun = flags.to_be_bytes().to_vec();
            trun.extend_from_slice(&u32::MAX.to_be_bytes());
            let moof = boxed(b"moof", &boxed(b"traf", &boxed(b"trun", &trun)));
            let good = fragment(&[picture(0, true, 40)]);
            let mdat = boxed(b"mdat", &[0; 8]);
            let mut file = Cursor::new([moov(SPS, PPS), good, moof, mdat].concat());
            assert_eq!(Fmp4Index::read(&mut file).unwrap().samples.len(), 1);
        }
    }
}
