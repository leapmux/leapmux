//! The standard error of a program that LeapMux starts.
//!
//! A program that ends at once tells the reason there. Its text can hold a secret of the user, so it
//! goes only into the reply to the caller.

use std::io::{self, PipeReader, PipeWriter, Read};
use std::os::fd::AsRawFd;
use std::process::{Command, Stdio};

/// Keeps the end of what a program writes, until the program opens its first window or ends.
pub(super) struct ErrorOutput {
    output: PipeReader,
    /// The last bytes.
    end: Vec<u8>,
    /// Each process that had the output ended, or closed it.
    is_closed: bool,
}

impl ErrorOutput {
    /// Returns also the end for the program.
    ///
    /// # Errors
    /// Returns the error of the system when it has no free descriptor.
    pub(super) fn new() -> io::Result<(Self, PipeWriter)> {
        let (output, program) = io::pipe()?;
        let output = Self {
            output,
            end: Vec::new(),
            is_closed: false,
        };
        Ok((output, program))
    }

    /// Takes what the program wrote since the last call, without a wait for more.
    pub(super) fn take(&mut self) {
        /// A line is much shorter.
        const MAX_BYTES: usize = 4096;
        /// A program that never stops to write must not hold this function.
        const MAX_READS: usize = 64;
        let mut part = [0; MAX_BYTES];
        for _ in 0..MAX_READS {
            if self.is_closed || !has_input(&self.output) {
                return;
            }
            match self.output.read(&mut part) {
                Ok(0) => self.is_closed = true,
                Ok(count) => {
                    self.end.extend_from_slice(&part[..count]);
                    let excess = self.end.len().saturating_sub(MAX_BYTES);
                    self.end.drain(..excess);
                }
                Err(_) => return,
            }
        }
    }

    /// Reports whether no process of the program has the output any more.
    pub(super) const fn is_closed(&self) -> bool {
        self.is_closed
    }

    /// The last line of the program, for a person.
    pub(super) fn last_line(&self) -> Option<String> {
        /// More does not help, and the reply is for a reader.
        const MAX_CHARACTERS: usize = 300;
        let text = String::from_utf8_lossy(&self.end);
        let line = text
            .lines()
            .rev()
            .map(without_control_characters)
            .find(|line| !line.is_empty())?;
        Some(match line.char_indices().nth(MAX_CHARACTERS) {
            Some((end, _)) => format!("{}…", &line[..end]),
            None => line,
        })
    }

    /// Lets a small program read the output for as long as the program lives, which can be longer than
    /// LeapMux. `start` starts it.
    ///
    /// Without a reader, the system would end the program at its next message. With a reader that
    /// stands still, the program would stop when the pipe is full. Nobody can give a running program
    /// another standard error, such as `/dev/null`.
    pub(super) fn leave(
        self,
        start: impl FnOnce(&mut Command) -> io::Result<()>,
    ) -> io::Result<()> {
        if self.is_closed {
            return Ok(());
        }
        let mut reader = Command::new("cat");
        reader
            // It would hold the directory of LeapMux, also after LeapMux.
            .current_dir("/")
            .stdin(self.output)
            .stdout(Stdio::null())
            .stderr(Stdio::null());
        start(&mut reader)
    }
}

/// Reports whether a read returns at once: with bytes, or at the end.
fn has_input(output: &PipeReader) -> bool {
    let mut question = libc::pollfd {
        fd: output.as_raw_fd(),
        events: libc::POLLIN,
        revents: 0,
    };
    // SAFETY: `question` is one complete structure, and the call does not wait.
    unsafe { libc::poll(&raw mut question, 1, 0) == 1 }
}

/// Removes the colors and the other commands for a terminal from a line.
fn without_control_characters(line: &str) -> String {
    let mut text = String::new();
    let mut characters = line.chars();
    while let Some(character) = characters.next() {
        if character == '\u{1b}' {
            // A command ends with its first letter.
            let _ = characters.find(char::is_ascii_alphabetic);
        } else if !character.is_control() {
            text.push(character);
        } else if character == '\t' {
            text.push(' ');
        }
    }
    text.trim().into()
}

#[cfg(test)]
mod tests {
    use std::io::Write;

    use super::*;

    fn output(text: &[u8]) -> ErrorOutput {
        let (mut output, mut program) = ErrorOutput::new().unwrap();
        program.write_all(text).unwrap();
        output.take();
        assert!(!output.is_closed());
        drop(program);
        output.take();
        assert!(output.is_closed());
        output
    }

    #[test]
    fn the_last_line_is_short_and_has_no_command_for_a_terminal() {
        let last = |text: &str| output(text.as_bytes()).last_line();
        assert_eq!(last(""), None);
        assert_eq!(last("\n \n"), None);
        assert_eq!(last("first\nlast\n\n").as_deref(), Some("last"));
        let colored = "\u{1b}[1;31merror:\u{1b}[0m\tno display\r\n";
        assert_eq!(last(colored).as_deref(), Some("error: no display"));
        let long = last(&"é".repeat(5000)).unwrap();
        assert_eq!(long.chars().count(), 301);
        // The start of the text is gone, also in the middle of a character.
        assert!(long.contains('é') && long.ends_with('…'));
    }

    #[test]
    fn a_program_that_writes_nothing_does_not_hold_the_caller() {
        let (mut output, _program) = ErrorOutput::new().unwrap();
        output.take();
        assert_eq!((output.is_closed(), output.last_line()), (false, None));
    }
}
