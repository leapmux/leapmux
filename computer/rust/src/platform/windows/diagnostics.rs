//! The technical reasons of failures, which `ComputerAvailability.diagnostics` returns.
//!
//! A message for the user states what stopped and what to do next. The name of a Windows
//! function and its error code do not help there, so they come here. No entry may hold content
//! of the desktop, such as the title of a window.

use std::collections::BTreeMap;
use std::sync::{Mutex, MutexGuard, PoisonError};

/// The parts of the backend that report a failure. Each one keeps only its last reason.
pub const SCREEN_CAPTURE: &str = "Screen capture";
pub const VIDEO_CONVERSION: &str = "Video conversion on the GPU";
pub const AUDIO_CAPTURE: &str = "Audio capture";
pub const CLIPBOARD: &str = "Clipboard";
pub const UI_AUTOMATION: &str = "UI Automation";

static REASONS: Mutex<BTreeMap<&'static str, String>> = Mutex::new(BTreeMap::new());

fn reasons() -> MutexGuard<'static, BTreeMap<&'static str, String>> {
    REASONS.lock().unwrap_or_else(PoisonError::into_inner)
}

/// Replaces the reason of `part`.
pub fn record(part: &'static str, reason: impl Into<String>) {
    reasons().insert(part, reason.into());
}

/// Removes the reason of a part that works again.
pub fn clear(part: &'static str) {
    reasons().remove(part);
}

/// Returns one line for each part with a failure.
#[must_use]
pub fn lines() -> Vec<String> {
    reasons()
        .iter()
        .map(|(part, reason)| format!("{part}: {reason}"))
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_part_keeps_its_last_reason_until_it_works_again() {
        // The other tests of this process never use this part.
        const PART: &str = "Test part";
        let own_lines = || {
            let mut lines = lines();
            lines.retain(|line| line.starts_with(PART));
            lines
        };
        assert_eq!(own_lines(), [""; 0]);
        record(PART, "first");
        record(PART, "second");
        assert_eq!(own_lines(), ["Test part: second"]);
        clear(PART);
        assert_eq!(own_lines(), [""; 0]);
    }
}
