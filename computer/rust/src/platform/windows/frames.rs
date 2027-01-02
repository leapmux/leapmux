//! The captured picture that a Windows session keeps, and the textures that hold it.
//!
//! No type here uses a Direct3D interface, so the tests run on every host.

use std::collections::VecDeque;
use std::sync::Arc;
use std::time::{Duration, Instant};

use crate::proto::leapmux::v1::MediaCursorUpdate;

/// Maximum textures of one size that `TexturePool` keeps for later pictures.
pub const MAX_POOLED_TEXTURES: usize = 8;

/// Maximum inputs that `EncoderInputs` keeps. An encoder with low latency returns each input
/// before it takes many more.
const MAX_ENCODER_INPUTS: usize = 16;

/// A source that nobody read for a longer time can return a picture from the past.
const MAX_READ_GAP: Duration = Duration::from_millis(500);

/// Reports whether the next picture of a source can be from the past. It can then show what the
/// user closed meanwhile, such as a prompt for a password.
///
/// `stays_current` states that the source adds each change to one picture, whoever reads it.
/// `last_read` is `None` for a source that nobody read.
#[must_use]
pub fn is_outdated(stays_current: bool, last_read: Option<Instant>, now: Instant) -> bool {
    !stays_current
        && last_read.is_none_or(|last| now.saturating_duration_since(last) > MAX_READ_GAP)
}

/// A new picture of the capture source.
#[derive(Debug)]
pub struct Captured<P> {
    pub picture: P,
    /// The source drew the desktop since its previous picture.
    pub is_damaged: bool,
    pub cursor: Option<MediaCursorUpdate>,
}

/// What a read of the capture source gave.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum CaptureRead {
    /// No new picture. The last one still shows the present desktop.
    Nothing,
    /// A new picture with the same pixels, because only the pointer changed.
    Pointer,
    /// A new picture with other pixels.
    Change,
}

/// Calls `read` with the remaining time until a picture shows a change of the desktop, or until
/// `limit` passed.
///
/// A source returns at once when only the pointer moved. An action moves the pointer first, and
/// the application reacts later.
///
/// # Errors
/// Returns the error of `read`.
pub fn wait_for_change<E>(
    limit: Duration,
    mut read: impl FnMut(Duration) -> Result<CaptureRead, E>,
) -> Result<(), E> {
    let deadline = Instant::now() + limit;
    loop {
        let left = deadline.saturating_duration_since(Instant::now());
        // Without a picture, the source waited for the remaining time, or it does not work.
        if read(left)? != CaptureRead::Pointer || left.is_zero() {
            return Ok(());
        }
    }
}

/// Owns each picture that the capture source returns, whoever asked for it.
///
/// The source reports each change once. A screenshot that takes a picture therefore must not
/// hide its change from the stream, and a request on a still desktop needs the last picture.
#[derive(Debug)]
pub struct CaptureInbox<P> {
    latest: Option<P>,
    is_damaged: bool,
    cursor: Option<MediaCursorUpdate>,
}

impl<P> Default for CaptureInbox<P> {
    fn default() -> Self {
        Self {
            latest: None,
            is_damaged: false,
            cursor: None,
        }
    }
}

impl<P> CaptureInbox<P> {
    /// Takes the next picture with `capture`, and stores it only when `permit` accepts it.
    ///
    /// Each picture of a stream, a recording or a reply comes from the inbox, so a refused one is in
    /// none of them. `permit` runs after the capture: what it finds on the desktop is then at
    /// least as new as the picture.
    ///
    /// # Errors
    /// Returns the error of `capture` or of `permit`. The last picture stays.
    pub fn read<E>(
        &mut self,
        capture: impl FnOnce() -> Result<Option<Captured<P>>, E>,
        permit: impl FnOnce(&P) -> Result<(), E>,
    ) -> Result<CaptureRead, E> {
        let Some(captured) = capture()? else {
            return Ok(CaptureRead::Nothing);
        };
        permit(&captured.picture)?;
        Ok(self.record(captured))
    }

