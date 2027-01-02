//! The Wayland client of a private Sway desktop. It captures the output, and it owns the pointer
//! and the keyboard.
//!
//! The client stays connected for the life of the desktop. Sway removes a virtual device with
//! its client, and an application receives no event from a device that is already gone.

use std::io;
use std::os::fd::{AsFd, AsRawFd, FromRawFd, OwnedFd};
use std::path::Path;
use std::ptr::NonNull;
use std::time::{Duration, Instant};

use wayland_client::protocol::{
    wl_buffer::WlBuffer, wl_callback, wl_callback::WlCallback, wl_output::WlOutput, wl_pointer,
    wl_registry, wl_registry::WlRegistry, wl_seat::WlSeat, wl_shm, wl_shm::WlShm,
    wl_shm_pool::WlShmPool,
};
use wayland_client::{Connection, Dispatch, EventQueue, QueueHandle, WEnum};
use wayland_protocols_wlr::screencopy::v1::client::{
    zwlr_screencopy_frame_v1::{self, ZwlrScreencopyFrameV1},
    zwlr_screencopy_manager_v1::ZwlrScreencopyManagerV1,
};
use wayland_protocols_wlr::virtual_pointer::v1::client::{
    zwlr_virtual_pointer_manager_v1::ZwlrVirtualPointerManagerV1,
    zwlr_virtual_pointer_v1::ZwlrVirtualPointerV1,
};

use super::keys::evdev_button;
use super::sway_ipc;
use super::sway_keyboard::{self, Keyboard, KeyboardRequest, VirtualKeyboard};
use crate::platform::action::Button;

/// Time limit of an answer from Sway. The companion waits for it.
const ANSWER_LIMIT: Duration = Duration::from_secs(2);

/// Time limit of an answer while Sway still owes an older one. Each poll repeats the release of a
/// held input, so a Sway that hangs would otherwise hold the companion for most of the time.
const LATE_ANSWER_LIMIT: Duration = Duration::from_millis(100);

/// Pause after each part of a text. An application that stops for a moment has the time to
/// read the events, because Sway ends the connection of an application that reads too slowly.
const TEXT_PAUSE: Duration = Duration::from_millis(10);

/// Largest size of an output that the client captures.
const MAX_SIDE: u32 = 16_384;

/// The purpose of a requested frame.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum FrameUse {
    /// Holds the present picture.
    Picture,
    /// Becomes ready at the next change of a pixel. Nothing reads its pixels.
    Watch,
}

/// Layout of the pixels of a frame in shared memory.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
struct FrameLayout {
    format: wl_shm::Format,
    width: u32,
    height: u32,
    stride: u32,
}

impl FrameLayout {
    fn size(&self) -> Option<usize> {
        let pixel = u32::try_from(self.color_order()?.0).ok()?;
        let is_usable = (1..=MAX_SIDE).contains(&self.width)
            && (1..=MAX_SIDE).contains(&self.height)
            && self.stride >= self.width * pixel;
        is_usable.then_some(self.stride as usize * self.height as usize)
    }

    /// The size of a pixel, and the offsets of its red, green and blue channel. The names of
    /// the formats give the channels from the highest byte of a little-endian value.
    fn color_order(&self) -> Option<(usize, [usize; 3])> {
        match self.format {
            wl_shm::Format::Argb8888 | wl_shm::Format::Xrgb8888 => Some((4, [2, 1, 0])),
            wl_shm::Format::Abgr8888 | wl_shm::Format::Xbgr8888 => Some((4, [0, 1, 2])),
            wl_shm::Format::Rgb888 => Some((3, [2, 1, 0])),
            wl_shm::Format::Bgr888 => Some((3, [0, 1, 2])),
            _ => None,
        }
    }

