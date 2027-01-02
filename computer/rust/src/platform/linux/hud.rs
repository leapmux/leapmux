//! The local control indicator of a physical X11 desktop, and the monitor for the stop shortcut,
//! which reads the keyboards in `/dev/input`.
//!
//! The indicator is an X11 window without a window manager. X11 cannot exclude a window from a
//! capture of the screen, so the indicator is in each picture.

#[cfg(target_os = "linux")]
use std::collections::BTreeMap;
use std::collections::BTreeSet;
use std::io;
#[cfg(target_os = "linux")]
use std::os::fd::{AsRawFd, FromRawFd, OwnedFd};
#[cfg(target_os = "linux")]
use std::path::{Path, PathBuf};
#[cfg(target_os = "linux")]
use std::sync::atomic::{AtomicBool, Ordering};
#[cfg(target_os = "linux")]
use std::sync::Arc;

#[cfg(target_os = "linux")]
mod lettering;
#[cfg(target_os = "linux")]
mod window;
#[cfg(target_os = "linux")]
use super::xcb::X11Cookie;
use crate::backend::PanicHotkey;
#[cfg(target_os = "linux")]
use crate::backend::SharedHotkey;
use crate::platform::indicator::IndicatorState;
use crate::proto::leapmux::computer_ipc::v1::UpdateOverlayRequest;
use crate::proto::leapmux::v1::ComputerDisplay;
#[cfg(target_os = "linux")]
use crate::stop::StopSignal;
#[cfg(target_os = "linux")]
use window::NativeX11HudWindow;

/// Linux `evdev` event types and codes (`linux/input-event-codes.h`).
pub const EV_SYN: u16 = 0x00;
pub const EV_KEY: u16 = 0x01;
pub const SYN_REPORT: u16 = 0;
pub const SYN_DROPPED: u16 = 3;
pub const KEY_ESC: u16 = 1;
pub const KEY_LEFTCTRL: u16 = 29;
pub const KEY_LEFTALT: u16 = 56;
pub const KEY_RIGHTCTRL: u16 = 97;
pub const KEY_RIGHTALT: u16 = 100;
pub const KEY_LEFTSHIFT: u16 = 42;
pub const KEY_RIGHTSHIFT: u16 = 54;

const MODIFIER_KEYS: [u16; 6] = [
    KEY_LEFTCTRL,
    KEY_RIGHTCTRL,
    KEY_LEFTALT,
    KEY_RIGHTALT,
    KEY_LEFTSHIFT,
    KEY_RIGHTSHIFT,
];

/// The local control indicator of a physical desktop.
#[derive(Default)]
pub struct LinuxHudOverlay {
    state: IndicatorState,
    #[cfg(target_os = "linux")]
    x11_window: Option<NativeX11HudWindow>,
}

#[cfg_attr(
    not(target_os = "linux"),
    expect(clippy::unused_self, reason = "only Linux opens the window")
)]
impl LinuxHudOverlay {
    #[must_use]
    pub fn new(panic_hotkey: PanicHotkey) -> Self {
        Self {
            state: IndicatorState {
                panic_hotkey,
                ..Default::default()
            },
            #[cfg(target_os = "linux")]
            x11_window: None,
        }
    }

    /// Opens the window on `display`. `cookie` is the key of a private server.
    #[cfg(target_os = "linux")]
    pub(super) fn attach_x11_display(
        &mut self,
        display_name: &str,
        cookie: Option<&X11Cookie>,
        display: &ComputerDisplay,
    ) {
        self.x11_window = NativeX11HudWindow::open(display_name, cookie, display);
    }

    #[must_use]
    pub fn has_native_x11_window(&self) -> bool {
        #[cfg(target_os = "linux")]
        {
            self.x11_window.is_some()
        }
        #[cfg(not(target_os = "linux"))]
        {
            false
        }
    }

    #[cfg(test)]
    pub(super) fn is_visible(&self) -> bool {
        self.state.visible
    }

