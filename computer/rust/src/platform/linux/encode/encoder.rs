//! An H.264 encoder that changes to the next codec of the host when one fails.

use std::sync::Arc;

use super::{Candidate, CodecError, EncoderKind};
use crate::platform::media::{annexb_nal_units, even_frame, without_reordering};
use crate::proto::leapmux::v1::{MediaCodec, MediaVideoFrame};

pub const NO_ENCODER: &str = "this host has no H.264 encoder: VA-API and NVENC are unavailable, \
                              and OpenH264 is not enabled";

/// The properties of one encoder session.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct EncoderConfig {
    /// The width and the height are even.
    pub width: usize,
    pub height: usize,
    pub fps: u32,
    pub bitrate_kbps: u32,
}

/// A session of an H.264 encoder.
pub trait EncoderSession {
    /// Encodes one RGBA picture of the configured size, and returns its access unit in Annex B
    /// form. The first access unit of a session is a keyframe.
    ///
    /// # Errors
    /// Returns an error when the encoder gives no access unit for this picture. The session is
    /// not usable after that, because its next output can belong to this picture.
    fn encode(&mut self, rgba: &[u8], force_keyframe: bool) -> Result<Vec<u8>, CodecError>;

    /// Changes the target bitrate without a new session.
    ///
    /// # Errors
    /// Returns an error when the encoder cannot change it.
    fn set_bitrate(&mut self, bitrate_kbps: u32) -> Result<(), CodecError>;
}

/// Opens the sessions of one H.264 encoder.
pub trait EncoderBackend: Send + Sync {
    fn kind(&self) -> EncoderKind;

    /// # Errors
    /// Returns an error when the encoder does not accept `config`.
    fn open(&self, config: &EncoderConfig) -> Result<Box<dyn EncoderSession>, CodecError>;
}

/// An H.264 encoder for one stream. It follows the size of the pictures, and it changes to the
/// next codec of the host when a new session of the present one fails.
pub struct LinuxVideoEncoder {
    candidates: Arc<[Candidate<dyn EncoderBackend>]>,
    config: EncoderConfig,
    /// The position in `candidates` of the codec for the present size.
    selected: usize,
    session: Option<Box<dyn EncoderSession>>,
}

impl LinuxVideoEncoder {
    pub(super) fn new(
        candidates: Arc<[Candidate<dyn EncoderBackend>]>,
        fps: u32,
        bitrate_kbps: u32,
    ) -> Self {
        Self {
            candidates,
            config: EncoderConfig {
                width: 0,
                height: 0,
                fps: fps.clamp(1, 60),
                bitrate_kbps,
            },
            selected: 0,
            session: None,
        }
    }

    /// Encodes one RGBA picture. The result is a keyframe with its parameter sets when
    /// `force_keyframe` is set, for the first picture, and after a change of the size or of the
    /// codec. An odd width or height loses its last column or row.
    ///
    /// # Errors
    /// Returns an error when `rgba` does not have `width * height` pixels, or when every codec
    /// of the host refuses the picture.
    pub fn encode_frame(
        &mut self,
        rgba: &[u8],
        width: usize,
        height: usize,
        force_keyframe: bool,
    ) -> Result<MediaVideoFrame, String> {
        let (pixels, even_width, even_height) = even_frame(rgba, width, height)?;
        if (self.config.width, self.config.height) != (even_width, even_height) {
            self.config.width = even_width;
            self.config.height = even_height;
            self.session = None;
            self.selected = 0;
        }
        let access_unit = self.encode_with_first_usable(&pixels, force_keyframe)?;
        let keyframe = is_keyframe(&access_unit);
        let (data, codec_config) = if keyframe {
            without_reordering(access_unit)
        } else {
            (access_unit, Vec::new())
        };
        Ok(MediaVideoFrame {
            codec: MediaCodec::H264 as i32,
            keyframe,
            encoded_width: even_width as i32,
            encoded_height: even_height as i32,
            source_width: width as i32,
            source_height: height as i32,
            codec_config,
            data,
            ..Default::default()
        })
    }