    /// Converts the pixels to RGBA without a gap between two lines.
    fn to_rgba(self, pixels: &[u8], is_upside_down: bool) -> Option<Vec<u8>> {
        let (size, [red, green, blue]) = self.color_order()?;
        let (stride, height) = (self.stride as usize, self.height as usize);
        let mut rgba = Vec::with_capacity(self.width as usize * height * 4);
        for y in 0..height {
            let y = if is_upside_down { height - 1 - y } else { y };
            let line = pixels
                .get(y * stride..)?
                .get(..self.width as usize * size)?;
            for pixel in line.chunks_exact(size) {
                rgba.extend_from_slice(&[pixel[red], pixel[green], pixel[blue], 255]);
            }
        }
        Some(rgba)
    }
}

/// What Sway answered about the frame of one use.
#[derive(Clone, Copy, Debug, Default)]
struct FrameAnswer {
    layout: Option<FrameLayout>,
    is_upside_down: bool,
    /// Sway copied the frame, or it refused to.
    done: Option<Result<(), ()>>,
}

/// The answers of Sway that no function has used yet.
#[derive(Default)]
struct Answers {
    globals: Vec<(u32, String, u32)>,
    /// The number of the round trips that the client started.
    started_round_trips: u32,
    /// The number of the round trips that Sway answered. It answers them in their order, also
    /// after the time limit.
    answered_round_trips: u32,
    picture: FrameAnswer,
    watch: FrameAnswer,
}

impl Answers {
    fn frame(&mut self, frame_use: FrameUse) -> &mut FrameAnswer {
        match frame_use {
            FrameUse::Picture => &mut self.picture,
            FrameUse::Watch => &mut self.watch,
        }
    }
}

impl Dispatch<WlRegistry, ()> for Answers {
    fn event(
        state: &mut Self,
        _: &WlRegistry,
        event: wl_registry::Event,
        (): &(),
        _: &Connection,
        _: &QueueHandle<Self>,
    ) {
        if let wl_registry::Event::Global {
            name,
            interface,
            version,
        } = event
        {
            state.globals.push((name, interface, version));
        }
    }
}

impl Dispatch<WlCallback, ()> for Answers {
    fn event(
        state: &mut Self,
        _: &WlCallback,
        event: wl_callback::Event,
        (): &(),
        _: &Connection,
        _: &QueueHandle<Self>,
    ) {
        if let wl_callback::Event::Done { .. } = event {
            state.answered_round_trips += 1;
        }
    }
}

impl Dispatch<ZwlrScreencopyFrameV1, FrameUse> for Answers {
    fn event(
        state: &mut Self,
        _: &ZwlrScreencopyFrameV1,
        event: zwlr_screencopy_frame_v1::Event,
        frame_use: &FrameUse,
        _: &Connection,
        _: &QueueHandle<Self>,
    ) {
        use zwlr_screencopy_frame_v1::{Event, Flags};

        let frame = state.frame(*frame_use);
        match event {
            Event::Buffer {
                format: WEnum::Value(format),
                width,
                height,
                stride,
            } => {
                frame.layout = Some(FrameLayout {
                    format,
                    width,
                    height,
                    stride,
                });
            }
            Event::Flags {
                flags: WEnum::Value(flags),
            } => frame.is_upside_down = flags.contains(Flags::YInvert),
            Event::Ready { .. } => frame.done = Some(Ok(())),
            Event::Failed => frame.done = Some(Err(())),
            _ => {}
        }
    }
}

wayland_client::delegate_noop!(Answers: ignore WlOutput);
wayland_client::delegate_noop!(Answers: ignore WlSeat);
wayland_client::delegate_noop!(Answers: ignore WlShm);
wayland_client::delegate_noop!(Answers: ignore WlShmPool);
wayland_client::delegate_noop!(Answers: ignore WlBuffer);
wayland_client::delegate_noop!(Answers: ignore ZwlrScreencopyManagerV1);
wayland_client::delegate_noop!(Answers: ignore ZwlrVirtualPointerManagerV1);
wayland_client::delegate_noop!(Answers: ignore ZwlrVirtualPointerV1);

/// Memory that Sway fills with the pixels of a frame.
struct FrameBuffer {
    layout: FrameLayout,
    buffer: WlBuffer,
    mapping: NonNull<u8>,
    size: usize,
}