    /// Reports whether the desktop does not show the indicator, although the session needs it.
    #[must_use]
    pub fn is_missing(&self) -> bool {
        #[cfg(target_os = "linux")]
        {
            self.state.visible
                && self
                    .x11_window
                    .as_ref()
                    .is_some_and(NativeX11HudWindow::is_missing)
        }
        #[cfg(not(target_os = "linux"))]
        {
            false
        }
    }

    /// Moves the indicator to the display that the session now controls.
    pub fn move_to(&mut self, display: &ComputerDisplay) {
        #[cfg(target_os = "linux")]
        if let Some(window) = &mut self.x11_window {
            window.move_to(display, &self.state);
        }
        #[cfg(not(target_os = "linux"))]
        let _ = display;
    }

    pub fn apply(&mut self, req: &UpdateOverlayRequest) {
        if self.state.apply(req) {
            self.update_window();
        }
    }

    pub fn set_panic_hotkey(&mut self, chord: PanicHotkey) {
        if self.state.panic_hotkey == chord {
            return;
        }
        self.state.panic_hotkey = chord;
        self.update_window();
    }

    pub fn hide(&mut self) {
        self.state.hide();
        self.update_window();
    }

    fn update_window(&mut self) {
        #[cfg(target_os = "linux")]
        if let Some(window) = &mut self.x11_window {
            if self.state.visible {
                window.show(&self.state);
            } else {
                window.hide();
            }
        }
    }

    /// Keeps a visible indicator on top and complete.
    #[cfg(target_os = "linux")]
    pub fn poll(&mut self) {
        if let Some(window) = &mut self.x11_window {
            window.poll();
        }
    }
}

/// The keys of a keyboard that are down, with one bit for each `evdev` code.
type PressedKeys = [u8; 96];

fn is_down(keys: &PressedKeys, code: u16) -> bool {
    keys[usize::from(code / 8)] & (1 << (code % 8)) != 0
}

/// Finds the stop shortcut in the events of one keyboard.
#[derive(Clone, Debug, Default)]
pub struct StopShortcutTracker {
    pressed_modifiers: BTreeSet<u16>,
    panic_hotkey: PanicHotkey,
    /// The kernel lost events, and the present report is not complete yet.
    has_lost_events: bool,
}

impl StopShortcutTracker {
    /// Follows one event, and returns whether the shortcut was pressed. `read_keys` returns the
    /// keys that are down now. It runs when the kernel lost events, such as after a slow request.
    ///
    /// # Errors
    /// Returns the error of `read_keys`.
    pub fn on_input_event(
        &mut self,
        event_type: u16,
        code: u16,
        value: i32,
        read_keys: impl FnOnce() -> io::Result<PressedKeys>,
    ) -> io::Result<bool> {
        match (event_type, code) {
            (EV_SYN, SYN_DROPPED) => self.has_lost_events = true,
            (EV_SYN, SYN_REPORT) if self.has_lost_events => {
                self.has_lost_events = false;
                return Ok(self.set_keys(&read_keys()?));
            }
            // The kernel documentation requires to ignore the rest of an incomplete report.
            _ if self.has_lost_events => {}
            (EV_KEY, _) if MODIFIER_KEYS.contains(&code) => {
                if value == 0 {
                    self.pressed_modifiers.remove(&code);
                } else {
                    self.pressed_modifiers.insert(code);
                }
            }
            (EV_KEY, KEY_ESC) if value != 0 => return Ok(self.has_chord()),
            _ => {}
        }
        Ok(false)
    }

    /// Replaces the state of the keys, and returns whether they hold the complete shortcut.
    fn set_keys(&mut self, keys: &PressedKeys) -> bool {
        self.pressed_modifiers = MODIFIER_KEYS
            .into_iter()
            .filter(|&code| is_down(keys, code))
            .collect();
        is_down(keys, KEY_ESC) && self.has_chord()
    }

