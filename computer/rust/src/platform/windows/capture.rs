//! Windows capture, hardware encoding/decoding, and WASAPI loopback Opus audio subsystem:
//! - `DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2` declared before any Win32/DXGI/UIA call
//! - Multi-monitor enumeration (`EnumDisplayMonitors` + `GetMonitorInfoW` + `GetDpiForMonitor`)
//!   preserving negative virtual-desktop origins and per-monitor scale factors
//! - Real `DXGI Desktop Duplication` (`D3D11CreateDevice` + `IDXGIOutput1::DuplicateOutput` +
//!   `AcquireNextFrame` + `GetFrameDirtyRects` + `DXGI_OUTDUPL_POINTER_SHAPE_INFO`)
//! - `Windows.Graphics.Capture` (`IGraphicsCaptureItemInterop::CreateForMonitor` +
//!   `Direct3D11CaptureFramePool` + `GraphicsCaptureSession` with a `Closed` handler). The
//!   capture uses it only when Desktop Duplication does not start for a reason other than another
//!   desktop or a new layout. The capture never uses GDI `BitBlt`.
//! - `IMFDXGIDeviceManager` + GPU `ID3D11VideoProcessor` BGRA->NV12 surface path
//!   (`MFCreateDXGISurfaceBuffer`)
//! - Asynchronous and synchronous Media Foundation encoders (`MF_TRANSFORM_ASYNC_UNLOCK`,
//!   `IMFMediaEventGenerator`, `METransformNeedInput`, `METransformHaveOutput`,
//!   `METransformDrainComplete`, `MF_E_NOTACCEPTING` backpressure, `MF_E_TRANSFORM_STREAM_CHANGE`
//!   re-negotiation, `ICodecAPI` low-latency/zero-B-frame/force-IDR configuration)
//! - Real Media Foundation `IMFSourceReader` exact/paced fMP4 frame decoder
//! - Real WASAPI loopback capture (`IMMDeviceEnumerator` + `IAudioClient` + `IAudioCaptureClient`)
//!   honoring `WAVEFORMATEX`/`WAVEFORMATEXTENSIBLE` format & `nBlockAlign`, `AUDCLNT_BUFFERFLAGS_SILENT` /
//!   `DATA_DISCONTINUITY` / `TIMESTAMP_ERROR`, channel remixing + resampling to 48 kHz stereo,
//!   exact 20 ms (960-sample) RFC 6716 Opus encoding via `rusty_opus`, and immediate flush on privacy transitions

use std::collections::VecDeque;

#[cfg(target_os = "windows")]
use super::diagnostics;
#[cfg(target_os = "windows")]
use super::frames::{EncoderInputs, TexturePool};
#[cfg(target_os = "windows")]
use crate::platform::media::encode_rgba_to_jpeg;
use crate::platform::media::{bt709_chroma, bt709_luma, without_reordering};
#[cfg(target_os = "windows")]
use crate::platform::recording::DecodePacing;
#[cfg(target_os = "windows")]
use crate::platform::recording::DECODING_TOO_SLOW;
#[cfg(target_os = "windows")]
use crate::session::CapturePermit;
use crate::session::SoundPermit;

#[cfg(target_os = "windows")]
use std::rc::Rc;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
#[cfg(target_os = "windows")]
use std::sync::PoisonError;
use std::sync::{Arc, Mutex};

#[cfg(target_os = "windows")]
use crate::proto::leapmux::v1::MediaVideoFrame;
use crate::proto::leapmux::v1::{
    AudioCodec, ComputerDisplay, ComputerRect, MediaAudioPacket, MediaCodec, MediaCursorUpdate,
    MediaStreamConfig,
};

/// `WAVE_FORMAT_PCM` tag (`0x0001`).
pub const WAVE_FORMAT_PCM_TAG: u16 = 0x0001;
/// `WAVE_FORMAT_IEEE_FLOAT` tag (`0x0003`).
pub const WAVE_FORMAT_IEEE_FLOAT_TAG: u16 = 0x0003;
/// `WAVE_FORMAT_EXTENSIBLE` tag (`0xFFFE`).
pub const WAVE_FORMAT_EXTENSIBLE_TAG: u16 = 0xFFFE;

/// `KSDATAFORMAT_SUBTYPE_PCM` GUID (`00000001-0000-0010-8000-00aa00389b71`).
pub const SUBFORMAT_PCM_GUID: [u8; 16] = [
    0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x10, 0x00, 0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71,
];
/// `KSDATAFORMAT_SUBTYPE_IEEE_FLOAT` GUID (`00000003-0000-0010-8000-00aa00389b71`).
pub const SUBFORMAT_IEEE_FLOAT_GUID: [u8; 16] = [
    0x03, 0x00, 0x00, 0x00, 0x00, 0x00, 0x10, 0x00, 0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71,
];

/// `AUDCLNT_BUFFERFLAGS_DATA_DISCONTINUITY` (`0x1`).
pub const WASAPI_FLAG_DATA_DISCONTINUITY: u32 = 0x1;
/// `AUDCLNT_BUFFERFLAGS_SILENT` (`0x2`).
pub const WASAPI_FLAG_SILENT: u32 = 0x2;
/// `AUDCLNT_BUFFERFLAGS_TIMESTAMP_ERROR` (`0x4`).
pub const WASAPI_FLAG_TIMESTAMP_ERROR: u32 = 0x4;

/// Target Opus encoding parameters (RFC 6716: 48 kHz stereo, 20 ms = 960 samples/channel).
pub const OPUS_SAMPLE_RATE: u32 = 48_000;
pub const OPUS_CHANNELS: u32 = 2;
pub const OPUS_FRAME_SAMPLES: usize = 960;
pub const OPUS_FRAME_DURATION_US: u32 = 20_000;
const OPUS_DEFAULT_BITRATE_BPS: i32 = 96_000;

/// Virtual desktop bounding box spanning all active Windows monitors (may have negative origin).
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct VirtualDesktopBounds {
    pub origin_x: i32,
    pub origin_y: i32,
    pub width: i32,
    pub height: i32,
}

impl VirtualDesktopBounds {
    /// Computes the union bounding box across `displays` (handling negative multi-monitor origins).
    #[must_use]
    pub fn from_displays(displays: &[ComputerDisplay]) -> Self {
        if displays.is_empty() {
            return Self {
                origin_x: 0,
                origin_y: 0,
                width: 1920,
                height: 1080,
            };
        }
        let mut min_x = i32::MAX;
        let mut min_y = i32::MAX;
        let mut max_x = i32::MIN;
        let mut max_y = i32::MIN;
        for d in displays {
            min_x = min_x.min(d.origin_x);
            min_y = min_y.min(d.origin_y);
            max_x = max_x.max(d.origin_x + d.physical_width.max(1));
            max_y = max_y.max(d.origin_y + d.physical_height.max(1));
        }
        Self {
            origin_x: min_x,
            origin_y: min_y,
            width: (max_x - min_x).max(1),
            height: (max_y - min_y).max(1),
        }
    }
}

/// Declares `DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2` before any Win32/DXGI/UIA call.
pub fn init_per_monitor_dpi_v2() {
    #[cfg(target_os = "windows")]
    {
        use windows_sys::Win32::UI::HiDpi::{
            SetProcessDpiAwarenessContext, DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2,
        };
        // SAFETY: Process-wide DPI awareness declaration; safe to call once before window/DXGI init.
        let _ =
            unsafe { SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2) };
    }
}

/// Parsed WASAPI sample encoding from `WAVEFORMATEX` / `WAVEFORMATEXTENSIBLE`.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum WasapiSampleFormat {
    PcmInt16,
    PcmInt24Packed,
    PcmInt32,
    IeeeFloat32,
}

/// Validated WASAPI endpoint mix format preserving exact `nBlockAlign` and `wValidBitsPerSample`.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct WasapiMixFormat {
    pub sample_rate: u32,
    pub channels: u16,
    pub bits_per_sample: u16,
    pub valid_bits_per_sample: u16,
    pub block_align: u16,
    pub sample_format: WasapiSampleFormat,
}

impl WasapiMixFormat {
    /// Parses and validates a WASAPI `WAVEFORMATEX` / `WAVEFORMATEXTENSIBLE` descriptor.
    ///
    /// # Errors
    /// Returns an error if the format tag, subformat GUID, sample rate, channel count,
    /// bit depth, or `nBlockAlign` is unsupported or inconsistent.
    pub fn from_raw_fields(
        format_tag: u16,
        channels: u16,
        sample_rate: u32,
        block_align: u16,
        bits_per_sample: u16,
        valid_bits_per_sample: u16,
        subformat_guid: Option<[u8; 16]>,
    ) -> Result<Self, String> {
        if channels == 0 || channels > 16 {
            return Err(format!("unsupported WASAPI channel count: {channels}"));
        }
        if !(8_000..=384_000).contains(&sample_rate) {
            return Err(format!("unsupported WASAPI sample rate: {sample_rate}"));
        }
        if bits_per_sample == 0 || bits_per_sample % 8 != 0 {
            return Err(format!(
                "unsupported WASAPI bits_per_sample: {bits_per_sample}"
            ));
        }
        let bytes_per_sample = bits_per_sample / 8;
        let min_block_align = channels
            .checked_mul(bytes_per_sample)
            .ok_or_else(|| "WASAPI block_align overflow".to_string())?;
        if block_align < min_block_align {
            return Err(format!(
                "WASAPI nBlockAlign ({block_align}) smaller than channels * bytes_per_sample ({min_block_align})"
            ));
        }
        let effective_valid_bits = if valid_bits_per_sample == 0 {
            bits_per_sample
        } else if valid_bits_per_sample > bits_per_sample {
            return Err(format!(
                "WASAPI valid_bits_per_sample ({valid_bits_per_sample}) exceeds container ({bits_per_sample})"
            ));
        } else {
            valid_bits_per_sample
        };

        let is_float = match format_tag {
            WAVE_FORMAT_IEEE_FLOAT_TAG => true,
            WAVE_FORMAT_PCM_TAG => false,
            WAVE_FORMAT_EXTENSIBLE_TAG => match subformat_guid {
                Some(g) if g == SUBFORMAT_IEEE_FLOAT_GUID => true,
                Some(g) if g == SUBFORMAT_PCM_GUID => false,
                Some(other) => {
                    return Err(format!(
                        "unsupported WAVEFORMATEXTENSIBLE subformat GUID: {other:02x?}"
                    ));
                }
                None => {
                    return Err(
                        "WAVEFORMATEXTENSIBLE requires a 16-byte SubFormat GUID".to_string()
                    );
                }
            },
            other => {
                return Err(format!(
                    "unsupported WAVEFORMATEX wFormatTag: 0x{other:04x}"
                ))
            }
        };

        let sample_format = if is_float {
            if bits_per_sample != 32 {
                return Err(format!(
                    "unsupported IEEE float bit depth: {bits_per_sample}"
                ));
            }
            WasapiSampleFormat::IeeeFloat32
        } else {
            match bits_per_sample {
                16 => WasapiSampleFormat::PcmInt16,
                24 => WasapiSampleFormat::PcmInt24Packed,
                32 => WasapiSampleFormat::PcmInt32,
                other => return Err(format!("unsupported PCM bit depth: {other}")),
            }
        };

        Ok(Self {
            sample_rate,
            channels,
            bits_per_sample,
            valid_bits_per_sample: effective_valid_bits,
            block_align,
            sample_format,
        })
    }

    /// Computes exact byte count for `num_frames` using `self.block_align`.
    ///
    /// # Errors
    /// Returns an error on arithmetic overflow.
    pub fn bytes_for_frames(&self, num_frames: u32) -> Result<usize, String> {
        (num_frames as usize)
            .checked_mul(usize::from(self.block_align))
            .ok_or_else(|| "WASAPI buffer byte length overflow".to_string())
    }

    /// Parses a live Win32 `*const WAVEFORMATEX` (inspecting `WAVEFORMATEXTENSIBLE` when `cbSize >= 22`).
    ///
    /// # Safety
    /// `ptr` must point to a valid `WAVEFORMATEX` (and `WAVEFORMATEXTENSIBLE` when
    /// `wFormatTag == WAVE_FORMAT_EXTENSIBLE && cbSize >= 22`).
    ///
    /// # Errors
    /// Returns an error if `ptr` is null or the format is unsupported.
    #[cfg(target_os = "windows")]
    pub unsafe fn from_waveformat_ptr(
        ptr: *const windows::Win32::Media::Audio::WAVEFORMATEX,
    ) -> Result<Self, String> {
        use windows::Win32::Media::Audio::WAVEFORMATEXTENSIBLE;

        if ptr.is_null() {
            return Err("WASAPI GetMixFormat returned null WAVEFORMATEX".into());
        }
        // SAFETY: Caller guarantees `ptr` points to a readable `WAVEFORMATEX` (may be unaligned).
        let base = unsafe { std::ptr::read_unaligned(ptr) };
        let (valid_bits, subformat) = if base.wFormatTag == WAVE_FORMAT_EXTENSIBLE_TAG
            && usize::from(base.cbSize)
                >= std::mem::size_of::<WAVEFORMATEXTENSIBLE>()
                    - std::mem::size_of::<windows::Win32::Media::Audio::WAVEFORMATEX>()
        {
            // SAFETY: `wFormatTag == WAVE_FORMAT_EXTENSIBLE` and `cbSize` covers `WAVEFORMATEXTENSIBLE`.
            let ext = unsafe { std::ptr::read_unaligned(ptr.cast::<WAVEFORMATEXTENSIBLE>()) };
            // SAFETY: `wValidBitsPerSample` is the active union member for PCM/IEEE_FLOAT subformats.
            let vb = unsafe { ext.Samples.wValidBitsPerSample };
            let guid = ext.SubFormat;
            let mut bytes = [0_u8; 16];
            bytes[0..4].copy_from_slice(&guid.data1.to_le_bytes());
            bytes[4..6].copy_from_slice(&guid.data2.to_le_bytes());
            bytes[6..8].copy_from_slice(&guid.data3.to_le_bytes());
            bytes[8..16].copy_from_slice(&guid.data4);
            (vb, Some(bytes))
        } else {
            (base.wBitsPerSample, None)
        };

        Self::from_raw_fields(
            base.wFormatTag,
            base.nChannels,
            base.nSamplesPerSec,
            base.nBlockAlign,
            base.wBitsPerSample,
            valid_bits,
            subformat,
        )
    }

    fn decode_sample_f32(&self, frame: &[u8], ch_idx: usize) -> f32 {
        match self.sample_format {
            WasapiSampleFormat::PcmInt16 => {
                let off = ch_idx * 2;
                let v = i16::from_le_bytes([frame[off], frame[off + 1]]);
                f32::from(v) / 32_768.0
            }
            WasapiSampleFormat::PcmInt24Packed => {
                let off = ch_idx * 3;
                let raw = (i32::from(frame[off]) << 8)
                    | (i32::from(frame[off + 1]) << 16)
                    | (i32::from(frame[off + 2]) << 24);
                (f64::from(raw) / 2_147_483_648.0) as f32
            }
            WasapiSampleFormat::PcmInt32 => {
                let off = ch_idx * 4;
                let v = i32::from_le_bytes([
                    frame[off],
                    frame[off + 1],
                    frame[off + 2],
                    frame[off + 3],
                ]);
                // Both 24-in-32 MSB-aligned and full 32-bit PCM map cleanly to [-1, 1].
                let mask_shift = 32_u16.saturating_sub(self.valid_bits_per_sample);
                let masked = if mask_shift > 0 && mask_shift < 32 {
                    (v >> mask_shift) << mask_shift
                } else {
                    v
                };
                (f64::from(masked) / 2_147_483_648.0) as f32
            }
            WasapiSampleFormat::IeeeFloat32 => {
                let off = ch_idx * 4;
                let v = f32::from_le_bytes([
                    frame[off],
                    frame[off + 1],
                    frame[off + 2],
                    frame[off + 3],
                ]);
                if v.is_finite() {
                    v.clamp(-1.0, 1.0)
                } else {
                    0.0
                }
            }
        }
    }

    fn decode_frame_stereo(&self, frame: &[u8]) -> (f32, f32) {
        let ch = usize::from(self.channels);
        match ch {
            1 => {
                let m = self.decode_sample_f32(frame, 0);
                (m, m)
            }
            2 => (
                self.decode_sample_f32(frame, 0),
                self.decode_sample_f32(frame, 1),
            ),
            _ => {
                let mut left = self.decode_sample_f32(frame, 0);
                let mut right = self.decode_sample_f32(frame, 1);
                if ch >= 3 {
                    // Center channel folded equally into L/R (-3 dB).
                    let c = self.decode_sample_f32(frame, 2) * 0.707_106_77;
                    left += c;
                    right += c;
                }
                // Skip LFE (index 3 in 5.1/7.1) and fold surround pairs.
                let mut idx = 4;
                while idx + 1 < ch {
                    left += self.decode_sample_f32(frame, idx) * 0.5;
                    right += self.decode_sample_f32(frame, idx + 1) * 0.5;
                    idx += 2;
                }
                (left.clamp(-1.0, 1.0), right.clamp(-1.0, 1.0))
            }
        }
    }
}

/// Cross-platform WASAPI PCM -> 48 kHz stereo -> RFC 6716 Opus 20 ms frame encoder pipeline.
/// Honors `WAVEFORMATEX`/`WAVEFORMATEXTENSIBLE` block alignment, `SILENT`/`DATA_DISCONTINUITY`/
/// `TIMESTAMP_ERROR` flags, resampling, exact 960-sample frame cadence, and privacy-transition flushes.
pub struct WindowsAudioPipeline {
    format: WasapiMixFormat,
    encoder: rusty_opus::OpusEncoder,
    pending_stereo: VecDeque<f32>,
    resample_prev: Option<(f32, f32)>,
    resample_pos: f64,
    next_pts_us: Option<i64>,
    last_emitted_pts_us: i64,
    seq: u64,
}

impl WindowsAudioPipeline {
    /// Creates a real RFC 6716 Opus encoder pipeline for `format`.
    ///
    /// # Errors
    /// Returns an error if Opus encoder initialization fails.
    pub fn new(format: WasapiMixFormat) -> Result<Self, String> {
        let encoder = Self::create_encoder()?;
        Ok(Self {
            format,
            encoder,
            pending_stereo: VecDeque::with_capacity(OPUS_FRAME_SAMPLES * 4),
            resample_prev: None,
            resample_pos: 0.0,
            next_pts_us: None,
            last_emitted_pts_us: 0,
            seq: 0,
        })
    }

    /// Creates the pipeline for a device that replaces the one of `previous`. The sequence and
    /// the time of the packets continue, because the viewer drops a packet from the past.
    ///
    /// # Errors
    /// Returns an error if Opus encoder initialization fails.
    pub fn after(previous: Option<&Self>, format: WasapiMixFormat) -> Result<Self, String> {
        let mut pipeline = Self::new(format)?;
        if let Some(previous) = previous {
            pipeline.seq = previous.seq;
            pipeline.last_emitted_pts_us = previous.last_emitted_pts_us;
        }
        Ok(pipeline)
    }

    fn create_encoder() -> Result<rusty_opus::OpusEncoder, String> {
        let mut encoder = rusty_opus::OpusEncoder::new(
            OPUS_SAMPLE_RATE as i32,
            OPUS_CHANNELS as usize,
            rusty_opus::Application::Audio,
        )
        .map_err(|e| format!("OpusEncoder::new failed: {e}"))?;
        encoder.bitrate_bps = OPUS_DEFAULT_BITRATE_BPS;
        Ok(encoder)
    }

    /// Returns the number of buffered 48 kHz stereo frames waiting for the next 20 ms boundary.
    #[cfg(test)]
    #[must_use]
    pub fn pending_stereo_frames(&self) -> usize {
        self.pending_stereo.len() / 2
    }

    /// Immediately clears buffered audio samples, resets resampler phase, and resets Opus encoder
    /// predictor state on privacy transitions (`PrivateEntry`, disable, or teardown).
    pub fn flush_for_privacy(&mut self) {
        self.pending_stereo.clear();
        self.resample_prev = None;
        self.resample_pos = 0.0;
        self.next_pts_us = None;
        if let Ok(fresh) = Self::create_encoder() {
            self.encoder = fresh;
        }
    }

    /// Processes one WASAPI capture packet and returns zero or more encoded 20 ms Opus `MediaAudioPacket`s.
    ///
    /// # Errors
    /// Returns an error if `raw_bytes` is shorter than `num_frames * block_align` when non-silent,
    /// or if Opus encoding fails.
    pub fn push_wasapi_buffer(
        &mut self,
        raw_bytes: Option<&[u8]>,
        num_frames: u32,
        flags: u32,
        capture_pts_us: i64,
    ) -> Result<Vec<MediaAudioPacket>, String> {
        if num_frames == 0 {
            return Ok(Vec::new());
        }

        let discontinuity = (flags & WASAPI_FLAG_DATA_DISCONTINUITY) != 0;
        let timestamp_err = (flags & WASAPI_FLAG_TIMESTAMP_ERROR) != 0;
        let silent = (flags & WASAPI_FLAG_SILENT) != 0;

        if discontinuity || timestamp_err {
            // Reset resampler phase, discard stale partial tail, and reset Opus predictor state
            // so no pre-discontinuity audio smears across the gap while keeping PTS monotonic.
            self.pending_stereo.clear();
            self.resample_prev = None;
            self.resample_pos = 0.0;
            self.next_pts_us = None;
            self.encoder = Self::create_encoder()?;
        }

        let mut src_stereo: Vec<(f32, f32)> = Vec::with_capacity(num_frames as usize);
        if silent {
            // Honor AUDCLNT_BUFFERFLAGS_SILENT strictly: never touch raw_bytes!
            src_stereo.resize(num_frames as usize, (0.0, 0.0));
        } else {
            let required_bytes = self.format.bytes_for_frames(num_frames)?;
            let buf = raw_bytes.ok_or_else(|| {
                "WASAPI buffer pointer was null for non-silent capture packet".to_string()
            })?;
            if buf.len() < required_bytes {
                return Err(format!(
                    "WASAPI buffer length ({}) smaller than required {} frames * block_align {} ({})",
                    buf.len(),
                    num_frames,
                    self.format.block_align,
                    required_bytes
                ));
            }
            let stride = usize::from(self.format.block_align);
            for frame_idx in 0..(num_frames as usize) {
                let start = frame_idx * stride;
                let frame = &buf[start..start + stride];
                src_stereo.push(self.format.decode_frame_stereo(frame));
            }
        }

        // Convert to 48 kHz stereo (exact pass-through at 48 kHz; linear resampling otherwise).
        if self.format.sample_rate == OPUS_SAMPLE_RATE {
            for (l, r) in src_stereo {
                self.pending_stereo.push_back(l);
                self.pending_stereo.push_back(r);
            }
        } else {
            let ratio = f64::from(self.format.sample_rate) / f64::from(OPUS_SAMPLE_RATE);
            let mut work = Vec::with_capacity(src_stereo.len() + 1);
            if let Some(prev) = self.resample_prev {
                work.push(prev);
            } else if let Some(&first) = src_stereo.first() {
                work.push(first);
            }
            work.extend_from_slice(&src_stereo);
            if work.len() >= 2 {
                let work_steps = u32::try_from(work.len() - 1).unwrap_or(u32::MAX);
                let max_pos = f64::from(work_steps);
                while self.resample_pos < max_pos {
                    let i0 = (self.resample_pos.floor() as usize).min(work.len() - 2);
                    let i0_u32 = u32::try_from(i0).unwrap_or(u32::MAX);
                    let frac = (self.resample_pos - f64::from(i0_u32)) as f32;
                    let (l0, r0) = work[i0];
                    let (l1, r1) = work[i0 + 1];
                    self.pending_stereo.push_back(l0 + (l1 - l0) * frac);
                    self.pending_stereo.push_back(r0 + (r1 - r0) * frac);
                    self.resample_pos += ratio;
                }
                self.resample_pos -= max_pos;
                self.resample_prev = work.last().copied();
            }
        }

        if self.next_pts_us.is_none() {
            let anchor = capture_pts_us.max(self.last_emitted_pts_us);
            self.next_pts_us = Some(anchor);
        }

        let frame_floats = OPUS_FRAME_SAMPLES * (OPUS_CHANNELS as usize);
        let mut packets = Vec::new();
        let mut pcm_frame = vec![0.0_f32; frame_floats];
        let mut opus_buf = [0_u8; 1500];

        while self.pending_stereo.len() >= frame_floats {
            for slot in &mut pcm_frame {
                *slot = self.pending_stereo.pop_front().unwrap_or(0.0);
            }
            let encoded_len = self
                .encoder
                .encode(&pcm_frame, OPUS_FRAME_SAMPLES, &mut opus_buf)
                .map_err(|e| format!("OpusEncoder::encode failed: {e}"))?;
            self.seq += 1;
            let pts_us = self.next_pts_us.unwrap_or(capture_pts_us);
            self.last_emitted_pts_us = pts_us + i64::from(OPUS_FRAME_DURATION_US);
            self.next_pts_us = Some(self.last_emitted_pts_us);
            packets.push(MediaAudioPacket {
                seq: self.seq,
                pts_us,
                codec: AudioCodec::Opus as i32,
                sample_rate: OPUS_SAMPLE_RATE,
                channels: OPUS_CHANNELS,
                duration_us: OPUS_FRAME_DURATION_US,
                data: opus_buf[..encoded_len].to_vec(),
                session_generation: 0,
            });
        }

        Ok(packets)
    }
}

/// Returns the delay before the next attempt to open the audio device. The first delay is
/// 250 ms, each further one is twice as long, and the longest one is 4 seconds.
#[must_use]
pub fn audio_retry_delay(failures: u32) -> std::time::Duration {
    std::time::Duration::from_millis(250 << failures.min(4))
}

/// Why a capture source gives no more pictures.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum CaptureLoss {
    /// The session must pause until the user hands control back. The text is a message for the
    /// user.
    Pause(String),
    /// Windows took the desktop away from the source, such as for its separate desktop. The same
    /// capture API works again when the desktop is back. The text is a technical reason.
    Desktop(String),
    /// The source or its GPU device failed, and a new source can work. The text is a technical
    /// reason.
    Device(String),
}

/// The message for a display that is gone, or that has another size or rotation.
pub const DISPLAY_CHANGED_MESSAGE: &str =
    "The display changed, so LeapMux paused. Hand control back to continue on the present display";

/// The error codes of `dxgi.h` and `winerror.h` that the capture distinguishes.
const DXGI_ERROR_ACCESS_LOST: i32 = 0x887A_0026_u32 as i32;
const DXGI_ERROR_WAIT_TIMEOUT: i32 = 0x887A_0027_u32 as i32;
const DXGI_ERROR_SESSION_DISCONNECTED: i32 = 0x887A_0028_u32 as i32;
const E_ACCESSDENIED: i32 = 0x8007_0005_u32 as i32;

/// Classifies an error of Desktop Duplication. `None` means that the desktop did not change.
///
/// Each code that is not known here is a failure of the device. As a timeout, it would look
/// like a still desktop, and the viewer would keep an old picture without a message.
#[must_use]
pub fn capture_loss(code: i32, detail: &str) -> Option<CaptureLoss> {
    match code {
        DXGI_ERROR_WAIT_TIMEOUT => None,
        // Windows shows another desktop, such as the one of the lock screen, or it changed the mode
        // of the display.
        DXGI_ERROR_ACCESS_LOST | DXGI_ERROR_SESSION_DISCONNECTED | E_ACCESSDENIED => {
            Some(CaptureLoss::Desktop(detail.into()))
        }
        _ => Some(CaptureLoss::Device(detail.into())),
    }
}

