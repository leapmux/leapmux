//! macOS display enumeration, the `ScreenCaptureKit` stream with its live, recording and sound
//! encoders, the `VideoToolbox` transcoder, and the decoder of recordings.

use std::ffi::c_void;
use std::sync::OnceLock;
use std::time::{Duration, Instant};

use crate::diff::RgbaFrame;
use crate::flow::{encoded_dimensions, stream_dimensions};
use crate::platform::h264;
use crate::platform::macos::bridge::{
    self, LmxCaptureStream, LmxEncodedAudioFrame, LmxEncodedVideoFrame, LmxPicture,
    LmxPictureSource, LmxVtEncoder,
};
use crate::platform::pictures::{encode_desktop_png, encode_rgba_to_jpeg};
use crate::platform::recording::RECORDING_FPS;
use crate::proto::leapmux::v1::{
    ComputerDisplay, MediaCodec, MediaRecordedStill, MediaStreamConfig, MediaVideoFrame,
};
use crate::session::{CapturePermit, SoundPermit};

#[repr(C)]
#[derive(Clone, Copy, Debug, Default)]
struct CgPoint {
    x: f64,
    y: f64,
}

#[repr(C)]
#[derive(Clone, Copy, Debug, Default)]
struct CgSize {
    width: f64,
    height: f64,
}

#[repr(C)]
#[derive(Clone, Copy, Debug, Default)]
struct CgRect {
    origin: CgPoint,
    size: CgSize,
}

#[link(name = "CoreGraphics", kind = "framework")]
extern "C" {
    fn CGGetActiveDisplayList(
        max_displays: u32,
        active_displays: *mut u32,
        display_count: *mut u32,
    ) -> i32;
    fn CGDisplayBounds(display: u32) -> CgRect;
    fn CGDisplayIsMain(display: u32) -> u32;
    fn CGDisplayIsOnline(display: u32) -> u32;
    fn CGDisplayIsAsleep(display: u32) -> u32;
    fn CGDisplayCopyDisplayMode(display: u32) -> *const c_void;
    fn CGDisplayModeGetPixelWidth(mode: *const c_void) -> usize;
    fn CGDisplayModeGetPixelHeight(mode: *const c_void) -> usize;
    fn CGDisplayModeRelease(mode: *const c_void);
}

/// Encoded video frame of the live stream, of a recording or of a Browser transcode.
#[derive(Clone, Debug)]
pub struct EncodedVideoPacket {
    pub codec: MediaCodec,
    pub keyframe: bool,
    pub encoded_width: i32,
    pub encoded_height: i32,
    pub captured_unix_us: i64,
    pub data: Vec<u8>,
    pub codec_config: Vec<u8>,
    pub still_jpeg: Vec<u8>,
}

impl EncodedVideoPacket {
    /// The picture as a frame, without a description of its display and its session.
    #[must_use]
    pub fn into_frame(self) -> MediaVideoFrame {
        MediaVideoFrame {
            codec: self.codec as i32,
            keyframe: self.keyframe,
            encoded_width: self.encoded_width,
            encoded_height: self.encoded_height,
            captured_unix_us: self.captured_unix_us,
            data: self.data,
            codec_config: self.codec_config,
            ..Default::default()
        }
    }
}

/// Encoded `Opus` audio packet produced by `AudioToolbox` `AudioConverter`.
#[derive(Clone, Debug)]
pub struct EncodedAudioPacket {
    pub pts_us: i64,
    pub sample_rate: i32,
    pub channels: i32,
    pub opus_data: Vec<u8>,
}

fn convert_video_frame(mut raw: LmxEncodedVideoFrame) -> EncodedVideoPacket {
    let mut pkt = EncodedVideoPacket {
        codec: MediaCodec::try_from(raw.codec).unwrap_or(MediaCodec::H264),
        keyframe: raw.keyframe,
        encoded_width: raw.encoded_width,
        encoded_height: raw.encoded_height,
        captured_unix_us: raw.captured_unix_us,
        data: bridge::byte_buf_to_vec(raw.data),
        codec_config: bridge::byte_buf_to_vec(raw.codec_config),
        still_jpeg: bridge::byte_buf_to_vec(raw.still_jpeg),
    };
    // SAFETY: `raw` was populated by `macos_bridge.m` and is freed once here.
    unsafe { bridge::lmx_free_encoded_video_frame(&raw mut raw) };
    if pkt.codec == MediaCodec::H264 && !pkt.codec_config.is_empty() {
        // The bridge writes the parameter sets of a keyframe in front of its picture data.
        if let Some(picture) = pkt.data.strip_prefix(pkt.codec_config.as_slice()) {
            let declared = h264::declare_no_reordering(&pkt.codec_config);
            pkt.data = [declared.as_slice(), picture].concat();
            pkt.codec_config = declared;
        }
    }
    pkt
}

fn convert_audio_frame(mut raw: LmxEncodedAudioFrame) -> EncodedAudioPacket {
    let pkt = EncodedAudioPacket {
        pts_us: raw.pts_us,
        sample_rate: raw.sample_rate,
        channels: raw.channels,
        opus_data: bridge::byte_buf_to_vec(raw.opus_data),
    };
    // SAFETY: `raw` was populated by `macos_bridge.m` and is freed once here.
    unsafe { bridge::lmx_free_encoded_audio_frame(&raw mut raw) };
    pkt
}

/// What a capture stream shows of a display, and how it encodes the live picture.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct MacCaptureConfig {
    pub display_id: String,
    pub codec: MediaCodec,
    /// The rate that the viewer configured. The adaptive rate is lower, and it reaches only the
    /// live encoder, because a change of the capture blocks.
    pub max_fps: u32,
    pub target_bitrate_kbps: u32,
    pub audio_enabled: bool,
    /// The size of each picture. ScreenCaptureKit scales it on the GPU.
    pub size: (i32, i32),
    /// The size of the sharp still picture of a desktop that rests. The video can have a smaller one.
    pub still_size: (i32, i32),
}

/// The points and the pixels of a display.
fn sides(display: &ComputerDisplay) -> [(u32, u32); 2] {
    let points = (display.logical_width, display.logical_height);
    let pixels = (display.physical_width, display.physical_height);
    [
        (points.0 as u32, points.1 as u32),
        (pixels.0 as u32, pixels.1 as u32),
    ]
}

impl MacCaptureConfig {
    #[must_use]
    pub fn new(
        display_id: impl Into<String>,
        codec: MediaCodec,
        max_fps: u32,
        target_bitrate_kbps: u32,
        audio_enabled: bool,
    ) -> Self {
        Self {
            display_id: display_id.into(),
            codec,
            max_fps: max_fps.clamp(1, 60),
            target_bitrate_kbps: target_bitrate_kbps.clamp(250, 20_000),
            audio_enabled,
            size: (0, 0),
            still_size: (0, 0),
        }
    }

    /// Selects the sizes of the live pictures for a viewer of `display`.
    ///
    /// The data of a JPEG has no limit, and each pixel of a Retina display needs almost three times the
    /// data. So a video in JPEG has one pixel for each point when the viewer gets a sharp still, which
    /// follows as soon as the desktop rests. Without stills, only the video can be sharp.
    pub fn fit(
        &mut self,
        display: &ComputerDisplay,
        viewer: &MediaStreamConfig,
        gets_stills: bool,
    ) {
        let [points, pixels] = sides(display);
        self.still_size = live_size(pixels, viewer);
        self.size = if self.codec == MediaCodec::Jpeg && gets_stills {
            live_size(points, viewer)
        } else {
            self.still_size
        };
    }

    /// The configuration of a recording of a display, with one pixel for each point of it.
    ///
    /// Each other size makes the recording worse for an agent: Claude reduces a larger picture, and
    /// its file fills the storage faster.
    #[must_use]
    pub fn of_recording(display: &ComputerDisplay) -> Self {
        let [(width, height), _] = sides(display);
        let (width, height) = encoded_dimensions(width, height);
        let even = |side: u32| (side as i32 & !1).max(2);
        Self {
            size: (even(width), even(height)),
            ..Self::new(
                &display.display_id,
                MediaCodec::H264,
                RECORDING_FPS,
                4_000,
                false,
            )
        }
    }
}

/// Returns the size of the live picture for a viewer. It has at least the pixels of the view, and at
/// most `full`, which is the size of the display, and the one of `encoded_dimensions`.
///
/// Each new size changes the capture, and needs a new encoder and a keyframe. The size therefore
/// changes in steps, so that a user who drags the edge of a pane does not cause one with each pixel.
#[must_use]
fn live_size(full: (u32, u32), viewer: &MediaStreamConfig) -> (i32, i32) {
    const STEPS: f64 = 16.0;
    let (width, height) = encoded_dimensions(full.0, full.1);
    let (fitted, _) = stream_dimensions(width, height, viewer);
    let needed = f64::from(fitted) / f64::from(width.max(1)) * STEPS;
    let steps = needed.ceil().clamp(1.0, STEPS);
    let size = |full: u32| ((f64::from(full) * steps / STEPS) as i32 & !1).max(2);
    (size(width), size(height))
}

/// Maximum time to wait for the one-shot VideoToolbox hardware encoder probe
/// before falling back to JPEG so a wedged `VTEncoderXPCService` never blocks
/// status or stream startup.
const HW_ENCODER_PROBE_TIMEOUT: Duration = Duration::from_secs(2);

