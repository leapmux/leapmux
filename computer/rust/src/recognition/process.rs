//! Runs each recognition in a process of its own: this executable with one internal argument.
//!
//! The models use several hundred megabytes, and the allocator of macOS keeps them after the
//! recognition. The end of a process returns everything. It also stops a recognition at once, and a
//! crash in a model does not end the companion.
//!
//! The process reads the picture from its standard input, and it writes each line to its standard
//! output as soon as it has it. So the companion has the lines that are ready, whenever and however the
//! process ends. The process uses neither a display nor a socket nor a file, so it needs no permission
//! of the system.

use std::io::{self, Read, Write};
use std::process::{Command, Stdio};
use std::time::Instant;

use prost::Message;

use super::{read_lines, Recognition, RecognizedLine};
use crate::backend::BackendError;
use crate::diff::RgbaFrame;
use crate::process::{run, Ended, Input};
use crate::proto::leapmux::v1::{ComputerDisplay, ComputerRect};
use crate::session::ActiveTime;

/// Selects `serve`. Only the companion passes it.
pub const ARGUMENT: &str = "--recognize";

/// What the process reads before the pixels.
#[derive(Clone, PartialEq, Message)]
struct Picture {
    #[prost(uint32, tag = "1")]
    width: u32,
    #[prost(uint32, tag = "2")]
    height: u32,
    /// The size of the pixels.
    #[prost(uint64, tag = "3")]
    bytes: u64,
    #[prost(message, required, tag = "4")]
    display: ComputerDisplay,
}

/// One message of the process, with its length before it.
#[derive(Clone, PartialEq, Message)]
struct Progress {
    #[prost(oneof = "Event", tags = "1, 2, 3")]
    event: Option<Event>,
}

#[derive(Clone, PartialEq, prost::Oneof)]
enum Event {
    #[prost(message, tag = "1")]
    Line(RecognizedLine),
    /// The last message after all lines. Without it, a line can be missing.
    #[prost(message, tag = "2")]
    Complete(()),
    /// The last message of a recognition that failed.
    #[prost(string, tag = "3")]
    Failed(String),
}

/// Recognizes the text of `frame`, a picture of the complete `display`.
///
/// It stops at `deadline`, and gives the lines that are ready, which can be none. It also stops when
/// `active` ends, and then it gives no line, because the session permits none.
///
/// # Errors
/// - Why `active` ended
/// - An error with its reason, when the process does not start, or fails before the first line
pub fn recognize(
    frame: RgbaFrame,
    region: Option<ComputerRect>,
    display: &ComputerDisplay,
    deadline: Instant,
    active: &ActiveTime,
) -> Result<Recognition, BackendError> {
    let program = this_program().map_err(|error| failure(&error.to_string()))?;
    let Some(area) = region else {
        return recognize_with(program, frame, display, deadline, active);
    };
    active.check()?;
    let (part, size, (dx, dy)) = crop(&frame, display, area)?;
    let mut result = recognize_with(program, part, &size, deadline, active)?;
    for line in &mut result.lines {
        line.bounds.x += dx;
        line.bounds.y += dy;
        for edge in &mut line.edges {
            *edge += dx;
        }
    }
    Ok(result)
}

fn crop_axis(
    start: f64,
    length: f64,
    origin: i32,
    extent: f64,
    pixels: u32,
) -> Result<(u32, u32, f64), BackendError> {
    let unit = extent / f64::from(pixels);
    let start = start - f64::from(origin);
    let invalid = || {
        BackendError::invalid_argument(
            "Give a positive OCR rectangle that intersects the selected display.",
        )
    };
    if !start.is_finite()
        || !length.is_finite()
        || length <= 0.0
        || !unit.is_finite()
        || unit <= 0.0
    {
        return Err(invalid());
    }
    let first = (start / unit).floor().max(0.0) as u32;
    let end = ((start + length) / unit).ceil().min(f64::from(pixels)) as u32;
    if first >= end {
        return Err(invalid());
    }
    Ok((first, end, unit))
}

/// Crop before detection. Keep the exact fractional offset of the first captured pixel
/// so that a click on a word uses the same desktop coordinates as full-screen recognition.
fn crop(
    frame: &RgbaFrame,
    display: &ComputerDisplay,
    region: ComputerRect,
) -> Result<(RgbaFrame, ComputerDisplay, (f64, f64)), BackendError> {
    let (x, right, dx) = crop_axis(
        region.x,
        region.width,
        display.origin_x,
        display.logical_width,
        frame.width,
    )?;
    let (y, bottom, dy) = crop_axis(
        region.y,
        region.height,
        display.origin_y,
        display.logical_height,
        frame.height,
    )?;
    let (width, height) = (right - x, bottom - y);
    let mut rgba = Vec::with_capacity(width as usize * height as usize * 4);
    for row in y..bottom {
        let start = (row as usize * frame.width as usize + x as usize) * 4;
        rgba.extend_from_slice(&frame.rgba[start..start + width as usize * 4]);
    }
    let size = ComputerDisplay {
        physical_width: width as i32,
        physical_height: height as i32,
        logical_width: f64::from(width) * dx,
        logical_height: f64::from(height) * dy,
        ..display.clone()
    };
    Ok((
        RgbaFrame {
            width,
            height,
            rgba,
        },
        size,
        (f64::from(x) * dx, f64::from(y) * dy),
    ))
}