/// Decides whether `Windows.Graphics.Capture` may replace a Desktop Duplication that did not
/// start, and returns the reason of that failure.
///
/// # Errors
/// Returns a loss that says nothing about Desktop Duplication. It works again after the separate
/// desktop, and it gives the pointer apart from the picture.
pub fn permit_wgc_fallback(duplication: CaptureLoss) -> Result<String, CaptureLoss> {
    match duplication {
        CaptureLoss::Device(reason) => Ok(reason),
        CaptureLoss::Pause(_) | CaptureLoss::Desktop(_) => Err(duplication),
    }
}

/// Media Foundation event variants polled from `IMFMediaEventGenerator` on async HW MFTs.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum MftEvent {
    NeedInput,
    HaveOutput,
    DrainComplete,
    /// The MFT failed, and gives no further event. The value is the error code.
    Failed(i32),
    Other(i32),
}

/// Control messages sent to an `IMFTransform`.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum MftControlMessage {
    Drain,
    NotifyEndOfStream,
    NotifyEndStreaming,
}

/// Outcome of `IMFTransform::ProcessOutput`.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum MftOutputOutcome<O> {
    Sample(O),
    NeedMoreInput,
    StreamChange,
}

/// Errors of `MftOps::process_input`.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum MftInputError<I> {
    /// The MFT did not take the input, so the driver gets it back.
    NotAccepting(I),
    Fatal(String),
}

/// Abstraction over a synchronous or asynchronous Media Foundation `IMFTransform`, allowing full
/// deterministic testing of async event pacing, `MF_E_NOTACCEPTING` backpressure,
/// `MF_E_TRANSFORM_STREAM_CHANGE` re-negotiation, and `MFT_MESSAGE_COMMAND_DRAIN` teardown.
pub trait MftOps {
    type Input;
    type Output;

    fn is_async(&self) -> bool;

    /// Polls the next pending MFT event without blocking.
    ///
    /// # Errors
    /// Returns an error if polling fails fatally.
    fn poll_event(&mut self) -> Result<Option<MftEvent>, String>;

    /// Submits one input sample to the MFT.
    ///
    /// # Errors
    /// Returns `MftInputError::NotAccepting` with the input on backpressure, or
    /// `MftInputError::Fatal` on fatal errors.
    fn process_input(&mut self, input: Self::Input) -> Result<(), MftInputError<Self::Input>>;

    /// Reads one output sample or signals `NeedMoreInput`/`StreamChange`. An asynchronous MFT
    /// permits one call for each `HaveOutput` event.
    ///
    /// # Errors
    /// Returns an error if `ProcessOutput` fails.
    fn process_output(&mut self) -> Result<MftOutputOutcome<Self::Output>, String>;

    /// Re-negotiates the output media type after `MF_E_TRANSFORM_STREAM_CHANGE`.
    ///
    /// # Errors
    /// Returns an error if output media type selection fails.
    fn renegotiate_output_type(&mut self) -> Result<(), String>;

    /// Sends a Media Foundation control message (`Drain`, `NotifyEndOfStream`, `NotifyEndStreaming`).
    ///
    /// # Errors
    /// Returns an error if the MFT rejects the message.
    fn send_message(&mut self, msg: MftControlMessage) -> Result<(), String>;

    /// Requests an immediate IDR keyframe for the next submitted input.
    ///
    /// # Errors
    /// Returns an error if keyframe configuration fails.
    fn force_keyframe(&mut self) -> Result<(), String>;
}

/// Stateful driver for both asynchronous and synchronous Media Foundation hardware MFTs.
pub struct MfMftDriver<T: MftOps> {
    ops: T,
    need_input_credits: usize,
    have_output_credits: usize,
    /// The input that the MFT did not take yet, and whether it must become a keyframe. A newer
    /// input replaces it, because a raw picture is worth nothing after the next one.
    waiting_input: Option<(T::Input, bool)>,
    drained: bool,
}

impl<T: MftOps> MfMftDriver<T> {
    #[must_use]
    pub fn new(ops: T) -> Self {
        Self {
            ops,
            need_input_credits: 0,
            have_output_credits: 0,
            waiting_input: None,
            drained: false,
        }
    }

    #[cfg(test)]
    #[must_use]
    pub fn ops(&self) -> &T {
        &self.ops
    }

    #[cfg(test)]
    #[must_use]
    pub fn ops_mut(&mut self) -> &mut T {
        &mut self.ops
    }

    #[cfg(test)]
    #[must_use]
    pub const fn has_waiting_input(&self) -> bool {
        self.waiting_input.is_some()
    }

    /// Reports whether the next submitted input becomes a keyframe without a request, because
    /// it replaces an input with one.
    #[must_use]
    pub fn has_waiting_keyframe(&self) -> bool {
        self.waiting_input
            .as_ref()
            .is_some_and(|(_, force_keyframe)| *force_keyframe)
    }

    fn pump_events(&mut self) -> Result<bool, String> {
        if !self.ops.is_async() {
            return Ok(false);
        }
        let mut drain_done = false;
        // Cap per-call event pump iterations to avoid starving the caller on noisy MFTs.
        for _ in 0..64 {
            match self.ops.poll_event() {
                Ok(Some(MftEvent::NeedInput)) => self.need_input_credits += 1,
                Ok(Some(MftEvent::HaveOutput)) => self.have_output_credits += 1,
                Ok(Some(MftEvent::DrainComplete)) => drain_done = true,
                Ok(Some(MftEvent::Failed(code))) => return Err(Self::failure(code)),
                Ok(Some(MftEvent::Other(_))) => {}
                Ok(None) => break,
                Err(message) => return Err(message),
            }
        }
        Ok(drain_done)
    }

    fn failure(code: i32) -> String {
        format!("the encoder failed: {code:#010X}")
    }

    fn collect_outputs(&mut self, out: &mut Vec<T::Output>) -> Result<(), String> {
        if self.ops.is_async() {
            while self.have_output_credits > 0 {
                self.have_output_credits -= 1;
                out.extend(self.process_output_with_stream_change()?);
            }
        } else {
            for _ in 0..16 {
                match self.process_output_with_stream_change()? {
                    Some(sample) => out.push(sample),
                    None => break,
                }
            }
        }
        Ok(())
    }

    fn process_output_with_stream_change(&mut self) -> Result<Option<T::Output>, String> {
        for _ in 0..4 {
            match self.ops.process_output()? {
                MftOutputOutcome::Sample(sample) => return Ok(Some(sample)),
                MftOutputOutcome::NeedMoreInput => return Ok(None),
                MftOutputOutcome::StreamChange => {
                    self.ops.renegotiate_output_type()?;
                    if self.ops.is_async() {
                        // The change used the credit. The MFT announces the output again.
                        return Ok(None);
                    }
                }
            }
        }
        Err("MFT exceeded repeated MF_E_TRANSFORM_STREAM_CHANGE renegotiation limit".into())
    }

    /// Gives the waiting input to the MFT when the MFT accepts one.
    fn submit_waiting_input(&mut self) -> Result<(), String> {
        if self.ops.is_async() && self.need_input_credits == 0 {
            return Ok(());
        }
        let Some((input, force_keyframe)) = self.waiting_input.take() else {
            return Ok(());
        };
        if force_keyframe {
            self.ops.force_keyframe()?;
        }
        match self.ops.process_input(input) {
            Ok(()) => {
                self.need_input_credits = self.need_input_credits.saturating_sub(1);
                Ok(())
            }
            Err(MftInputError::NotAccepting(input)) => {
                // A hardware MFT can refuse an input that it asked for. The credit stays, so
                // the next call tries the input again.
                self.waiting_input = Some((input, force_keyframe));
                Ok(())
            }
            Err(MftInputError::Fatal(message)) => Err(message),
        }
    }

    /// Submits one frame respecting async `METransformNeedInput`/`METransformHaveOutput` pacing,
    /// `MF_E_NOTACCEPTING` backpressure (a newer input replaces the *unencoded* one that waits,
    /// and takes over its keyframe request), and `MF_E_TRANSFORM_STREAM_CHANGE` re-negotiation.
    ///
    /// Returns the outputs that are ready. An asynchronous MFT returns the output of this input
    /// from a later call of `submit` or `collect`.
    ///
    /// # Errors
    /// Returns an error if any MFT operation fails fatally.
    pub fn submit(
        &mut self,
        input: T::Input,
        force_keyframe: bool,
    ) -> Result<Vec<T::Output>, String> {
        let force_keyframe = force_keyframe || self.has_waiting_keyframe();
        self.waiting_input = Some((input, force_keyframe));
        self.collect()
    }

    /// Returns the outputs that became ready, and submits the waiting input when the MFT now
    /// accepts it.
    ///
    /// # Errors
    /// Returns an error if any MFT operation fails fatally.
    pub fn collect(&mut self) -> Result<Vec<T::Output>, String> {
        let mut out = Vec::new();
        if !self.ops.is_async() && self.waiting_input.is_none() {
            // `submit` already took every output of a synchronous MFT.
            return Ok(out);
        }
        self.pump_events()?;
        self.collect_outputs(&mut out)?;
        self.submit_waiting_input()?;
        self.pump_events()?;
        self.collect_outputs(&mut out)?;
        Ok(out)
    }

    /// Submits one input and returns its output. No other input may wait in the MFT.
    ///
    /// `wait` runs between two checks, and returns false when the time is over.
    ///
    /// # Errors
    /// Returns an error if any MFT operation fails fatally, when the output is late, or when
    /// the MFT returns more than one. The caller must then drop the driver, because a later
    /// output would belong to this input.
    pub fn submit_and_wait(
        &mut self,
        input: T::Input,
        force_keyframe: bool,
        mut wait: impl FnMut() -> bool,
    ) -> Result<T::Output, String> {
        let mut outputs = self.submit(input, force_keyframe)?;
        while outputs.is_empty() {
            if !wait() {
                return Err("the encoder returned no picture in time".into());
            }
            outputs = self.collect()?;
        }
        if outputs.len() > 1 {
            return Err(format!(
                "the encoder returned {} pictures for one input",
                outputs.len()
            ));
        }
        Ok(outputs.remove(0))
    }

    /// Returns the output of every submitted input, and ends the stream.
    ///
    /// `wait` runs between two checks, and returns false when the time is over. An output that is
    /// later than that is lost.
    ///
    /// # Errors
    /// Returns an error if any MFT operation fails fatally.
    pub fn finish(&mut self, mut wait: impl FnMut() -> bool) -> Result<Vec<T::Output>, String> {
        let mut out = self.collect()?;
        while self.waiting_input.is_some() && wait() {
            out.extend(self.collect()?);
        }
        out.extend(self.drain(wait)?);
        Ok(out)
    }

    /// Ends the stream (`NotifyEndOfStream` + `Drain` -> collect outputs until `DrainComplete` or
    /// `NeedMoreInput` -> `NotifyEndStreaming`), and returns the outputs that the MFT still held.
    /// The input that it did not take yet is dropped. See `finish` for `wait`.
    ///
    /// # Errors
    /// Returns an error if draining fails fatally.
    pub fn drain(&mut self, mut wait: impl FnMut() -> bool) -> Result<Vec<T::Output>, String> {
        if self.drained {
            return Ok(Vec::new());
        }
        self.drained = true;
        self.waiting_input = None;
        let mut out = Vec::new();
        self.ops
            .send_message(MftControlMessage::NotifyEndOfStream)?;
        self.ops.send_message(MftControlMessage::Drain)?;
        loop {
            let is_drained = self.pump_events()?;
            self.collect_outputs(&mut out)?;
            if is_drained || !self.ops.is_async() || !wait() {
                break;
            }
        }
        let _ = self.ops.send_message(MftControlMessage::NotifyEndStreaming);
        Ok(out)
    }
}

/// The codecs that this backend can encode. A stream without a list of accepted codecs gets the
/// first one that works, so AV1, which many viewers cannot decode, comes last.
///
/// `Hevc444` is absent, because the HEVC encoder of Media Foundation makes only 4:2:0 video.
const LIVE_CODECS: [MediaCodec; 4] = [
    MediaCodec::H264,
    MediaCodec::H264ConstrainedBaseline,
    MediaCodec::Jpeg,
    MediaCodec::Av1,
];

/// The number of failed pictures after which a stream stops using an encoder.
const MAX_ENCODE_FAILURES: u8 = 3;

/// What a stream knows about the encoders of one codec.
#[derive(Debug)]
struct CodecHealth {
    codec: MediaCodec,
    /// The first encoder that the stream still tries, as its position in `enum_encoders`.
    first_encoder: usize,
    /// The failures of the open encoder since its last success.
    failures: u8,
    /// No encoder is left.
    is_refused: bool,
}

/// Chooses the codec of a stream among those whose encoder works on this host.
///
/// Nothing tells in advance which encoder opens for a size, so a stream learns it from the
/// first attempt. Without this memory, each picture would try the same missing encoder again.
#[derive(Debug, Default)]
pub struct CodecChoice {
    size: (u32, u32),
    codecs: Vec<CodecHealth>,
}

impl CodecChoice {
    /// Returns the first codec of the viewer that works, or `Unspecified` when none does.
    /// A new picture size gives each encoder another chance.
    pub fn select(&mut self, config: &MediaStreamConfig, size: (u32, u32)) -> MediaCodec {
        if self.size != size {
            self.size = size;
            self.codecs.clear();
        }
        let is_refused = |codec: &MediaCodec| {
            self.codecs
                .iter()
                .any(|health| health.codec == *codec && health.is_refused)
        };
        let usable: Vec<_> = LIVE_CODECS
            .into_iter()
            .filter(|codec| !is_refused(codec))
            .collect();
        crate::flow::live_codec(Some(config), &usable)
    }

    fn health(&mut self, codec: MediaCodec) -> &mut CodecHealth {
        let known = self.codecs.iter().position(|health| health.codec == codec);
        let index = known.unwrap_or_else(|| {
            self.codecs.push(CodecHealth {
                codec,
                first_encoder: 0,
                failures: 0,
                is_refused: false,
            });
            self.codecs.len() - 1
        });
        &mut self.codecs[index]
    }

    /// Excludes a codec without an encoder that opens.
    pub fn open_failed(&mut self, codec: MediaCodec) {
        self.health(codec).is_refused = true;
    }

    /// Records what the open encoder at `position` returned. One failure can come from a driver
    /// that restarts, so only a series of failures excludes the encoder. The stream then tries the
    /// next one of the same codec, such as the one of Windows that runs on the CPU.
    ///
    /// An empty list is no success. An asynchronous encoder returns one for a picture that it only
    /// keeps, and it reports the failure for that picture later.
    pub fn returned<T>(
        &mut self,
        codec: MediaCodec,
        position: usize,
        outputs: &Result<Vec<T>, String>,
    ) {
        if outputs.as_ref().is_ok_and(Vec::is_empty) {
            return;
        }
        let health = self.health(codec);
        health.failures = if outputs.is_ok() {
            0
        } else {
            health.failures + 1
        };
        if health.failures == MAX_ENCODE_FAILURES {
            health.failures = 0;
            health.first_encoder = position + 1;
        }
    }
}

/// An open encoder of a stream.
#[derive(Debug)]
struct OpenEncoder<E> {
    codec: MediaCodec,
    /// Its position in `enum_encoders`.
    position: usize,
    encoder: E,
}

/// The encoder of one stream, and the encoders that do not work for it.
///
/// Each call of the encoder goes through `run`, so that no result can miss the count of failures
/// that ends in another encoder.
#[derive(Debug)]
pub struct StreamEncoder<E> {
    open: Option<OpenEncoder<E>>,
    codecs: CodecChoice,
}

impl<E> Default for StreamEncoder<E> {
    fn default() -> Self {
        Self {
            open: None,
            codecs: CodecChoice::default(),
        }
    }
}

impl<E> StreamEncoder<E> {
    /// Returns the codec for the next picture, as `CodecChoice::select` does.
    pub fn select(&mut self, config: &MediaStreamConfig, size: (u32, u32)) -> MediaCodec {
        self.codecs.select(config, size)
    }

    /// Reports whether an encoder for `codec` is open, and whether it `fits` the next picture.
    pub fn is_ready(&self, codec: MediaCodec, fits: impl FnOnce(&E) -> bool) -> bool {
        self.open
            .as_ref()
            .is_some_and(|open| open.codec == codec && fits(&open.encoder))
    }

    /// Replaces the encoder. The old one ends first, because a GPU permits only a few at the same
    /// time. A codec whose encoders do not open is excluded.
    ///
    /// `open` gets the position of the first encoder to try, and returns the encoder that it opened
    /// with its position.
    ///
    /// # Errors
    /// Returns the error of `open`.
    pub fn open(
        &mut self,
        codec: MediaCodec,
        open: impl FnOnce(usize) -> Result<(usize, E), String>,
    ) -> Result<(), String> {
        self.close();
        let first = self.codecs.health(codec).first_encoder;
        let (position, encoder) = open(first).inspect_err(|_| self.codecs.open_failed(codec))?;
        self.open = Some(OpenEncoder {
            codec,
            position,
            encoder,
        });
        Ok(())
    }

    /// Ends the encoder. The stream still knows which encoders do not work.
    pub fn close(&mut self) {
        self.open = None;
    }

    /// Calls the open encoder, and records its result. Returns `None` without an open encoder.
    ///
    /// An encoder that fails stays broken, and it could still return an old picture later, so a
    /// failure closes it. The next picture then opens a new one.
    pub fn run<T>(
        &mut self,
        call: impl FnOnce(&mut E) -> Result<Vec<T>, String>,
    ) -> Option<Result<Vec<T>, String>> {
        let open = self.open.as_mut()?;
        let outputs = call(&mut open.encoder);
        self.codecs.returned(open.codec, open.position, &outputs);
        if outputs.is_err() {
            self.close();
        }
        Some(outputs)
    }
}

/// Converts tightly packed RGBA8 into semi-planar NV12 (`width * height * 3 / 2` bytes) for
/// CPU-upload / software MFT fallback paths (e.g. Browser transcode or frames of another size).
/// The colors follow BT.709 with the limited range, as `describe_colors` states.
///
/// NV12 needs an even size, so the output can be smaller than the source, whose rows then hold
/// more pixels than the output. An output that is larger repeats the last row and column.
#[must_use]
pub fn rgba_to_nv12(
    rgba: &[u8],
    (source_width, source_height): (usize, usize),
    (width, height): (usize, usize),
) -> Vec<u8> {
    let y_len = width * height;
    let mut nv12 = vec![128_u8; y_len + y_len / 2];
    let pixels = rgba.as_chunks::<4>().0;
    if source_width == 0 || source_height == 0 || pixels.len() < source_width * source_height {
        return nv12;
    }
    let (luma, chroma) = nv12.split_at_mut(y_len);
    for (y, line) in luma.chunks_exact_mut(width).enumerate() {
        let row = &pixels[y.min(source_height - 1) * source_width..][..source_width];
        for (x, value) in line.iter_mut().enumerate() {
            let [r, g, b, _] = row[x.min(source_width - 1)].map(i32::from);
            *value = bt709_luma([r, g, b]);
            if y % 2 == 0 && x % 2 == 0 {
                chroma[(y / 2) * width + x..][..2].copy_from_slice(&bt709_chroma([r, g, b]));
            }
        }
    }
    nv12
}

/// Copies a BGRA picture with any row layout into tightly packed RGBA8.
///
/// `stride` is the number of bytes from one row of the picture to the next one. It is negative
/// for a picture whose last row comes first in memory. `None` means that `bytes` is too short.
#[must_use]
pub fn bgra_rows_to_rgba(
    bytes: &[u8],
    width: usize,
    height: usize,
    stride: i32,
) -> Option<Vec<u8>> {
    let row_bytes = width.checked_mul(4)?;
    let pitch = stride.unsigned_abs() as usize;
    if row_bytes == 0 || height == 0 || pitch < row_bytes {
        return None;
    }
    if bytes.len() < pitch.checked_mul(height - 1)?.checked_add(row_bytes)? {
        return None;
    }
    let mut rgba = Vec::with_capacity(row_bytes * height);
    for row in 0..height {
        let position = if stride < 0 { height - 1 - row } else { row };
        for &[b, g, r, _] in bytes[position * pitch..][..row_bytes].as_chunks::<4>().0 {
            rgba.extend_from_slice(&[r, g, b, 255]);
        }
    }
    Some(rgba)
}

/// Returns the encoded picture with its parameter sets: SPS and PPS for H.264, and the sequence
/// header OBU for AV1. An H.264 picture then states that the encoder does not reorder pictures.
#[must_use]
pub fn with_codec_config(codec: MediaCodec, bitstream: Vec<u8>) -> (Vec<u8>, Vec<u8>) {
    match codec {
        MediaCodec::H264 | MediaCodec::H264ConstrainedBaseline => without_reordering(bitstream),
        MediaCodec::Av1 => {
            let header = extract_av1_seq_header(&bitstream);
            (bitstream, header)
        }
        _ => (bitstream, Vec::new()),
    }
}

fn extract_av1_seq_header(obu_stream: &[u8]) -> Vec<u8> {
    let mut i = 0;
    while i < obu_stream.len() {
        let start = i;
        let hdr = obu_stream[i];
        i += 1;
        let obu_type = (hdr >> 3) & 0x0F;
        let has_ext = (hdr & 0x04) != 0;
        let has_size = (hdr & 0x02) != 0;
        if has_ext {
            if i >= obu_stream.len() {
                break;
            }
            i += 1;
        }
        let payload_len = if has_size {
            let mut val = 0_usize;
            let mut shift = 0_u32;
            let mut ok = false;
            while i < obu_stream.len() && shift < 28 {
                let b = obu_stream[i];
                i += 1;
                val |= usize::from(b & 0x7F) << shift;
                if (b & 0x80) == 0 {
                    ok = true;
                    break;
                }
                shift += 7;
            }
            if !ok {
                break;
            }
            val
        } else {
            obu_stream.len().saturating_sub(i)
        };
        let end = i.saturating_add(payload_len).min(obu_stream.len());
        if obu_type == 1 {
            return obu_stream[start..end].to_vec();
        }
        i = end;
    }
    Vec::new()
}

/// The geometry that Windows reports for a monitor.
#[derive(Clone, Copy, Debug)]
pub struct MonitorGeometry {
    pub left: i32,
    pub top: i32,
    pub right: i32,
    pub bottom: i32,
    /// The effective DPI. 96 is a display scale of 100 %.
    pub dpi: u32,
    pub primary: bool,
}

/// Describes a monitor. `number` counts the monitors from 1.
///
/// The process is aware of the DPI of each monitor, so Windows gives and takes every position
/// in physical pixels, at each display scale. The logical size therefore equals the physical
/// size, and `scale_factor` is information only. A scaled logical size would make the points of
/// a screenshot, of a normalized position and of the viewer miss their targets.
#[must_use]
pub fn display_from_monitor(
    monitor: MonitorGeometry,
    device_name: &str,
    number: usize,
) -> ComputerDisplay {
    let width = (monitor.right - monitor.left).max(1);
    let height = (monitor.bottom - monitor.top).max(1);
    ComputerDisplay {
        display_id: format!("win-{number}"),
        name: if device_name.is_empty() {
            format!("Display {number}")
        } else {
            device_name.into()
        },
        origin_x: monitor.left,
        origin_y: monitor.top,
        logical_width: f64::from(width),
        logical_height: f64::from(height),
        physical_width: width,
        physical_height: height,
        scale_factor: f64::from(monitor.dpi.max(96)) / 96.0,
        primary: monitor.primary,
        ..Default::default()
    }
}

/// Queries live Windows monitor geometry via `EnumDisplayMonitors` + `GetMonitorInfoW` + `GetDpiForMonitor`.
#[cfg(target_os = "windows")]
#[must_use]
pub fn enumerate_monitors() -> Vec<ComputerDisplay> {
    use windows_sys::Win32::Foundation::{BOOL, LPARAM, RECT};
    use windows_sys::Win32::Graphics::Gdi::{
        EnumDisplayMonitors, GetMonitorInfoW, HDC, HMONITOR, MONITORINFOEXW,
    };
    use windows_sys::Win32::UI::HiDpi::{GetDpiForMonitor, MDT_EFFECTIVE_DPI};

    const MONITORINFOF_PRIMARY: u32 = 1;

    unsafe extern "system" fn callback(
        hmon: HMONITOR,
        _hdc: HDC,
        _rect: *mut RECT,
        lparam: LPARAM,
    ) -> BOOL {
        // SAFETY: `lparam` is a valid pointer to `&mut Vec<ComputerDisplay>` from `enumerate_monitors`.
        let list = unsafe { &mut *(lparam as *mut Vec<ComputerDisplay>) };
        // SAFETY: Zero-initializing `MONITORINFOEXW` POD struct.
        let mut info: MONITORINFOEXW = unsafe { std::mem::zeroed() };
        info.monitorInfo.cbSize = std::mem::size_of::<MONITORINFOEXW>() as u32;
        // SAFETY: `hmon` is an active monitor handle and `info.monitorInfo.cbSize` is initialized.
        if unsafe { GetMonitorInfoW(hmon, std::ptr::from_mut(&mut info.monitorInfo)) } != 0 {
            let mut dpi_x = 96_u32;
            let mut dpi_y = 96_u32;
            // SAFETY: Queries effective DPI for `hmon`. A failure keeps the value of 96.
            unsafe {
                GetDpiForMonitor(hmon, MDT_EFFECTIVE_DPI, &raw mut dpi_x, &raw mut dpi_y);
            }
            let nul = info
                .szDevice
                .iter()
                .position(|&c| c == 0)
                .unwrap_or(info.szDevice.len());
            let rect = info.monitorInfo.rcMonitor;
            list.push(display_from_monitor(
                MonitorGeometry {
                    left: rect.left,
                    top: rect.top,
                    right: rect.right,
                    bottom: rect.bottom,
                    dpi: dpi_x,
                    primary: (info.monitorInfo.dwFlags & MONITORINFOF_PRIMARY) != 0,
                },
                &String::from_utf16_lossy(&info.szDevice[..nul]),
                list.len() + 1,
            ));
        }
        1
    }

    let mut out: Vec<ComputerDisplay> = Vec::new();
    // SAFETY: `callback` receives a valid pointer to `out` for the synchronous duration of `EnumDisplayMonitors`.
    unsafe {
        let _ = EnumDisplayMonitors(
            std::ptr::null_mut(),
            std::ptr::null(),
            Some(callback),
            std::ptr::from_mut(&mut out) as LPARAM,
        );
    }
    out
}

#[cfg(not(target_os = "windows"))]
#[must_use]
pub fn enumerate_monitors() -> Vec<ComputerDisplay> {
    Vec::new()
}

/// RAII guard balancing `MFStartup` / `MFShutdown` on every exit path.
#[cfg(target_os = "windows")]
struct MfSessionGuard;

#[cfg(target_os = "windows")]
impl MfSessionGuard {
    fn start() -> Result<Self, String> {
        use windows::Win32::Media::MediaFoundation::{MFStartup, MFSTARTUP_LITE, MF_VERSION};
        // SAFETY: Balanced with `MFShutdown` in `Drop`.
        unsafe { MFStartup(MF_VERSION, MFSTARTUP_LITE) }
            .map(|()| Self)
            .map_err(|e| format!("MFStartup failed: {e}"))
    }
}

#[cfg(target_os = "windows")]
impl Drop for MfSessionGuard {
    fn drop(&mut self) {
        use windows::Win32::Media::MediaFoundation::MFShutdown;
        // SAFETY: Matches successful `MFStartup` in `MfSessionGuard::start`.
        unsafe {
            let _ = MFShutdown();
        }
    }
}

