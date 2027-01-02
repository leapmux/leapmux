//! Live Linux X11 desktop capture and input (`MIT-SHM` with a `GetImage` fallback, `DAMAGE`,
//! `RANDR`, the `XFIXES` cursor and `XTEST`), and the clipboard through `xclip`.

use std::io;
#[cfg(target_os = "linux")]
use std::path::PathBuf;
use std::process::Command;
use std::time::Duration;

use super::clipboard::ClipboardProgram;
use super::desktop_window::DesktopWindow;
use super::keys::KeyCode;
use super::tool::{self, find_tool};
#[cfg(target_os = "linux")]
use super::x11_extensions::{
    Monitor, X11CursorCapture, X11Damage, X11Input, X11Monitors, X11SharedCapture,
};
#[cfg(target_os = "linux")]
use super::x11_keyboard::{FoundReader, Reader, Typist, X11Keyboard};
#[cfg(target_os = "linux")]
use super::x11_windows::WindowReader;
#[cfg(target_os = "linux")]
use super::xcb::{Area, X11Connection, X11Cookie};
use crate::held_inputs::{HeldInput, SharedInput};
use crate::platform::action::{Button, WindowChange};
use crate::platform::clipboard::ClipboardText;
use crate::proto::leapmux::v1::{ComputerDisplay, MediaCursorUpdate};
use crate::session::{CapturePermit, InputPermit};

/// The access to a private X server, which refuses every other client.
#[cfg(target_os = "linux")]
#[derive(Clone)]
pub(super) struct PrivateServer {
    pub(super) cookie: X11Cookie,
    /// The authority file for the programs that connect to the server.
    pub(super) authority_file: PathBuf,
}

/// The parts of an X11 session that use the connection to the server.
#[cfg(target_os = "linux")]
struct NativeX11Handle {
    connection: X11Connection,
    windows: WindowReader,
    input: X11Input,
    keyboard: X11Keyboard,
    damage: Option<X11Damage>,
    shared_capture: Option<X11SharedCapture>,
    cursor_capture: Option<X11CursorCapture>,
    monitor_reader: Option<X11Monitors>,
    /// The key of a private server.
    cookie: Option<X11Cookie>,
    /// The size of the screen at the start of the session.
    size: (i32, i32),
    /// The monitors at the start of the session. Empty when the server does not report them.
    monitors: Vec<Monitor>,
}

#[cfg(target_os = "linux")]
impl NativeX11Handle {
    fn open(display_name: &str, server: Option<&PrivateServer>) -> Result<Self, String> {
        let cookie = server.map(|server| server.cookie.clone());
        let connection = X11Connection::open(display_name, cookie.as_ref())?;
        let input = X11Input::open(&connection).ok_or_else(|| {
            format!("The X11 display {display_name} has no XTEST extension, so it accepts no input")
        })?;
        let size = connection
            .screen_size()
            .ok_or_else(|| format!("The X11 display {display_name} closed the connection"))?;
        let monitor_reader = X11Monitors::open(&connection);
        let monitors = monitor_reader
            .as_ref()
            .and_then(|reader| reader.read(&connection))
            .unwrap_or_default();
        Ok(Self {
            windows: WindowReader::new(&connection),
            input,
            keyboard: X11Keyboard::new(display_name, cookie.as_ref(), &connection, input),
            damage: X11Damage::subscribe(&connection),
            shared_capture: X11SharedCapture::open(&connection, size.0, size.1),
            cursor_capture: X11CursorCapture::open(&connection),
            monitor_reader,
            cookie,
            size,
            monitors,
            connection,
        })
    }

    /// Reports whether the size of the screen or the arrangement of the monitors differs from
    /// the one at the start.
    fn has_new_layout(&self) -> bool {
        let has_new_size = self
            .connection
            .screen_size()
            .is_some_and(|size| size != self.size);
        has_new_size
            || self
                .monitor_reader
                .as_ref()
                .and_then(|reader| reader.read(&self.connection))
                .is_some_and(|monitors| monitors != self.monitors)
    }