    fn encode_with_first_usable(
        &mut self,
        pixels: &[u8],
        force_keyframe: bool,
    ) -> Result<Vec<u8>, String> {
        let mut failures = Vec::new();
        while let Some(candidate) = self.candidates.get(self.selected) {
            let is_new_session = self.session.is_none();
            if is_new_session && candidate.is_stalled() {
                self.selected += 1;
                continue;
            }
            let result = match &mut self.session {
                Some(session) => encode_checked(session.as_mut(), pixels, force_keyframe),
                None => candidate.backend.open(&self.config).and_then(|session| {
                    encode_checked(self.session.insert(session).as_mut(), pixels, true)
                }),
            };
            match result {
                Ok(access_unit) => return Ok(access_unit),
                Err(error) => {
                    // The output of a failed session no longer belongs to its input. A session
                    // that worked before gets one replacement with the same codec.
                    self.session = None;
                    if is_new_session {
                        candidate.session_failed(&error);
                        self.selected += 1;
                    }
                    failures.push(format!("{}: {error}", candidate.backend.kind().label()));
                }
            }
        }
        if self.candidates.is_empty() {
            return Err(NO_ENCODER.into());
        }
        if failures.is_empty() {
            return Err(format!(
                "no H.264 encoder of this host accepts pictures of {}x{} pixels",
                self.config.width, self.config.height
            ));
        }
        Err(failures.join("; "))
    }

    /// Changes the target bitrate, without a new session when the encoder can do that.
    pub fn set_bitrate(&mut self, bitrate_kbps: u32) {
        if self.config.bitrate_kbps == bitrate_kbps {
            return;
        }
        self.config.bitrate_kbps = bitrate_kbps;
        if let Some(session) = &mut self.session {
            if session.set_bitrate(bitrate_kbps).is_err() {
                // The next picture opens a session with the new bitrate.
                self.session = None;
            }
        }
    }
}

/// Encodes one picture, and refuses a session that ignores the request for a keyframe. A viewer
/// or a recording that waits for the keyframe would otherwise stay blank without an error.
fn encode_checked(
    session: &mut dyn EncoderSession,
    pixels: &[u8],
    needs_keyframe: bool,
) -> Result<Vec<u8>, CodecError> {
    let access_unit = session.encode(pixels, needs_keyframe)?;
    if needs_keyframe && !is_keyframe(&access_unit) {
        return Err(CodecError::Refused(
            "the encoder gave no keyframe with its parameter sets".into(),
        ));
    }
    Ok(access_unit)
}

/// Reports whether a decoder can start at this access unit: it has an SPS, a PPS and an IDR
/// slice.
fn is_keyframe(access_unit: &[u8]) -> bool {
    const NEEDED: u32 = 1 << 7 | 1 << 8 | 1 << 5;
    let present =
        annexb_nal_units(access_unit).fold(0_u32, |present, unit| present | 1 << (unit[0] & 0x1F));
    present & NEEDED == NEEDED
}

#[cfg(test)]
pub(super) mod tests {
    use std::sync::Mutex;

    use super::super::H264Codecs;
    use super::*;

    /// What a session of [`FakeBackend`] does with its pictures.
    #[derive(Clone, Copy)]
    pub enum Behavior {
        Works,
        /// Fails after this number of pictures.
        FailsAfter(usize),
        /// Gives nothing after this number of pictures.
        StallsAfter(usize),
        /// Never gives a second keyframe.
        IgnoresKeyframeRequests,
        /// Refuses pictures that are wider than this.
        RefusesWiderThan(usize),
    }

    type Log = Arc<Mutex<Vec<String>>>;

    /// Records each session and each new bitrate in a log. The payload of an access unit is the
    /// first byte of its picture.
    pub struct FakeBackend {
        pub kind: EncoderKind,
        pub behavior: Behavior,
        pub log: Log,
    }

    impl EncoderBackend for FakeBackend {
        fn kind(&self) -> EncoderKind {
            self.kind
        }

        fn open(&self, config: &EncoderConfig) -> Result<Box<dyn EncoderSession>, CodecError> {
            self.log.lock().unwrap().push(format!(
                "{} {}x{} {}",
                self.kind.label(),
                config.width,
                config.height,
                config.bitrate_kbps
            ));
            if matches!(self.behavior, Behavior::RefusesWiderThan(width) if config.width > width) {
                return Err(CodecError::Refused("too wide".into()));
            }
            Ok(Box::new(FakeSession {
                behavior: self.behavior,
                pictures: 0,
                bytes: config.width * config.height * 4,
                log: Arc::clone(&self.log),
            }))
        }
    }

    struct FakeSession {
        behavior: Behavior,
        pictures: usize,
        bytes: usize,
        log: Log,
    }