/// RAII wrapper for COM `IMFActivate` array returned by `MFTEnumEx`, dropping every COM interface
/// pointer before calling `CoTaskMemFree` so zero COM refs leak.
#[cfg(target_os = "windows")]
struct MftActivateArray {
    ptr: *mut Option<windows::Win32::Media::MediaFoundation::IMFActivate>,
    count: usize,
}

#[cfg(target_os = "windows")]
impl MftActivateArray {
    fn as_slice(&self) -> &[Option<windows::Win32::Media::MediaFoundation::IMFActivate>] {
        if self.ptr.is_null() || self.count == 0 {
            &[]
        } else {
            // SAFETY: `MFTEnumEx` initialized `count` `Option<IMFActivate>` slots in `ptr`.
            unsafe { std::slice::from_raw_parts(self.ptr, self.count) }
        }
    }
}

#[cfg(target_os = "windows")]
impl Drop for MftActivateArray {
    fn drop(&mut self) {
        use windows::Win32::System::Com::CoTaskMemFree;
        if !self.ptr.is_null() {
            // SAFETY: Drops each owned `Option<IMFActivate>` COM interface before freeing the task-mem block.
            unsafe {
                for i in 0..self.count {
                    std::ptr::drop_in_place(self.ptr.add(i));
                }
                CoTaskMemFree(Some(self.ptr.cast()));
            }
        }
    }
}

/// Keeps the multithreaded apartment of COM alive for all threads of the process.
///
/// A thread that never initialized COM is then a member of this apartment. Each job has a thread of
/// its own, so an initialization of the backend thread would not be enough.
#[cfg(target_os = "windows")]
pub struct ComUsage(windows::Win32::System::Com::CO_MTA_USAGE_COOKIE);

#[cfg(target_os = "windows")]
impl ComUsage {
    /// Returns `None` when Windows refuses. Each use of COM then fails with its own error.
    #[must_use]
    pub fn acquire() -> Option<Self> {
        // SAFETY: The drop returns the cookie once.
        unsafe { windows::Win32::System::Com::CoIncrementMTAUsage() }
            .ok()
            .map(Self)
    }
}

#[cfg(target_os = "windows")]
impl Drop for ComUsage {
    fn drop(&mut self) {
        // SAFETY: `acquire` got this cookie, and nothing returned it before.
        unsafe {
            let _ = windows::Win32::System::Com::CoDecrementMTAUsage(self.0);
        }
    }
}

/// Lists the encoders of Media Foundation for a video format, the best one first.
#[cfg(target_os = "windows")]
fn enum_encoders(
    subtype: windows::core::GUID,
    kinds: windows::Win32::Media::MediaFoundation::MFT_ENUM_FLAG,
) -> Result<MftActivateArray, String> {
    use windows::Win32::Media::MediaFoundation::{
        MFMediaType_Video, MFTEnumEx, MFT_CATEGORY_VIDEO_ENCODER, MFT_ENUM_FLAG_SORTANDFILTER,
        MFT_REGISTER_TYPE_INFO,
    };

    let output_type = MFT_REGISTER_TYPE_INFO {
        guidMajorType: MFMediaType_Video,
        guidSubtype: subtype,
    };
    let mut encoders = MftActivateArray {
        ptr: std::ptr::null_mut(),
        count: 0,
    };
    let mut count = 0_u32;
    // SAFETY: Both out-pointers are writable. `MftActivateArray` releases the returned array.
    unsafe {
        MFTEnumEx(
            MFT_CATEGORY_VIDEO_ENCODER,
            kinds | MFT_ENUM_FLAG_SORTANDFILTER,
            None,
            Some(&raw const output_type),
            &raw mut encoders.ptr,
            &raw mut count,
        )
    }
    .map_err(|e| format!("MFTEnumEx failed: {e}"))?;
    encoders.count = count as usize;
    Ok(encoders)
}

/// Lists the video encoders that Media Foundation registers. No encoder is opened, so one of
/// them can still fail, such as for a large picture. `CodecChoice` handles that.
///
/// Each label ends with its codec, because the Worker looks for `h264` there. An encoder that
/// runs on the CPU has `software` in its label.
#[must_use]
pub fn probe_encoders() -> Vec<String> {
    let mut labels = Vec::new();
    #[cfg(target_os = "windows")]
    {
        use windows::Win32::Media::MediaFoundation::{
            MFVideoFormat_AV1, MFVideoFormat_H264, MFT_ENUM_FLAG_ASYNCMFT, MFT_ENUM_FLAG_HARDWARE,
            MFT_ENUM_FLAG_SYNCMFT,
        };

        if let Ok(_mf) = MfSessionGuard::start() {
            for (subtype, codec) in [(MFVideoFormat_H264, "h264"), (MFVideoFormat_AV1, "av1")] {
                for (kinds, prefix) in [
                    (MFT_ENUM_FLAG_HARDWARE, "mf"),
                    (
                        MFT_ENUM_FLAG_SYNCMFT | MFT_ENUM_FLAG_ASYNCMFT,
                        "mf-software",
                    ),
                ] {
                    if enum_encoders(subtype, kinds)
                        .is_ok_and(|encoders| !encoders.as_slice().is_empty())
                    {
                        labels.push(format!("{prefix}-{codec}"));
                    }
                }
            }
        }
    }
    #[cfg(not(target_os = "windows"))]
    labels.clear();
    labels
}

/// Reports whether Media Foundation has a decoder for the H.264 video of a recording.
#[cfg(target_os = "windows")]
#[must_use]
pub fn has_h264_decoder() -> bool {
    use windows::Win32::Media::MediaFoundation::{
        MFMediaType_Video, MFTEnumEx, MFVideoFormat_H264, MFT_CATEGORY_VIDEO_DECODER,
        MFT_ENUM_FLAG_SORTANDFILTER, MFT_ENUM_FLAG_SYNCMFT, MFT_REGISTER_TYPE_INFO,
    };

    let Ok(_mf) = MfSessionGuard::start() else {
        return false;
    };
    let input_type = MFT_REGISTER_TYPE_INFO {
        guidMajorType: MFMediaType_Video,
        guidSubtype: MFVideoFormat_H264,
    };
    let mut decoders = MftActivateArray {
        ptr: std::ptr::null_mut(),
        count: 0,
    };
    let mut count = 0_u32;
    // SAFETY: Both out-pointers are writable. `MftActivateArray` releases the returned array.
    let found = unsafe {
        MFTEnumEx(
            MFT_CATEGORY_VIDEO_DECODER,
            MFT_ENUM_FLAG_SYNCMFT | MFT_ENUM_FLAG_SORTANDFILTER,
            Some(&raw const input_type),
            None,
            &raw mut decoders.ptr,
            &raw mut count,
        )
    };
    decoders.count = count as usize;
    found.is_ok() && !decoders.as_slice().is_empty()
}

#[cfg(not(target_os = "windows"))]
#[must_use]
pub const fn has_h264_decoder() -> bool {
    false
}

/// Shared D3D11 device + multithread protection + `IMFDXGIDeviceManager` + GPU
/// `ID3D11VideoProcessor` BGRA->NV12 converter, so that a hardware encoder gets a captured
/// texture without a copy through the CPU.
#[cfg(target_os = "windows")]
pub struct D3D11DeviceBundle {
    pub device: windows::Win32::Graphics::Direct3D11::ID3D11Device,
    pub context: windows::Win32::Graphics::Direct3D11::ID3D11DeviceContext,
    pub dxgi_manager: windows::Win32::Media::MediaFoundation::IMFDXGIDeviceManager,
    /// The resources that the conversion and the read-back of a picture use again.
    resources: Mutex<FrameResources>,
    /// Media Foundation must run until the drop of `dxgi_manager`, so this field is the last one.
    _mf: MfSessionGuard,
}

/// GPU resources that fit one picture size. They are expensive to create for each picture.
#[cfg(target_os = "windows")]
#[derive(Default)]
struct FrameResources {
    converter: ConverterState,
    /// The texture that the CPU can read, with its size.
    staging: Option<(
        (u32, u32),
        windows::Win32::Graphics::Direct3D11::ID3D11Texture2D,
    )>,
}

#[cfg(target_os = "windows")]
#[derive(Default)]
enum ConverterState {
    #[default]
    Missing,
    Ready(VideoConverter),
    /// The GPU refused the conversion once. Each further attempt would cost time and fail also.
    Refused,
}

/// A video processor for one pair of sizes.
#[cfg(target_os = "windows")]
struct VideoConverter {
    device: windows::Win32::Graphics::Direct3D11::ID3D11VideoDevice,
    context: windows::Win32::Graphics::Direct3D11::ID3D11VideoContext,
    enumerator: windows::Win32::Graphics::Direct3D11::ID3D11VideoProcessorEnumerator,
    processor: windows::Win32::Graphics::Direct3D11::ID3D11VideoProcessor,
    input_size: (u32, u32),
    output_size: (u32, u32),
    /// A view of each texture that the capture uses in turn. A view keeps its texture alive, so
    /// the address of the texture identifies it.
    input_views: std::collections::VecDeque<(
        usize,
        windows::Win32::Graphics::Direct3D11::ID3D11VideoProcessorInputView,
    )>,
    outputs: TexturePool<Nv12Texture>,
}

/// An NV12 texture with the view that the video processor draws into.
#[cfg(target_os = "windows")]
pub struct Nv12Texture {
    texture: windows::Win32::Graphics::Direct3D11::ID3D11Texture2D,
    view: windows::Win32::Graphics::Direct3D11::ID3D11VideoProcessorOutputView,
}

#[cfg(target_os = "windows")]
impl D3D11DeviceBundle {
    fn create() -> Result<Self, String> {
        use windows::core::Interface;
        use windows::Win32::Graphics::Direct3D::D3D_DRIVER_TYPE_HARDWARE;
        use windows::Win32::Graphics::Direct3D11::{
            D3D11CreateDevice, ID3D11Multithread, D3D11_CREATE_DEVICE_BGRA_SUPPORT,
            D3D11_CREATE_DEVICE_VIDEO_SUPPORT, D3D11_SDK_VERSION,
        };
        use windows::Win32::Media::MediaFoundation::MFCreateDXGIDeviceManager;

        let mf = MfSessionGuard::start()?;
        // SAFETY: Standard D3D11 device + `ID3D11Multithread` + `IMFDXGIDeviceManager` initialization.
        unsafe {
            let mut device = None;
            let mut context = None;
            let flags = D3D11_CREATE_DEVICE_BGRA_SUPPORT | D3D11_CREATE_DEVICE_VIDEO_SUPPORT;
            D3D11CreateDevice(
                None,
                D3D_DRIVER_TYPE_HARDWARE,
                windows::Win32::Foundation::HMODULE::default(),
                flags,
                None,
                D3D11_SDK_VERSION,
                Some(&raw mut device),
                None,
                Some(&raw mut context),
            )
            .map_err(|e| format!("D3D11CreateDevice(BGRA|VIDEO) failed: {e}"))?;
            let device = device.ok_or_else(|| "D3D11CreateDevice returned None".to_string())?;
            let context = context.ok_or_else(|| "D3D11CreateDevice context None".to_string())?;
            if let Ok(mt) = device.cast::<ID3D11Multithread>() {
                let _ = mt.SetMultithreadProtected(true);
            }
            let mut reset_token = 0_u32;
            let mut mgr = None;
            MFCreateDXGIDeviceManager(&raw mut reset_token, &raw mut mgr)
                .map_err(|e| format!("MFCreateDXGIDeviceManager failed: {e}"))?;
            let dxgi_manager =
                mgr.ok_or_else(|| "MFCreateDXGIDeviceManager returned None".to_string())?;
            dxgi_manager
                .ResetDevice(&device, reset_token)
                .map_err(|e| format!("IMFDXGIDeviceManager::ResetDevice failed: {e}"))?;
            Ok(Self {
                device,
                context,
                dxgi_manager,
                resources: Mutex::default(),
                _mf: mf,
            })
        }
    }

    fn resources(&self) -> std::sync::MutexGuard<'_, FrameResources> {
        self.resources
            .lock()
            .unwrap_or_else(PoisonError::into_inner)
    }

    /// Converts a BGRA texture on the GPU into an NV12 texture of `output_size`. Returns `None`
    /// when the GPU cannot, and the caller then converts the picture on the CPU.
    fn convert_bgra_texture_to_nv12(
        &self,
        source: &windows::Win32::Graphics::Direct3D11::ID3D11Texture2D,
        output_size: (u32, u32),
    ) -> Option<Arc<Nv12Texture>> {
        let mut resources = self.resources();
        let converter = &mut resources.converter;
        if matches!(converter, ConverterState::Refused) {
            return None;
        }
        let input_size = texture_size(source);
        let output = (|| {
            let is_ready = matches!(converter, ConverterState::Ready(ready)
                if ready.input_size == input_size && ready.output_size == output_size);
            if !is_ready {
                *converter =
                    ConverterState::Ready(VideoConverter::open(self, input_size, output_size)?);
            }
            let ConverterState::Ready(ready) = converter else {
                return Err("the video processor is missing".to_string());
            };
            ready.convert(&self.device, source)
        })();
        output
            .inspect_err(|reason| {
                *converter = ConverterState::Refused;
                diagnostics::record(diagnostics::VIDEO_CONVERSION, reason.clone());
            })
            .ok()
    }

    /// Copies a captured picture into a texture of `pool` that no earlier picture uses, and
    /// returns the texture with its size.
    fn copy_to_pool(
        &self,
        pool: &mut TexturePool<windows::Win32::Graphics::Direct3D11::ID3D11Texture2D>,
        source: &windows::Win32::Graphics::Direct3D11::ID3D11Texture2D,
    ) -> Result<(GpuTexture, u32, u32), String> {
        use windows::Win32::Graphics::Direct3D11::{
            D3D11_BIND_RENDER_TARGET, D3D11_BIND_SHADER_RESOURCE, D3D11_TEXTURE2D_DESC,
            D3D11_USAGE_DEFAULT,
        };

        let mut desc = D3D11_TEXTURE2D_DESC::default();
        // SAFETY: `desc` is a writable out-pointer. The new texture has the size and the format
        // of `source`, as `CopyResource` requires, and both belong to this device.
        unsafe {
            source.GetDesc(&raw mut desc);
            desc.Usage = D3D11_USAGE_DEFAULT;
            // The video processor refuses a texture with other flags and without this one.
            desc.BindFlags = (D3D11_BIND_SHADER_RESOURCE | D3D11_BIND_RENDER_TARGET).0 as u32;
            desc.CPUAccessFlags = 0;
            desc.MiscFlags = 0;
            let texture = pool.take((desc.Width, desc.Height), || {
                let mut texture = None;
                self.device
                    .CreateTexture2D(&raw const desc, None, Some(&raw mut texture))
                    .map_err(|e| format!("CreateTexture2D(capture copy) failed: {e}"))?;
                texture.ok_or_else(|| "CreateTexture2D(capture copy) returned None".into())
            })?;
            self.context.CopyResource(&*texture, source);
            Ok((texture, desc.Width, desc.Height))
        }
    }

    /// Reads back a GPU BGRA `ID3D11Texture2D` to CPU RGBA8 only when CPU pixel access is required
    /// (screenshot, OCR, action diff, a frame of another size, or non-D3D11 JPEG fallback).
    fn readback_bgra_to_rgba(
        &self,
        src_bgra: &windows::Win32::Graphics::Direct3D11::ID3D11Texture2D,
    ) -> Result<(Vec<u8>, u32, u32), String> {
        use windows::Win32::Graphics::Direct3D11::{
            D3D11_CPU_ACCESS_READ, D3D11_MAPPED_SUBRESOURCE, D3D11_MAP_READ, D3D11_TEXTURE2D_DESC,
            D3D11_USAGE_STAGING,
        };

        // SAFETY: Standard staging readback with guaranteed `Unmap`.
        unsafe {
            let mut desc = D3D11_TEXTURE2D_DESC::default();
            src_bgra.GetDesc(&raw mut desc);
            let w = desc.Width;
            let h = desc.Height;
            let mut resources = self.resources();
            desc.Usage = D3D11_USAGE_STAGING;
            desc.BindFlags = 0;
            desc.CPUAccessFlags = D3D11_CPU_ACCESS_READ.0 as u32;
            desc.MiscFlags = 0;
            // The lock lasts until the end of the read, because the next picture replaces the
            // pixels of the staging texture.
            if resources
                .staging
                .as_ref()
                .is_none_or(|(size, _)| *size != (w, h))
            {
                let mut staging = None;
                self.device
                    .CreateTexture2D(&raw const desc, None, Some(&raw mut staging))
                    .map_err(|e| format!("CreateTexture2D(staging) failed: {e}"))?;
                resources.staging = staging.map(|staging| ((w, h), staging));
            }
            let (_, stg) = resources
                .staging
                .as_ref()
                .ok_or_else(|| "CreateTexture2D(staging) returned None".to_string())?;
            self.context.CopyResource(stg, src_bgra);
            let mut mapped = D3D11_MAPPED_SUBRESOURCE::default();
            self.context
                .Map(stg, 0, D3D11_MAP_READ, 0, Some(&raw mut mapped))
                .map_err(|e| format!("ID3D11DeviceContext::Map failed: {e}"))?;
            let rgba = if mapped.pData.is_null() {
                None
            } else {
                // The memory of the last row can end after its last pixel.
                let length = mapped.RowPitch as usize * (h as usize - 1) + w as usize * 4;
                bgra_rows_to_rgba(
                    std::slice::from_raw_parts(mapped.pData.cast::<u8>(), length),
                    w as usize,
                    h as usize,
                    mapped.RowPitch as i32,
                )
            };
            self.context.Unmap(stg, 0);
            let rgba = rgba.ok_or_else(|| "the mapped texture has no pixels".to_string())?;
            Ok((rgba, w, h))
        }
    }
}

#[cfg(target_os = "windows")]
fn texture_size(texture: &windows::Win32::Graphics::Direct3D11::ID3D11Texture2D) -> (u32, u32) {
    let mut desc = windows::Win32::Graphics::Direct3D11::D3D11_TEXTURE2D_DESC::default();
    // SAFETY: `desc` is a writable out-pointer.
    unsafe { texture.GetDesc(&raw mut desc) };
    (desc.Width, desc.Height)
}

/// The value of `D3D11_VIDEO_PROCESSOR_COLOR_SPACE`, whose fields are bits: the usage, the range
/// of RGB, the matrix, xvYCC, and two bits for the nominal range.
#[cfg(any(target_os = "windows", test))]
const fn color_space_bits(nominal_range: i32) -> u32 {
    const MATRIX_OF_BT709: u32 = 1 << 2;
    // The zeros state playback, and RGB from 0 to 255.
    (nominal_range as u32) << 4 | MATRIX_OF_BT709
}

#[cfg(target_os = "windows")]
impl VideoConverter {
    /// The highest number of input views, which is the number of textures that the capture keeps.
    const MAX_INPUT_VIEWS: usize = super::frames::MAX_POOLED_TEXTURES;

    /// Opens a video processor that gives the same colors as `rgba_to_nv12`: BT.709 with luma
    /// from 16 to 235. A viewer sees both, because a picture of another size takes the CPU path.
    fn open(
        bundle: &D3D11DeviceBundle,
        input_size: (u32, u32),
        output_size: (u32, u32),
    ) -> Result<Self, String> {
        use windows::core::Interface;
        use windows::Win32::Foundation::RECT;
        use windows::Win32::Graphics::Direct3D11::{
            ID3D11VideoContext, ID3D11VideoDevice, D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE,
            D3D11_VIDEO_PROCESSOR_COLOR_SPACE, D3D11_VIDEO_PROCESSOR_CONTENT_DESC,
            D3D11_VIDEO_PROCESSOR_NOMINAL_RANGE_0_255, D3D11_VIDEO_PROCESSOR_NOMINAL_RANGE_16_235,
            D3D11_VIDEO_USAGE_PLAYBACK_NORMAL,
        };
        use windows::Win32::Graphics::Dxgi::Common::DXGI_RATIONAL;

        let rate = DXGI_RATIONAL {
            Numerator: 60,
            Denominator: 1,
        };
        let sizes = D3D11_VIDEO_PROCESSOR_CONTENT_DESC {
            InputFrameFormat: D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE,
            InputFrameRate: rate,
            InputWidth: input_size.0,
            InputHeight: input_size.1,
            OutputFrameRate: rate,
            OutputWidth: output_size.0,
            OutputHeight: output_size.1,
            Usage: D3D11_VIDEO_USAGE_PLAYBACK_NORMAL,
        };
        // An odd source loses its last column or row. A scaled one would blur each line.
        let area = RECT {
            left: 0,
            top: 0,
            right: input_size.0.min(output_size.0) as i32,
            bottom: input_size.1.min(output_size.1) as i32,
        };
        let input_colors = D3D11_VIDEO_PROCESSOR_COLOR_SPACE {
            _bitfield: color_space_bits(D3D11_VIDEO_PROCESSOR_NOMINAL_RANGE_0_255.0),
        };
        let output_colors = D3D11_VIDEO_PROCESSOR_COLOR_SPACE {
            _bitfield: color_space_bits(D3D11_VIDEO_PROCESSOR_NOMINAL_RANGE_16_235.0),
        };
        // SAFETY: Each pointer refers to an initialized value that outlives its call.
        unsafe {
            let device: ID3D11VideoDevice = bundle
                .device
                .cast()
                .map_err(|e| format!("ID3D11VideoDevice unavailable: {e}"))?;
            let context: ID3D11VideoContext = bundle
                .context
                .cast()
                .map_err(|e| format!("ID3D11VideoContext unavailable: {e}"))?;
            let enumerator = device
                .CreateVideoProcessorEnumerator(&raw const sizes)
                .map_err(|e| format!("CreateVideoProcessorEnumerator failed: {e}"))?;
            let processor = device
                .CreateVideoProcessor(&enumerator, 0)
                .map_err(|e| format!("CreateVideoProcessor failed: {e}"))?;
            context.VideoProcessorSetStreamColorSpace(&processor, 0, &raw const input_colors);
            context.VideoProcessorSetOutputColorSpace(&processor, &raw const output_colors);
            context.VideoProcessorSetStreamSourceRect(&processor, 0, true, Some(&raw const area));
            context.VideoProcessorSetStreamDestRect(&processor, 0, true, Some(&raw const area));
            // A driver can sharpen or smooth a video, which changes the text of a desktop.
            context.VideoProcessorSetStreamAutoProcessingMode(&processor, 0, false);
            Ok(Self {
                device,
                context,
                enumerator,
                processor,
                input_size,
                output_size,
                input_views: std::collections::VecDeque::new(),
                outputs: TexturePool::default(),
            })
        }
    }

    fn convert(
        &mut self,
        device: &windows::Win32::Graphics::Direct3D11::ID3D11Device,
        source: &windows::Win32::Graphics::Direct3D11::ID3D11Texture2D,
    ) -> Result<Arc<Nv12Texture>, String> {
        use windows::Win32::Graphics::Direct3D11::D3D11_VIDEO_PROCESSOR_STREAM;

        let input_view = self.input_view(source)?;
        let Self {
            device: video_device,
            context,
            enumerator,
            processor,
            output_size,
            outputs,
            ..
        } = self;
        let output = outputs.take(*output_size, || {
            Nv12Texture::create(device, video_device, enumerator, *output_size)
        })?;
        let mut stream = D3D11_VIDEO_PROCESSOR_STREAM {
            Enable: true.into(),
            pInputSurface: std::mem::ManuallyDrop::new(Some(input_view)),
            ..Default::default()
        };
        // SAFETY: Both views belong to `processor`. The call does not take the reference of
        // the input view, so this function releases it afterwards.
        unsafe {
            let result = context.VideoProcessorBlt(
                &*processor,
                &output.view,
                0,
                std::slice::from_ref(&stream),
            );
            std::mem::ManuallyDrop::drop(&mut stream.pInputSurface);
            result.map_err(|e| format!("VideoProcessorBlt(BGRA->NV12) failed: {e}"))?;
        }
        Ok(output)
    }

    fn input_view(
        &mut self,
        source: &windows::Win32::Graphics::Direct3D11::ID3D11Texture2D,
    ) -> Result<windows::Win32::Graphics::Direct3D11::ID3D11VideoProcessorInputView, String> {
        use windows::core::Interface;
        use windows::Win32::Graphics::Direct3D11::{
            D3D11_TEX2D_VPIV, D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC,
            D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC_0, D3D11_VPIV_DIMENSION_TEXTURE2D,
        };

        let address = source.as_raw() as usize;
        if let Some((_, view)) = self.input_views.iter().find(|(known, _)| *known == address) {
            return Ok(view.clone());
        }
        let desc = D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC {
            FourCC: 0,
            ViewDimension: D3D11_VPIV_DIMENSION_TEXTURE2D,
            Anonymous: D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC_0 {
                Texture2D: D3D11_TEX2D_VPIV {
                    MipSlice: 0,
                    ArraySlice: 0,
                },
            },
        };
        let mut view = None;
        // SAFETY: `desc` is initialized, and `view` is a writable out-pointer.
        unsafe {
            self.device.CreateVideoProcessorInputView(
                source,
                &self.enumerator,
                &raw const desc,
                Some(&raw mut view),
            )
        }
        .map_err(|e| format!("CreateVideoProcessorInputView failed: {e}"))?;
        let view = view.ok_or_else(|| "CreateVideoProcessorInputView returned None".to_string())?;
        if self.input_views.len() >= Self::MAX_INPUT_VIEWS {
            self.input_views.pop_front();
        }
        self.input_views.push_back((address, view.clone()));
        Ok(view)
    }
}

#[cfg(target_os = "windows")]
impl Nv12Texture {
    fn create(
        device: &windows::Win32::Graphics::Direct3D11::ID3D11Device,
        video_device: &windows::Win32::Graphics::Direct3D11::ID3D11VideoDevice,
        enumerator: &windows::Win32::Graphics::Direct3D11::ID3D11VideoProcessorEnumerator,
        (width, height): (u32, u32),
    ) -> Result<Self, String> {
        use windows::Win32::Graphics::Direct3D11::{
            D3D11_BIND_RENDER_TARGET, D3D11_TEX2D_VPOV, D3D11_TEXTURE2D_DESC, D3D11_USAGE_DEFAULT,
            D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC, D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC_0,
            D3D11_VPOV_DIMENSION_TEXTURE2D,
        };
        use windows::Win32::Graphics::Dxgi::Common::{DXGI_FORMAT_NV12, DXGI_SAMPLE_DESC};

        let desc = D3D11_TEXTURE2D_DESC {
            Width: width,
            Height: height,
            MipLevels: 1,
            ArraySize: 1,
            Format: DXGI_FORMAT_NV12,
            SampleDesc: DXGI_SAMPLE_DESC {
                Count: 1,
                Quality: 0,
            },
            Usage: D3D11_USAGE_DEFAULT,
            BindFlags: D3D11_BIND_RENDER_TARGET.0 as u32,
            CPUAccessFlags: 0,
            MiscFlags: 0,
        };
        let view_desc = D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC {
            ViewDimension: D3D11_VPOV_DIMENSION_TEXTURE2D,
            Anonymous: D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC_0 {
                Texture2D: D3D11_TEX2D_VPOV { MipSlice: 0 },
            },
        };
        let (mut texture, mut view) = (None, None);
        // SAFETY: Both descriptions are initialized, and both out-pointers are writable.
        unsafe {
            device
                .CreateTexture2D(&raw const desc, None, Some(&raw mut texture))
                .map_err(|e| format!("CreateTexture2D(NV12) failed: {e}"))?;
            let texture =
                texture.ok_or_else(|| "CreateTexture2D(NV12) returned None".to_string())?;
            video_device
                .CreateVideoProcessorOutputView(
                    &texture,
                    enumerator,
                    &raw const view_desc,
                    Some(&raw mut view),
                )
                .map_err(|e| format!("CreateVideoProcessorOutputView failed: {e}"))?;
            let view =
                view.ok_or_else(|| "CreateVideoProcessorOutputView returned None".to_string())?;
            Ok(Self { texture, view })
        }
    }
}