// SAFETY: The mapping belongs to this value alone, and each thread of the process can read and unmap it.
unsafe impl Send for FrameBuffer {}

impl FrameBuffer {
    fn new(shm: &WlShm, handle: &QueueHandle<Answers>, layout: FrameLayout) -> io::Result<Self> {
        let size = layout
            .size()
            .ok_or_else(|| io::Error::other("Sway offers an unknown pixel format"))?;
        // SAFETY: The kernel copies the fixed C string and returns a new descriptor.
        let fd = unsafe { libc::memfd_create(c"leapmux-sway-capture".as_ptr(), libc::MFD_CLOEXEC) };
        if fd < 0 {
            return Err(io::Error::last_os_error());
        }
        // SAFETY: `memfd_create` returned a descriptor that nothing else owns.
        let fd = unsafe { OwnedFd::from_raw_fd(fd) };
        let length = libc::off_t::try_from(size).map_err(io::Error::other)?;
        // SAFETY: The descriptor is open, and no mapping of it exists yet.
        if unsafe { libc::ftruncate(fd.as_raw_fd(), length) } != 0 {
            return Err(io::Error::last_os_error());
        }
        // SAFETY: The file holds exactly `size` bytes. Sway writes through its own mapping.
        let address = unsafe {
            libc::mmap(
                std::ptr::null_mut(),
                size,
                libc::PROT_READ,
                libc::MAP_SHARED,
                fd.as_raw_fd(),
                0,
            )
        };
        if address == libc::MAP_FAILED {
            return Err(io::Error::last_os_error());
        }
        let pool = shm.create_pool(fd.as_fd(), size as i32, handle, ());
        let buffer = pool.create_buffer(
            0,
            layout.width as i32,
            layout.height as i32,
            layout.stride as i32,
            layout.format,
            handle,
            (),
        );
        pool.destroy();
        Ok(Self {
            layout,
            buffer,
            mapping: NonNull::new(address.cast()).expect("a successful mmap is not null"),
            size,
        })
    }
}

impl Drop for FrameBuffer {
    fn drop(&mut self) {
        self.buffer.destroy();
        // SAFETY: This is the only owner of the mapping.
        unsafe { libc::munmap(self.mapping.as_ptr().cast(), self.size) };
    }
}

pub(super) struct SwayClient {
    connection: Connection,
    queue: EventQueue<Answers>,
    answers: Answers,
    output: WlOutput,
    shm: WlShm,
    screencopy: ZwlrScreencopyManagerV1,
    pointer: ZwlrVirtualPointerV1,
    /// The position of the pointer. No other device moves it.
    pointer_position: (f64, f64),
    keyboard: Keyboard,
    virtual_keyboard: VirtualKeyboard,
    output_size: (u32, u32),
    started: Instant,
    picture: Option<FrameBuffer>,
    watched: Option<FrameBuffer>,
    /// The frame that Sway completes at the next change.
    watch: Option<ZwlrScreencopyFrameV1>,
}

