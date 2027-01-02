//! H.264 video of the Linux backend.
//!
//! [`H264Codecs`] holds the codecs of the host in the order of preference: VA-API, NVENC, and
//! then the OpenH264 library that the policy of the Worker permits. The companion links none of
//! their libraries. It loads them at run time, because each one can be absent.

mod encoder;
mod fmp4;
#[cfg(target_os = "linux")]
mod gstreamer;
#[cfg(target_os = "linux")]
mod openh264;
mod page;
#[cfg(target_os = "linux")]
mod probe;
#[cfg(all(test, target_os = "linux"))]
mod test_pictures;
mod yuv;

use std::fmt;
use std::path::Path;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;
use std::time::Instant;

use self::encoder::EncoderBackend;
pub use self::encoder::LinuxVideoEncoder;
use self::fmp4::Fmp4Index;
use self::page::{decode_page, DecoderSession, PagePlan};
use crate::proto::leapmux::v1::MediaRecordedStill;

/// Why a codec session gave no picture.
#[derive(Debug, PartialEq, Eq)]
pub enum CodecError {
    /// The codec refused its input or its configuration.
    Refused(String),
    /// The codec did not answer in time. Each further session costs the same time again.
    Stalled(String),
}

impl fmt::Display for CodecError {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Self::Refused(message) | Self::Stalled(message) => formatter.write_str(message),
        }
    }
}

/// The kind of a Linux H.264 encoder.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum EncoderKind {
    VaApi,
    Nvenc,
    OpenH264,
}

impl EncoderKind {
    #[must_use]
    pub const fn label(self) -> &'static str {
        match self {
            Self::VaApi => "vaapi-h264",
            Self::Nvenc => "nvenc-h264",
            Self::OpenH264 => "openh264",
        }
    }

    const fn is_hardware(self) -> bool {
        !matches!(self, Self::OpenH264)
    }
}

/// Opens the sessions of one H.264 decoder.
trait DecoderBackend: Send + Sync {
    fn open(&self) -> Result<Box<dyn DecoderSession>, CodecError>;
}

/// A codec of the host, and whether it is worth another attempt.
struct Candidate<T: ?Sized> {
    /// A new session did not answer in time. The thread that waits for a codec serves each session,
    /// so nobody waits for this codec again.
    stalled: AtomicBool,
    backend: Box<T>,
}

impl<T: ?Sized> Candidate<T> {
    fn new(backend: Box<T>) -> Self {
        Self {
            stalled: AtomicBool::new(false),
            backend,
        }
    }

    fn is_stalled(&self) -> bool {
        self.stalled.load(Ordering::Relaxed)
    }

    /// Records the failure of a new session. A refusal has no lasting effect, because the codec
    /// can still accept a picture of another size.
    fn session_failed(&self, error: &CodecError) {
        if matches!(error, CodecError::Stalled(_)) {
            self.stalled.store(true, Ordering::Relaxed);
        }
    }
}

/// The H.264 codecs of the host, in the order of preference. The probe opens devices and loads
/// libraries, so a backend probes once and keeps the result, also when it is empty.
#[derive(Clone)]
pub struct H264Codecs {
    encoders: Arc<[Candidate<dyn EncoderBackend>]>,
    decoders: Arc<[Candidate<dyn DecoderBackend>]>,
    detected_libraries: Vec<String>,
    openh264_error: Option<String>,
}

impl H264Codecs {
    /// `openh264_path` is absent when the policy permits no OpenH264 library.
    #[must_use]
    pub fn probe(openh264_path: Option<&Path>) -> Self {
        #[cfg(target_os = "linux")]
        {
            probe::probe(openh264_path)
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = openh264_path;
            Self::new(Vec::new(), Vec::new())
        }
    }

    fn new(encoders: Vec<Box<dyn EncoderBackend>>, decoders: Vec<Box<dyn DecoderBackend>>) -> Self {
        Self {
            encoders: encoders.into_iter().map(Candidate::new).collect(),
            decoders: decoders.into_iter().map(Candidate::new).collect(),
            detected_libraries: Vec::new(),
            openh264_error: None,
        }
    }

