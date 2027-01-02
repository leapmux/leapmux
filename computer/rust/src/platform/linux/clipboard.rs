//! Reads the clipboard of a desktop with the program of its window system.

use std::io;
use std::process::Command;

use super::tool;
use crate::platform::clipboard::ClipboardText;

/// The type that a password manager adds to a copied secret. KeePassXC, 1Password and Firefox
/// set it, and the clipboard managers of the desktops read it.
const SECRET_MARK: &str = "x-kde-passwordManagerHint";

/// The arguments of a program that reads the clipboard.
pub(super) struct ClipboardProgram<'a> {
    /// Prepares the program with the arguments that each call needs.
    pub(super) command: &'a dyn Fn() -> io::Result<Command>,
    /// Lists the types that the clipboard offers, one on each line.
    pub(super) list_types: &'a [&'a str],
    /// Goes before the name of a type.
    pub(super) select_type: &'a str,
    /// Selects the text.
    pub(super) select_text: &'a [&'a str],
}

impl ClipboardProgram<'_> {
    /// Returns the output, or `None` when the clipboard does not offer this content. Both
    /// programs fail in that case, also for an empty clipboard.
    fn run(&self, arguments: &[&str]) -> io::Result<Option<String>> {
        let output = tool::read_from((self.command)()?.args(arguments))?;
        Ok(output
            .status
            .success()
            .then(|| String::from_utf8_lossy(&output.stdout).into_owned()))
    }

    fn holds_secret(&self) -> io::Result<bool> {
        let types = self.run(self.list_types)?.unwrap_or_default();
        if !types.lines().any(|line| line == SECRET_MARK) {
            return Ok(false);
        }
        let mark = self.run(&[self.select_type, SECRET_MARK])?;
        Ok(mark.is_some_and(|mark| mark == "secret"))
    }

    /// Reads the text, or only the mark of a copied secret. Never logs the content.
    ///
    /// # Errors
    /// Returns an error when the program is not installed, or when the application that owns the
    /// clipboard does not answer.
    pub(super) fn read(&self) -> io::Result<ClipboardText> {
        if self.holds_secret()? {
            return Ok(ClipboardText::confidential());
        }
        let text = self.run(self.select_text)?.unwrap_or_default();
        // An application can copy a secret between the check and the read.
        if self.holds_secret()? {
            return Ok(ClipboardText::confidential());
        }
        Ok(ClipboardText {
            text,
            ..Default::default()
        })
    }
}

#[cfg(all(test, unix))]
mod tests {
    use super::*;

    #[test]
    fn the_mark_of_a_password_manager_hides_the_text() {
        // Reads a clipboard that offers `types`, and whose mark has the value `mark`.
        let read = |types: &str, mark: &str| {
            let script = format!(
                "case \"$1 $2\" in\n\
                 'list ') printf '{types}';;\n\
                 'type {SECRET_MARK}') printf '{mark}';;\n\
                 'text ') printf 'the text';;\n\
                 *) exit 1;;\n\
                 esac"
            );
            ClipboardProgram {
                command: &|| {
                    let mut shell = Command::new("/bin/sh");
                    shell.args(["-c", &script, "sh"]);
                    Ok(shell)
                },
                list_types: &["list"],
                select_type: "type",
                select_text: &["text"],
            }
            .read()
            .unwrap()
        };
        let marked = format!("text/plain\\n{SECRET_MARK}\\n");
        let secret = read(&marked, "secret");
        assert!(secret.is_confidential);
        assert_eq!(secret.text, "");
        for public in [read(&marked, "public"), read("text/plain\\n", "")] {
            assert!(!public.is_confidential);
            assert_eq!(public.text, "the text");
        }
    }

    #[test]
    fn a_missing_program_is_an_error() {
        let program = ClipboardProgram {
            command: &|| tool::find_tool("leapmux-no-such-program").map(Command::new),
            list_types: &[],
            select_type: "",
            select_text: &[],
        };
        let error = program.read().err().unwrap();
        assert!(error.to_string().contains("leapmux-no-such-program"));
    }
}
