//! The connection to an X server that the capture, the input, the window list and the
//! indicator share.
//!
//! It uses XCB and not Xlib. Xlib ends the process on each protocol error and when the server
//! ends, and its error handlers do not prevent this: after the loss of the server, the next
//! request of Xlib writes to a null pointer. XCB returns each failure to its caller.
//!
//! The libraries load at run time, because a host without X11 can still use Sway.

use std::ffi::{c_char, c_int, c_uint, c_void, CString};
use std::marker::PhantomData;
use std::ops::Deref;
use std::ptr::NonNull;
use std::time::{Duration, Instant};

use super::time_limit::call_within;
use super::x11_keyboard::{Key, KeyboardLayout};
use crate::proto::leapmux::v1::ComputerDisplay;

/// Time limit of an answer from an X server. Any program can hold a server with a grab, and a
/// stopped server never answers. The companion must still watch the other desktops then.
const SERVER_LIMIT: Duration = Duration::from_secs(2);

/// Declares the functions of a system library. The library stays loaded until the process ends.
macro_rules! system_library {
    ($(#[$meta:meta])* $name:ident, $file:literal, {
        $($function:ident($($argument:ty),* $(,)?) $(-> $result:ty)?;)*
    }) => {
        $(#[$meta])*
        pub(super) struct $name {
            $(pub(super) $function: unsafe extern "C" fn($($argument),*) $(-> $result)?,)*
            _library: libloading::Library,
        }

        impl $name {
            /// Returns the functions, or an error that identifies the missing library.
            pub(super) fn get() -> Result<&'static Self, String> {
                static FUNCTIONS: std::sync::OnceLock<Option<$name>> =
                    std::sync::OnceLock::new();
                FUNCTIONS
                    .get_or_init(|| {
                        // SAFETY: The file is a system library whose initialization has no
                        // precondition, and each signature is the one in its public header.
                        unsafe {
                            let library = libloading::Library::new($file).ok()?;
                            Some(Self {
                                $($function: *library
                                    .get(concat!(stringify!($function), "\0").as_bytes())
                                    .ok()?,)*
                                _library: library,
                            })
                        }
                    })
                    .as_ref()
                    .ok_or_else(|| concat!($file, " is missing or too old").into())
            }
        }
    };
}
pub(super) use system_library;

type RawConnection = *mut c_void;
type RawError = *mut *mut c_void;

system_library!(Xcb, "libxcb.so.1", {
    xcb_connect_to_display_with_auth_info(
        *const c_char, *mut AuthInfo, *mut c_int,
    ) -> RawConnection;
    xcb_disconnect(RawConnection);
    xcb_connection_has_error(RawConnection) -> c_int;
    xcb_get_setup(RawConnection) -> *const Setup;
    xcb_setup_pixmap_formats(*const Setup) -> *const PixmapFormat;
    xcb_setup_roots_iterator(*const Setup) -> ScreenIterator;
    xcb_screen_next(*mut ScreenIterator);
    xcb_screen_allowed_depths_iterator(*const Screen) -> DepthIterator;
    xcb_depth_next(*mut DepthIterator);
    xcb_depth_visuals_iterator(*const c_void) -> VisualIterator;
    xcb_visualtype_next(*mut VisualIterator);
    xcb_flush(RawConnection) -> c_int;
    xcb_get_file_descriptor(RawConnection) -> c_int;
    xcb_poll_for_reply(RawConnection, c_uint, *mut *mut c_void, RawError) -> c_int;
    xcb_generate_id(RawConnection) -> u32;
    xcb_send_request(RawConnection, c_int, *mut libc::iovec, *const ProtocolRequest) -> c_uint;
    xcb_request_check(RawConnection, Cookie) -> *mut c_void;
    xcb_discard_reply(RawConnection, c_uint);
    xcb_poll_for_event(RawConnection) -> *mut Event;
    xcb_query_extension(RawConnection, u16, *const c_char) -> Cookie;
    xcb_intern_atom(RawConnection, u8, u16, *const c_char) -> Cookie;
    xcb_get_atom_name(RawConnection, u32) -> Cookie;
    xcb_query_tree(RawConnection, u32) -> Cookie;
    xcb_get_window_attributes(RawConnection, u32) -> Cookie;
    xcb_get_geometry(RawConnection, u32) -> Cookie;
    xcb_translate_coordinates(RawConnection, u32, u32, i16, i16) -> Cookie;
    xcb_get_property(RawConnection, u8, u32, u32, u32, u32, u32) -> Cookie;
    xcb_change_property(
        RawConnection, u8, u32, u32, u32, u8, u32, *const c_void,
    ) -> Cookie;
    xcb_get_input_focus(RawConnection) -> Cookie;
    xcb_query_pointer(RawConnection, u32) -> Cookie;
    xcb_get_keyboard_mapping(RawConnection, u8, u8) -> Cookie;
    xcb_change_keyboard_mapping_checked(RawConnection, u8, u8, u8, *const u32) -> Cookie;
    xcb_change_window_attributes(RawConnection, u32, u32, *const u32) -> Cookie;
    xcb_send_event(RawConnection, u8, u32, u32, *const ClientMessage) -> Cookie;
    xcb_get_image(RawConnection, u8, u32, i16, i16, u16, u16, u32) -> Cookie;
    xcb_create_window(
        RawConnection, u8, u32, u32, i16, i16, u16, u16, u16, u16, u32, u32, *const u32,
    ) -> Cookie;
    xcb_map_window(RawConnection, u32) -> Cookie;
    xcb_unmap_window(RawConnection, u32) -> Cookie;
    xcb_configure_window(RawConnection, u32, u16, *const u32) -> Cookie;
    xcb_create_colormap(RawConnection, u8, u32, u32, u32) -> Cookie;
    xcb_get_selection_owner(RawConnection, u32) -> Cookie;
    xcb_create_gc(RawConnection, u32, u32, u32, *const u32) -> Cookie;
    xcb_change_gc(RawConnection, u32, u32, *const u32) -> Cookie;
    xcb_put_image(RawConnection,u8,u32,u32,u16,u16,i16,i16,u8,u8,u32,*const u8) -> Cookie;
    xcb_poly_fill_rectangle(RawConnection, u32, u32, u32, *const Area) -> Cookie;
});

