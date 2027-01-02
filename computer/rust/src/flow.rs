//! Pre-encoder flow control of the media stream, AIMD rate adaptation,
//! settle still-patch scheduling, dual encoder tiering, and cursor SHA-256 cache.
//!
//! Invariant: raw frames are dropped strictly BEFORE encoding — encoded
//! predicted P-frames are never dropped after encoding, preventing decoder
//! reference corruption.

use std::collections::{HashSet, VecDeque};
use std::time::{Duration, Instant};

use sha2::{Digest, Sha256};

use crate::proto::leapmux::v1::{MediaCodec, MediaFeedback, MediaStreamConfig};

/// Chooses the first codec the viewer accepts that this encoder emits.
#[must_use]
pub fn live_codec(config: Option<&MediaStreamConfig>, available: &[MediaCodec]) -> MediaCodec {
    let Some(config) = config.filter(|cfg| !cfg.supported_codecs.is_empty()) else {
        return available
            .first()
            .copied()
            .unwrap_or(MediaCodec::Unspecified);
    };
    config
        .supported_codecs
        .iter()
        .filter_map(|codec| MediaCodec::try_from(*codec).ok())
        .find(|codec| available.contains(codec))
        .unwrap_or(MediaCodec::Unspecified)
}

/// The largest width and height of an encoded picture.
///
/// Chrome decodes no larger H.264 picture with the hardware. OpenH264 encodes none, and an Apple M4
/// needs 143 ms for one of 5120x2880. One limit for each codec is simpler, and no view needs more.
///
/// **No level of a codec has to follow the size.** The page states level 4.0 for each H.264 stream
/// (`codecs.ts`), and a 4K stream has level 5.1. The browsers compare only the size:
///
/// | | Chrome 159 | WebKit 27.2 | Firefox 140 |
/// |---|---|---|---|
/// | H.264 up to 4096 wide, as level 4.0 | decodes | decodes | decodes |
/// | H.264 of 5120x2880, as any level | refuses | decodes up to level 5.2 | decodes |
/// | H.264 as level 6.0, the one of 5120x2880 | decodes up to 4096 | refuses each size | decodes |
/// | HEVC 4:4:4 and AV1 up to 5120 wide, as each level | decodes | decodes | decodes AV1 |
pub(crate) const MAX_ENCODED_SIDE: u32 = 4096;

/// Returns the size of a picture for an encoder: its own one, or a smaller one of the same shape.
#[must_use]
pub fn encoded_dimensions(width: u32, height: u32) -> (u32, u32) {
    let side = width.max(height);
    if side <= MAX_ENCODED_SIDE {
        return (width, height);
    }
    let scale = f64::from(MAX_ENCODED_SIDE) / f64::from(side);
    let fitted = |side: u32| (((f64::from(side) * scale).round() as u32) & !1).max(2);
    (fitted(width), fitted(height))
}

/// Scales the source to fit the viewport and an encoder, without changing the aspect ratio or
/// enlarging it.
///
/// The viewport is in CSS pixels, so its pixel size depends on the device pixel ratio.
#[must_use]
pub fn stream_dimensions(width: u32, height: u32, config: &MediaStreamConfig) -> (u32, u32) {
    if width == 0 || height == 0 {
        return (width, height);
    }
    let (width, height) = encoded_dimensions(width, height);
    let ratio = if config.device_pixel_ratio.is_finite() && config.device_pixel_ratio > 0.0 {
        config.device_pixel_ratio
    } else {
        1.0
    };
    let max_width = (f64::from(config.max_width) * ratio).max(2.0);
    let max_height = (f64::from(config.max_height) * ratio).max(2.0);
    let scale = (max_width / f64::from(width))
        .min(max_height / f64::from(height))
        .min(1.0);
    let width = ((f64::from(width) * scale) as u32) & !1;
    let height = ((f64::from(height) * scale) as u32) & !1;
    (width.max(2), height.max(2))
}

/// Fixed-point value of a complete source pixel in `AreaWeights`.
#[cfg(any(target_os = "linux", target_os = "windows", test))]
const FULL_WEIGHT: usize = 1 << 16;

/// For each reduced pixel of one axis, the source pixels that it covers and their shares.
/// The shares of a reduced pixel add up to `FULL_WEIGHT`.
#[cfg(any(target_os = "linux", target_os = "windows", test))]
struct AreaWeights {
    /// The first source pixel, and the range of its shares in `shares`.
    spans: Vec<(usize, std::ops::Range<usize>)>,
    shares: Vec<u32>,
}

