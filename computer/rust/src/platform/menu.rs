//! The reasons why a path of titles selects no menu item, in the same words on each system.

use crate::backend::BackendError;
use crate::proto::leapmux::v1::RpcErrorReason;
use crate::session::InputPermit;

/// Why a path selects no menu item. `level` is the position of a title in the path, and 0 is the one
/// in the menu bar.
#[derive(Clone, Debug, PartialEq, Eq)]
#[cfg_attr(
    all(target_os = "windows", not(test)),
    expect(dead_code, reason = "the menu functions of Windows always answer")
)]
pub(crate) enum MenuMiss {
    /// The application gives no menu bar.
    NoMenuBar,
    /// The level has no such title. `entries` holds the ones that it has.
    NoEntry { level: usize, entries: Vec<String> },
    /// The level has the title more than one time.
    SeveralEntries { level: usize },
    /// The application did not answer in time.
    NoAnswer,
    /// The item is there, and the application did not run it.
    NotRun,
}

/// Returns the error for the agent when a path selected nothing. The stop shortcut ends the search, so it
/// is the reason then.
///
/// # Errors
/// As described above.
pub(crate) fn menu_result(
    permit: &InputPermit,
    path: &[String],
    selected: Result<(), MenuMiss>,
) -> Result<(), BackendError> {
    selected.or_else(|miss| {
        permit.check()?;
        Err(miss.explain(path))
    })
}

impl MenuMiss {
    /// The error for the agent, with its next step.
    fn explain(&self, path: &[String]) -> BackendError {
        let title = |level: usize| path.get(level).map_or("", String::as_str);
        let menu = |level: usize| match level.checked_sub(1) {
            Some(parent) => format!("the menu {:?}", title(parent)),
            None => "the menu bar".into(),
        };
        let refuse =
            |message| BackendError::failed_precondition(RpcErrorReason::Unspecified, message);
        match self {
            Self::NoMenuBar => refuse(
                "the application shows no menu bar to LeapMux. Take a snapshot, and click its menu \
                 by the ref"
                    .into(),
            ),
            Self::NoEntry { level, entries } => {
                let next = if entries.is_empty() {
                    "Some applications fill a menu only when it opens. Click the menu, and take a \
                     snapshot"
                        .into()
                } else {
                    format!("It has: {}", list(entries))
                };
                let (menu, title) = (menu(*level), title(*level));
                BackendError::not_found(format!("{menu} has no entry {title:?}. {next}"))
            }
            Self::SeveralEntries { level } => refuse(format!(
                "{} has more than one entry {:?}, so LeapMux selected none. Open the menu, take a \
                 snapshot, and click the right one by its ref",
                menu(*level),
                title(*level)
            )),
            Self::NoAnswer => refuse(
                "the application did not answer in time, so LeapMux selected no menu entry. Try \
                 again when it is less busy"
                    .into(),
            ),
            Self::NotRun => refuse(format!(
                "the application did not run the menu entry {:?}. It can be disabled, or another \
                 window became active",
                title(path.len().saturating_sub(1))
            )),
        }
    }
}

/// The first titles, and the number of the other ones.
fn list(entries: &[String]) -> String {
    /// A menu of recent files or of bookmarks can have hundreds.
    const MAX_ENTRIES: usize = 40;
    let shown: Vec<_> = entries
        .iter()
        .take(MAX_ENTRIES)
        .map(|entry| format!("{entry:?}"))
        .collect();
    let shown = shown.join(", ");
    match entries.len().saturating_sub(MAX_ENTRIES) {
        0 => shown,
        rest => format!("{shown}, and {rest} more"),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::stop::StopSignal;

    #[test]
    fn the_error_tells_the_level_of_the_missing_entry_and_what_the_level_has() {
        let path = ["Edit", "Select All"].map(str::to_owned);
        let message = |level, entries: &[&str]| {
            let entries = entries.iter().map(|&entry| entry.into()).collect();
            MenuMiss::NoEntry { level, entries }.explain(&path).message
        };
        assert_eq!(
            message(0, &["File", "Tools"]),
            r#"the menu bar has no entry "Edit". It has: "File", "Tools""#
        );
        assert_eq!(
            message(1, &["Undo", "Copy"]),
            r#"the menu "Edit" has no entry "Select All". It has: "Undo", "Copy""#
        );
        assert!(message(1, &[]).contains("only when it opens"));
        let many: Vec<_> = (0..300).map(|number| number.to_string()).collect();
        let many: Vec<_> = many.iter().map(String::as_str).collect();
        let long = message(1, &many);
        assert!(long.ends_with(r#""39", and 260 more"#), "{long}");
    }

    #[test]
    fn the_stop_shortcut_is_the_reason_when_it_ends_the_search() {
        let path = ["Edit", "Copy"].map(str::to_owned);
        let stop = StopSignal::new();
        let permit = InputPermit::until_stop(stop.permit());
        let missed = || menu_result(&permit, &path, Err(MenuMiss::NoAnswer)).unwrap_err();
        assert!(missed().message.contains("did not answer"));
        stop.press();
        assert_eq!(missed().message, BackendError::stopped().message);
        // The application ran the entry before the stop.
        assert!(menu_result(&permit, &path, Ok(())).is_ok());
    }

    #[test]
    fn no_reason_says_that_the_desktop_cannot_do_it() {
        let path = ["Edit", "Copy"].map(str::to_owned);
        for (miss, text) in [
            (MenuMiss::NoMenuBar, "no menu bar"),
            (
                MenuMiss::SeveralEntries { level: 1 },
                r#"the menu "Edit" has more than one entry "Copy""#,
            ),
            (MenuMiss::NoAnswer, "did not answer"),
            (MenuMiss::NotRun, r#"did not run the menu entry "Copy""#),
        ] {
            let message = miss.explain(&path).message;
            assert!(message.contains(text), "{message}");
            assert!(!message.contains("desktop"), "{message}");
        }
    }
}