#[repr(C)]
#[derive(Clone, Copy)]
pub(super) struct Cookie {
    sequence: c_uint,
}

#[repr(C)]
pub(super) struct AuthInfo {
    name_length: c_int,
    name: *const c_char,
    data_length: c_int,
    data: *const c_char,
}

/// The fixed part of the connection setup.
#[repr(C)]
pub(super) struct Setup {
    status: u8,
    pad: u8,
    protocol_version: [u16; 2],
    length: u16,
    release_number: u32,
    resource_id_base: u32,
    resource_id_mask: u32,
    motion_buffer_size: u32,
    vendor_length: u16,
    maximum_request_length: u16,
    roots_length: u8,
    pixmap_formats_length: u8,
    image_byte_order: u8,
    bitmap_format: [u8; 3],
    min_keycode: u8,
    max_keycode: u8,
}

#[repr(C)]
pub(super) struct PixmapFormat {
    depth: u8,
    bits_per_pixel: u8,
    scanline_pad: u8,
    pad: [u8; 5],
}

/// The iterators of XCB, which each have a pointer to the present value.
#[repr(C)]
pub(super) struct ListIterator<T> {
    value: *const T,
    remaining: c_int,
    index: c_int,
}

type ScreenIterator = ListIterator<Screen>;
type DepthIterator = ListIterator<c_void>;
type VisualIterator = ListIterator<Visual>;

#[repr(C)]
pub(super) struct Screen {
    root: u32,
    default_colormap: u32,
    pixels: [u32; 2],
    input_masks: u32,
    sizes: [u16; 4],
    installed_maps: [u16; 2],
    root_visual: u32,
    backing_stores: u8,
    save_unders: u8,
    root_depth: u8,
    allowed_depths_length: u8,
}

/// The way in which a screen stores the colors of a pixel.
#[repr(C)]
pub(super) struct Visual {
    id: u32,
    class: u8,
    bits_per_value: u8,
    colormap_entries: u16,
    masks: [u32; 3],
    pad: [u8; 4],
}

#[repr(C)]
pub(super) struct ProtocolRequest {
    count: usize,
    extension: *mut c_void,
    opcode: u8,
    is_void: u8,
}

/// An event with the layout that a key, a button and a motion event share.
#[repr(C)]
pub(super) struct Event {
    kind: u8,
    pub(super) detail: u8,
    sequence: u16,
    time: u32,
    windows: [u32; 3],
    pub(super) root_x: i16,
    pub(super) root_y: i16,
    window_position: [i16; 2],
    /// The modifiers and the buttons that were down before the event.
    pub(super) state: u16,
    rest: [u8; 2],
}

/// An event that one client sends to another one.
#[repr(C)]
pub(super) struct ClientMessage {
    response_type: u8,
    format: u8,
    sequence: u16,
    window: u32,
    /// An atom that tells the meaning of the values.
    pub(super) kind: u32,
    pub(super) values: [u32; 5],
}

const CLIENT_MESSAGE: u8 = 33;

impl Event {
    /// Returns the message of another client, with values of 32 bits.
    pub(super) fn message(&self) -> Option<&ClientMessage> {
        (self.kind() == CLIENT_MESSAGE && self.detail == 32).then(|| {
            // SAFETY: Each event has 32 bytes, and the type and the format show that this one is a
            // message of this layout. Both types have the same alignment.
            unsafe { &*std::ptr::from_ref(self).cast() }
        })
    }

    /// The window that receives an input event.
    #[cfg(test)]
    pub(super) fn window(&self) -> u32 {
        self.windows[1]
    }

    /// The type of the event, also for one that another client sent.
    pub(super) fn kind(&self) -> u8 {
        self.kind & 0x7f
    }
}

#[repr(C)]
pub(super) struct ExtensionReply {
    header: [u8; 8],
    present: u8,
    major_opcode: u8,
    first_event: u8,
    first_error: u8,
}

#[repr(C)]
pub(super) struct AtomReply {
    header: [u8; 8],
    atom: u32,
}

#[repr(C)]
pub(super) struct AtomNameReply {
    header: [u8; 8],
    name_length: u16,
    pad: [u8; 22],
}

#[repr(C)]
pub(super) struct TreeReply {
    header: [u8; 8],
    root: u32,
    parent: u32,
    children_length: u16,
    pad: [u8; 14],
}