fn hw_encoder_mask_with(probe: impl FnOnce() -> u32 + Send + 'static, timeout: Duration) -> u32 {
    let (tx, rx) = std::sync::mpsc::channel();
    let spawned = std::thread::Builder::new()
        .name("lmx-vt-probe".into())
        .spawn(move || {
            let _ = tx.send(probe());
        });
    if spawned.is_err() {
        return 0;
    }
    rx.recv_timeout(timeout).unwrap_or(0)
}

/// The hardware encoders of this Mac, as `lmx_macos_probe_hw_encoders` states them. They do not
/// change while the process runs, so the probe runs at most once and is bounded by
/// `HW_ENCODER_PROBE_TIMEOUT`.
fn hw_encoder_mask() -> u32 {
    static MASK: OnceLock<u32> = OnceLock::new();
    *MASK.get_or_init(|| {
        hw_encoder_mask_with(
            || {
                // SAFETY: The probe takes no argument, and opens only a small hardware encoder session.
                unsafe { bridge::lmx_macos_probe_hw_encoders() }
            },
            HW_ENCODER_PROBE_TIMEOUT,
        )
    })
}

const H264_ENCODER: u32 = 1;
const HEVC_ENCODER: u32 = 2;
const HEVC_444_ENCODER: u32 = 4;

/// The labels of the encoders for `ComputerAvailability`.
#[must_use]
pub fn probe_hw_encoders() -> Vec<String> {
    let hardware = [
        (H264_ENCODER, "videotoolbox-h264"),
        (HEVC_ENCODER, "videotoolbox-hevc"),
        (HEVC_444_ENCODER, "videotoolbox-hevc-444"),
    ];
    hardware
        .into_iter()
        .filter(|(encoder, _)| hw_encoder_mask() & encoder != 0)
        .map(|(_, label)| label)
        .chain(["jpeg"])
        .map(Into::into)
        .collect()
}

/// The codecs that a live stream can use, the preferred one first.
#[must_use]
pub fn live_codecs() -> Vec<MediaCodec> {
    live_codecs_of(hw_encoder_mask())
}

/// Offers hardware-backed H.264 and HEVC 4:4:4 only when their encoders exist on this Mac;
/// JPEG is always available as the fallback format.
fn live_codecs_of(encoders: u32) -> Vec<MediaCodec> {
    let mut codecs = Vec::with_capacity(3);
    if encoders & H264_ENCODER != 0 {
        codecs.push(MediaCodec::H264);
    }
    if encoders & HEVC_444_ENCODER != 0 {
        codecs.push(MediaCodec::Hevc444);
    }
    codecs.push(MediaCodec::Jpeg);
    codecs
}

/// The active list excludes a sleeping display. The online list keeps it.
pub(super) fn still_online(display_id: &str, locked: bool) -> bool {
    parse_cg_display_id(display_id).is_some_and(|id| {
        // SAFETY: CoreGraphics accepts the display ID even after disconnection.
        unsafe { CGDisplayIsOnline(id) != 0 && (locked || CGDisplayIsAsleep(id) != 0) }
    })
}

/// Parses a `"cg-<id>"` display ID into its CoreGraphics `CGDirectDisplayID`.
fn parse_cg_display_id(display_id: &str) -> Option<u32> {
    display_id
        .strip_prefix("cg-")?
        .parse()
        .ok()
        .filter(|id| *id != 0)
}

/// Enumerates active macOS displays using CoreGraphics without requiring Screen Recording consent.
#[must_use]
pub fn enumerate_displays() -> Vec<ComputerDisplay> {
    let mut ids = [0_u32; 16];
    let mut count = 0_u32;
    // SAFETY: `ids` has capacity 16 and `count` is a valid out-pointer.
    let status = unsafe { CGGetActiveDisplayList(16, ids.as_mut_ptr(), &raw mut count) };
    if status != 0 || count == 0 {
        return Vec::new();
    }
    let count = (count as usize).min(ids.len());
    let mut out = Vec::with_capacity(count);
    for (idx, &cg_id) in ids[..count].iter().enumerate() {
        // SAFETY: `cg_id` is an active display ID returned by `CGGetActiveDisplayList`.
        let bounds = unsafe { CGDisplayBounds(cg_id) };
        // SAFETY: `cg_id` is an active display ID.
        let primary = unsafe { CGDisplayIsMain(cg_id) != 0 };
        // SAFETY: `CGDisplayCopyDisplayMode` returns a retained CGDisplayModeRef or NULL.
        let mode = unsafe { CGDisplayCopyDisplayMode(cg_id) };
        let (phys_w, phys_h) = if mode.is_null() {
            (
                bounds.size.width.round() as i32,
                bounds.size.height.round() as i32,
            )
        } else {
            // SAFETY: `mode` is non-null from `CGDisplayCopyDisplayMode`.
            let w = unsafe { CGDisplayModeGetPixelWidth(mode) } as i32;
            // SAFETY: `mode` is non-null from `CGDisplayCopyDisplayMode`.
            let h = unsafe { CGDisplayModeGetPixelHeight(mode) } as i32;
            // SAFETY: `mode` is non-null and owned by this function.
            unsafe { CGDisplayModeRelease(mode) };
            (w, h)
        };
        let scale = compute_backing_scale(bounds.size.width, phys_w);
        out.push(ComputerDisplay {
            display_id: format!("cg-{cg_id}"),
            name: if primary {
                "Built-in / Main Display".into()
            } else {
                format!("Display {}", idx + 1)
            },
            origin_x: bounds.origin.x.round() as i32,
            origin_y: bounds.origin.y.round() as i32,
            logical_width: bounds.size.width,
            logical_height: bounds.size.height,
            physical_width: phys_w.max(1),
            physical_height: phys_h.max(1),
            scale_factor: scale,
            primary,
            ..Default::default()
        });
    }
    out
}

/// Computes `backingScaleFactor` from logical width and physical pixel width, guarding against zero.
#[must_use]
pub fn compute_backing_scale(logical_width: f64, physical_width: i32) -> f64 {
    if logical_width <= 0.0 || physical_width <= 0 {
        return 1.0;
    }
    (f64::from(physical_width) / logical_width).clamp(1.0, 4.0)
}

/// Owned handle around a native `VideoToolbox` `VTCompressionSession` (zero B-frames, real-time).
pub struct NativeVtEncoder {
    ptr: *mut LmxVtEncoder,
    pts_counter: i64,
    codec: MediaCodec,
    bitrate_kbps: i32,
}

impl NativeVtEncoder {
    #[must_use]
    pub fn new(
        width: i32,
        height: i32,
        codec: MediaCodec,
        target_fps: i32,
        bitrate_kbps: i32,
    ) -> Option<Self> {
        let codec_id = match codec {
            MediaCodec::Hevc444 => MediaCodec::Hevc444 as i32,
            _ => MediaCodec::H264 as i32,
        };
        // SAFETY: `lmx_macos_vt_encoder_create` returns an owned pointer or NULL on failure.
        let ptr = unsafe {
            bridge::lmx_macos_vt_encoder_create(width, height, codec_id, target_fps, bitrate_kbps)
        };
        if ptr.is_null() {
            return None;
        }
        Some(Self {
            ptr,
            pts_counter: 0,
            codec,
            bitrate_kbps,
        })
    }

    /// Reports whether the encoder was created for these values.
    #[must_use]
    pub fn is_for(&self, codec: MediaCodec, bitrate_kbps: i32) -> bool {
        self.codec == codec && self.bitrate_kbps == bitrate_kbps
    }

    /// Decodes a Browser CDP JPEG via `ImageIO` and encodes it through `VideoToolbox` into H.264/HEVC.
    /// The encoded picture has the size `fit`, or the one of the JPEG.
    pub fn transcode_jpeg(
        &mut self,
        jpeg: &[u8],
        force_keyframe: bool,
        fit: Option<(u32, u32)>,
    ) -> Option<MediaVideoFrame> {
        if jpeg.is_empty() {
            return None;
        }
        self.pts_counter += 33_333;
        let (fit_width, fit_height) = fit.unwrap_or_default();
        let mut raw = LmxEncodedVideoFrame::default();
        // SAFETY: `self.ptr` is valid, `jpeg` slice is valid for `jpeg.len()`, `raw` is writable.
        let ok = unsafe {
            bridge::lmx_macos_vt_encoder_transcode_jpeg(
                self.ptr,
                jpeg.as_ptr(),
                jpeg.len(),
                self.pts_counter,
                force_keyframe,
                fit_width as i32,
                fit_height as i32,
                &raw mut raw,
            )
        };
        if !ok {
            return None;
        }
        let frame = convert_video_frame(raw).into_frame();
        Some(MediaVideoFrame {
            source_width: frame.encoded_width,
            source_height: frame.encoded_height,
            ..frame
        })
    }
}

impl Drop for NativeVtEncoder {
    fn drop(&mut self) {
        if !self.ptr.is_null() {
            // SAFETY: `self.ptr` was allocated by `lmx_macos_vt_encoder_create` and is freed once here.
            unsafe { bridge::lmx_macos_vt_encoder_destroy(self.ptr) };
            self.ptr = std::ptr::null_mut();
        }
    }
}

/// Why ScreenCaptureKit ended a stream.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum StreamStop {
    /// The local user stopped the capture in the menu bar of macOS.
    User,
    /// The `SCStreamError` code of another stop, such as a lost display.
    System(i64),
}

/// `SCStreamErrorUserStopped`.
const STREAM_STOPPED_BY_USER: i64 = -3817;

/// The part of a configuration that changes in a running `SCStream`.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
struct StreamSettings {
    audio_enabled: bool,
    max_fps: u32,
    size: (i32, i32),
}