#[test]
fn crop_preserves_desktop_units_and_clips_at_the_display() {
    let frame = RgbaFrame::solid(20, 10, [1, 2, 3, 4]);
    let display = ComputerDisplay {
        origin_x: -10,
        logical_width: 10.0,
        logical_height: 5.0,
        ..Default::default()
    };
    let mut area = ComputerRect {
        x: -8.5,
        y: 1.0,
        width: 12.0,
        height: 2.0,
    };
    let (part, size, offset) = crop(&frame, &display, area).unwrap();
    assert_eq!((part.width, part.height, part.rgba.len()), (17, 4, 272));
    assert_eq!(offset, (1.5, 1.0));
    assert_eq!(size.origin_x, -10);
    for width in [0.0, -1.0, f64::NAN, f64::INFINITY] {
        area.width = width;
        assert!(crop(&frame, &display, area).is_err());
    }
    area.width = 1.0;
    area.x = 1.0;
    assert!(crop(&frame, &display, area).is_err());
}

fn recognize_with(
    mut program: Command,
    frame: RgbaFrame,
    display: &ComputerDisplay,
    deadline: Instant,
    active: &ActiveTime,
) -> Result<Recognition, BackendError> {
    // The job can wait for another recognition before it starts.
    active.check()?;
    let picture = Picture {
        width: frame.width,
        height: frame.height,
        bytes: frame.rgba.len() as u64,
        display: display.clone(),
    }
    .encode_to_vec();
    let size = (picture.len() as u32).to_le_bytes().to_vec();
    let input = Input {
        parts: vec![size, picture, frame.rgba],
        stays_open: true,
    };
    let ended = run(&mut program, Some(input), deadline, || !active.is_ended())
        .map_err(|error| failure(&error.to_string()))?;
    active.check()?;
    result(ended)
}

fn failure(reason: &str) -> BackendError {
    BackendError::unavailable(format!("The text recognition failed: {reason}"))
}

/// What a process gave until its end.
fn result(ended: Ended) -> Result<Recognition, BackendError> {
    let mut output = ended.stdout.as_slice();
    #[cfg(test)]
    tests::skip_the_header(&mut output);
    let mut lines = Vec::new();
    let mut failed = None;
    // The process can end in the middle of a message, and the rest is then no message.
    while let Ok(progress) = Progress::decode_length_delimited(&mut output) {
        match progress.event {
            Some(Event::Line(line)) => lines.push(line),
            Some(Event::Complete(())) => {
                return Ok(Recognition {
                    lines,
                    truncated: false,
                });
            }
            Some(Event::Failed(reason)) => failed = Some(reason),
            None => break,
        }
    }
    let failed = match (failed, ended.status) {
        (Some(reason), _) => Some(reason),
        (None, Err(error)) if error.kind() == io::ErrorKind::TimedOut => None,
        (None, Err(error)) => Some(error.to_string()),
        (None, Ok(status)) if status.success() => Some("its process gave no complete reply".into()),
        (None, Ok(status)) => Some(format!("its process ended with {status}")),
    };
    match failed {
        // After the first line, a failure costs only the other lines.
        Some(reason) if lines.is_empty() => Err(failure(&reason)),
        _ => Ok(Recognition {
            lines,
            truncated: true,
        }),
    }
}

/// This executable as the process of a recognition.
fn this_program() -> io::Result<Command> {
    // This path also works after an update has replaced the file of the executable.
    let path = if cfg!(target_os = "linux") {
        "/proc/self/exe".into()
    } else {
        std::env::current_exe()?
    };
    let mut program = Command::new(path);
    #[cfg(not(test))]
    program.arg(ARGUMENT);
    // The executable of the tests accepts only the arguments of a test.
    #[cfg(test)]
    tests::select(&mut program, "recognition");
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        program.creation_flags(windows_sys::Win32::System::Threading::CREATE_NO_WINDOW);
    }
    // The message of a crash can contain text of the desktop, so nobody gets it.
    program.stdout(Stdio::piped()).stderr(Stdio::null());
    Ok(program)
}

/// The complete work of the process.
///
/// # Errors
/// Returns an error when the companion ends before it has sent the picture or received the lines.
pub fn serve() -> io::Result<()> {
    serve_with(read_lines)
}