    /// Captures a part of the screen. Returns `None` when the server is lost, or when the size
    /// of the screen differs from the one at the start.
    fn capture_rgba(&mut self, area: Area) -> Option<(Vec<u8>, u32, u32)> {
        if self.connection.screen_size()? != self.size {
            return None;
        }
        self.shared_capture
            .as_mut()
            .and_then(|shared| shared.capture(&self.connection, area))
            .or_else(|| self.capture_image(area))
    }

    /// Captures through the connection, for a server without shared memory.
    fn capture_image(&self, area: Area) -> Option<(Vec<u8>, u32, u32)> {
        let image = self.connection.image(area).wait()?;
        let layout = self
            .connection
            .pixel_layout()
            .filter(|layout| layout.depth == image.depth)?;
        let pixels = image.pixels().get(..area.bytes())?;
        Some((
            layout.to_rgba(pixels),
            u32::from(area.width),
            u32::from(area.height),
        ))
    }
}

#[cfg(target_os = "linux")]
impl Drop for NativeX11Handle {
    fn drop(&mut self) {
        if let Some(shared) = self.shared_capture.take() {
            shared.detach(&self.connection);
        }
    }
}

/// The X11 button number of a mouse button.
const fn x11_button(button: Button) -> u8 {
    match button {
        Button::Left => 1,
        Button::Middle => 2,
        Button::Right => 3,
    }
}

/// The distance of a scroll that has not reached a complete notch of the wheel.
#[derive(Clone, Copy, Debug, Default, PartialEq)]
struct WheelRest {
    horizontal: f64,
    vertical: f64,
}

/// Adds `delta` to `rest`, and takes the complete notches out of it. The result is negative for
/// a scroll to the left or up.
fn take_notches(rest: &mut f64, delta: f64) -> i32 {
    /// The distance of one notch, in the unit of `ComputerScroll.delta_y`.
    const NOTCH: f64 = 40.0;
    if delta != 0.0 && delta.signum() != rest.signum() {
        *rest = 0.0;
    }
    *rest += delta;
    let notches = (*rest / NOTCH).trunc();
    *rest -= notches * NOTCH;
    notches as i32
}

/// An active X11 display session.
pub struct X11SessionState {
    pub display_name: String,
    pub displays: Vec<ComputerDisplay>,
    wheel: WheelRest,
    #[cfg(target_os = "linux")]
    authority_file: Option<PathBuf>,
    #[cfg(target_os = "linux")]
    native: NativeX11Handle,
}

#[cfg_attr(
    not(target_os = "linux"),
    expect(
        clippy::unused_self,
        reason = "only Linux opens a display, and the other systems compile the callers for tests"
    )
)]
impl X11SessionState {
    /// Connects to an X11 display. `server` is `None` for the display of the user.
    ///
    /// # Errors
    /// Returns an error when the server refuses the connection or lacks a required extension.
    #[cfg(target_os = "linux")]
    pub(super) fn open(display_name: &str, server: Option<&PrivateServer>) -> Result<Self, String> {
        let native = NativeX11Handle::open(display_name, server)?;
        let mut session = Self {
            display_name: display_name.into(),
            displays: native.monitors.iter().map(Monitor::display).collect(),
            wheel: WheelRest::default(),
            authority_file: server.map(|server| server.authority_file.clone()),
            native,
        };
        if session.displays.is_empty() {
            let (width, height) = session.native.size;
            session.displays.push(ComputerDisplay {
                display_id: format!("x11-{display_name}"),
                name: format!("X11 Display {display_name}"),
                logical_width: f64::from(width),
                logical_height: f64::from(height),
                physical_width: width,
                physical_height: height,
                scale_factor: 1.0,
                primary: true,
                ..Default::default()
            });
        }
        Ok(session)
    }

    /// Prepares a program that connects to this display.
    fn command(&self, binary: &str) -> io::Result<Command> {
        let mut command = Command::new(find_tool(binary)?);
        self.select_display(&mut command);
        Ok(command)
    }