#[cfg(target_os = "windows")]
fn capture_clock() -> (i64, i64, i64) {
    use windows::Win32::System::Performance::{QueryPerformanceCounter, QueryPerformanceFrequency};
    let mut ticks = 0_i64;
    let mut frequency = 0_i64;
    // SAFETY: Both queries receive writable 64-bit counters.
    unsafe {
        let _ = QueryPerformanceCounter(&raw mut ticks);
        let _ = QueryPerformanceFrequency(&raw mut frequency);
    }
    (crate::backend::unix_time_us(), ticks, frequency)
}

#[cfg(target_os = "windows")]
fn captured_time(present_ticks: i64, present_100ns: i64) -> i64 {
    let (now_unix, ticks, frequency) = capture_clock();
    if frequency <= 0 {
        return now_unix;
    }
    let age_us = if present_ticks > 0 {
        i64::try_from(
            i128::from(ticks.saturating_sub(present_ticks)) * 1_000_000 / i128::from(frequency),
        )
        .unwrap_or(0)
    } else if present_100ns > 0 {
        let now_100ns = i64::try_from(i128::from(ticks) * 10_000_000 / i128::from(frequency))
            .unwrap_or(present_100ns);
        now_100ns.saturating_sub(present_100ns) / 10
    } else {
        0
    };
    now_unix.saturating_sub(age_us.max(0))
}

/// A texture that holds one captured picture. The capture uses the texture for another picture
/// only after every owner dropped it.
#[cfg(target_os = "windows")]
pub type GpuTexture = Arc<windows::Win32::Graphics::Direct3D11::ID3D11Texture2D>;

/// Captured GPU frame from DXGI Desktop Duplication or `Windows.Graphics.Capture`.
#[cfg(target_os = "windows")]
#[derive(Clone, Debug)]
pub struct CapturedGpuFrame {
    pub texture: GpuTexture,
    pub width: u32,
    pub height: u32,
    pub dirty_rects: Vec<ComputerRect>,
    pub desktop_presented: bool,
    pub captured_unix_us: i64,
    pub cursor: Option<MediaCursorUpdate>,
}

/// Outcome of one frame acquisition from DXGI Desktop Duplication or `Windows.Graphics.Capture`.
#[cfg(target_os = "windows")]
pub enum CaptureAcquireResult {
    Frame(CapturedGpuFrame),
    /// The desktop did not change.
    Timeout,
    Lost(CaptureLoss),
}

/// Classifies an error of a capture call.
#[cfg(target_os = "windows")]
fn loss_of(call: &str, error: &windows::core::Error) -> Option<CaptureLoss> {
    capture_loss(error.code().0, &format!("{call} failed: {error}"))
}

/// The loss for an error that never means a still desktop.
#[cfg(target_os = "windows")]
fn device_loss(call: &str, error: &windows::core::Error) -> CaptureLoss {
    loss_of(call, error).unwrap_or_else(|| CaptureLoss::Device(format!("{call} failed: {error}")))
}

/// Real Windows `DXGI Desktop Duplication` capturer (`IDXGIOutput1::DuplicateOutput` +
/// `AcquireNextFrame` + `GetFrameDirtyRects` + `DXGI_OUTDUPL_POINTER_SHAPE_INFO`) outputting
/// GPU `ID3D11Texture2D` frames.
#[cfg(target_os = "windows")]
pub struct NativeDxgiCapture {
    bundle: Rc<D3D11DeviceBundle>,
    duplication: windows::Win32::Graphics::Dxgi::IDXGIOutputDuplication,
    textures: TexturePool<windows::Win32::Graphics::Direct3D11::ID3D11Texture2D>,
}

#[cfg(target_os = "windows")]
impl NativeDxgiCapture {
    /// Opens a real DXGI Desktop Duplication session for `display`.
    ///
    /// # Errors
    /// Returns `CaptureLoss::Desktop` on secure-desktop/session-disconnect errors,
    /// `CaptureLoss::Pause` for a display that changed, and `CaptureLoss::Device` if this adapter
    /// cannot duplicate the display.
    pub fn open(
        bundle: Rc<D3D11DeviceBundle>,
        display: &ComputerDisplay,
    ) -> Result<Self, CaptureLoss> {
        use windows::core::Interface;
        use windows::Win32::Graphics::Dxgi::Common::DXGI_MODE_ROTATION_IDENTITY;
        use windows::Win32::Graphics::Dxgi::{IDXGIDevice, IDXGIOutput1};

        // SAFETY: Standard DXGI Desktop Duplication setup on the shared D3D11 device.
        unsafe {
            let dxgi_dev: IDXGIDevice = bundle
                .device
                .cast()
                .map_err(|e| device_loss("QueryInterface(IDXGIDevice)", &e))?;
            let adapter = dxgi_dev
                .GetAdapter()
                .map_err(|e| device_loss("IDXGIDevice::GetAdapter", &e))?;
            let monitor = NativeWgcCapture::find_hmonitor(display)?;
            let mut adapter_displays = (0..).map_while(|index| adapter.EnumOutputs(index).ok());
            let output = adapter_displays
                .find(|output| {
                    output.GetDesc().is_ok_and(|desc| {
                        desc.Monitor == monitor
                            && desc.Rotation == DXGI_MODE_ROTATION_IDENTITY
                            && desc.AttachedToDesktop.as_bool()
                    })
                })
                .ok_or_else(|| {
                    CaptureLoss::Device("the display has no output without a rotation".into())
                })?;
            let output1: IDXGIOutput1 = output
                .cast()
                .map_err(|e| device_loss("QueryInterface(IDXGIOutput1)", &e))?;
            let duplication = output1
                .DuplicateOutput(&bundle.device)
                .map_err(|e| device_loss("IDXGIOutput1::DuplicateOutput", &e))?;
            Ok(Self {
                bundle,
                duplication,
                textures: TexturePool::default(),
            })
        }
    }

    /// Acquires the next desktop frame directly on the GPU (`ID3D11Texture2D`), reading DXGI dirty
    /// rects. `capture_loss` classifies each error.
    pub fn acquire_gpu(&mut self, timeout_ms: u32) -> CaptureAcquireResult {
        use windows::core::Interface;
        use windows::Win32::Foundation::RECT;
        use windows::Win32::Graphics::Direct3D11::ID3D11Texture2D;
        use windows::Win32::Graphics::Dxgi::{
            DXGI_OUTDUPL_FRAME_INFO, DXGI_OUTDUPL_MOVE_RECT, DXGI_OUTDUPL_POINTER_SHAPE_INFO,
        };

        struct FrameReleaseGuard<'a>(&'a windows::Win32::Graphics::Dxgi::IDXGIOutputDuplication);
        impl Drop for FrameReleaseGuard<'_> {
            fn drop(&mut self) {
                // SAFETY: Paired with successful `AcquireNextFrame`.
                unsafe {
                    let _ = self.0.ReleaseFrame();
                }
            }
        }

        // SAFETY: Standard DXGI `AcquireNextFrame` -> GPU `CopyResource` -> `ReleaseFrame`.
        unsafe {
            let mut info = DXGI_OUTDUPL_FRAME_INFO::default();
            let mut res = None;
            if let Err(err) =
                self.duplication
                    .AcquireNextFrame(timeout_ms, &raw mut info, &raw mut res)
            {
                return loss_of("IDXGIOutputDuplication::AcquireNextFrame", &err)
                    .map_or(CaptureAcquireResult::Timeout, CaptureAcquireResult::Lost);
            }
            let _release_guard = FrameReleaseGuard(&self.duplication);

            let texture = res
                .ok_or_else(windows::core::Error::empty)
                .and_then(|resource| resource.cast::<ID3D11Texture2D>());
            let tex = match texture {
                Ok(texture) => texture,
                Err(e) => {
                    return CaptureAcquireResult::Lost(device_loss("the desktop picture", &e));
                }
            };

            // Read DXGI dirty rectangles when metadata is present.
            let mut dirty_rects = Vec::new();
            if info.TotalMetadataBufferSize > 0 {
                let cap =
                    (info.TotalMetadataBufferSize as usize) / std::mem::size_of::<RECT>().max(1);
                if cap > 0 && cap <= 4096 {
                    let mut buf = vec![RECT::default(); cap];
                    let mut needed = 0_u32;
                    if self
                        .duplication
                        .GetFrameDirtyRects(
                            (buf.len() * std::mem::size_of::<RECT>()) as u32,
                            buf.as_mut_ptr(),
                            &raw mut needed,
                        )
                        .is_ok()
                    {
                        let count = (needed as usize) / std::mem::size_of::<RECT>();
                        for r in &buf[..count.min(buf.len())] {
                            dirty_rects.push(ComputerRect {
                                x: f64::from(r.left),
                                y: f64::from(r.top),
                                width: f64::from((r.right - r.left).max(0)),
                                height: f64::from((r.bottom - r.top).max(0)),
                            });
                        }
                    }
                }
            }

            if info.TotalMetadataBufferSize > 0 {
                let count = info.TotalMetadataBufferSize as usize
                    / std::mem::size_of::<DXGI_OUTDUPL_MOVE_RECT>();
                if (1..=4096).contains(&count) {
                    let mut moves = vec![DXGI_OUTDUPL_MOVE_RECT::default(); count];
                    let mut needed = 0;
                    if self
                        .duplication
                        .GetFrameMoveRects(
                            (moves.len() * std::mem::size_of::<DXGI_OUTDUPL_MOVE_RECT>()) as u32,
                            moves.as_mut_ptr(),
                            &raw mut needed,
                        )
                        .is_ok()
                    {
                        let count = needed as usize / std::mem::size_of::<DXGI_OUTDUPL_MOVE_RECT>();
                        for move_rect in &moves[..count.min(moves.len())] {
                            let dest = move_rect.DestinationRect;
                            let width = f64::from(dest.right - dest.left);
                            let height = f64::from(dest.bottom - dest.top);
                            dirty_rects.extend([
                                ComputerRect {
                                    x: f64::from(move_rect.SourcePoint.x),
                                    y: f64::from(move_rect.SourcePoint.y),
                                    width,
                                    height,
                                },
                                ComputerRect {
                                    x: f64::from(dest.left),
                                    y: f64::from(dest.top),
                                    width,
                                    height,
                                },
                            ]);
                        }
                    }
                }
            }

            let mut cursor = (info.LastMouseUpdateTime != 0 || info.PointerShapeBufferSize > 0)
                .then(|| {
                    let position = info.PointerPosition;
                    MediaCursorUpdate {
                        visible: position.Visible.as_bool(),
                        x: f64::from(position.Position.x),
                        y: f64::from(position.Position.y),
                        ..Default::default()
                    }
                });
            if let Some(cursor) = &mut cursor {
                let size = info.PointerShapeBufferSize;
                if (1..=1024 * 1024).contains(&size) {
                    let mut raw = vec![0_u8; size as usize];
                    let mut written = 0;
                    let mut shape = DXGI_OUTDUPL_POINTER_SHAPE_INFO::default();
                    if self
                        .duplication
                        .GetFramePointerShape(
                            size,
                            raw.as_mut_ptr().cast(),
                            &raw mut written,
                            &raw mut shape,
                        )
                        .is_ok()
                    {
                        if let Some(image) = decode_cursor(
                            shape.Type,
                            &raw[..(written as usize).min(raw.len())],
                            shape.Width as usize,
                            shape.Height as usize,
                            shape.Pitch as usize,
                        ) {
                            cursor.rgba = image.rgba;
                            cursor.width = image.width as i32;
                            cursor.height = image.height as i32;
                            cursor.hotspot_x = shape.HotSpot.x;
                            cursor.hotspot_y = shape.HotSpot.y;
                        }
                    }
                }
            }

            let (texture, width, height) = match self.bundle.copy_to_pool(&mut self.textures, &tex)
            {
                Ok(copy) => copy,
                Err(reason) => return CaptureAcquireResult::Lost(CaptureLoss::Device(reason)),
            };
            CaptureAcquireResult::Frame(CapturedGpuFrame {
                texture,
                width,
                height,
                dirty_rects,
                // All of these values are zero when only the pointer changed.
                desktop_presented: info.LastPresentTime != 0 || info.AccumulatedFrames > 0,
                captured_unix_us: captured_time(info.LastPresentTime, 0),
                cursor,
            })
        }
    }
}

/// Real `Windows.Graphics.Capture` fallback (`IGraphicsCaptureItemInterop::CreateForMonitor` +
/// `Direct3D11CaptureFramePool::CreateFreeThreaded` + `GraphicsCaptureSession` and
/// `GraphicsCaptureItem::Closed` monitoring).
#[cfg(target_os = "windows")]
pub struct NativeWgcCapture {
    bundle: Rc<D3D11DeviceBundle>,
    item: windows::Graphics::Capture::GraphicsCaptureItem,
    frame_pool: windows::Graphics::Capture::Direct3D11CaptureFramePool,
    session: windows::Graphics::Capture::GraphicsCaptureSession,
    closed_token: i64,
    closed_flag: Arc<AtomicBool>,
    textures: TexturePool<windows::Win32::Graphics::Direct3D11::ID3D11Texture2D>,
}

#[cfg(target_os = "windows")]
impl NativeWgcCapture {
    fn find_hmonitor(
        display: &ComputerDisplay,
    ) -> Result<windows::Win32::Graphics::Gdi::HMONITOR, CaptureLoss> {
        use windows::Win32::Foundation::POINT;
        use windows::Win32::Graphics::Gdi::{
            GetMonitorInfoW, MonitorFromPoint, MONITORINFO, MONITOR_DEFAULTTONULL,
        };
        let pt = POINT {
            x: display.origin_x + (display.physical_width.max(1) / 2),
            y: display.origin_y + (display.physical_height.max(1) / 2),
        };
        // SAFETY: Pure query mapping display center point to its `HMONITOR`.
        let hmon = unsafe { MonitorFromPoint(pt, MONITOR_DEFAULTTONULL) };
        if hmon.is_invalid() {
            return Err(CaptureLoss::Pause(DISPLAY_CHANGED_MESSAGE.into()));
        }
        let mut info = MONITORINFO {
            cbSize: std::mem::size_of::<MONITORINFO>() as u32,
            ..Default::default()
        };
        // SAFETY: The monitor handle is valid and the writable MONITORINFO declares its size.
        if !unsafe { GetMonitorInfoW(hmon, &raw mut info) }.as_bool() {
            return Err(CaptureLoss::Pause(DISPLAY_CHANGED_MESSAGE.into()));
        }
        let rect = info.rcMonitor;
        if (
            rect.left,
            rect.top,
            rect.right - rect.left,
            rect.bottom - rect.top,
        ) != (
            display.origin_x,
            display.origin_y,
            display.physical_width,
            display.physical_height,
        ) {
            return Err(CaptureLoss::Pause(DISPLAY_CHANGED_MESSAGE.into()));
        }
        Ok(hmon)
    }

    /// Opens a real `Windows.Graphics.Capture` session for `display` sharing `bundle`'s D3D11 device.
    ///
    /// # Errors
    /// Returns an error for a display that changed, or if `CreateForMonitor`, the frame pool, or
    /// the session start fails.
    pub fn open(
        bundle: Rc<D3D11DeviceBundle>,
        display: &ComputerDisplay,
    ) -> Result<Self, CaptureLoss> {
        use windows::core::{factory, Interface};
        use windows::Foundation::TypedEventHandler;
        use windows::Graphics::Capture::{Direct3D11CaptureFramePool, GraphicsCaptureItem};
        use windows::Graphics::DirectX::Direct3D11::IDirect3DDevice;
        use windows::Graphics::DirectX::DirectXPixelFormat;
        use windows::Graphics::SizeInt32;
        use windows::Win32::Graphics::Dxgi::IDXGIDevice;
        use windows::Win32::System::WinRT::Direct3D11::CreateDirect3D11DeviceFromDXGIDevice;
        use windows::Win32::System::WinRT::Graphics::Capture::IGraphicsCaptureItemInterop;

        let failed = |call: &'static str| move |e: windows::core::Error| device_loss(call, &e);
        // SAFETY: Standard WinRT WGC interop + `Direct3D11CaptureFramePool::CreateFreeThreaded`.
        // The backend keeps COM initialized, which also initializes WinRT.
        unsafe {
            let hmon = Self::find_hmonitor(display)?;
            let interop = factory::<GraphicsCaptureItem, IGraphicsCaptureItemInterop>()
                .map_err(failed("the factory of GraphicsCaptureItem"))?;
            let item: GraphicsCaptureItem = interop
                .CreateForMonitor(hmon)
                .map_err(failed("IGraphicsCaptureItemInterop::CreateForMonitor"))?;

            let closed_flag = Arc::new(AtomicBool::new(false));
            let closed_c = Arc::clone(&closed_flag);
            let closed_token = item
                .Closed(&TypedEventHandler::new(move |_, _| {
                    closed_c.store(true, Ordering::SeqCst);
                    Ok(())
                }))
                .map_err(failed("the registration for GraphicsCaptureItem::Closed"))?;

            let dxgi_dev: IDXGIDevice = bundle
                .device
                .cast()
                .map_err(failed("QueryInterface(IDXGIDevice)"))?;
            let winrt_device: IDirect3DDevice = CreateDirect3D11DeviceFromDXGIDevice(&dxgi_dev)
                .and_then(|device| device.cast())
                .map_err(failed("CreateDirect3D11DeviceFromDXGIDevice"))?;

            let size = item.Size().unwrap_or(SizeInt32 {
                Width: display.physical_width.max(1),
                Height: display.physical_height.max(1),
            });
            let frame_pool = Direct3D11CaptureFramePool::CreateFreeThreaded(
                &winrt_device,
                DirectXPixelFormat::B8G8R8A8UIntNormalized,
                2,
                size,
            )
            .map_err(failed("Direct3D11CaptureFramePool::CreateFreeThreaded"))?;
            let session = frame_pool
                .CreateCaptureSession(&item)
                .map_err(failed("CreateCaptureSession"))?;
            // This API gives no shape and no position of the pointer, so only the picture can
            // show it. Desktop Duplication reports both.
            let _ = session.SetIsCursorCaptureEnabled(true);
            let _ = session.SetIsBorderRequired(false);
            session
                .StartCapture()
                .map_err(failed("GraphicsCaptureSession::StartCapture"))?;

            Ok(Self {
                bundle,
                item,
                frame_pool,
                session,
                closed_token,
                closed_flag,
                textures: TexturePool::default(),
            })
        }
    }

    /// Acquires the newest GPU `ID3D11Texture2D` frame from WGC, closing the WinRT frames cleanly.
    pub fn acquire_gpu(&mut self) -> CaptureAcquireResult {
        use windows::core::Interface;
        use windows::Win32::Graphics::Direct3D11::ID3D11Texture2D;
        use windows::Win32::System::WinRT::Direct3D11::IDirect3DDxgiInterfaceAccess;

        struct WgcFrameGuard(windows::Graphics::Capture::Direct3D11CaptureFrame);
        impl Drop for WgcFrameGuard {
            fn drop(&mut self) {
                let _ = self.0.Close();
            }
        }

        if self.closed_flag.load(Ordering::SeqCst) {
            // Windows removed the display.
            return CaptureAcquireResult::Lost(CaptureLoss::Pause(DISPLAY_CHANGED_MESSAGE.into()));
        }
        // The pool returns its oldest frame first, and only the newest one shows the present
        // desktop.
        let mut newest = None;
        loop {
            match self.frame_pool.TryGetNextFrame() {
                Ok(frame) => newest = Some(WgcFrameGuard(frame)),
                // An empty pool gives no frame and no error code.
                Err(e) if e.code().is_ok() => break,
                Err(e) => {
                    return CaptureAcquireResult::Lost(device_loss(
                        "Direct3D11CaptureFramePool::TryGetNextFrame",
                        &e,
                    ));
                }
            }
        }
        let Some(guard) = newest else {
            return CaptureAcquireResult::Timeout;
        };

        let frame = &guard.0;
        let texture = frame
            .Surface()
            .and_then(|surface| surface.cast::<IDirect3DDxgiInterfaceAccess>())
            // SAFETY: Extracts underlying D3D11 texture from the WinRT `IDirect3DSurface`.
            .and_then(|access| unsafe { access.GetInterface::<ID3D11Texture2D>() })
            .and_then(|texture| Ok((texture, frame.ContentSize()?)));
        let (tex, content) = match texture {
            Ok(texture) => texture,
            Err(e) => {
                return CaptureAcquireResult::Lost(device_loss("the captured picture", &e));
            }
        };
        match self.bundle.copy_to_pool(&mut self.textures, &tex) {
            // The texture keeps the size that the pool got at its start. The content has the
            // present size of the display, and the caller compares it with the session.
            Ok((texture, _, _)) => CaptureAcquireResult::Frame(CapturedGpuFrame {
                texture,
                width: content.Width.max(0) as u32,
                height: content.Height.max(0) as u32,
                dirty_rects: Vec::new(),
                desktop_presented: true,
                captured_unix_us: captured_time(
                    0,
                    frame
                        .SystemRelativeTime()
                        .map_or(0, |duration| duration.Duration),
                ),
                cursor: None,
            }),
            Err(reason) => CaptureAcquireResult::Lost(CaptureLoss::Device(reason)),
        }
    }
}

#[cfg(target_os = "windows")]
impl Drop for NativeWgcCapture {
    fn drop(&mut self) {
        let _ = self.item.RemoveClosed(self.closed_token);
        let _ = self.session.Close();
        let _ = self.frame_pool.Close();
    }
}

/// Unified Windows capture backend: DXGI Desktop Duplication primary, `Windows.Graphics.Capture`
/// fallback (NEVER GDI, and NEVER falling back during another desktop or after a new layout).
#[cfg(target_os = "windows")]
pub struct NativeWindowsCapture {
    pub bundle: Rc<D3D11DeviceBundle>,
    source: NativeCaptureSource,
}

#[cfg(target_os = "windows")]
enum NativeCaptureSource {
    Dxgi(NativeDxgiCapture),
    Wgc(NativeWgcCapture),
}

#[cfg(target_os = "windows")]
impl NativeWindowsCapture {
    /// Opens DXGI Desktop Duplication first, and `Windows.Graphics.Capture` only as
    /// `permit_wgc_fallback` states.
    ///
    /// # Errors
    /// Returns `CaptureLoss::Pause` when the session must pause, `CaptureLoss::Desktop` while
    /// Windows shows another desktop, or `CaptureLoss::Device` if neither DXGI nor WGC could start.
    pub fn open(display: &ComputerDisplay) -> Result<Self, CaptureLoss> {
        let bundle = Rc::new(D3D11DeviceBundle::create().map_err(CaptureLoss::Device)?);
        let source = match NativeDxgiCapture::open(Rc::clone(&bundle), display) {
            Ok(duplication) => NativeCaptureSource::Dxgi(duplication),
            Err(loss) => {
                let reason = permit_wgc_fallback(loss)?;
                let capture = NativeWgcCapture::open(Rc::clone(&bundle), display).map_err(
                    |loss| match loss {
                        CaptureLoss::Device(second) => {
                            CaptureLoss::Device(format!("{reason}. {second}"))
                        }
                        CaptureLoss::Pause(_) | CaptureLoss::Desktop(_) => loss,
                    },
                )?;
                NativeCaptureSource::Wgc(capture)
            }
        };
        Ok(Self { bundle, source })
    }

    /// Returns the next picture, and waits at most `timeout_ms` for a change of the desktop.
    pub fn acquire_gpu(&mut self, _: &CapturePermit, timeout_ms: u32) -> CaptureAcquireResult {
        match &mut self.source {
            NativeCaptureSource::Dxgi(d) => d.acquire_gpu(timeout_ms),
            NativeCaptureSource::Wgc(w) => {
                let deadline = std::time::Instant::now()
                    + std::time::Duration::from_millis(u64::from(timeout_ms));
                loop {
                    let result = w.acquire_gpu();
                    if !matches!(result, CaptureAcquireResult::Timeout)
                        || std::time::Instant::now() >= deadline
                    {
                        return result;
                    }
                    std::thread::sleep(std::time::Duration::from_millis(2));
                }
            }
        }
    }

    /// Reports whether the next picture shows the present desktop also when nobody took one for
    /// a while. `Windows.Graphics.Capture` stops when its two buffers are full, so its next
    /// pictures are then old. Desktop Duplication adds each change to one picture.
    #[must_use]
    pub const fn stays_current_without_reads(&self) -> bool {
        matches!(self.source, NativeCaptureSource::Dxgi(_))
    }

    /// Reads back a captured GPU BGRA texture into tightly packed CPU RGBA8 bytes.
    ///
    /// # Errors
    /// Returns an error if D3D11 staging texture creation or mapping fails.
    pub fn readback_rgba(
        &self,
        _: &CapturePermit,
        frame: &CapturedGpuFrame,
    ) -> Result<(Vec<u8>, u32, u32), String> {
        self.bundle.readback_bgra_to_rgba(&frame.texture)
    }
}

/// Helper building Win32 `VARIANT` values for `ICodecAPI::SetValue` (`VT_UI4` and `VT_BOOL`).
#[cfg(target_os = "windows")]
fn variant_u32(val: u32) -> windows::Win32::System::Variant::VARIANT {
    use windows::Win32::System::Variant::{VARIANT, VARIANT_0, VARIANT_0_0, VARIANT_0_0_0, VT_UI4};
    VARIANT {
        Anonymous: VARIANT_0 {
            Anonymous: std::mem::ManuallyDrop::new(VARIANT_0_0 {
                vt: VT_UI4,
                wReserved1: 0,
                wReserved2: 0,
                wReserved3: 0,
                Anonymous: VARIANT_0_0_0 { ulVal: val },
            }),
        },
    }
}

#[cfg(target_os = "windows")]
fn variant_bool(val: bool) -> windows::Win32::System::Variant::VARIANT {
    use windows::Win32::Foundation::{VARIANT_FALSE, VARIANT_TRUE};
    use windows::Win32::System::Variant::{
        VARIANT, VARIANT_0, VARIANT_0_0, VARIANT_0_0_0, VT_BOOL,
    };
    VARIANT {
        Anonymous: VARIANT_0 {
            Anonymous: std::mem::ManuallyDrop::new(VARIANT_0_0 {
                vt: VT_BOOL,
                wReserved1: 0,
                wReserved2: 0,
                wReserved3: 0,
                Anonymous: VARIANT_0_0_0 {
                    boolVal: if val { VARIANT_TRUE } else { VARIANT_FALSE },
                },
            }),
        },
    }
}

/// Makes the encoder obey `bitrate`, in bits per second.
///
/// The H.264 encoder of Windows supports both modes. An encoder that refuses both keeps its
/// default, and the output type then carries the bit rate.
#[cfg(target_os = "windows")]
fn select_rate_control(api: &windows::Win32::Media::MediaFoundation::ICodecAPI, bitrate: u32) {
    use windows::Win32::Media::MediaFoundation::{
        eAVEncCommonRateControlMode_CBR, eAVEncCommonRateControlMode_PeakConstrainedVBR,
        CODECAPI_AVEncCommonMaxBitRate, CODECAPI_AVEncCommonMeanBitRate,
        CODECAPI_AVEncCommonRateControlMode,
    };

    let bitrate = variant_u32(bitrate);
    for mode in [
        eAVEncCommonRateControlMode_CBR,
        eAVEncCommonRateControlMode_PeakConstrainedVBR,
    ] {
        let value = variant_u32(mode.0 as u32);
        // SAFETY: Each call reads one initialized VARIANT of a scalar type.
        unsafe {
            if api
                .SetValue(&CODECAPI_AVEncCommonRateControlMode, &raw const value)
                .is_ok()
            {
                if mode == eAVEncCommonRateControlMode_PeakConstrainedVBR {
                    let _ = api.SetValue(&CODECAPI_AVEncCommonMaxBitRate, &raw const bitrate);
                }
                break;
            }
        }
    }
    // SAFETY: As above.
    unsafe {
        let _ = api.SetValue(&CODECAPI_AVEncCommonMeanBitRate, &raw const bitrate);
    }
}