impl SwayClient {
    /// Connects to the socket of the private Sway, and adds the pointer and the keyboard.
    pub(super) fn connect(socket: &Path, output_size: (u32, u32)) -> io::Result<Self> {
        if !socket.is_absolute() || output_size.0 == 0 || output_size.1 == 0 {
            return Err(io::Error::from(io::ErrorKind::InvalidInput));
        }
        // The explicit socket excludes WAYLAND_DISPLAY and WAYLAND_SOCKET of the user.
        let connection =
            Connection::from_socket(sway_ipc::connect(socket)?).map_err(io::Error::other)?;
        let mut queue = connection.new_event_queue();
        let handle = queue.handle();
        let mut answers = Answers::default();
        let registry = connection.display().get_registry(&handle, ());
        round_trip(&connection, &mut queue, &mut answers)?;

        let find = |interface: &str| {
            answers
                .globals
                .iter()
                .find(|(_, known, _)| known == interface)
                .map(|(name, _, version)| (*name, *version))
                .ok_or_else(|| io::Error::other(format!("Sway does not offer {interface}")))
        };
        let (name, _) = find("wl_output")?;
        let output = registry.bind(name, 1, &handle, ());
        let (name, _) = find("wl_shm")?;
        let shm = registry.bind(name, 1, &handle, ());
        let (name, version) = find("zwlr_screencopy_manager_v1")?;
        if version < 2 {
            return Err(io::Error::other("Sway does not report changes of a pixel"));
        }
        let screencopy = registry.bind(name, 2, &handle, ());
        let (name, _) = find("zwlr_virtual_pointer_manager_v1")?;
        let pointers: ZwlrVirtualPointerManagerV1 = registry.bind(name, 1, &handle, ());
        let pointer = pointers.create_virtual_pointer(None, &handle, ());
        pointers.destroy();
        let (name, _) = find("wl_seat")?;
        let seat = registry.bind(name, 1, &handle, ());
        let (name, _) = find(sway_keyboard::MANAGER)?;
        let virtual_keyboard = VirtualKeyboard::create(&connection, &registry, name, &seat)?;
        let keyboard = Keyboard::default();
        virtual_keyboard.send(&[keyboard.first_keymap()], 0)?;
        let mut client = Self {
            connection,
            queue,
            answers,
            output,
            shm,
            screencopy,
            pointer,
            pointer_position: (0.0, 0.0),
            keyboard,
            virtual_keyboard,
            output_size,
            started: Instant::now(),
            picture: None,
            watched: None,
            watch: None,
        };
        // Sway does not report where its pointer starts. A scroll without a target moves the
        // pointer to the known position, so it needs one.
        client.send_motion((
            f64::from(output_size.0) / 2.0,
            f64::from(output_size.1) / 2.0,
        ));
        client.synchronize()?;
        Ok(client)
    }

    /// Waits until Sway handled each request, and returns its protocol error.
    fn synchronize(&mut self) -> io::Result<()> {
        round_trip(&self.connection, &mut self.queue, &mut self.answers)
    }

    fn time(&self) -> u32 {
        self.started.elapsed().as_millis() as u32
    }

    /// Moves the pointer to the pixel that holds the point. A rounded one could be the first
    /// pixel of the next window.
    ///
    /// Xwayland adds the distance of a motion to the position when the motion enters another X11
    /// window. A second motion inside the same pixel gives the correct position.
    fn send_motion(&mut self, (x, y): (f64, f64)) {
        /// The number of the positions inside a pixel.
        const PARTS: u32 = 4;
        let (width, height) = self.output_size;
        let x = x.floor().clamp(0.0, f64::from(width - 1));
        let y = y.floor().clamp(0.0, f64::from(height - 1));
        // The last position is the center of the pixel, so a rounding error of Sway cannot reach
        // the next pixel.
        for part in [1, 2] {
            self.pointer.motion_absolute(
                self.time(),
                x as u32 * PARTS + part,
                y as u32 * PARTS + part,
                width * PARTS,
                height * PARTS,
            );
            self.pointer.frame();
        }
        self.pointer_position = (x, y);
    }

    /// Reports whether a key gives `symbol` only together with Shift.
    pub(super) fn needs_shift(&self, symbol: u32) -> bool {
        self.keyboard.needs_shift(symbol)
    }

    /// Presses or releases the key of `symbol`. `wait_for_reader` waits until the application with
    /// the focus read its events.
    pub(super) fn key(
        &mut self,
        symbol: u32,
        down: bool,
        wait_for_reader: impl FnOnce() -> Result<(), String>,
    ) -> bool {
        let mut keyboard = self.keyboard.clone();
        let requests = keyboard.key(symbol, down);
        self.send_keys(keyboard, &requests, wait_for_reader).is_ok()
    }