#[cfg(any(target_os = "linux", target_os = "windows", test))]
impl AreaWeights {
    fn new(source: usize, reduced: usize) -> Self {
        let mut spans = Vec::with_capacity(reduced);
        let mut shares = Vec::with_capacity(source + reduced);
        for index in 0..reduced {
            // In units of 1/reduced of a source pixel, a reduced pixel covers `source`
            // units, and a source pixel covers `reduced` units.
            let (start, end) = (index * source, (index + 1) * source);
            let (first, last) = (start / reduced, (end - 1) / reduced);
            let first_share = shares.len();
            // The difference of the rounded sums keeps the total exact.
            let mut before = 0;
            for pixel in first..=last {
                let covered = ((pixel + 1) * reduced).min(end) - start;
                let sum = covered * FULL_WEIGHT / source;
                shares.push((sum - before) as u32);
                before = sum;
            }
            spans.push((first, first_share..shares.len()));
        }
        Self { spans, shares }
    }

    fn iter(&self) -> impl Iterator<Item = (usize, &[u32])> {
        self.spans
            .iter()
            .map(|(first, range)| (*first, &self.shares[range.clone()]))
    }
}

/// Rounds the weighted sum of one color channel.
#[cfg(any(target_os = "linux", target_os = "windows", test))]
const fn weighted_channel(sum: u32) -> u8 {
    ((sum + FULL_WEIGHT as u32 / 2) >> FULL_WEIGHT.trailing_zeros()) as u8
}

/// Reduces an RGBA picture. Each reduced pixel is the average of the area that it covers,
/// so a line that is thinner than a reduced pixel stays visible.
#[cfg(any(target_os = "linux", target_os = "windows", test))]
#[must_use]
pub fn resize_rgba(
    pixels: &[u8],
    width: u32,
    height: u32,
    scaled_width: u32,
    scaled_height: u32,
) -> Vec<u8> {
    let [width, height, scaled_width, scaled_height] =
        [width, height, scaled_width, scaled_height].map(|size| size as usize);
    if [width, height, scaled_width, scaled_height].contains(&0) {
        return Vec::new();
    }
    let columns = AreaWeights::new(width, scaled_width);
    let stride = width * 4;
    let pixels = &pixels[..stride * height];
    let mut reduced = Vec::with_capacity(scaled_width * scaled_height * 4);
    let mut sums = vec![0_u32; stride];
    let mut line = vec![0_u8; stride];
    // The rows come first, because the compiler vectorizes that pass, and the slower pass
    // over the columns then has fewer rows.
    for (first, shares) in AreaWeights::new(height, scaled_height).iter() {
        sums.fill(0);
        for (row, share) in pixels[first * stride..].chunks_exact(stride).zip(shares) {
            for (sum, channel) in sums.iter_mut().zip(row) {
                *sum += u32::from(*channel) * share;
            }
        }
        for (channel, sum) in line.iter_mut().zip(&sums) {
            *channel = weighted_channel(*sum);
        }
        let line = line.as_chunks::<4>().0;
        for (first, shares) in columns.iter() {
            let mut sums = [0_u32; 4];
            for (pixel, share) in line[first..].iter().zip(shares) {
                for (sum, channel) in sums.iter_mut().zip(pixel) {
                    *sum += u32::from(*channel) * share;
                }
            }
            reduced.extend(sums.map(weighted_channel));
        }
    }
    reduced
}

/// Minimum unacknowledged in-flight window.
pub const MIN_IN_FLIGHT: usize = 2;
/// Maximum RTT-scaled in-flight window (`min(8, ceil(RTT * fps) + 1)`).
pub const MAX_IN_FLIGHT: usize = 8;
/// Default settle delay before emitting a sharp still patch.
pub const SETTLE_PATCH_DELAY: Duration = Duration::from_millis(150);
/// The largest settle delay, on a desktop that repaints at intervals (`StillPace`).
pub const MAX_SETTLE_PATCH_DELAY: Duration = Duration::from_secs(2);
/// How long the pointer must rest before a still patch, because a click waits for the still.
pub const POINTER_REST_DELAY: Duration = Duration::from_millis(500);
/// Default quantizer floor (prevents illegible blurry text on congestion).
pub const QUANTIZER_FLOOR_QP: u8 = 28;
/// Minimum framerate floor before quality degrades under heavy congestion.
pub const MIN_TARGET_FPS: u32 = 5;
/// Maximum supported framerate.
pub const MAX_TARGET_FPS: u32 = 60;

/// Dual encoder tier selector for heterogeneous multi-viewer sessions.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum EncoderTier {
    /// Primary high-resolution / full-framerate tier.
    High,
    /// Secondary low-bandwidth / mobile tier.
    Low,
}

/// Decision returned before feeding a raw captured frame into the encoder.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum EncodeDecision {
    /// Encode and emit the frame (with `force_keyframe` flag).
    Encode { force_keyframe: bool },
    /// Drop the raw frame BEFORE encoding because credit is exhausted.
    DropPreEncode,
}

/// Decides how long the desktop must stay as it is before its next still patch.
///
/// A desktop that repaints soon after a still gets twice the delay for the next one, so a
/// blinking caret or a clock soon gets none.
#[derive(Debug)]
struct StillPace {
    delay: Duration,
    /// The time of the last still. It is empty after a new picture of the desktop.
    still_at: Option<Instant>,
    /// The time of the last pointer input.
    pointer_at: Option<Instant>,
}

