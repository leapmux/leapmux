//! Declares in an H.264 stream that no picture is reordered.
//!
//! VideoToolbox encodes without B-frames, but its sequence parameter set (SPS) does not state
//! that. A decoder must then assume that a later picture can come first, so it holds back 4 to
//! 8 pictures, and a live viewer sees each picture that much later.
//!
//! The field names are those of ITU-T H.264, sections 7.3.2.1.1 and E.1.1.

const START_CODE: [u8; 4] = [0, 0, 0, 1];
const NAL_TYPE_SPS: u8 = 7;
/// The profiles whose SPS holds the chroma format, the bit depths and the scaling lists.
const HIGH_PROFILES: [u32; 13] = [100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135];
const EXTENDED_SAMPLE_ASPECT_RATIO: u32 = 255;

/// Returns the parameter sets with a changed SPS. `annex_b` holds only parameter sets, each
/// after a start code of 4 bytes. An SPS that already states the limit, or that this parser
/// does not understand, stays as it is.
#[must_use]
pub fn declare_no_reordering(annex_b: &[u8]) -> Vec<u8> {
    let mut declared = Vec::with_capacity(annex_b.len() + 8);
    let mut rest = annex_b;
    while let Some(unit) = rest.strip_prefix(START_CODE.as_slice()) {
        let end = unit
            .windows(START_CODE.len())
            .position(|bytes| bytes == START_CODE)
            .unwrap_or(unit.len());
        let (unit, next) = unit.split_at(end);
        declared.extend_from_slice(&START_CODE);
        match changed_sps(unit) {
            Some(sps) => declared.extend(sps),
            None => declared.extend_from_slice(unit),
        }
        rest = next;
    }
    declared.extend_from_slice(rest);
    declared
}

/// Returns the SPS that states "no reordering", or `None` when `unit` must not change.
fn changed_sps(unit: &[u8]) -> Option<Vec<u8>> {
    if unit.first()? & 0x1F != NAL_TYPE_SPS {
        return None;
    }
    let payload = without_emulation_prevention(unit);
    let mut reader = BitReader {
        bytes: &payload,
        position: 8,
    };
    let max_num_ref_frames = read_until_vui_flag(&mut reader)?;
    let vui_flag = reader.position;
    let has_vui = reader.flag()?;

    let mut writer = BitWriter::default();
    if has_vui {
        skip_vui_until_restriction_flag(&mut reader)?;
        let restriction_flag = reader.position;
        if reader.flag()? {
            reader.flag()?; // motion_vectors_over_pic_boundaries_flag
            for _ in 0..4 {
                reader.exp_golomb()?;
            }
            let reorder_field = reader.position;
            if reader.exp_golomb()? == 0 {
                return None;
            }
            writer.copy(&payload, reorder_field);
        } else {
            writer.copy(&payload, restriction_flag);
            writer.restriction_defaults();
        }
    } else {
        writer.copy(&payload, vui_flag);
        writer.bits(1, 1); // vui_parameters_present_flag
        writer.bits(0, 8); // Every other part of the VUI is absent.
        writer.restriction_defaults();
    }
    writer.exp_golomb(0); // max_num_reorder_frames
    writer.exp_golomb(max_num_ref_frames.max(1)); // max_dec_frame_buffering
    Some(with_emulation_prevention(&writer.finish()))
}

/// Reads the SPS up to `vui_parameters_present_flag`, and returns `max_num_ref_frames`.
fn read_until_vui_flag(reader: &mut BitReader) -> Option<u32> {
    let profile = reader.bits(8)?;
    reader.bits(16)?; // The constraint flags and level_idc.
    reader.exp_golomb()?; // seq_parameter_set_id
    if HIGH_PROFILES.contains(&profile) {
        let chroma_format = reader.exp_golomb()?;
        if chroma_format == 3 {
            reader.flag()?; // separate_colour_plane_flag
        }
        reader.exp_golomb()?; // bit_depth_luma_minus8
        reader.exp_golomb()?; // bit_depth_chroma_minus8
        reader.flag()?; // qpprime_y_zero_transform_bypass_flag
        if reader.flag()? {
            for index in 0..if chroma_format == 3 { 12 } else { 8 } {
                if reader.flag()? {
                    skip_scaling_list(reader, if index < 6 { 16 } else { 64 })?;
                }
            }
        }
    }
    reader.exp_golomb()?; // log2_max_frame_num_minus4
    match reader.exp_golomb()? {
        0 => {
            reader.exp_golomb()?; // log2_max_pic_order_cnt_lsb_minus4
        }
        1 => {
            reader.flag()?; // delta_pic_order_always_zero_flag
            reader.exp_golomb()?; // offset_for_non_ref_pic
            reader.exp_golomb()?; // offset_for_top_to_bottom_field
            for _ in 0..reader.exp_golomb()? {
                reader.exp_golomb()?; // offset_for_ref_frame
            }
        }
        _ => {}
    }
    let max_num_ref_frames = reader.exp_golomb()?;
    reader.flag()?; // gaps_in_frame_num_value_allowed_flag
    reader.exp_golomb()?; // pic_width_in_mbs_minus1
    reader.exp_golomb()?; // pic_height_in_map_units_minus1
    if !reader.flag()? {
        reader.flag()?; // mb_adaptive_frame_field_flag
    }
    reader.flag()?; // direct_8x8_inference_flag
    if reader.flag()? {
        for _ in 0..4 {
            reader.exp_golomb()?; // The crop offsets.
        }
    }
    Some(max_num_ref_frames)
}