    /// Types the first characters of `text`, and returns their length in bytes. `wait_for_reader`
    /// is the same as for `key`.
    ///
    /// # Errors
    /// Returns the reason for the user when none of them arrives.
    pub(super) fn type_part(
        &mut self,
        text: &str,
        wait_for_reader: impl FnOnce() -> Result<(), String>,
    ) -> Result<usize, String> {
        let mut keyboard = self.keyboard.clone();
        let (requests, length) = keyboard
            .type_part(text)
            .ok_or("The text holds a control character that no key gives")?;
        self.send_keys(keyboard, &requests, wait_for_reader)?;
        std::thread::sleep(TEXT_PAUSE);
        Ok(length)
    }

    /// Sends the requests, after which the keyboard has the state `next`. It keeps its present state
    /// when nothing goes out, because Sway then has the old keymap.
    fn send_keys(
        &mut self,
        next: Keyboard,
        requests: &[KeyboardRequest],
        wait_for_reader: impl FnOnce() -> Result<(), String>,
    ) -> Result<(), String> {
        // An X11 application reads the keymap when it handles a key, so its earlier keys must not
        // find another symbol. A Wayland application gets the keymap and the keys in their order.
        if let Some(KeyboardRequest::Keymap { replaces: true, .. }) = requests.first() {
            wait_for_reader()?;
        }
        self.keyboard = next;
        self.virtual_keyboard
            .send(requests, self.time())
            .and_then(|()| self.synchronize())
            .map_err(|_| "Sway does not accept the input".into())
    }

    pub(super) fn move_pointer(&mut self, point: (f64, f64)) -> bool {
        self.send_motion(point);
        self.synchronize().is_ok()
    }

    /// Presses or releases a button at the present position of the pointer.
    pub(super) fn button(&mut self, button: Button, down: bool) -> bool {
        let state = if down {
            wl_pointer::ButtonState::Pressed
        } else {
            wl_pointer::ButtonState::Released
        };
        self.pointer
            .button(self.time(), evdev_button(button), state);
        self.pointer.frame();
        self.synchronize().is_ok()
    }

    pub(super) fn scroll(&mut self, dx: f64, dy: f64) -> bool {
        // The protocol sends a distance as a fixed-point number of 24 integer bits.
        let is_valid = |delta: f64| delta.is_finite() && delta.abs() <= 8_388_607.0;
        if !is_valid(dx) || !is_valid(dy) {
            return false;
        }
        if dx == 0.0 && dy == 0.0 {
            return true;
        }
        // A window can open under a pointer that stays where it is. Only a motion tells an X11
        // application the position then.
        self.send_motion(self.pointer_position);
        self.pointer.axis_source(wl_pointer::AxisSource::Continuous);
        for (axis, delta) in scroll_axes(dx, dy) {
            self.pointer.axis(self.time(), axis, delta);
        }
        self.pointer.frame();
        self.synchronize().is_ok()
    }

    fn request_frame(&mut self, frame_use: FrameUse) -> ZwlrScreencopyFrameV1 {
        const WITHOUT_CURSOR: i32 = 0;
        *self.answers.frame(frame_use) = FrameAnswer::default();
        self.screencopy.capture_output(
            WITHOUT_CURSOR,
            &self.output,
            &self.queue.handle(),
            frame_use,
        )
    }

    /// Captures the present picture of the output as RGBA.
    pub(super) fn capture(&mut self) -> io::Result<(Vec<u8>, u32, u32)> {
        let frame = self.request_frame(FrameUse::Picture);
        let result = self.copy_picture(&frame);
        frame.destroy();
        result
    }