#[repr(C)]
pub(super) struct AttributesReply {
    header: [u8; 8],
    visual: u32,
    pub(super) class: u16,
    gravity: [u8; 2],
    backing: [u32; 2],
    save_under: u8,
    map_is_installed: u8,
    pub(super) map_state: u8,
    pub(super) override_redirect: u8,
}

#[repr(C)]
pub(super) struct GeometryReply {
    header: [u8; 8],
    root: u32,
    pub(super) x: i16,
    pub(super) y: i16,
    pub(super) width: u16,
    pub(super) height: u16,
    pub(super) border_width: u16,
}

#[repr(C)]
pub(super) struct TranslateReply {
    header: [u8; 8],
    child: u32,
    pub(super) x: i16,
    pub(super) y: i16,
}

#[repr(C)]
pub(super) struct PropertyReply {
    response_type: u8,
    format: u8,
    sequence: u16,
    length: u32,
    kind: u32,
    bytes_after: u32,
    value_length: u32,
    pad: [u8; 12],
}

#[repr(C)]
pub(super) struct FocusReply {
    header: [u8; 8],
    pub(super) focus: u32,
}

#[repr(C)]
pub(super) struct PointerReply {
    header: [u8; 8],
    root: u32,
    /// The child of the root window that holds the pointer, or 0.
    pub(super) child: u32,
}

#[repr(C)]
pub(super) struct KeyboardReply {
    response_type: u8,
    symbols_per_code: u8,
    sequence: u16,
    length: u32,
    pad: [u8; 24],
}

#[repr(C)]
pub(super) struct ImageReply {
    response_type: u8,
    pub(super) depth: u8,
    sequence: u16,
    length: u32,
    visual: u32,
    pad: [u8; 20],
}

/// Owns a reply, an event or an error that XCB allocated.
pub(super) struct XcbAllocation<T>(NonNull<T>);

impl<T> XcbAllocation<T> {
    pub(super) fn new(pointer: *mut T) -> Option<Self> {
        NonNull::new(pointer).map(Self)
    }

    /// Reads the `count` values of type `V` that follow the fixed part of a reply.
    ///
    /// # Safety
    /// The server must have sent at least `count` values after the fixed part.
    pub(super) unsafe fn trailing<V>(&self, count: usize) -> &[V] {
        // SAFETY: The caller knows the length. XCB aligns a reply for each type of the protocol.
        unsafe { std::slice::from_raw_parts(self.0.as_ptr().add(1).cast(), count) }
    }
}

impl<T> Deref for XcbAllocation<T> {
    type Target = T;

    fn deref(&self) -> &T {
        // SAFETY: XCB returned a complete value of this type, and `self` owns it.
        unsafe { self.0.as_ref() }
    }
}

impl<T> Drop for XcbAllocation<T> {
    fn drop(&mut self) {
        // SAFETY: XCB allocates with `malloc` and transfers the ownership to its caller.
        unsafe { libc::free(self.0.as_ptr().cast()) };
    }
}

impl XcbAllocation<TreeReply> {
    pub(super) fn parent(&self) -> u32 {
        self.parent
    }

    /// The child windows, from the lowest to the topmost one.
    pub(super) fn children(&self) -> &[u32] {
        // SAFETY: `children_length` window IDs follow the reply.
        unsafe { self.trailing(usize::from(self.children_length)) }
    }
}

impl XcbAllocation<AtomNameReply> {
    pub(super) fn name(&self) -> String {
        // SAFETY: `name_length` bytes follow the reply.
        let name = unsafe { self.trailing(usize::from(self.name_length)) };
        String::from_utf8_lossy(name).into_owned()
    }
}

impl XcbAllocation<PropertyReply> {
    pub(super) fn exists(&self) -> bool {
        self.kind != 0
    }

    /// The bytes of a property of 8-bit values, such as a text.
    pub(super) fn bytes(&self) -> &[u8] {
        let count = if self.format == 8 {
            self.value_length
        } else {
            0
        };
        // SAFETY: `value_length` values with a size of `format` bits follow the reply.
        unsafe { self.trailing(count as usize) }
    }

    /// The values of a property of 32-bit values, such as window IDs.
    pub(super) fn values(&self) -> &[u32] {
        let count = if self.format == 32 {
            self.value_length
        } else {
            0
        };
        // SAFETY: As for `bytes`.
        unsafe { self.trailing(count as usize) }
    }
}

impl XcbAllocation<ImageReply> {
    pub(super) fn pixels(&self) -> &[u8] {
        // SAFETY: The length of a reply counts the units of 4 bytes after the fixed part.
        unsafe { self.trailing(self.length as usize * 4) }
    }
}

impl XcbAllocation<KeyboardReply> {
    fn symbols(&self) -> &[u32] {
        // SAFETY: As for the pixels of an image.
        unsafe { self.trailing(self.length as usize) }
    }
}

/// A request whose reply has not been read. Send all requests that do not depend on each
/// other before the first `wait`, because they then share one round trip.
pub(super) struct Pending<'a, T> {
    connection: &'a X11Connection,
    cookie: Option<Cookie>,
    reply: PhantomData<T>,
}