fn skip_scaling_list(reader: &mut BitReader, size: usize) -> Option<()> {
    let (mut last, mut next) = (8, 8);
    for _ in 0..size {
        if next != 0 {
            next = (last + reader.signed_exp_golomb()? + 256) % 256;
        }
        if next != 0 {
            last = next;
        }
    }
    Some(())
}

/// Reads the VUI up to `bitstream_restriction_flag`.
fn skip_vui_until_restriction_flag(reader: &mut BitReader) -> Option<()> {
    if reader.flag()? && reader.bits(8)? == EXTENDED_SAMPLE_ASPECT_RATIO {
        reader.bits(32)?; // sar_width and sar_height
    }
    if reader.flag()? {
        reader.flag()?; // overscan_appropriate_flag
    }
    if reader.flag()? {
        reader.bits(4)?; // video_format and video_full_range_flag
        if reader.flag()? {
            reader.bits(24)?; // The color description.
        }
    }
    if reader.flag()? {
        reader.exp_golomb()?; // chroma_sample_loc_type_top_field
        reader.exp_golomb()?; // chroma_sample_loc_type_bottom_field
    }
    if reader.flag()? {
        reader.bits(32)?; // num_units_in_tick
        reader.bits(32)?; // time_scale
        reader.flag()?; // fixed_frame_rate_flag
    }
    let has_nal_hrd = reader.flag()?;
    if has_nal_hrd {
        skip_hrd(reader)?;
    }
    let has_vcl_hrd = reader.flag()?;
    if has_vcl_hrd {
        skip_hrd(reader)?;
    }
    if has_nal_hrd || has_vcl_hrd {
        reader.flag()?; // low_delay_hrd_flag
    }
    reader.flag()?; // pic_struct_present_flag
    Some(())
}

/// Reads the parameters of the hypothetical reference decoder.
fn skip_hrd(reader: &mut BitReader) -> Option<()> {
    let buffers = reader.exp_golomb()?.checked_add(1)?;
    reader.bits(8)?; // bit_rate_scale and cpb_size_scale
    for _ in 0..buffers {
        reader.exp_golomb()?; // bit_rate_value_minus1
        reader.exp_golomb()?; // cpb_size_value_minus1
        reader.flag()?; // cbr_flag
    }
    reader.bits(20)?; // The four lengths of the timing fields.
    Some(())
}

/// Whether the stream has the full range, and the numbers of its color primaries, its transfer
/// function and its matrix. `None` for an SPS that does not state them.
#[cfg(test)]
pub fn color_description(sps: &[u8]) -> Option<(bool, [u32; 3])> {
    let payload = without_emulation_prevention(sps);
    let mut reader = BitReader {
        bytes: &payload,
        position: 8,
    };
    read_until_vui_flag(&mut reader)?;
    if !reader.flag()? {
        return None;
    }
    if reader.flag()? && reader.bits(8)? == EXTENDED_SAMPLE_ASPECT_RATIO {
        reader.bits(32)?; // sar_width and sar_height
    }
    if reader.flag()? {
        reader.flag()?; // overscan_appropriate_flag
    }
    if !reader.flag()? {
        return None; // video_signal_type_present_flag
    }
    reader.bits(3)?; // video_format
    let is_full_range = reader.flag()?;
    if !reader.flag()? {
        return None; // colour_description_present_flag
    }
    Some((
        is_full_range,
        [reader.bits(8)?, reader.bits(8)?, reader.bits(8)?],
    ))
}