    fn has_chord(&self) -> bool {
        let held = |left, right| {
            self.pressed_modifiers.contains(&left) || self.pressed_modifiers.contains(&right)
        };
        self.panic_hotkey.matches(
            held(KEY_LEFTCTRL, KEY_RIGHTCTRL),
            held(KEY_LEFTALT, KEY_RIGHTALT),
            held(KEY_LEFTSHIFT, KEY_RIGHTSHIFT),
        )
    }
}

/// The access to the input devices, which a test replaces.
#[cfg(target_os = "linux")]
#[derive(Clone, Copy)]
pub(super) struct KeyboardAccess {
    /// Opens an input device, and returns `None` for one that is not a readable keyboard.
    pub(super) open: fn(&Path) -> Option<OwnedFd>,
    pub(super) read_keys: fn(&OwnedFd) -> io::Result<PressedKeys>,
}

/// Reads the events of each keyboard in `/dev/input` to find the stop shortcut. It never grabs a
/// keyboard, so the applications receive the same events.
///
/// It also reads a keyboard that connects later.
#[cfg(target_os = "linux")]
pub struct NativeEvdevMonitor {
    directory: PathBuf,
    access: KeyboardAccess,
    /// Reports the new devices of `directory`. `None` while the directory does not exist.
    watch: Option<OwnedFd>,
    keyboards: BTreeMap<PathBuf, (OwnedFd, StopShortcutTracker)>,
    panic_hotkey: PanicHotkey,
}

#[cfg(target_os = "linux")]
impl NativeEvdevMonitor {
    #[must_use]
    pub fn open_readable_devices() -> Self {
        Self::open(
            "/dev/input".into(),
            KeyboardAccess {
                open: open_keyboard,
                read_keys: read_pressed_keys,
            },
        )
    }

    /// As `open_readable_devices`, for a test that replaces the devices.
    pub(super) fn open(directory: PathBuf, access: KeyboardAccess) -> Self {
        let mut monitor = Self {
            directory,
            access,
            watch: None,
            keyboards: BTreeMap::new(),
            panic_hotkey: PanicHotkey::default(),
        };
        monitor.find_keyboards();
        monitor
    }

    #[must_use]
    fn is_available(&self) -> bool {
        !self.keyboards.is_empty()
    }

    /// Waits for an event of a keyboard or a new device. Returns false when `end` has its event, which
    /// ends the watch.
    fn wait(&self, end: &OwnedFd) -> bool {
        /// Nothing reports the first device while the directory is absent.
        const SEARCH_INTERVAL_MS: libc::c_int = 1_000;
        const NO_LIMIT: libc::c_int = -1;
        let keyboards = self.keyboards.values().map(|(keyboard, _)| keyboard);
        let mut sources: Vec<_> = std::iter::once(end)
            .chain(&self.watch)
            .chain(keyboards)
            .map(|source| libc::pollfd {
                fd: source.as_raw_fd(),
                events: libc::POLLIN,
                revents: 0,
            })
            .collect();
        let limit = if self.watch.is_some() {
            NO_LIMIT
        } else {
            SEARCH_INTERVAL_MS
        };
        // The result needs no check, because the next read of each source finds its state.
        // SAFETY: Each descriptor is open during the call, and `sources` is writable.
        unsafe { libc::poll(sources.as_mut_ptr(), sources.len() as libc::nfds_t, limit) };
        sources[0].revents == 0
    }

    fn set_panic_hotkey(&mut self, chord: PanicHotkey) {
        self.panic_hotkey = chord;
        for (_, tracker) in self.keyboards.values_mut() {
            tracker.panic_hotkey = chord;
        }
    }