#[cfg(target_os = "windows")]
struct RealMfEncoderOps {
    mft: windows::Win32::Media::MediaFoundation::IMFTransform,
    events: Option<windows::Win32::Media::MediaFoundation::IMFMediaEventGenerator>,
    codec_api: Option<windows::Win32::Media::MediaFoundation::ICodecAPI>,
    bundle: Option<Rc<D3D11DeviceBundle>>,
    d3d11_aware: bool,
    mft_provides_samples: bool,
    output_buf_size: u32,
    codec: MediaCodec,
    width: usize,
    height: usize,
    fps: u32,
    frame_index: i64,
    /// Each texture stays here until the encoder returned its output, so that the capture never
    /// writes a later picture into a texture that the encoder can still read.
    accepted: EncoderInputs<Option<Arc<Nv12Texture>>>,
    /// The fields drop in their order. The encoder and its bundle end before the activation
    /// object, and Media Foundation ends last.
    _activation: MftActivation,
    _mf: MfSessionGuard,
}

/// The object that activated an encoder. Its drop shuts the encoder down, which releases the
/// session of the GPU. A GPU permits only a few sessions at the same time.
#[cfg(target_os = "windows")]
struct MftActivation(windows::Win32::Media::MediaFoundation::IMFActivate);

#[cfg(target_os = "windows")]
impl Drop for MftActivation {
    fn drop(&mut self) {
        // SAFETY: Media Foundation still runs, because its guard drops later.
        unsafe {
            let _ = self.0.ShutdownObject();
        }
    }
}

/// Reports whether an encoder allocates its output samples itself.
#[cfg(target_os = "windows")]
const fn provides_samples(
    info: &windows::Win32::Media::MediaFoundation::MFT_OUTPUT_STREAM_INFO,
) -> bool {
    use windows::Win32::Media::MediaFoundation::{
        MFT_OUTPUT_STREAM_CAN_PROVIDE_SAMPLES, MFT_OUTPUT_STREAM_PROVIDES_SAMPLES,
    };
    let either = MFT_OUTPUT_STREAM_PROVIDES_SAMPLES.0 | MFT_OUTPUT_STREAM_CAN_PROVIDE_SAMPLES.0;
    info.dwFlags & either as u32 != 0
}

/// States in a type of an encoder which colors its pictures have, so that a player applies the
/// matrix of `rgba_to_nv12`. Without the statement, a player guesses the matrix from the size.
#[cfg(target_os = "windows")]
fn describe_colors(
    media_type: &windows::Win32::Media::MediaFoundation::IMFMediaType,
) -> windows::core::Result<()> {
    use windows::Win32::Media::MediaFoundation::{
        MFNominalRange_16_235, MFVideoPrimaries_BT709, MFVideoTransFunc_709,
        MFVideoTransferMatrix_BT709, MF_MT_TRANSFER_FUNCTION, MF_MT_VIDEO_NOMINAL_RANGE,
        MF_MT_VIDEO_PRIMARIES, MF_MT_YUV_MATRIX,
    };

    // SAFETY: Each call sets an attribute of a valid media type.
    unsafe {
        media_type.SetUINT32(&MF_MT_VIDEO_PRIMARIES, MFVideoPrimaries_BT709.0 as u32)?;
        media_type.SetUINT32(&MF_MT_TRANSFER_FUNCTION, MFVideoTransFunc_709.0 as u32)?;
        media_type.SetUINT32(&MF_MT_YUV_MATRIX, MFVideoTransferMatrix_BT709.0 as u32)?;
        media_type.SetUINT32(&MF_MT_VIDEO_NOMINAL_RANGE, MFNominalRange_16_235.0 as u32)
    }
}

#[cfg(target_os = "windows")]
enum MfInputSurface {
    GpuBgra(GpuTexture),
    /// The NV12 pixels in the size of the encoder.
    CpuNv12(Vec<u8>),
}

#[cfg(target_os = "windows")]
impl RealMfEncoderOps {
    fn codec_subtype(codec: MediaCodec) -> Result<windows::core::GUID, String> {
        use windows::Win32::Media::MediaFoundation::{MFVideoFormat_AV1, MFVideoFormat_H264};
        match codec {
            MediaCodec::H264 | MediaCodec::H264ConstrainedBaseline => Ok(MFVideoFormat_H264),
            MediaCodec::Av1 => Ok(MFVideoFormat_AV1),
            // The HEVC encoder of Media Foundation makes only 4:2:0 video, so it cannot serve
            // `Hevc444`.
            other => Err(format!(
                "unsupported Media Foundation video codec: {other:?}"
            )),
        }
    }

    /// Opens the first encoder from the position `first_encoder` on that accepts the picture, and
    /// returns it with its position in `enum_encoders`.
    fn open(
        codec: MediaCodec,
        width: usize,
        height: usize,
        fps: u32,
        bitrate_kbps: u32,
        bundle: Option<Rc<D3D11DeviceBundle>>,
        first_encoder: usize,
    ) -> Result<(usize, Self), String> {
        use windows::core::Interface;
        use windows::Win32::Media::MediaFoundation::{
            CODECAPI_AVEncMPVDefaultBPictureCount, CODECAPI_AVEncMPVGOPSize,
            CODECAPI_AVLowLatencyMode, ICodecAPI, IMFMediaEventGenerator, IMFTransform,
            MFCreateMediaType, MFMediaType_Video, MFVideoFormat_NV12, MFT_ENUM_FLAG_ASYNCMFT,
            MFT_ENUM_FLAG_HARDWARE, MFT_ENUM_FLAG_SYNCMFT, MFT_MESSAGE_NOTIFY_BEGIN_STREAMING,
            MFT_MESSAGE_NOTIFY_START_OF_STREAM, MFT_MESSAGE_SET_D3D_MANAGER, MF_MT_AVG_BITRATE,
            MF_MT_FRAME_RATE, MF_MT_FRAME_SIZE, MF_MT_INTERLACE_MODE, MF_MT_MAJOR_TYPE,
            MF_MT_MPEG2_PROFILE, MF_MT_SUBTYPE, MF_SA_D3D11_AWARE, MF_TRANSFORM_ASYNC,
            MF_TRANSFORM_ASYNC_UNLOCK,
        };

        let subtype = Self::codec_subtype(codec)?;
        let mf = MfSessionGuard::start()?;
        let (w, h) = encoder_dimensions(width, height);
        let safe_fps = fps.clamp(1, 60);
        let avg_bitrate = bitrate_kbps.max(250) * 1000;
        let pack_u64 = |hi: u32, lo: u32| (u64::from(hi) << 32) | u64::from(lo);

        // SAFETY: Standard Media Foundation hardware/async MFT discovery, D3D11 binding, and setup.
        unsafe {
            let arr = enum_encoders(
                subtype,
                MFT_ENUM_FLAG_HARDWARE | MFT_ENUM_FLAG_ASYNCMFT | MFT_ENUM_FLAG_SYNCMFT,
            )?;
            if arr.as_slice().is_empty() {
                return Err(format!(
                    "no Media Foundation encoder MFT available for {codec:?}"
                ));
            }

            // Try each candidate MFT in sorted preference order (HW async/sync first).
            let mut last_err = String::from("no candidate MFT succeeded");
            for (position, act_opt) in arr.as_slice().iter().enumerate().skip(first_encoder) {
                let Some(act) = act_opt.as_ref() else {
                    continue;
                };
                let mft = match act.ActivateObject::<IMFTransform>() {
                    Ok(m) => m,
                    Err(e) => {
                        last_err = format!("IMFActivate::ActivateObject failed: {e}");
                        continue;
                    }
                };
                // Each `continue` below shuts the abandoned candidate down.
                let activation = MftActivation(act.clone());

                // 1. Unlock asynchronous hardware MFTs explicitly (`MF_TRANSFORM_ASYNC_UNLOCK`).
                let mut is_async = false;
                let mut d3d11_aware = false;
                if let Ok(attrs) = mft.GetAttributes() {
                    if attrs.GetUINT32(&MF_TRANSFORM_ASYNC).unwrap_or(0) != 0 {
                        if let Err(e) = attrs.SetUINT32(&MF_TRANSFORM_ASYNC_UNLOCK, 1) {
                            last_err = format!("MF_TRANSFORM_ASYNC_UNLOCK failed: {e}");
                            continue;
                        }
                        is_async = true;
                    }
                    d3d11_aware = attrs.GetUINT32(&MF_SA_D3D11_AWARE).unwrap_or(0) != 0;
                }

                // 2. Bind `IMFDXGIDeviceManager` when the MFT is D3D11-aware and a bundle is provided.
                if d3d11_aware {
                    if let Some(ref b) = bundle {
                        let raw_mgr = b.dxgi_manager.as_raw() as usize;
                        if mft
                            .ProcessMessage(MFT_MESSAGE_SET_D3D_MANAGER, raw_mgr)
                            .is_err()
                        {
                            d3d11_aware = false;
                        }
                    } else {
                        d3d11_aware = false;
                    }
                }

                let events = if is_async {
                    match mft.cast::<IMFMediaEventGenerator>() {
                        Ok(ev) => Some(ev),
                        Err(e) => {
                            last_err = format!("async MFT lacks IMFMediaEventGenerator: {e}");
                            continue;
                        }
                    }
                } else {
                    None
                };

                // 3. Configure low-latency zero-B-frame properties via `ICodecAPI` when supported.
                // The H.264 encoder reads the number of B-frames only before `SetOutputType`.
                let codec_api = mft.cast::<ICodecAPI>().ok();
                if let Some(ref api) = codec_api {
                    let low_lat = variant_bool(true);
                    let _ = api.SetValue(&CODECAPI_AVLowLatencyMode, &raw const low_lat);
                    let zero_b = variant_u32(0);
                    let _ = api.SetValue(&CODECAPI_AVEncMPVDefaultBPictureCount, &raw const zero_b);
                    select_rate_control(api, avg_bitrate);
                    let gop = variant_u32(safe_fps.saturating_mul(10).max(30));
                    let _ = api.SetValue(&CODECAPI_AVEncMPVGOPSize, &raw const gop);
                }

                // 4. Configure output media type with checked profile validation.
                let out_type = match MFCreateMediaType() {
                    Ok(t) => t,
                    Err(e) => {
                        last_err = format!("MFCreateMediaType(out) failed: {e}");
                        continue;
                    }
                };
                if let Err(e) = out_type
                    .SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video)
                    .and_then(|()| out_type.SetGUID(&MF_MT_SUBTYPE, &raw const subtype))
                    .and_then(|()| out_type.SetUINT32(&MF_MT_AVG_BITRATE, avg_bitrate))
                    .and_then(|()| out_type.SetUINT32(&MF_MT_INTERLACE_MODE, 2))
                    .and_then(|()| {
                        out_type.SetUINT64(&MF_MT_FRAME_SIZE, pack_u64(w as u32, h as u32))
                    })
                    .and_then(|()| out_type.SetUINT64(&MF_MT_FRAME_RATE, pack_u64(safe_fps, 1)))
                    .and_then(|()| describe_colors(&out_type))
                {
                    last_err = format!("configure output media type failed: {e}");
                    continue;
                }

                let out_type_res = if codec == MediaCodec::H264ConstrainedBaseline {
                    // Constrained Baseline (256) with Base (66) fallback — check every Result!
                    out_type
                        .SetUINT32(&MF_MT_MPEG2_PROFILE, 256)
                        .and_then(|()| mft.SetOutputType(0, &out_type, 0))
                        .or_else(|_| {
                            out_type
                                .SetUINT32(&MF_MT_MPEG2_PROFILE, 66)
                                .and_then(|()| mft.SetOutputType(0, &out_type, 0))
                        })
                } else if codec == MediaCodec::H264 {
                    // Try Main profile (77) first, then Constrained/Base profile (66) — check every Result!
                    out_type
                        .SetUINT32(&MF_MT_MPEG2_PROFILE, 77)
                        .and_then(|()| mft.SetOutputType(0, &out_type, 0))
                        .or_else(|_| {
                            out_type
                                .SetUINT32(&MF_MT_MPEG2_PROFILE, 66)
                                .and_then(|()| mft.SetOutputType(0, &out_type, 0))
                        })
                } else {
                    mft.SetOutputType(0, &out_type, 0)
                };
                if let Err(e) = out_type_res {
                    last_err = format!("MFT SetOutputType({codec:?}) failed: {e}");
                    continue;
                }

                // 5. Configure input media type (NV12).
                let in_type = match MFCreateMediaType() {
                    Ok(t) => t,
                    Err(e) => {
                        last_err = format!("MFCreateMediaType(in) failed: {e}");
                        continue;
                    }
                };
                if let Err(e) = in_type
                    .SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video)
                    .and_then(|()| in_type.SetGUID(&MF_MT_SUBTYPE, &MFVideoFormat_NV12))
                    .and_then(|()| in_type.SetUINT32(&MF_MT_INTERLACE_MODE, 2))
                    .and_then(|()| {
                        in_type.SetUINT64(&MF_MT_FRAME_SIZE, pack_u64(w as u32, h as u32))
                    })
                    .and_then(|()| in_type.SetUINT64(&MF_MT_FRAME_RATE, pack_u64(safe_fps, 1)))
                    .and_then(|()| describe_colors(&in_type))
                    .and_then(|()| mft.SetInputType(0, &in_type, 0))
                {
                    last_err = format!("MFT SetInputType(NV12) failed: {e}");
                    continue;
                }

                // 6. Start streaming and inspect `GetOutputStreamInfo` sample ownership flags.
                if let Err(e) = mft.ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0) {
                    last_err = format!("MFT_MESSAGE_NOTIFY_BEGIN_STREAMING failed: {e}");
                    continue;
                }
                if let Err(e) = mft.ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0) {
                    last_err = format!("MFT_MESSAGE_NOTIFY_START_OF_STREAM failed: {e}");
                    continue;
                }
                let stream_info = match mft.GetOutputStreamInfo(0) {
                    Ok(si) => si,
                    Err(e) => {
                        last_err = format!("MFT GetOutputStreamInfo failed: {e}");
                        continue;
                    }
                };
                let encoder = Self {
                    mft_provides_samples: provides_samples(&stream_info),
                    mft,
                    events,
                    codec_api,
                    bundle,
                    d3d11_aware,
                    output_buf_size: stream_info.cbSize.max(65_536),
                    codec,
                    width: w,
                    height: h,
                    fps: safe_fps,
                    frame_index: 0,
                    accepted: EncoderInputs::default(),
                    _activation: activation,
                    _mf: mf,
                };
                return Ok((position, encoder));
            }
            Err(last_err)
        }
    }
}

#[cfg(target_os = "windows")]
impl RealMfEncoderOps {
    /// The duration of a picture in units of 100 ns.
    fn frame_duration(&self) -> i64 {
        10_000_000 / i64::from(self.fps.max(1))
    }

    /// Wraps an input into a sample. The GPU converts a texture when the encoder reads textures,
    /// and the CPU converts it otherwise. The second value is the texture of the sample, which
    /// must stay unchanged until the encoder returns the output.
    fn create_input_sample(
        &self,
        surface: &MfInputSurface,
        presentation_time: i64,
    ) -> Result<
        (
            windows::Win32::Media::MediaFoundation::IMFSample,
            Option<Arc<Nv12Texture>>,
        ),
        String,
    > {
        use windows::core::Interface;
        use windows::Win32::Graphics::Direct3D11::ID3D11Texture2D;
        use windows::Win32::Media::MediaFoundation::{MFCreateDXGISurfaceBuffer, MFCreateSample};

        let size = (self.width, self.height);
        // SAFETY: Builds an `MFCreateDXGISurfaceBuffer` NV12 GPU sample or a CPU NV12 memory buffer.
        unsafe {
            let (buffer, texture) = match surface {
                MfInputSurface::CpuNv12(nv12) => (create_mf_nv12_memory_buffer(nv12)?, None),
                MfInputSurface::GpuBgra(texture) => {
                    let bundle = self
                        .bundle
                        .as_ref()
                        .ok_or_else(|| "D3D11 bundle missing for GPU surface input".to_string())?;
                    let converted = if self.d3d11_aware {
                        bundle.convert_bgra_texture_to_nv12(texture, (size.0 as u32, size.1 as u32))
                    } else {
                        None
                    };
                    if let Some(nv12) = converted {
                        let buffer = MFCreateDXGISurfaceBuffer(
                            &ID3D11Texture2D::IID,
                            &nv12.texture,
                            0,
                            false,
                        )
                        .map_err(|e| format!("MFCreateDXGISurfaceBuffer failed: {e}"))?;
                        (buffer, Some(nv12))
                    } else {
                        let (rgba, width, height) = bundle.readback_bgra_to_rgba(texture)?;
                        let source_size = (width as usize, height as usize);
                        let nv12 = rgba_to_nv12(&rgba, source_size, size);
                        (create_mf_nv12_memory_buffer(&nv12)?, None)
                    }
                }
            };
            let sample = MFCreateSample().map_err(|e| format!("MFCreateSample failed: {e}"))?;
            sample
                .AddBuffer(&buffer)
                .and_then(|()| sample.SetSampleTime(presentation_time))
                .and_then(|()| sample.SetSampleDuration(self.frame_duration()))
                .map_err(|e| format!("the input sample failed: {e}"))?;
            Ok((sample, texture))
        }
    }
}

#[cfg(target_os = "windows")]
impl MftOps for RealMfEncoderOps {
    type Input = (MfInputSurface, i64);
    type Output = MediaVideoFrame;

    fn is_async(&self) -> bool {
        self.events.is_some()
    }

    fn poll_event(&mut self) -> Result<Option<MftEvent>, String> {
        use windows::Win32::Media::MediaFoundation::{
            MEError, METransformDrainComplete, METransformHaveOutput, METransformNeedInput,
            MF_EVENT_FLAG_NO_WAIT, MF_E_NO_EVENTS_AVAILABLE,
        };
        let Some(ref ev_gen) = self.events else {
            return Ok(None);
        };
        // SAFETY: Non-blocking `IMFMediaEventGenerator::GetEvent(MF_EVENT_FLAG_NO_WAIT)`.
        unsafe {
            match ev_gen.GetEvent(MF_EVENT_FLAG_NO_WAIT) {
                Ok(ev) => {
                    let ty = ev
                        .GetType()
                        .map_err(|e| format!("IMFMediaEvent::GetType failed: {e}"))?;
                    if ty == METransformNeedInput.0 as u32 {
                        Ok(Some(MftEvent::NeedInput))
                    } else if ty == METransformHaveOutput.0 as u32 {
                        Ok(Some(MftEvent::HaveOutput))
                    } else if ty == METransformDrainComplete.0 as u32 {
                        Ok(Some(MftEvent::DrainComplete))
                    } else if ty == MEError.0 as u32 {
                        let status = ev
                            .GetStatus()
                            .map_err(|e| format!("IMFMediaEvent::GetStatus failed: {e}"))?;
                        Ok(Some(MftEvent::Failed(status.0)))
                    } else {
                        Ok(Some(MftEvent::Other(ty as i32)))
                    }
                }
                Err(e) if e.code() == MF_E_NO_EVENTS_AVAILABLE => Ok(None),
                Err(e) => Err(format!("IMFMediaEventGenerator::GetEvent failed: {e}")),
            }
        }
    }

    fn process_input(&mut self, input: Self::Input) -> Result<(), MftInputError<Self::Input>> {
        use windows::Win32::Media::MediaFoundation::MF_E_NOTACCEPTING;

        let presentation_time = self.frame_index * self.frame_duration();
        let (sample, texture) = self
            .create_input_sample(&input.0, presentation_time)
            .map_err(MftInputError::Fatal)?;
        // SAFETY: `sample` holds one NV12 picture in the type that `open` negotiated.
        match unsafe { self.mft.ProcessInput(0, &sample, 0) } {
            Ok(()) => {
                self.frame_index += 1;
                self.accepted.accepted(presentation_time, input.1, texture);
                Ok(())
            }
            Err(e) if e.code() == MF_E_NOTACCEPTING => Err(MftInputError::NotAccepting(input)),
            Err(e) => Err(MftInputError::Fatal(format!(
                "MFT ProcessInput failed: {e}"
            ))),
        }
    }

    fn process_output(&mut self) -> Result<MftOutputOutcome<Self::Output>, String> {
        use windows::Win32::Media::MediaFoundation::{
            MFCreateMemoryBuffer, MFCreateSample, MFSampleExtension_CleanPoint,
            MFT_OUTPUT_DATA_BUFFER, MF_E_TRANSFORM_NEED_MORE_INPUT, MF_E_TRANSFORM_STREAM_CHANGE,
        };

        // SAFETY: Standard Media Foundation `ProcessOutput` respecting `mft_provides_samples`.
        unsafe {
            let prealloc = if self.mft_provides_samples {
                None
            } else {
                let s = MFCreateSample().map_err(|e| format!("MFCreateSample(out) failed: {e}"))?;
                let b = MFCreateMemoryBuffer(self.output_buf_size)
                    .map_err(|e| format!("MFCreateMemoryBuffer(out) failed: {e}"))?;
                s.AddBuffer(&b)
                    .map_err(|e| format!("IMFSample::AddBuffer(out) failed: {e}"))?;
                Some(s)
            };

            let mut out_data = [MFT_OUTPUT_DATA_BUFFER {
                dwStreamID: 0,
                pSample: std::mem::ManuallyDrop::new(prealloc),
                dwStatus: 0,
                pEvents: std::mem::ManuallyDrop::new(None),
            }];
            let mut status = 0_u32;
            let res = self.mft.ProcessOutput(0, &mut out_data, &raw mut status);
            let sample_opt = std::mem::ManuallyDrop::take(&mut out_data[0].pSample);
            let _ = std::mem::ManuallyDrop::take(&mut out_data[0].pEvents);

            match res {
                Ok(()) => {}
                Err(e) if e.code() == MF_E_TRANSFORM_NEED_MORE_INPUT => {
                    return Ok(MftOutputOutcome::NeedMoreInput);
                }
                Err(e) if e.code() == MF_E_TRANSFORM_STREAM_CHANGE => {
                    return Ok(MftOutputOutcome::StreamChange);
                }
                Err(e) => return Err(format!("MFT ProcessOutput failed: {e}")),
            }

            let Some(sample) = sample_opt else {
                return Ok(MftOutputOutcome::NeedMoreInput);
            };
            let clean_point = sample.GetUINT32(&MFSampleExtension_CleanPoint).unwrap_or(0) != 0;
            let contig = sample
                .ConvertToContiguousBuffer()
                .map_err(|e| format!("ConvertToContiguousBuffer failed: {e}"))?;
            let mut out_ptr = std::ptr::null_mut();
            let mut cur_len = 0_u32;
            contig
                .Lock(&raw mut out_ptr, None, Some(&raw mut cur_len))
                .map_err(|e| format!("IMFMediaBuffer::Lock failed: {e}"))?;
            let data = if !out_ptr.is_null() && cur_len > 0 {
                std::slice::from_raw_parts(out_ptr, cur_len as usize).to_vec()
            } else {
                Vec::new()
            };
            let _ = contig.Unlock();
            if data.is_empty() {
                return Ok(MftOutputOutcome::NeedMoreInput);
            }
            let (data, codec_config) = with_codec_config(self.codec, data);
            let keyframe = clean_point || !codec_config.is_empty();
            Ok(MftOutputOutcome::Sample(MediaVideoFrame {
                captured_unix_us: sample
                    .GetSampleTime()
                    // An encoder can round the time in its own unit.
                    .map_or(0, |time| {
                        self.accepted.returned(time + self.frame_duration() / 2)
                    }),
                codec: self.codec as i32,
                keyframe,
                encoded_width: self.width as i32,
                encoded_height: self.height as i32,
                source_width: self.width as i32,
                source_height: self.height as i32,
                data,
                codec_config,
                ..Default::default()
            }))
        }
    }

    fn renegotiate_output_type(&mut self) -> Result<(), String> {
        // SAFETY: Re-applies the MFT's updated output media type after `MF_E_TRANSFORM_STREAM_CHANGE`.
        unsafe {
            let new_type = self
                .mft
                .GetOutputAvailableType(0, 0)
                .map_err(|e| format!("GetOutputAvailableType failed: {e}"))?;
            self.mft
                .SetOutputType(0, &new_type, 0)
                .map_err(|e| format!("SetOutputType(stream change) failed: {e}"))?;
            let info = self
                .mft
                .GetOutputStreamInfo(0)
                .map_err(|e| format!("GetOutputStreamInfo(stream change) failed: {e}"))?;
            self.mft_provides_samples = provides_samples(&info);
            self.output_buf_size = info.cbSize.max(65_536);
            Ok(())
        }
    }

    fn send_message(&mut self, msg: MftControlMessage) -> Result<(), String> {
        use windows::Win32::Media::MediaFoundation::{
            MFT_MESSAGE_COMMAND_DRAIN, MFT_MESSAGE_NOTIFY_END_OF_STREAM,
            MFT_MESSAGE_NOTIFY_END_STREAMING,
        };
        let raw_msg = match msg {
            MftControlMessage::Drain => MFT_MESSAGE_COMMAND_DRAIN,
            MftControlMessage::NotifyEndOfStream => MFT_MESSAGE_NOTIFY_END_OF_STREAM,
            MftControlMessage::NotifyEndStreaming => MFT_MESSAGE_NOTIFY_END_STREAMING,
        };
        // SAFETY: Standard Media Foundation control message.
        unsafe {
            self.mft
                .ProcessMessage(raw_msg, 0)
                .map_err(|e| format!("MFT ProcessMessage({msg:?}) failed: {e}"))
        }
    }

    fn force_keyframe(&mut self) -> Result<(), String> {
        use windows::Win32::Media::MediaFoundation::CODECAPI_AVEncVideoForceKeyFrame;
        if let Some(ref api) = self.codec_api {
            let v = variant_u32(1);
            // SAFETY: Requests an immediate IDR keyframe via `ICodecAPI`.
            unsafe {
                let _ = api.SetValue(&CODECAPI_AVEncVideoForceKeyFrame, &raw const v);
            }
        }
        Ok(())
    }
}

#[cfg(target_os = "windows")]
unsafe fn create_mf_nv12_memory_buffer(
    nv12: &[u8],
) -> Result<windows::Win32::Media::MediaFoundation::IMFMediaBuffer, String> {
    use windows::Win32::Media::MediaFoundation::MFCreateMemoryBuffer;
    // SAFETY: Caller invokes inside MF session; locks, copies `nv12`, unlocks, sets current length.
    unsafe {
        let in_buf = MFCreateMemoryBuffer(nv12.len() as u32)
            .map_err(|e| format!("MFCreateMemoryBuffer(in) failed: {e}"))?;
        let mut ptr = std::ptr::null_mut();
        in_buf
            .Lock(&raw mut ptr, None, None)
            .map_err(|e| format!("IMFMediaBuffer::Lock(in) failed: {e}"))?;
        std::ptr::copy_nonoverlapping(nv12.as_ptr(), ptr, nv12.len());
        let _ = in_buf.Unlock();
        in_buf
            .SetCurrentLength(nv12.len() as u32)
            .map_err(|e| format!("SetCurrentLength(in) failed: {e}"))?;
        Ok(in_buf)
    }
}