impl<T> Pending<'_, T> {
    /// Returns the reply, or `None` when the server refused the request, such as for a window
    /// that is closed.
    pub(super) fn wait(mut self) -> Option<XcbAllocation<T>> {
        let cookie = self.cookie.take()?;
        // SAFETY: The cookie belongs to a request on this connection whose reply is a `T`, and
        // nothing read it before.
        unsafe { self.connection.receive(cookie) }
    }
}

impl<T> Drop for Pending<'_, T> {
    fn drop(&mut self) {
        if let Some(cookie) = self.cookie {
            // Without this call, XCB keeps the reply until the connection closes.
            // SAFETY: The cookie belongs to a request on this connection, and nothing read its
            // reply.
            unsafe {
                (self.connection.xcb.xcb_discard_reply)(self.connection.raw, cookie.sequence);
            }
        }
    }
}

impl Pending<'_, AtomReply> {
    /// Returns the atom, or 0, which no property has.
    pub(super) fn value(self) -> u32 {
        self.wait().map_or(0, |reply| reply.atom)
    }
}

/// A part of the screen or of a window, in pixels.
#[repr(C)]
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) struct Area {
    pub(super) x: i16,
    pub(super) y: i16,
    pub(super) width: u16,
    pub(super) height: u16,
}

impl Area {
    /// Returns `None` for a display without pixels.
    pub(super) fn of_display(display: &ComputerDisplay) -> Option<Self> {
        let area = Self {
            x: display.origin_x.try_into().ok()?,
            y: display.origin_y.try_into().ok()?,
            width: display.physical_width.try_into().ok()?,
            height: display.physical_height.try_into().ok()?,
        };
        (area.width > 0 && area.height > 0).then_some(area)
    }

    /// The size of its pixels, with 32 bits for each one.
    pub(super) fn bytes(self) -> usize {
        usize::from(self.width) * usize::from(self.height) * 4
    }
}

/// The layout of the pixels of a screen, with 32 bits in little-endian order for each one.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) struct PixelLayout {
    pub(super) depth: u8,
    /// The bits of the red, green and blue channel.
    pub(super) masks: [u32; 3],
}

impl PixelLayout {
    const BGRX: [u32; 3] = [0x00ff_0000, 0x0000_ff00, 0x0000_00ff];

    pub(super) fn to_rgba(self, pixels: &[u8]) -> Vec<u8> {
        let mut rgba = Vec::with_capacity(pixels.len());
        let pixels = pixels.as_chunks::<4>().0;
        if self.masks == Self::BGRX {
            for &[blue, green, red, _] in pixels {
                rgba.extend_from_slice(&[red, green, blue, 255]);
            }
            return rgba;
        }
        // A channel of a 30-bit screen has 10 bits.
        let channels = self.masks.map(|mask| {
            let shift = mask.trailing_zeros().min(31);
            (mask, shift, u64::from(mask >> shift).max(1))
        });
        for pixel in pixels {
            let pixel = u32::from_le_bytes(*pixel);
            rgba.extend(channels.map(|(mask, shift, highest)| {
                let value = u64::from((pixel & mask) >> shift);
                ((value * 255 + highest / 2) / highest) as u8
            }));
            rgba.push(255);
        }
        rgba
    }
}

/// An extension of the server, for a request that `X11Connection::send` builds.
#[derive(Clone, Copy, Debug)]
pub(super) struct Extension {
    major_opcode: u8,
    pub(super) first_event: u8,
}

/// The key that a private X server requires from its clients.
#[derive(Clone, PartialEq, Eq)]
pub(super) struct X11Cookie(pub(super) [u8; 16]);

/// The only authorization protocol that each X server supports.
pub(super) const COOKIE_PROTOCOL: &str = "MIT-MAGIC-COOKIE-1";

/// An open connection to an X server.
///
/// After the loss of the server, each request fails, and `is_lost` returns true.
pub(super) struct X11Connection {
    pub(super) xcb: &'static Xcb,
    raw: RawConnection,
    /// Points into the setup, which the connection owns.
    screen: *const Screen,
    screen_index: c_int,
    root: u32,
}

// SAFETY: XCB locks the connection in each call, and nothing changes the setup.
unsafe impl Send for X11Connection {}
impl X11Connection {
    /// Connects to the server `display`. Without a cookie, XCB uses the authority file of the
    /// user.
    pub(super) fn open(display: &str, cookie: Option<&X11Cookie>) -> Result<Self, String> {
        let (name, cookie) = (display.to_owned(), cookie.cloned());
        call_within(SERVER_LIMIT, move || Self::connect(&name, cookie.as_ref()))
            .map_err(|_| format!("The X11 display {display} does not answer"))?
    }

