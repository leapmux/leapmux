//! The rules for a recording that do not depend on the operating system: when it gets a
//! keyframe, and which of its pictures one page of the playback shows.

#[cfg(any(target_os = "linux", target_os = "windows", test))]
use std::time::{Duration, Instant};

/// The error for a page whose decoding took too long.
pub const DECODING_TOO_SLOW: &str = "The recording did not decode in time. Try again";

/// The highest number of pictures in one page of decoded frames.
const MAX_PAGE_FRAMES: i32 = 30;
/// The shortest time between two pictures of a page, which is one picture at 30 fps.
const MIN_FRAME_STEP_MS: i64 = 33;

/// The time between two keyframes of a recording whose request gives none.
#[cfg(any(target_os = "linux", target_os = "windows", test))]
const DEFAULT_KEYFRAME_INTERVAL: Duration = Duration::from_secs(10);

/// Requests a keyframe of a recording after a time, and not after a number of pictures: a still
/// desktop gives few pictures, and a clip can start only at a keyframe.
#[cfg(any(target_os = "linux", target_os = "windows", test))]
#[derive(Debug)]
pub struct KeyframeSchedule {
    interval: Duration,
    last: Option<Instant>,
}

#[cfg(any(target_os = "linux", target_os = "windows", test))]
impl Default for KeyframeSchedule {
    fn default() -> Self {
        Self::new(0)
    }
}

#[cfg(any(target_os = "linux", target_os = "windows", test))]
impl KeyframeSchedule {
    #[must_use]
    pub fn new(interval_ms: i32) -> Self {
        let interval = match u64::try_from(interval_ms) {
            Ok(milliseconds) if milliseconds > 0 => Duration::from_millis(milliseconds),
            _ => DEFAULT_KEYFRAME_INTERVAL,
        };
        Self {
            interval,
            last: None,
        }
    }

    /// Reports whether the next picture must be a keyframe.
    #[must_use]
    pub fn is_due(&self, now: Instant) -> bool {
        self.last
            .is_none_or(|last| now.saturating_duration_since(last) >= self.interval)
    }

    /// Reports whether no keyframe was sent since the start or the last request. The next
    /// picture must then not wait for a change of the desktop.
    #[cfg(any(target_os = "windows", test))]
    #[must_use]
    pub const fn is_first(&self) -> bool {
        self.last.is_none()
    }

    /// Records the request for a keyframe that an encoder got.
    pub const fn sent(&mut self, now: Instant) {
        self.last = Some(now);
    }

    /// Makes the next picture a keyframe, such as after the loss of the encoder.
    pub const fn request(&mut self) {
        self.last = None;
    }
}

/// The frame rate of a recording, and of a transcoded Browser stream.
pub const RECORDING_FPS: u32 = 30;

/// Limits the pictures of a recording to `RECORDING_FPS`, which its encoder expects.
#[cfg(any(target_os = "linux", target_os = "windows", test))]
#[derive(Debug, Default)]
pub struct RecordingPace {
    next_due: Option<Instant>,
}

#[cfg(any(target_os = "linux", target_os = "windows", test))]
impl RecordingPace {
    /// Reports whether the recording takes a picture now. The caller keeps a change that must
    /// wait, and asks again.
    pub fn takes(&mut self, now: Instant) -> bool {
        const INTERVAL: Duration = Duration::from_nanos(1_000_000_000 / RECORDING_FPS as u64);
        if self.next_due.is_some_and(|due| now < due) {
            return false;
        }
        // Each poll comes a little after the due time. A schedule from the due time makes up for
        // that delay, and `max` drops the pictures that a still desktop did not need.
        self.next_due = Some((self.next_due.unwrap_or(now) + INTERVAL).max(now));
        true
    }
}

/// Selects the pictures of one page of decoded frames, in the order of their time.
#[derive(Debug)]
pub struct DecodePacing {
    next_due_ms: i64,
    step_ms: i64,
    remaining: i32,
}

impl DecodePacing {
    /// A `target_fps` of 0 selects only the first picture at or after `start_offset_ms`.
    #[must_use]
    pub fn new(start_offset_ms: i64, max_frames: i32, target_fps: i32) -> Self {
        let (step_ms, remaining) = if target_fps <= 0 {
            (0, 1)
        } else {
            (
                (1_000 / i64::from(target_fps)).max(MIN_FRAME_STEP_MS),
                max_frames.clamp(1, MAX_PAGE_FRAMES),
            )
        };
        Self {
            next_due_ms: start_offset_ms,
            step_ms,
            remaining,
        }
    }