fn serve_with(
    recognize: impl FnOnce(
        &RgbaFrame,
        &ComputerDisplay,
        &mut dyn FnMut(RecognizedLine),
    ) -> Result<(), String>,
) -> io::Result<()> {
    let (frame, display) = read_picture(&mut io::stdin().lock())?;
    end_with_the_companion();
    let result = recognize(&frame, &display, &mut |line| {
        // This fails only without the companion, and then this process ends at once.
        let _ = send(Event::Line(line));
    });
    send(match result {
        Ok(()) => Event::Complete(()),
        Err(error) => Event::Failed(error),
    })
}

fn send(event: Event) -> io::Result<()> {
    let progress = Progress { event: Some(event) };
    let mut output = io::stdout().lock();
    output.write_all(&progress.encode_length_delimited_to_vec())?;
    output.flush()
}

fn read_picture(input: &mut impl Read) -> io::Result<(RgbaFrame, ComputerDisplay)> {
    let mut size = [0; 4];
    input.read_exact(&mut size)?;
    let mut picture = vec![0; u32::from_le_bytes(size) as usize];
    input.read_exact(&mut picture)?;
    let picture = Picture::decode(picture.as_slice())?;
    let mut rgba = vec![0; picture.bytes as usize];
    input.read_exact(&mut rgba)?;
    let frame = RgbaFrame {
        width: picture.width,
        height: picture.height,
        rgba,
    };
    Ok((frame, picture.display))
}

/// Ends this process when the companion ends, also after a crash of it.
///
/// The companion sends nothing after the picture and keeps the pipe open, so the input ends only then.
fn end_with_the_companion() {
    std::thread::spawn(|| {
        let _ = io::copy(&mut io::stdin().lock(), &mut io::sink());
        #[expect(clippy::exit, reason = "nobody waits for the lines")]
        std::process::exit(1);
    });
}

#[cfg(test)]
mod tests {
    use std::io::BufRead;
    use std::time::Duration;

    use super::super::tests::{display, picture, read_alone};
    use super::*;
    use crate::session::SessionCore;
    use crate::stop::StopSignal;
    use crate::test_limit::run_with_limit;

    /// Selects what the executable of the tests does as another process.
    const ROLE: &str = "LEAPMUX_TEST_RECOGNITION_ROLE";

    /// Separates the output from the lines that the test harness writes before it.
    const HEADER_END: &[u8] = b"\n-- output --\n";

    const LONG: Duration = Duration::from_secs(60);

    pub fn select(program: &mut Command, role: &str) {
        let name = "recognition::process::tests::the_other_process_of_a_test";
        program.args(["--exact", name, "--nocapture"]);
        program.env(ROLE, role);
    }

    pub fn skip_the_header(output: &mut &[u8]) {
        let mut places = output.windows(HEADER_END.len());
        let start = places.position(|place| place == HEADER_END);
        *output = start.map_or(&[], |start| &output[start + HEADER_END.len()..]);
    }

    fn line(text: &str) -> RecognizedLine {
        RecognizedLine {
            text: text.into(),
            edges: vec![1.5; text.len() + 1],
            ..Default::default()
        }
    }

    /// No test itself. The other tests start the executable of the tests with it.
    #[test]
    fn the_other_process_of_a_test() {
        let Ok(role) = std::env::var(ROLE) else {
            return;
        };
        io::stdout().write_all(HEADER_END).unwrap();
        let two_lines =
            |take: &mut dyn FnMut(RecognizedLine)| ["one", "two"].map(|text| take(line(text)));
        let half_a_line = || {
            let message = Progress {
                event: Some(Event::Line(line("half"))),
            }
            .encode_length_delimited_to_vec();
            io::stdout().write_all(&message[..message.len() / 2])
        };
        let result = match role.as_str() {
            "recognition" => serve(),
            "crash" => serve_with(|_, _, _| std::process::abort()),
            "crash after two lines" => serve_with(|_, _, take| {
                two_lines(take);
                std::process::abort()
            }),
            "failure" => serve_with(|_, _, _| Err("a reason".into())),
            "failure after two lines" => serve_with(|_, _, take| {
                two_lines(take);
                Err("a reason".into())
            }),
            "slow" => serve_with(|_, _, _| {
                let _ = writeln!(io::stderr(), "the recognition runs");
                std::thread::sleep(LONG);
                Err("nobody ended the process".into())
            }),
            "slow after two lines" => serve_with(|_, _, take| {
                two_lines(take);
                std::thread::sleep(LONG);
                Err("nobody ended the process".into())
            }),
            "end in the first line" => half_a_line(),
            "end in the third line" => serve_with(|_, _, take| {
                two_lines(take);
                let _ = half_a_line();
                // Without the last message.
                std::process::abort()
            }),
            "silent" => Ok(()),
            "damaged" => io::stdout().write_all(&[0xff; 9]),
            "companion" => {
                let (session, _signal) = session();
                let mut program = other_program("slow");
                // The test reads this pipe until the last of the two processes ends.
                program.stderr(Stdio::inherit());
                let _ = run_role(program, &session, LONG);
                Ok(())
            }
            other => unreachable!("{other}"),
        };
        #[expect(clippy::exit, reason = "the test harness writes more after a test")]
        std::process::exit(result.is_err().into());
    }