/// Removes each byte that only keeps a start code from appearing in the payload.
fn without_emulation_prevention(unit: &[u8]) -> Vec<u8> {
    let mut payload = Vec::with_capacity(unit.len());
    let mut zeros = 0;
    for &byte in unit {
        if zeros >= 2 && byte == 3 {
            zeros = 0;
            continue;
        }
        zeros = if byte == 0 { zeros + 1 } else { 0 };
        payload.push(byte);
    }
    payload
}

fn with_emulation_prevention(payload: &[u8]) -> Vec<u8> {
    let mut unit = Vec::with_capacity(payload.len() + 4);
    let mut zeros = 0;
    for &byte in payload {
        if zeros >= 2 && byte <= 3 {
            unit.push(3);
            zeros = 0;
        }
        zeros = if byte == 0 { zeros + 1 } else { 0 };
        unit.push(byte);
    }
    unit
}

struct BitReader<'a> {
    bytes: &'a [u8],
    position: usize,
}

impl BitReader<'_> {
    fn bits(&mut self, count: usize) -> Option<u32> {
        let mut value = 0;
        for _ in 0..count {
            let byte = self.bytes.get(self.position / 8)?;
            value = value << 1 | u32::from(byte >> (7 - self.position % 8) & 1);
            self.position += 1;
        }
        Some(value)
    }

    fn flag(&mut self) -> Option<bool> {
        Some(self.bits(1)? == 1)
    }

    fn exp_golomb(&mut self) -> Option<u32> {
        let mut zeros = 0;
        while !self.flag()? {
            zeros += 1;
        }
        // 31 zeros give the largest value that an SPS can hold.
        if zeros > 31 {
            return None;
        }
        Some((1 << zeros) - 1 + self.bits(zeros)?)
    }

    fn signed_exp_golomb(&mut self) -> Option<i32> {
        let code = self.exp_golomb()?;
        let magnitude = code.div_ceil(2) as i32;
        Some(if code % 2 == 1 { magnitude } else { -magnitude })
    }
}

#[derive(Default)]
struct BitWriter {
    bytes: Vec<u8>,
    length: usize,
}

impl BitWriter {
    fn bits(&mut self, value: u32, count: usize) {
        for shift in (0..count).rev() {
            if self.length.is_multiple_of(8) {
                self.bytes.push(0);
            }
            self.bytes[self.length / 8] |= ((value >> shift & 1) as u8) << (7 - self.length % 8);
            self.length += 1;
        }
    }

    fn exp_golomb(&mut self, value: u32) {
        let code = value + 1;
        let digits = (32 - code.leading_zeros()) as usize;
        self.bits(code, digits * 2 - 1);
    }

    fn copy(&mut self, bytes: &[u8], length: usize) {
        let mut reader = BitReader { bytes, position: 0 };
        while self.length < length {
            self.bits(reader.bits(1).unwrap_or_default(), 1);
        }
    }

    /// Writes `bitstream_restriction_flag` and the values that a decoder assumes without it, up
    /// to `max_num_reorder_frames`.
    fn restriction_defaults(&mut self) {
        self.bits(1, 1); // bitstream_restriction_flag
        self.bits(1, 1); // motion_vectors_over_pic_boundaries_flag
        self.exp_golomb(2); // max_bytes_per_pic_denom
        self.exp_golomb(1); // max_bits_per_mb_denom
        self.exp_golomb(16); // log2_max_mv_length_horizontal
        self.exp_golomb(16); // log2_max_mv_length_vertical
    }