    /// Stores a new picture.
    ///
    /// A new source can report a move of the pointer before it drew the desktop. That picture
    /// shows nothing of the desktop, so only its pointer is stored.
    fn record(
        &mut self,
        Captured {
            picture,
            is_damaged,
            cursor,
        }: Captured<P>,
    ) -> CaptureRead {
        self.is_damaged |= is_damaged;
        let read = if is_damaged {
            CaptureRead::Change
        } else if self.latest.is_some() {
            CaptureRead::Pointer
        } else {
            CaptureRead::Nothing
        };
        if read != CaptureRead::Nothing {
            self.latest = Some(picture);
        }
        if let Some(mut cursor) = cursor {
            // The source sends a shape once, so a later move must not drop it.
            if let Some(waiting) = self
                .cursor
                .take()
                .filter(|waiting| cursor.rgba.is_empty() && !waiting.rgba.is_empty())
            {
                cursor.rgba = waiting.rgba;
                cursor.width = waiting.width;
                cursor.height = waiting.height;
                cursor.hotspot_x = waiting.hotspot_x;
                cursor.hotspot_y = waiting.hotspot_y;
            }
            self.cursor = Some(cursor);
        }
        read
    }

    /// The present picture of the display. No newer one exists after a timeout of the source.
    #[must_use]
    pub const fn latest(&self) -> Option<&P> {
        self.latest.as_ref()
    }

    /// Reports whether the pixels changed after the previous call.
    pub const fn take_damage(&mut self) -> bool {
        std::mem::replace(&mut self.is_damaged, false)
    }

    pub const fn take_cursor(&mut self) -> Option<MediaCursorUpdate> {
        self.cursor.take()
    }

    pub fn clear(&mut self) {
        *self = Self::default();
    }
}

/// The delay before the second attempt to open a capture source. Each further one doubles it.
const FIRST_RETRY_DELAY: Duration = Duration::from_millis(100);

/// The number of failures in a row after which a stream stops waiting for the capture. The
/// attempts before it take about three seconds, and a driver that restarts is back by then.
const MAX_CAPTURE_FAILURES: u32 = 6;

/// Paces the attempts to open a capture source that fails. The poll runs every 16 ms, and each
/// attempt creates a GPU device.
#[derive(Debug, Default)]
pub struct CaptureRetry {
    failures: u32,
    next_attempt: Option<Instant>,
}

impl CaptureRetry {
    /// Reports whether the next attempt may start.
    #[must_use]
    pub fn is_due(&self, now: Instant) -> bool {
        self.next_attempt.is_none_or(|next| now >= next)
    }

    /// Records that the source did not open, or that it ended.
    pub fn failed(&mut self, now: Instant) {
        self.next_attempt = Some(now + FIRST_RETRY_DELAY * 2_u32.pow(self.failures));
        self.failures = (self.failures + 1).min(MAX_CAPTURE_FAILURES);
    }

    /// Records a picture, which shows that the source works.
    pub fn succeeded(&mut self) {
        *self = Self::default();
    }

    /// Reports whether the last attempt failed.
    #[must_use]
    pub const fn is_failing(&self) -> bool {
        self.failures > 0
    }

    /// Reports whether so many attempts failed that a stream must tell the user.
    #[must_use]
    pub const fn is_exhausted(&self) -> bool {
        self.failures >= MAX_CAPTURE_FAILURES
    }
}

/// Gives each picture a texture that nobody else uses.
///
/// The owner of a picture holds an `Arc` of its texture. The pool uses the texture again only
/// after the last owner dropped it, so a later picture never replaces the pixels of a picture
/// that an encoder still has to read.
#[derive(Debug)]
pub struct TexturePool<T> {
    size: (u32, u32),
    textures: Vec<Arc<T>>,
}

impl<T> Default for TexturePool<T> {
    fn default() -> Self {
        Self {
            size: (0, 0),
            textures: Vec::new(),
        }
    }
}