impl StillPace {
    const fn new() -> Self {
        Self {
            delay: SETTLE_PATCH_DELAY,
            still_at: None,
            pointer_at: None,
        }
    }

    fn note_picture(&mut self, now: Instant) {
        if let Some(still_at) = self.still_at.take() {
            let repaints = now.saturating_duration_since(still_at) < MAX_SETTLE_PATCH_DELAY;
            self.delay = if repaints {
                (self.delay * 2).min(MAX_SETTLE_PATCH_DELAY)
            } else {
                SETTLE_PATCH_DELAY
            };
        }
    }

    fn is_due(&self, last_damage: Instant, now: Instant) -> bool {
        let rests = |since, delay| now.saturating_duration_since(since) >= delay;
        rests(last_damage, self.delay)
            && self
                .pointer_at
                .is_none_or(|pointer_at| rests(pointer_at, POINTER_REST_DELAY))
    }
}

/// Pre-encoder flow controller of one tier of a session. `SessionCore` owns it.
#[derive(Debug)]
pub struct FlowController {
    next_seq: u64,
    in_flight: VecDeque<u64>,
    max_in_flight: usize,
    target_fps: u32,
    configured_max_fps: u32,
    max_qp: u8,
    decode_queue_depth: u32,
    estimated_rtt_ms: u32,
    keyframe_requested: bool,
    still_patches_enabled: bool,
    last_damage_at: Option<Instant>,
    last_encoded_seq: u64,
    still_patch_sent_for_seq: u64,
    still_pace: StillPace,
    settled_frame_pending: bool,
    known_cursors: HashSet<String>,
    /// The time from which `paced_encode` accepts the next frame.
    #[cfg(any(target_os = "linux", target_os = "windows", test))]
    next_frame_due: Option<Instant>,
}

impl FlowController {
    #[must_use]
    pub fn new() -> Self {
        Self::after_sequence(0)
    }

    /// Creates a clean encoder with a sequence that continues after its predecessor.
    #[must_use]
    pub fn after_sequence(previous_seq: u64) -> Self {
        Self {
            next_seq: previous_seq,
            in_flight: VecDeque::new(),
            max_in_flight: MIN_IN_FLIGHT,
            target_fps: 30,
            configured_max_fps: 30,
            max_qp: QUANTIZER_FLOOR_QP,
            decode_queue_depth: 0,
            estimated_rtt_ms: 0,
            keyframe_requested: true,
            still_patches_enabled: true,
            last_damage_at: None,
            last_encoded_seq: 0,
            still_patch_sent_for_seq: 0,
            still_pace: StillPace::new(),
            settled_frame_pending: false,
            known_cursors: HashSet::new(),
            #[cfg(any(target_os = "linux", target_os = "windows", test))]
            next_frame_due: None,
        }
    }

    #[must_use]
    pub const fn last_packet_seq(&self) -> u64 {
        self.next_seq
    }

    #[cfg(any(target_os = "macos", target_os = "windows", test))]
    #[must_use]
    pub const fn target_fps(&self) -> u32 {
        self.target_fps
    }

    /// Discards all pending/in-flight credit, settle timers, and cursor cache, and forces a
    /// keyframe on the next frame. The sequence and the adapted rate continue.
    pub fn reset(&mut self) {
        self.in_flight.clear();
        self.decode_queue_depth = 0;
        self.keyframe_requested = true;
        self.last_damage_at = None;
        self.settled_frame_pending = false;
        self.still_patch_sent_for_seq = 0;
        self.still_pace = StillPace::new();
        self.last_encoded_seq = 0;
        self.known_cursors.clear();
        #[cfg(any(target_os = "linux", target_os = "windows", test))]
        {
            self.next_frame_due = None;
        }
    }

    /// Applies viewer stream configuration.
    pub fn apply_config(&mut self, cfg: &MediaStreamConfig) {
        if cfg.max_fps > 0 {
            let clamped = (cfg.max_fps as u32).clamp(MIN_TARGET_FPS, MAX_TARGET_FPS);
            self.configured_max_fps = clamped;
            self.target_fps = self.target_fps.min(clamped);
        }
        self.still_patches_enabled = cfg.enable_still_patches;
        self.recompute_window();
    }