impl From<&MacCaptureConfig> for StreamSettings {
    fn from(config: &MacCaptureConfig) -> Self {
        Self {
            audio_enabled: config.audio_enabled,
            max_fps: config.max_fps,
            size: config.size,
        }
    }
}

/// Owned handle around a live `ScreenCaptureKit` `SCStream` with live + separate recording
/// `VideoToolbox` encoders and `AudioToolbox` `Opus` audio capture.
pub struct NativeCaptureStream {
    ptr: *mut LmxCaptureStream,
    display_id: String,
    settings: StreamSettings,
    still_size: (i32, i32),
    hides_indicator: bool,
    filter_updated_at: Option<Instant>,
    /// Set for a stream without an `SCStream`.
    #[cfg(test)]
    pub synthetic: Option<SyntheticStream>,
}

/// What a test sees and decides of a stream without an `SCStream`.
#[cfg(test)]
#[derive(Clone, Copy, Debug, Default)]
pub struct SyntheticStream {
    pub filter_updates: usize,
    pub settings_updates: usize,
    pub refuses_updates: bool,
    /// The frames for each second and the quality of a JPEG that the live encoder got last.
    pub live_rate: (u32, u8),
}

impl NativeCaptureStream {
    /// Starts a capture of a display. See `hides_indicator`.
    #[must_use]
    pub fn start(cfg: &MacCaptureConfig) -> Option<Self> {
        let cg_display_id = parse_cg_display_id(&cfg.display_id)?;
        let (width, height) = cfg.size;
        let mut hides_indicator = false;
        // SAFETY: The out-pointer is writable.
        let ptr = unsafe {
            bridge::lmx_macos_capture_start(
                cg_display_id,
                cfg.codec as i32,
                cfg.max_fps as i32,
                cfg.target_bitrate_kbps as i32,
                cfg.audio_enabled,
                width,
                height,
                &raw mut hides_indicator,
            )
        };
        if ptr.is_null() {
            return None;
        }
        Some(Self {
            ptr,
            display_id: cfg.display_id.clone(),
            settings: cfg.into(),
            still_size: cfg.still_size,
            hides_indicator,
            filter_updated_at: None,
            #[cfg(test)]
            synthetic: None,
        })
    }

    /// Creates a stream that shows only the pictures of `push_picture`.
    #[cfg(test)]
    pub(super) fn synthetic(cfg: &MacCaptureConfig, hides_indicator: bool) -> Self {
        // SAFETY: Allocates a stream without an `SCStream`, which `Drop` frees.
        let ptr = unsafe { bridge::lmx_macos_test_capture_stream_create() };
        assert!(!ptr.is_null());
        Self {
            ptr,
            display_id: cfg.display_id.clone(),
            settings: cfg.into(),
            still_size: cfg.still_size,
            hides_indicator,
            filter_updated_at: None,
            synthetic: Some(SyntheticStream::default()),
        }
    }

    #[cfg(test)]
    pub fn push_picture(&mut self, width: i32, height: i32) {
        // SAFETY: `self.ptr` is live, and the picture is synthetic.
        unsafe { bridge::lmx_macos_test_capture_stream_push_picture(self.ptr, width, height) };
    }

    /// Shows a picture of one color, as ScreenCaptureKit gives it for a Display P3 screen.
    #[cfg(test)]
    fn push_display_p3(&mut self, (width, height): (i32, i32), [red, green, blue]: [u8; 3]) {
        // SAFETY: `self.ptr` is live, and the picture is synthetic.
        unsafe {
            bridge::lmx_macos_test_capture_stream_push_display_p3(
                self.ptr, width, height, red, green, blue,
            );
        };
    }

    /// Shows a white picture with a black line of one pixel in each 16 rows.
    #[cfg(test)]
    fn push_lines(&mut self, width: i32, height: i32) {
        // SAFETY: `self.ptr` is live, and the picture is synthetic.
        unsafe { bridge::lmx_macos_test_capture_stream_push_lines(self.ptr, width, height) };
    }

    #[cfg(test)]
    pub fn push_audio(&mut self, sound: bridge::LmxTestSound, pts_us: i64) {
        // SAFETY: `self.ptr` is live, and the sound is synthetic.
        unsafe { bridge::lmx_macos_test_capture_stream_push_audio(self.ptr, sound, pts_us) };
    }

    #[cfg(test)]
    pub fn report_stop(&mut self, code: i64) {
        // SAFETY: `self.ptr` is live.
        unsafe { bridge::lmx_macos_test_capture_stream_report_stop(self.ptr, code) };
    }

    /// The display that the pictures show.
    #[must_use]
    pub fn display_id(&self) -> &str {
        &self.display_id
    }

    /// Reports whether the filter leaves out the control indicator, which is the only window of the
    /// companion. ScreenCaptureKit knows the companion only after that window exists.
    #[must_use]
    pub const fn hides_indicator(&self) -> bool {
        self.hides_indicator
    }

    /// Returns when `update_filter` last ran.
    #[must_use]
    pub const fn filter_updated_at(&self) -> Option<Instant> {
        self.filter_updated_at
    }

    /// Replaces the filter. Blocks while ScreenCaptureKit lists the content of the desktop.
    pub fn update_filter(&mut self) -> bool {
        self.filter_updated_at = Some(Instant::now());
        #[cfg(test)]
        if let Some(synthetic) = &mut self.synthetic {
            synthetic.filter_updates += 1;
            self.hides_indicator |= !synthetic.refuses_updates;
            return !synthetic.refuses_updates;
        }
        let mut hides_indicator = false;
        // SAFETY: `self.ptr` is live, and the out-pointer is writable.
        let updated =
            unsafe { bridge::lmx_macos_capture_update_filter(self.ptr, &raw mut hides_indicator) };
        if updated {
            self.hides_indicator = hides_indicator;
        }
        updated
    }

    /// Applies the settings of `cfg` that differ from the running ones. An update of an
    /// `SCStream` blocks, and a viewer repeats an equal configuration with each acknowledgement.
    pub fn update_settings(&mut self, cfg: &MacCaptureConfig) -> bool {
        let settings = StreamSettings::from(cfg);
        if self.settings != settings && !self.change_settings(settings) {
            return false;
        }
        self.still_size = cfg.still_size;
        true
    }

    fn change_settings(&mut self, settings: StreamSettings) -> bool {
        if !self.update_stream(settings) {
            return false;
        }
        self.settings = settings;
        if !settings.audio_enabled {
            // The sound that arrived during the update belongs to the time before the mute.
            // SAFETY: `self.ptr` is live.
            unsafe { bridge::lmx_macos_capture_discard_audio(self.ptr) };
        }
        true
    }

    fn update_stream(&mut self, settings: StreamSettings) -> bool {
        #[cfg(test)]
        if let Some(synthetic) = &mut self.synthetic {
            synthetic.settings_updates += 1;
            return !synthetic.refuses_updates;
        }
        let (width, height) = settings.size;
        // SAFETY: `self.ptr` is live.
        unsafe {
            bridge::lmx_macos_capture_update_config(
                self.ptr,
                settings.audio_enabled,
                settings.max_fps as i32,
                width,
                height,
            )
        }
    }

    /// Reports the state of a frame without a picture, as ScreenCaptureKit does.
    #[cfg(test)]
    pub fn report_status(&mut self, status: i32) -> bool {
        // SAFETY: `self.ptr` is live.
        unsafe { bridge::lmx_macos_test_capture_stream_report_status(self.ptr, status) }
    }

    /// Reports whether the picture of the screen is in this stream now.
    #[must_use]
    pub fn shows_picture(&self) -> bool {
        const SHOWN: i32 = 1;
        self.stopped().is_none() && self.picture_state() == SHOWN
    }

    /// Reports whether macOS ended the stream, or gives no picture in it any more. A stream that
    /// waits for its first picture lost nothing.
    #[must_use]
    pub fn lost_picture(&self) -> bool {
        const BLANK: i32 = 2;
        self.stopped().is_some() || self.picture_state() == BLANK
    }

    /// The `LmxPictureState`.
    fn picture_state(&self) -> i32 {
        // SAFETY: `self.ptr` is live, and the bridge reads an atomic value.
        unsafe { bridge::lmx_macos_capture_picture_state(self.ptr) }
    }

    /// Returns why the stream ended, or `None` while it runs.
    #[must_use]
    pub fn stopped(&self) -> Option<StreamStop> {
        // SAFETY: `self.ptr` is live, and the bridge reads an atomic value.
        match unsafe { bridge::lmx_macos_capture_stop_code(self.ptr) } {
            0 => None,
            STREAM_STOPPED_BY_USER => Some(StreamStop::User),
            code => Some(StreamStop::System(code)),
        }
    }

    /// Starts a recording whose pictures have the size `size`, or the one of the capture.
    pub fn start_recording(&mut self, keyframe_interval_ms: i32, size: Option<(i32, i32)>) -> bool {
        let (width, height) = size.unwrap_or_default();
        // SAFETY: `self.ptr` is live.
        unsafe {
            bridge::lmx_macos_capture_start_recording(self.ptr, keyframe_interval_ms, width, height)
        }
    }

    /// Ends the recording, and returns its pictures that nobody took yet.
    pub fn stop_recording(&mut self) -> Vec<EncodedVideoPacket> {
        // SAFETY: `self.ptr` is live.
        unsafe { bridge::lmx_macos_capture_stop_recording(self.ptr) };
        // It needs no permit, because it captures nothing. The session decides what leaves.
        std::iter::from_fn(|| self.next_recorded()).collect()
    }

    /// Ends every picture of the stream. Its sound continues.
    pub fn end_pictures(&mut self) {
        self.set_flow_budget(false, false);
    }

