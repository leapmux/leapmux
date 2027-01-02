//! X11 extensions for the local capture and the input.

use std::ffi::{c_int, c_void};
use std::os::fd::{AsRawFd, FromRawFd, IntoRawFd, OwnedFd};
use std::ptr::NonNull;

use super::xcb::{system_library, Area, Cookie, Extension, PixelLayout, X11Connection};
use crate::proto::leapmux::v1::{ComputerDisplay, MediaCursorUpdate};

#[repr(C)]
pub(super) struct ShmVersionReply {
    response_type: u8,
    shared_pixmaps: u8,
    sequence: u16,
    length: u32,
    major: u16,
    minor: u16,
}

#[repr(C)]
pub(super) struct ShmImageReply {
    response_type: u8,
    depth: u8,
    sequence: u16,
    length: u32,
    visual: u32,
    size: u32,
}

system_library!(
    /// The attach request transfers a descriptor, which only this library can send.
    XcbShm, "libxcb-shm.so.0", {
        xcb_shm_query_version(*mut c_void) -> Cookie;
        xcb_shm_attach_fd_checked(*mut c_void, u32, c_int, u8) -> Cookie;
        xcb_shm_detach_checked(*mut c_void, u32) -> Cookie;
        xcb_shm_get_image(
            *mut c_void, u32, i16, i16, u16, u16, u32, u8, u32, u32,
        ) -> Cookie;
    }
);

/// Joins the 32-bit fields of a request.
fn words(fields: &[u32]) -> Vec<u8> {
    fields
        .iter()
        .flat_map(|field| field.to_ne_bytes())
        .collect()
}

/// Agrees on the version of an extension. The server refuses each other request before.
fn negotiate(connection: &X11Connection, extension: Extension, version: [u32; 2]) -> bool {
    const QUERY_VERSION: u8 = 0;
    // SAFETY: The reply is only checked for its presence.
    unsafe { connection.request_reply::<[u8; 32]>(extension, QUERY_VERSION, &words(&version)) }
        .is_some()
}

/// Synthetic input through the XTEST extension.
#[derive(Clone, Copy)]
pub(super) struct X11Input {
    extension: Extension,
}

impl X11Input {
    const KEY: [u8; 2] = [3, 2];
    const BUTTON: [u8; 2] = [5, 4];
    const MOTION: u8 = 6;

    pub(super) fn open(connection: &X11Connection) -> Option<Self> {
        let extension = connection.extension("XTEST")?;
        Some(Self { extension })
    }

    const FAKE_INPUT: u8 = 2;

    fn event(event_type: u8, detail: u8, (x, y): (i16, i16)) -> Vec<u8> {
        let mut body = vec![event_type, detail, 0, 0];
        // The time, the screen that has the pointer, and two unused fields.
        body.extend_from_slice(&words(&[0; 4]));
        body.extend_from_slice(&x.to_ne_bytes());
        body.extend_from_slice(&y.to_ne_bytes());
        body.extend_from_slice(&[0; 8]);
        body
    }

    pub(super) fn move_pointer(self, connection: &X11Connection, x: i32, y: i32) -> bool {
        const ABSOLUTE: u8 = 0;
        let position =
            [x, y].map(|value| value.clamp(i32::from(i16::MIN), i32::from(i16::MAX)) as i16);
        let motion = Self::event(Self::MOTION, ABSOLUTE, position.into());
        connection.request(self.extension, Self::FAKE_INPUT, &motion)
    }

    /// Presses or releases a button at the present position of the pointer.
    pub(super) fn button(self, connection: &X11Connection, button: u8, down: bool) -> bool {
        let event = Self::event(Self::BUTTON[usize::from(down)], button, (0, 0));
        connection.request(self.extension, Self::FAKE_INPUT, &event)
    }

    /// Presses and releases keys, each one by its code, in this order.
    pub(super) fn keys(self, connection: &X11Connection, keys: &[(u8, bool)]) -> bool {
        let events = keys
            .iter()
            .map(|&(code, down)| Self::event(Self::KEY[usize::from(down)], code, (0, 0)));
        connection.requests(self.extension, Self::FAKE_INPUT, events)
    }
}

/// The state of the keyboard that changes the characters of the keys until somebody ends it.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) struct KeyboardLocks {
    pub(super) caps_lock: bool,
    /// The number of the selected layout.
    pub(super) layout: u8,
}