/// Real Media Foundation hardware/async/sync `IMFTransform` video encoder supporting H.264
/// and AV1 with `IMFDXGIDeviceManager` GPU input and automatic drain on `Drop`.
#[cfg(target_os = "windows")]
pub struct NativeMfVideoEncoder {
    driver: MfMftDriver<RealMfEncoderOps>,
    width: usize,
    height: usize,
    /// `encode_rgba_now` already returned a frame.
    returned_a_frame: bool,
}

/// How long `encode_rgba_now` waits for a frame, and `finish` for the last ones. The wait blocks the
/// backend thread. A hardware encoder allocates its resources with the first frame.
#[cfg(target_os = "windows")]
const FRAME_LIMIT: std::time::Duration = std::time::Duration::from_millis(100);
#[cfg(target_os = "windows")]
const FIRST_FRAME_LIMIT: std::time::Duration = std::time::Duration::from_millis(500);

/// The picture size of an encoder for a source size. NV12 needs even sides, and a hardware
/// encoder refuses a tiny picture.
#[must_use]
pub fn encoder_dimensions(width: usize, height: usize) -> (usize, usize) {
    ((width & !1).max(16), (height & !1).max(16))
}

#[cfg(target_os = "windows")]
impl NativeMfVideoEncoder {
    /// Opens a real Media Foundation encoder MFT with optional `D3D11DeviceBundle` for
    /// `IMFDXGIDeviceManager` hardware encoding. It skips the encoders before the position
    /// `first_encoder`, and returns the position of the one that it opened.
    ///
    /// # Errors
    /// Returns an error if no compatible MFT can be activated or configured.
    pub fn open(
        codec: MediaCodec,
        width: usize,
        height: usize,
        fps: u32,
        bitrate_kbps: u32,
        bundle: Option<Rc<D3D11DeviceBundle>>,
        first_encoder: usize,
    ) -> Result<(usize, Self), String> {
        let (position, ops) = RealMfEncoderOps::open(
            codec,
            width,
            height,
            fps,
            bitrate_kbps,
            bundle,
            first_encoder,
        )?;
        let dims = (ops.width, ops.height);
        let encoder = Self {
            driver: MfMftDriver::new(ops),
            width: dims.0,
            height: dims.1,
            returned_a_frame: false,
        };
        Ok((position, encoder))
    }

    #[must_use]
    pub const fn dimensions(&self) -> (usize, usize) {
        (self.width, self.height)
    }

    /// Encodes one GPU BGRA `ID3D11Texture2D` frame via `IMFDXGIDeviceManager` / GPU NV12.
    ///
    /// The frame has the time `captured_unix_us`, which its output returns. An asynchronous
    /// encoder returns that output from a later call of an `encode` function or of `collect`.
    ///
    /// # Errors
    /// Returns an error if the encoder cannot submit the captured GPU frame.
    pub fn encode_gpu_texture_at(
        &mut self,
        texture: GpuTexture,
        force_keyframe: bool,
        captured_unix_us: i64,
    ) -> Result<Vec<MediaVideoFrame>, String> {
        self.driver.submit(
            (MfInputSurface::GpuBgra(texture), captured_unix_us),
            force_keyframe,
        )
    }

    /// Encodes one CPU RGBA8 frame of `size`, such as a frame for a smaller viewer.
    /// The output returns as from `encode_gpu_texture_at`.
    ///
    /// # Errors
    /// Returns an error if the encoder cannot submit the captured RGBA frame.
    pub fn encode_rgba_at(
        &mut self,
        rgba: &[u8],
        size: (u32, u32),
        force_keyframe: bool,
        captured_unix_us: i64,
    ) -> Result<Vec<MediaVideoFrame>, String> {
        let input = self.cpu_input(rgba, size, captured_unix_us);
        self.driver.submit(input, force_keyframe)
    }

    /// Returns the outputs that an asynchronous encoder completed since the last call.
    ///
    /// # Errors
    /// Returns an error if the encoder fails.
    pub fn collect(&mut self) -> Result<Vec<MediaVideoFrame>, String> {
        self.driver.collect()
    }

    /// Reports whether the next frame becomes a keyframe, because it replaces a frame that the
    /// encoder did not take yet and that has to be one.
    #[must_use]
    pub fn has_waiting_keyframe(&self) -> bool {
        self.driver.has_waiting_keyframe()
    }

    /// Encodes one RGBA8 frame of `size`, and waits for its output. Use it only for an encoder
    /// that gets all its frames from this function.
    ///
    /// # Errors
    /// Returns an error if the encoder fails or takes too long. Then drop the encoder, because
    /// its next output would belong to this frame.
    pub fn encode_rgba_now(
        &mut self,
        rgba: &[u8],
        size: (u32, u32),
        force_keyframe: bool,
    ) -> Result<MediaVideoFrame, String> {
        let limit = if std::mem::replace(&mut self.returned_a_frame, true) {
            FRAME_LIMIT
        } else {
            FIRST_FRAME_LIMIT
        };
        let deadline = std::time::Instant::now() + limit;
        let input = self.cpu_input(rgba, size, 0);
        self.driver.submit_and_wait(input, force_keyframe, || {
            // The event queue of the encoder has no wait with a time limit.
            std::thread::sleep(std::time::Duration::from_millis(1));
            std::time::Instant::now() < deadline
        })
    }

    /// Returns the frames that the encoder still holds, and ends it. Waits up to `FRAME_LIMIT`.
    ///
    /// # Errors
    /// Returns an error if the encoder fails.
    pub fn finish(&mut self) -> Result<Vec<MediaVideoFrame>, String> {
        let deadline = std::time::Instant::now() + FRAME_LIMIT;
        self.driver.finish(|| {
            // As in `encode_rgba_now`.
            std::thread::sleep(std::time::Duration::from_millis(1));
            std::time::Instant::now() < deadline
        })
    }

    fn cpu_input(
        &self,
        rgba: &[u8],
        (width, height): (u32, u32),
        captured_unix_us: i64,
    ) -> (MfInputSurface, i64) {
        let nv12 = rgba_to_nv12(
            rgba,
            (width as usize, height as usize),
            (self.width, self.height),
        );
        (MfInputSurface::CpuNv12(nv12), captured_unix_us)
    }
}

#[cfg(target_os = "windows")]
impl Drop for NativeMfVideoEncoder {
    fn drop(&mut self) {
        // Nobody takes the outputs any more.
        let _ = self.driver.drain(|| false);
    }
}

/// The part of a decoded picture that holds the image, in pixels.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
struct ImageArea {
    left: usize,
    top: usize,
    width: usize,
    height: usize,
}

impl ImageArea {
    /// Reads the value of `MF_MT_MINIMUM_DISPLAY_APERTURE`, an `MFVideoArea`. H.264 codes complete
    /// blocks of 16 pixels, so a picture of 1080 lines has 1088, and the last 8 are invalid.
    ///
    /// Returns the complete picture without a value, or when the value does not fit the picture.
    fn of(aperture: Option<[u8; 16]>, (width, height): (u32, u32)) -> Self {
        let complete = Self {
            left: 0,
            top: 0,
            width: width as usize,
            height: height as usize,
        };
        let Some(bytes) = aperture else {
            return complete;
        };
        // Each offset has a fraction before its whole number. The size follows them.
        let offset = |index: usize| i16::from_le_bytes([bytes[index + 2], bytes[index + 3]]);
        let size = |index: usize| i32::from_le_bytes([0, 1, 2, 3].map(|byte| bytes[index + byte]));
        let checked = |offset: i16, size: i32, limit: u32| {
            let (offset, size) = (u32::try_from(offset).ok()?, u32::try_from(size).ok()?);
            let fits = size > 0 && offset.checked_add(size)? <= limit;
            fits.then_some((offset as usize, size as usize))
        };
        checked(offset(0), size(8), width)
            .zip(checked(offset(4), size(12), height))
            .map_or(complete, |((left, width), (top, height))| Self {
                left,
                top,
                width,
                height,
            })
    }

    /// Returns the image of an RGBA picture with rows of `row_width` pixels.
    fn crop(self, rgba: Vec<u8>, row_width: usize) -> Vec<u8> {
        let rows = rgba.len() / 4 / row_width.max(1);
        if (self.width, self.height) == (row_width, rows) {
            return rgba;
        }
        rgba.chunks_exact(row_width * 4)
            .skip(self.top)
            .take(self.height)
            .flat_map(|row| &row[self.left * 4..(self.left + self.width) * 4])
            .copied()
            .collect()
    }
}

/// The size, the image area and the row layout of the RGB pictures that a source reader returns.
#[cfg(target_os = "windows")]
struct DecodedPictures {
    width: u32,
    height: u32,
    image: ImageArea,
    stride: i32,
}

#[cfg(target_os = "windows")]
impl DecodedPictures {
    /// Reads the present output type of `reader`. The type can change between two samples.
    fn of(
        reader: &windows::Win32::Media::MediaFoundation::IMFSourceReader,
    ) -> Result<Self, String> {
        use windows::Win32::Media::MediaFoundation::{
            MFGetStrideForBitmapInfoHeader, MFVideoFormat_RGB32, MF_MT_DEFAULT_STRIDE,
            MF_MT_FRAME_SIZE, MF_MT_MINIMUM_DISPLAY_APERTURE, MF_SOURCE_READER_FIRST_VIDEO_STREAM,
        };

        // SAFETY: `reader` is a valid source reader, and each call returns a value.
        unsafe {
            let media_type = reader
                .GetCurrentMediaType(MF_SOURCE_READER_FIRST_VIDEO_STREAM.0 as u32)
                .map_err(|e| format!("IMFSourceReader::GetCurrentMediaType failed: {e}"))?;
            let size = media_type
                .GetUINT64(&MF_MT_FRAME_SIZE)
                .map_err(|e| format!("MF_MT_FRAME_SIZE missing: {e}"))?;
            let (width, height) = ((size >> 32) as u32, size as u32);
            if width == 0 || height == 0 {
                return Err("IMFSourceReader returned zero video dimensions".into());
            }
            // The attribute holds a signed value in an unsigned type. Without it, the format
            // defines the layout, which puts the last row of an RGB picture first.
            let stride = match media_type.GetUINT32(&MF_MT_DEFAULT_STRIDE) {
                Ok(stride) => stride as i32,
                Err(_) => MFGetStrideForBitmapInfoHeader(MFVideoFormat_RGB32.data1, width)
                    .map_err(|e| format!("MFGetStrideForBitmapInfoHeader failed: {e}"))?,
            };
            let mut aperture = [0; 16];
            let aperture = media_type
                .GetBlob(&MF_MT_MINIMUM_DISPLAY_APERTURE, &mut aperture, None)
                .ok()
                .map(|()| aperture);
            Ok(Self {
                width,
                height,
                image: ImageArea::of(aperture, (width, height)),
                stride,
            })
        }
    }

    fn jpeg(
        &self,
        sample: &windows::Win32::Media::MediaFoundation::IMFSample,
    ) -> Result<Vec<u8>, String> {
        // SAFETY: The buffer stays locked while the slice of its reported length exists.
        let rgba = unsafe {
            let buffer = sample
                .ConvertToContiguousBuffer()
                .map_err(|e| format!("ConvertToContiguousBuffer failed: {e}"))?;
            let mut address = std::ptr::null_mut();
            let mut length = 0_u32;
            buffer
                .Lock(&raw mut address, None, Some(&raw mut length))
                .map_err(|e| format!("IMFMediaBuffer::Lock failed: {e}"))?;
            let rgba = if address.is_null() {
                None
            } else {
                bgra_rows_to_rgba(
                    std::slice::from_raw_parts(address, length as usize),
                    self.width as usize,
                    self.height as usize,
                    self.stride,
                )
            };
            let _ = buffer.Unlock();
            rgba
        };
        let rgba = rgba.ok_or_else(|| "a decoded frame is smaller than its size".to_string())?;
        let rgba = self.image.crop(rgba, self.width as usize);
        encode_rgba_to_jpeg(&rgba, self.image.width as u32, self.image.height as u32, 85)
    }
}

/// Decodes exact or paced JPEG frames from an fMP4 recording via Media Foundation `IMFSourceReader`.
///
/// # Errors
/// Returns an error if Media Foundation startup, URL open, seeking, or decoding fails, or if no frame is
/// ready before `deadline`. A page that takes longer ends with the frames until then.
#[cfg(target_os = "windows")]
pub fn decode_fmp4_with_mf(
    mp4_path: &str,
    start_offset_ms: i64,
    max_frames: i32,
    target_fps: i32,
    deadline: std::time::Instant,
) -> Result<Vec<crate::proto::leapmux::v1::MediaRecordedStill>, String> {
    use windows::core::HSTRING;
    use windows::Win32::Media::MediaFoundation::{
        MFCreateAttributes, MFCreateMediaType, MFCreateSourceReaderFromURL, MFMediaType_Video,
        MFVideoFormat_RGB32, MF_MT_MAJOR_TYPE, MF_MT_SUBTYPE,
        MF_SOURCE_READERF_CURRENTMEDIATYPECHANGED, MF_SOURCE_READERF_ENDOFSTREAM,
        MF_SOURCE_READER_ENABLE_VIDEO_PROCESSING, MF_SOURCE_READER_FIRST_VIDEO_STREAM,
    };
    use windows::Win32::System::Com::StructuredStorage::PROPVARIANT;

    let _mf = MfSessionGuard::start()?;
    let stream = MF_SOURCE_READER_FIRST_VIDEO_STREAM.0 as u32;

    // SAFETY: Standard Media Foundation `IMFSourceReader` video decoding loop; `MfSessionGuard` shuts down MF on drop.
    unsafe {
        // A decoder returns YUV. Only a reader with video processing converts it to RGB32.
        let mut attributes = None;
        MFCreateAttributes(&raw mut attributes, 1)
            .map_err(|e| format!("MFCreateAttributes failed: {e}"))?;
        let attributes =
            attributes.ok_or_else(|| "MFCreateAttributes returned None".to_string())?;
        attributes
            .SetUINT32(&MF_SOURCE_READER_ENABLE_VIDEO_PROCESSING, 1)
            .map_err(|e| format!("MF_SOURCE_READER_ENABLE_VIDEO_PROCESSING failed: {e}"))?;
        let reader = MFCreateSourceReaderFromURL(&HSTRING::from(mp4_path), &attributes)
            .map_err(|e| format!("MFCreateSourceReaderFromURL failed: {e}"))?;
        let out_type = MFCreateMediaType().map_err(|e| e.to_string())?;
        out_type
            .SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video)
            .map_err(|e| e.to_string())?;
        out_type
            .SetGUID(&MF_MT_SUBTYPE, &MFVideoFormat_RGB32)
            .map_err(|e| e.to_string())?;
        reader
            .SetCurrentMediaType(stream, None, &out_type)
            .map_err(|e| format!("IMFSourceReader::SetCurrentMediaType(RGB32) failed: {e}"))?;
        let mut pictures = DecodedPictures::of(&reader)?;

        if start_offset_ms > 0 {
            let seek_pos = PROPVARIANT::from(start_offset_ms.saturating_mul(10_000));
            reader
                .SetCurrentPosition(&windows::core::GUID::zeroed(), &raw const seek_pos)
                .map_err(|e| format!("IMFSourceReader::SetCurrentPosition failed: {e}"))?;
        }

        let mut out = Vec::new();
        let mut page = DecodePacing::new(start_offset_ms, max_frames, target_fps);
        while !page.is_full() {
            if std::time::Instant::now() >= deadline {
                if out.is_empty() {
                    return Err(DECODING_TOO_SLOW.into());
                }
                // The caller asks for the rest from the last frame of this page.
                break;
            }
            let mut flags = 0_u32;
            let mut ts_100ns = 0_i64;
            let mut sample = None;
            reader
                .ReadSample(
                    stream,
                    0,
                    None,
                    Some(&raw mut flags),
                    Some(&raw mut ts_100ns),
                    Some(&raw mut sample),
                )
                .map_err(|e| format!("IMFSourceReader::ReadSample failed: {e}"))?;
            if (flags & (MF_SOURCE_READERF_ENDOFSTREAM.0 as u32)) != 0 {
                break;
            }
            if (flags & (MF_SOURCE_READERF_CURRENTMEDIATYPECHANGED.0 as u32)) != 0 {
                pictures = DecodedPictures::of(&reader)?;
            }
            let Some(sample) = sample else {
                continue;
            };
            let offset_ms = ts_100ns / 10_000;
            if page.takes(offset_ms) {
                out.push(crate::proto::leapmux::v1::MediaRecordedStill {
                    index: out.len() as i32,
                    offset_ms,
                    time_unix_ms: offset_ms,
                    media_type: "image/jpeg".into(),
                    image: pictures.jpeg(&sample)?,
                });
            }
        }
        Ok(out)
    }
}

/// Real Windows WASAPI loopback audio capture running on a dedicated thread, encoding
/// captured audio through `WindowsAudioPipeline` (format-aware `WAVEFORMATEX`/`WAVEFORMATEXTENSIBLE`,
/// `SILENT`/`DISCONTINUITY` flags, resampling to 48 kHz stereo, 20 ms RFC 6716 Opus packets) with
/// race-free `flush_privacy()` clearing both buffered samples and queued packets on privacy transitions.
///
/// The thread always captures the default output device. It opens that device again after an
/// error, and after the user selects another one.
pub struct NativeWasapiLoopback {
    shared: Arc<AudioState>,
    join: Option<std::thread::JoinHandle<()>>,
}

/// What the capture thread and the backend share.
struct AudioState {
    enabled: AtomicBool,
    flush_epoch: AtomicU64,
    stop_flag: AtomicBool,
    queue: Mutex<VecDeque<MediaAudioPacket>>,
}

/// An open default output device, whose sound the capture reads.
#[cfg(target_os = "windows")]
struct LoopbackStream {
    client: windows::Win32::Media::Audio::IAudioClient,
    capture: windows::Win32::Media::Audio::IAudioCaptureClient,
    format: WasapiMixFormat,
    device_id: String,
}

#[cfg(target_os = "windows")]
impl LoopbackStream {
    /// How often the capture compares its device with the default one. A device that is no
    /// longer the default one stays valid and gives no error, but it becomes silent.
    const DEVICE_CHECK_INTERVAL: std::time::Duration = std::time::Duration::from_secs(1);

    fn default_device() -> Result<(windows::Win32::Media::Audio::IMMDevice, String), String> {
        use windows::Win32::Media::Audio::{
            eConsole, eRender, IMMDeviceEnumerator, MMDeviceEnumerator,
        };
        use windows::Win32::System::Com::{CoCreateInstance, CoTaskMemFree, CLSCTX_ALL};

        // SAFETY: The backend keeps COM initialized. `GetId` allocates a text with a NUL at the
        // end, and this function frees it after the copy.
        unsafe {
            let enumerator: IMMDeviceEnumerator =
                CoCreateInstance(&MMDeviceEnumerator, None, CLSCTX_ALL)
                    .map_err(|e| format!("CoCreateInstance(MMDeviceEnumerator) failed: {e}"))?;
            let device = enumerator
                .GetDefaultAudioEndpoint(eRender, eConsole)
                .map_err(|e| format!("GetDefaultAudioEndpoint failed: {e}"))?;
            let id = device
                .GetId()
                .map_err(|e| format!("IMMDevice::GetId failed: {e}"))?;
            let text = String::from_utf16_lossy(id.as_wide());
            CoTaskMemFree(Some(id.0.cast()));
            Ok((device, text))
        }
    }

    fn open() -> Result<Self, String> {
        use windows::Win32::Media::Audio::{
            IAudioCaptureClient, IAudioClient, AUDCLNT_SHAREMODE_SHARED,
            AUDCLNT_STREAMFLAGS_LOOPBACK, WAVEFORMATEX,
        };
        use windows::Win32::System::Com::{CoTaskMemFree, CLSCTX_ALL};

        struct MixFormat(*mut WAVEFORMATEX);
        impl Drop for MixFormat {
            fn drop(&mut self) {
                // SAFETY: Frees memory allocated by `IAudioClient::GetMixFormat`.
                unsafe { CoTaskMemFree(Some(self.0.cast())) };
            }
        }

        let (device, device_id) = Self::default_device()?;
        // SAFETY: Standard WASAPI shared-mode loopback setup. `mix_format` lives until the
        // end of the function.
        unsafe {
            let client: IAudioClient = device
                .Activate(CLSCTX_ALL, None)
                .map_err(|e| format!("IMMDevice::Activate(IAudioClient) failed: {e}"))?;
            let mix_format = MixFormat(
                client
                    .GetMixFormat()
                    .map_err(|e| format!("IAudioClient::GetMixFormat failed: {e}"))?,
            );
            let format = WasapiMixFormat::from_waveformat_ptr(mix_format.0)?;
            client
                .Initialize(
                    AUDCLNT_SHAREMODE_SHARED,
                    AUDCLNT_STREAMFLAGS_LOOPBACK,
                    1_000_000, // 100 ms buffer
                    0,
                    mix_format.0,
                    None,
                )
                .map_err(|e| format!("IAudioClient::Initialize failed: {e}"))?;
            let capture: IAudioCaptureClient = client
                .GetService()
                .map_err(|e| format!("IAudioClient::GetService failed: {e}"))?;
            client
                .Start()
                .map_err(|e| format!("IAudioClient::Start failed: {e}"))?;
            Ok(Self {
                client,
                capture,
                format,
                device_id,
            })
        }
    }

    /// Captures until the stop of the thread, or until another device is the default one.
    ///
    /// # Errors
    /// Returns an error when the device is gone.
    fn run(&self, state: &AudioState, pipeline: &mut WindowsAudioPipeline) -> Result<(), String> {
        let mut seen_epoch = state.flush_epoch.load(Ordering::SeqCst);
        let mut last_check = std::time::Instant::now();
        while !state.stop_flag.load(Ordering::SeqCst) {
            std::thread::sleep(std::time::Duration::from_millis(10));
            if last_check.elapsed() >= Self::DEVICE_CHECK_INTERVAL {
                last_check = std::time::Instant::now();
                if Self::default_device()?.1 != self.device_id {
                    return Ok(());
                }
            }
            state.flush_if_requested(pipeline, &mut seen_epoch);
            // SAFETY: The interface is valid, and this thread makes all its calls.
            while unsafe { self.capture.GetNextPacketSize() }
                .map_err(|e| format!("IAudioCaptureClient::GetNextPacketSize failed: {e}"))?
                > 0
            {
                self.read_packet(state, pipeline, &mut seen_epoch)?;
            }
        }
        Ok(())
    }

    fn read_packet(
        &self,
        state: &AudioState,
        pipeline: &mut WindowsAudioPipeline,
        seen_epoch: &mut u64,
    ) -> Result<(), String> {
        let mut data_ptr = std::ptr::null_mut();
        let mut num_frames = 0_u32;
        let mut flags = 0_u32;
        // SAFETY: The out-pointers are writable. The data stays valid until `ReleaseBuffer`, and
        // the slice ends before it.
        unsafe {
            self.capture
                .GetBuffer(
                    &raw mut data_ptr,
                    &raw mut num_frames,
                    &raw mut flags,
                    None,
                    None,
                )
                .map_err(|e| format!("IAudioCaptureClient::GetBuffer failed: {e}"))?;
            state.flush_if_requested(pipeline, seen_epoch);
            if state.enabled.load(Ordering::SeqCst) && num_frames > 0 {
                let is_silent = (flags & WASAPI_FLAG_SILENT) != 0 || data_ptr.is_null();
                let samples = self
                    .format
                    .bytes_for_frames(num_frames)
                    .ok()
                    .filter(|_| !is_silent)
                    .map(|length| std::slice::from_raw_parts(data_ptr, length));
                let captured_us = crate::backend::unix_time_us();
                if let Ok(packets) =
                    pipeline.push_wasapi_buffer(samples, num_frames, flags, captured_us)
                {
                    state.queue_packets(packets, *seen_epoch);
                }
            }
            self.capture
                .ReleaseBuffer(num_frames)
                .map_err(|e| format!("IAudioCaptureClient::ReleaseBuffer failed: {e}"))
        }
    }
}

#[cfg(target_os = "windows")]
impl Drop for LoopbackStream {
    fn drop(&mut self) {
        // SAFETY: The interface is valid until the end of this drop.
        unsafe {
            let _ = self.client.Stop();
        }
    }
}

impl AudioState {
    /// The most packets that wait for the next poll. More than a second of old sound is useless.
    const MAX_QUEUED_PACKETS: usize = 64;

    fn new(is_enabled: bool) -> Self {
        Self {
            enabled: AtomicBool::new(is_enabled),
            flush_epoch: AtomicU64::new(0),
            stop_flag: AtomicBool::new(false),
            queue: Mutex::new(VecDeque::with_capacity(Self::MAX_QUEUED_PACKETS)),
        }
    }

    /// Drops the partial sound of the pipeline after each `flush_privacy`.
    fn flush_if_requested(&self, pipeline: &mut WindowsAudioPipeline, seen_epoch: &mut u64) {
        let epoch = self.flush_epoch.load(Ordering::SeqCst);
        if epoch != *seen_epoch {
            pipeline.flush_for_privacy();
            *seen_epoch = epoch;
        }
    }

    fn queue_packets(&self, packets: Vec<MediaAudioPacket>, seen_epoch: u64) {
        let Ok(mut queue) = self.queue.lock() else {
            return;
        };
        // `flush_privacy` clears the queue under the same lock, so this check keeps out sound
        // from before a privacy transition.
        if !self.enabled.load(Ordering::SeqCst)
            || self.flush_epoch.load(Ordering::SeqCst) != seen_epoch
        {
            return;
        }
        for packet in packets {
            while queue.len() >= Self::MAX_QUEUED_PACKETS {
                queue.pop_front();
            }
            queue.push_back(packet);
        }
    }
}

#[cfg(target_os = "windows")]
impl AudioState {
    /// Captures the default device until the stop, and opens it again after each end.
    fn capture_default_device(&self) {
        let mut pipeline: Option<WindowsAudioPipeline> = None;
        let mut failures = 0;
        while !self.stop_flag.load(Ordering::SeqCst) {
            let result = LoopbackStream::open().and_then(|stream| {
                // Another device can have another format.
                let mut next = WindowsAudioPipeline::after(pipeline.as_ref(), stream.format)?;
                failures = 0;
                diagnostics::clear(diagnostics::AUDIO_CAPTURE);
                let result = stream.run(self, &mut next);
                pipeline = Some(next);
                result
            });
            let Err(reason) = result else {
                continue;
            };
            diagnostics::record(diagnostics::AUDIO_CAPTURE, reason);
            self.wait(audio_retry_delay(failures));
            failures += 1;
        }
    }

    /// Waits for `delay`, or until the stop.
    fn wait(&self, delay: std::time::Duration) {
        let deadline = std::time::Instant::now() + delay;
        while !self.stop_flag.load(Ordering::SeqCst) && std::time::Instant::now() < deadline {
            std::thread::sleep(std::time::Duration::from_millis(20));
        }
    }
}

impl NativeWasapiLoopback {
    #[cfg(target_os = "windows")]
    #[must_use]
    pub fn start(initial_enabled: bool) -> Self {
        let shared = Arc::new(AudioState::new(initial_enabled));
        let state = Arc::clone(&shared);
        let join = std::thread::Builder::new()
            .name("lmx-wasapi-loopback".into())
            .spawn(move || state.capture_default_device())
            .inspect_err(|e| diagnostics::record(diagnostics::AUDIO_CAPTURE, e.to_string()))
            .ok();
        Self { shared, join }
    }