    /// The kinds of the encoders that a new session can use.
    fn usable_encoders(&self) -> impl Iterator<Item = EncoderKind> + '_ {
        self.encoders
            .iter()
            .filter(|encoder| !encoder.is_stalled())
            .map(|encoder| encoder.backend.kind())
    }

    /// The labels of the hardware encoders, for `ComputerAvailability.hw_encoders`. The Worker
    /// downloads the OpenH264 library when this list has no H.264 encoder.
    #[must_use]
    pub fn hardware_encoders(&self) -> Vec<String> {
        self.usable_encoders()
            .filter(|kind| kind.is_hardware())
            .map(|kind| kind.label().into())
            .collect()
    }

    /// Reports whether the OpenH264 library is loaded and has the supported version.
    #[must_use]
    pub fn openh264_available(&self) -> bool {
        self.encoders
            .iter()
            .any(|encoder| encoder.backend.kind() == EncoderKind::OpenH264)
    }

    /// Why the configured OpenH264 library is not usable.
    #[must_use]
    pub fn openh264_error(&self) -> Option<&str> {
        self.openh264_error.as_deref()
    }

    /// The libraries of the hardware encoders that the host has, also without a usable device.
    #[must_use]
    pub fn detected_libraries(&self) -> &[String] {
        &self.detected_libraries
    }

    /// Reports whether [`Self::decode_recording`] has a decoder.
    #[must_use]
    pub fn decode_available(&self) -> bool {
        self.decoders.iter().any(|decoder| !decoder.is_stalled())
    }

    /// Returns an encoder that uses the best codec of the host. The first picture opens the
    /// session.
    #[must_use]
    pub fn encoder(&self, fps: u32, bitrate_kbps: u32) -> LinuxVideoEncoder {
        LinuxVideoEncoder::new(Arc::clone(&self.encoders), fps, bitrate_kbps)
    }

    /// Decodes one page of a recording to JPEG pictures. A start after the last picture gives
    /// an empty page. A `target_fps` of 0 selects one picture.
    ///
    /// # Errors
    /// Returns an error when the recording cannot be read, or when no decoder of the host gives a
    /// picture of it before `deadline`.
    pub fn decode_recording(
        &self,
        mp4_path: &str,
        start_offset_ms: i64,
        max_frames: i32,
        target_fps: i32,
        deadline: Instant,
    ) -> Result<Vec<MediaRecordedStill>, String> {
        let mut file = std::fs::File::open(mp4_path)
            .map_err(|error| format!("the recording {mp4_path} cannot be opened: {error}"))?;
        let index = Fmp4Index::read(&mut file)?;
        let plan = PagePlan::new(&index.samples, start_offset_ms, max_frames, target_fps);
        if plan.is_empty() {
            return Ok(Vec::new());
        }
        let mut last_error = None;
        for decoder in self.decoders.iter().filter(|decoder| !decoder.is_stalled()) {
            let decoded = decoder.backend.open().and_then(|mut session| {
                decode_page(&mut file, &index, &plan, session.as_mut(), deadline)
            });
            match decoded {
                Ok(stills) => return Ok(stills),
                Err(error) => {
                    decoder.session_failed(&error);
                    last_error = Some(error.to_string());
                }
            }
        }
        Err(last_error.unwrap_or_else(|| {
            "this host has no H.264 decoder: VA-API and NVDEC are unavailable, and OpenH264 is \
             not enabled"
                .into()
        }))
    }
}

#[cfg(test)]
mod tests {
    use std::sync::Mutex;

    use super::fmp4::fixture::{recording, Picture};
    use super::page::DecodedPage;
    use super::*;

    /// A deadline that the decoding of a test does not reach.
    fn in_time() -> Instant {
        Instant::now() + std::time::Duration::from_secs(600)
    }

    /// A decoder that gives a gray picture for each access unit, or fails.
    struct FakeDecoder {
        name: &'static str,
        error: Option<fn() -> CodecError>,
        log: Arc<Mutex<Vec<&'static str>>>,
    }

    impl DecoderBackend for FakeDecoder {
        fn open(&self) -> Result<Box<dyn DecoderSession>, CodecError> {
            self.log.lock().unwrap().push(self.name);
            Ok(Box::new(FakeSession { error: self.error }))
        }
    }