    /// As `open`, without a time limit, which XCB does not offer.
    fn connect(display: &str, cookie: Option<&X11Cookie>) -> Result<Self, String> {
        let xcb = Xcb::get()?;
        let name = CString::new(display).map_err(|_| "The X11 display name is invalid")?;
        let mut auth = cookie.map(|X11Cookie(key)| AuthInfo {
            name_length: COOKIE_PROTOCOL.len() as c_int,
            name: COOKIE_PROTOCOL.as_ptr().cast(),
            data_length: key.len() as c_int,
            data: key.as_ptr().cast(),
        });
        let mut screen = 0;
        // SAFETY: The name is a C string, and the authorization is null or complete. The
        // result is never null. `Drop` closes it, also after an error.
        let mut connection = unsafe {
            Self {
                xcb,
                raw: (xcb.xcb_connect_to_display_with_auth_info)(
                    name.as_ptr(),
                    auth.as_mut()
                        .map_or(std::ptr::null_mut(), std::ptr::from_mut),
                    &raw mut screen,
                ),
                screen: std::ptr::null(),
                screen_index: screen,
                root: 0,
            }
        };
        let refused = || format!("The X11 display {display} refuses the connection");
        if connection.is_lost() {
            return Err(refused());
        }
        // SAFETY: The connection is open, so its setup is complete. The iterator points at a
        // screen as long as `remaining` is positive.
        connection.root = unsafe {
            let mut screens = (xcb.xcb_setup_roots_iterator)((xcb.xcb_get_setup)(connection.raw));
            while screen > 0 && screens.remaining > 1 {
                (xcb.xcb_screen_next)(&raw mut screens);
                screen -= 1;
            }
            if screens.remaining < 1 {
                return Err(refused());
            }
            connection.screen = screens.value;
            (*screens.value).root
        };
        Ok(connection)
    }

    /// The connection for a call of an XCB library.
    pub(super) fn raw(&self) -> RawConnection {
        self.raw
    }

    pub(super) fn root(&self) -> u32 {
        self.root
    }

    /// Reports whether the server ended or closed the connection. A request must have failed
    /// before.
    pub(super) fn is_lost(&self) -> bool {
        // SAFETY: The connection is valid until `self` closes it, also after an error.
        unsafe { (self.xcb.xcb_connection_has_error)(self.raw) != 0 }
    }

    /// Waits for the reply of a request. Returns `None` when the server refused the request.
    ///
    /// The connection ends when the server does not answer within `SERVER_LIMIT`. Only the
    /// session of this desktop ends then.
    ///
    /// # Safety
    /// The cookie belongs to a request on this connection whose reply starts with the fields of
    /// `T`, and nothing read its reply before.
    pub(super) unsafe fn receive<T>(&self, cookie: Cookie) -> Option<XcbAllocation<T>> {
        let deadline = Instant::now() + SERVER_LIMIT;
        self.flush();
        loop {
            let (mut reply, mut error) = (std::ptr::null_mut(), std::ptr::null_mut());
            // SAFETY: The connection is valid until `self` closes it, also after an error. The
            // caller guarantees the rest.
            let is_complete = unsafe {
                (self.xcb.xcb_poll_for_reply)(
                    self.raw,
                    cookie.sequence,
                    &raw mut reply,
                    &raw mut error,
                ) != 0
            };
            drop(XcbAllocation::new(error));
            if is_complete || self.is_lost() {
                return XcbAllocation::new(reply.cast());
            }
            // SAFETY: The connection is valid.
            let socket = unsafe { (self.xcb.xcb_get_file_descriptor)(self.raw) };
            let rest = deadline.saturating_duration_since(Instant::now());
            if rest.is_zero() {
                // The next read of XCB finds the end of the connection.
                // SAFETY: The descriptor belongs to the connection, which keeps it open.
                unsafe { libc::shutdown(socket, libc::SHUT_RDWR) };
                continue;
            }
            let mut socket = libc::pollfd {
                fd: socket,
                events: libc::POLLIN,
                revents: 0,
            };
            // The result needs no check, because the loop asks XCB again.
            // SAFETY: As above, and `socket` is one writable structure.
            unsafe { libc::poll(&raw mut socket, 1, rest.as_millis().max(1) as c_int) };
        }
    }

    pub(super) fn flush(&self) {
        // SAFETY: As for `is_lost`.
        unsafe { (self.xcb.xcb_flush)(self.raw) };
    }

    fn setup(&self) -> &Setup {
        // SAFETY: `open` returned an open connection, which owns its setup.
        unsafe { &*(self.xcb.xcb_get_setup)(self.raw) }
    }

    /// The bits of a window ID that a client selects. The other bits identify the client.
    pub(super) fn resource_id_mask(&self) -> u32 {
        self.setup().resource_id_mask
    }

    /// The lowest key code of the keyboard, and the number of its codes.
    fn key_codes(&self) -> (u8, u8) {
        let setup = self.setup();
        (
            setup.min_keycode,
            (setup.max_keycode - setup.min_keycode).saturating_add(1),
        )
    }

    /// Returns the layout of the pixels of the screen, or `None` for one without 32 bits for
    /// each pixel.
    pub(super) fn pixel_layout(&self) -> Option<PixelLayout> {
        const LSB_FIRST: u8 = 0;
        let setup = self.setup();
        // SAFETY: `open` found the screen, and the connection owns its setup. Each iterator
        // points at a value as long as `remaining` is positive.
        unsafe {
            let screen = &*self.screen;
            let formats = std::slice::from_raw_parts(
                (self.xcb.xcb_setup_pixmap_formats)(setup),
                usize::from(setup.pixmap_formats_length),
            );
            let is_packed = setup.image_byte_order == LSB_FIRST
                && formats.iter().any(|format| {
                    (format.depth, format.bits_per_pixel, format.scanline_pad)
                        == (screen.root_depth, 32, 32)
                });
            if !is_packed {
                return None;
            }
            let mut depths = (self.xcb.xcb_screen_allowed_depths_iterator)(screen);
            while depths.remaining > 0 {
                let mut visuals = (self.xcb.xcb_depth_visuals_iterator)(depths.value);
                while visuals.remaining > 0 {
                    let visual = &*visuals.value;
                    if visual.id == screen.root_visual {
                        return Some(PixelLayout {
                            depth: screen.root_depth,
                            masks: visual.masks,
                        });
                    }
                    (self.xcb.xcb_visualtype_next)(&raw mut visuals);
                }
                (self.xcb.xcb_depth_next)(&raw mut depths);
            }
        }
        None
    }