    /// Applies client `MediaFeedback`, updating credit window and framerate-first AIMD.
    pub fn apply_feedback(&mut self, fb: &MediaFeedback) {
        if fb.last_decoded_seq > 0 {
            while let Some(&front) = self.in_flight.front() {
                if front <= fb.last_decoded_seq {
                    self.in_flight.pop_front();
                } else {
                    break;
                }
            }
        }
        self.decode_queue_depth = fb.decode_queue_depth;
        if fb.estimated_rtt_ms > 0 {
            self.estimated_rtt_ms = fb.estimated_rtt_ms;
        }
        if fb.request_keyframe {
            self.keyframe_requested = true;
            if fb.last_decoded_seq == 0 {
                self.in_flight.clear();
            }
        }

        // Framerate-first AIMD with quantizer floor: reduce fps before raising QP.
        if self.decode_queue_depth >= 3 {
            self.target_fps = (self.target_fps / 2).max(MIN_TARGET_FPS);
            if self.target_fps == MIN_TARGET_FPS {
                self.max_qp = (self.max_qp + 2).min(36);
            }
        } else if self.decode_queue_depth == 0 {
            self.target_fps = (self.target_fps + 2).min(self.configured_max_fps);
            if self.max_qp > QUANTIZER_FLOOR_QP {
                self.max_qp = self.max_qp.saturating_sub(1).max(QUANTIZER_FLOOR_QP);
            }
        }

        self.recompute_window();
    }

    fn recompute_window(&mut self) {
        if self.estimated_rtt_ms == 0 {
            self.max_in_flight = MIN_IN_FLIGHT;
            return;
        }
        let bdp = ((f64::from(self.estimated_rtt_ms) / 1000.0) * f64::from(self.target_fps)).ceil()
            as usize
            + 1;
        self.max_in_flight = bdp.clamp(MIN_IN_FLIGHT, MAX_IN_FLIGHT);
    }

    /// Updates the settle timer when the capture backend reports new pixels.
    pub fn note_damage(&mut self, now: Instant) {
        self.last_damage_at = Some(now);
        self.still_pace.note_picture(now);
    }

    /// Makes a still patch due for the new size of the video, also while the desktop stays as it is.
    /// The last one has the old size, so the viewer would have to enlarge it.
    #[cfg(any(target_os = "macos", test))]
    pub fn note_new_size(&mut self, now: Instant) {
        self.note_damage(now);
        self.still_patch_sent_for_seq = 0;
    }

    /// Makes the next still patch wait until the pointer rests.
    pub const fn note_pointer(&mut self, now: Instant) {
        self.still_pace.pointer_at = Some(now);
    }

    /// Makes the next picture a keyframe, such as after the system took the picture away for a
    /// time.
    pub const fn request_keyframe(&mut self) {
        self.keyframe_requested = true;
    }

    /// Transfers a pending keyframe request to an encoder that owns its raw frames.
    pub fn take_keyframe_request(&mut self) -> bool {
        std::mem::take(&mut self.keyframe_requested)
    }

    /// Remembers unencoded damage when the producer cannot submit a frame yet.
    pub fn defer_damaged_frame(&mut self, now: Instant) {
        self.note_damage(now);
        self.settled_frame_pending = true;
    }

    /// Reports whether the viewer can take one more frame now: the window has room, and its
    /// decoder keeps up.
    #[must_use]
    pub fn has_credit(&self) -> bool {
        const MAX_DECODE_QUEUE: u32 = 4;
        self.in_flight.len() < self.max_in_flight && self.decode_queue_depth < MAX_DECODE_QUEUE
    }

    /// Returns the sequence of the last encoded video frame.
    #[must_use]
    pub const fn last_encoded_seq(&self) -> u64 {
        self.last_encoded_seq
    }

    /// Decides whether to encode a frame now, at no more than the target rate.
    ///
    /// Returns the keyframe flag for the encoder, or `None` for a frame that must wait.
    /// The caller commits the encoded frame, or calls `encode_failed` with the flag.
    #[cfg(any(target_os = "linux", target_os = "windows", test))]
    #[must_use]
    pub fn paced_encode(&mut self, now: Instant) -> Option<bool> {
        if self.next_frame_due.is_some_and(|due| now < due) {
            self.defer_damaged_frame(now);
            return None;
        }
        let EncodeDecision::Encode { force_keyframe } = self.on_raw_frame(now) else {
            return None;
        };
        // Each poll comes a little after the due time. A schedule from the due time makes
        // up for that delay, and `max` drops the frames that an idle desktop did not need.
        let interval = Duration::from_micros(1_000_000 / u64::from(self.target_fps));
        self.next_frame_due = Some((self.next_frame_due.unwrap_or(now) + interval).max(now));
        Some(force_keyframe)
    }

    /// Restores the request for a frame whose capture or encoding failed. `force_keyframe`
    /// is the value that `paced_encode` returned for it.
    ///
    /// Do not call it for an encoder that still holds the frame and returns it later.
    #[cfg(any(target_os = "linux", target_os = "windows", test))]
    pub fn encode_failed(&mut self, force_keyframe: bool, now: Instant) {
        self.keyframe_requested |= force_keyframe;
        self.defer_damaged_frame(now);
    }

    #[must_use]
    pub fn live_bitrate(&self, configured_kbps: u32) -> u32 {
        (configured_kbps * u32::from(QUANTIZER_FLOOR_QP) / u32::from(self.max_qp)).max(250)
    }