impl<T> TexturePool<T> {
    /// Returns an unused texture of `size`, and calls `create` when the pool has none.
    ///
    /// # Errors
    /// Returns the error of `create`.
    pub fn take(
        &mut self,
        size: (u32, u32),
        create: impl FnOnce() -> Result<T, String>,
    ) -> Result<Arc<T>, String> {
        if self.size != size {
            self.textures.clear();
            self.size = size;
        }
        // The pool alone holds a texture with one owner, and only the pool can give it away.
        if let Some(unused) = self
            .textures
            .iter()
            .find(|texture| Arc::strong_count(texture) == 1)
        {
            return Ok(Arc::clone(unused));
        }
        let texture = Arc::new(create()?);
        if self.textures.len() < MAX_POOLED_TEXTURES {
            self.textures.push(Arc::clone(&texture));
        }
        Ok(texture)
    }
}

/// The inputs that an encoder accepted and did not return yet.
///
/// `K` is what must stay alive until then, such as the texture of the input. The encoder
/// returns the inputs in order, because it makes no B-frames.
#[derive(Debug)]
pub struct EncoderInputs<K> {
    /// The presentation time, the capture time and the kept value of each input.
    waiting: VecDeque<(i64, i64, K)>,
}

impl<K> Default for EncoderInputs<K> {
    fn default() -> Self {
        Self {
            waiting: VecDeque::new(),
        }
    }
}

impl<K> EncoderInputs<K> {
    pub fn accepted(&mut self, presentation_time: i64, captured_unix_us: i64, keep: K) {
        if self.waiting.len() >= MAX_ENCODER_INPUTS {
            self.waiting.pop_front();
        }
        self.waiting
            .push_back((presentation_time, captured_unix_us, keep));
    }