    /// Adds the stop bit, and fills the last byte with zeros.
    fn finish(mut self) -> Vec<u8> {
        self.bits(1, 1);
        self.bytes
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn unit(hex: &str) -> Vec<u8> {
        let digits: Vec<_> = hex.chars().map(|c| c.to_digit(16).unwrap() as u8).collect();
        digits
            .as_chunks::<2>()
            .0
            .iter()
            .map(|[a, b]| a << 4 | b)
            .collect()
    }

    fn sets(units: &[&str]) -> Vec<u8> {
        units
            .iter()
            .flat_map(|hex| [START_CODE.to_vec(), unit(hex)].concat())
            .collect()
    }

    #[test]
    fn the_parameter_sets_of_the_encoder_declare_that_no_picture_is_reordered() {
        // The left values come from VideoToolbox. Chrome and WebKit decoded a stream with the
        // right ones without a delay.
        let pps = "28ee3cb0";
        for (sps, declared) in [
            ("2764001eac5680a03390", "2764001eac5680a033a01b41108d40"),
            (
                "27640028ac5680780227e540",
                "27640028ac5680780227e5806d044235",
            ),
        ] {
            assert_eq!(
                declare_no_reordering(&sets(&[sps, pps])),
                sets(&[declared, pps]),
            );
            // A second pass finds the declaration.
            assert_eq!(
                declare_no_reordering(&sets(&[declared, pps])),
                sets(&[declared, pps]),
            );
        }
    }

    /// An SPS of the Baseline profile, 64x48, with 3 reference frames and a VUI that has each
    /// part before the restriction.
    fn sps_with_vui(restriction: impl FnOnce(&mut BitWriter)) -> BitWriter {
        let mut sps = BitWriter::default();
        sps.bits(0x67, 8);
        sps.bits(66, 8);
        sps.bits(30, 16);
        for value in [0, 0, 0, 0, 3] {
            sps.exp_golomb(value); // The IDs, the frame number, the order type, and the frames.
        }
        sps.bits(0, 1);
        sps.exp_golomb(3);
        sps.exp_golomb(2);
        sps.bits(0b11, 2); // frame_mbs_only_flag and direct_8x8_inference_flag
        sps.bits(0, 1); // frame_cropping_flag
        sps.bits(1, 1); // vui_parameters_present_flag
        sps.bits(1, 1);
        sps.bits(EXTENDED_SAMPLE_ASPECT_RATIO, 8);
        sps.bits(0x0001_0001, 32);
        sps.bits(0b11, 2); // The overscan.
        sps.bits(1, 1);
        sps.bits(0b0_1011, 5); // The video format, and a color description.
        sps.bits(0x01_01_01, 24);
        sps.bits(0, 1); // chroma_loc_info_present_flag
        sps.bits(1, 1);
        sps.bits(1, 32); // Two zero bytes in a row, so the unit needs emulation prevention.
        sps.bits(60, 32);
        sps.bits(1, 1);
        sps.bits(1, 1); // nal_hrd_parameters_present_flag
        sps.exp_golomb(0);
        sps.bits(0, 8);
        sps.exp_golomb(5);
        sps.exp_golomb(5);
        sps.bits(0, 1);
        sps.bits(0, 20);
        sps.bits(0, 1); // vcl_hrd_parameters_present_flag
        sps.bits(0b01, 2); // low_delay_hrd_flag and pic_struct_present_flag
        restriction(&mut sps);
        sps
    }

    fn annex_b(payload: BitWriter) -> Vec<u8> {
        [
            START_CODE.to_vec(),
            with_emulation_prevention(&payload.finish()),
        ]
        .concat()
    }

    #[test]
    fn only_the_restriction_of_an_existing_vui_changes() {
        let declared = annex_b(sps_with_vui(|sps| {
            sps.restriction_defaults();
            sps.exp_golomb(0);
            sps.exp_golomb(3);
        }));
        let without = annex_b(sps_with_vui(|sps| sps.bits(0, 1)));
        let with_reordering = annex_b(sps_with_vui(|sps| {
            sps.restriction_defaults();
            sps.exp_golomb(2);
            sps.exp_golomb(4);
        }));
        assert!(without.windows(4).any(|bytes| bytes == [0, 0, 3, 0]));
        assert_eq!(declare_no_reordering(&without), declared);
        assert_eq!(declare_no_reordering(&with_reordering), declared);
        assert_eq!(declare_no_reordering(&declared), declared);
    }

    #[test]
    fn the_colors_come_from_the_description_of_an_sps() {
        let sps = with_emulation_prevention(&sps_with_vui(|sps| sps.bits(0, 1)).finish());
        assert_eq!(color_description(&sps), Some((true, [1, 1, 1])));
        for without in ["2764001eac5680a03390", "2764001eac5680a033a01b41108d40"] {
            assert_eq!(color_description(&unit(without)), None);
        }
    }

    #[test]
    fn data_that_is_no_complete_sps_stays_as_it_is() {
        let sps = sets(&["2764001eac5680a03390"]);
        for end in 0..sps.len() - 1 {
            assert_eq!(declare_no_reordering(&sps[..end]), &sps[..end]);
        }
        let picture = sets(&["65888400"]);
        assert_eq!(declare_no_reordering(&picture), picture);
        assert_eq!(declare_no_reordering(b"no start code"), b"no start code");
    }
}