    /// Returns the last picture of a stream that rests, or `None` while a newer one waits.
    #[must_use]
    pub fn settled_picture(&self, _: &CapturePermit) -> Option<Picture> {
        // SAFETY: `self.ptr` is live. Returns an owned picture, which `Drop` frees, or null.
        let ptr = unsafe { bridge::lmx_macos_capture_settled_picture(self.ptr) };
        (!ptr.is_null()).then_some(Picture { ptr })
    }

    pub fn take_damage(&mut self) -> bool {
        // SAFETY: `self.ptr` is live and capture takes the flag atomically.
        unsafe { bridge::lmx_macos_capture_take_damage(self.ptr) }
    }

    pub fn set_live_codec(&mut self, codec: MediaCodec) {
        // SAFETY: The live stream serializes encoder updates through its sample queue.
        unsafe { bridge::lmx_macos_capture_set_live_codec(self.ptr, codec as i32) };
    }

    /// The size of each picture that the stream gives from now on.
    #[cfg(test)]
    pub const fn size(&self) -> (i32, i32) {
        self.settings.size
    }

    /// The size that the sharp still picture must have.
    #[must_use]
    pub const fn still_size(&self) -> (i32, i32) {
        self.still_size
    }

    /// Returns the size of the last picture, or `None` before the first one.
    ///
    /// After a change of the settings, it can still have the old size. Apple does not document whether
    /// ScreenCaptureKit gives a picture then while the desktop stays as it is.
    #[must_use]
    pub fn last_picture_size(&self) -> Option<(i32, i32)> {
        let (mut width, mut height) = (0, 0);
        // SAFETY: `self.ptr` is live, and both out-pointers are writable.
        let has_picture = unsafe {
            bridge::lmx_macos_capture_last_picture_size(self.ptr, &raw mut width, &raw mut height)
        };
        has_picture.then_some((width, height))
    }

    pub fn set_live_rate(&mut self, fps: u32, bitrate_kbps: u32, jpeg_quality: u8) {
        #[cfg(test)]
        if let Some(synthetic) = &mut self.synthetic {
            synthetic.live_rate = (fps, jpeg_quality);
        }
        // SAFETY: The live stream serializes encoder updates through its sample queue.
        unsafe {
            bridge::lmx_macos_capture_set_live_rate(
                self.ptr,
                fps as i32,
                bitrate_kbps as i32,
                f32::from(jpeg_quality) / 100.0,
            );
        };
    }

    pub fn set_flow_budget(&mut self, allow_encode: bool, force_keyframe: bool) {
        // SAFETY: `self.ptr` is live and updates atomic flags inside `LmxCaptureStream`.
        unsafe {
            bridge::lmx_macos_capture_set_flow_budget(self.ptr, allow_encode, force_keyframe);
        }
    }

    pub fn pop_live_video(&mut self, _: &CapturePermit) -> Option<EncodedVideoPacket> {
        let mut raw = LmxEncodedVideoFrame::default();
        // SAFETY: `self.ptr` is live and `raw` is a writable stack slot.
        let ok = unsafe { bridge::lmx_macos_capture_pop_video(self.ptr, &raw mut raw) };
        if !ok {
            return None;
        }
        Some(convert_video_frame(raw))
    }

    pub fn pop_recording_video(&mut self, _: &CapturePermit) -> Option<EncodedVideoPacket> {
        self.next_recorded()
    }

    fn next_recorded(&mut self) -> Option<EncodedVideoPacket> {
        let mut raw = LmxEncodedVideoFrame::default();
        // SAFETY: `self.ptr` is live and `raw` is a writable stack slot.
        let ok = unsafe { bridge::lmx_macos_capture_pop_recording_video(self.ptr, &raw mut raw) };
        if !ok {
            return None;
        }
        Some(convert_video_frame(raw))
    }

    pub fn pop_audio(&mut self, _: &SoundPermit) -> Option<EncodedAudioPacket> {
        let mut raw = LmxEncodedAudioFrame::default();
        // SAFETY: `self.ptr` is live and `raw` is a writable stack slot.
        let ok = unsafe { bridge::lmx_macos_capture_pop_audio(self.ptr, &raw mut raw) };
        if !ok {
            return None;
        }
        Some(convert_audio_frame(raw))
    }
}

impl Drop for NativeCaptureStream {
    fn drop(&mut self) {
        if !self.ptr.is_null() {
            // SAFETY: `self.ptr` was returned by `lmx_macos_capture_start` and is freed once here.
            unsafe { bridge::lmx_macos_capture_stop(self.ptr) };
            self.ptr = std::ptr::null_mut();
        }
    }
}

#[must_use]
pub fn read_cursor_image(
    _: &CapturePermit,
) -> Option<crate::proto::leapmux::v1::MediaCursorUpdate> {
    let mut cursor = bridge::LmxCursorImage::default();
    // SAFETY: The bridge writes only to the live cursor descriptor.
    let read = unsafe { bridge::lmx_macos_read_cursor_image(&raw mut cursor) };
    if !read {
        return None;
    }
    let rgba = bridge::take_byte_buf(cursor.rgba);
    Some(crate::proto::leapmux::v1::MediaCursorUpdate {
        visible: !rgba.is_empty(),
        x: cursor.x,
        y: cursor.y,
        width: cursor.width,
        height: cursor.height,
        hotspot_x: cursor.hotspot_x,
        hotspot_y: cursor.hotspot_y,
        image_scale: cursor.image_scale,
        rgba,
        ..Default::default()
    })
}

/// The time limit for a call of the bridge that must end at `deadline`. It is 0 after that time.
fn milliseconds_until(deadline: Instant) -> i64 {
    let limit = deadline.saturating_duration_since(Instant::now());
    limit.as_millis().try_into().unwrap_or(i64::MAX / 1_000_000)
}

/// An encoded picture of a display.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct Screenshot {
    pub image: Vec<u8>,
    pub width: u32,
    pub height: u32,
}

/// The size of a picture of a display. A Retina display has several pixels for each point.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum PictureSize {
    /// One pixel for each point.
    Points,
    /// Each pixel of the display. The text recognition misreads small text without them.
    Pixels,
    /// The width and the height of a live video.
    Video(i32, i32),
}

/// A display whose pictures can be captured one after the other, without the control indicator.
pub struct PictureSource {
    ptr: *mut LmxPictureSource,
}

impl PictureSource {
    /// Returns `None` when macOS permits no capture of this display.
    #[must_use]
    pub fn open(display_id: &str, size: PictureSize) -> Option<Self> {
        let cg_display_id = parse_cg_display_id(display_id)?;
        // SAFETY: Returns an owned source, which `Drop` closes, or null.
        let ptr = unsafe {
            bridge::lmx_macos_picture_source_open(cg_display_id, size == PictureSize::Pixels)
        };
        if ptr.is_null() {
            return None;
        }
        if let PictureSize::Video(width, height) = size {
            // SAFETY: `ptr` is live, and no capture uses it yet.
            unsafe { bridge::lmx_macos_picture_source_set_size(ptr, width, height) };
        }
        Some(Self { ptr })
    }

    /// Captures the display. Returns `None` when macOS gives no picture.
    #[must_use]
    pub fn capture(&self, _: CapturePermit) -> Option<Picture> {
        // SAFETY: `self.ptr` is live. Returns an owned picture, which `Drop` frees, or null.
        let ptr = unsafe { bridge::lmx_macos_picture_source_capture(self.ptr) };
        (!ptr.is_null()).then_some(Picture { ptr })
    }
}

impl Drop for PictureSource {
    fn drop(&mut self) {
        // SAFETY: The bridge returned the source, and it is closed once here.
        unsafe { bridge::lmx_macos_picture_source_close(self.ptr) };
    }
}

/// One picture of a display, without the control indicator. It is in the memory of this process.
pub struct Picture {
    ptr: *mut LmxPicture,
}

// SAFETY: The picture never changes, and any thread can read and free it.
unsafe impl Send for Picture {}

impl Picture {
    /// Decodes a PNG or a JPEG.
    #[cfg(test)]
    pub fn decode(image: &[u8]) -> Self {
        // SAFETY: `image` is readable for its length. Returns an owned picture or null.
        let ptr = unsafe { bridge::lmx_macos_test_picture(image.as_ptr(), image.len()) };
        assert!(!ptr.is_null(), "the picture of a test is readable");
        Self { ptr }
    }

    /// Encodes the picture as JPEG with the given quality, or as PNG. Its colors are the ones of sRGB,
    /// as in the video, also for a display that shows more colors.
    ///
    /// ImageIO is no help here: its PNG of a photo needs half a second, in which the live video stops.
    /// Its JPEG has less resolution for the colors below the best quality.
    #[must_use]
    pub fn encode(&self, jpeg_quality: Option<u8>) -> Option<Screenshot> {
        let RgbaFrame {
            width,
            height,
            rgba,
        } = self.pixels()?;
        let image = match jpeg_quality {
            Some(quality) => encode_rgba_to_jpeg(&rgba, width, height, quality).ok()?,
            None => encode_desktop_png(&rgba, width, height).ok()?,
        };
        Some(Screenshot {
            image,
            width,
            height,
        })
    }

    /// Returns the pixels in the colors of sRGB.
    #[must_use]
    pub fn pixels(&self) -> Option<RgbaFrame> {
        let (mut width, mut height) = (0, 0);
        // SAFETY: `self.ptr` is live, and both out-pointers are writable.
        let rgba = bridge::take_byte_buf(unsafe {
            bridge::lmx_macos_picture_pixels(self.ptr, &raw mut width, &raw mut height)
        });
        (!rgba.is_empty()).then_some(RgbaFrame {
            width: width as u32,
            height: height as u32,
            rgba,
        })
    }
}