    /// Drops the inputs up to `latest`, a presentation time between the returned input and the
    /// next one. Returns the capture time of the returned input, or 0 when none waits.
    pub fn returned(&mut self, latest: i64) -> i64 {
        let mut captured = 0;
        while let Some((_, captured_unix_us, _)) =
            self.waiting.pop_front_if(|(time, ..)| *time <= latest)
        {
            captured = captured_unix_us;
        }
        captured
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Records a picture that every check permits.
    fn record(
        inbox: &mut CaptureInbox<u32>,
        picture: u32,
        is_damaged: bool,
        cursor: Option<MediaCursorUpdate>,
    ) -> CaptureRead {
        let captured = Captured {
            picture,
            is_damaged,
            cursor,
        };
        let read = inbox.read(|| Ok::<_, String>(Some(captured)), |_| Ok(()));
        read.unwrap()
    }

    #[test]
    fn a_refused_picture_never_enters_the_inbox() {
        use std::cell::Cell;

        let mut inbox = CaptureInbox::default();
        record(&mut inbox, 1, true, None);
        assert!(inbox.take_damage());

        // Something opens while the source takes the picture. Only a check after the capture finds
        // it.
        let is_open = Cell::new(false);
        let captured = Captured {
            picture: 2,
            is_damaged: true,
            cursor: Some(MediaCursorUpdate::default()),
        };
        let read = inbox.read(
            || {
                is_open.set(true);
                Ok(Some(captured))
            },
            |picture| {
                assert_eq!(*picture, 2);
                if is_open.get() {
                    return Err("open");
                }
                Ok(())
            },
        );
        assert_eq!(read, Err("open"));
        assert_eq!(inbox.latest(), Some(&1));
        assert!(!inbox.take_damage() && inbox.take_cursor().is_none());

        // A source that fails or that has no new picture needs no check.
        let check = |_: &u32| panic!("there is no picture");
        assert_eq!(inbox.read(|| Err("lost"), check), Err("lost"));
        let read = inbox.read(|| Ok::<_, &str>(None), check);
        assert_eq!(read, Ok(CaptureRead::Nothing));
        assert_eq!(inbox.latest(), Some(&1));
    }

    #[test]
    fn a_picture_after_a_pause_of_the_reader_can_be_from_the_past() {
        let start = Instant::now();
        let after = |milliseconds| start + Duration::from_millis(milliseconds);
        for (stays_current, last_read, now, expected) in [
            (false, Some(start), after(16), false),
            (false, Some(start), after(500), false),
            (false, Some(start), after(501), true),
            (false, None, start, true),
            (true, Some(start), after(60_000), false),
            (true, None, start, false),
        ] {
            assert_eq!(is_outdated(stays_current, last_read, now), expected);
        }
    }

    #[test]
    fn a_screenshot_does_not_hide_a_change_from_the_stream() {
        let mut inbox = CaptureInbox::default();
        record(&mut inbox, 1, true, None);
        assert!(inbox.take_damage());
        assert!(!inbox.take_damage());

        // A screenshot takes picture 2 with a change and a new cursor.
        let shape = MediaCursorUpdate {
            x: 5.0,
            width: 2,
            height: 1,
            hotspot_x: 1,
            rgba: vec![9; 8],
            ..Default::default()
        };
        record(&mut inbox, 2, true, Some(shape));
        // The next picture has a move of the pointer alone.
        let moved = MediaCursorUpdate {
            x: 7.0,
            ..Default::default()
        };
        assert_eq!(
            record(&mut inbox, 3, false, Some(moved)),
            CaptureRead::Pointer
        );

        assert!(inbox.take_damage());
        let cursor = inbox.take_cursor().unwrap();
        assert_eq!((cursor.x, cursor.width, cursor.hotspot_x), (7.0, 2, 1));
        assert_eq!(cursor.rgba, [9; 8]);
        assert!(inbox.take_cursor().is_none());
    }

    #[test]
    fn a_still_desktop_keeps_its_last_picture_until_the_inbox_is_cleared() {
        let mut inbox = CaptureInbox::default();
        assert!(inbox.latest().is_none());
        assert_eq!(record(&mut inbox, 1, true, None), CaptureRead::Change);
        for _ in 0..2 {
            assert_eq!(inbox.latest(), Some(&1));
        }
        record(&mut inbox, 2, true, Some(MediaCursorUpdate::default()));
        inbox.clear();
        assert!(inbox.latest().is_none());
        assert!(!inbox.take_damage() && inbox.take_cursor().is_none());
    }

    #[test]
    fn a_picture_from_before_the_first_one_of_the_desktop_gives_only_its_pointer() {
        let mut inbox = CaptureInbox::default();
        let pointer = |x| {
            Some(MediaCursorUpdate {
                x,
                ..Default::default()
            })
        };
        // Desktop Duplication reports the pointer, and its surface is still black.
        assert_eq!(
            record(&mut inbox, 0, false, pointer(5.0)),
            CaptureRead::Nothing
        );
        assert!(inbox.latest().is_none() && !inbox.take_damage());
        assert_eq!(inbox.take_cursor().unwrap().x, 5.0);

        assert_eq!(record(&mut inbox, 1, true, None), CaptureRead::Change);
        assert!(inbox.take_damage());
        assert_eq!(
            record(&mut inbox, 2, false, pointer(6.0)),
            CaptureRead::Pointer
        );
        assert_eq!(inbox.latest(), Some(&2));
    }

    #[test]
    fn the_wait_for_the_effect_of_an_action_ignores_the_pointer() {
        use CaptureRead::{Change, Nothing, Pointer};
        const LIMIT: Duration = Duration::from_secs(60);

        let wait = |limit, reads: &[CaptureRead]| {
            let mut left = reads.iter().copied();
            let mut times = Vec::new();
            wait_for_change(limit, |time| {
                times.push(time);
                Ok::<_, String>(left.next().expect("the wait is over"))
            })
            .unwrap();
            assert!(times.iter().all(|time| *time <= limit));
            times.len()
        };
        // The click moves the pointer, and the menu opens after that.
        assert_eq!(wait(LIMIT, &[Pointer, Pointer, Change]), 3);
        assert_eq!(wait(LIMIT, &[Change]), 1);
        // The source found no change in the remaining time.
        assert_eq!(wait(LIMIT, &[Pointer, Nothing]), 2);
        assert_eq!(wait(LIMIT, &[Nothing]), 1);
        // A request without a wait takes one picture.
        assert_eq!(wait(Duration::ZERO, &[Pointer]), 1);

        let failed = wait_for_change(LIMIT, |_| Err("lost".to_string()));
        assert_eq!(failed, Err("lost".into()));
    }

    #[test]
    fn a_pointer_that_never_stops_does_not_extend_the_wait() {
        let limit = Duration::from_millis(20);
        let start = Instant::now();
        let waited = wait_for_change(limit, |_| {
            std::thread::sleep(Duration::from_millis(1));
            Ok::<_, String>(CaptureRead::Pointer)
        });
        assert_eq!(waited, Ok(()));
        assert!(start.elapsed() >= limit);
    }

    #[test]
    fn a_capture_that_fails_is_opened_again_with_growing_delays() {
        let start = Instant::now();
        let mut retry = CaptureRetry::default();
        assert!(retry.is_due(start) && !retry.is_failing());
        let mut attempts = Vec::new();
        // The poll of ten seconds.
        for poll in 0..625 {
            let now = start + Duration::from_millis(16) * poll;
            if retry.is_exhausted() {
                break;
            }
            if retry.is_due(now) {
                attempts.push((now - start).as_millis());
                retry.failed(now);
            }
        }
        assert_eq!(attempts, [0, 112, 320, 720, 1520, 3120]);
        assert!(retry.is_failing() && retry.is_exhausted());

        // A request after the limit tries again, and one picture ends the series.
        let later = start + Duration::from_secs(60);
        assert!(retry.is_due(later));
        for _ in 0..100 {
            retry.failed(later);
        }
        assert!(!retry.is_due(later) && retry.is_due(later + Duration::from_secs(7)));
        retry.succeeded();
        assert!(retry.is_due(later) && !retry.is_failing() && !retry.is_exhausted());
    }

    #[test]
    fn a_texture_is_used_again_only_after_its_last_owner_dropped_it() {
        let mut pool = TexturePool::default();
        let mut created = 0;
        let mut take = |size| {
            pool.take(size, || {
                created += 1;
                Ok(created)
            })
            .unwrap()
        };
        let first = take((4, 4));
        let queued = Arc::clone(&first);
        drop(first);
        let second = take((4, 4));
        assert_ne!(queued, second, "an encoder still holds the first texture");
        drop(queued);
        assert_eq!(*take((4, 4)), 1);
        // Another size never receives an old texture.
        assert_eq!(*take((8, 8)), 3);
        assert_eq!(*take((4, 4)), 4);
    }

    #[test]
    fn a_failed_texture_is_reported_and_leaves_the_pool_usable() {
        let mut pool = TexturePool::<u32>::default();
        assert!(pool.take((4, 4), || Err("no memory".into())).is_err());
        assert_eq!(*pool.take((4, 4), || Ok(7)).unwrap(), 7);
    }

    #[test]
    fn an_encoder_input_lives_until_its_output_returns() {
        let mut inputs = EncoderInputs::default();
        let texture = Arc::new(());
        for index in 0..3 {
            inputs.accepted(index * 10, 100 + index, Arc::clone(&texture));
        }
        assert_eq!(Arc::strong_count(&texture), 4);
        // The encoder returned the time 1 for the input at 0.
        assert_eq!(inputs.returned(1 + 5), 100);
        assert_eq!(Arc::strong_count(&texture), 3);
        // The encoder dropped the input at 10.
        assert_eq!(inputs.returned(20 + 5), 102);
        assert_eq!(Arc::strong_count(&texture), 1);
        assert_eq!(inputs.returned(90), 0, "no input waits");

        for time in 0..100 {
            inputs.accepted(time, time, Arc::clone(&texture));
        }
        assert_eq!(Arc::strong_count(&texture), 1 + MAX_ENCODER_INPUTS);
    }
}