    fn select_display<'a>(&self, command: &'a mut Command) -> &'a mut Command {
        #[cfg(target_os = "linux")]
        if let Some(file) = &self.authority_file {
            command.env("XAUTHORITY", file);
        }
        command.env("DISPLAY", &self.display_name)
    }

    /// Reports whether the display belongs to an Xwayland server. Its screen shows only the X11
    /// windows of a Wayland desktop, so nothing can check the other windows.
    #[cfg(target_os = "linux")]
    pub(super) fn is_xwayland(&self) -> bool {
        self.native.connection.extension("XWAYLAND").is_some()
            || has_xwayland_output(&self.displays)
    }

    /// Reports whether the X server ended.
    #[must_use]
    pub fn is_lost(&self) -> bool {
        #[cfg(target_os = "linux")]
        {
            self.native.connection.is_lost()
        }
        #[cfg(not(target_os = "linux"))]
        {
            false
        }
    }

    /// Reports whether the arrangement of the displays differs from the one at the start. The
    /// positions of the displays are then unknown.
    #[must_use]
    pub fn has_new_layout(&self) -> bool {
        #[cfg(target_os = "linux")]
        {
            self.native.has_new_layout()
        }
        #[cfg(not(target_os = "linux"))]
        {
            false
        }
    }

    /// The number of the Linux console that shows this display.
    #[must_use]
    pub fn virtual_terminal(&self) -> Option<u32> {
        #[cfg(target_os = "linux")]
        {
            self.native
                .windows
                .virtual_terminal(&self.native.connection)
        }
        #[cfg(not(target_os = "linux"))]
        {
            None
        }
    }

    /// Reports whether the pixels changed since the last call. An unavailable extension leaves
    /// capture-driven detection enabled.
    pub fn has_new_damage(&mut self) -> bool {
        #[cfg(target_os = "linux")]
        {
            self.native
                .damage
                .as_ref()
                .is_none_or(|damage| damage.take(&self.native.connection))
        }
        #[cfg(not(target_os = "linux"))]
        {
            false
        }
    }

    pub fn take_cursor_update(&mut self, _: &CapturePermit) -> Option<MediaCursorUpdate> {
        #[cfg(target_os = "linux")]
        {
            self.native
                .cursor_capture
                .as_mut()?
                .take_update(&self.native.connection)
        }
        #[cfg(not(target_os = "linux"))]
        {
            None
        }
    }

    /// Forgets the last cursor and the rest of a scroll, because a new viewer knows neither.
    pub fn start_viewer(&mut self) {
        self.wheel = WheelRest::default();
        #[cfg(target_os = "linux")]
        if let Some(cursor) = &mut self.native.cursor_capture {
            cursor.forget_position();
        }
    }

    /// Changes the size that the session remembers from its start.
    #[cfg(all(test, target_os = "linux"))]
    pub fn pretend_size(&mut self, width: i32, height: i32) {
        self.native.size = (width, height);
    }

    #[cfg(all(test, target_os = "linux"))]
    #[must_use]
    pub(super) fn capture_without_shared_memory(&self, area: Area) -> Option<(Vec<u8>, u32, u32)> {
        self.native.capture_image(area)
    }

    #[cfg(all(test, target_os = "linux"))]
    pub(super) fn capture_shared_frame(&mut self, area: Area) -> Option<(Vec<u8>, u32, u32)> {
        self.native
            .shared_capture
            .as_mut()?
            .capture(&self.native.connection, area)
    }

    /// Captures the pixels of a display as RGBA, or `None` when the server is lost or changed
    /// the size of the screen.
    pub fn capture_rgba(
        &mut self,
        _: &CapturePermit,
        display: &ComputerDisplay,
    ) -> Option<(Vec<u8>, u32, u32)> {
        #[cfg(target_os = "linux")]
        {
            self.native.capture_rgba(Area::of_display(display)?)
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = display;
            None
        }
    }

    /// Reads the windows of the display. `None` means that the server is lost.
    #[must_use]
    pub fn windows(&self, display_id: &str) -> Option<Vec<DesktopWindow>> {
        #[cfg(target_os = "linux")]
        {
            self.native
                .windows
                .read(&self.native.connection, display_id)
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = display_id;
            None
        }
    }

    /// Moves the pointer to the pixel that holds the point, and then presses or releases a button
    /// when `down` is set. A rounded pixel could be the first one of the next window.
    pub fn inject_mouse(
        &mut self,
        _: &InputPermit,
        (x, y): (f64, f64),
        button: Button,
        down: Option<bool>,
    ) -> bool {
        #[cfg(target_os = "linux")]
        {
            let NativeX11Handle {
                connection, input, ..
            } = &self.native;
            input.move_pointer(connection, x.floor() as i32, y.floor() as i32)
                && down.is_none_or(|down| input.button(connection, x11_button(button), down))
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = (x, y, x11_button(button), down);
            false
        }
    }

    /// Releases a held input.
    pub fn release(&self, input: HeldInput<'_, KeyCode>) -> bool {
        #[cfg(target_os = "linux")]
        {
            release_input(&self.native.connection, self.native.input, input)
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = input;
            false
        }
    }

    /// Returns the function that releases a held input on the release thread.
    ///
    /// It has a connection of its own. Two threads cannot share the first one, because `receive` waits
    /// for the socket: a thread that reads the socket can take the reply that the other one waits for.
    /// The server handled each press before `HeldInputs` records it, so the release comes after it.
    ///
    /// # Errors
    /// Returns an error when the server refuses the connection.
    pub fn release_elsewhere(
        &self,
    ) -> Result<impl FnMut(HeldInput<'_, KeyCode>) -> bool + Send + 'static, String> {
        #[cfg(target_os = "linux")]
        {
            let cookie = self.native.cookie.as_ref();
            let connection = X11Connection::open(&self.display_name, cookie)?;
            let sender = self.native.input;
            Ok(move |input: HeldInput<'_, KeyCode>| release_input(&connection, sender, input))
        }
        #[cfg(not(target_os = "linux"))]
        {
            Err::<fn(HeldInput<'_, KeyCode>) -> bool, _>("only Linux has an X11 server".into())
        }
    }

    /// Reports whether the key of a name needs Shift, such as `+` on a US keyboard. Returns
    /// `None` when this keyboard has no key for it.
    #[must_use]
    pub fn needs_shift(&self, key: &str) -> Option<bool> {
        #[cfg(target_os = "linux")]
        {
            let found = self.native.connection.key(super::keys::symbol(key)?)?;
            Some(found.needs_shift)
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = key;
            None
        }
    }

    /// Returns the code of the key that gives a symbol on the present layout, or `None` without one.
    #[must_use]
    pub fn key_code(&self, symbol: u32) -> Option<u8> {
        #[cfg(target_os = "linux")]
        {
            self.native.connection.key(symbol).map(|key| key.code)
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = symbol;
            None
        }
    }

    /// Presses or releases a key.
    pub fn inject_key(&mut self, _: &InputPermit, key: KeyCode, down: bool) -> bool {
        #[cfg(target_os = "linux")]
        {
            let NativeX11Handle {
                connection,
                keyboard,
                ..
            } = &mut self.native;
            keyboard.key(connection, key, down)
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = (key, down);
            false
        }
    }

    /// Presses and releases the key of a character, as a part of a text. A free key gives a
    /// character that this keyboard lacks, and another one can replace it later. So nothing may hold
    /// such a key.
    #[must_use]
    pub fn press_character(
        &mut self,
        permit: &InputPermit,
        held: &SharedInput<KeyCode>,
        key: &str,
    ) -> bool {
        #[cfg(target_os = "linux")]
        {
            let NativeX11Handle {
                connection,
                keyboard,
                ..
            } = &mut self.native;
            let typist = Typist { permit, held };
            super::keys::symbol(key)
                .is_some_and(|symbol| keyboard.press_symbol(connection, typist, symbol) == Ok(true))
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = (permit, held, key);
            false
        }
    }

    /// Turns the wheel, which has the buttons 4 (up), 5 (down), 6 (left) and 7 (right). A
    /// distance below one notch waits for the next scroll in the same direction.
    pub fn inject_scroll(&mut self, permit: &InputPermit, dx: f64, dy: f64) -> bool {
        /// A longer distance is a mistake, and its events would block the application.
        const MAX_NOTCHES: i32 = 1000;
        let turns = [
            (take_notches(&mut self.wheel.horizontal, dx), 6_u8, 7_u8),
            (take_notches(&mut self.wheel.vertical, dy), 4_u8, 5_u8),
        ];
        turns
            .iter()
            .all(|(notches, ..)| notches.abs() <= MAX_NOTCHES)
            && turns.into_iter().all(|(notches, back, forward)| {
                let button = if notches < 0 { back } else { forward };
                self.turn_wheel(permit, button, notches.abs())
            })
    }

    fn turn_wheel(&self, permit: &InputPermit, button: u8, notches: i32) -> bool {
        #[cfg(target_os = "linux")]
        {
            let NativeX11Handle {
                connection, input, ..
            } = &self.native;
            (0..notches).all(|_| {
                !permit.is_ended()
                    && input.button(connection, button, true)
                    && input.button(connection, button, false)
            })
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = (permit, button);
            notches == 0
        }
    }

    /// Prepares a program of the user for this display.
    #[cfg(target_os = "linux")]
    pub(super) fn program(&self, binary: &std::path::Path) -> Command {
        let mut command = Command::new(binary);
        self.select_display(&mut command)
            .env("GDK_BACKEND", "x11")
            .env_remove("WAYLAND_DISPLAY")
            .env_remove("WAYLAND_SOCKET");
        command
    }

    pub(super) fn control_window(&self, _: &InputPermit, id: &str, change: WindowChange) -> bool {
        let Some(id) = window_number(id) else {
            return false;
        };
        let Ok(mut command) = self.command("wmctrl") else {
            return false;
        };
        let id = format!("0x{id:X}");
        command.arg("-i");
        match change {
            WindowChange::Focus => command.args(["-a", &id]),
            WindowChange::Close => command.args(["-c", &id]),
            WindowChange::Move(x, y) => {
                let (x, y) = (x.round() as i32, y.round() as i32);
                // wmctrl treats -1 as the sentinel for an unchanged coordinate.
                if x < 0 || y < 0 {
                    return false;
                }
                command.args(["-r", &id, "-e", &format!("0,{x},{y},-1,-1")])
            }
            WindowChange::Resize(width, height) => {
                let (width, height) = (width.round() as i32, height.round() as i32);
                command.args(["-r", &id, "-e", &format!("0,-1,-1,{width},{height}")])
            }
        };
        tool::run(&mut command)
    }

    /// Types the first characters of `text`, and returns their length in bytes. The length is 0 after
    /// the stop shortcut.
    ///
    /// # Errors
    /// Returns the reason for the user when nothing of the text arrives.
    pub fn type_part(
        &mut self,
        permit: &InputPermit,
        held: &SharedInput<KeyCode>,
        text: &str,
    ) -> Result<usize, String> {
        #[cfg(target_os = "linux")]
        {
            let NativeX11Handle {
                connection,
                keyboard,
                ..
            } = &mut self.native;
            keyboard.type_part(connection, Typist { permit, held }, text)
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = (permit, held, text);
            Err("only Linux types on an X11 desktop".into())
        }
    }

    /// Reports once whether LeapMux typed a text without a proof that the application got its
    /// characters in their order. An input method can change it.
    pub fn take_unconfirmed_order(&mut self) -> bool {
        #[cfg(target_os = "linux")]
        {
            self.native.keyboard.take_unconfirmed_order()
        }
        #[cfg(not(target_os = "linux"))]
        {
            false
        }
    }

    /// Reports whether the application of a window did not answer within `limit` that it read its
    /// input. An application that cannot tell it counts as one that read its input.
    #[must_use]
    pub fn is_silent(&self, window_id: &str, limit: Duration) -> bool {
        #[cfg(target_os = "linux")]
        {
            let Some(window) = window_number(window_id) else {
                return false;
            };
            let cookie = self.native.cookie.as_ref();
            X11Connection::open(&self.display_name, cookie).is_ok_and(|connection| {
                matches!(
                    Reader::find(&connection, window),
                    FoundReader::Reader(reader) if !reader.has_read(limit)
                )
            })
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = (window_id, limit);
            false
        }
    }

    /// Takes the symbols back that the text input gave to free keys. Call it at the end of a session
    /// on the display of the user.
    pub fn remove_added_keys(&mut self) {
        #[cfg(target_os = "linux")]
        {
            let NativeX11Handle {
                connection,
                keyboard,
                ..
            } = &mut self.native;
            keyboard.remove_added_keys(connection);
        }
    }

    /// Reads the clipboard.
    ///
    /// # Errors
    /// Returns the errors of `ClipboardProgram::read`.
    pub fn read_clipboard(&self) -> io::Result<ClipboardText> {
        ClipboardProgram {
            command: &|| {
                let mut xclip = self.command("xclip")?;
                xclip.args(["-o", "-selection", "clipboard"]);
                Ok(xclip)
            },
            list_types: &["-t", "TARGETS"],
            select_type: "-t",
            select_text: &[],
        }
        .read()
    }

    /// Writes the X11 `CLIPBOARD` selection via `xclip` stdin. Never logs content.
    #[must_use]
    pub fn write_clipboard(&self, _: &InputPermit, text: &str) -> bool {
        self.command("xclip").is_ok_and(|mut xclip| {
            tool::succeeds(
                xclip.args(["-i", "-selection", "clipboard"]),
                Some(text.into()),
            )
        })
    }
}

/// Releases a held input. A lost server holds nothing.
#[cfg(target_os = "linux")]
fn release_input(
    connection: &X11Connection,
    sender: X11Input,
    input: HeldInput<'_, KeyCode>,
) -> bool {
    let is_sent = match input {
        HeldInput::Key(_, key) => sender.keys(connection, &[(key.x11, false)]),
        // Without a motion, because a motion would drag the held item.
        HeldInput::Button(button, _) => sender.button(connection, x11_button(button), false),
    };
    is_sent || connection.is_lost()
}

/// The number of an X11 window in the ID of the window list.
fn window_number(id: &str) -> Option<u32> {
    let number = u32::from_str_radix(id.strip_prefix("0x")?, 16).ok()?;
    (number != 0).then_some(number)
}

/// An Xwayland server without the `XWAYLAND` extension has outputs with this name.
fn has_xwayland_output(displays: &[ComputerDisplay]) -> bool {
    displays
        .iter()
        .any(|display| display.name.starts_with("XWAYLAND"))
}

pub(super) fn is_desktop_app_id(id: &str) -> bool {
    id.as_bytes().first().is_some_and(u8::is_ascii_alphanumeric)
        && id
            .bytes()
            .all(|byte| byte.is_ascii_alphanumeric() || matches!(byte, b'.' | b'-' | b'_'))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn action_dispatch_open_requires_a_registered_desktop_identifier() {
        assert!(is_desktop_app_id("org.example.Notes.desktop"));
        for invalid in [
            "",
            "--help",
            "/path/Notes.desktop",
            "Notes --args",
            "Notes;Other",
        ] {
            assert!(!is_desktop_app_id(invalid));
        }
    }

    #[test]
    fn an_old_xwayland_server_is_known_by_its_output() {
        let displays = |name: &str| {
            [ComputerDisplay {
                name: name.into(),
                ..Default::default()
            }]
        };
        assert!(has_xwayland_output(&displays("XWAYLAND0")));
        assert!(!has_xwayland_output(&displays("DP-1")));
        assert!(!has_xwayland_output(&[]));
    }

    #[test]
    fn a_small_scroll_waits_for_a_notch_and_a_long_one_keeps_its_distance() {
        let mut rest = 0.0;
        let total: i32 = (0..10).map(|_| take_notches(&mut rest, 4.0)).sum();
        assert_eq!((total, rest), (1, 0.0));
        assert_eq!(take_notches(&mut rest, 2_000.0), 50);
        assert_eq!(take_notches(&mut rest, -100.0), -2);
        assert_eq!(rest, -20.0);
        // The other direction starts again.
        assert_eq!(take_notches(&mut rest, 39.0), 0);
        assert_eq!(rest, 39.0);
        assert_eq!(take_notches(&mut rest, 0.0), 0);
        assert_eq!(take_notches(&mut rest, 1.0), 1);
    }
}