    impl EncoderSession for FakeSession {
        fn encode(&mut self, rgba: &[u8], force_keyframe: bool) -> Result<Vec<u8>, CodecError> {
            assert_eq!(
                rgba.len(),
                self.bytes,
                "the picture has the configured size"
            );
            let number = self.pictures;
            self.pictures += 1;
            match self.behavior {
                Behavior::FailsAfter(count) if number >= count => {
                    return Err(CodecError::Refused("device lost".into()))
                }
                Behavior::StallsAfter(count) if number >= count => {
                    return Err(CodecError::Stalled("no output".into()))
                }
                _ => {}
            }
            let ignores = matches!(self.behavior, Behavior::IgnoresKeyframeRequests);
            Ok(if number == 0 || (force_keyframe && !ignores) {
                let units = [&[0x67, 1][..], &[0x68, 1], &[0x65, rgba[0]]];
                units.map(|unit| [&[0, 0, 0, 1], unit].concat()).concat()
            } else {
                vec![0, 0, 0, 1, 0x41, rgba[0]]
            })
        }

        fn set_bitrate(&mut self, bitrate_kbps: u32) -> Result<(), CodecError> {
            self.log
                .lock()
                .unwrap()
                .push(format!("bitrate {bitrate_kbps}"));
            if matches!(self.behavior, Behavior::IgnoresKeyframeRequests) {
                return Err(CodecError::Refused("fixed bitrate".into()));
            }
            Ok(())
        }
    }

    /// Codecs with the kinds of the three real ones, in the same order.
    fn codecs(behaviors: &[Behavior]) -> (H264Codecs, Log) {
        let log = Log::default();
        let kinds = [
            EncoderKind::VaApi,
            EncoderKind::Nvenc,
            EncoderKind::OpenH264,
        ];
        let backends = kinds
            .into_iter()
            .zip(behaviors)
            .map(|(kind, &behavior)| -> Box<dyn EncoderBackend> {
                Box::new(FakeBackend {
                    kind,
                    behavior,
                    log: Arc::clone(&log),
                })
            })
            .collect();
        (H264Codecs::new(backends, Vec::new()), log)
    }

    fn encode(
        encoder: &mut LinuxVideoEncoder,
        payload: u8,
        (width, height): (usize, usize),
        force_keyframe: bool,
    ) -> Result<MediaVideoFrame, String> {
        let rgba = vec![payload; width * height * 4];
        encoder.encode_frame(&rgba, width, height, force_keyframe)
    }

    fn take(log: &Log) -> Vec<String> {
        std::mem::take(&mut log.lock().unwrap())
    }

    const SIZE: (usize, usize) = (32, 16);

    #[test]
    fn an_encoder_that_fails_on_its_first_picture_gives_way_to_the_next_one() {
        let (codecs, log) = codecs(&[Behavior::FailsAfter(0), Behavior::Works]);
        let mut encoder = codecs.encoder(30, 3_000);
        let first = encode(&mut encoder, 9, SIZE, false).unwrap();
        assert!(first.keyframe);
        assert_eq!(first.data.last(), Some(&9), "no picture is lost");
        assert_eq!(
            take(&log),
            ["vaapi-h264 32x16 3000", "nvenc-h264 32x16 3000"]
        );
        assert!(!encode(&mut encoder, 10, SIZE, false).unwrap().keyframe);
        assert_eq!(take(&log), [""; 0], "the working session stays");
    }

    #[test]
    fn a_session_that_fails_later_gets_one_replacement_that_starts_with_a_keyframe() {
        for behavior in [Behavior::FailsAfter(2), Behavior::StallsAfter(2)] {
            let (codecs, log) = codecs(&[behavior]);
            let mut encoder = codecs.encoder(30, 3_000);
            let frames: Vec<_> = (0..4)
                .map(|payload| encode(&mut encoder, payload, SIZE, false).unwrap())
                .collect();
            let keyframes: Vec<_> = frames.iter().map(|frame| frame.keyframe).collect();
            assert_eq!(keyframes, [true, false, true, false]);
            let payloads: Vec<_> = frames.iter().map(|frame| frame.data.last()).collect();
            assert_eq!(payloads, [Some(&0), Some(&1), Some(&2), Some(&3)]);
            assert_eq!(take(&log).len(), 2);
            assert_eq!(codecs.hardware_encoders(), ["vaapi-h264"]);
        }
    }

    #[test]
    fn an_encoder_that_stalls_on_its_first_picture_is_not_used_again() {
        let (codecs, log) = codecs(&[Behavior::StallsAfter(0), Behavior::Works]);
        assert_eq!(codecs.hardware_encoders(), ["vaapi-h264", "nvenc-h264"]);
        encode(&mut codecs.encoder(30, 3_000), 0, SIZE, false).unwrap();
        assert_eq!(take(&log).len(), 2);
        encode(&mut codecs.encoder(30, 3_000), 0, (64, 64), false).unwrap();
        assert_eq!(take(&log), ["nvenc-h264 64x64 3000"]);
        assert_eq!(codecs.hardware_encoders(), ["nvenc-h264"]);
    }