    /// The earliest time of the next picture that the page takes.
    #[must_use]
    pub const fn next_due_ms(&self) -> i64 {
        self.next_due_ms
    }

    /// Reports whether the page takes the picture at `offset_ms`.
    pub fn takes(&mut self, offset_ms: i64) -> bool {
        if self.is_full() || offset_ms < self.next_due_ms {
            return false;
        }
        self.remaining -= 1;
        self.next_due_ms = offset_ms + self.step_ms;
        true
    }

    /// Reports whether the page takes no more pictures.
    #[must_use]
    pub const fn is_full(&self) -> bool {
        self.remaining == 0
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_recording_takes_at_most_thirty_pictures_each_second_and_loses_no_last_change() {
        let start = Instant::now();
        let taken = |changes: &[u64]| {
            let mut pace = RecordingPace::default();
            let mut waiting = false;
            (0..1_000)
                .step_by(16)
                .filter(|offset| {
                    waiting |= changes.contains(offset);
                    let takes = waiting && pace.takes(start + Duration::from_millis(*offset));
                    waiting &= !takes;
                    takes
                })
                .collect::<Vec<_>>()
        };
        assert_eq!(taken(&[0, 16, 32]), [0, 48]);
        let always: Vec<_> = (0..1_000).step_by(16).collect();
        assert!((29..=31).contains(&taken(&always).len()));
        // A picture after a pause needs no wait.
        assert_eq!(taken(&[0, 800]), [0, 800]);
        assert_eq!(taken(&[]), [0_u64; 0]);
    }

    #[test]
    fn a_recording_gets_a_keyframe_after_the_requested_time() {
        let start = Instant::now();
        let keyframes = |interval_ms, picture_ms: u64| {
            let mut schedule = KeyframeSchedule::new(interval_ms);
            (0..=6_000 / picture_ms)
                .map(|index| index * picture_ms)
                .filter(|&offset| {
                    let now = start + Duration::from_millis(offset);
                    let is_due = schedule.is_due(now);
                    if is_due {
                        schedule.sent(now);
                    }
                    is_due
                })
                .collect::<Vec<_>>()
        };
        // A desktop with two changes per second has 300 pictures only after 150 seconds.
        assert_eq!(keyframes(2_000, 500), [0, 2_000, 4_000, 6_000]);
        assert_eq!(keyframes(2_000, 40), [0, 2_000, 4_000, 6_000]);
        for invalid in [0, -1] {
            assert_eq!(keyframes(invalid, 500), [0], "the default is 10 seconds");
        }

        let mut schedule = KeyframeSchedule::new(2_000);
        assert!(schedule.is_first());
        schedule.sent(start);
        assert!(!schedule.is_due(start) && !schedule.is_first());
        // A keyframe that is only due waits for the next change of the desktop.
        assert!(!schedule.is_first() && schedule.is_due(start + Duration::from_secs(9)));
        schedule.request();
        assert!(schedule.is_due(start) && schedule.is_first());
    }

    #[test]
    fn a_page_takes_pictures_at_the_requested_rate_up_to_its_limit() {
        let taken = |start, max_frames, target_fps| {
            let mut pacing = DecodePacing::new(start, max_frames, target_fps);
            let offsets: Vec<i64> = (0..100)
                .map(|i| i * 33)
                .filter(|&o| pacing.takes(o))
                .collect();
            (offsets, pacing.is_full())
        };
        assert_eq!(taken(40, 3, 30), (vec![66, 99, 132], true));
        assert_eq!(taken(0, 3, 10), (vec![0, 132, 264], true));
        assert_eq!(taken(0, 0, 30), (vec![0], true));
        assert_eq!(taken(0, 1_000, 30).0.len(), 30);
        assert_eq!(taken(0, 5, 120), (vec![0, 33, 66, 99, 132], true));
        assert_eq!(taken(3_200, 5, 30), (vec![3_201, 3_234, 3_267], false));
        assert_eq!(taken(4_000, 5, 30), (vec![], false));
    }

    #[test]
    fn a_rate_of_zero_selects_one_exact_picture() {
        let mut pacing = DecodePacing::new(100, 30, 0);
        assert!(!pacing.takes(99));
        assert!(pacing.takes(100));
        assert!(!pacing.takes(101));
    }
}