    /// Creates an enabled capture without a device. `capture_for_test` gives it sound.
    #[cfg(test)]
    #[must_use]
    pub fn without_device() -> Self {
        Self {
            shared: Arc::new(AudioState::new(true)),
            join: None,
        }
    }

    /// Queues `packets` as the thread does for sound that it captured at `epoch`.
    #[cfg(test)]
    pub fn capture_for_test(&self, packets: Vec<MediaAudioPacket>, epoch: u64) {
        self.shared.queue_packets(packets, epoch);
    }

    /// Returns the epoch of sound that the thread captures now.
    #[cfg(test)]
    #[must_use]
    pub fn epoch(&self) -> u64 {
        self.shared.flush_epoch.load(Ordering::SeqCst)
    }

    pub fn set_enabled(&self, enabled: bool) {
        self.shared.enabled.store(enabled, Ordering::SeqCst);
        if !enabled {
            self.flush_privacy();
        }
    }

    /// Immediately drops all queued Opus packets and signals the capture thread to clear partial
    /// PCM buffers and reset Opus encoder state so zero pre-privacy audio can leak.
    pub fn flush_privacy(&self) {
        self.shared.flush_epoch.fetch_add(1, Ordering::SeqCst);
        if let Ok(mut g) = self.shared.queue.lock() {
            g.clear();
        }
    }

    #[must_use]
    pub fn drain_packets(&self, _: &SoundPermit) -> Vec<MediaAudioPacket> {
        self.shared
            .queue
            .lock()
            .map_or_else(|_| Vec::new(), |mut g| g.drain(..).collect())
    }
}

impl Drop for NativeWasapiLoopback {
    fn drop(&mut self) {
        self.shared.stop_flag.store(true, Ordering::SeqCst);
        self.flush_privacy();
        if let Some(handle) = self.join.take() {
            let _ = handle.join();
        }
    }
}

/// The image of a pointer.
#[cfg(any(target_os = "windows", test))]
#[derive(Debug, PartialEq, Eq)]
struct CursorImage {
    rgba: Vec<u8>,
    width: usize,
    height: usize,
}

/// What a pointer shape does with one pixel of the screen.
#[cfg(any(target_os = "windows", test))]
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum CursorPixel {
    Keep,
    Replace([u8; 4]),
    Invert,
}

/// Decodes a pointer shape of Desktop Duplication. `kind` is a value of
/// `DXGI_OUTDUPL_POINTER_SHAPE_TYPE`. Returns `None` for an unknown kind or for missing bytes.
#[cfg(any(target_os = "windows", test))]
fn decode_cursor(
    kind: u32,
    bytes: &[u8],
    width: usize,
    height: usize,
    pitch: usize,
) -> Option<CursorImage> {
    const MONOCHROME: u32 = 1;
    const COLOR: u32 = 2;
    const MASKED_COLOR: u32 = 4;

    // The height of a monochrome shape counts the rows of its two masks.
    let rows = if kind == MONOCHROME {
        height / 2
    } else {
        height
    };
    let row_bytes = match kind {
        MONOCHROME => width.div_ceil(8),
        COLOR | MASKED_COLOR => width.checked_mul(4)?,
        _ => return None,
    };
    if width == 0 || rows == 0 || pitch < row_bytes || bytes.len() < pitch.checked_mul(height)? {
        return None;
    }
    let pixel = |x: usize, y: usize| {
        if kind == MONOCHROME {
            // A mask has one bit for each pixel, and the highest bit is the left pixel.
            let bit = |row: usize| bytes[row * pitch + x / 8] & (0x80 >> (x % 8)) != 0;
            return match (bit(y), bit(rows + y)) {
                (false, false) => CursorPixel::Replace([0, 0, 0, 255]),
                (false, true) => CursorPixel::Replace([255; 4]),
                (true, false) => CursorPixel::Keep,
                (true, true) => CursorPixel::Invert,
            };
        }
        let [b, g, r, a] = [0, 1, 2, 3].map(|channel| bytes[y * pitch + x * 4 + channel]);
        match (kind, a) {
            (COLOR, _) => CursorPixel::Replace([r, g, b, a]),
            (_, 0) => CursorPixel::Replace([r, g, b, 255]),
            // The color is an XOR with the screen, so black changes nothing.
            _ if [r, g, b] == [0; 3] => CursorPixel::Keep,
            _ => CursorPixel::Invert,
        }
    };
    let pixels: Vec<_> = (0..rows)
        .flat_map(|y| (0..width).map(move |x| (x, y)))
        .map(|(x, y)| pixel(x, y))
        .collect();
    // An image cannot invert the screen. A black pixel with a white edge is visible on each
    // background, such as the pointer over a text.
    let touches_inverted = |index: usize| {
        let (x, y) = (index % width, index / width);
        (y.saturating_sub(1)..=(y + 1).min(rows - 1)).any(|y| {
            (x.saturating_sub(1)..=(x + 1).min(width - 1))
                .any(|x| pixels[y * width + x] == CursorPixel::Invert)
        })
    };
    let rgba = pixels
        .iter()
        .enumerate()
        .flat_map(|(index, pixel)| match pixel {
            CursorPixel::Replace(color) => *color,
            CursorPixel::Invert => [0, 0, 0, 255],
            CursorPixel::Keep if touches_inverted(index) => [255; 4],
            CursorPixel::Keep => [0; 4],
        })
        .collect();
    Some(CursorImage {
        rgba,
        width,
        height: rows,
    })
}

/// Returns the position of the hotspot on the desktop. Desktop Duplication reports the top left
/// corner of the pointer shape, in pixels of its display.
#[must_use]
pub fn pointer_on_desktop(cursor: &MediaCursorUpdate, display: &ComputerDisplay) -> (f64, f64) {
    (
        cursor.x + f64::from(cursor.hotspot_x) + f64::from(display.origin_x),
        cursor.y + f64::from(cursor.hotspot_y) + f64::from(display.origin_y),
    )
}