    /// Opens each keyboard that is not open yet.
    fn find_keyboards(&mut self) {
        // The watch starts before the directory is read, so no device can appear unseen.
        if self.watch.is_none() {
            self.watch = watch_new_files(&self.directory);
        }
        let Ok(entries) = std::fs::read_dir(&self.directory) else {
            return;
        };
        for entry in entries.flatten() {
            let path = entry.path();
            if !entry.file_name().to_string_lossy().starts_with("event")
                || self.keyboards.contains_key(&path)
            {
                continue;
            }
            let Some(keyboard) = (self.access.open)(&path) else {
                continue;
            };
            let mut tracker = StopShortcutTracker {
                panic_hotkey: self.panic_hotkey,
                ..Default::default()
            };
            // A key can be down already. Its press is not in the events.
            if let Ok(keys) = (self.access.read_keys)(&keyboard) {
                tracker.set_keys(&keys);
                self.keyboards.insert(path, (keyboard, tracker));
            }
        }
    }

    /// Reads the waiting events without a wait, and returns whether the stop shortcut was
    /// pressed on a keyboard.
    fn poll_stop_shortcut(&mut self) -> bool {
        let known = self.keyboards.len();
        let read_keys = self.access.read_keys;
        let mut triggered = false;
        self.keyboards.retain(|_, (keyboard, tracker)| {
            read_keyboard(keyboard, tracker, read_keys, &mut triggered).is_ok()
        });
        // A new keyboard can have the path of one that disconnected, so the search comes last.
        let has_lost_keyboard = self.keyboards.len() < known;
        if self.watch.as_ref().is_none_or(has_new_files) || has_lost_keyboard {
            // The kernel removes the directory with its last device, and the watch with it.
            self.watch = None;
            self.find_keyboards();
        }
        triggered
    }
}

/// The thread that watches the keyboards for the stop shortcut. So nothing that holds the backend
/// thread delays the stop.
#[cfg(target_os = "linux")]
pub(super) struct KeyboardWatch {
    state: Arc<WatchState>,
    /// An `eventfd` that ends the thread.
    end: Arc<OwnedFd>,
    thread: Option<std::thread::JoinHandle<()>>,
}

#[cfg(target_os = "linux")]
#[derive(Default)]
struct WatchState {
    /// A keyboard is readable. False also after the end of the thread.
    reads_keyboard: AtomicBool,
    hotkey: SharedHotkey,
}

#[cfg(target_os = "linux")]
impl KeyboardWatch {
    /// Starts the thread, which presses `stop`.
    ///
    /// # Errors
    /// Returns an error when the system gives no thread or no descriptor.
    pub(super) fn start(monitor: NativeEvdevMonitor, stop: StopSignal) -> io::Result<Self> {
        // SAFETY: The call takes only numbers, and it returns a new descriptor.
        let end = unsafe { libc::eventfd(0, libc::EFD_CLOEXEC | libc::EFD_NONBLOCK) };
        if end < 0 {
            return Err(io::Error::last_os_error());
        }
        // SAFETY: `eventfd` returned a descriptor that nothing else owns.
        let end = Arc::new(unsafe { OwnedFd::from_raw_fd(end) });
        let state = Arc::<WatchState>::default();
        let is_available = monitor.is_available();
        state.reads_keyboard.store(is_available, Ordering::SeqCst);
        let (shared, shared_end) = (Arc::clone(&state), Arc::clone(&end));
        let thread = std::thread::Builder::new()
            .name("lmx-keyboard".into())
            .spawn(move || shared.watch(monitor, &shared_end, &stop))?;
        Ok(Self {
            state,
            end,
            thread: Some(thread),
        })
    }

    /// Reports whether the stop shortcut works, because a keyboard is readable.
    #[must_use]
    pub(super) fn reads_keyboard(&self) -> bool {
        self.state.reads_keyboard.load(Ordering::SeqCst)
    }

    pub(super) fn set_panic_hotkey(&self, chord: PanicHotkey) {
        self.state.hotkey.set(chord);
    }
}

#[cfg(target_os = "linux")]
impl WatchState {
    fn watch(&self, mut monitor: NativeEvdevMonitor, end: &OwnedFd, stop: &StopSignal) {
        /// The time after each event, in which the thread does not wait for the next one.
        ///
        /// `poll(2)` returns at once as long as a source reports an error. The kernel gives an error
        /// also to the read of a disconnected keyboard, and the monitor then drops it. But a device
        /// that opens again and fails again, or a `poll(2)` that fails, must not take a processor.
        const REST: std::time::Duration = std::time::Duration::from_millis(5);
        /// Nobody watches after the end of the thread, also after a panic.
        struct OnEnd<'a>(&'a AtomicBool);