#[repr(C)]
pub(super) struct KeyboardStateReply {
    response_type: u8,
    device: u8,
    sequence: u16,
    length: u32,
    modifiers: [u8; 3],
    locked_modifiers: u8,
    layout: u8,
    locked_layout: u8,
}

/// Changes the locks of the keyboard through the XKEYBOARD extension.
pub(super) struct X11KeyboardLocks {
    extension: Extension,
}

impl X11KeyboardLocks {
    /// The keyboard that the applications see, with each device that belongs to it.
    const CORE_KEYBOARD: u16 = 0x100;
    const CAPS_LOCK: u8 = 1 << 1;

    /// Ends the locks, and returns them when there were any.
    pub(super) fn clear(&self, connection: &X11Connection) -> Option<KeyboardLocks> {
        const GET_STATE: u8 = 4;
        const NONE: KeyboardLocks = KeyboardLocks {
            caps_lock: false,
            layout: 0,
        };
        let [low, high] = Self::CORE_KEYBOARD.to_ne_bytes();
        // SAFETY: `KeyboardStateReply` has the first fields of this reply.
        let state = unsafe {
            connection.request_reply::<KeyboardStateReply>(
                self.extension,
                GET_STATE,
                &[low, high, 0, 0],
            )
        }?;
        let locks = KeyboardLocks {
            caps_lock: state.locked_modifiers & Self::CAPS_LOCK != 0,
            layout: state.locked_layout,
        };
        (locks != NONE && self.set(connection, NONE)).then_some(locks)
    }

    pub(super) fn open(connection: &X11Connection) -> Option<Self> {
        const USE_EXTENSION: u8 = 0;
        const VERSION: [u16; 2] = [1, 0];
        let extension = connection.extension("XKEYBOARD")?;
        let version = VERSION.map(u16::to_ne_bytes).concat();
        // SAFETY: The reply is only checked for its presence.
        unsafe { connection.request_reply::<[u8; 32]>(extension, USE_EXTENSION, &version) }
            .map(|_| Self { extension })
    }

    pub(super) fn set(&self, connection: &X11Connection, locks: KeyboardLocks) -> bool {
        const LATCH_LOCK_STATE: u8 = 5;
        const SETS_LAYOUT: u8 = 1;
        let [low, high] = Self::CORE_KEYBOARD.to_ne_bytes();
        let caps_lock = if locks.caps_lock { Self::CAPS_LOCK } else { 0 };
        // The last six bytes belong to the latches, which stay.
        let body = [
            low,
            high,
            Self::CAPS_LOCK,
            caps_lock,
            SETS_LAYOUT,
            locks.layout,
            0,
            0,
            0,
            0,
            0,
            0,
        ];
        connection.request(self.extension, LATCH_LOCK_STATE, &body)
    }
}

/// Reports each change of the pixels of the screen.
pub(super) struct X11Damage {
    extension: Extension,
    id: u32,
}

impl X11Damage {
    pub(super) fn subscribe(connection: &X11Connection) -> Option<Self> {
        const CREATE: u8 = 1;
        const REPORT_NON_EMPTY: u8 = 3;
        let extension = connection.extension("DAMAGE")?;
        if !negotiate(connection, extension, [1, 1]) {
            return None;
        }
        // SAFETY: The connection is valid.
        let id = unsafe { (connection.xcb.xcb_generate_id)(connection.raw()) };
        let level = u32::from_ne_bytes([REPORT_NON_EMPTY, 0, 0, 0]);
        connection
            .request(extension, CREATE, &words(&[id, connection.root(), level]))
            .then_some(Self { extension, id })
    }

    /// Reports whether a pixel changed since the last call.
    pub(super) fn take(&self, connection: &X11Connection) -> bool {
        const SUBTRACT: u8 = 3;
        let mut changed = false;
        // Nothing else reads the events of this connection.
        while let Some(event) = connection.poll_event() {
            changed |= event.kind() == self.extension.first_event;
        }
        if changed {
            connection.request(self.extension, SUBTRACT, &words(&[self.id, 0, 0]));
        }
        changed
    }
}

/// A monitor of the screen.
#[derive(Clone, Debug, PartialEq, Eq)]
pub(super) struct Monitor {
    name: String,
    is_primary: bool,
    area: Area,
}

