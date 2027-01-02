//! Keeps the display of this Mac on while somebody watches it from remote, and turns it on.
//!
//! macOS gives no picture of a display that sleeps, and LeapMux sends no input meanwhile. A person
//! at another computer can press no key of this Mac, so nobody there could wake the display.
//!
//! The Worker keeps the Mac itself awake (`wakelock_darwin.go`), and this module only the display.
//! macOS ends each assertion with the process that created it, so a crash leaves nothing behind.
//!
//! `IOKit/pwr_mgt/IOPMLib.h` has the documentation of the calls:
//! - <https://developer.apple.com/documentation/iokit/kiopmassertiontypepreventuseridledisplaysleep>
//! - <https://developer.apple.com/documentation/iokit/1557127-iopmassertiondeclareuseractivity>

use std::io::{self, Write};
use std::time::{Duration, Instant};

use crate::platform::macos::bridge;

/// The ID of a power assertion, and `NONE` for no assertion.
type AssertionId = u32;
const NONE: AssertionId = 0;

/// The time between two reports of an activity. The shortest sleep time of a display that System
/// Settings offers is one minute.
const ACTIVITY_INTERVAL: Duration = Duration::from_secs(30);

/// The time between two attempts to turn the display on. A viewer sends many inputs each second.
const WAKE_INTERVAL: Duration = Duration::from_secs(1);

/// The calls of macOS. Each one returns `NONE` when macOS refuses it.
pub(super) struct PowerCalls {
    /// Keeps the display on until `release`. A display that sleeps already stays off.
    pub keep_on: Box<dyn Fn() -> AssertionId>,
    /// Reports an activity of a user, which turns the display on. The sleep time of the display then
    /// starts again. The parameter is the result of the last call.
    pub report_activity: Box<dyn Fn(AssertionId) -> AssertionId>,
    pub release: Box<dyn Fn(AssertionId)>,
}

impl PowerCalls {
    fn system() -> Self {
        // SAFETY: The calls take and return only numbers.
        unsafe {
            Self {
                keep_on: Box::new(|| bridge::lmx_macos_display_keep_on()),
                report_activity: Box::new(|last| bridge::lmx_macos_display_report_activity(last)),
                release: Box::new(|id| bridge::lmx_macos_assertion_release(id)),
            }
        }
    }
}

/// What LeapMux asked macOS for.
pub(super) struct DisplayPower {
    calls: PowerCalls,
    /// The assertion that keeps the display on, or `None` while nobody watches. It is `NONE` when
    /// macOS refused it.
    kept_on: Option<AssertionId>,
    activity: AssertionId,
    reported_at: Option<Instant>,
}

impl DisplayPower {
    /// Asks macOS.
    pub(super) fn system() -> Self {
        Self::new(PowerCalls::system())
    }

    pub(super) const fn new(calls: PowerCalls) -> Self {
        Self {
            calls,
            kept_on: None,
            activity: NONE,
            reported_at: None,
        }
    }

    /// Keeps the display on while somebody watches it. Returns true when a view begins. The display can
    /// sleep at that moment, and then it needs `report_use`.
    pub(super) fn set_watched(&mut self, is_watched: bool) -> bool {
        if is_watched == self.kept_on.is_some() {
            return false;
        }
        if let Some(id) = self.kept_on.take() {
            self.release(id);
            return false;
        }
        let id = (self.calls.keep_on)();
        self.kept_on = Some(id);
        if id == NONE {
            let _ = writeln!(
                io::stderr(),
                "leapmux-computer-use: macOS does not let LeapMux keep the display on. The picture stops when the display sleeps"
            );
        }
        true
    }

    /// Reports that a remote user or an agent uses the desktop now. It turns on a display that sleeps.
    ///
    /// macOS keeps the display on for its ordinary sleep time after it, as after a key press at the Mac.
    /// So nothing ends this assertion at the end of the use.
    pub(super) fn report_use(&mut self, now: Instant, is_asleep: bool) {
        let interval = if is_asleep {
            WAKE_INTERVAL
        } else {
            ACTIVITY_INTERVAL
        };
        if self
            .reported_at
            .is_some_and(|last| now.saturating_duration_since(last) < interval)
        {
            return;
        }
        if is_asleep {
            // Only a new assertion turns the display on. Somebody can switch the display off while
            // the last one still counts, such as with a hot corner.
            self.release(self.activity);
            self.activity = NONE;
        }
        self.activity = (self.calls.report_activity)(self.activity);
        self.reported_at = Some(now);
    }

    /// Takes back everything, at the end of the companion.
    pub(super) fn release_all(&mut self) {
        self.set_watched(false);
        self.release(self.activity);
        self.activity = NONE;
        self.reported_at = None;
    }

    /// Makes the next report count, as if enough time passed.
    #[cfg(test)]
    pub(super) const fn forget_last_report(&mut self) {
        self.reported_at = None;
    }

    fn release(&self, id: AssertionId) {
        if id != NONE {
            (self.calls.release)(id);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::platform::macos::test_desktop::{PowerCall, PowerLog};

    fn power() -> (DisplayPower, PowerLog) {
        let log = PowerLog::default();
        (DisplayPower::new(log.calls()), log)
    }

    #[test]
    fn the_display_stays_on_from_the_begin_to_the_end_of_a_view() {
        let (mut power, log) = power();
        assert!(!power.set_watched(false));
        assert!(power.set_watched(true));
        // Each poll states it again.
        assert!(!power.set_watched(true));
        assert_eq!(log.take(), [PowerCall::KeepOn(1)]);
        assert!(!power.set_watched(false));
        assert!(!power.set_watched(false));
        assert_eq!(log.take(), [PowerCall::Release(1)]);
        assert!(power.set_watched(true), "the next view");
        assert_eq!(log.take(), [PowerCall::KeepOn(2)]);
    }

    #[test]
    fn a_refused_request_is_not_repeated_with_each_poll() {
        let (mut power, log) = power();
        log.refuse();
        assert!(power.set_watched(true));
        assert!(!power.set_watched(true));
        power.set_watched(false);
        power.release_all();
        assert_eq!(log.take(), [PowerCall::KeepOn(NONE)]);
    }

    #[test]
    fn an_activity_keeps_its_assertion_and_a_wake_needs_a_new_one() {
        let (mut power, log) = power();
        let start = Instant::now();
        let at = |seconds| start + Duration::from_secs(seconds);
        for (second, is_asleep, expected) in [
            (0, false, &[PowerCall::Activity { last: NONE, id: 1 }][..]),
            (29, false, &[]),
            (30, false, &[PowerCall::Activity { last: 1, id: 1 }]),
            // Somebody switched the display off.
            (
                31,
                true,
                &[
                    PowerCall::Release(1),
                    PowerCall::Activity { last: NONE, id: 2 },
                ],
            ),
            // The display needs a moment.
            (31, true, &[]),
            (
                32,
                true,
                &[
                    PowerCall::Release(2),
                    PowerCall::Activity { last: NONE, id: 3 },
                ],
            ),
            (33, false, &[]),
        ] {
            power.report_use(at(second), is_asleep);
            assert_eq!(log.take(), expected, "second {second}");
        }
        power.set_watched(true);
        log.take();
        power.release_all();
        assert_eq!(log.take(), [PowerCall::Release(4), PowerCall::Release(3)]);
        power.release_all();
        assert_eq!(log.take(), []);
    }
}