    #[must_use]
    pub fn jpeg_quality(&self) -> u8 {
        88 - 2 * (self.max_qp - QUANTIZER_FLOOR_QP)
    }

    /// Evaluates whether a newly damaged raw frame should be encoded or dropped strictly
    /// pre-encoder.
    pub fn on_raw_frame(&mut self, now: Instant) -> EncodeDecision {
        if !self.has_credit() {
            self.defer_damaged_frame(now);
            return EncodeDecision::DropPreEncode;
        }
        self.note_damage(now);
        let force_keyframe = self.take_keyframe_request();
        self.settled_frame_pending = false;
        EncodeDecision::Encode { force_keyframe }
    }

    /// Reserves the next monotonic packet sequence number right when an encoded frame is emitted.
    pub fn commit_encoded_frame(&mut self) -> u64 {
        self.next_seq += 1;
        let seq = self.next_seq;
        self.in_flight.push_back(seq);
        self.last_encoded_seq = seq;
        seq
    }

    /// Reserves a sequence number for a settle still patch. `now` is the time at
    /// which `should_emit_still_patch` asked for it.
    pub fn commit_still_patch(&mut self, now: Instant) -> u64 {
        self.skip_still_patch(now);
        self.next_seq += 1;
        self.next_seq
    }

    /// Marks the settled picture as handled without a still patch. The capture cost the same
    /// time, so it also counts for the delay of the next one.
    pub fn skip_still_patch(&mut self, now: Instant) {
        self.still_patch_sent_for_seq = self.last_encoded_seq;
        self.still_pace.still_at = Some(now);
    }

    /// Reports whether to encode the settled picture again without new damage: a frame
    /// waits for credit, or a viewer waits for a keyframe.
    #[cfg(any(target_os = "linux", target_os = "windows", test))]
    #[must_use]
    pub fn should_resubmit_settled_frame(&self) -> bool {
        (self.settled_frame_pending || self.keyframe_requested) && self.has_credit()
    }

    /// Reports whether a `MediaStillPatch` is due (`StillPace`).
    #[must_use]
    pub fn should_emit_still_patch(&self, now: Instant) -> bool {
        if !self.still_patches_enabled || self.last_encoded_seq == 0 {
            return false;
        }
        if self.still_patch_sent_for_seq == self.last_encoded_seq {
            return false;
        }
        let Some(last_damage) = self.last_damage_at else {
            return false;
        };
        self.still_pace.is_due(last_damage, now)
    }

    /// Computes a deterministic SHA-256 cursor ID and reports whether the client
    /// needs the RGBA bitmap uploaded (`true` on first sight, `false` on cache hit).
    pub fn register_cursor_shape(
        &mut self,
        width: u32,
        height: u32,
        rgba: &[u8],
    ) -> (String, bool) {
        let mut hasher = Sha256::new();
        hasher.update(width.to_be_bytes());
        hasher.update(height.to_be_bytes());
        hasher.update(rgba);
        let digest = hasher.finalize();
        let id = format!(
            "{:02x}{:02x}{:02x}{:02x}{:02x}{:02x}{:02x}{:02x}",
            digest[0], digest[1], digest[2], digest[3], digest[4], digest[5], digest[6], digest[7]
        );
        let is_new = self.needs_cursor_image(&id);
        (id, is_new)
    }

    /// Reports whether the client still needs the image of a shape, and remembers that it gets it
    /// now.
    pub fn needs_cursor_image(&mut self, id: &str) -> bool {
        self.known_cursors.insert(id.into())
    }