impl Drop for Picture {
    fn drop(&mut self) {
        // SAFETY: The bridge returned the picture, and it is freed once here.
        unsafe { bridge::lmx_macos_picture_free(self.ptr) };
    }
}

/// Decodes frames from an MP4 recording. A `target_fps` of 0 gives the frame that is on the screen
/// at `start_offset_ms`, and no frame after the end of the recording. Another rate gives up to
/// `max_frames` that start there or later, and no frame after the start of the last one.
///
/// Returns `None` when the file, or its part at `start_offset_ms`, cannot be decoded before `deadline`.
#[must_use]
pub fn decode_mp4_recording_frames(
    mp4_path: &str,
    start_offset_ms: i64,
    max_frames: i32,
    target_fps: i32,
    deadline: Instant,
) -> Option<Vec<MediaRecordedStill>> {
    let c_path = bridge::to_cstring_lossy(mp4_path);
    // SAFETY: `c_path` is a valid C string; returned list is freed before returning.
    let mut raw = unsafe {
        bridge::lmx_macos_decode_mp4_frames(
            c_path.as_ptr(),
            start_offset_ms,
            max_frames,
            target_fps,
            milliseconds_until(deadline),
        )
    };
    let mut index = 0;
    // SAFETY: `raw.frames` is null or points to `raw.count` initialized frames.
    let frames = unsafe {
        bridge::copy_items(raw.frames, raw.count, |frame| {
            index += 1;
            MediaRecordedStill {
                index: index - 1,
                offset_ms: frame.offset_ms,
                time_unix_ms: frame.offset_ms,
                media_type: "image/jpeg".into(),
                image: bridge::byte_buf_to_vec(frame.jpeg_data),
            }
        })
    };
    let failed = raw.failed;
    // SAFETY: `raw` was returned by `lmx_macos_decode_mp4_frames` and is freed once here.
    unsafe { bridge::lmx_free_decoded_still_list(&raw mut raw) };
    // The frames before a damaged part are good. The next page starts at that part, and fails.
    (!failed || !frames.is_empty()).then_some(frames)
}

#[cfg(test)]
pub(super) mod tests {
    use std::collections::BTreeSet;

    use super::*;
    use crate::platform::media::decode_png_to_rgba;

    /// A deadline that the decoding of a test does not reach.
    fn in_time() -> Instant {
        Instant::now() + std::time::Duration::from_secs(600)
    }

    fn jpeg(width: i32, height: i32) -> Vec<u8> {
        let rgba: Vec<u8> = (0..width * height)
            .flat_map(|pixel| [(pixel % width) as u8, (pixel / width) as u8, 90, 255])
            .collect();
        // SAFETY: `rgba` has `width * height * 4` bytes.
        bridge::take_byte_buf(unsafe {
            bridge::lmx_macos_encode_rgba_to_jpeg(rgba.as_ptr(), width, height, 0.85)
        })
    }

    fn config(codec: MediaCodec) -> MacCaptureConfig {
        MacCaptureConfig::new("cg-1", codec, 30, 4_000, true)
    }

    /// A stream whose live encoder takes the next picture.
    fn ready_stream(config: &MacCaptureConfig) -> NativeCaptureStream {
        let mut stream = NativeCaptureStream::synthetic(config, true);
        stream.set_live_codec(config.codec);
        stream.set_flow_budget(true, true);
        stream
    }

    #[test]
    fn probe_hw_encoders_queries_real_videotoolbox() {
        let encoders = probe_hw_encoders();
        assert!(encoders.contains(&"jpeg".to_string()));
        assert!(
            encoders.iter().any(|e| e.starts_with("videotoolbox-")),
            "expected at least one VideoToolbox hardware encoder on macOS, got {encoders:?}"
        );
    }

    #[test]
    fn hevc_444_is_offered_only_with_its_encoder_profile() {
        assert_eq!(live_codecs_of(0), [MediaCodec::Jpeg]);
        assert_eq!(
            live_codecs_of(H264_ENCODER | HEVC_ENCODER),
            [MediaCodec::H264, MediaCodec::Jpeg]
        );
        assert_eq!(
            live_codecs_of(H264_ENCODER | HEVC_444_ENCODER),
            [MediaCodec::H264, MediaCodec::Hevc444, MediaCodec::Jpeg]
        );
    }

    #[test]
    fn hw_encoder_probe_respects_timeout_and_returns_fallback_mask() {
        assert_eq!(
            hw_encoder_mask_with(|| H264_ENCODER | HEVC_444_ENCODER, Duration::from_secs(1)),
            H264_ENCODER | HEVC_444_ENCODER
        );
        let (release_tx, release_rx) = std::sync::mpsc::channel::<()>();
        let started = Instant::now();
        let mask = hw_encoder_mask_with(
            move || {
                let _ = release_rx.recv();
                H264_ENCODER
            },
            Duration::from_millis(50),
        );
        let _ = release_tx.send(());
        assert_eq!(mask, 0);
        assert!(started.elapsed() < Duration::from_secs(1));
    }

    #[test]
    fn only_the_id_of_a_display_selects_one() {
        assert_eq!(parse_cg_display_id("cg-69733382"), Some(69_733_382));
        for unknown in ["", "cg-", "cg-0", "cg-x", "7", "monitor-1"] {
            assert_eq!(parse_cg_display_id(unknown), None, "{unknown:?}");
        }
    }

    #[test]
    fn the_live_picture_covers_the_view_and_changes_its_size_in_steps() {
        let display = ComputerDisplay {
            logical_width: 1512.0,
            logical_height: 982.0,
            physical_width: 3024,
            physical_height: 1964,
            ..Default::default()
        };
        let [_, pixels] = sides(&display);
        let size = |max_width, max_height, device_pixel_ratio| {
            let viewer = MediaStreamConfig {
                max_width,
                max_height,
                device_pixel_ratio,
                ..Default::default()
            };
            live_size(pixels, &viewer)
        };
        // A view with the scale of this Mac gets each pixel of it.
        for full in [size(1512, 982, 2.0), size(5000, 5000, 2.0)] {
            assert_eq!(full, (3024, 1964));
        }
        // A view of 1300 points needs 2600 pixels, and 14 of 16 steps cover it.
        assert_eq!(size(1300, 982, 2.0), (2646, 1718));
        // The same view on a display without a Retina scale, and one whose height is the limit.
        assert_eq!(size(1300, 982, 1.0), (1322, 858));
        assert_eq!(size(1512, 491, 1.0), (756, 490));
        // A phone with 780 pixels.
        assert_eq!(size(390, 800, 2.0), (944, 612));
        assert_eq!(size(1, 1, 1.0), (188, 122));
        let sizes: BTreeSet<_> = (1..=1512).map(|width| size(width, 982, 2.0)).collect();
        assert_eq!(sizes.len(), 16, "{sizes:?}");
    }

    #[test]
    fn a_large_display_gets_no_larger_picture_than_an_encoder_accepts() {
        let display = ComputerDisplay {
            display_id: "cg-1".into(),
            logical_width: 2560.0,
            logical_height: 1440.0,
            physical_width: 5120,
            physical_height: 2880,
            ..Default::default()
        };
        let viewer = |max_width| MediaStreamConfig {
            max_width,
            max_height: 5000,
            device_pixel_ratio: 2.0,
            ..Default::default()
        };
        let [_, pixels] = sides(&display);
        assert_eq!(live_size(pixels, &viewer(5000)), (4096, 2304));
        for max_width in 1..=5000 {
            let (width, height) = live_size(pixels, &viewer(max_width));
            assert!(width.max(height) <= 4096, "{max_width}: {width}x{height}");
        }
        // A recording has one pixel for each point.
        assert_eq!(MacCaptureConfig::of_recording(&display).size, (2560, 1440));
        let wall = ComputerDisplay {
            logical_width: 7680.0,
            logical_height: 1441.0,
            ..display
        };
        assert_eq!(MacCaptureConfig::of_recording(&wall).size, (4096, 768));
    }

    #[test]
    fn a_repeated_configuration_does_not_update_the_stream() {
        let config = MacCaptureConfig::new("cg-1", MediaCodec::H264, 30, 4_000, false);
        let mut stream = NativeCaptureStream::synthetic(&config, true);
        for _ in 0..10 {
            assert!(stream.update_settings(&config));
        }
        assert_eq!(stream.synthetic.unwrap().settings_updates, 0);

        let with_audio = MacCaptureConfig {
            audio_enabled: true,
            ..config
        };
        assert!(stream.update_settings(&with_audio));
        assert!(stream.update_settings(&with_audio));
        assert_eq!(stream.synthetic.unwrap().settings_updates, 1);
    }

    #[test]
    fn a_stream_reports_who_stopped_it() {
        for (code, reason) in [
            (-3817, StreamStop::User),
            (-3821, StreamStop::System(-3821)),
        ] {
            let mut stream = NativeCaptureStream::synthetic(&config(MediaCodec::H264), true);
            assert_eq!(stream.stopped(), None);
            stream.report_stop(code);
            assert_eq!(stream.stopped(), Some(reason));
        }
    }