        impl Drop for OnEnd<'_> {
            fn drop(&mut self) {
                self.0.store(false, Ordering::SeqCst);
            }
        }

        let _on_end = OnEnd(&self.reads_keyboard);
        loop {
            // The events that arrived use the present shortcut.
            monitor.set_panic_hotkey(self.hotkey.get());
            if monitor.poll_stop_shortcut() {
                stop.press();
            }
            let is_available = monitor.is_available();
            self.reads_keyboard.store(is_available, Ordering::SeqCst);
            if !monitor.wait(end) {
                return;
            }
            std::thread::sleep(REST);
        }
    }
}

#[cfg(target_os = "linux")]
impl Drop for KeyboardWatch {
    fn drop(&mut self) {
        let one = 1_u64;
        // SAFETY: The descriptor is open, and the call reads the 8 bytes of `one`.
        unsafe {
            libc::write(
                self.end.as_raw_fd(),
                (&raw const one).cast(),
                size_of::<u64>(),
            )
        };
        if let Some(thread) = self.thread.take() {
            let _ = thread.join();
        }
    }
}

/// Reads the waiting events of a keyboard. An error means that the keyboard is disconnected.
#[cfg(target_os = "linux")]
fn read_keyboard(
    keyboard: &OwnedFd,
    tracker: &mut StopShortcutTracker,
    read_keys: fn(&OwnedFd) -> io::Result<PressedKeys>,
    triggered: &mut bool,
) -> io::Result<()> {
    let mut ev = libc::input_event {
        time: libc::timeval {
            tv_sec: 0,
            tv_usec: 0,
        },
        type_: 0,
        code: 0,
        value: 0,
    };
    let sz = std::mem::size_of::<libc::input_event>();
    loop {
        // SAFETY: `keyboard` is open with `O_NONBLOCK`, and `ev` is writable for `sz` bytes. Each
        // bit pattern is a valid event.
        let n = unsafe { libc::read(keyboard.as_raw_fd(), std::ptr::from_mut(&mut ev).cast(), sz) };
        if n < 0 {
            let error = io::Error::last_os_error();
            return match error.kind() {
                io::ErrorKind::WouldBlock | io::ErrorKind::Interrupted => Ok(()),
                _ => Err(error),
            };
        }
        if n != sz as isize {
            return Err(io::ErrorKind::UnexpectedEof.into());
        }
        *triggered |=
            tracker.on_input_event(ev.type_, ev.code, ev.value, || read_keys(keyboard))?;
    }
}

/// The code of an `evdev` request that fills `T`, which holds one bit for each key.
#[cfg(target_os = "linux")]
fn evdev_request<T>(number: u32) -> libc::Ioctl {
    libc::_IOR::<T>(u32::from(b'E'), number)
}

#[cfg(target_os = "linux")]
fn read_pressed_keys(keyboard: &OwnedFd) -> io::Result<PressedKeys> {
    const EVIOCGKEY: u32 = 0x18;
    let mut keys = [0; 96];
    // SAFETY: The descriptor is open, and the kernel writes at most the size in the request, which
    // is the size of `keys`.
    let read = unsafe {
        libc::ioctl(
            keyboard.as_raw_fd(),
            evdev_request::<PressedKeys>(EVIOCGKEY),
            keys.as_mut_ptr(),
        )
    };
    if read < 0 {
        return Err(io::Error::last_os_error());
    }
    Ok(keys)
}