    fn copy_picture(&mut self, frame: &ZwlrScreencopyFrameV1) -> io::Result<(Vec<u8>, u32, u32)> {
        let deadline = Instant::now() + ANSWER_LIMIT;
        let refused = || io::Error::other("Sway refused the capture of its output");
        self.dispatch_until(deadline, |answers| {
            answers.picture.layout.is_some() || answers.picture.done.is_some()
        })?;
        let layout = self.answers.picture.layout.ok_or_else(refused)?;
        fit_buffer(&mut self.picture, &self.shm, &self.queue.handle(), layout)?;
        let buffer = self.picture.as_ref().ok_or_else(refused)?;
        frame.copy(&buffer.buffer);
        self.dispatch_until(deadline, |answers| answers.picture.done.is_some())?;
        if self.answers.picture.done != Some(Ok(())) {
            return Err(refused());
        }
        let buffer = self.picture.as_ref().ok_or_else(refused)?;
        // SAFETY: Sway reported the end of its write, and it writes again only after the next
        // request. The mapping holds `size` bytes.
        let pixels = unsafe { std::slice::from_raw_parts(buffer.mapping.as_ptr(), buffer.size) };
        let rgba = layout
            .to_rgba(pixels, self.answers.picture.is_upside_down)
            .ok_or_else(refused)?;
        Ok((rgba, layout.width, layout.height))
    }

    /// Reports whether a pixel changed since the last call that returned true. The first call
    /// returns true.
    pub(super) fn take_damage(&mut self) -> io::Result<bool> {
        dispatch_arrived(&self.connection, &mut self.queue, &mut self.answers)?;
        if self.watch.is_some() && self.answers.watch.done.is_none() {
            return Ok(false);
        }
        if let Some(frame) = self.watch.take() {
            frame.destroy();
        }
        self.watch = Some(self.start_watch()?);
        Ok(true)
    }

    /// Requests a frame that Sway completes at the next change. Sway also counts a change
    /// between the end of the last watch and this request.
    fn start_watch(&mut self) -> io::Result<ZwlrScreencopyFrameV1> {
        let frame = self.request_frame(FrameUse::Watch);
        // Sway sends the layout at once, because the output can have a new size.
        self.dispatch_until(Instant::now() + ANSWER_LIMIT, |answers| {
            answers.watch.layout.is_some() || answers.watch.done.is_some()
        })?;
        if let Some(layout) = self.answers.watch.layout {
            fit_buffer(&mut self.watched, &self.shm, &self.queue.handle(), layout)?;
        }
        if let Some(buffer) = &self.watched {
            frame.copy_with_damage(&buffer.buffer);
        }
        self.queue.flush().map_err(io::Error::other)?;
        Ok(frame)
    }

    fn dispatch_until(
        &mut self,
        deadline: Instant,
        done: impl Fn(&Answers) -> bool,
    ) -> io::Result<()> {
        dispatch_until(
            &self.connection,
            &mut self.queue,
            &mut self.answers,
            deadline,
            done,
        )
    }
}

fn scroll_axes(dx: f64, dy: f64) -> impl Iterator<Item = (wl_pointer::Axis, f64)> {
    [
        (wl_pointer::Axis::HorizontalScroll, dx),
        (wl_pointer::Axis::VerticalScroll, dy),
    ]
    .into_iter()
    .filter(|(_, delta)| *delta != 0.0)
}

/// Keeps `buffer` when it has the layout of the next frame, and replaces it otherwise.
fn fit_buffer(
    buffer: &mut Option<FrameBuffer>,
    shm: &WlShm,
    handle: &QueueHandle<Answers>,
    layout: FrameLayout,
) -> io::Result<()> {
    if buffer.as_ref().is_none_or(|known| known.layout != layout) {
        *buffer = Some(FrameBuffer::new(shm, handle, layout)?);
    }
    Ok(())
}

/// Waits until Sway handled each request before this call. The answer to an older call can arrive
/// first, and it confirms nothing about the requests after that one.
fn round_trip(
    connection: &Connection,
    queue: &mut EventQueue<Answers>,
    answers: &mut Answers,
) -> io::Result<()> {
    dispatch_arrived(connection, queue, answers)?;
    let owes_answer = answers.answered_round_trips < answers.started_round_trips;
    let limit = if owes_answer {
        LATE_ANSWER_LIMIT
    } else {
        ANSWER_LIMIT
    };
    connection.display().sync(&queue.handle(), ());
    answers.started_round_trips += 1;
    let started = answers.started_round_trips;
    dispatch_until(
        connection,
        queue,
        answers,
        Instant::now() + limit,
        |answers| answers.answered_round_trips >= started,
    )
}