    /// Selects the encoder tier for a requested viewport size and target FPS.
    #[must_use]
    pub const fn select_tier(max_width: i32, max_fps: i32) -> EncoderTier {
        if (max_width > 0 && max_width <= 960) || (max_fps > 0 && max_fps <= 15) {
            EncoderTier::Low
        } else {
            EncoderTier::High
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn native_regression_keeps_live_codec_and_feedback_tiers_independent() {
        let config = MediaStreamConfig {
            supported_codecs: vec![MediaCodec::Jpeg as i32],
            max_width: 800,
            max_height: 600,
            max_fps: 10,
            ..Default::default()
        };
        assert_eq!(
            live_codec(Some(&config), &[MediaCodec::H264, MediaCodec::Jpeg]),
            MediaCodec::Jpeg
        );
        assert_eq!(
            live_codec(Some(&config), &[MediaCodec::H264]),
            MediaCodec::Unspecified
        );
        assert_eq!(stream_dimensions(1600, 900, &config), (800, 450));
        let mut low = FlowController::new();
        low.apply_config(&config);
        let mut high = FlowController::new();
        let now = Instant::now();
        assert_eq!(low.paced_encode(now), Some(true));
        low.commit_encoded_frame();
        assert_eq!(low.paced_encode(now + Duration::from_millis(50)), None);
        assert_eq!(
            high.paced_encode(now + Duration::from_millis(50)),
            Some(true)
        );
        low.apply_feedback(&MediaFeedback {
            decode_queue_depth: 3,
            ..Default::default()
        });
        assert_eq!(low.target_fps(), 5);
        assert!(low.jpeg_quality() < high.jpeg_quality());
        assert!(low.live_bitrate(3000) < high.live_bitrate(3000));
        low.apply_feedback(&MediaFeedback {
            request_keyframe: true,
            ..Default::default()
        });
        assert!(low.should_resubmit_settled_frame());
        assert_eq!(low.paced_encode(now + Duration::from_secs(1)), Some(true));
    }

    #[test]
    fn pacing_reaches_the_configured_rate_with_a_16_ms_poll() {
        for fps in [60_u16, 30, 24, 15, 10] {
            let mut flow = FlowController::new();
            flow.apply_config(&MediaStreamConfig {
                max_fps: i32::from(fps),
                ..Default::default()
            });
            // The controller starts at 30 fps and approaches the configured rate.
            for _ in 0..30 {
                flow.apply_feedback(&MediaFeedback::default());
            }
            assert_eq!(flow.target_fps(), u32::from(fps));
            let start = Instant::now();
            let mut frames = 0_u16;
            // 625 polls of 16 ms are 10 seconds.
            for poll in 0..625 {
                if flow
                    .paced_encode(start + Duration::from_millis(16) * poll)
                    .is_some()
                {
                    frames += 1;
                    let last_decoded_seq = flow.commit_encoded_frame();
                    flow.apply_feedback(&MediaFeedback {
                        last_decoded_seq,
                        ..Default::default()
                    });
                }
            }
            let expected = fps * 10;
            assert!(
                frames >= expected * 95 / 100 && frames <= expected + 2,
                "{fps} fps gave {frames} frames in 10 s"
            );
        }
    }

    #[test]
    fn a_keyframe_request_waits_for_a_frame_also_before_the_first_one() {
        let mut flow = FlowController::new();
        flow.apply_feedback(&MediaFeedback {
            request_keyframe: true,
            ..Default::default()
        });
        assert!(flow.should_resubmit_settled_frame());
    }

    #[test]
    fn a_failed_encode_keeps_the_keyframe_request() {
        let now = Instant::now();
        let mut flow = FlowController::new();
        assert_eq!(flow.paced_encode(now), Some(true));
        flow.encode_failed(true, now);
        assert!(flow.should_resubmit_settled_frame());
        let later = now + Duration::from_secs(1);
        assert_eq!(flow.paced_encode(later), Some(true));
        flow.commit_encoded_frame();

        // A lost frame without a keyframe request still needs another attempt.
        let later = now + Duration::from_secs(2);
        assert_eq!(flow.paced_encode(later), Some(false));
        flow.encode_failed(false, later);
        assert!(flow.should_resubmit_settled_frame());
        let later = now + Duration::from_secs(3);
        assert_eq!(flow.paced_encode(later), Some(false));
    }

    #[test]
    fn an_idle_desktop_does_not_save_up_frames() {
        let now = Instant::now();
        let mut flow = FlowController::new();
        assert_eq!(flow.paced_encode(now), Some(true));
        flow.commit_encoded_frame();
        let after_idle = now + Duration::from_secs(60);
        let accepted = (0..10_u32)
            .filter(|step| {
                let at = after_idle + Duration::from_millis(1) * *step;
                let accepted = flow.paced_encode(at).is_some();
                if accepted {
                    let last_decoded_seq = flow.commit_encoded_frame();
                    flow.apply_feedback(&MediaFeedback {
                        last_decoded_seq,
                        ..Default::default()
                    });
                }
                accepted
            })
            .count();
        assert!(accepted <= 2, "{accepted} frames in 10 ms");
    }

    #[test]
    fn stream_size_uses_the_device_pixel_ratio_and_never_enlarges() {
        let config = |device_pixel_ratio| MediaStreamConfig {
            max_width: 1200,
            max_height: 800,
            device_pixel_ratio,
            ..Default::default()
        };
        assert_eq!(stream_dimensions(2560, 1440, &config(2.0)), (2400, 1350));
        assert_eq!(stream_dimensions(2560, 1440, &config(3.0)), (2560, 1440));
        for invalid in [0.0, -1.0, f64::NAN, f64::INFINITY] {
            assert_eq!(stream_dimensions(2400, 1350, &config(invalid)), (1200, 674));
        }
    }

    #[test]
    fn a_picture_is_never_larger_than_an_encoder_accepts() {
        let pane = MediaStreamConfig {
            max_width: 6000,
            max_height: 6000,
            device_pixel_ratio: 2.0,
            ..Default::default()
        };
        for (display, picture) in [
            ((3840, 2160), (3840, 2160)),
            ((4096, 2304), (4096, 2304)),
            ((5120, 2880), (4096, 2304)),
            ((6016, 3384), (4096, 2304)),
            // A display on its side, and one over two screens.
            ((2880, 5120), (2304, 4096)),
            ((7680, 1440), (4096, 768)),
        ] {
            assert_eq!(stream_dimensions(display.0, display.1, &pane), picture);
            assert_eq!(encoded_dimensions(display.0, display.1), picture);
        }
        let small_pane = MediaStreamConfig {
            max_width: 1000,
            ..pane
        };
        assert_eq!(stream_dimensions(5120, 2880, &small_pane), (2000, 1124));
    }

    #[test]
    fn a_reduced_picture_keeps_each_one_pixel_line() {
        for column in 0..6 {
            let mut pixels = vec![255_u8; 12 * 3 * 4];
            for row in 0..3 {
                pixels[(row * 12 + column) * 4..][..3].fill(0);
            }
            let reduced = resize_rgba(&pixels, 12, 3, 8, 2);
            assert_eq!(reduced.len(), 8 * 2 * 4);
            for row in reduced.as_chunks::<4>().0.chunks(8) {
                let lost: u32 = row.iter().map(|pixel| 255 - u32::from(pixel[0])).sum();
                // The line covers one of 12 columns, which is 2/3 of a reduced column.
                assert!((168..=172).contains(&lost), "column {column} lost {lost}");
                assert!(row.iter().all(|pixel| pixel[3] == 255));
            }
        }
    }

    #[test]
    fn a_reduced_uniform_picture_stays_uniform() {
        for value in [0_u8, 1, 127, 254, 255] {
            let reduced = resize_rgba(&vec![value; 1000 * 7 * 4], 1000, 7, 333, 3);
            assert_eq!(reduced, vec![value; 333 * 3 * 4]);
        }
        assert_eq!(resize_rgba(&[], 0, 0, 2, 2), Vec::<u8>::new());
    }

    #[test]
    fn credit_window_scales_with_rtt_and_caps_at_eight() {
        let mut fc = FlowController::new();
        assert_eq!(fc.max_in_flight, MIN_IN_FLIGHT);

        fc.apply_config(&MediaStreamConfig {
            max_fps: 30,
            enable_still_patches: true,
            ..Default::default()
        });
        fc.apply_feedback(&MediaFeedback {
            estimated_rtt_ms: 100,
            ..Default::default()
        });
        assert_eq!(fc.max_in_flight, 4);

        fc.apply_feedback(&MediaFeedback {
            estimated_rtt_ms: 2000,
            ..Default::default()
        });
        assert_eq!(fc.max_in_flight, MAX_IN_FLIGHT);
    }

    #[test]
    fn a_full_window_or_a_full_decoder_queue_leaves_no_credit() {
        let mut flow = FlowController::new();
        let queue = |flow: &mut FlowController, decode_queue_depth| {
            flow.apply_feedback(&MediaFeedback {
                decode_queue_depth,
                ..Default::default()
            });
            flow.has_credit()
        };
        assert!(flow.has_credit());
        assert!(queue(&mut flow, 3));
        assert!(!queue(&mut flow, 4), "the window is empty");
        assert!(queue(&mut flow, 0));
        for _ in 0..MIN_IN_FLIGHT {
            flow.commit_encoded_frame();
        }
        assert!(!flow.has_credit());
    }

    #[test]
    fn pre_encoder_drop_tracks_settled_resubmission() {
        let mut fc = FlowController::new();
        let t0 = Instant::now();

        // Two frames fill initial credit window (first forces keyframe).
        assert_eq!(
            fc.on_raw_frame(t0),
            EncodeDecision::Encode {
                force_keyframe: true
            }
        );
        let s1 = fc.commit_encoded_frame();
        assert_eq!(
            fc.on_raw_frame(t0),
            EncodeDecision::Encode {
                force_keyframe: false
            }
        );
        let s2 = fc.commit_encoded_frame();
        assert_eq!((s1, s2), (1, 2));

        // Third frame drops pre-encoder and schedules settled resubmission.
        assert_eq!(fc.on_raw_frame(t0), EncodeDecision::DropPreEncode);
        assert!(!fc.should_resubmit_settled_frame());

        // Ack opens credit and enables settled resubmission.
        fc.apply_feedback(&MediaFeedback {
            last_decoded_seq: 1,
            ..Default::default()
        });
        assert!(fc.should_resubmit_settled_frame());

        // 150ms settle patch triggers once per settled frame.
        assert!(!fc.should_emit_still_patch(t0 + Duration::from_millis(100)));
        assert!(fc.should_emit_still_patch(t0 + SETTLE_PATCH_DELAY));
        let _patch_seq = fc.commit_still_patch(t0 + SETTLE_PATCH_DELAY);
        assert!(!fc.should_emit_still_patch(t0 + Duration::from_millis(300)));
    }

    /// Polls each 10 ms until `end`, and returns the times of the stills in milliseconds.
    /// `change` and `pointer` report what happens at a time.
    fn still_times(
        end: u64,
        change: impl Fn(u64) -> bool,
        pointer: impl Fn(u64) -> bool,
    ) -> Vec<u64> {
        let start = Instant::now();
        let mut flow = FlowController::new();
        let mut stills = Vec::new();
        for at in (0..=end).step_by(10) {
            let now = start + Duration::from_millis(at);
            if pointer(at) {
                flow.note_pointer(now);
            }
            if change(at) {
                let decision = flow.on_raw_frame(now);
                assert!(matches!(decision, EncodeDecision::Encode { .. }));
                let last_decoded_seq = flow.commit_encoded_frame();
                flow.apply_feedback(&MediaFeedback {
                    last_decoded_seq,
                    ..Default::default()
                });
            }
            if flow.should_emit_still_patch(now) {
                flow.commit_still_patch(now);
                stills.push(at);
            }
        }
        stills
    }

    #[test]
    fn a_desktop_that_repaints_at_intervals_soon_gets_no_stills() {
        let blinks = |at| at < 10_000 && at % 500 == 0;
        assert_eq!(
            still_times(14_000, |at| blinks(at) || at == 13_000, |_| false),
            [150, 800, 10_100, 13_150],
            "the desktop that stays gets its still, and a quiet one gets it soon again"
        );
    }

    #[test]
    fn the_delay_of_a_still_has_a_limit() {
        let changes = |at| at < 20_000 && at % 2_010 == 0;
        let stills = still_times(20_100, changes, |_| false);
        assert_eq!(stills.len(), 10, "{stills:?}");
    }

    #[test]
    fn a_still_waits_for_the_end_of_the_pointer_input() {
        assert_eq!(
            still_times(2_000, |at| at == 0, |at| at == 0 || at == 400),
            [900]
        );
    }

    #[test]
    fn a_new_size_makes_one_still_due_after_the_last_change() {
        let start = Instant::now();
        let at = |ms| start + Duration::from_millis(ms);
        let mut flow = FlowController::new();
        // No viewer has a picture yet.
        flow.note_new_size(at(0));
        assert!(!flow.should_emit_still_patch(at(1_000)));

        flow.note_damage(at(1_000));
        flow.commit_encoded_frame();
        flow.commit_still_patch(at(1_150));
        // A user drags the edge of the pane, and the desktop stays as it is.
        for change in [5_000, 5_100, 5_200] {
            flow.note_new_size(at(change));
            assert!(!flow.should_emit_still_patch(at(change + 99)), "{change}");
        }
        assert!(flow.should_emit_still_patch(at(5_350)));
        flow.commit_still_patch(at(5_350));
        assert!(!flow.should_emit_still_patch(at(60_000)));
    }

    #[test]
    fn a_reset_forgets_the_pace_and_the_pointer() {
        let start = Instant::now();
        let at = |ms| start + Duration::from_millis(ms);
        let mut flow = FlowController::new();
        for change in [0, 300, 900] {
            flow.note_damage(at(change));
            flow.commit_encoded_frame();
            flow.commit_still_patch(at(change + 150));
        }
        flow.note_pointer(at(1_000));
        flow.reset();
        flow.note_damage(at(1_000));
        flow.commit_encoded_frame();
        assert!(flow.should_emit_still_patch(at(1_150)));
    }

    #[test]
    fn a_refused_still_counts_for_the_delay_of_the_next_one() {
        let start = Instant::now();
        let mut flow = FlowController::new();
        flow.note_damage(start);
        flow.commit_encoded_frame();
        flow.skip_still_patch(start + SETTLE_PATCH_DELAY);
        let change = start + Duration::from_millis(500);
        flow.note_damage(change);
        flow.commit_encoded_frame();
        assert!(!flow.should_emit_still_patch(change + SETTLE_PATCH_DELAY));
        assert!(flow.should_emit_still_patch(change + 2 * SETTLE_PATCH_DELAY));
    }

    #[test]
    fn aimd_reduces_fps_before_degrading_quantizer_and_caches_cursors() {
        let mut fc = FlowController::new();
        fc.apply_feedback(&MediaFeedback {
            decode_queue_depth: 4,
            ..Default::default()
        });
        assert_eq!(fc.target_fps(), 15);
        assert_eq!(fc.max_qp, QUANTIZER_FLOOR_QP);

        let (id1, new1) = fc.register_cursor_shape(16, 16, &[1, 2, 3, 4]);
        let (id2, new2) = fc.register_cursor_shape(16, 16, &[1, 2, 3, 4]);
        assert_eq!(id1, id2);
        assert!(new1);
        assert!(!new2);

        fc.reset();
        let (_, new3) = fc.register_cursor_shape(16, 16, &[1, 2, 3, 4]);
        assert!(new3, "a reset clears the cursor cache");
    }
}