    /// An ARGB visual only works when a compositor owns the selection for this screen.
    pub(super) fn composited_visual(&self) -> Option<u32> {
        const TRUE_COLOR: u8 = 4;
        #[repr(C)]
        struct SelectionOwner {
            header: [u8; 8],
            owner: u32,
        }
        let atom = self
            .atom(&format!("_NET_WM_CM_S{}", self.screen_index))
            .value();
        // SAFETY: The connection is valid. The reply starts with the eight-byte header and
        // the window ID. The setup owns the depths and visuals until the connection closes.
        unsafe {
            let cookie = (self.xcb.xcb_get_selection_owner)(self.raw, atom);
            if self.receive::<SelectionOwner>(cookie)?.owner == 0 {
                return None;
            }
            let mut depths = (self.xcb.xcb_screen_allowed_depths_iterator)(self.screen);
            while depths.remaining > 0 {
                // The depth is the first byte of xcb_depth_t.
                if *depths.value.cast::<u8>() == 32 {
                    let mut visuals = (self.xcb.xcb_depth_visuals_iterator)(depths.value);
                    while visuals.remaining > 0 {
                        let visual = &*visuals.value;
                        if visual.class == TRUE_COLOR && visual.masks == PixelLayout::BGRX {
                            return Some(visual.id);
                        }
                        (self.xcb.xcb_visualtype_next)(&raw mut visuals);
                    }
                }
                (self.xcb.xcb_depth_next)(&raw mut depths);
            }
        }
        None
    }

    /// Returns an extension of the server, or `None` when the server lacks it.
    pub(super) fn extension(&self, name: &str) -> Option<Extension> {
        // SAFETY: The connection is valid, and XCB copies the name.
        let cookie = unsafe {
            (self.xcb.xcb_query_extension)(self.raw, name.len() as u16, name.as_ptr().cast())
        };
        let reply = self.pending::<ExtensionReply>(cookie).wait()?;
        (reply.present != 0).then_some(Extension {
            major_opcode: reply.major_opcode,
            first_event: reply.first_event,
        })
    }

    /// Sends a request of an extension. `body` follows the 4 bytes of the header, and its size
    /// must be a multiple of 4.
    fn send(&self, extension: Extension, minor_opcode: u8, body: &[u8], is_void: bool) -> Cookie {
        const CHECKED: c_int = 1;
        debug_assert!(body.len().is_multiple_of(4));
        let mut message = vec![0, minor_opcode, 0, 0];
        message.extend_from_slice(body);
        // XCB uses the two entries before the message for itself.
        let mut parts = [libc::iovec {
            iov_base: std::ptr::null_mut(),
            iov_len: 0,
        }; 3];
        parts[2] = libc::iovec {
            iov_base: message.as_mut_ptr().cast(),
            iov_len: message.len(),
        };
        // XCB writes the major opcode and the length into the header.
        let request = ProtocolRequest {
            count: 1,
            extension: std::ptr::null_mut(),
            opcode: extension.major_opcode,
            is_void: u8::from(is_void),
        };
        // SAFETY: The message and the request are valid during the call, and XCB copies them.
        let sequence = unsafe {
            (self.xcb.xcb_send_request)(
                self.raw,
                if is_void { CHECKED } else { 0 },
                parts.as_mut_ptr().add(2),
                &raw const request,
            )
        };
        Cookie { sequence }
    }

    /// Sends a request without a reply, and returns whether the server accepted it.
    pub(super) fn request(&self, extension: Extension, minor_opcode: u8, body: &[u8]) -> bool {
        self.succeeds(self.send(extension, minor_opcode, body, true))
    }

    /// As `request`, for many requests in one round trip.
    pub(super) fn requests(
        &self,
        extension: Extension,
        minor_opcode: u8,
        bodies: impl Iterator<Item = Vec<u8>>,
    ) -> bool {
        let cookies = bodies.map(|body| self.send(extension, minor_opcode, &body, true));
        self.all_succeed(cookies.collect())
    }

    /// Sends a request with a reply of the type `T`.
    ///
    /// # Safety
    /// The reply of the request must start with the fields of `T`.
    pub(super) unsafe fn request_reply<T>(
        &self,
        extension: Extension,
        minor_opcode: u8,
        body: &[u8],
    ) -> Option<XcbAllocation<T>> {
        let cookie = self.send(extension, minor_opcode, body, false);
        // SAFETY: The caller knows the type of the reply.
        unsafe { self.receive(cookie) }
    }