    fn other_program(role: &str) -> Command {
        let mut program = Command::new(std::env::current_exe().unwrap());
        select(&mut program, role);
        program.stdout(Stdio::piped()).stderr(Stdio::null());
        program
    }

    fn session() -> (SessionCore, StopSignal) {
        let signal = StopSignal::new();
        let core = SessionCore::new("tab", 1, Some(signal.permit()));
        (core, signal)
    }

    fn run_role(
        program: Command,
        session: &SessionCore,
        limit: Duration,
    ) -> Result<Recognition, BackendError> {
        let frame = RgbaFrame::solid(300, 200, [255; 4]);
        let display = display(&frame, 1.0);
        let deadline = Instant::now() + limit;
        recognize_with(program, frame, &display, deadline, &session.active_time())
    }

    #[test]
    fn a_recognition_in_its_own_process_gives_the_same_lines() {
        let frame = picture("desktop");
        let display = ComputerDisplay {
            origin_x: -1280,
            ..display(&frame, 1.0)
        };
        let expected = read_alone(&frame, &display).unwrap();
        assert!(expected.lines.len() > 20 && !expected.truncated);
        let (session, _signal) = session();
        let active = session.active_time();
        let recognition = recognize(frame, None, &display, Instant::now() + LONG, &active).unwrap();
        assert_eq!(recognition, expected);
    }

    #[test]
    fn the_lines_that_are_ready_survive_each_end_of_the_process() {
        let (session, _signal) = session();
        let expected = Recognition {
            lines: vec![line("one"), line("two")],
            truncated: true,
        };
        for role in [
            "slow after two lines",
            "crash after two lines",
            "failure after two lines",
            "end in the third line",
        ] {
            // Only the slow process uses this time.
            let limit = Duration::from_secs(3);
            let result = run_role(other_program(role), &session, limit);
            assert_eq!(result.as_ref(), Ok(&expected), "{role}");
        }
    }

    #[test]
    fn a_process_without_a_line_is_an_error_and_no_picture_without_text() {
        let (session, _signal) = session();
        let result = run_role(this_program().unwrap(), &session, LONG);
        assert_eq!(result.unwrap(), Recognition::default());
        for (role, reason) in [
            ("crash", "ended with"),
            ("failure", "a reason"),
            ("silent", "no complete reply"),
            ("damaged", "no complete reply"),
            ("end in the first line", "no complete reply"),
        ] {
            let error = run_role(other_program(role), &session, LONG).unwrap_err();
            assert!(error.message.contains(reason), "{role}: {error:?}");
        }
        let error = run_role(Command::new("/nonexistent/program"), &session, LONG).unwrap_err();
        assert!(error.message.starts_with("The text recognition failed: "));
        // The end of the time is no failure, but it differs from a picture without text.
        let limit = Duration::from_millis(300);
        let recognition = run_role(other_program("slow"), &session, limit).unwrap();
        assert_eq!((recognition.lines.len(), recognition.truncated), (0, true));
    }

    #[test]
    fn a_stop_ends_the_process_and_gives_no_line() {
        run_with_limit(|| {
            for role in ["slow", "slow after two lines"] {
                let (session, signal) = session();
                let pressing = std::thread::spawn(move || {
                    std::thread::sleep(Duration::from_secs(1));
                    signal.press();
                });
                let error = run_role(other_program(role), &session, LONG).unwrap_err();
                assert_eq!(error, BackendError::stopped(), "{role}");
                pressing.join().unwrap();
                // A recognition that waited for its turn starts no process after the stop.
                let program = Command::new("/nonexistent/program");
                let error = run_role(program, &session, LONG).unwrap_err();
                assert_eq!(error, BackendError::stopped());
            }
        });
    }

    #[test]
    fn no_process_stays_when_the_companion_is_killed() {
        run_with_limit(|| {
            let mut program = other_program("companion");
            let mut companion = program.stderr(Stdio::piped()).spawn().unwrap();
            let mut output = io::BufReader::new(companion.stderr.take().unwrap());
            let mut line = String::new();
            output.read_line(&mut line).unwrap();
            assert_eq!(line, "the recognition runs\n");
            companion.kill().unwrap();
            companion.wait().unwrap();
            // The pipe ends after the end of each process that can write to it.
            io::copy(&mut output, &mut io::sink()).unwrap();
        });
    }
}