/// Handles the events that arrived, without a wait.
fn dispatch_arrived(
    connection: &Connection,
    queue: &mut EventQueue<Answers>,
    answers: &mut Answers,
) -> io::Result<()> {
    dispatch_until(connection, queue, answers, Instant::now(), |_| false).or_else(|error| {
        match error.kind() {
            io::ErrorKind::TimedOut => Ok(()),
            _ => Err(error),
        }
    })
}

/// Handles the events of Sway until `done` returns true, or returns `TimedOut` at `deadline`.
fn dispatch_until(
    connection: &Connection,
    queue: &mut EventQueue<Answers>,
    answers: &mut Answers,
    deadline: Instant,
    done: impl Fn(&Answers) -> bool,
) -> io::Result<()> {
    loop {
        queue.dispatch_pending(answers).map_err(io::Error::other)?;
        if done(answers) {
            return Ok(());
        }
        queue.flush().map_err(io::Error::other)?;
        // Another reader left events in the queue.
        let Some(events) = queue.prepare_read() else {
            continue;
        };
        let socket = connection.backend().poll_fd().as_raw_fd();
        if !wait_readable(socket, deadline)? {
            return Err(io::Error::new(
                io::ErrorKind::TimedOut,
                "Sway did not answer in time",
            ));
        }
        match events.read() {
            Ok(_) => {}
            Err(wayland_client::backend::WaylandError::Io(error))
                if error.kind() == io::ErrorKind::WouldBlock => {}
            Err(error) => return Err(io::Error::other(error)),
        }
    }
}

/// Waits until `socket` has data. Returns false at `deadline`.
fn wait_readable(socket: std::os::fd::RawFd, deadline: Instant) -> io::Result<bool> {
    loop {
        // One more millisecond, because `poll` would otherwise return before the deadline.
        let remaining = deadline.saturating_duration_since(Instant::now());
        let timeout = remaining.as_micros().div_ceil(1000) as libc::c_int;
        let mut request = libc::pollfd {
            fd: socket,
            events: libc::POLLIN,
            revents: 0,
        };
        // SAFETY: The descriptor is open, and `request` is one writable structure.
        match unsafe { libc::poll(&raw mut request, 1, timeout) } {
            0 => return Ok(false),
            -1 => {
                let error = io::Error::last_os_error();
                if error.kind() != io::ErrorKind::Interrupted {
                    return Err(error);
                }
            }
            _ => return Ok(true),
        }
    }
}

#[cfg(test)]
mod tests {
    use std::io::{Read, Write};
    use std::os::unix::net::UnixStream;

    use super::*;

    #[test]
    fn action_dispatch_sway_keeps_both_axis_signs_and_omits_zero_axes() {
        assert_eq!(
            scroll_axes(40.0, -80.0).collect::<Vec<_>>(),
            [
                (wl_pointer::Axis::HorizontalScroll, 40.0),
                (wl_pointer::Axis::VerticalScroll, -80.0),
            ]
        );
        assert_eq!(
            scroll_axes(0.0, 0.125).collect::<Vec<_>>(),
            [(wl_pointer::Axis::VerticalScroll, 0.125)]
        );
    }

    #[test]
    fn action_dispatch_sway_never_connects_a_default_wayland_socket() {
        assert!(SwayClient::connect(Path::new("wayland-0"), (800, 600)).is_err());
    }

    #[test]
    fn a_compositor_that_never_answers_does_not_hold_the_caller() {
        let directory = tempfile::tempdir().unwrap();
        let socket = directory.path().join("silent");
        let _listener = std::os::unix::net::UnixListener::bind(&socket).unwrap();
        let started = Instant::now();
        let error = SwayClient::connect(&socket, (800, 600)).err().unwrap();
        assert_eq!(error.kind(), io::ErrorKind::TimedOut);
        assert!(started.elapsed() < ANSWER_LIMIT * 3);
    }