#[cfg(target_os = "linux")]
fn open_keyboard(path: &Path) -> Option<OwnedFd> {
    use std::os::unix::fs::OpenOptionsExt;

    /// `EVIOCGBIT` for the type `EV_KEY`.
    const SUPPORTED_KEYS: u32 = 0x21;
    let file = std::fs::OpenOptions::new()
        .read(true)
        .custom_flags(libc::O_NONBLOCK)
        .open(path)
        .ok()?;
    let mut keys = [0; 96];
    // SAFETY: The descriptor is open, and the kernel writes at most the size in the request, which
    // is the size of `keys`. Another device refuses the request.
    let read = unsafe {
        libc::ioctl(
            file.as_raw_fd(),
            evdev_request::<PressedKeys>(SUPPORTED_KEYS),
            keys.as_mut_ptr(),
        )
    };
    let supports = |code| is_down(&keys, code);
    (read > 0
        && supports(KEY_ESC)
        && (supports(KEY_LEFTCTRL) || supports(KEY_RIGHTCTRL))
        && (supports(KEY_LEFTALT) || supports(KEY_RIGHTALT)))
    .then(|| file.into())
}

/// Watches a directory for files that appear or that become readable. `udev` sets the
/// permission of a device after it creates the file.
#[cfg(target_os = "linux")]
fn watch_new_files(directory: &Path) -> Option<OwnedFd> {
    use std::os::unix::ffi::OsStrExt;

    let path = std::ffi::CString::new(directory.as_os_str().as_bytes()).ok()?;
    // SAFETY: The call takes only flags and returns a new descriptor.
    let watch = unsafe { libc::inotify_init1(libc::IN_NONBLOCK | libc::IN_CLOEXEC) };
    if watch < 0 {
        return None;
    }
    // SAFETY: `inotify_init1` returned a descriptor that nothing else owns.
    let watch = unsafe { OwnedFd::from_raw_fd(watch) };
    // SAFETY: The descriptor is open, and the path is a C string.
    let added = unsafe {
        libc::inotify_add_watch(
            watch.as_raw_fd(),
            path.as_ptr(),
            libc::IN_CREATE | libc::IN_ATTRIB | libc::IN_MOVED_TO,
        )
    };
    (added >= 0).then_some(watch)
}

/// Discards the waiting reports of a watch, and returns whether there was one.
#[cfg(target_os = "linux")]
fn has_new_files(watch: &OwnedFd) -> bool {
    // The buffer holds at least one report with the longest file name.
    let mut reports = [0_u8; 4096];
    let mut found = false;
    // SAFETY: The descriptor is open with `IN_NONBLOCK`, and the buffer is writable.
    while unsafe {
        libc::read(
            watch.as_raw_fd(),
            reports.as_mut_ptr().cast(),
            reports.len(),
        )
    } > 0
    {
        found = true;
    }
    found
}

#[cfg(test)]
mod tests {
    use super::*;

    const NO_KEY: PressedKeys = [0; 96];

    fn keys(codes: &[u16]) -> PressedKeys {
        let mut keys = NO_KEY;
        for code in codes {
            keys[usize::from(code / 8)] |= 1 << (code % 8);
        }
        keys
    }

    #[test]
    fn the_shortcut_needs_each_of_its_keys_at_the_same_time() {
        let mut tracker = StopShortcutTracker::default();
        let mut press = |code, value| {
            tracker
                .on_input_event(EV_KEY, code, value, || panic!("no event was lost"))
                .unwrap()
        };
        assert!(!press(KEY_LEFTCTRL, 1));
        assert!(!press(KEY_ESC, 1));
        assert!(!press(KEY_LEFTALT, 1));
        assert!(press(KEY_ESC, 1));
        assert!(!press(KEY_ESC, 0));
        assert!(!press(KEY_LEFTALT, 0));
        assert!(!press(KEY_ESC, 1));
    }