/// Merges DXGI Desktop Duplication dirty and move rectangles into one bounding region.
#[must_use]
pub fn union_dxgi_dirty_rects(rects: &[ComputerRect]) -> Option<ComputerRect> {
    let mut acc: Option<ComputerRect> = None;
    for &r in rects {
        if r.width <= 0.0 || r.height <= 0.0 {
            continue;
        }
        acc = Some(match acc {
            None => r,
            Some(cur) => {
                let min_x = cur.x.min(r.x);
                let min_y = cur.y.min(r.y);
                let max_x = (cur.x + cur.width).max(r.x + r.width);
                let max_y = (cur.y + cur.height).max(r.y + r.height);
                ComputerRect {
                    x: min_x,
                    y: min_y,
                    width: max_x - min_x,
                    height: max_y - min_y,
                }
            }
        });
    }
    acc
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn dxgi_color_cursor_respects_bgra_byte_order_and_row_pitch() {
        let bytes = [1, 2, 3, 255, 0, 0, 0, 0, 4, 5, 6, 128, 0, 0, 0, 0];
        let cursor = decode_cursor(2, &bytes, 1, 2, 8).unwrap();
        assert_eq!(cursor.rgba, [3, 2, 1, 255, 6, 5, 4, 128]);
        assert_eq!((cursor.width, cursor.height), (1, 2));
        assert!(decode_cursor(2, &bytes[..10], 1, 2, 8).is_none());
        assert!(decode_cursor(2, &bytes, 2, 2, 4).is_none());
        assert!(decode_cursor(2, &bytes, 0, 2, 8).is_none());
        assert!(decode_cursor(3, &bytes, 1, 2, 8).is_none(), "unknown kind");
    }

    const WHITE: [u8; 4] = [255; 4];
    const BLACK: [u8; 4] = [0, 0, 0, 255];
    const CLEAR: [u8; 4] = [0; 4];

    #[test]
    fn a_monochrome_cursor_shows_its_two_masks() {
        // One row of the AND mask and one of the XOR mask, with 9 pixels and a pitch of 4 bytes.
        let bytes = [0b0011_1111, 0b1000_0000, 0, 0, 0b0100_0000, 0, 0, 0];
        let cursor = decode_cursor(1, &bytes, 9, 2, 4).unwrap();
        assert_eq!((cursor.width, cursor.height), (9, 1));
        assert_eq!(
            cursor.rgba,
            [&[BLACK, WHITE][..], &[CLEAR; 7]].concat().concat()
        );

        // The pointer over a text is one inverted column, which gets a white edge.
        let bytes = [0xFF, 0b0001_0000];
        let cursor = decode_cursor(1, &bytes, 8, 2, 1).unwrap();
        assert_eq!(
            cursor.rgba,
            [CLEAR, CLEAR, WHITE, BLACK, WHITE, CLEAR, CLEAR, CLEAR].concat()
        );
        assert!(decode_cursor(1, &bytes, 9, 2, 1).is_none());
        assert!(decode_cursor(1, &bytes[..1], 8, 2, 1).is_none());
        assert!(decode_cursor(1, &bytes, 8, 1, 1).is_none(), "one mask");
    }

    #[test]
    fn a_masked_color_cursor_replaces_or_inverts_the_screen() {
        // Blue, green, red and the mask: a color, "no change", and an inversion.
        let bytes = [1, 2, 3, 0, 0, 0, 0, 255, 255, 255, 255, 255];
        let cursor = decode_cursor(4, &bytes, 3, 1, 12).unwrap();
        assert_eq!(cursor.rgba, [[3, 2, 1, 255], WHITE, BLACK].concat());
    }

    #[test]
    fn an_unknown_capture_error_is_never_a_still_desktop() {
        let loss = |code: u32| capture_loss(code as i32, "the reason");
        assert_eq!(loss(0x887A_0027), None, "DXGI_ERROR_WAIT_TIMEOUT");
        // Windows shows another desktop: access lost, session disconnected, access denied.
        for code in [0x887A_0026, 0x887A_0028, 0x8007_0005] {
            assert_eq!(
                loss(code),
                Some(CaptureLoss::Desktop("the reason".into())),
                "{code:#x}"
            );
        }
        // Device hung, device removed, device reset, invalid call, unsupported, and any other.
        for code in [
            0x887A_0006,
            0x887A_0005,
            0x887A_0007,
            0x887A_0001,
            0x887A_0004,
            0x8000_4005,
        ] {
            assert_eq!(
                loss(code),
                Some(CaptureLoss::Device("the reason".into())),
                "{code:#x}"
            );
        }
    }

    #[test]
    fn a_new_audio_device_continues_the_sequence_and_the_time() {
        let stereo = |rate, bytes: u16| {
            WasapiMixFormat::from_raw_fields(
                WAVE_FORMAT_PCM_TAG,
                2,
                rate,
                bytes * 2,
                bytes * 8,
                bytes * 8,
                None,
            )
            .unwrap()
        };
        let silence = |pipeline: &mut WindowsAudioPipeline, frames, time| {
            pipeline
                .push_wasapi_buffer(None, frames, WASAPI_FLAG_SILENT, time)
                .unwrap()
        };
        let mut speakers = WindowsAudioPipeline::after(None, stereo(48_000, 2)).unwrap();
        let packets = silence(&mut speakers, 960 * 3 + 100, 1_000_000);
        assert_eq!(packets.last().unwrap().seq, 3);

        // The first sound of the headset has a capture time before the end of the old packets.
        let mut headset = WindowsAudioPipeline::after(Some(&speakers), stereo(96_000, 4)).unwrap();
        assert_eq!(
            headset.pending_stereo_frames(),
            0,
            "no sound of the old device"
        );
        let packets = silence(&mut headset, 1_920, 1_010_000);
        assert_eq!((packets[0].seq, packets[0].pts_us), (4, 1_060_000));
    }

    #[test]
    fn a_privacy_transition_drops_the_sound_from_before_it() {
        let format =
            WasapiMixFormat::from_raw_fields(WAVE_FORMAT_PCM_TAG, 2, 48_000, 4, 16, 16, None)
                .unwrap();
        let mut pipeline = WindowsAudioPipeline::new(format).unwrap();
        // One and a half packets: one is complete, and the rest waits in the pipeline.
        let capture = |pipeline: &mut WindowsAudioPipeline| {
            pipeline
                .push_wasapi_buffer(None, 1_440, WASAPI_FLAG_SILENT, 0)
                .unwrap()
        };
        let sound = NativeWasapiLoopback::without_device();
        let mut epoch = sound.epoch();
        sound.capture_for_test(capture(&mut pipeline), epoch);
        assert_eq!(sound.drain_packets(&SoundPermit::for_test()).len(), 1);

        sound.capture_for_test(capture(&mut pipeline), epoch);
        sound.flush_privacy();
        assert_eq!(sound.drain_packets(&SoundPermit::for_test()), Vec::new());
        // The thread captured this sound before it saw the transition.
        sound.capture_for_test(capture(&mut pipeline), epoch);
        assert_eq!(sound.drain_packets(&SoundPermit::for_test()), Vec::new());
        assert_eq!(pipeline.pending_stereo_frames(), 480);
        sound.shared.flush_if_requested(&mut pipeline, &mut epoch);
        assert_eq!(pipeline.pending_stereo_frames(), 0);
        assert_eq!(epoch, sound.epoch());
        sound.capture_for_test(capture(&mut pipeline), epoch);
        assert_eq!(sound.drain_packets(&SoundPermit::for_test()).len(), 1);

        // Sound that arrives while the capture is off never waits for its next start.
        sound.set_enabled(false);
        sound.capture_for_test(capture(&mut pipeline), sound.epoch());
        sound.set_enabled(true);
        assert_eq!(sound.drain_packets(&SoundPermit::for_test()), Vec::new());
    }

    #[test]
    fn the_queue_keeps_only_the_newest_sound() {
        let sound = NativeWasapiLoopback::without_device();
        let packets = (1..=100).map(|seq| MediaAudioPacket {
            seq,
            ..Default::default()
        });
        sound.capture_for_test(packets.collect(), sound.epoch());
        let queued = sound.drain_packets(&SoundPermit::for_test());
        assert_eq!((queued.len(), queued[0].seq), (64, 37));
    }

    #[test]
    fn the_audio_device_is_opened_again_with_growing_delays() {
        let delays = [0, 1, 2, 3, 4, 5, u32::MAX].map(|n| audio_retry_delay(n).as_millis());
        assert_eq!(delays, [250, 500, 1_000, 2_000, 4_000, 4_000, 4_000]);
    }

    #[test]
    fn the_gpu_gets_the_color_space_of_the_cpu_conversion() {
        // Bits 4 and 5 hold the nominal range: 1 for 16 to 235, and 2 for 0 to 255.
        // Bit 2 selects the matrix of BT.709.
        assert_eq!(color_space_bits(1), 0b01_0100);
        assert_eq!(color_space_bits(2), 0b10_0100);
    }

    #[test]
    fn virtual_desktop_bounds_handles_negative_multi_monitor_origins() {
        let displays = vec![
            ComputerDisplay {
                display_id: "win-left".into(),
                origin_x: -1920,
                origin_y: -120,
                physical_width: 1920,
                physical_height: 1080,
                logical_width: 1920.0,
                logical_height: 1080.0,
                scale_factor: 1.0,
                primary: false,
                ..Default::default()
            },
            ComputerDisplay {
                display_id: "win-main".into(),
                origin_x: 0,
                origin_y: 0,
                physical_width: 2560,
                physical_height: 1440,
                logical_width: 2560.0,
                logical_height: 1440.0,
                scale_factor: 1.5,
                primary: true,
                ..Default::default()
            },
        ];
        let vd = VirtualDesktopBounds::from_displays(&displays);
        assert_eq!(vd.origin_x, -1920);
        assert_eq!(vd.origin_y, -120);
        assert_eq!(vd.width, 4480);
        assert_eq!(vd.height, 1560);
    }

    #[test]
    fn dxgi_dirty_rect_union_ignores_empty_and_merges_valid_rects() {
        assert!(union_dxgi_dirty_rects(&[]).is_none());
        let merged = union_dxgi_dirty_rects(&[
            ComputerRect {
                x: 100.0,
                y: 50.0,
                width: 40.0,
                height: 20.0,
            },
            ComputerRect {
                x: 120.0,
                y: 80.0,
                width: 80.0,
                height: 30.0,
            },
        ])
        .unwrap();
        assert!((merged.x - 100.0).abs() < 1e-6);
        assert!((merged.y - 50.0).abs() < 1e-6);
        assert!((merged.width - 100.0).abs() < 1e-6);
        assert!((merged.height - 60.0).abs() < 1e-6);
    }

    #[test]
    fn an_nv12_picture_has_one_and_a_half_bytes_for_each_pixel() {
        let rgba = vec![120_u8; 32 * 24 * 4];
        let nv12 = rgba_to_nv12(&rgba, (32, 24), (32, 24));
        assert_eq!(nv12.len(), 32 * 24 * 3 / 2);
    }

    #[test]
    fn a_red_picture_has_the_values_of_the_stated_matrix() {
        // BT.601 gives 82, 90 and 240.
        let nv12 = rgba_to_nv12(&[255, 0, 0, 255].repeat(4), (2, 2), (2, 2));
        assert_eq!(nv12, [63, 63, 63, 63, 102, 240]);
    }

    #[test]
    fn wasapi_pcm16_float32_and_extensible_24in32_opus_roundtrip_and_block_align_checks() {
        // 1. 16-bit stereo PCM at 48 kHz (2 bytes/sample -> block_align = 4, NOT 8!).
        let fmt16 =
            WasapiMixFormat::from_raw_fields(WAVE_FORMAT_PCM_TAG, 2, 48_000, 4, 16, 16, None)
                .unwrap();
        assert_eq!(fmt16.bytes_for_frames(960).unwrap(), 960 * 4);
        let mut pipe16 = WindowsAudioPipeline::new(fmt16).unwrap();

        // The pipeline must return an error for a buffer that is too short, and must not read past
        // its end.
        assert!(pipe16
            .push_wasapi_buffer(Some(&[0_u8; 100]), 960, 0, 1_000_000)
            .is_err());

        // Feed two 10 ms chunks (480 frames each) -> must emit exactly one 20 ms (960-sample) Opus packet.
        let mut chunk1 = Vec::with_capacity(480 * 4);
        let mut chunk2 = Vec::with_capacity(480 * 4);
        for i in 0..960_u32 {
            let s =
                ((f64::from(i) * 440.0 * std::f64::consts::TAU / 48_000.0).sin() * 20_000.0) as i16;
            let dst = if i < 480 { &mut chunk1 } else { &mut chunk2 };
            dst.extend_from_slice(&s.to_le_bytes());
            dst.extend_from_slice(&s.to_le_bytes());
        }
        let pkts_a = pipe16
            .push_wasapi_buffer(Some(&chunk1), 480, 0, 1_000_000)
            .unwrap();
        assert!(pkts_a.is_empty(), "half-frame must wait for 20 ms cadence");
        assert_eq!(pipe16.pending_stereo_frames(), 480);

        let pkts_b = pipe16
            .push_wasapi_buffer(Some(&chunk2), 480, 0, 1_010_000)
            .unwrap();
        assert_eq!(pkts_b.len(), 1);
        let pkt = &pkts_b[0];
        assert_eq!(pkt.codec, AudioCodec::Opus as i32);
        assert_eq!(pkt.sample_rate, 48_000);
        assert_eq!(pkt.channels, 2);
        assert_eq!(pkt.duration_us, 20_000);
        assert_eq!(pkt.pts_us, 1_000_000);

        // Decode with real RFC 6716 OpusDecoder and verify non-zero audio energy!
        let mut dec = rusty_opus::OpusDecoder::new(48_000, 2).unwrap();
        let mut out = vec![0.0_f32; 960 * 2];
        let decoded_samples = dec.decode(&pkt.data, 960, &mut out).unwrap();
        assert_eq!(decoded_samples, 960);
        let energy: f32 = out.iter().map(|s| s * s).sum();
        assert!(
            energy > 1.0,
            "decoded Opus tone should have energy > 1.0 (got {energy})"
        );

        // 2. 44.1 kHz mono IEEE Float32 -> resampled to 48 kHz stereo + decoded cleanly via OpusDecoder.
        let fmt_f32 = WasapiMixFormat::from_raw_fields(
            WAVE_FORMAT_IEEE_FLOAT_TAG,
            1,
            44_100,
            4,
            32,
            32,
            None,
        )
        .unwrap();
        let mut pipe_f32 = WindowsAudioPipeline::new(fmt_f32).unwrap();
        let mut mono_44k = Vec::with_capacity(2000 * 4);
        for i in 0..2000_u32 {
            let s = (f64::from(i) * 880.0 * std::f64::consts::TAU / 44_100.0).sin() as f32 * 0.5;
            mono_44k.extend_from_slice(&s.to_le_bytes());
        }
        let pkts_f32 = pipe_f32
            .push_wasapi_buffer(Some(&mono_44k), 2000, 0, 2_000_000)
            .unwrap();
        assert_eq!(
            pkts_f32.len(),
            2,
            "2000 frames @ 44.1 kHz ~= 2176 frames @ 48 kHz -> 2 Opus frames"
        );
        assert_eq!(pkts_f32[1].pts_us, pkts_f32[0].pts_us + 20_000);
        for p in &pkts_f32 {
            let mut d_out = vec![0.0_f32; 960 * 2];
            assert_eq!(dec.decode(&p.data, 960, &mut d_out).unwrap(), 960);
        }

        // 3. WAVE_FORMAT_EXTENSIBLE 24-in-32 stereo with padded block_align = 12 (4 bytes padding/frame).
        let fmt_ext = WasapiMixFormat::from_raw_fields(
            WAVE_FORMAT_EXTENSIBLE_TAG,
            2,
            48_000,
            12,
            32,
            24,
            Some(SUBFORMAT_PCM_GUID),
        )
        .unwrap();
        let mut pipe_ext = WindowsAudioPipeline::new(fmt_ext).unwrap();
        let mut ext_buf = vec![0_u8; 960 * 12];
        for i in 0..960_usize {
            let sample_24in32: i32 = 0x2000_0000;
            ext_buf[i * 12..i * 12 + 4].copy_from_slice(&sample_24in32.to_le_bytes());
            ext_buf[i * 12 + 4..i * 12 + 8].copy_from_slice(&sample_24in32.to_le_bytes());
            // Last 4 bytes are padding skipped by block_align=12.
            ext_buf[i * 12 + 8..i * 12 + 12].copy_from_slice(&[0xDE, 0xAD, 0xBE, 0xEF]);
        }
        let pkts_ext = pipe_ext
            .push_wasapi_buffer(Some(&ext_buf), 960, 0, 3_000_000)
            .unwrap();
        assert_eq!(pkts_ext.len(), 1);
        let mut ext_out = vec![0.0_f32; 960 * 2];
        assert_eq!(
            dec.decode(&pkts_ext[0].data, 960, &mut ext_out).unwrap(),
            960
        );

        // Invalid block_align smaller than channels * bytes_per_sample is rejected.
        assert!(
            WasapiMixFormat::from_raw_fields(WAVE_FORMAT_PCM_TAG, 2, 48_000, 2, 16, 16, None)
                .is_err()
        );
    }

    #[test]
    fn wasapi_silence_discontinuity_and_privacy_flush_behave_cleanly() {
        let fmt = WasapiMixFormat::from_raw_fields(
            WAVE_FORMAT_IEEE_FLOAT_TAG,
            2,
            48_000,
            8,
            32,
            32,
            None,
        )
        .unwrap();
        let mut pipe = WindowsAudioPipeline::new(fmt).unwrap();

        // 1. SILENT flag must never touch raw_bytes (None succeeds and decodes to near-zero silence).
        let silent_pkts = pipe
            .push_wasapi_buffer(None, 960, WASAPI_FLAG_SILENT, 500_000)
            .unwrap();
        assert_eq!(silent_pkts.len(), 1);
        let mut dec = rusty_opus::OpusDecoder::new(48_000, 2).unwrap();
        let mut decoded = vec![0.0_f32; 960 * 2];
        assert_eq!(
            dec.decode(&silent_pkts[0].data, 960, &mut decoded).unwrap(),
            960
        );
        let max_abs = decoded.iter().fold(0.0_f32, |a, &b| a.max(b.abs()));
        assert!(
            max_abs < 0.01,
            "SILENT packet must decode to silence, got max_abs={max_abs}"
        );

        // 2. Buffer a loud half-frame (480 frames), then hit DATA_DISCONTINUITY -> partial tail discarded.
        let mut loud_half = Vec::with_capacity(480 * 8);
        for _ in 0..480 {
            loud_half.extend_from_slice(&0.8_f32.to_le_bytes());
            loud_half.extend_from_slice(&0.8_f32.to_le_bytes());
        }
        assert_eq!(
            pipe.push_wasapi_buffer(Some(&loud_half), 480, 0, 520_000)
                .unwrap()
                .len(),
            0
        );
        assert_eq!(pipe.pending_stereo_frames(), 480);

        let after_disc = pipe
            .push_wasapi_buffer(
                None,
                480,
                WASAPI_FLAG_SILENT | WASAPI_FLAG_DATA_DISCONTINUITY,
                600_000,
            )
            .unwrap();
        assert!(
            after_disc.is_empty(),
            "discontinuity must discard pre-gap partial tail instead of concatenating"
        );
        assert_eq!(pipe.pending_stereo_frames(), 480);

        // 3. Privacy transition flush discards pending samples completely so nothing leaks after resume.
        pipe.flush_for_privacy();
        assert_eq!(pipe.pending_stereo_frames(), 0);
        let after_flush = pipe
            .push_wasapi_buffer(None, 480, WASAPI_FLAG_SILENT, 700_000)
            .unwrap();
        assert!(
            after_flush.is_empty(),
            "pre-privacy audio must not survive flush_for_privacy"
        );
    }

    #[test]
    fn the_second_capture_api_replaces_only_a_duplication_that_does_not_work() {
        let unavailable = CaptureLoss::Device("DXGI_ERROR_UNSUPPORTED".into());
        assert_eq!(
            permit_wgc_fallback(unavailable),
            Ok("DXGI_ERROR_UNSUPPORTED".into())
        );
        for loss in [
            CaptureLoss::Pause("the display changed".into()),
            CaptureLoss::Desktop("DXGI_ERROR_ACCESS_LOST".into()),
        ] {
            assert_eq!(permit_wgc_fallback(loss.clone()), Err(loss));
        }
    }

    /// An asynchronous MFT whose events and outputs the test supplies. It obeys the rules of
    /// Media Foundation: it permits one output call for each `HaveOutput` event.
    #[derive(Default)]
    struct MockAsyncMft {
        events: VecDeque<MftEvent>,
        outputs: VecDeque<MftOutputOutcome<u32>>,
        announced_outputs: usize,
        /// The number of polls that find no event, although `events` holds one.
        quiet_polls: usize,
        /// As `quiet_polls`, after the message `Drain`.
        quiet_polls_of_drain: usize,
        refuses_next_input: bool,
        /// Each input fails, as without a free session of the GPU.
        fails_each_input: bool,
        renegotiations: usize,
        /// The input that each keyframe request came before.
        keyframe_inputs: Vec<u32>,
        keyframe_requested: bool,
        messages: Vec<MftControlMessage>,
        accepted_inputs: Vec<u32>,
    }

    impl MockAsyncMft {
        fn needs_input(&mut self) {
            self.events.push_back(MftEvent::NeedInput);
        }

        fn has_output(&mut self, output: MftOutputOutcome<u32>) {
            self.events.push_back(MftEvent::HaveOutput);
            self.outputs.push_back(output);
        }
    }

    impl MftOps for MockAsyncMft {
        type Input = u32;
        type Output = u32;

        fn is_async(&self) -> bool {
            true
        }

        fn poll_event(&mut self) -> Result<Option<MftEvent>, String> {
            if self.quiet_polls > 0 {
                self.quiet_polls -= 1;
                return Ok(None);
            }
            let event = self.events.pop_front();
            self.announced_outputs += usize::from(event == Some(MftEvent::HaveOutput));
            Ok(event)
        }

        fn process_input(&mut self, input: u32) -> Result<(), MftInputError<u32>> {
            if std::mem::take(&mut self.refuses_next_input) {
                return Err(MftInputError::NotAccepting(input));
            }
            if self.fails_each_input {
                return Err(MftInputError::Fatal("E_FAIL".into()));
            }
            self.accepted_inputs.push(input);
            if std::mem::take(&mut self.keyframe_requested) {
                self.keyframe_inputs.push(input);
            }
            Ok(())
        }

        fn process_output(&mut self) -> Result<MftOutputOutcome<u32>, String> {
            if self.announced_outputs == 0 {
                return Err("E_UNEXPECTED".into());
            }
            self.announced_outputs -= 1;
            Ok(self
                .outputs
                .pop_front()
                .expect("each event announces an output"))
        }

        fn renegotiate_output_type(&mut self) -> Result<(), String> {
            self.renegotiations += 1;
            Ok(())
        }

        fn send_message(&mut self, msg: MftControlMessage) -> Result<(), String> {
            self.messages.push(msg);
            if msg == MftControlMessage::Drain {
                self.quiet_polls = self.quiet_polls_of_drain;
                self.has_output(MftOutputOutcome::Sample(999));
                self.events.push_back(MftEvent::DrainComplete);
            }
            Ok(())
        }

        fn force_keyframe(&mut self) -> Result<(), String> {
            self.keyframe_requested = true;
            Ok(())
        }
    }

    #[test]
    fn a_newer_picture_replaces_the_one_that_waits_for_the_encoder() {
        let mut driver = MfMftDriver::new(MockAsyncMft::default());
        // The encoder just opened, so it did not ask for an input yet.
        assert_eq!(driver.submit(1, true), Ok(vec![]));
        assert!(driver.has_waiting_input() && driver.has_waiting_keyframe());

        driver.ops_mut().needs_input();
        driver.ops_mut().needs_input();
        assert_eq!(driver.submit(2, false), Ok(vec![]));
        // Picture 1 is older, so it must never follow picture 2.
        assert_eq!(driver.ops().accepted_inputs, [2]);
        assert_eq!(driver.ops().keyframe_inputs, [2]);
        assert!(!driver.has_waiting_input());
    }

    #[test]
    fn a_refused_picture_stays_until_the_encoder_accepts_it() {
        let mut driver = MfMftDriver::new(MockAsyncMft {
            refuses_next_input: true,
            ..Default::default()
        });
        driver.ops_mut().needs_input();
        assert_eq!(driver.submit(1, true), Ok(vec![]));
        assert!(driver.has_waiting_input() && driver.has_waiting_keyframe());
        assert_eq!(driver.collect(), Ok(vec![]));
        assert_eq!(driver.ops().accepted_inputs, [1]);
        assert_eq!(driver.ops().keyframe_inputs, [1]);
        assert!(!driver.has_waiting_input());
    }

    #[test]
    fn a_late_output_arrives_without_a_new_picture() {
        let mut driver = MfMftDriver::new(MockAsyncMft::default());
        driver.ops_mut().needs_input();
        assert_eq!(driver.submit(1, false), Ok(vec![]));
        assert_eq!(driver.collect(), Ok(vec![]));
        driver.ops_mut().has_output(MftOutputOutcome::Sample(10));
        assert_eq!(driver.collect(), Ok(vec![10]));
        assert_eq!(driver.collect(), Ok(vec![]));

        // A picture that waited is submitted without a newer one, so the last picture before a
        // still desktop also reaches the viewer.
        driver.submit(2, false).unwrap();
        driver.ops_mut().needs_input();
        driver.collect().unwrap();
        assert_eq!(driver.ops().accepted_inputs, [1, 2]);
    }

    #[test]
    fn a_stream_change_takes_the_output_with_its_next_event() {
        let mut driver = MfMftDriver::new(MockAsyncMft::default());
        driver.ops_mut().needs_input();
        driver.ops_mut().has_output(MftOutputOutcome::StreamChange);
        assert_eq!(driver.submit(1, false), Ok(vec![]));
        assert_eq!(driver.ops().renegotiations, 1);
        driver.ops_mut().has_output(MftOutputOutcome::Sample(10));
        assert_eq!(driver.collect(), Ok(vec![10]));

        // An output that was announced with the change is not lost.
        driver.ops_mut().has_output(MftOutputOutcome::StreamChange);
        driver.ops_mut().has_output(MftOutputOutcome::Sample(20));
        assert_eq!(driver.collect(), Ok(vec![20]));
    }

    #[test]
    fn a_request_for_one_picture_waits_for_its_output() {
        let mut driver = MfMftDriver::new(MockAsyncMft::default());
        assert_eq!(
            driver.submit_and_wait(1, true, || false),
            Err("the encoder returned no picture in time".into())
        );

        let mut driver = MfMftDriver::new(MockAsyncMft::default());
        // The encoder asks for an input and completes the picture only after a while.
        driver.ops_mut().needs_input();
        driver.ops_mut().has_output(MftOutputOutcome::Sample(10));
        driver.ops_mut().quiet_polls = 6;
        let mut waits = 0;
        let output = driver.submit_and_wait(1, true, || {
            waits += 1;
            waits < 100
        });
        assert_eq!(output, Ok(10));
        assert!(waits > 0);

        driver.ops_mut().needs_input();
        driver.ops_mut().has_output(MftOutputOutcome::Sample(20));
        driver.ops_mut().has_output(MftOutputOutcome::Sample(30));
        let error = driver.submit_and_wait(2, false, || false).unwrap_err();
        assert!(error.contains("2 pictures"), "{error}");
    }

    #[test]
    fn a_failure_that_an_encoder_reports_with_an_event_is_an_error() {
        let mut driver = MfMftDriver::new(MockAsyncMft::default());
        driver.ops_mut().needs_input();
        assert_eq!(driver.submit(1, false), Ok(vec![]));
        let failure = MftEvent::Failed(0xC00D_6D76_u32 as i32);
        driver.ops_mut().events.push_back(failure);
        let error = driver.collect().unwrap_err();
        assert!(error.contains("0xC00D6D76"), "{error}");

        driver.ops_mut().events.push_back(failure);
        assert!(driver.drain(|| false).is_err());
    }

    #[test]
    fn async_mft_driver_drains_the_last_output_before_it_ends() {
        let mut driver = MfMftDriver::new(MockAsyncMft::default());
        driver.submit(1, false).unwrap();
        assert_eq!(driver.drain(|| false).unwrap(), vec![999]);
        assert!(!driver.has_waiting_input());
        assert_eq!(driver.drain(|| false), Ok(vec![]), "it ended");
        assert_eq!(
            driver.ops().messages,
            vec![
                MftControlMessage::NotifyEndOfStream,
                MftControlMessage::Drain,
                MftControlMessage::NotifyEndStreaming,
            ]
        );
    }

    #[test]
    fn the_end_of_a_stream_waits_for_its_last_outputs() {
        let mut driver = MfMftDriver::new(MockAsyncMft {
            quiet_polls_of_drain: 6,
            ..Default::default()
        });
        driver.ops_mut().needs_input();
        driver.submit(1, false).unwrap();
        // The encoder is busy, so the last picture still waits for it.
        driver.submit(2, false).unwrap();
        assert!(driver.has_waiting_input());
        let mut waits = 0;
        let mut wait = || {
            waits += 1;
            waits < 100
        };
        let outputs = {
            driver.ops_mut().quiet_polls = 3;
            driver.ops_mut().has_output(MftOutputOutcome::Sample(10));
            driver.ops_mut().needs_input();
            driver.finish(&mut wait)
        };
        assert_eq!(outputs, Ok(vec![10, 999]));
        assert_eq!(driver.ops().accepted_inputs, [1, 2]);
        assert!(waits > 0 && waits < 20, "{waits}");

        // An encoder that never answers does not hold the end of the recording.
        let mut driver = MfMftDriver::new(MockAsyncMft {
            quiet_polls_of_drain: usize::MAX,
            ..Default::default()
        });
        driver.submit(1, false).unwrap();
        let mut waits = 0;
        let outputs = driver.finish(|| {
            waits += 1;
            waits < 5
        });
        assert_eq!(outputs, Ok(vec![]));
        assert!(waits <= 6, "{waits}");
    }

    fn monitor(left: i32, top: i32, width: i32, height: i32, dpi: u32) -> ComputerDisplay {
        display_from_monitor(
            MonitorGeometry {
                left,
                top,
                right: left + width,
                bottom: top + height,
                dpi,
                primary: false,
            },
            "",
            2,
        )
    }

    #[test]
    fn each_point_uses_physical_pixels_at_every_display_scale() {
        use crate::shots::ShotRing;

        for dpi in [96, 120, 144, 192, 288] {
            let display = monitor(1920, -200, 2560, 1440, dpi);
            assert_eq!(
                (display.logical_width, display.logical_height),
                (2560.0, 1440.0)
            );
            let mut shots = ShotRing::default();
            let shot = shots.record_shot(&display, 1, 2560, 1440);
            let point = shots.resolve_shot_point(&shot, 1500.0, 900.0).unwrap();
            assert_eq!((point.x, point.y), (3420.0, 700.0), "{dpi} DPI");
            let center = ShotRing::resolve_normalized(&display, 500.0, 500.0).unwrap();
            assert_eq!((center.x, center.y), (3200.0, 520.0), "{dpi} DPI");
        }
    }

    #[test]
    fn the_pointer_position_is_the_hotspot_in_pixels_of_the_desktop() {
        let cursor = MediaCursorUpdate {
            x: 100.0,
            y: 50.0,
            hotspot_x: 6,
            hotspot_y: 7,
            ..Default::default()
        };
        // The scale of 200 % changes nothing.
        let display = monitor(-1920, 30, 1920, 1080, 192);
        assert_eq!(pointer_on_desktop(&cursor, &display), (-1814.0, 87.0));
    }

    #[test]
    fn a_monitor_becomes_a_display_with_its_scale_and_its_name() {
        let display = monitor(-1920, 0, 1920, 1080, 144);
        assert_eq!((display.origin_x, display.physical_width), (-1920, 1920));
        assert!((display.scale_factor - 1.5).abs() < f64::EPSILON);
        assert_eq!(
            (display.display_id.as_str(), display.name.as_str()),
            ("win-2", "Display 2")
        );
        assert!((monitor(0, 0, 0, 0, 0).scale_factor - 1.0).abs() < f64::EPSILON);
        assert_eq!(monitor(0, 0, 0, 0, 0).physical_width, 1);
    }

    #[test]
    fn an_odd_source_width_keeps_a_vertical_line_vertical() {
        // A white column at x = 2 in a black picture of 5 by 5 pixels.
        let mut rgba = Vec::new();
        for _ in 0..5 {
            for x in 0..5 {
                let value = if x == 2 { 255 } else { 0 };
                rgba.extend([value, value, value, 255]);
            }
        }
        let nv12 = rgba_to_nv12(&rgba, (5, 5), (4, 4));
        assert_eq!(nv12.len(), 4 * 4 * 3 / 2);
        for row in nv12[..16].as_chunks::<4>().0 {
            assert_eq!(row, &[16, 16, 235, 16]);
        }
        assert!(nv12[16..].iter().all(|chroma| *chroma == 128));
    }

    #[test]
    fn a_picture_that_is_smaller_than_the_encoder_repeats_its_edge() {
        let mut rgba = Vec::new();
        for value in [0, 255] {
            rgba.extend([value, value, value, 255]);
        }
        let nv12 = rgba_to_nv12(&rgba, (2, 1), (4, 2));
        assert_eq!(nv12[..8], [16, 235, 235, 235, 16, 235, 235, 235]);
        // A picture without pixels gives a gray one, and no panic.
        assert!(rgba_to_nv12(&[], (0, 0), (2, 2)).iter().all(|v| *v == 128));
        assert!(rgba_to_nv12(&[0; 4], (2, 2), (2, 2))
            .iter()
            .all(|v| *v == 128));
    }

    #[test]
    fn a_picture_with_a_negative_stride_is_returned_in_display_order() {
        // Two rows of one pixel with 4 bytes of padding. The memory holds the last row first.
        let bytes = [4, 5, 6, 0, 9, 9, 9, 9, 1, 2, 3, 0];
        let (top, bottom) = ([3, 2, 1, 255], [6, 5, 4, 255]);
        assert_eq!(
            bgra_rows_to_rgba(&bytes, 1, 2, -8).unwrap(),
            [top, bottom].concat()
        );
        assert_eq!(
            bgra_rows_to_rgba(&bytes, 1, 2, 8).unwrap(),
            [bottom, top].concat()
        );
        assert!(bgra_rows_to_rgba(&bytes[..11], 1, 2, 8).is_none());
        assert!(
            bgra_rows_to_rgba(&bytes, 2, 1, 4).is_none(),
            "the stride is too small"
        );
        assert!(bgra_rows_to_rgba(&bytes, 0, 2, 8).is_none());
        assert!(bgra_rows_to_rgba(&bytes, 1, 0, 8).is_none());
    }

    /// The bytes of an `MFVideoArea` without fractions.
    fn aperture(left: i16, top: i16, width: i32, height: i32) -> [u8; 16] {
        let mut bytes = [0; 16];
        bytes[2..4].copy_from_slice(&left.to_le_bytes());
        bytes[6..8].copy_from_slice(&top.to_le_bytes());
        bytes[8..12].copy_from_slice(&width.to_le_bytes());
        bytes[12..].copy_from_slice(&height.to_le_bytes());
        bytes
    }

    #[test]
    fn a_decoded_picture_has_no_lines_outside_of_its_image() {
        let area = |aperture, size| {
            let area = ImageArea::of(aperture, size);
            (area.left, area.top, area.width, area.height)
        };
        let coded = (1920, 1088);
        for valid in [(0, 0, 1920, 1080), (8, 4, 1900, 1080), (0, 0, 1920, 1088)] {
            let (left, top, width, height) = valid;
            let aperture = aperture(left as i16, top as i16, width as i32, height as i32);
            assert_eq!(area(Some(aperture), coded), valid);
        }
        for unusable in [
            aperture(0, 0, 0, 0),
            aperture(-1, 0, 1920, 1080),
            aperture(0, 9, 1920, 1080),
            aperture(0, 0, 1921, 1080),
            aperture(0, 0, 1920, i32::MIN),
        ] {
            assert_eq!(area(Some(unusable), coded), (0, 0, 1920, 1088));
        }
        assert_eq!(area(None, coded), (0, 0, 1920, 1088));

        // Each pixel holds its column and its row.
        let rgba: Vec<u8> = (0..4)
            .flat_map(|y| (0..3).flat_map(move |x| [x, y, 0, 255]))
            .collect();
        let crop = |aperture| ImageArea::of(aperture, (3, 4)).crop(rgba.clone(), 3);
        assert_eq!(crop(None), rgba);
        assert_eq!(
            crop(Some(aperture(1, 1, 2, 2))),
            [
                [1, 1, 0, 255],
                [2, 1, 0, 255],
                [1, 2, 0, 255],
                [2, 2, 0, 255]
            ]
            .concat()
        );
    }

    /// Decodes a recording, and returns the time of each picture with its size and its pixels.
    #[cfg(target_os = "windows")]
    fn decode(recording: &[u8]) -> Vec<(i64, (u32, u32), Vec<u8>)> {
        let directory = tempfile::tempdir().unwrap();
        let path = directory.path().join("recording.mp4");
        std::fs::write(&path, recording).unwrap();
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(10);
        let frames = decode_fmp4_with_mf(path.to_str().unwrap(), 0, 30, 30, deadline).unwrap();
        frames
            .into_iter()
            .map(|frame| {
                let picture = crate::platform::media::decode_jpeg_to_rgba(&frame.image);
                let (rgba, width, height) = picture.unwrap();
                (frame.offset_ms, (width, height), rgba)
            })
            .collect()
    }

    /// Uses the decoder of the test machine. A Windows Server without the media features has none.
    #[cfg(target_os = "windows")]
    #[test]
    fn windows_decodes_a_recording_upright_and_without_padding() {
        let _com = ComUsage::acquire();
        if !has_h264_decoder() {
            return;
        }
        // Three pictures of 64 by 50 pixels, which H.264 codes with 64 lines. The upper half is
        // white, and the lower one is black.
        let pictures = decode(include_bytes!("testdata/upright-64x50.mp4"));
        assert_eq!(pictures.len(), 3);
        for (_, size, rgba) in &pictures {
            assert_eq!(*size, (64, 50));
            let red = |y: usize| rgba[y * 64 * 4];
            assert!(red(0) > 200 && red(20) > 200, "{} {}", red(0), red(20));
            assert!(red(30) < 50 && red(49) < 50, "{} {}", red(30), red(49));
        }

        // `mediarecord.Recorder` of the Worker wrote this file from six pictures.
        let pictures = decode(include_bytes!("../macos/testdata/go-recorder.mp4"));
        let times: Vec<_> = pictures.iter().map(|(time, ..)| *time).collect();
        assert_eq!(times.len(), 6, "{times:?}");
        for (time, expected) in times.iter().zip([0_i64, 100, 200, 1_500, 1_600, 1_700]) {
            // Media Foundation counts in units of 100 ns, which can round a time down.
            assert!((time - expected).abs() <= 1, "{times:?}");
        }
        assert!(pictures.iter().all(|(_, size, _)| *size == (64, 48)));
    }

    /// Uses an encoder of the test machine. A Windows Server without the media features has none.
    #[cfg(target_os = "windows")]
    #[test]
    fn windows_encodes_one_picture_as_a_keyframe_with_its_parameter_sets() {
        const SIZE: (u32, u32) = (640, 480);
        let _com = ComUsage::acquire();
        if !probe_encoders()
            .iter()
            .any(|label| label == "mf-software-h264")
        {
            return;
        }
        let (_, mut encoder) =
            NativeMfVideoEncoder::open(MediaCodec::H264, 640, 480, 30, 2_000, None, 0).unwrap();
        let rgba = [200, 40, 40, 255].repeat(640 * 480);
        let frame = encoder.encode_rgba_now(&rgba, SIZE, true).unwrap();
        assert!(frame.keyframe);
        assert_eq!((frame.encoded_width, frame.encoded_height), (640, 480));
        let is_parameter_set = |unit: &[u8]| unit[..3] == [0, 0, 1] && unit[3] & 0x1F == 7;
        assert!(frame.codec_config.windows(4).any(is_parameter_set));
    }

    fn viewer(codecs: &[MediaCodec]) -> MediaStreamConfig {
        MediaStreamConfig {
            supported_codecs: codecs.iter().map(|codec| *codec as i32).collect(),
            ..Default::default()
        }
    }

    #[test]
    fn a_stream_uses_the_first_codec_whose_encoder_opens() {
        const SIZE: (u32, u32) = (1280, 720);
        let config = viewer(&[
            MediaCodec::Hevc444,
            MediaCodec::Av1,
            MediaCodec::H264,
            MediaCodec::Jpeg,
        ]);
        let mut choice = CodecChoice::default();
        // No encoder of Windows makes 4:4:4 video.
        assert_eq!(choice.select(&config, SIZE), MediaCodec::Av1);
        choice.open_failed(MediaCodec::Av1);
        assert_eq!(choice.select(&config, SIZE), MediaCodec::H264);
        choice.open_failed(MediaCodec::H264);
        assert_eq!(choice.select(&config, SIZE), MediaCodec::Jpeg);
        assert_eq!(
            choice.select(&viewer(&[MediaCodec::H264]), SIZE),
            MediaCodec::Unspecified
        );
        // An encoder can refuse one size and accept another.
        assert_eq!(choice.select(&config, (640, 360)), MediaCodec::Av1);
    }

    #[test]
    fn only_a_series_of_failed_pictures_selects_the_next_encoder() {
        const SIZE: (u32, u32) = (1280, 720);
        const H264: MediaCodec = MediaCodec::H264;
        let config = viewer(&[H264, MediaCodec::Jpeg]);
        let mut choice = CodecChoice::default();
        let failed = || Err("E_FAIL".to_string());
        let first = |choice: &mut CodecChoice| {
            assert_eq!(choice.select(&config, SIZE), H264);
            choice.health(H264).first_encoder
        };
        for outputs in [failed(), failed(), Ok(vec![1]), failed(), failed()] {
            assert_eq!(first(&mut choice), 0);
            choice.returned(H264, 0, &outputs);
        }
        // The encoder keeps the picture, so nobody knows yet whether it works.
        choice.returned::<u32>(H264, 0, &Ok(Vec::new()));
        assert_eq!(first(&mut choice), 0);
        choice.returned(H264, 0, &failed());
        assert_eq!(first(&mut choice), 1);

        // The encoder at 1 does not open, and the one at 2 fails later.
        for _ in 0..3 {
            assert_eq!(first(&mut choice), 1);
            choice.returned(H264, 2, &failed());
        }
        assert_eq!(first(&mut choice), 3);
        // No encoder is left.
        choice.open_failed(H264);
        assert_eq!(choice.select(&config, SIZE), MediaCodec::Jpeg);
        // Another size gives each encoder another chance.
        assert_eq!(choice.select(&config, (640, 360)), H264);
        assert_eq!(choice.health(H264).first_encoder, 0);
    }

    /// Sends up to 200 pictures in the order of `stream_session`: each poll first collects what
    /// the encoder completed, and then submits a picture. `encoders` holds the ones of the host in
    /// their order. Returns the positions of the encoders that it opened, the number of outputs,
    /// and the codec of the picture after that.
    fn stream(
        config: &MediaStreamConfig,
        encoders: &[&dyn Fn() -> MockAsyncMft],
    ) -> (Vec<usize>, usize, MediaCodec) {
        const SIZE: (u32, u32) = (1280, 720);
        let mut stream = StreamEncoder::default();
        let (mut opened, mut outputs) = (Vec::new(), 0);
        let mut count = |result: Option<Result<Vec<u32>, String>>| {
            outputs += result.map_or(0, |list| list.map_or(0, |list| list.len()));
        };
        for picture in 0..200 {
            count(stream.run(MfMftDriver::collect));
            let codec = stream.select(config, SIZE);
            if codec != MediaCodec::H264 {
                break;
            }
            if !stream.is_ready(codec, |_| true) {
                let open = |first: usize| {
                    let encoder = encoders.get(first).ok_or("no encoder is left")?;
                    opened.push(first);
                    Ok((first, MfMftDriver::new(encoder())))
                };
                if stream.open(codec, open).is_err() {
                    continue;
                }
            }
            count(stream.run(|encoder| encoder.submit(picture, false)));
        }
        (opened, outputs, stream.select(config, SIZE))
    }

    #[test]
    fn a_stream_gives_up_an_encoder_that_opens_and_then_fails() {
        // The encoder asks for an input at its third poll, and the input then fails.
        let fails_input = || {
            let mut encoder = MockAsyncMft {
                quiet_polls: 2,
                fails_each_input: true,
                ..Default::default()
            };
            encoder.needs_input();
            encoder
        };
        // The encoder accepts an input, and its driver then reports a failure.
        let fails_later = || {
            let mut encoder = MockAsyncMft {
                quiet_polls: 2,
                ..Default::default()
            };
            encoder.needs_input();
            encoder.events.push_back(MftEvent::Failed(-1));
            encoder
        };
        let live = viewer(&[MediaCodec::H264, MediaCodec::Jpeg]);
        for fails in [&fails_input as &dyn Fn() -> MockAsyncMft, &fails_later] {
            let (opened, outputs, codec) = stream(&live, &[fails]);
            assert_eq!((opened, outputs), (vec![0, 0, 0], 0));
            assert_eq!(codec, MediaCodec::Jpeg);
        }
        // A recording takes only H.264, and it keeps still pictures without an encoder.
        let recording = viewer(&[MediaCodec::H264]);
        assert_eq!(
            stream(&recording, &[&fails_input]),
            (vec![0, 0, 0], 0, MediaCodec::Unspecified)
        );

        let works = || {
            let mut encoder = MockAsyncMft {
                quiet_polls: 2,
                ..Default::default()
            };
            for output in 0..10 {
                encoder.needs_input();
                encoder.has_output(MftOutputOutcome::Sample(output));
            }
            encoder
        };
        assert_eq!(stream(&live, &[&works]), (vec![0], 10, MediaCodec::H264));
        // The sessions of the GPU are in use, and the encoder of Windows runs on the CPU.
        for config in [&live, &recording] {
            assert_eq!(
                stream(config, &[&fails_input, &fails_later, &works]),
                (vec![0, 0, 0, 1, 1, 1, 2], 10, MediaCodec::H264)
            );
        }
    }

    #[test]
    fn a_stream_replaces_its_encoder_and_forgets_no_failure() {
        const SIZE: (u32, u32) = (1280, 720);
        let config = viewer(&[MediaCodec::H264, MediaCodec::Jpeg]);
        let mut stream = StreamEncoder::default();
        assert!(stream.run(|_: &mut u32| Ok(vec![1])).is_none());
        stream.open(MediaCodec::H264, |_| Ok((0, 640))).unwrap();
        assert!(stream.is_ready(MediaCodec::H264, |width| *width == 640));
        assert!(!stream.is_ready(MediaCodec::H264, |width| *width == 320));
        assert!(!stream.is_ready(MediaCodec::Av1, |_| true));

        for expected in [0, 0, 0, 1] {
            assert_eq!(stream.select(&config, SIZE), MediaCodec::H264);
            let open = |first| {
                assert_eq!(first, expected);
                Ok((first, 640))
            };
            stream.open(MediaCodec::H264, open).unwrap();
            let failed = stream.run(|_| Err::<Vec<()>, _>("E_FAIL".into()));
            assert_eq!(failed, Some(Err("E_FAIL".into())));
            assert!(!stream.is_ready(MediaCodec::H264, |_| true));
            stream.close();
        }

        let mut stream = StreamEncoder::<u32>::default();
        assert_eq!(stream.select(&config, SIZE), MediaCodec::H264);
        assert!(stream
            .open(MediaCodec::H264, |_| Err("E_FAIL".into()))
            .is_err());
        assert_eq!(stream.select(&config, SIZE), MediaCodec::Jpeg);
    }

    #[test]
    fn a_viewer_without_a_codec_list_never_gets_av1_for_a_missing_h264_encoder() {
        let mut choice = CodecChoice::default();
        let config = MediaStreamConfig::default();
        assert_eq!(choice.select(&config, (64, 64)), MediaCodec::H264);
        choice.open_failed(MediaCodec::H264);
        choice.open_failed(MediaCodec::H264ConstrainedBaseline);
        assert_eq!(choice.select(&config, (64, 64)), MediaCodec::Jpeg);
    }

    #[test]
    fn the_codec_config_holds_the_parameter_sets_of_h264_and_av1() {
        let h264 = [
            0, 0, 0, 1, 0x67, 0x42, 0, 0, 0, 1, 0x68, 0xCE, 0, 0, 0, 1, 0x65, 0x88,
        ];
        assert_eq!(
            with_codec_config(MediaCodec::H264, h264.to_vec()).1,
            vec![0, 0, 0, 1, 0x67, 0x42, 0, 0, 0, 1, 0x68, 0xCE]
        );
        // AV1 Sequence Header OBU (type=1 -> 0x0A with obu_has_size_field=1, size=2, payload [0x11, 0x22]).
        let av1 = [0x0A, 0x02, 0x11, 0x22, 0x32, 0x01, 0xFF];
        assert_eq!(
            with_codec_config(MediaCodec::Av1, av1.to_vec()).1,
            vec![0x0A, 0x02, 0x11, 0x22]
        );
    }
}