    /// Reads one request `wl_display.sync`, and returns the ID of its callback.
    fn read_sync(compositor: &mut UnixStream) -> u32 {
        let mut request = [0; 12];
        compositor.read_exact(&mut request).unwrap();
        let [display, header, callback] = words(&request);
        assert_eq!((display, header), (1, 12 << 16), "the request is no sync");
        callback
    }

    fn words(bytes: &[u8; 12]) -> [u32; 3] {
        let mut words = bytes.as_chunks::<4>().0.iter();
        std::array::from_fn(|_| u32::from_ne_bytes(*words.next().unwrap()))
    }

    /// Sends the event `wl_callback.done`.
    fn answer_sync(compositor: &mut UnixStream, callback: u32) {
        let event = [callback, 12 << 16, 0].map(u32::to_ne_bytes).concat();
        compositor.write_all(&event).unwrap();
    }

    #[test]
    fn a_late_answer_does_not_confirm_the_next_request() {
        let (client, mut compositor) = UnixStream::pair().unwrap();
        let connection = Connection::from_socket(client).unwrap();
        let mut queue = connection.new_event_queue();
        let mut answers = Answers::default();
        let mut round_trip = || {
            let started = Instant::now();
            let result = round_trip(&connection, &mut queue, &mut answers);
            (result.map_err(|error| error.kind()), started.elapsed())
        };
        let (result, _) = round_trip();
        assert_eq!(result, Err(io::ErrorKind::TimedOut));
        let first = read_sync(&mut compositor);

        // The first answer arrives while the client waits for the second one.
        let answering = std::thread::spawn(move || {
            let second = read_sync(&mut compositor);
            answer_sync(&mut compositor, first);
            (compositor, second)
        });
        let (result, waited) = round_trip();
        assert_eq!(result, Err(io::ErrorKind::TimedOut));
        // Nobody waits long as long as Sway owes an older answer.
        assert!(waited < ANSWER_LIMIT / 2, "{waited:?}");
        let (mut compositor, second) = answering.join().unwrap();

        answer_sync(&mut compositor, second);
        let answering = std::thread::spawn(move || {
            let third = read_sync(&mut compositor);
            // A compositor that answered each request gets the complete time again.
            std::thread::sleep(LATE_ANSWER_LIMIT * 3);
            answer_sync(&mut compositor, third);
            compositor
        });
        assert_eq!(round_trip().0, Ok(()));
        answering.join().unwrap();
    }

    #[test]
    fn each_pixel_format_gives_the_same_picture() {
        let layout = |format, stride| FrameLayout {
            format,
            width: 1,
            height: 2,
            stride,
        };
        let rgba = [1, 2, 3, 255, 4, 5, 6, 255];
        let blue_first = [3, 2, 1, 0, 9, 9, 9, 9, 6, 5, 4, 0, 9, 9, 9, 9];
        for format in [wl_shm::Format::Argb8888, wl_shm::Format::Xrgb8888] {
            assert_eq!(layout(format, 8).to_rgba(&blue_first, false).unwrap(), rgba);
        }
        let red_first = [1, 2, 3, 0, 4, 5, 6, 0];
        for format in [wl_shm::Format::Abgr8888, wl_shm::Format::Xbgr8888] {
            assert_eq!(layout(format, 4).to_rgba(&red_first, false).unwrap(), rgba);
        }
        let short = layout(wl_shm::Format::Bgr888, 4);
        assert_eq!(
            short.to_rgba(&[1, 2, 3, 9, 4, 5, 6, 9], false).unwrap(),
            rgba
        );
        assert_eq!(
            layout(wl_shm::Format::Abgr8888, 4)
                .to_rgba(&red_first, true)
                .unwrap(),
            [4, 5, 6, 255, 1, 2, 3, 255]
        );
        assert!(layout(wl_shm::Format::Abgr8888, 4)
            .to_rgba(&red_first[..6], false)
            .is_none());
        assert!(layout(wl_shm::Format::Yuyv, 4).size().is_none());
        assert!(layout(wl_shm::Format::Abgr8888, 3).size().is_none());
    }
}