    #[test]
    fn a_lost_release_does_not_disable_the_shortcut() {
        let mut tracker = StopShortcutTracker::default();
        let mut send = |event_type, code, value, now: &[u16]| {
            tracker
                .on_input_event(event_type, code, value, || Ok(keys(now)))
                .unwrap()
        };
        send(EV_KEY, KEY_LEFTSHIFT, 1, &[]);
        // The release of Shift is among the lost events.
        send(EV_SYN, SYN_DROPPED, 0, &[]);
        assert!(!send(EV_KEY, KEY_ESC, 1, &[]));
        assert!(!send(EV_SYN, SYN_REPORT, 0, &[KEY_LEFTCTRL]));
        assert!(!send(EV_KEY, KEY_RIGHTALT, 1, &[]));
        assert!(send(EV_KEY, KEY_ESC, 1, &[]));

        // The press of the shortcut itself can be lost.
        send(EV_SYN, SYN_DROPPED, 0, &[]);
        assert!(send(
            EV_SYN,
            SYN_REPORT,
            0,
            &[KEY_ESC, KEY_LEFTCTRL, KEY_LEFTALT]
        ));
        send(EV_SYN, SYN_DROPPED, 0, &[]);
        let lost = tracker.on_input_event(EV_SYN, SYN_REPORT, 0, || {
            Err(io::ErrorKind::NotConnected.into())
        });
        assert!(lost.is_err(), "a keyboard without a state is lost");
    }

    /// Opens a named pipe, which replaces an input device that a test cannot create.
    #[cfg(target_os = "linux")]
    fn open_pipe(path: &Path) -> Option<OwnedFd> {
        use std::os::unix::fs::{OpenOptionsExt, PermissionsExt};

        let file = std::fs::OpenOptions::new()
            .read(true)
            .write(true)
            .custom_flags(libc::O_NONBLOCK)
            .open(path)
            .ok()?;
        let is_ready = file.metadata().ok()?.permissions().mode() & 0o400 != 0;
        is_ready.then(|| file.into())
    }

    /// Creates the named pipe of a keyboard.
    #[cfg(target_os = "linux")]
    fn connect(path: &Path, mode: libc::mode_t) {
        let name = std::ffi::CString::new(path.to_str().unwrap()).unwrap();
        // SAFETY: The path is a C string.
        assert_eq!(unsafe { libc::mkfifo(name.as_ptr(), mode) }, 0);
    }

    #[cfg(target_os = "linux")]
    fn press(path: &Path, codes: &[u16]) {
        use std::io::Write;

        let mut device = std::fs::OpenOptions::new().write(true).open(path).unwrap();
        for code in codes {
            let mut event = vec![0_u8; 2 * std::mem::size_of::<libc::c_long>()];
            event.extend_from_slice(&EV_KEY.to_ne_bytes());
            event.extend_from_slice(&code.to_ne_bytes());
            event.extend_from_slice(&1_i32.to_ne_bytes());
            device.write_all(&event).unwrap();
        }
    }

    /// A monitor of the pipes in a directory. Shift is down before a keyboard is open.
    #[cfg(target_os = "linux")]
    fn monitor_of(directory: &Path) -> NativeEvdevMonitor {
        let access = KeyboardAccess {
            open: open_pipe,
            read_keys: |_| Ok(keys(&[KEY_LEFTSHIFT])),
        };
        NativeEvdevMonitor::open(directory.into(), access)
    }

    /// With the Shift key of `monitor_of`, this is the stop shortcut `Ctrl+Shift+Escape`.
    #[cfg(target_os = "linux")]
    const CHORD: [u16; 2] = [KEY_LEFTCTRL, KEY_ESC];

    #[cfg(target_os = "linux")]
    #[test]
    fn a_keyboard_thread_presses_the_signal_and_ends_with_its_monitor() {
        use crate::test_limit::run_with_limit;

        run_with_limit(|| {
            let wait_until = |has_happened: &dyn Fn() -> bool| {
                while !has_happened() {
                    std::thread::sleep(std::time::Duration::from_millis(1));
                }
            };
            let directory = tempfile::tempdir().unwrap();
            let stop = StopSignal::new();
            let permit = stop.permit();
            let watch = KeyboardWatch::start(monitor_of(directory.path()), stop).unwrap();
            assert!(!watch.reads_keyboard());
            watch.set_panic_hotkey(PanicHotkey::ControlShift);
            connect(&directory.path().join("event0"), 0o600);
            wait_until(&|| watch.reads_keyboard());
            assert!(!permit.is_stopped());
            // The thread searches for no other keyboard until the new device wakes it.
            let second = directory.path().join("event1");
            connect(&second, 0o600);
            press(&second, &CHORD);
            wait_until(&|| permit.is_stopped());

            let state = Arc::clone(&watch.state);
            drop(watch);
            // Nobody else has the state, so the thread ended.
            assert_eq!(Arc::strong_count(&state), 1);
            assert!(!state.reads_keyboard.load(Ordering::SeqCst));
        });
    }

