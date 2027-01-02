//! A text that an action types.

#[cfg(any(target_os = "macos", target_os = "windows", test))]
use crate::backend::BackendError;
#[cfg(any(target_os = "macos", target_os = "windows", test))]
use crate::session::InputPermit;

/// The longest part of a text, in UTF-16 units. macOS accepts no more in one event.
#[cfg(any(target_os = "macos", target_os = "windows", test))]
const MAX_PART_UNITS: usize = 20;

/// Types a text in parts with `send`, which returns false for a part that the system refuses. The
/// stop shortcut ends the text before the next part. Each line end is one `\n`.
///
/// # Errors
/// Returns the reason after the stop shortcut, with the number of the characters that arrived.
#[cfg(any(target_os = "macos", target_os = "windows", test))]
pub(super) fn type_in_parts(
    permit: &InputPermit,
    text: &str,
    mut send: impl FnMut(&str) -> bool,
) -> Result<bool, BackendError> {
    // Windows ends a line with two characters, which are one press of Return.
    let keys = text.replace("\r\n", "\n");
    let mut typed = 0;
    for part in parts(&keys) {
        permit
            .check()
            .map_err(|error| error.with_typed_characters(typed_characters(text, typed)))?;
        if !send(part) {
            return Ok(false);
        }
        typed += part.chars().count();
    }
    Ok(true)
}

/// Divides a text into parts of at most `MAX_PART_UNITS` UTF-16 units. Each part holds complete
/// characters.
#[cfg(any(target_os = "macos", target_os = "windows", test))]
fn parts(text: &str) -> impl Iterator<Item = &str> {
    let mut rest = text;
    std::iter::from_fn(move || {
        let mut units = 0;
        let end = rest
            .char_indices()
            .find(|(_, character)| {
                units += character.len_utf16();
                units > MAX_PART_UNITS
            })
            .map_or(rest.len(), |(index, _)| index);
        let (part, next) = rest.split_at(end);
        rest = next;
        (!part.is_empty()).then_some(part)
    })
}

/// Returns how many characters of `text` arrived. `typed` counts a line end of Windows, which has two
/// characters, as one.
pub(super) fn typed_characters(text: &str, mut typed: usize) -> u32 {
    let mut characters = text.chars().peekable();
    let mut count = 0;
    while typed > 0 {
        let Some(character) = characters.next() else {
            break;
        };
        count += 1;
        if character != '\r' || characters.peek() != Some(&'\n') {
            typed -= 1;
        }
    }
    count
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::stop::StopSignal;

    #[test]
    fn a_part_holds_complete_characters_and_no_more_than_the_limit() {
        let text = format!("{}🚀{}", "a".repeat(19), "b".repeat(5));
        let parts_of = |text: &str| parts(text).map(str::to_owned).collect::<Vec<_>>();
        assert_eq!(parts_of(&text), ["a".repeat(19), "🚀bbbbb".into()]);
        assert_eq!(parts_of(&"ä".repeat(41)).len(), 3);
        assert_eq!(parts_of(&"🚀".repeat(10)).len(), 1);
        assert_eq!(parts_of(""), [] as [&str; 0]);
    }

    #[test]
    fn a_text_ends_within_one_part_after_the_stop() {
        let signal = StopSignal::new();
        let permit = InputPermit::until_stop(signal.permit());
        let mut typed = Vec::new();
        let text = format!("one\r\n{}", "x".repeat(200));
        let stopped = type_in_parts(&permit, &text, |part| {
            typed.push(part.to_owned());
            if typed.len() == 2 {
                signal.press();
            }
            true
        });
        assert_eq!(typed, [format!("one\n{}", "x".repeat(16)), "x".repeat(20)]);
        // The line end has two characters in the text of the request.
        assert_eq!(
            stopped,
            Err(BackendError::stopped().with_typed_characters(41))
        );
        let refused = type_in_parts(&permit, "x", |_| panic!("the session is stopped"));
        assert_eq!(refused, Err(BackendError::stopped()));
    }

    #[test]
    fn a_part_that_the_system_refuses_ends_the_text() {
        let permit = InputPermit::for_test();
        let mut count = 0;
        let typed = type_in_parts(&permit, &"x".repeat(100), |_| {
            count += 1;
            count < 3
        });
        assert_eq!((typed, count), (Ok(false), 3));
        assert_eq!(type_in_parts(&permit, "", |_| false), Ok(true));
    }

    #[test]
    fn a_line_end_of_windows_counts_as_two_characters() {
        for (text, typed, characters) in [
            ("ab", 0, 0),
            ("ab", 2, 2),
            ("a\r\nb", 1, 1),
            ("a\r\nb", 2, 3),
            ("a\r\nb", 3, 4),
            ("\r\r\n", 2, 3),
            ("a", 5, 1),
        ] {
            assert_eq!(typed_characters(text, typed), characters, "{text:?}");
        }
    }
}