    /// As `request_reply`, without the wait.
    ///
    /// # Safety
    /// The reply of the request must start with the fields of `T`.
    pub(super) unsafe fn pending_reply<T>(
        &self,
        extension: Extension,
        minor_opcode: u8,
        body: &[u8],
    ) -> Pending<'_, T> {
        self.pending(self.send(extension, minor_opcode, body, false))
    }

    /// Waits for the result of a checked request without a reply.
    pub(super) fn succeeds(&self, cookie: Cookie) -> bool {
        self.all_succeed(vec![cookie])
    }

    /// Waits for the results of checked requests without a reply.
    fn all_succeed(&self, cookies: Vec<Cookie>) -> bool {
        // `xcb_request_check` waits without a limit. The reply of a later request shows that the
        // server handled these, so the checks have nothing to wait for.
        if self.input_focus().wait().is_none() {
            return false;
        }
        let errors = cookies.into_iter().filter_map(|cookie| {
            // SAFETY: The cookie belongs to a checked request of this connection.
            XcbAllocation::new(unsafe { (self.xcb.xcb_request_check)(self.raw, cookie) })
        });
        // Each result needs its check, because XCB keeps an error that nobody reads.
        errors.count() == 0 && !self.is_lost()
    }

    /// Returns the next event that arrived, without a wait.
    pub(super) fn poll_event(&self) -> Option<XcbAllocation<Event>> {
        // SAFETY: The connection is valid. Each event has at least 32 bytes.
        XcbAllocation::new(unsafe { (self.xcb.xcb_poll_for_event)(self.raw) })
    }

    fn pending<T>(&self, cookie: Cookie) -> Pending<'_, T> {
        Pending {
            connection: self,
            cookie: Some(cookie),
            reply: PhantomData,
        }
    }

    pub(super) fn atom(&self, name: &str) -> Pending<'_, AtomReply> {
        // SAFETY: The connection is valid, and XCB copies the name.
        let cookie = unsafe {
            (self.xcb.xcb_intern_atom)(self.raw, 0, name.len() as u16, name.as_ptr().cast())
        };
        self.pending(cookie)
    }

    pub(super) fn query_tree(&self, window: u32) -> Pending<'_, TreeReply> {
        // SAFETY: The connection is valid. The server checks the window.
        let cookie = unsafe { (self.xcb.xcb_query_tree)(self.raw, window) };
        self.pending(cookie)
    }

    pub(super) fn attributes(&self, window: u32) -> Pending<'_, AttributesReply> {
        // SAFETY: As for `query_tree`.
        let cookie = unsafe { (self.xcb.xcb_get_window_attributes)(self.raw, window) };
        self.pending(cookie)
    }

    pub(super) fn geometry(&self, window: u32) -> Pending<'_, GeometryReply> {
        // SAFETY: As for `query_tree`.
        let cookie = unsafe { (self.xcb.xcb_get_geometry)(self.raw, window) };
        self.pending(cookie)
    }

    /// Requests the position of the content of `window` on the screen.
    pub(super) fn screen_position(&self, window: u32) -> Pending<'_, TranslateReply> {
        // SAFETY: As for `query_tree`.
        let cookie =
            unsafe { (self.xcb.xcb_translate_coordinates)(self.raw, window, self.root, 0, 0) };
        self.pending(cookie)
    }

    /// Creates a window that never appears. The server removes it at the end of the connection, also
    /// after a crash.
    pub(super) fn create_hidden_window(&self) -> u32 {
        const INPUT_ONLY: u16 = 2;
        // SAFETY: The connection is valid, and an empty mask needs no value.
        unsafe {
            let window = (self.xcb.xcb_generate_id)(self.raw);
            (self.xcb.xcb_create_window)(
                self.raw,
                0,
                window,
                self.root,
                0,
                0,
                1,
                1,
                0,
                INPUT_ONLY,
                0,
                0,
                std::ptr::null(),
            );
            window
        }
    }

    /// Requests at most `max_values` units of 4 bytes of a property.
    pub(super) fn property(
        &self,
        window: u32,
        property: u32,
        max_values: u32,
    ) -> Pending<'_, PropertyReply> {
        const ANY_TYPE: u32 = 0;
        // SAFETY: As for `query_tree`.
        let cookie = unsafe {
            (self.xcb.xcb_get_property)(self.raw, 0, window, property, ANY_TYPE, 0, max_values)
        };
        self.pending(cookie)
    }

    /// Finds the window that gets the keys. Without a window manager, many applications never take
    /// the input focus, and the server then gives the keys to the window below the pointer.
    pub(super) fn key_receiver(&self) -> Option<u32> {
        /// The focus that follows the pointer.
        const POINTER_ROOT: u32 = 1;
        let focus = self.input_focus().wait()?.focus;
        let window = if focus == POINTER_ROOT || focus == self.root {
            self.pointer().wait()?.child
        } else {
            focus
        };
        (window != 0).then_some(window)
    }

    pub(super) fn input_focus(&self) -> Pending<'_, FocusReply> {
        // SAFETY: The connection is valid.
        let cookie = unsafe { (self.xcb.xcb_get_input_focus)(self.raw) };
        self.pending(cookie)
    }

    pub(super) fn pointer(&self) -> Pending<'_, PointerReply> {
        // SAFETY: The connection is valid.
        let cookie = unsafe { (self.xcb.xcb_query_pointer)(self.raw, self.root) };
        self.pending(cookie)
    }

    /// Requests the name of an atom.
    pub(super) fn atom_name(&self, atom: u32) -> Pending<'_, AtomNameReply> {
        // SAFETY: The connection is valid. The server checks the atom.
        let cookie = unsafe { (self.xcb.xcb_get_atom_name)(self.raw, atom) };
        self.pending(cookie)
    }

    /// Requests a picture of a part of the screen.
    pub(super) fn image(&self, area: Area) -> Pending<'_, ImageReply> {
        const Z_PIXMAP: u8 = 2;
        let Area {
            x,
            y,
            width,
            height,
        } = area;
        // SAFETY: The connection is valid. The server checks the area.
        let cookie = unsafe {
            (self.xcb.xcb_get_image)(self.raw, Z_PIXMAP, self.root, x, y, width, height, u32::MAX)
        };
        self.pending(cookie)
    }

    /// Finds the key that gives a symbol without a modifier or with Shift.
    pub(super) fn key(&self, symbol: u32) -> Option<Key> {
        // The layout can change at any time, so each search reads it again.
        self.keyboard_layout()?.find(symbol)
    }

    pub(super) fn keyboard_layout(&self) -> Option<KeyboardLayout> {
        let (first, count) = self.key_codes();
        // SAFETY: The connection is valid, and the range is the one that the server gave.
        let cookie = unsafe { (self.xcb.xcb_get_keyboard_mapping)(self.raw, first, count) };
        let mapping = self.pending::<KeyboardReply>(cookie).wait()?;
        Some(KeyboardLayout {
            first,
            columns: mapping.symbols_per_code.into(),
            symbols: mapping.symbols().to_vec(),
        })
    }

    /// Gives keys the symbols without a modifier and with Shift, and no other one. Returns whether
    /// the server accepted them.
    pub(super) fn set_symbols(&self, keys: &[(u8, [u32; 2])]) -> bool {
        let cookies = keys.iter().map(|(code, symbols)| {
            // SAFETY: The connection is valid, and XCB copies the two symbols of the one key.
            unsafe {
                (self.xcb.xcb_change_keyboard_mapping_checked)(
                    self.raw,
                    1,
                    *code,
                    symbols.len() as u8,
                    symbols.as_ptr(),
                )
            }
        });
        self.all_succeed(cookies.collect())
    }

    /// Writes numbers into a property of a window, in place of the present ones.
    pub(super) fn set_numbers(&self, window: u32, property: u32, numbers: &[u32]) {
        const REPLACE: u8 = 0;
        const CARDINAL: u32 = 6;
        // SAFETY: The connection is valid, and XCB copies the `numbers.len()` numbers of 32 bits.
        unsafe {
            (self.xcb.xcb_change_property)(
                self.raw,
                REPLACE,
                window,
                property,
                CARDINAL,
                32,
                numbers.len() as u32,
                numbers.as_ptr().cast(),
            );
        }
    }

    /// Asks the server to report the events of a window in `mask` to this connection.
    pub(super) fn select_events(&self, window: u32, mask: u32) {
        const EVENT_MASK: u32 = 1 << 11;
        // SAFETY: The connection is valid, and XCB copies the one value.
        unsafe {
            (self.xcb.xcb_change_window_attributes)(self.raw, window, EVENT_MASK, &raw const mask);
        }
    }

    /// Sends a message to the client that owns a window. `kind` is an atom.
    pub(super) fn send_message(&self, window: u32, kind: u32, values: [u32; 5]) {
        const TO_THE_OWNER: u32 = 0;
        let message = ClientMessage {
            response_type: CLIENT_MESSAGE,
            format: 32,
            sequence: 0,
            window,
            kind,
            values,
        };
        // SAFETY: The connection is valid, and XCB copies the 32 bytes of the message.
        unsafe {
            (self.xcb.xcb_send_event)(self.raw, 0, window, TO_THE_OWNER, &raw const message);
        }
        self.flush();
    }

    /// The present size of the screen, which can differ from its size at the start.
    pub(super) fn screen_size(&self) -> Option<(i32, i32)> {
        let root = self.geometry(self.root).wait()?;
        Some((i32::from(root.width), i32::from(root.height)))
    }
}

impl Drop for X11Connection {
    fn drop(&mut self) {
        // SAFETY: This is the only owner of the connection, and nothing uses it later.
        unsafe { (self.xcb.xcb_disconnect)(self.raw) };
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_masks_of_the_screen_select_the_channels() {
        let convert =
            |masks, pixel: u32| PixelLayout { depth: 0, masks }.to_rgba(&pixel.to_le_bytes());
        assert_eq!(
            convert(PixelLayout::BGRX, 0x0012_3456),
            [0x12, 0x34, 0x56, 255]
        );
        assert_eq!(
            convert([0xff, 0xff00, 0x00ff_0000], 0x0012_3456),
            [0x56, 0x34, 0x12, 255]
        );
        let deep = [0x3ff0_0000, 0x000f_fc00, 0x0000_03ff];
        assert_eq!(convert(deep, 0x3ff0_0000), [255, 0, 0, 255]);
        assert_eq!(convert(deep, 0x000f_fc00), [0, 255, 0, 255]);
        assert_eq!(
            convert(deep, 512 << 20 | 512 << 10 | 512),
            [128, 128, 128, 255]
        );
        assert_eq!(
            convert([0, 0, 0], 7),
            [0, 0, 0, 255],
            "a screen without colors"
        );
    }
}