    #[test]
    fn a_refused_size_does_not_disable_an_encoder_for_other_sizes() {
        let (codecs, log) = codecs(&[Behavior::RefusesWiderThan(4_096)]);
        let mut encoder = codecs.encoder(30, 3_000);
        let error = encode(&mut encoder, 0, (5_120, 16), false).unwrap_err();
        assert_eq!(error, "vaapi-h264: too wide");
        let error = encode(&mut encoder, 0, (5_120, 16), false).unwrap_err();
        assert!(error.contains("5120x16"), "{error}");
        assert_eq!(take(&log).len(), 1, "the same size is not tried again");
        assert!(encode(&mut encoder, 0, SIZE, false).unwrap().keyframe);
        assert!(encode(&mut codecs.encoder(30, 3_000), 0, SIZE, false).is_ok());
    }

    #[test]
    fn a_requested_keyframe_always_comes() {
        for behavior in [Behavior::Works, Behavior::IgnoresKeyframeRequests] {
            let (codecs, _) = codecs(&[behavior]);
            let mut encoder = codecs.encoder(30, 3_000);
            for number in 0..6 {
                let frame = encode(&mut encoder, number, SIZE, number == 3).unwrap();
                assert_eq!(frame.keyframe, number == 0 || number == 3);
                assert_eq!(frame.codec_config.is_empty(), !frame.keyframe);
            }
        }
    }

    #[test]
    fn a_new_size_starts_a_new_session() {
        let (codecs, log) = codecs(&[Behavior::Works]);
        let mut encoder = codecs.encoder(30, 3_000);
        for (size, keyframe) in [
            ((33, 17), true),
            ((33, 17), false),
            ((32, 16), false), // the same even size
            ((36, 16), true),
        ] {
            let frame = encode(&mut encoder, 0, size, false).unwrap();
            assert_eq!(frame.keyframe, keyframe, "{size:?}");
            let source = (frame.source_width as usize, frame.source_height as usize);
            assert_eq!(source, size);
        }
        assert_eq!(
            take(&log),
            ["vaapi-h264 32x16 3000", "vaapi-h264 36x16 3000"]
        );
    }

    #[test]
    fn a_picture_with_another_length_leaves_the_session_as_it_is() {
        let (codecs, log) = codecs(&[Behavior::Works]);
        let mut encoder = codecs.encoder(30, 3_000);
        encode(&mut encoder, 0, SIZE, false).unwrap();
        assert!(encoder.encode_frame(&[0; 5], 32, 16, false).is_err());
        assert!(encoder.encode_frame(&[], 0, 0, false).is_err());
        assert!(!encode(&mut encoder, 0, SIZE, false).unwrap().keyframe);
        assert_eq!(take(&log).len(), 1);
    }

    #[test]
    fn a_new_bitrate_keeps_the_session_when_the_encoder_can_change_it() {
        let (codecs, log) = codecs(&[Behavior::Works]);
        let mut encoder = codecs.encoder(30, 3_000);
        encoder.set_bitrate(2_000);
        encode(&mut encoder, 0, SIZE, false).unwrap();
        encoder.set_bitrate(2_000);
        encoder.set_bitrate(1_000);
        assert!(!encode(&mut encoder, 0, SIZE, false).unwrap().keyframe);
        assert_eq!(take(&log), ["vaapi-h264 32x16 2000", "bitrate 1000"]);

        let (codecs, log) = self::codecs(&[Behavior::IgnoresKeyframeRequests]);
        let mut encoder = codecs.encoder(30, 3_000);
        encode(&mut encoder, 0, SIZE, false).unwrap();
        encoder.set_bitrate(1_000);
        assert!(encode(&mut encoder, 0, SIZE, false).unwrap().keyframe);
        assert_eq!(take(&log).last().unwrap(), "vaapi-h264 32x16 1000");
    }

    #[test]
    fn a_host_without_an_encoder_says_so() {
        let (codecs, _) = codecs(&[]);
        let error = encode(&mut codecs.encoder(30, 3_000), 0, SIZE, false).unwrap_err();
        assert_eq!(error, NO_ENCODER);
        assert_eq!(codecs.hardware_encoders(), [""; 0]);
    }

    #[test]
    fn openh264_is_no_hardware_encoder() {
        let (codecs, _) = codecs(&[Behavior::Works; 3]);
        assert_eq!(codecs.hardware_encoders(), ["vaapi-h264", "nvenc-h264"]);
        assert!(codecs.openh264_available());
    }
}