    struct FakeSession {
        error: Option<fn() -> CodecError>,
    }

    impl DecoderSession for FakeSession {
        fn push(
            &mut self,
            offset_ms: i64,
            _access_unit: &[u8],
            page: &mut DecodedPage,
        ) -> Result<(), CodecError> {
            match self.error {
                None => page.add(offset_ms, &[128; 16 * 16 * 4], 16, 16),
                Some(_) => Ok(()),
            }
        }

        fn finish(&mut self, _page: &mut DecodedPage) -> Result<(), CodecError> {
            self.error.map_or(Ok(()), |error| Err(error()))
        }
    }

    fn refused() -> CodecError {
        CodecError::Refused("no surface".into())
    }

    fn stalled() -> CodecError {
        CodecError::Stalled("no output".into())
    }

    type Log = Arc<Mutex<Vec<&'static str>>>;

    fn codecs(errors: &[Option<fn() -> CodecError>]) -> (H264Codecs, Log) {
        let log = Log::default();
        let decoders = ["first", "second"]
            .into_iter()
            .zip(errors)
            .map(|(name, &error)| -> Box<dyn DecoderBackend> {
                Box::new(FakeDecoder {
                    name,
                    error,
                    log: Arc::clone(&log),
                })
            })
            .collect();
        (H264Codecs::new(Vec::new(), decoders), log)
    }

    /// A file with ten pictures at 30 fps.
    fn recording_file() -> tempfile::NamedTempFile {
        let pictures: Vec<_> = (0..10)
            .map(|number| Picture {
                offset_ms: number * 33,
                keyframe: number == 0,
                annex_b: vec![0, 0, 0, 1, 0x65, 0x88],
            })
            .collect();
        let file = tempfile::NamedTempFile::new().unwrap();
        std::fs::write(file.path(), recording(&pictures)).unwrap();
        file
    }

    fn decode(codecs: &H264Codecs, start_offset_ms: i64) -> Result<usize, String> {
        let file = recording_file();
        let path = file.path().to_str().unwrap();
        codecs
            .decode_recording(path, start_offset_ms, 5, 30, in_time())
            .map(|stills| stills.len())
    }

    #[test]
    fn the_next_decoder_decodes_what_the_first_one_refuses() {
        let (codecs, log) = codecs(&[Some(refused), None]);
        assert_eq!(decode(&codecs, 0), Ok(5));
        assert_eq!(decode(&codecs, 0), Ok(5));
        assert_eq!(*log.lock().unwrap(), ["first", "second", "first", "second"]);
    }

    #[test]
    fn a_decoder_that_stalls_costs_its_time_only_once() {
        let (codecs, log) = codecs(&[Some(stalled), None]);
        assert_eq!(decode(&codecs, 0), Ok(5));
        assert_eq!(decode(&codecs, 0), Ok(5));
        assert_eq!(*log.lock().unwrap(), ["first", "second", "second"]);
        assert!(codecs.decode_available());

        let (codecs, _) = self::codecs(&[Some(stalled)]);
        assert!(codecs.decode_available());
        assert_eq!(decode(&codecs, 0), Err("no output".into()));
        assert!(!codecs.decode_available());
    }

    #[test]
    fn a_start_after_the_last_picture_gives_an_empty_page_at_the_end() {
        let (codecs, log) = codecs(&[None]);
        assert_eq!(decode(&codecs, 9 * 33), Ok(1));
        assert_eq!(decode(&codecs, 9 * 33 + 1), Ok(0));
        assert_eq!(
            log.lock().unwrap().len(),
            1,
            "an empty page needs no decoder"
        );
    }

    #[test]
    fn a_recording_that_cannot_be_decoded_gives_the_reason() {
        let (none, _) = codecs(&[]);
        assert!(!none.decode_available());
        assert!(decode(&none, 0).unwrap_err().contains("no H.264 decoder"));
        let (codecs, _) = codecs(&[Some(refused)]);
        assert_eq!(decode(&codecs, 0), Err("no surface".into()));
        let missing = codecs.decode_recording("/nonexistent/video.mp4", 0, 1, 30, in_time());
        assert!(missing.unwrap_err().contains("/nonexistent/video.mp4"));
    }
}