impl Monitor {
    pub(super) fn display(&self) -> ComputerDisplay {
        let Area {
            x,
            y,
            width,
            height,
        } = self.area;
        ComputerDisplay {
            display_id: format!("x11-{}", self.name),
            name: self.name.clone(),
            origin_x: x.into(),
            origin_y: y.into(),
            logical_width: width.into(),
            logical_height: height.into(),
            physical_width: width.into(),
            physical_height: height.into(),
            scale_factor: 1.0,
            primary: self.is_primary,
            ..Default::default()
        }
    }
}

/// Reads the monitors through the RANDR extension.
pub(super) struct X11Monitors {
    extension: Extension,
}

/// The fixed part of a list of monitors. The monitors follow it, each one with its outputs.
#[repr(C)]
struct MonitorsReply {
    response_type: u8,
    pad: u8,
    sequence: u16,
    length: u32,
    timestamp: u32,
    monitors: u32,
    outputs: u32,
    rest: [u8; 12],
}

impl X11Monitors {
    /// Returns `None` for a server without RANDR 1.5, which has no monitors.
    pub(super) fn open(connection: &X11Connection) -> Option<Self> {
        let extension = connection.extension("RANDR")?;
        negotiate(connection, extension, [1, 5]).then_some(Self { extension })
    }

    pub(super) fn read(&self, connection: &X11Connection) -> Option<Vec<Monitor>> {
        const GET_MONITORS: u8 = 42;
        const ONLY_ACTIVE: u32 = u32::from_ne_bytes([1, 0, 0, 0]);
        let body = words(&[connection.root(), ONLY_ACTIVE]);
        // SAFETY: `MonitorsReply` has the layout of this reply.
        let reply = unsafe {
            connection.request_reply::<MonitorsReply>(self.extension, GET_MONITORS, &body)
        }?;
        // SAFETY: The length of a reply counts the units of 4 bytes after the fixed part.
        let values = unsafe { reply.trailing::<u32>(reply.length as usize) };
        let monitors = parse_monitors(values, reply.monitors as usize)?;
        // The names share one round trip.
        let names: Vec<_> = monitors
            .iter()
            .map(|(name, ..)| connection.atom_name(*name))
            .collect();
        monitors
            .into_iter()
            .zip(names)
            .map(|((_, is_primary, area), name)| {
                Some(Monitor {
                    name: name.wait()?.name(),
                    is_primary,
                    area,
                })
            })
            .collect()
    }
}

/// Reads the atom of the name, the primary flag and the area of each monitor. Returns `None`
/// for a list that ends too early.
fn parse_monitors(mut values: &[u32], count: usize) -> Option<Vec<(u32, bool, Area)>> {
    /// The number of the values before the outputs of a monitor.
    const FIXED: usize = 6;
    let mut monitors = Vec::new();
    for _ in 0..count {
        let [name, flags, position, size, ..] = *values.get(..FIXED)? else {
            return None;
        };
        let [primary, _automatic, outputs @ ..] = flags.to_ne_bytes();
        let halves = |value: u32| {
            let [a, b, c, d] = value.to_ne_bytes();
            ([a, b], [c, d])
        };
        let (x, y) = halves(position);
        let (width, height) = halves(size);
        monitors.push((
            name,
            primary != 0,
            Area {
                x: i16::from_ne_bytes(x),
                y: i16::from_ne_bytes(y),
                width: u16::from_ne_bytes(width),
                height: u16::from_ne_bytes(height),
            },
        ));
        values = values.get(FIXED + usize::from(u16::from_ne_bytes(outputs))..)?;
    }
    Some(monitors)
}

struct SharedImageMemory {
    mapping: NonNull<u8>,
    len: usize,
}

impl SharedImageMemory {
    fn allocate(len: usize) -> Option<(Self, OwnedFd)> {
        // SAFETY: The kernel copies the fixed C string and returns a new descriptor.
        let fd = unsafe { libc::memfd_create(c"leapmux-x11-capture".as_ptr(), libc::MFD_CLOEXEC) };
        if fd < 0 {
            return None;
        }
        // SAFETY: memfd_create returned a unique descriptor and it remains open for mmap.
        let fd = unsafe { OwnedFd::from_raw_fd(fd) };
        // SAFETY: The new memfd is private and has no mappings or external owners yet.
        if unsafe { libc::ftruncate(fd.as_raw_fd(), len as libc::off_t) } != 0 {
            return None;
        }
        // SAFETY: The memfd contains exactly len bytes. The server writes through its own mapping.
        let address = unsafe {
            libc::mmap(
                std::ptr::null_mut(),
                len,
                libc::PROT_READ,
                libc::MAP_SHARED,
                fd.as_raw_fd(),
                0,
            )
        };
        if address == libc::MAP_FAILED {
            return None;
        }
        let mapping = NonNull::new(address.cast()).expect("mmap returned a non-null address");
        Some((Self { mapping, len }, fd))
    }
}