    #[test]
    fn a_stream_knows_whether_it_shows_the_screen() {
        // The values of `SCFrameStatus`.
        const COMPLETE: i32 = 0;
        const IDLE: i32 = 1;
        const STARTED: i32 = 4;
        let mut stream = NativeCaptureStream::synthetic(&config(MediaCodec::H264), true);
        let state = |stream: &NativeCaptureStream| (stream.shows_picture(), stream.lost_picture());
        assert_eq!(state(&stream), (false, false), "no picture came yet");
        for lost in [2, 3, 5] {
            stream.push_picture(64, 48);
            assert_eq!(state(&stream), (true, false));
            // The screen did not change, so its last picture is still right.
            assert!(!stream.report_status(IDLE));
            assert_eq!(state(&stream), (true, false));
            assert!(!stream.report_status(lost));
            assert_eq!(state(&stream), (false, true), "{lost}");
        }
        assert!(stream.report_status(COMPLETE) && stream.report_status(STARTED));
        stream.push_picture(64, 48);
        stream.report_stop(-3821);
        assert_eq!(state(&stream), (false, true));
    }

    #[test]
    fn backing_scale_handles_retina_standard_and_zero() {
        assert!((compute_backing_scale(1512.0, 3024) - 2.0).abs() < 1e-6);
        assert!((compute_backing_scale(1920.0, 1920) - 1.0).abs() < 1e-6);
        assert!((compute_backing_scale(0.0, 1920) - 1.0).abs() < 1e-6);
    }

    #[test]
    fn a_live_keyframe_holds_its_parameter_sets_and_no_still() {
        for codec in [MediaCodec::H264, MediaCodec::Hevc444] {
            if !live_codecs().contains(&codec) {
                continue;
            }
            let mut stream = ready_stream(&config(codec));
            stream.push_picture(320, 240);
            let frame = stream.pop_live_video(&CapturePermit::for_test()).unwrap();
            assert_eq!((frame.codec, frame.keyframe), (codec, true));
            assert_eq!((frame.encoded_width, frame.encoded_height), (320, 240));
            assert!(frame.data.starts_with(&[0, 0, 0, 1]), "Annex B start code");
            assert_ne!(frame.codec_config, Vec::<u8>::new());
            assert!(frame.data.starts_with(&frame.codec_config));
            if codec == MediaCodec::H264 {
                assert_eq!(
                    h264::declare_no_reordering(&frame.codec_config),
                    frame.codec_config,
                    "the parameter sets state that no picture is reordered"
                );
            }
            assert_eq!(frame.still_jpeg, Vec::<u8>::new());
        }
    }

    #[test]
    fn a_stream_states_its_colors() {
        let mut stream = ready_stream(&config(MediaCodec::H264));
        assert!(stream.start_recording(10_000, None));
        stream.push_picture(320, 240);
        for frame in [
            stream.pop_live_video(&CapturePermit::for_test()),
            stream.pop_recording_video(&CapturePermit::for_test()),
        ] {
            let sets = frame.unwrap().codec_config;
            // The limited range, and the numbers of BT.709, sRGB and BT.709 for the primaries, the
            // transfer function and the matrix.
            assert_eq!(
                h264::color_description(sets.strip_prefix(&[0, 0, 0, 1]).unwrap()),
                Some((false, [1, 13, 1]))
            );
        }
    }

    /// Decodes a keyframe, and returns Y, Cb and Cr of one pixel.
    fn ycbcr_at(keyframe: &[u8], (column, row): (i32, i32)) -> [u8; 3] {
        let mut pixel = [0; 3];
        // SAFETY: `keyframe` is readable for its length, and `pixel` has the three bytes.
        let is_decoded = unsafe {
            bridge::lmx_macos_test_decode_pixel(
                keyframe.as_ptr(),
                keyframe.len(),
                column,
                row,
                pixel.as_mut_ptr(),
            )
        };
        assert!(is_decoded);
        pixel
    }

    fn center_ycbcr(frame: &EncodedVideoPacket) -> [u8; 3] {
        assert!(frame.keyframe);
        let center = (frame.encoded_width / 2, frame.encoded_height / 2);
        ycbcr_at(&frame.data, center)
    }

    #[test]
    fn a_picture_of_a_display_p3_screen_has_the_values_of_the_stated_colors() {
        // The recording of the second one needs bars.
        for recorded_size in [None, Some((160, 60))] {
            let mut stream = ready_stream(&config(MediaCodec::H264));
            assert!(stream.start_recording(10_000, recorded_size));
            // The pure red of a web page has these values on the screen.
            stream.push_display_p3((320, 240), [234, 51, 35]);
            let live = stream.pop_live_video(&CapturePermit::for_test()).unwrap();
            assert_eq!((live.encoded_width, live.encoded_height), (320, 240));
            for frame in [
                live,
                stream
                    .pop_recording_video(&CapturePermit::for_test())
                    .unwrap(),
            ] {
                // The pure red of sRGB with the matrix of BT.709. Other rules give (92, 104, 209).
                let center = center_ycbcr(&frame);
                let difference = center.iter().zip([63_u8, 102, 240]);
                assert!(
                    difference
                        .clone()
                        .all(|(value, wanted)| value.abs_diff(wanted) <= 2),
                    "{recorded_size:?}: {center:?}"
                );
            }
        }
    }

    /// A screenshot and a still have the colors of the video on such a screen.
    #[test]
    fn a_png_of_a_display_p3_screen_has_the_colors_of_srgb() {
        let mut stream = ready_stream(&config(MediaCodec::H264));
        // The pure red of a web page has these values on the screen.
        stream.push_display_p3((320, 240), [234, 51, 35]);
        let permit = CapturePermit::for_test();
        stream.pop_live_video(&permit).unwrap();
        let still = stream.settled_picture(&permit).unwrap();
        let png = still.encode(None).unwrap().image;
        let (rgba, ..) = decode_png_to_rgba(&png).unwrap();
        let center = &rgba[(120 * 320 + 160) * 4..][..4];
        let difference = center.iter().zip([255_u8, 0, 0, 255]);
        assert!(
            difference
                .clone()
                .all(|(value, wanted)| value.abs_diff(wanted) <= 2),
            "{center:?}"
        );
    }

    #[test]
    fn the_capture_gives_the_colors_that_the_stream_states() {
        // SAFETY: The hook builds a configuration, and starts no capture.
        assert!(unsafe { bridge::lmx_macos_test_capture_gives_srgb() });
    }

    #[test]
    fn the_last_picture_has_the_old_size_until_a_new_one_comes() {
        let old = MacCaptureConfig {
            size: (320, 240),
            ..config(MediaCodec::H264)
        };
        let mut stream = ready_stream(&old);
        assert_eq!(stream.last_picture_size(), None);
        stream.push_picture(320, 240);
        let new = MacCaptureConfig {
            size: (640, 480),
            ..old
        };
        assert!(stream.update_settings(&new));
        assert_eq!(stream.last_picture_size(), Some((320, 240)));
        stream.push_picture(640, 480);
        assert_eq!(stream.last_picture_size(), Some((640, 480)));
    }

    #[test]
    fn a_source_of_pictures_takes_the_size_of_a_video() {
        // SAFETY: The hook builds a configuration, and captures nothing.
        assert!(unsafe { bridge::lmx_macos_test_picture_source_takes_a_size() });
    }

    #[test]
    fn a_keyframe_request_on_a_still_screen_gives_one_keyframe() {
        let mut stream = ready_stream(&config(MediaCodec::H264));
        stream.push_picture(320, 240);
        let first = stream.pop_live_video(&CapturePermit::for_test()).unwrap();
        for _ in 0..2 {
            // The rate limit accepts the next picture after one interval.
            std::thread::sleep(std::time::Duration::from_millis(40));
            stream.set_flow_budget(true, true);
            stream.set_flow_budget(true, false);
            // This call waits for the queued work of the stream.
            stream.set_live_codec(MediaCodec::H264);
            let again = stream.pop_live_video(&CapturePermit::for_test()).unwrap();
            assert!(again.keyframe && !again.codec_config.is_empty());
            assert_eq!(again.captured_unix_us, first.captured_unix_us);
            assert!(stream.pop_live_video(&CapturePermit::for_test()).is_none());
        }
    }

    #[test]
    fn a_stream_replaces_an_encoder_session_that_fails() {
        let mut stream = ready_stream(&config(MediaCodec::H264));
        assert!(stream.start_recording(10_000, None));
        stream.push_picture(320, 240);
        assert!(
            stream.pop_live_video(&CapturePermit::for_test()).is_some()
                && stream
                    .pop_recording_video(&CapturePermit::for_test())
                    .is_some()
        );
        // SAFETY: `stream.ptr` is live.
        unsafe { bridge::lmx_macos_test_capture_stream_break_encoders(stream.ptr) };
        // The rate limit accepts the next live picture after one interval.
        std::thread::sleep(std::time::Duration::from_millis(40));
        stream.push_picture(320, 240);
        let live = stream.pop_live_video(&CapturePermit::for_test()).unwrap();
        let recorded = stream
            .pop_recording_video(&CapturePermit::for_test())
            .unwrap();
        assert!(live.keyframe && recorded.keyframe, "a decoder starts here");
        assert_ne!(recorded.still_jpeg, Vec::<u8>::new());
    }