    /// The read of each device ends at once, and `poll(2)` reports `POLLHUP` for it.
    #[cfg(target_os = "linux")]
    #[test]
    fn a_device_that_fails_again_and_again_takes_no_processor() {
        use std::sync::atomic::AtomicUsize;

        static OPENED: AtomicUsize = AtomicUsize::new(0);

        crate::test_limit::run_with_limit(|| {
            let directory = tempfile::tempdir().unwrap();
            std::fs::write(directory.path().join("event0"), "").unwrap();
            let access = KeyboardAccess {
                open: |_| {
                    OPENED.fetch_add(1, Ordering::SeqCst);
                    // The drop of the writer ends the pipe.
                    let (reader, _) = std::io::pipe().unwrap();
                    Some(reader.into())
                },
                read_keys: |_| Ok(NO_KEY),
            };
            let monitor = NativeEvdevMonitor::open(directory.path().into(), access);
            let started = std::time::Instant::now();
            let watch = KeyboardWatch::start(monitor, StopSignal::new()).unwrap();
            while OPENED.load(Ordering::SeqCst) < 20 {
                std::thread::sleep(std::time::Duration::from_millis(1));
            }
            drop(watch);
            // Each round rests for 5 ms.
            let (opened, time) = (OPENED.load(Ordering::SeqCst), started.elapsed());
            assert!(
                opened as u128 <= time.as_millis() / 5 + 2,
                "{opened} in {time:?}"
            );
        });
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn a_keyboard_that_connects_later_stops_with_the_configured_chord() {
        use std::os::unix::fs::PermissionsExt;

        let parent = tempfile::tempdir().unwrap();
        let directory = parent.path().join("input");
        let mut monitor = monitor_of(&directory);
        assert!(!monitor.is_available());
        monitor.set_panic_hotkey(PanicHotkey::ControlShift);

        // The directory appears with the first device.
        std::fs::create_dir(&directory).unwrap();
        let first = directory.join("event3");
        connect(&first, 0o600);
        connect(&directory.join("mouse0"), 0o600);
        assert!(!monitor.poll_stop_shortcut());
        assert!(monitor.is_available());
        press(&first, &CHORD);
        assert!(monitor.poll_stop_shortcut());

        // `udev` grants the permission after it creates the file.
        let second = directory.join("event4");
        connect(&second, 0o200);
        assert!(!monitor.poll_stop_shortcut());
        assert_eq!(monitor.keyboards.len(), 1);
        std::fs::set_permissions(&second, std::fs::Permissions::from_mode(0o600)).unwrap();
        assert!(!monitor.poll_stop_shortcut());
        assert_eq!(monitor.keyboards.len(), 2);
        press(&second, &CHORD);
        assert!(monitor.poll_stop_shortcut());

        // The directory disappears with its last device, and returns with the next one.
        std::fs::remove_dir_all(&directory).unwrap();
        monitor.keyboards.clear();
        assert!(!monitor.poll_stop_shortcut());
        std::fs::create_dir(&directory).unwrap();
        connect(&first, 0o600);
        // The kernel reports the removal when no process has the old directory open. A process
        // that another test starts copies each descriptor until its program runs.
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(5);
        while !monitor.is_available() {
            assert!(!monitor.poll_stop_shortcut());
            assert!(std::time::Instant::now() < deadline);
        }
    }
}