impl Drop for SharedImageMemory {
    fn drop(&mut self) {
        // SAFETY: This is the unique owner of the original mmap range.
        unsafe { libc::munmap(self.mapping.as_ptr().cast(), self.len) };
    }
}

/// A local X server writes a packed image into a private shared-memory descriptor, which has
/// room for the complete screen.
///
/// The server forgets the segment with the connection.
pub(super) struct X11SharedCapture {
    shm: &'static XcbShm,
    segment: u32,
    memory: SharedImageMemory,
    layout: PixelLayout,
}

impl X11SharedCapture {
    pub(super) fn open(connection: &X11Connection, width: i32, height: i32) -> Option<Self> {
        let width = u16::try_from(width).ok().filter(|n| *n > 0)?;
        let height = u16::try_from(height).ok().filter(|n| *n > 0)?;
        let len = usize::from(width)
            .checked_mul(usize::from(height))?
            .checked_mul(4)?;
        connection.extension("MIT-SHM")?;
        let layout = connection.pixel_layout()?;
        let shm = XcbShm::get().ok()?;
        // SAFETY: The connection is valid, and each reply pointer is null or complete.
        unsafe {
            let request = (shm.xcb_shm_query_version)(connection.raw());
            let version = connection.receive::<ShmVersionReply>(request)?;
            if (version.major, version.minor) < (1, 2) {
                return None;
            }
            let (memory, fd) = SharedImageMemory::allocate(len)?;
            let segment = (connection.xcb.xcb_generate_id)(connection.raw());
            // The attach request takes ownership of the descriptor.
            connection
                .succeeds((shm.xcb_shm_attach_fd_checked)(
                    connection.raw(),
                    segment,
                    fd.into_raw_fd(),
                    0,
                ))
                .then_some(Self {
                    shm,
                    segment,
                    memory,
                    layout,
                })
        }
    }

    pub(super) fn capture(
        &mut self,
        connection: &X11Connection,
        area: Area,
    ) -> Option<(Vec<u8>, u32, u32)> {
        const Z_PIXMAP: u8 = 2;
        // SAFETY: The segment is attached to this connection. The synchronous reply completes
        // the server write before the mapping is read. The server refuses an area outside the
        // screen, and the mapping has room for the complete screen.
        unsafe {
            let request = (self.shm.xcb_shm_get_image)(
                connection.raw(),
                connection.root(),
                area.x,
                area.y,
                area.width,
                area.height,
                u32::MAX,
                Z_PIXMAP,
                self.segment,
                0,
            );
            let image = connection.receive::<ShmImageReply>(request)?;
            let size = image.size as usize;
            if image.depth != self.layout.depth || size != area.bytes() || size > self.memory.len {
                return None;
            }
            let pixels = std::slice::from_raw_parts(self.memory.mapping.as_ptr(), size);
            Some((
                self.layout.to_rgba(pixels),
                u32::from(area.width),
                u32::from(area.height),
            ))
        }
    }

    pub(super) fn detach(self, connection: &X11Connection) {
        // SAFETY: `open` attached the segment on this connection.
        let cookie = unsafe { (self.shm.xcb_shm_detach_checked)(connection.raw(), self.segment) };
        connection.succeeds(cookie);
    }
}

/// The fixed part of a cursor image. Its pixels follow, as packed ARGB values.
#[repr(C)]
struct CursorImageReply {
    header: [u8; 8],
    x: i16,
    y: i16,
    width: u16,
    height: u16,
    hotspot_x: u16,
    hotspot_y: u16,
    serial: u32,
    pad: [u8; 8],
}

pub(super) struct X11CursorCapture {
    extension: Extension,
    last_position: Option<(i16, i16, u32)>,
}