    #[test]
    fn a_viewer_gets_each_pixel_of_the_captured_picture() {
        for codec in [MediaCodec::H264, MediaCodec::Jpeg] {
            let mut stream = ready_stream(&config(codec));
            for (width, height) in [(640, 480), (320, 240)] {
                // The rate limit accepts the next picture after one interval.
                std::thread::sleep(std::time::Duration::from_millis(40));
                stream.push_lines(width, height);
                let live = stream.pop_live_video(&CapturePermit::for_test()).unwrap();
                assert_eq!(
                    (live.codec, live.encoded_width, live.encoded_height),
                    (codec, width, height)
                );
                // A decoder starts at each new size.
                assert!(live.keyframe);
                // The still covers the live picture, so it has the same size.
                let still = stream.settled_picture(&CapturePermit::for_test()).unwrap();
                let [png, jpeg] = [None, Some(92)].map(|quality| still.encode(quality).unwrap());
                for still in [&png, &jpeg] {
                    assert_eq!((still.width as i32, still.height as i32), (width, height));
                }
                let (png, jpeg) = (png.image, jpeg.image);
                assert!(jpeg.starts_with(&[0xFF, 0xD8]) && has_full_color(&jpeg));
                let (rgba, ..) = decode_png_to_rgba(&png).unwrap();
                let tone = |row: i32| rgba[((row * width + width / 2) * 4) as usize];
                assert!(tone(16) < 10 && tone(15) > 240 && tone(17) > 240);
            }
        }
    }

    /// Reports whether a JPEG has one color sample for each pixel. Its frame header states it.
    pub(in crate::platform::macos) fn has_full_color(jpeg: &[u8]) -> bool {
        let header = jpeg
            .windows(2)
            .position(|marker| marker == [0xFF, 0xC0])
            .unwrap();
        // The marker, the length, the precision, the two sides, the count, and the number of the luma
        // come first.
        jpeg[header + 11] == 0x11
    }

    #[test]
    fn a_recording_keeps_thin_lines_when_it_scales_a_picture() {
        let mut stream = ready_stream(&config(MediaCodec::H264));
        assert!(stream.start_recording(10_000, Some((320, 240))));
        stream.push_lines(640, 480);
        let recorded = stream
            .pop_recording_video(&CapturePermit::for_test())
            .unwrap();
        let size = (recorded.encoded_width, recorded.encoded_height);
        assert_eq!(size, (320, 240));
        let (rgba, ..) = crate::platform::media::decode_jpeg_to_rgba(&recorded.still_jpeg).unwrap();
        let tone = |row: usize| rgba[(row * 320 + 160) * 4];
        for line in (8..240).step_by(8) {
            assert!(tone(line).min(tone(line - 1)) < 210, "line {line}");
            assert!(tone(line + 4) > 235);
        }
    }

    #[test]
    fn a_capture_at_the_configured_rate_loses_no_live_picture() {
        let taken = |fps: i32, arrivals: &[i64]| {
            // SAFETY: The hook reads only `arrivals`.
            unsafe {
                bridge::lmx_macos_test_count_due_pictures(arrivals.as_ptr(), arrivals.len(), fps)
            }
        };
        // The capture delivers a picture up to 3 ms early or late, and the first one late.
        let arrivals = |interval_us: i64, count: i64| -> Vec<i64> {
            (0..count)
                .map(|index| 1_000_000_000 + index * interval_us + 3_000 - (index * 7_919) % 6_001)
                .collect()
        };
        assert!(taken(30, &arrivals(33_333, 300)) >= 299);
        assert!(taken(60, &arrivals(16_667, 600)) >= 597);
        // The adaptive rate is lower than the one of the capture.
        for (fps, expected) in [(10, 100), (20, 200), (5, 50)] {
            let count = taken(fps, &arrivals(33_333, 300)) as i64;
            assert!((count - expected).abs() <= 2, "{fps} fps gave {count}");
        }
        // An idle time saves up no pictures. Two of a later burst are taken, and not all.
        let burst: Vec<i64> = (0..10).map(|index| 10_000_000 + index * 1_000).collect();
        assert_eq!(taken(30, &burst), 2);
    }

    #[test]
    fn a_recording_of_a_still_screen_starts_with_its_picture() {
        let mut stream = NativeCaptureStream::synthetic(&config(MediaCodec::H264), true);
        assert!(stream.start_recording(10_000, None));
        assert!(
            stream
                .pop_recording_video(&CapturePermit::for_test())
                .is_none(),
            "no picture yet"
        );
        stream.stop_recording();

        stream.push_picture(64, 48);
        std::thread::sleep(std::time::Duration::from_millis(20));
        let started_at = crate::backend::unix_time_us();
        assert!(stream.start_recording(10_000, None));
        let first = stream
            .pop_recording_video(&CapturePermit::for_test())
            .unwrap();
        assert!(first.keyframe && !first.still_jpeg.is_empty());
        // The recording begins at its start, and not when the screen last changed.
        assert!(first.captured_unix_us >= started_at - 1_000);

        stream.push_picture(64, 48);
        let second = stream
            .pop_recording_video(&CapturePermit::for_test())
            .unwrap();
        assert!(second.captured_unix_us > first.captured_unix_us);
        assert!(!second.keyframe && second.still_jpeg.is_empty());

        // Another recording starts with the present picture, also when nobody ended this one or took
        // its last picture.
        for stops_first in [true, false] {
            stream.push_picture(64, 48);
            if stops_first {
                stream.stop_recording();
            }
            assert!(stream.start_recording(10_000, None));
            let first = stream
                .pop_recording_video(&CapturePermit::for_test())
                .unwrap();
            assert!(first.keyframe && !first.still_jpeg.is_empty());
            assert!(stream
                .pop_recording_video(&CapturePermit::for_test())
                .is_none());
        }
    }

    #[test]
    fn text_recognition_reads_each_pixel_of_a_retina_display() {
        let size = |pixels_per_point, all_pixels| {
            let (mut width, mut height) = (0, 0);
            // SAFETY: Both out-pointers are writable, and the hook only calculates.
            unsafe {
                bridge::lmx_macos_test_picture_size(
                    1512.0,
                    982.0,
                    pixels_per_point,
                    all_pixels,
                    &raw mut width,
                    &raw mut height,
                );
            }
            (width, height)
        };
        assert_eq!(size(2.0, true), (3024, 1964));
        assert_eq!(size(2.0, false), (1512, 982));
        // 0 stands for a display whose scale macOS does not give.
        for pixels_per_point in [0.0, 1.0] {
            assert_eq!(size(pixels_per_point, true), (1512, 982));
        }
    }

    #[test]
    fn a_transparent_pixel_shows_no_old_memory() {
        let clear = [255, 255, 255, 0].repeat(64 * 64);
        let picture = crate::platform::media::encode_rgba_to_png(&clear, 64, 64).unwrap();
        for old in 1..=20 {
            // The next allocation of this size often gets the memory of this one.
            drop(std::hint::black_box(vec![old; clear.len()]));
            let pixels = Picture::decode(&picture).pixels().unwrap().rgba;
            let is_black = |pixel: &[u8; 4]| pixel[..3] == [0; 3];
            assert!(pixels.as_chunks().0.iter().all(is_black), "{old}");
        }
    }

    #[test]
    fn a_picture_gives_its_pixels_row_by_row() {
        // Three columns and two rows, each pixel with its own color.
        let pixels: Vec<u8> = (0..6)
            .flat_map(|n| [n * 40, 255 - n * 40, 7, 255])
            .collect();
        let png = crate::platform::media::encode_rgba_to_png(&pixels, 3, 2).unwrap();
        let frame = Picture::decode(&png).pixels().unwrap();
        assert_eq!((frame.width, frame.height), (3, 2));
        let drawn = frame.rgba.as_chunks::<4>().0;
        assert_eq!(drawn.len(), 6);
        for (given, drawn) in pixels.as_chunks::<4>().0.iter().zip(drawn) {
            let is_equal = given[..3]
                .iter()
                .zip(drawn)
                .all(|(a, b)| a.abs_diff(*b) < 3);
            assert!(is_equal, "{given:?} {drawn:?}");
        }
    }

    #[test]
    fn the_capture_leaves_out_the_pointer_which_the_viewer_draws() {
        // SAFETY: The hook builds a configuration, and starts no capture.
        assert!(unsafe { bridge::lmx_macos_test_capture_hides_the_pointer() });
    }

    #[test]
    fn a_stopped_stream_leaves_nothing_behind() {
        // SAFETY: Both hooks use streams without an `SCStream`.
        unsafe {
            assert!(bridge::lmx_macos_test_stream_stop_drains_recording_and_clears_owner());
            assert!(bridge::lmx_macos_test_capture_stop_frees_its_queues());
        }
    }

    #[test]
    fn a_transcoder_follows_the_size_of_its_pictures() {
        let mut encoder =
            NativeVtEncoder::new(1280, 720, MediaCodec::H264, 30, 1_500).expect("encoder");
        for (width, height) in [(320, 240), (160, 120)] {
            let frame = encoder
                .transcode_jpeg(&jpeg(width, height), true, None)
                .unwrap();
            assert_eq!(frame.codec, MediaCodec::H264 as i32);
            assert_eq!((frame.encoded_width, frame.encoded_height), (width, height));
            assert!(frame.keyframe && frame.data.starts_with(&frame.codec_config));
        }
    }

    #[test]
    fn a_transcoder_keeps_the_size_of_a_recording_with_black_bars() {
        let mut encoder =
            NativeVtEncoder::new(1280, 720, MediaCodec::H264, 30, 1_500).expect("encoder");
        let white = vec![255; 640 * 240 * 4];
        // SAFETY: `white` has `640 * 240 * 4` bytes.
        let wide = bridge::take_byte_buf(unsafe {
            bridge::lmx_macos_encode_rgba_to_jpeg(white.as_ptr(), 640, 240, 0.85)
        });
        // The limited range has 16 for black and 235 for white. The picture needs the rows 60 to 179.
        for (fit, size, tones) in [
            (None, (640, 240), [235, 235]),
            (Some((320, 240)), (320, 240), [16, 235]),
        ] {
            let frame = encoder.transcode_jpeg(&wide, true, fit).unwrap();
            assert_eq!((frame.encoded_width, frame.encoded_height), size);
            for (row, tone) in [30, 120].into_iter().zip(tones) {
                let [luma, ..] = ycbcr_at(&frame.data, (160, row));
                assert!(luma.abs_diff(tone) < 4, "{fit:?}, row {row}: {luma}");
            }
        }
    }