impl X11CursorCapture {
    pub(super) fn open(connection: &X11Connection) -> Option<Self> {
        let extension = connection.extension("XFIXES")?;
        negotiate(connection, extension, [4, 0]).then_some(Self {
            extension,
            last_position: None,
        })
    }

    /// Makes the next call of `take_update` return the present cursor.
    pub(super) fn forget_position(&mut self) {
        self.last_position = None;
    }

    pub(super) fn take_update(&mut self, connection: &X11Connection) -> Option<MediaCursorUpdate> {
        const GET_CURSOR_IMAGE: u8 = 4;
        // SAFETY: `CursorImageReply` has the layout of this reply.
        let image = unsafe {
            connection.request_reply::<CursorImageReply>(self.extension, GET_CURSOR_IMAGE, &[])
        }?;
        let position = (image.x, image.y, image.serial);
        if self.last_position == Some(position) {
            return None;
        }
        self.last_position = Some(position);
        let count = usize::from(image.width) * usize::from(image.height);
        let rgba: Vec<u8> = if count > 512 * 512 {
            Vec::new()
        } else {
            // SAFETY: One value for each pixel follows the fixed part.
            unsafe { image.trailing::<u32>(count) }
                .iter()
                .flat_map(|&pixel| xfixes_pixel_rgba(pixel))
                .collect()
        };
        Some(MediaCursorUpdate {
            visible: rgba.as_chunks::<4>().0.iter().any(|pixel| pixel[3] != 0),
            x: f64::from(image.x),
            y: f64::from(image.y),
            hotspot_x: i32::from(image.hotspot_x),
            hotspot_y: i32::from(image.hotspot_y),
            width: i32::from(image.width),
            height: i32::from(image.height),
            rgba,
            ..Default::default()
        })
    }
}

fn xfixes_pixel_rgba(pixel: u32) -> [u8; 4] {
    let [alpha, red, green, blue] = pixel.to_be_bytes();
    if alpha == 0 {
        return [0; 4];
    }
    let unpremultiply = |channel: u8| {
        ((u32::from(channel) * 255 + u32::from(alpha) / 2) / u32::from(alpha)).min(255) as u8
    };
    [
        unpremultiply(red),
        unpremultiply(green),
        unpremultiply(blue),
        alpha,
    ]
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_list_of_monitors_has_a_different_number_of_outputs_for_each_one() {
        let pair = |a: u16, b: u16| {
            let ([a, b], [c, d]) = (a.to_ne_bytes(), b.to_ne_bytes());
            u32::from_ne_bytes([a, b, c, d])
        };
        let flags = |primary: u8, outputs: u16| {
            let [low, high] = outputs.to_ne_bytes();
            u32::from_ne_bytes([primary, 0, low, high])
        };
        let list = [
            // The first monitor lies to the left of the origin and has two outputs.
            &[
                70,
                flags(0, 2),
                pair(-1920_i16 as u16, 0),
                pair(1920, 1080),
                0,
                0,
                5,
                6,
            ][..],
            &[71, flags(1, 1), pair(0, 40), pair(2560, 1440), 0, 0, 7],
        ]
        .concat();
        let area = |x, y, width, height| Area {
            x,
            y,
            width,
            height,
        };
        assert_eq!(
            parse_monitors(&list, 2).unwrap(),
            [
                (70, false, area(-1920, 0, 1920, 1080)),
                (71, true, area(0, 40, 2560, 1440))
            ]
        );
        assert_eq!(parse_monitors(&[], 0), Some(Vec::new()));
        assert_eq!(parse_monitors(&list[..14], 2), None);
        let display = Monitor {
            name: "DP-1".into(),
            is_primary: true,
            area: area(0, 40, 2560, 1440),
        }
        .display();
        assert_eq!(
            (display.display_id.as_str(), display.origin_y),
            ("x11-DP-1", 40)
        );
        assert!(display.primary && display.physical_width == 2560);
    }

    #[test]
    fn xfixes_cursor_pixels_are_unpremultiplied_rgba() {
        assert_eq!(xfixes_pixel_rgba(0), [0, 0, 0, 0]);
        assert_eq!(xfixes_pixel_rgba(0xff_12_34_56), [0x12, 0x34, 0x56, 255]);
        assert_eq!(xfixes_pixel_rgba(0x80_40_20_00), [128, 64, 0, 128]);
    }
}