    #[test]
    fn a_transcoder_opens_its_session_again_after_a_failure() {
        for (width, height) in [(320, 240), (160, 120)] {
            let mut encoder =
                NativeVtEncoder::new(320, 240, MediaCodec::H264, 30, 1_500).expect("encoder");
            // SAFETY: `encoder.ptr` is live.
            unsafe { bridge::lmx_macos_test_vt_encoder_break_session(encoder.ptr) };
            let frame = encoder
                .transcode_jpeg(&jpeg(width, height), false, None)
                .unwrap();
            assert_eq!((frame.encoded_width, frame.keyframe), (width, true));
        }
    }

    #[test]
    fn a_picture_in_two_memory_segments_stays_complete() {
        // Two units with a length in front of each. The second one lies in both segments.
        let first = [0, 0, 0, 2, 0x65, 0x01, 0, 0, 0, 5, 0x41];
        let second = [2, 3, 4, 5];
        // SAFETY: Both slices live during the call, which copies them.
        let picture = bridge::take_byte_buf(unsafe {
            bridge::lmx_macos_test_annexb_of_segments(
                first.as_ptr(),
                first.len(),
                second.as_ptr(),
                second.len(),
            )
        });
        assert_eq!(
            picture,
            [0, 0, 0, 1, 0x65, 0x01, 0, 0, 0, 1, 0x41, 2, 3, 4, 5]
        );
    }

    const fn sound(channels: i32, frames: i32) -> bridge::LmxTestSound {
        bridge::LmxTestSound {
            channels,
            frames,
            is_float: true,
            is_planar: true,
        }
    }

    #[test]
    fn a_sound_buffer_of_any_length_gives_each_packet_of_20_ms() {
        for frames in [240_i32, 480, 512, 960, 1_024, 4_800] {
            let mut stream = ready_stream(&config(MediaCodec::H264));
            let mut packets = Vec::new();
            let buffers = 48_000 / frames;
            for index in 0..buffers {
                let pts_us = i64::from(index) * i64::from(frames) * 1_000_000 / 48_000;
                stream.push_audio(sound(2, frames), 5_000_000 + pts_us);
                packets.extend(std::iter::from_fn(|| {
                    stream.pop_audio(&SoundPermit::for_test())
                }));
            }
            assert_eq!(
                packets.len() as i32,
                buffers * frames / 960,
                "{frames} frames in a buffer"
            );
            for (index, packet) in packets.iter().enumerate() {
                assert_ne!(packet.opus_data, Vec::<u8>::new());
                assert_eq!((packet.sample_rate, packet.channels), (48_000, 2));
                let expected = 5_000_000 + index as i64 * 20_000;
                assert!((packet.pts_us - expected).abs() <= 1, "{}", packet.pts_us);
            }
        }
    }

    #[test]
    fn each_sound_format_gives_the_same_stereo_samples() {
        let pcm = |sound| -> Vec<f32> {
            // SAFETY: The hook reads only a buffer that it builds from `sound`.
            let bytes = bridge::take_byte_buf(unsafe { bridge::lmx_macos_test_stereo_pcm(sound) });
            let samples = bytes.as_chunks::<4>().0;
            samples.iter().map(|b| f32::from_ne_bytes(*b)).collect()
        };
        let stereo: Vec<f32> = (0..100)
            .flat_map(|frame| {
                let left = f32::from((frame % 64 + 1) as i16 * 256) / 32_768.0;
                [left, -left]
            })
            .collect();
        for is_float in [true, false] {
            for is_planar in [true, false] {
                let format = |channels| bridge::LmxTestSound {
                    is_float,
                    is_planar,
                    ..sound(channels, 100)
                };
                assert_eq!(
                    pcm(format(2)),
                    stereo,
                    "float {is_float} planar {is_planar}"
                );
                let mono = pcm(format(1));
                assert!(mono
                    .as_chunks::<2>()
                    .0
                    .iter()
                    .all(|[left, right]| left.to_bits() == right.to_bits()));
                assert_eq!(mono[4], stereo[4]);
            }
        }
    }

    #[test]
    fn a_timestamp_after_a_long_uptime_does_not_overflow() {
        // 200 days in nanoseconds: the product with 1,000,000 is larger than an i64.
        let ns_200_days: i64 = 200_i64 * 86_400 * 1_000_000_000;
        // SAFETY: Pure CoreMedia arithmetic call.
        let us = unsafe { bridge::lmx_macos_cmtime_to_us(ns_200_days, 1_000_000_000) };
        assert_eq!(us, 200_i64 * 86_400 * 1_000_000);
    }

    /// A recording in the directory for temporary files, which `Drop` removes.
    struct TempRecording(std::path::PathBuf);

    impl TempRecording {
        fn new(name: &str) -> Self {
            let name = format!("leapmux-{name}-{}.mp4", std::process::id());
            Self(std::env::temp_dir().join(name))
        }

        /// Writes a frame each 100 ms.
        fn synthetic(name: &str, frames: i32) -> Self {
            let recording = Self::new(name);
            let path = bridge::to_cstring_lossy(&recording.path());
            // SAFETY: Writes a synthetic 160x120 MP4 into the directory for temporary files.
            assert!(unsafe {
                bridge::lmx_macos_write_synthetic_mp4(path.as_ptr(), 160, 120, frames, 10)
            });
            recording
        }

        fn path(&self) -> String {
            self.0.to_string_lossy().into_owned()
        }

        fn page(&self, start_ms: i64, max_frames: i32) -> Option<Vec<i64>> {
            let frames =
                decode_mp4_recording_frames(&self.path(), start_ms, max_frames, 10, in_time())?;
            assert!(frames
                .iter()
                .all(|frame| frame.image.starts_with(&[0xFF, 0xD8])));
            Some(frames.iter().map(|frame| frame.offset_ms).collect())
        }
    }

    impl Drop for TempRecording {
        fn drop(&mut self) {
            let _ = std::fs::remove_file(&self.0);
        }
    }

    #[test]
    fn a_recording_is_decoded_page_by_page_to_its_end() {
        let recording = TempRecording::synthetic("pages", 10);
        assert_eq!(recording.page(0, 4), Some(vec![0, 100, 200, 300]));
        assert_eq!(recording.page(700, 30), Some(vec![700, 800, 900]));
        // The frame that is on the screen at the start belongs to the previous page.
        assert_eq!(recording.page(701, 2), Some(vec![800, 900]));
        // A start after the last frame is the end, and no error.
        assert_eq!(recording.page(950, 4), Some(Vec::new()));

        let exact = decode_mp4_recording_frames(&recording.path(), 300, 1, 0, in_time()).unwrap();
        assert_eq!((exact.len(), exact[0].offset_ms), (1, 300));
        // A healthy recording has no picture at its end, and only a damaged one is an error.
        for (wanted, shown) in [(950, Some(900)), (1_001, None), (5_000, None)] {
            let frames =
                decode_mp4_recording_frames(&recording.path(), wanted, 1, 0, in_time()).unwrap();
            assert_eq!(
                frames.first().map(|frame| frame.offset_ms),
                shown,
                "{wanted}"
            );
        }
        let missing = TempRecording::new("missing").path();
        assert!(decode_mp4_recording_frames(&missing, 5_000, 1, 0, in_time()).is_none());
        assert!(TempRecording::new("missing").page(0, 4).is_none());
    }

    #[test]
    fn a_file_of_the_worker_recorder_is_decoded_also_in_a_static_interval() {
        // `mediarecord.Recorder` of the Worker wrote this file from six H.264 pictures. The screen
        // did not change between 200 and 1500 ms.
        let recording = TempRecording::new("go-recorder");
        std::fs::write(&recording.0, include_bytes!("testdata/go-recorder.mp4")).unwrap();
        assert_eq!(
            recording.page(0, 30),
            Some(vec![0, 100, 200, 1_500, 1_600, 1_700])
        );
        assert_eq!(recording.page(800, 1), Some(vec![1_500]));
        for (wanted, shown) in [(200, 200), (800, 200), (1_500, 1_500)] {
            let frames =
                decode_mp4_recording_frames(&recording.path(), wanted, 1, 0, in_time()).unwrap();
            assert_eq!(frames[0].offset_ms, shown);
        }
    }

    #[test]
    fn a_damaged_recording_is_not_reported_as_complete() {
        let recording = TempRecording::synthetic("damaged", 60);
        let mut bytes = std::fs::read(&recording.0).unwrap();
        let start = bytes.windows(4).position(|name| name == b"mdat").unwrap() + 4;
        let end = bytes.windows(4).rposition(|name| name == b"moov").unwrap() - 4;
        bytes[usize::midpoint(start, end)..end].fill(0);
        std::fs::write(&recording.0, bytes).unwrap();

        let mut offsets = Vec::new();
        let mut next = 0;
        while let Some(page) = recording.page(next, 30) {
            // An empty page would say that the recording ends here.
            let last = page.last().expect("the damaged part is not the end");
            next = last + 1;
            offsets.extend(page);
        }
        assert!((10..50).contains(&offsets.len()), "{offsets:?}");
        // A picture of the damaged part is missing, and it is not after the end.
        assert!(decode_mp4_recording_frames(&recording.path(), 5_900, 1, 0, in_time()).is_none());
    }
}
