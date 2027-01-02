//! Tests of the backend on private X11 and Sway desktops. A host without the required
//! programs skips them.

use std::ffi::{c_uint, c_void, CString};
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicUsize, Ordering::SeqCst};
use std::sync::Arc;
use std::time::{Duration, Instant};

use super::desktop_window::{application_at, applications, DesktopWindow};
use super::isolated::{IsolatedDesktopInstance, VirtualCompositorKind};
use super::test_bus::{FakeLogin, TestBus};
use super::test_requirements::{openh264_library, program};
use super::tests::{xvfb_backend_for_test, XvfbBackendFixture};
use super::xcb::{system_library, Area, Event, X11Connection, X11Cookie, XcbAllocation};
use super::{
    hud, session, tracked_input, DesktopPort, KeyPhase, LinuxBackend, LinuxSession, Modifier,
    TrackedInput, WindowChange,
};
use crate::backend::{BackendError, BackendEvent, PlatformBackend};
use crate::inspect::samples::{self as replies, query};
use crate::platform::action::samples::{self, chord, key};
use crate::platform::action::Button;
use crate::proto::leapmux::computer_ipc::v1::{
    ExecuteActionRequest, ExecuteActionResponse, InspectRequest, MediaFeedbackPush,
    StartRecordingEncoderRequest, StartSessionRequest, StopRecordingEncoderRequest,
    UpdateOverlayRequest, UpdateStreamConfigRequest,
};
use crate::proto::leapmux::v1::{
    inspect_computer_response::Result as InspectResult, media_packet::Packet, ComputerAction,
    ComputerActionEffectStatus, ComputerBlockedReason, ComputerRect, ComputerSessionMode,
    MediaCodec, MediaFeedback, MediaStreamConfig, RpcErrorReason,
};
use crate::runner::samples::{polled_each, without_polls, Served as _};
use crate::session::{CapturePermit, InputPermit, SessionCore};
use crate::stop::StopSignal;
use crate::test_limit::run_with_limit;

pub(super) const TAB: &str = "isolated";
const RED: [u8; 4] = [255, 0, 0, 255];
const BLUE: [u8; 4] = [0, 0, 255, 255];

system_library!(ClientLibrary, "libxcb.so.1", {
    xcb_reparent_window(*mut c_void, u32, u32, i16, i16) -> c_uint;
    xcb_change_window_attributes(*mut c_void, u32, u32, *const u32) -> c_uint;
    xcb_set_input_focus(*mut c_void, u8, u32, u32) -> c_uint;
    xcb_change_keyboard_mapping(*mut c_void, u8, u8, u8, *const u32) -> c_uint;
    xcb_query_keymap(*mut c_void) -> c_uint;
    xcb_query_keymap_reply(*mut c_void, c_uint, *mut *mut c_void) -> *mut KeymapReply;
    xcb_grab_server(*mut c_void) -> c_uint;
    xcb_grab_keyboard(*mut c_void, u8, u32, u32, u8, u8) -> c_uint;
    xcb_grab_pointer(*mut c_void, u8, u32, u16, u8, u8, u32, u32, u32) -> c_uint;
    xcb_kill_client(*mut c_void, u32) -> c_uint;
});

#[repr(C)]
pub(super) struct KeymapReply {
    header: [u8; 8],
    keys: [u8; 32],
}

/// An X11 application of a test.
pub(super) struct Client {
    pub(super) connection: X11Connection,
    library: &'static ClientLibrary,
}

/// The input event that a window received: its type, and its position on the screen.
type InputEvent = (u8, i16, i16);

const KEY_PRESS: u8 = 2;
const BUTTON_PRESS: u8 = 4;
const BUTTON_RELEASE: u8 = 5;
const MOTION: u8 = 6;

impl Client {
    fn connect(display: &str, cookie: Option<&X11Cookie>) -> Self {
        Self {
            connection: X11Connection::open(display, cookie).unwrap(),
            library: ClientLibrary::get().unwrap(),
        }
    }

    fn root(&self) -> u32 {
        self.connection.root()
    }

    fn window(&self, area: (i16, i16, u16, u16), color: [u8; 4], is_popup: bool) -> u32 {
        let [red, green, blue, _] = color.map(u32::from);
        self.window_with_pixel(area, red << 16 | green << 8 | blue, is_popup)
    }

    fn window_with_pixel(&self, area: (i16, i16, u16, u16), pixel: u32, is_popup: bool) -> u32 {
        const BACK_PIXEL_AND_OVERRIDE_REDIRECT: u32 = 1 << 1 | 1 << 9;
        let attributes = [pixel, u32::from(is_popup)];
        let (x, y, width, height) = area;
        let raw = self.connection.raw();
        // SAFETY: The connection is valid, and XCB copies the attributes.
        unsafe {
            let window = (self.connection.xcb.xcb_generate_id)(raw);
            (self.connection.xcb.xcb_create_window)(
                raw,
                0,
                window,
                self.root(),
                x,
                y,
                width,
                height,
                0,
                1,
                0,
                BACK_PIXEL_AND_OVERRIDE_REDIRECT,
                attributes.as_ptr(),
            );
            window
        }
    }

    fn set_property(
        &self,
        window: u32,
        name: &str,
        format: u8,
        count: usize,
        value: *const c_void,
    ) {
        const STRING: u32 = 31;
        const CARDINAL: u32 = 6;
        let property = self.connection.atom(name).value();
        // SAFETY: The connection is valid, and `value` holds `count` values of this format.
        unsafe {
            (self.connection.xcb.xcb_change_property)(
                self.connection.raw(),
                0,
                window,
                property,
                if format == 32 { CARDINAL } else { STRING },
                format,
                count as u32,
                value,
            );
        }
    }

    pub(super) fn set_text(&self, window: u32, name: &str, text: &str) {
        self.set_property(window, name, 8, text.len(), text.as_ptr().cast());
    }

    fn set_values(&self, window: u32, name: &str, values: &[u32]) {
        self.set_property(window, name, 32, values.len(), values.as_ptr().cast());
    }

    fn set_class(&self, window: u32, instance: &str, class: &str) {
        self.set_text(window, "WM_CLASS", &format!("{instance}\0{class}\0"));
    }

    fn map(&self, window: u32) {
        // SAFETY: The connection is valid.
        unsafe { (self.connection.xcb.xcb_map_window)(self.connection.raw(), window) };
        self.sync();
    }

    fn unmap(&self, window: u32) {
        // SAFETY: The connection is valid.
        unsafe { (self.connection.xcb.xcb_unmap_window)(self.connection.raw(), window) };
        self.sync();
    }

    fn configure(&self, window: u32, mask: u16, values: &[u32]) {
        // SAFETY: The connection is valid. The callers give a value for each bit of the mask, and
        // XCB copies them.
        unsafe {
            (self.connection.xcb.xcb_configure_window)(
                self.connection.raw(),
                window,
                mask,
                values.as_ptr(),
            );
        }
        self.sync();
    }

    /// Limits the shape (kind 0) or the input region (kind 2) of a window to one area.
    fn set_region(&self, window: u32, kind: u8, area: [i16; 4]) {
        const RECTANGLES: u8 = 1;
        const SET: u8 = 0;
        let shape = self.connection.extension("SHAPE").unwrap();
        let mut body = vec![SET, kind, 0, 0];
        body.extend_from_slice(&window.to_ne_bytes());
        // The offset is (0, 0).
        for field in [0, 0].into_iter().chain(area) {
            body.extend_from_slice(&i16::to_ne_bytes(field));
        }
        assert!(self.connection.request(shape, RECTANGLES, &body));
    }

    /// Finds the topmost child of the root window with this instance in `WM_CLASS`.
    pub(super) fn find(&self, instance: &str) -> Option<u32> {
        let class = self.connection.atom("WM_CLASS").value();
        let tree = self.connection.query_tree(self.root()).wait()?;
        tree.children().iter().rev().copied().find(|&window| {
            let value = self.connection.property(window, class, 100).wait();
            value.is_some_and(|value| value.bytes().starts_with(instance.as_bytes()))
        })
    }

    pub(super) fn focus(&self, window: u32) {
        // SAFETY: The connection is valid, and the window is mapped.
        unsafe { (self.library.xcb_set_input_focus)(self.connection.raw(), 0, window, 0) };
        self.sync();
    }

    /// Takes the keyboard and the pointer for a window, as a screen locker does.
    fn grab_input(&self, window: u32) {
        const ASYNCHRONOUS: u8 = 1;
        const BUTTON_PRESSES_AND_RELEASES: u16 = 1 << 2 | 1 << 3;
        let raw = self.connection.raw();
        // SAFETY: The connection is valid, and the window is visible. Nothing reads the replies.
        unsafe {
            (self.library.xcb_grab_keyboard)(raw, 0, window, 0, ASYNCHRONOUS, ASYNCHRONOUS);
            (self.library.xcb_grab_pointer)(
                raw,
                0,
                window,
                BUTTON_PRESSES_AND_RELEASES,
                ASYNCHRONOUS,
                ASYNCHRONOUS,
                0,
                0,
                0,
            );
        }
        self.sync();
    }

    /// Waits until the server handled each request.
    pub(super) fn sync(&self) {
        let _ = self.connection.input_focus().wait();
    }

    /// Opens a window of an application with a color.
    pub(super) fn open(
        &self,
        area: (i16, i16, u16, u16),
        color: [u8; 4],
        class: (&str, &str),
    ) -> u32 {
        let window = self.window(area, color, false);
        self.set_class(window, class.0, class.1);
        self.map(window);
        window
    }

    fn listen(&self, window: u32) {
        const EVENT_MASK: u32 = 1 << 11;
        const KEYS_BUTTONS_AND_MOTION: [u32; 1] = [1 | 1 << 2 | 1 << 3 | 1 << 6];
        // SAFETY: The connection is valid, and XCB copies the value.
        unsafe {
            (self.library.xcb_change_window_attributes)(
                self.connection.raw(),
                window,
                EVENT_MASK,
                KEYS_BUTTONS_AND_MOTION.as_ptr(),
            );
        }
        self.sync();
    }

    /// Collects what `read` returns for the received input events, after `count` results or a
    /// time limit.
    fn collect<T>(&self, count: usize, read: impl Fn(&Event) -> Option<T>) -> Vec<T> {
        let deadline = Instant::now() + Duration::from_secs(2);
        let mut results = Vec::new();
        while results.len() < count && Instant::now() < deadline {
            while let Some(event) = self.connection.poll_event() {
                results.extend(read(&event));
            }
            std::thread::sleep(Duration::from_millis(5));
        }
        results
    }

    /// Returns the received input events, after `count` of them arrived or a time limit.
    fn events(&self, count: usize) -> Vec<InputEvent> {
        self.collect(count, |event| {
            (KEY_PRESS..=MOTION)
                .contains(&event.kind())
                .then(|| (event.kind(), event.root_x, event.root_y))
        })
    }

    /// Returns the received input events, when `last` is one of them.
    fn events_until(&self, last: InputEvent) -> Vec<InputEvent> {
        let deadline = Instant::now() + Duration::from_secs(5);
        let mut events = Vec::new();
        while !events.contains(&last) {
            assert!(Instant::now() < deadline, "{last:?} is not in {events:?}");
            events.extend(self.events(1));
        }
        events
    }

    /// Returns the code of each pressed key and the modifiers that were down before it.
    fn key_presses(&self, count: usize) -> Vec<(u8, u16)> {
        self.collect(count, |event| {
            (event.kind() == KEY_PRESS).then_some((event.detail, event.state))
        })
    }

    /// Returns the number of each pressed button.
    fn button_presses(&self, count: usize) -> Vec<u8> {
        self.collect(count, |event| {
            (event.kind() == BUTTON_PRESS).then_some(event.detail)
        })
    }

    pub(super) fn code(&self, key: &str) -> u8 {
        let symbol = super::keys::symbol(key).unwrap();
        self.connection.key(symbol).unwrap().code
    }

    /// Gives the key `code` another symbol, as a new keyboard layout does.
    fn set_symbol(&self, code: u8, symbol: u32) {
        // SAFETY: The connection is valid, and XCB copies the one symbol of the one key.
        unsafe {
            (self.library.xcb_change_keyboard_mapping)(
                self.connection.raw(),
                1,
                code,
                1,
                &raw const symbol,
            );
        }
        self.sync();
    }

    /// The number of the keys that are down on the server.
    pub(super) fn keys_down(&self) -> u32 {
        // SAFETY: The connection is valid, and the reply belongs to this request.
        let reply = XcbAllocation::new(unsafe {
            let request = (self.library.xcb_query_keymap)(self.connection.raw());
            (self.library.xcb_query_keymap_reply)(
                self.connection.raw(),
                request,
                std::ptr::null_mut(),
            )
        });
        reply
            .unwrap()
            .keys
            .iter()
            .map(|keys| keys.count_ones())
            .sum()
    }
}

/// A backend with a private X server, and an application on it.
pub(super) fn x11_fixture(
    config: Option<MediaStreamConfig>,
) -> Option<(XvfbBackendFixture, Client)> {
    let fixture = xvfb_backend_for_test(config)?;
    let session = &fixture.0.sessions[TAB];
    let cookie = session
        .isolated
        .as_ref()
        .unwrap()
        .x11_server()
        .unwrap()
        .cookie;
    let client = Client::connect(&session.active_display_id, Some(&cookie));
    Some((fixture, client))
}

pub(super) fn session(backend: &mut LinuxBackend) -> &mut LinuxSession {
    backend.sessions.get_mut(TAB).unwrap()
}

fn windows(backend: &LinuxBackend) -> Vec<DesktopWindow> {
    backend.sessions[TAB].windows().unwrap()
}

fn jpeg_viewer() -> MediaStreamConfig {
    MediaStreamConfig {
        max_width: 640,
        max_height: 480,
        max_fps: 60,
        supported_codecs: vec![MediaCodec::Jpeg as i32],
        ..Default::default()
    }
}

fn inspect(backend: &mut LinuxBackend, kind: &str) -> Result<InspectResult, BackendError> {
    let session_generation = backend.sessions[TAB].core.generation();
    backend
        .inspected(InspectRequest {
            tab_id: TAB.into(),
            session_generation,
            req: Some(replies::request(query(kind, "", false))),
        })
        .map(replies::result)
}

fn window_titles(backend: &mut LinuxBackend) -> Vec<String> {
    match inspect(backend, "windows") {
        Ok(InspectResult::Windows(list)) => list.windows.into_iter().map(|w| w.title).collect(),
        other => panic!("{other:?}"),
    }
}

/// Takes a screenshot, and returns a function that reads its pixels.
pub(super) fn screenshot(backend: &mut LinuxBackend) -> impl Fn(u32, u32) -> [u8; 4] {
    let Ok(InspectResult::Screenshot(shot)) = inspect(backend, "screenshot") else {
        panic!("the reply is a screenshot");
    };
    let (rgba, width, _) = crate::platform::media::decode_png_to_rgba(&shot.image).unwrap();
    move |x, y| {
        let start = (y * width + x) as usize * 4;
        rgba[start..start + 4].try_into().unwrap()
    }
}

pub(super) fn act(
    backend: &mut LinuxBackend,
    verify_effect: bool,
    action: ComputerAction,
) -> Result<ExecuteActionResponse, BackendError> {
    let session_generation = backend.sessions[TAB].core.generation();
    backend.executed(ExecuteActionRequest {
        tab_id: TAB.into(),
        session_generation,
        action: Some(action),
        verify_effect,
    })
}

pub(super) fn action(kind: &str, x: f64, y: f64) -> ComputerAction {
    samples::action(kind, samples::at(x, y))
}

fn videos(events: &[BackendEvent]) -> usize {
    events
        .iter()
        .filter(|event| {
            matches!(event, BackendEvent::MediaPacket(event)
            if matches!(event.packet.as_ref().and_then(|p| p.packet.as_ref()), Some(Packet::Video(_))))
        })
        .count()
}

fn sounds(events: &[BackendEvent]) -> usize {
    events
        .iter()
        .filter(|event| {
            matches!(event, BackendEvent::MediaPacket(event)
            if matches!(event.packet.as_ref().and_then(|p| p.packet.as_ref()), Some(Packet::Audio(_))))
        })
        .count()
}

fn recorded(events: &[BackendEvent]) -> usize {
    events
        .iter()
        .filter(|event| matches!(event, BackendEvent::RecordingChunk(_)))
        .count()
}

/// The message of each interruption event. It is empty at the end of an interruption.
fn interruptions(events: &[BackendEvent]) -> Vec<&str> {
    events
        .iter()
        .filter_map(|event| match event {
            BackendEvent::Interruption(event) => Some(event.message.as_str()),
            _ => None,
        })
        .collect()
}

/// The reason and the availability of each authority event.
fn authority(events: &[BackendEvent]) -> Vec<(i32, bool)> {
    events
        .iter()
        .filter_map(|event| match event {
            BackendEvent::SessionAuthority(event) => {
                Some((event.reason, event.authority_available))
            }
            _ => None,
        })
        .collect()
}

#[test]
fn a_desktop_without_a_window_manager_has_a_complete_window_list() {
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    assert_eq!(windows(&fixture.0), []);
    client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    let vault = client.window((300, 200, 100, 80), RED, false);
    client.set_class(vault, "proton pass", "Proton Pass");
    client.set_text(vault, "WM_NAME", "Vault  two spaces");
    client.set_values(vault, "_NET_WM_PID", &[4242]);
    client.map(vault);
    let menu = client.window((500, 100, 40, 60), RED, true);
    client.set_class(menu, "proton pass", "Proton Pass");
    client.map(menu);
    // Only the owner of this menu identifies its application.
    let owned = client.window((400, 20, 30, 30), RED, true);
    client.set_values(owned, "WM_TRANSIENT_FOR", &[vault]);
    client.map(owned);

    let list = windows(&fixture.0);
    let [owned, menu, vault, notes] = &list[..] else {
        panic!("{list:?}")
    };
    assert!(!menu.is_application && vault.is_application);
    assert_eq!(vault.info.app_id, "proton pass.Proton Pass");
    assert_eq!(vault.info.app_name, "Proton Pass");
    assert_eq!(vault.info.title, "Vault  two spaces");
    assert_eq!(vault.info.pid, 4242);
    let area = ComputerRect {
        x: 300.0,
        y: 200.0,
        width: 100.0,
        height: 80.0,
    };
    assert_eq!((vault.info.bounds, vault.content), (Some(area), Some(area)));
    assert_eq!(owned.info.app_name, "Proton Pass");
    assert_eq!(notes.info.app_name, "Notes");

    let titles = window_titles(&mut fixture.0);
    assert!(titles.contains(&"Vault  two spaces".into()), "{titles:?}");
    assert_eq!(titles.len(), 2, "{titles:?}");
}

#[test]
fn the_area_of_a_framed_window_includes_its_title_bar() {
    let Some((fixture, client)) = x11_fixture(None) else {
        return;
    };
    let framed = |list: bool| {
        let frame = client.window((100, 100, 120, 90), RED, true);
        let window = client.window((0, 0, 100, 60), RED, false);
        client.set_class(window, "keepassxc", "KeePassXC");
        client.set_values(window, "WM_STATE", &[1, 0]);
        // SAFETY: The connection is valid, and both windows exist.
        unsafe {
            (client.library.xcb_reparent_window)(client.connection.raw(), window, frame, 10, 25);
        }
        if list {
            client.set_values(client.root(), "_NET_CLIENT_LIST", &[window]);
        }
        client.map(window);
        client.map(frame);
        window
    };
    let check = |window: u32| {
        let list = windows(&fixture.0);
        let vault = &list[0];
        assert_eq!(vault.info.window_id, format!("0x{window:08x}"));
        assert!(vault.is_application);
        let (outer, inner) = (vault.info.bounds.unwrap(), vault.content.unwrap());
        assert_eq!((outer.x, outer.y, outer.width), (100.0, 100.0, 120.0));
        assert_eq!((inner.x, inner.y, inner.width), (110.0, 125.0, 100.0));
    };
    // A small window manager has no list of its windows.
    check(framed(false));
    check(framed(true));
}

#[test]
fn a_window_with_gtk_frame_extents_excludes_its_shadow() {
    let Some((fixture, client)) = x11_fixture(None) else {
        return;
    };
    let notes = client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    assert_ne!(notes, 0);

    // Unreparented client-side decorated window with 45px shadow on every side (as Firefox).
    let firefox = client.window((35, -2, 1370, 858), RED, false);
    client.set_class(firefox, "Navigator", "firefox");
    client.set_values(firefox, "_GTK_FRAME_EXTENTS", &[45, 45, 45, 45]);
    client.map(firefox);

    let list = windows(&fixture.0);
    let browser = &list[0];
    let expected = ComputerRect {
        x: 80.0,
        y: 43.0,
        width: 1280.0,
        height: 768.0,
    };
    assert_eq!(browser.info.bounds, Some(expected));
    assert_eq!(browser.content, Some(expected));
    // A point inside the invisible shadow belongs to the window below, not to Firefox.
    assert_eq!(
        application_at(&list, (50.0, 60.0)).unwrap().info.app_name,
        "Notes"
    );
    assert_eq!(
        application_at(&list, (85.0, 60.0)).unwrap().info.app_name,
        "firefox"
    );

    // A maximized window reports zero extents, so the full area stays intact.
    client.set_values(firefox, "_GTK_FRAME_EXTENTS", &[0, 0, 0, 0]);
    client.sync();
    let maximized = &windows(&fixture.0)[0];
    let raw = ComputerRect {
        x: 35.0,
        y: -2.0,
        width: 1370.0,
        height: 858.0,
    };
    assert_eq!(maximized.info.bounds, Some(raw));
    assert_eq!(maximized.content, Some(raw));

    // A 2x scaled client-side decorated window reports extents in device pixels.
    client.set_values(firefox, "_GTK_FRAME_EXTENTS", &[90, 90, 90, 90]);
    client.sync();
    let scaled = &windows(&fixture.0)[0];
    let expected_scaled = ComputerRect {
        x: 125.0,
        y: 88.0,
        width: 1190.0,
        height: 678.0,
    };
    assert_eq!(scaled.info.bounds, Some(expected_scaled));
    assert_eq!(scaled.content, Some(expected_scaled));

    // A reparented CSD window inside a tight WM wrapper frame (as KWin X11) also excludes its shadow.
    let frame = client.window((35, -2, 1370, 858), RED, true);
    let inner = client.window((0, 0, 1370, 858), RED, false);
    client.set_class(inner, "Navigator", "firefox");
    client.set_values(inner, "WM_STATE", &[1, 0]);
    client.set_values(inner, "_GTK_FRAME_EXTENTS", &[45, 45, 45, 45]);
    // SAFETY: The connection is valid, and both windows exist.
    unsafe {
        (client.library.xcb_reparent_window)(client.connection.raw(), inner, frame, 0, 0);
    }
    client.set_values(client.root(), "_NET_CLIENT_LIST", &[inner]);
    client.map(inner);
    client.map(frame);
    let reparented = &windows(&fixture.0)[0];
    assert_eq!(reparented.info.window_id, format!("0x{inner:08x}"));
    assert_eq!(reparented.info.bounds, Some(expected));
    assert_eq!(reparented.content, Some(expected));
}

#[test]
fn a_minimized_window_is_in_the_list_and_not_visible() {
    let Some((fixture, client)) = x11_fixture(None) else {
        return;
    };
    client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    let vault = client.window((0, 0, 640, 480), RED, false);
    client.set_class(vault, "keepassxc", "KeePassXC");
    client.set_values(client.root(), "_NET_CLIENT_LIST", &[vault]);
    client.sync();
    let list = windows(&fixture.0);
    let hidden = list.last().unwrap();
    assert!(hidden.info.app_name == "KeePassXC" && !hidden.visible);
    assert_eq!(applications(&list).count(), 2, "an action can select it");
    let shown = application_at(&list, (320.0, 240.0)).unwrap();
    assert_eq!(shown.info.app_name, "Notes");
}

#[test]
fn a_release_passes_also_without_the_expected_window() {
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let notes = client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    client.listen(notes);
    client.focus(notes);
    let expecting = |app: &str, input| samples::expecting(input, app, "");
    let hold = expecting("Notes", action("mouse_down", 40.0, 40.0));
    act(backend, false, hold).unwrap();
    for refused in [action("mouse_down", 40.0, 40.0), press("a")] {
        let error = act(backend, false, expecting("Mail", refused)).unwrap_err();
        assert_eq!(error.reason, RpcErrorReason::ComputerExpectationMismatch);
    }
    let release = expecting("Mail", action("mouse_up", 41.0, 42.0));
    let reply = act(backend, false, release).unwrap();
    assert_eq!(reply.pointer.map(|p| (p.x, p.y)), Some((41.0, 42.0)));
    client.events_until((BUTTON_RELEASE, 41, 42));
}

/// A scroll without a point, which the pointer selects.
fn scroll() -> ComputerAction {
    samples::scroll(None, (0.0, 120.0))
}

#[test]
fn a_scroll_without_a_point_reaches_the_window_under_the_pointer() {
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let notes = client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    client.listen(notes);
    act(backend, false, action("move", 320.0, 220.0)).unwrap();
    act(backend, false, scroll()).unwrap();
    let events = client.events(2);
    assert!(events.contains(&(BUTTON_PRESS, 320, 220)), "{events:?}");
    // The corner of the desktop is an ordinary target.
    let corner = samples::scroll(samples::at(0.0, 0.0), (0.0, 120.0));
    act(backend, false, corner).unwrap();
    client.events_until((BUTTON_PRESS, 0, 0));
}

/// X11 and Sway have different numbers for the buttons, and an application of X11 gets its own ones.
#[test]
fn each_button_reaches_the_application_as_itself() {
    use crate::proto::leapmux::v1::ComputerMouseButton::{Left, Middle, Right};

    let check = |backend: &mut LinuxBackend, client: &Client| {
        for button in [Left, Middle, Right] {
            let click = samples::with_button(action("click", 300.0, 200.0), button);
            act(backend, false, click).unwrap();
        }
        assert_eq!(client.button_presses(3), [1, 2, 3]);
    };
    if let Some((mut fixture, client)) = x11_fixture(None) {
        client.listen(client.open((0, 0, 640, 480), BLUE, ("notes", "Notes")));
        check(&mut fixture.0, &client);
    }
    let Some((mut fixture, directory)) = sway_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let Some(client) = sway_client(backend, directory.path()) else {
        return;
    };
    client.listen(client.open((0, 0, 200, 200), BLUE, ("notes", "Notes")));
    // Sway lists the window before the window has the size of the output.
    wait_for_pixels(backend, &[((300, 200), BLUE)]);
    check(backend, &client);
}

#[test]
fn a_released_button_drops_the_held_item_where_it_is() {
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let window = client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    client.listen(window);
    act(backend, false, action("mouse_down", 80.0, 60.0)).unwrap();
    let released = backend.release_held_inputs(TAB, 1).unwrap();
    assert!(released.held_inputs_released);
    let events = client.events(3);
    assert_eq!(events.last(), Some(&(BUTTON_RELEASE, 80, 60)), "{events:?}");
    assert!(events.iter().all(|event| *event != (MOTION, 0, 0)));
    let cursor = session(backend)
        .x11
        .as_mut()
        .unwrap()
        .take_cursor_update(&CapturePermit::for_test());
    assert_eq!(
        cursor.map(|cursor| (cursor.x, cursor.y)),
        Some((80.0, 60.0))
    );
}

#[test]
fn a_symbol_without_a_key_accepts_no_separate_press() {
    let Some((mut fixture, _client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let down = act(backend, false, key("key_down", "é"));
    assert_eq!(down.unwrap_err().code, 3);
    assert!(session(backend).held.lock().is_empty());
    act(backend, false, key("key_up", "é")).unwrap();
    act(backend, false, press("a")).unwrap();
}

#[test]
fn a_key_goes_up_where_it_went_down_after_a_change_of_the_layout() {
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let (z, y) = (client.code("z"), client.code("y"));
    for release in ["key_up", "teardown"] {
        act(backend, false, key("key_down", "z")).unwrap();
        assert_eq!(client.keys_down(), 1);
        // A German layout exchanges the two keys. A Greek one has neither.
        client.set_symbol(z, super::keys::symbol("y").unwrap());
        client.set_symbol(y, super::keys::symbol("z").unwrap());
        if release == "key_up" {
            act(backend, false, key(release, "z")).unwrap();
        } else {
            client.set_symbol(y, super::keys::symbol("Greek_zeta").unwrap());
            let reply = backend.release_held_inputs(TAB, 1).unwrap();
            assert!(reply.held_inputs_released);
        }
        assert_eq!(client.keys_down(), 0, "{release}");
        client.set_symbol(z, super::keys::symbol("z").unwrap());
        client.set_symbol(y, super::keys::symbol("y").unwrap());
    }
}

#[test]
fn the_pointer_reaches_the_pixel_that_holds_the_point() {
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let notes = client.open((0, 0, 100, 90), BLUE, ("notes", "Notes"));
    let mail = client.open((100, 0, 28, 90), RED, ("mail", "Mail"));
    client.listen(notes);
    client.listen(mail);
    // The point is on the last pixel of the first window.
    act(backend, false, action("click", 99.6, 20.5)).unwrap();
    let events = client.events(3);
    assert_eq!(events.last(), Some(&(BUTTON_RELEASE, 99, 20)), "{events:?}");
}

#[test]
fn a_text_on_the_desktop_is_recognized_at_its_place() {
    const WHITE: [u8; 4] = [255; 4];
    const BLACK: [u8; 4] = [0; 4];
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    client.map(client.window((300, 200, 120, 40), WHITE, true));
    // X draws each row of connected pixels of the label as the background of a window.
    for (row, pixels) in crate::fake::LABEL.iter().enumerate() {
        let mut column = 0;
        for part in pixels.split_inclusive(' ') {
            let length = part.trim_end().len();
            if length > 0 {
                let area = (325 + column as i16, 214 + row as i16, length as u16, 1);
                client.map(client.window(area, BLACK, true));
            }
            column += part.len();
        }
    }
    let Ok(InspectResult::Ocr(text)) = inspect(backend, "ocr") else {
        panic!("the reply is a recognized text");
    };
    let [line] = text.blocks.as_slice() else {
        panic!("{text:?}");
    };
    assert_eq!(line.text, "Run Tests");
    let pointer = act(
        backend,
        false,
        samples::action("click", samples::by_ref(&line.ref_id)),
    );
    let pointer = pointer.unwrap().pointer.unwrap();
    // The label begins at 325,214 and has 69x11 pixels.
    assert!(
        (pointer.x - 359.5).abs() < 4.0 && (pointer.y - 219.5).abs() < 4.0,
        "{pointer:?}"
    );
}

#[test]
fn an_action_compares_two_pictures_only_on_request() {
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let window = client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    client.listen(window);
    let backend = &mut fixture.0;
    let mut effect = |verify_effect| {
        let reply = act(backend, verify_effect, action("move", 32.0, 24.0)).unwrap();
        assert_eq!(reply.pointer.map(|p| (p.x, p.y)), Some((32.0, 24.0)));
        reply.effect.unwrap().status
    };
    assert_eq!(effect(false), ComputerActionEffectStatus::Unverified as i32);
    client.events_until((MOTION, 32, 24));
    assert_eq!(effect(true), ComputerActionEffectStatus::None as i32);
}

/// The application of an action can have several windows, and each change needs a program.
#[test]
fn nothing_changes_the_clipboard_or_a_window_after_the_stop_shortcut() {
    let stop = StopSignal::new();
    let ended = InputPermit::until_stop(stop.permit());
    stop.press();
    if program("xclip").is_some() {
        if let Some((mut fixture, _client)) = x11_fixture(None) {
            let backend = &mut fixture.0;
            act(backend, false, samples::clipboard_write("before")).unwrap();
            let input = tracked_input(session(backend), &ended, true).unwrap();
            assert!(!input.port.write_clipboard("after"));
            assert_eq!(clipboard(backend).unwrap(), "before");
        }
    }
    let Some((fixture, directory)) = sway_fixture(None) else {
        return;
    };
    let Some(client) = sway_client(&fixture.0, directory.path()) else {
        return;
    };
    client.open((0, 0, 200, 100), BLUE, ("notes", "Notes"));
    let window = wait_for_windows(&fixture.0, 1).remove(0).info;
    let session = &fixture.0.sessions[TAB];
    assert!(!session.control_window(&ended, &window, WindowChange::Close));
    wait_for_windows(&fixture.0, 1);
    assert!(session.control_window(&InputPermit::for_test(), &window, WindowChange::Close));
}

/// The clipboard changes nothing on the screen, so a comparison would only wait.
#[test]
fn a_clipboard_write_needs_no_picture() {
    if program("xclip").is_none() {
        return;
    }
    let Some((mut fixture, _client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let captures = Arc::new(AtomicUsize::new(0));
    let count = captures.clone();
    backend.after_action_capture = Some(Box::new(move || {
        count.fetch_add(1, SeqCst);
    }));
    let reply = act(backend, true, samples::clipboard_write("héllo")).unwrap();
    let effect = reply.effect.unwrap();
    assert_eq!(effect.status(), ComputerActionEffectStatus::Confirmed);
    assert_eq!(captures.load(SeqCst), 0);
    assert_eq!(clipboard(backend).unwrap(), "héllo");

    act(backend, true, action("move", 32.0, 24.0)).unwrap();
    assert!(captures.load(SeqCst) >= 2);
}

/// An application reacts some time after the input, and a compositor shows it one frame later.
#[test]
fn the_effect_of_an_action_waits_for_the_reaction_of_the_application() {
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let window = client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    client.listen(window);
    let backend = &mut fixture.0;
    let mut click = |verify_effect| {
        let started = Instant::now();
        let reply = act(backend, verify_effect, action("click", 32.0, 24.0)).unwrap();
        (reply.effect.unwrap(), started.elapsed())
    };
    let limit = super::NO_EFFECT_TIME;
    // Nothing reacts, and only a request for the effect waits.
    let (effect, waited) = click(true);
    assert_eq!(effect.status, ComputerActionEffectStatus::None as i32);
    assert!(waited >= limit, "{waited:?}");
    let (effect, waited) = click(false);
    assert_eq!(effect.status, ComputerActionEffectStatus::Unverified as i32);
    assert!(waited < limit, "{waited:?}");

    let mut client = client;
    for (reaction, x) in [(60, 100), (300, 200)] {
        // The events of the clicks before this one.
        client.sync();
        while client.connection.poll_event().is_some() {}
        let application = std::thread::spawn(move || {
            client.events_until((BUTTON_PRESS, 32, 24));
            std::thread::sleep(Duration::from_millis(reaction));
            client.open((x, 200, 50, 40), RED, ("notes", "Notes"));
            // The server closes the windows with their connection.
            client
        });
        let (effect, waited) = click(true);
        client = application.join().unwrap();
        assert_eq!(effect.status, ComputerActionEffectStatus::Confirmed as i32);
        assert!(waited < limit, "{waited:?}");
        let changed = effect.changed_rect.unwrap();
        assert_eq!((changed.x, changed.y), (x.into(), 200.0));
        assert_eq!((changed.width, changed.height), (50.0, 40.0));
    }
}

/// The stream reads the same changes of the desktop.
#[test]
fn the_effect_of_an_action_takes_no_change_from_the_viewer() {
    let Some((mut fixture, client)) = x11_fixture(Some(jpeg_viewer())) else {
        return;
    };
    let backend = &mut fixture.0;
    settle(backend);
    client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    act(backend, true, action("move", 32.0, 24.0)).unwrap();
    assert_eq!(settle(backend), 1);
}

fn configure(backend: &mut LinuxBackend, display_id: &str, config: Option<MediaStreamConfig>) {
    let session_generation = backend.sessions[TAB].core.generation();
    backend
        .update_stream_config(UpdateStreamConfigRequest {
            tab_id: TAB.into(),
            session_generation,
            display_id: display_id.into(),
            stream_config: config,
            ..Default::default()
        })
        .unwrap();
}

/// Polls as a viewer that decodes each picture at once, and returns the events.
fn watch(backend: &mut LinuxBackend, polls: usize) -> Vec<BackendEvent> {
    let mut events = Vec::new();
    for _ in 0..polls {
        events.extend(backend.poll(true));
        let session = &backend.sessions[TAB];
        let feedback = MediaFeedback {
            last_decoded_seq: session.core.flow.last_packet_seq(),
            ..Default::default()
        };
        if session.core.is_active() {
            backend
                .apply_media_feedback(MediaFeedbackPush {
                    tab_id: TAB.into(),
                    session_generation: backend.sessions[TAB].core.generation(),
                    feedback: Some(feedback),
                    ..Default::default()
                })
                .unwrap();
        }
        std::thread::sleep(Duration::from_millis(17));
    }
    events
}

/// Watches the desktop for a moment, and returns the number of the pictures.
fn settle(backend: &mut LinuxBackend) -> usize {
    videos(&watch(backend, 12))
}

#[test]
fn each_new_consumer_of_an_idle_x11_desktop_gets_a_picture() {
    let Some((mut fixture, _client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    // Nobody watches, so these polls must not lose the present picture.
    assert_eq!(settle(backend), 0);
    configure(backend, "", Some(jpeg_viewer()));
    assert_eq!(settle(backend), 1);
    assert_eq!(settle(backend), 0, "an idle desktop sends no picture");

    let mut second = backend.sessions[TAB].displays[0].clone();
    second.display_id = "second".into();
    session(backend).displays.push(second);
    configure(backend, "second", None);
    let events = watch(backend, 6);
    let shown: Vec<_> = events
        .iter()
        .filter_map(|event| match event {
            BackendEvent::MediaPacket(event) => match event.packet.as_ref()?.packet.as_ref()? {
                Packet::Video(video) => Some(video.display_id.as_str()),
                _ => None,
            },
            _ => None,
        })
        .collect();
    assert_eq!(shown, ["second"]);

    backend
        .start_recording_encoder(StartRecordingEncoderRequest {
            tab_id: TAB.into(),
            session_generation: 1,
            recording_id: "recording".into(),
            ..Default::default()
        })
        .unwrap();
    let chunks = |events: &[BackendEvent]| {
        events
            .iter()
            .filter(|event| matches!(event, BackendEvent::RecordingChunk(_)))
            .count()
    };
    assert_eq!(chunks(&backend.poll(true)), 1);
    assert_eq!(chunks(&backend.poll(true)), 0);
}

#[test]
fn a_new_rate_keeps_the_encoder_of_the_stream() {
    let Some(library) = openh264_library() else {
        return;
    };
    let Some((mut fixture, client)) = x11_fixture(Some(MediaStreamConfig {
        supported_codecs: vec![MediaCodec::H264 as i32],
        ..jpeg_viewer()
    })) else {
        return;
    };
    let backend = &mut fixture.0;
    backend.set_openh264_path(library).unwrap();
    let keyframes = |events: &[BackendEvent]| -> Vec<bool> {
        events
            .iter()
            .filter_map(|event| match event {
                BackendEvent::MediaPacket(event) => match event.packet.as_ref()?.packet.as_ref()? {
                    Packet::Video(video) => {
                        assert_eq!(video.codec, MediaCodec::H264 as i32);
                        Some(video.keyframe)
                    }
                    _ => None,
                },
                _ => None,
            })
            .collect()
    };
    assert_eq!(keyframes(&watch(backend, 6)), [true]);
    let rate = session(backend).core.flow.target_fps();
    backend
        .apply_media_feedback(MediaFeedbackPush {
            tab_id: TAB.into(),
            session_generation: 1,
            feedback: Some(MediaFeedback {
                decode_queue_depth: 3,
                ..Default::default()
            }),
            ..Default::default()
        })
        .unwrap();
    assert!(session(backend).core.flow.target_fps() < rate);
    // A change of the complete picture would be a new scene, which starts with a keyframe.
    client.open((0, 0, 40, 40), BLUE, ("notes", "Notes"));
    let later = keyframes(&watch(backend, 12));
    assert!(!later.is_empty() && !later.contains(&true), "{later:?}");
}

#[test]
fn a_change_that_nobody_saw_reaches_the_viewer_that_returns() {
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    configure(backend, "", Some(jpeg_viewer()));
    assert_eq!(settle(backend), 1);
    // A hidden view has no size.
    configure(
        backend,
        "",
        Some(MediaStreamConfig {
            max_width: 0,
            ..jpeg_viewer()
        }),
    );
    client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    assert_eq!(settle(backend), 0);
    configure(backend, "", Some(jpeg_viewer()));
    assert_eq!(settle(backend), 1);
}

#[test]
fn a_dead_x_server_ends_only_its_session_and_a_handback_opens_a_new_desktop() {
    let Some((mut fixture, client)) = x11_fixture(Some(jpeg_viewer())) else {
        return;
    };
    let backend = &mut fixture.0;
    let window = client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    client.listen(window);
    act(backend, false, action("mouse_down", 80.0, 60.0)).unwrap();
    session(backend).isolated.as_mut().unwrap().reap();

    let display = session(backend).displays[0].clone();
    let x11 = session(backend).x11.as_mut().unwrap();
    assert!(x11
        .capture_rgba(&CapturePermit::for_test(), &display)
        .is_none());
    assert!(x11.is_lost());
    assert!(x11.windows("").is_none());
    assert!(
        !x11.inject_mouse(&InputPermit::for_test(), (1.0, 1.0), Button::Left, None)
            || x11.is_lost()
    );
    // A dead desktop is not a desktop without a window.
    assert!(inspect(backend, "windows").is_err());

    let events = backend.poll(true);
    let lost = ComputerBlockedReason::SessionAuthorityLost as i32;
    assert_eq!(authority(&events), [(lost, false)]);
    assert!(
        session(backend).held.lock().is_empty(),
        "a lost server holds nothing"
    );
    assert_eq!(authority(&backend.poll(true)), [(0, true)]);
    assert_eq!(authority(&backend.poll(true)), []);

    let started = backend
        .start_session(StartSessionRequest {
            tab_id: TAB.into(),
            mode: ComputerSessionMode::Virtual as i32,
            session_generation: 2,
            ..Default::default()
        })
        .unwrap();
    assert_eq!(started.displays.len(), 1);
    assert!(session(backend).ended_desktop().is_none());
    assert!(inspect(backend, "screenshot").is_ok());
}

#[test]
fn a_screen_with_a_new_size_gives_no_picture_and_no_crash() {
    let Some((mut fixture, _client)) = x11_fixture(Some(jpeg_viewer())) else {
        return;
    };
    let backend = &mut fixture.0;
    // The session remembers a larger screen, as after a change to a smaller one.
    session(backend)
        .x11
        .as_mut()
        .unwrap()
        .pretend_size(1920, 1080);
    let larger = Area {
        x: 0,
        y: 0,
        width: 1920,
        height: 1080,
    };
    let display = session(backend).displays[0].clone();
    let x11 = session(backend).x11.as_mut().unwrap();
    assert!(x11
        .capture_rgba(&CapturePermit::for_test(), &display)
        .is_none());
    assert!(x11.capture_shared_frame(larger).is_none());
    assert!(
        x11.capture_without_shared_memory(larger).is_none(),
        "the server refuses the size"
    );
    assert!(!x11.is_lost());
    let events = backend.poll(true);
    let lost = ComputerBlockedReason::SessionAuthorityLost as i32;
    assert_eq!(authority(&events), [(lost, false)]);
    assert_eq!(videos(&events), 0);
}

#[test]
fn a_screen_with_30_bits_for_each_pixel_has_the_same_colors() {
    let Some(xvfb) = program("Xvfb") else {
        return;
    };
    let directory = tempfile::tempdir().unwrap();
    let mut plan = super::isolated::build_isolated_plan(
        "deep",
        directory.path(),
        VirtualCompositorKind::Xvfb,
        xvfb,
        640,
        480,
    );
    for argument in &mut plan.args {
        *argument = argument.replace("640x480x24", "640x480x30");
    }
    let desktop = IsolatedDesktopInstance::spawn(plan).unwrap();
    let display = desktop.plan.x11_display.clone().unwrap();
    let server = desktop.x11_server().unwrap();
    let mut x11 = super::X11SessionState::open(&display, Some(&server)).unwrap();
    let client = Client::connect(&display, Some(&server.cookie));
    // The color of a window of this screen has 10 bits for each channel.
    let window = client.window_with_pixel((0, 0, 640, 480), 0x3ff0_0000, false);
    client.map(window);
    let area = Area::of_display(&desktop.virtual_display()).unwrap();
    for (rgba, width, height) in [
        x11.capture_shared_frame(area).unwrap(),
        x11.capture_without_shared_memory(area).unwrap(),
    ] {
        assert_eq!((width, height), (640, 480));
        assert_eq!(rgba[..4], RED);
    }
}

#[test]
fn a_private_x_server_refuses_a_client_without_its_key() {
    let Some((fixture, _client)) = x11_fixture(None) else {
        return;
    };
    let display = &fixture.0.sessions[TAB].active_display_id;
    assert!(X11Connection::open(display, None).is_err());
    assert!(X11Connection::open(display, Some(&X11Cookie([7; 16]))).is_err());
}

#[test]
fn a_session_that_a_silent_desktop_paused_can_be_handed_back() {
    let Some((mut fixture, client)) = x11_fixture(Some(jpeg_viewer())) else {
        return;
    };
    let backend = &mut fixture.0;
    let session = session(backend);
    session.pause(
        &mut super::WaylandPortalState::default(),
        &mut Vec::new(),
        ComputerBlockedReason::SessionAuthorityLost,
        "The desktop did not answer",
    );
    assert_eq!(authority(&backend.poll(false)), [(0, true)]);
    assert_eq!(authority(&backend.poll(false)), []);
    assert!(backend.require_authorized(TAB, 1).is_err());
    client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    let before = backend.sessions[TAB].active_display_id.clone();
    let started = backend
        .start_session(StartSessionRequest {
            tab_id: TAB.into(),
            mode: ComputerSessionMode::Virtual as i32,
            session_generation: 2,
            ..Default::default()
        })
        .unwrap();
    assert_eq!(started.active_display_id, before, "the desktop continues");
    assert_eq!(screenshot(backend)(5, 5), BLUE);
}

/// A physical session on a private X server, with a fake logind and a fake keyboard.
pub(super) struct PhysicalFixture {
    pub(super) x11: XvfbBackendFixture,
    client: Client,
    login: Arc<FakeLogin>,
    _logind: zbus::blocking::Connection,
    _bus: TestBus,
    keyboards: tempfile::TempDir,
}

/// Replaces each keyboard with a named pipe, because a container has no input device.
const NAMED_PIPES: hud::KeyboardAccess = hud::KeyboardAccess {
    open: |path| {
        use std::os::unix::fs::OpenOptionsExt;
        std::fs::OpenOptions::new()
            .read(true)
            .write(true)
            .custom_flags(libc::O_NONBLOCK)
            .open(path)
            .ok()
            .map(Into::into)
    },
    read_keys: |_| Ok([0; 96]),
};

/// Replaces the keyboards of a backend with the ones in `directory`.
fn watch_keyboards(backend: &mut LinuxBackend, directory: &Path) {
    let monitor = hud::NativeEvdevMonitor::open(directory.into(), NAMED_PIPES);
    let watch = hud::KeyboardWatch::start(monitor, backend.stop.clone()).unwrap();
    backend.keyboards = Some(watch);
}

/// Gives the session the control of a physical desktop, which the stop shortcut ends.
#[expect(
    clippy::used_underscore_binding,
    reason = "only the drop of this field has an effect"
)]
fn take_control(backend: &mut LinuxBackend) {
    let permit = backend.stop.permit();
    let LinuxSession { x11, held, .. } = &backend.sessions[TAB];
    let release = backend.release_at_stop(&permit, x11.as_ref(), held);
    let release = release.unwrap();
    let session = session(backend);
    session.core = SessionCore::new(TAB, 1, Some(permit));
    session._release_at_stop = Some(release);
}

/// Waits for another thread, another process or the kernel, for at most 5 seconds.
pub(super) fn wait_until(event: &str, mut has_happened: impl FnMut() -> bool) {
    let deadline = Instant::now() + Duration::from_secs(5);
    while !has_happened() {
        assert!(Instant::now() < deadline, "{event}");
        std::thread::sleep(Duration::from_millis(1));
    }
}

/// Presses the stop shortcut on the keyboard of the local user.
fn press_keys_of_stop_shortcut(keyboard: &Path) {
    use std::io::Write;

    let mut keyboard = std::fs::OpenOptions::new()
        .write(true)
        .open(keyboard)
        .unwrap();
    for code in [hud::KEY_LEFTCTRL, hud::KEY_LEFTALT, hud::KEY_ESC] {
        let mut event = vec![0_u8; 2 * size_of::<std::ffi::c_long>()];
        event.extend_from_slice(&hud::EV_KEY.to_ne_bytes());
        event.extend_from_slice(&code.to_ne_bytes());
        event.extend_from_slice(&1_i32.to_ne_bytes());
        keyboard.write_all(&event).unwrap();
    }
}

impl PhysicalFixture {
    pub(super) fn start() -> Option<Self> {
        let bus = TestBus::start()?;
        let (mut x11, client) = x11_fixture(None)?;
        let backend = &mut x11.0;
        let login = Arc::new(FakeLogin::default());
        let logind = login.serve_logind(&bus, &backend.sessions[TAB].active_display_id);
        backend.login = session::LoginMonitor::on_bus(&bus.address).into();
        let keyboards = tempfile::tempdir().unwrap();
        let pipe = CString::new(keyboards.path().join("event0").to_str().unwrap()).unwrap();
        // SAFETY: The path is a C string.
        assert_eq!(unsafe { libc::mkfifo(pipe.as_ptr(), 0o600) }, 0);
        watch_keyboards(backend, keyboards.path());
        backend.authority_override = None;
        session(backend).mode = ComputerSessionMode::Physical;
        take_control(backend);
        client.open((10, 10, 200, 100), BLUE, ("notes", "Notes"));
        Some(Self {
            x11,
            client,
            login,
            _logind: logind,
            _bus: bus,
            keyboards,
        })
    }

    fn poll(&mut self) -> Vec<(i32, bool)> {
        authority(&self.x11.0.poll(false))
    }

    /// Presses the stop shortcut, and waits until the keyboard thread read it.
    fn press_stop_shortcut(&self) {
        let permit = self.x11.0.stop.permit();
        press_keys_of_stop_shortcut(&self.keyboards.path().join("event0"));
        wait_until("the keyboard thread reads the shortcut", || {
            permit.is_stopped()
        });
    }

    /// Expects one end of the session, and one offer of a handback after `restore`.
    fn check_loss(&mut self, reason: ComputerBlockedReason, restore: impl FnOnce(&Self)) {
        assert!(self.x11.0.require_authorized(TAB, 1).is_err(), "{reason:?}");
        assert_eq!(self.poll(), [(reason as i32, false)]);
        assert_eq!(self.poll(), []);
        restore(self);
        assert_eq!(self.poll(), [(0, true)], "{reason:?}");
        // A test that continues does not need the new generation of a handback.
        take_control(&mut self.x11.0);
    }
}

#[test]
fn a_physical_session_follows_each_source_of_authority() {
    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    assert_eq!(fixture.poll(), []);

    // Another user has the screen.
    fixture.login.show_session("user");
    fixture.check_loss(ComputerBlockedReason::SessionAuthorityLost, |fixture| {
        fixture.login.is_inactive.store(false, SeqCst);
    });

    let keyboard = fixture.keyboards.path().join("event0");
    let backend = &mut fixture.x11.0;
    watch_keyboards(backend, &fixture.keyboards.path().join("absent"));
    fixture.check_loss(ComputerBlockedReason::SessionAuthorityLost, |fixture| {
        assert!(keyboard.exists());
        std::fs::rename(
            fixture.keyboards.path().join("event0"),
            fixture.keyboards.path().join("event1"),
        )
        .unwrap();
        let directory = fixture.keyboards.path().join("absent");
        std::fs::create_dir(&directory).unwrap();
        std::fs::rename(
            fixture.keyboards.path().join("event1"),
            directory.join("event1"),
        )
        .unwrap();
        wait_until("the keyboard is readable", || {
            fixture.x11.0.reads_keyboard()
        });
    });

    // No login session has a display whose server ended.
    session(&mut fixture.x11.0)
        .isolated
        .as_mut()
        .unwrap()
        .reap();
    let error = fixture.x11.0.require_authorized(TAB, 1).err().unwrap();
    assert!(error.message.contains("X server"), "{}", error.message);
    assert_eq!(
        fixture.poll(),
        [(ComputerBlockedReason::SessionAuthorityLost as i32, false)]
    );
    assert_eq!(fixture.poll(), [], "no handback without a server");
}

#[test]
fn the_stop_shortcut_ends_the_input_of_a_text_and_refuses_the_next_action() {
    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    assert_eq!(fixture.poll(), []);
    let keyboard = fixture.keyboards.path().join("event0");
    let user = std::thread::spawn(move || {
        std::thread::sleep(Duration::from_millis(300));
        press_keys_of_stop_shortcut(&keyboard);
        Instant::now()
    });
    let text = samples::text(&"a".repeat(100_000));
    let error = act(&mut fixture.x11.0, false, text).unwrap_err();
    let ended = Instant::now();
    assert!(ended - user.join().unwrap() < Duration::from_secs(1));
    assert_eq!(error.reason, RpcErrorReason::ComputerHostPaused);
    let typed = error.typed_characters;
    assert!(typed > 0 && typed < 100_000, "{typed}");
    assert_eq!(fixture.client.keys_down(), 0);
    let backend = &mut fixture.x11.0;
    let error = act(backend, false, action("click", 40.0, 40.0)).unwrap_err();
    assert_eq!(error.reason, RpcErrorReason::ComputerHostPaused);
    let stop = ComputerBlockedReason::LocalKillSwitch as i32;
    assert_eq!(fixture.poll(), [(stop, false), (0, true)]);
}

/// Each call to an application can hang, so the release does not wait for the backend thread.
#[test]
fn the_stop_shortcut_releases_the_held_inputs_while_the_backend_waits() {
    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    assert_eq!(fixture.poll(), []);
    let notes = fixture.client.find("notes").unwrap();
    fixture.client.listen(notes);
    let backend = &mut fixture.x11.0;
    act(backend, false, key("key_down", "Shift")).unwrap();
    act(backend, false, action("mouse_down", 40.0, 40.0)).unwrap();
    fixture.client.events_until((BUTTON_PRESS, 40, 40));
    assert_eq!(fixture.client.keys_down(), 1);
    fixture.press_stop_shortcut();
    // The backend does nothing meanwhile.
    fixture.client.events_until((BUTTON_RELEASE, 40, 40));
    wait_until("the key goes up", || fixture.client.keys_down() == 0);
    let held = session(&mut fixture.x11.0).held.clone();
    wait_until("the record of it", || held.lock().is_empty());
}

/// The kernel ends a compositor with the thread that started it, and a thread of a pool ends after ten
/// seconds without work.
#[test]
fn a_virtual_desktop_lives_longer_than_ten_idle_seconds() {
    use crate::proto::leapmux::computer_ipc::v1::{ipc_envelope::Body, IpcEnvelope};
    use crate::runner::{Output, Runner, RunnerConfig};

    if program("Xvfb").is_none() {
        return;
    }
    run_with_limit(|| {
        let create = |stop| -> Box<dyn PlatformBackend> {
            Box::new(LinuxBackend::with_openh264_path(None, stop))
        };
        let config = RunnerConfig::default();
        let runtime = tokio::runtime::Runtime::new().unwrap();
        let mut runner = runtime.block_on(Runner::start(create, config)).unwrap();
        let mut ask = |request_id, body| {
            runner.request(IpcEnvelope {
                request_id,
                body: Some(body),
            });
            loop {
                for output in runner.outputs.blocking_recv().unwrap() {
                    match output {
                        Output::Reply(reply, _) => return reply.body.unwrap(),
                        Output::Events(events) => assert_eq!(authority(&events), []),
                    }
                }
            }
        };
        let started = ask(
            1,
            Body::StartSession(StartSessionRequest {
                tab_id: TAB.into(),
                mode: ComputerSessionMode::Virtual as i32,
                session_generation: 1,
                ..Default::default()
            }),
        );
        assert!(matches!(started, Body::StartSessionResp(_)), "{started:?}");
        std::thread::sleep(Duration::from_secs(11));
        let windows = ask(
            2,
            Body::Inspect(InspectRequest {
                tab_id: TAB.into(),
                session_generation: 1,
                req: Some(replies::request(query("windows", "", false))),
            }),
        );
        assert!(matches!(windows, Body::InspectResp(_)), "{windows:?}");
    });
}

#[test]
fn feedback_of_a_viewer_does_not_read_the_desktop() {
    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    // The next poll ends this session, and only the poll reads the state of the login.
    fixture.login.show_session("user");
    fixture
        .x11
        .0
        .apply_media_feedback(MediaFeedbackPush {
            tab_id: TAB.into(),
            session_generation: 1,
            feedback: Some(MediaFeedback::default()),
            ..Default::default()
        })
        .unwrap();
    assert_eq!(fixture.login.lists.load(SeqCst), 0);
}

/// A private Sway desktop.
pub(super) fn sway_fixture(
    config: Option<MediaStreamConfig>,
) -> Option<(XvfbBackendFixture, tempfile::TempDir)> {
    let sway = program("sway")?;
    let directory = tempfile::tempdir().unwrap();
    let mut fixture = xvfb_backend_for_test(config)?;
    let compositor = IsolatedDesktopInstance::spawn_private(
        TAB,
        directory.path(),
        VirtualCompositorKind::SwayHeadless,
        sway,
        800,
        600,
    )
    .expect("start Sway in the private fixture directory");
    let session = session(&mut fixture.0);
    let display = compositor.virtual_display();
    session.x11 = None;
    session.active_display_id.clone_from(&display.display_id);
    session.displays = vec![display];
    session.isolated = Some(compositor);
    Some((fixture, directory))
}

/// Runs a command of the private Sway, as an application on the desktop can do.
fn run_sway_command(backend: &LinuxBackend, command: &str) {
    let isolated = backend.sessions[TAB].isolated.as_ref().unwrap();
    super::sway_ipc::request(
        isolated.plan.sway_socket.as_ref().unwrap(),
        super::sway_ipc::Request::RunCommand,
        command,
    )
    .unwrap();
}

/// Connects an X11 application to the Xwayland server of the private Sway.
pub(super) fn sway_client(backend: &LinuxBackend, directory: &Path) -> Option<Client> {
    program("Xwayland")?;
    let report = directory.join("display");
    let command = format!("exec printf %s \"$DISPLAY\" > {}", report.display());
    run_sway_command(backend, &command);
    let deadline = Instant::now() + Duration::from_secs(5);
    loop {
        let display = std::fs::read_to_string(&report).unwrap_or_default();
        if !display.is_empty() {
            return Some(Client::connect(&display, None));
        }
        assert!(Instant::now() < deadline, "Sway did not report its display");
        std::thread::sleep(Duration::from_millis(20));
    }
}

/// Waits until Sway shows `count` windows.
fn wait_for_windows(backend: &LinuxBackend, count: usize) -> Vec<DesktopWindow> {
    let deadline = Instant::now() + Duration::from_secs(5);
    loop {
        let list = windows(backend);
        if list.iter().filter(|window| window.visible).count() == count {
            return list;
        }
        assert!(Instant::now() < deadline, "{list:?}");
        std::thread::sleep(Duration::from_millis(20));
    }
}

#[test]
fn an_application_on_sway_receives_the_pointer() {
    let Some((mut fixture, directory)) = sway_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let Some(client) = sway_client(backend, directory.path()) else {
        return;
    };
    let notes = client.open((0, 0, 200, 200), BLUE, ("notes", "Notes"));
    client.listen(notes);
    wait_for_pixels(backend, &[((300, 200), BLUE)]);
    client.events(1);

    act(backend, false, action("click", 300.0, 200.0)).unwrap();
    let mut events = client.events_until((BUTTON_RELEASE, 300, 200));
    assert!(events.contains(&(BUTTON_PRESS, 300, 200)), "{events:?}");
    let scroll = samples::scroll(samples::at(310.0, 210.0), (0.0, 120.0));
    act(backend, false, scroll).unwrap();
    client.events_until((BUTTON_PRESS, 310, 210));

    act(backend, false, action("mouse_down", 320.0, 220.0)).unwrap();
    let reply = backend.release_held_inputs(TAB, 1).unwrap();
    assert!(reply.held_inputs_released);
    events = client.events_until((BUTTON_RELEASE, 320, 220));
    assert_eq!(
        events.last(),
        Some(&(BUTTON_RELEASE, 320, 220)),
        "{events:?}"
    );
}

/// Nothing moved the pointer of a new desktop, so the backend must know where it starts. The
/// window opens under it, and it must have its final size in the first picture that shows it.
#[test]
fn a_scroll_on_a_new_sway_desktop_reaches_the_window_under_the_pointer() {
    let Some((mut fixture, directory)) = sway_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let Some(client) = sway_client(backend, directory.path()) else {
        return;
    };
    let window = client.open((0, 0, 200, 200), BLUE, ("notes", "Notes"));
    client.listen(window);
    // The pointer covers the pixels to the lower right of its position.
    wait_for_pixels(backend, &[((402, 340), BLUE)]);
    act(backend, false, scroll()).unwrap();
    client.events_until((BUTTON_PRESS, 400, 300));
}

#[test]
fn a_key_that_a_busy_sway_presses_late_goes_up_again() {
    let Some((mut fixture, directory)) = sway_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let Some(client) = sway_client(backend, directory.path()) else {
        return;
    };
    let window = client.open((0, 0, 200, 200), BLUE, ("notes", "Notes"));
    client.listen(window);
    wait_for_windows(backend, 1);
    wait_for_focus(&client, window);
    let signal = |backend: &LinuxBackend, signal| {
        let isolated = backend.sessions[TAB].isolated.as_ref().unwrap();
        isolated.signal_compositor(signal);
    };
    // Sway keeps the requests that arrive while it does not run. The window list is absent also
    // then, so this action skips its checks.
    signal(backend, libc::SIGSTOP);
    let permit = InputPermit::for_test();
    let (port, held) = DesktopPort::of(session(backend), &permit, true).unwrap();
    let mut input = TrackedInput {
        port,
        held,
        permit: &permit,
    };
    assert!(!input.key_action(KeyPhase::Press, "s", vec![Modifier::Control]));
    let refused = backend.release_held_inputs(TAB, 1).unwrap();
    assert!(!refused.held_inputs_released);
    assert!(!session(backend).held.lock().is_empty());
    signal(backend, libc::SIGCONT);
    // An active session gets the release from the next poll.
    backend.poll(false);
    assert!(session(backend).held.lock().is_empty());

    act(backend, false, press("w")).unwrap();
    let presses = client.key_presses(2);
    assert_eq!(
        presses,
        [(client.code("Control"), 0), (client.code("w"), 0)]
    );
    assert_eq!(client.keys_down(), 0);
}

#[test]
fn an_idle_sway_desktop_sends_no_picture_and_each_change_sends_one() {
    let Some((mut fixture, directory)) = sway_fixture(Some(MediaStreamConfig {
        enable_still_patches: true,
        ..jpeg_viewer()
    })) else {
        return;
    };
    let backend = &mut fixture.0;
    // The first pictures follow the start of the desktop.
    settle(backend);
    let events = watch(backend, 60);
    assert_eq!(videos(&events), 0);
    assert!(
        events.len() <= 1,
        "at most one still patch: {}",
        events.len()
    );

    let Some(client) = sway_client(backend, directory.path()) else {
        return;
    };
    for color in [BLUE, RED] {
        client.open((0, 0, 200, 200), color, ("notes", "Notes"));
        assert!(settle(backend) > 0);
        assert!(
            (0..10).any(|_| settle(backend) == 0),
            "the desktop still sends pictures"
        );
    }
}

#[test]
fn a_sway_desktop_without_a_window_list_stops_and_an_ended_one_starts_again() {
    let Some((mut fixture, _directory)) = sway_fixture(Some(jpeg_viewer())) else {
        return;
    };
    let backend = &mut fixture.0;
    settle(backend);
    let socket = session(backend)
        .isolated
        .as_mut()
        .unwrap()
        .plan
        .sway_socket
        .replace("/nonexistent/sway.sock".into());
    for kind in ["windows", "screenshot", "ocr"] {
        let error = inspect(backend, kind).unwrap_err();
        assert_eq!(error.reason, RpcErrorReason::ComputerHostPaused, "{kind}");
    }
    assert!(act(backend, false, action("click", 5.0, 5.0)).is_err());
    act(backend, false, action("mouse_up", 5.0, 5.0)).unwrap();
    configure(backend, "", None);
    session(backend).waiting = super::WaitingConsumers::ALL;
    std::thread::sleep(Duration::from_millis(40));
    let lost = ComputerBlockedReason::SessionAuthorityLost as i32;
    assert_eq!(authority(&backend.poll(true)), [(lost, false)]);
    assert_eq!(
        authority(&backend.poll(true)),
        [],
        "the list is still absent"
    );
    session(backend).isolated.as_mut().unwrap().plan.sway_socket = socket;
    assert_eq!(authority(&backend.poll(true)), [(0, true)]);

    let session = session(backend);
    session.core = SessionCore::new(TAB, 1, None);
    session.isolated.as_mut().unwrap().reap();
    assert_eq!(authority(&backend.poll(true)), [(lost, false)]);
    assert_eq!(authority(&backend.poll(true)), [(0, true)]);
}

/// Runs a program that copies `text` as the type `kind`, and that then serves the clipboard.
fn copy(program: &mut std::process::Command, text: &str) {
    use std::process::Stdio;
    program.stdout(Stdio::null()).stderr(Stdio::null());
    let copied = crate::process::run_with_limit(program, Some(text.into()), Duration::from_secs(5));
    assert!(copied.unwrap().status.success());
    std::thread::sleep(Duration::from_millis(100));
}

fn clipboard(backend: &mut LinuxBackend) -> Result<String, BackendError> {
    let session_generation = backend.sessions[TAB].core.generation();
    backend
        .inspected(InspectRequest {
            tab_id: TAB.into(),
            session_generation,
            req: Some(replies::request(query("clipboard", "", false))),
        })
        .map(|reply| match replies::result(reply) {
            InspectResult::Clipboard(text) => text,
            other => panic!("{other:?}"),
        })
}

#[test]
fn a_secret_on_the_clipboard_of_an_x11_desktop_is_refused() {
    let Some((mut fixture, _client)) = x11_fixture(None) else {
        return;
    };
    if program("xclip").is_none() {
        return;
    }
    let backend = &mut fixture.0;
    assert_eq!(clipboard(backend).unwrap(), "");
    let display = backend.sessions[TAB].active_display_id.clone();
    let server = backend.sessions[TAB]
        .isolated
        .as_ref()
        .unwrap()
        .x11_server()
        .unwrap();
    let xclip = |kind: &str| {
        let mut xclip = std::process::Command::new("xclip");
        xclip
            .args(["-i", "-selection", "clipboard", "-t", kind])
            .env("DISPLAY", &display)
            .env("XAUTHORITY", &server.authority_file);
        xclip
    };
    copy(&mut xclip("UTF8_STRING"), "héllo");
    assert_eq!(clipboard(backend).unwrap(), "héllo");
    copy(&mut xclip("x-kde-passwordManagerHint"), "secret");
    let error = clipboard(backend).unwrap_err();
    assert_eq!(error.reason, RpcErrorReason::ComputerHostPaused);
}

#[test]
fn a_secret_and_an_image_on_the_clipboard_of_a_sway_desktop_give_no_text() {
    let Some((mut fixture, _directory)) = sway_fixture(None) else {
        return;
    };
    if program("wl-copy").is_none() {
        return;
    }
    let backend = &mut fixture.0;
    assert_eq!(clipboard(backend).unwrap(), "");
    let env = backend.sessions[TAB]
        .isolated
        .as_ref()
        .unwrap()
        .plan
        .env
        .clone();
    let wl_copy = |kind: &str| {
        let mut wl_copy = std::process::Command::new("wl-copy");
        wl_copy.args(["--type", kind]).envs(&env);
        wl_copy
    };
    copy(&mut wl_copy("text/plain"), "héllo");
    assert_eq!(clipboard(backend).unwrap(), "héllo");
    copy(&mut wl_copy("image/png"), "PNG");
    assert_eq!(clipboard(backend).unwrap(), "");
    copy(&mut wl_copy("x-kde-passwordManagerHint"), "secret");
    let error = clipboard(backend).unwrap_err();
    assert_eq!(error.reason, RpcErrorReason::ComputerHostPaused);
}

pub(super) fn press(key: &str) -> ComputerAction {
    chord("press", key)
}

const SHIFT: u16 = 1;
const CONTROL: u16 = 1 << 2;

#[test]
fn a_symbol_arrives_with_shift_and_a_letter_without_it() {
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let window = client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    client.listen(window);
    client.focus(window);
    for key in ["+", "?", "Ctrl+A", "PageUp", "F5"] {
        act(backend, false, press(key)).unwrap();
    }
    // The modifiers arrive as keys also.
    let presses = client.key_presses(8);
    for (key, modifiers) in [
        ("+", SHIFT),
        ("?", SHIFT),
        ("a", CONTROL),
        ("PageUp", 0),
        ("F5", 0),
    ] {
        assert!(
            presses.contains(&(client.code(key), modifiers)),
            "{key}: {presses:?}"
        );
    }
    assert_eq!(client.keys_down(), 0);
    let error = act(backend, false, press("NoSuchKey")).unwrap_err();
    assert_eq!(error.code, 3);
    act(backend, false, press("é")).unwrap();
    assert_eq!(client.key_presses(1).len(), 1);
}

#[test]
fn the_end_of_the_login_stops_the_input_of_a_text_and_no_key_stays_down() {
    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    assert_eq!(fixture.poll(), []);
    let login = fixture.login.clone();
    let end = std::thread::spawn(move || {
        std::thread::sleep(Duration::from_millis(300));
        login.show_session("user");
        Instant::now()
    });
    let text = samples::text(&"abcdefgh".repeat(10_000));
    let error = act(&mut fixture.x11.0, false, text).unwrap_err();
    let ended = Instant::now();
    assert!(ended - end.join().unwrap() < Duration::from_secs(1));
    assert_eq!(error.reason, RpcErrorReason::ComputerAwaitingHandback);
    let typed = error.typed_characters;
    assert!(typed > 0 && typed < 80_000, "{typed}");
    assert_eq!(fixture.client.keys_down(), 0);
    let lost = ComputerBlockedReason::SessionAuthorityLost as i32;
    assert_eq!(fixture.poll(), [(lost, false)]);
}

/// Lets the next poll end the control of the session, as a change of its displays does.
pub(super) fn change_displays(backend: &mut LinuxBackend) {
    let x11 = session(backend).x11.as_mut().unwrap();
    x11.pretend_size(1, 1);
}

/// Checks the end of an action or of a query, in which a poll paused the session.
pub(super) fn check_pause_meanwhile(error: &BackendError, events: &[BackendEvent]) {
    assert_eq!(error.reason, RpcErrorReason::ComputerAwaitingHandback);
    let lost = ComputerBlockedReason::SessionAuthorityLost as i32;
    assert_eq!(authority(events).first(), Some(&(lost, false)));
}

/// The release comes directly after the shortcut, and a key after it would stay down.
#[test]
fn a_part_of_a_text_presses_no_key_after_the_stop_shortcut() {
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let notes = client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    client.listen(notes);
    let backend = &mut fixture.0;
    act(backend, false, action("click", 40.0, 40.0)).unwrap();
    client.events_until((BUTTON_RELEASE, 40, 40));
    let stop = crate::stop::StopSignal::new();
    let permit = InputPermit::until_stop(stop.permit());
    stop.press();
    let LinuxSession { x11, held, .. } = session(backend);
    let typed = x11.as_mut().unwrap().type_part(&permit, held, "abc");
    assert_eq!(typed, Ok(0));
    client.sync();
    let event = client.connection.poll_event();
    assert!(event.is_none(), "no key reached the application");
}

#[test]
fn a_pause_in_the_middle_of_a_long_text_stops_it_after_the_present_part() {
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let permit = session(backend).core.authorize_input(1).unwrap();
    change_displays(backend);
    let text = "a".repeat(500);
    let (typed, events) = polled_each(Duration::ZERO, |meanwhile| {
        backend.type_text(TAB, &permit, &text, Duration::from_secs(10), meanwhile)
    });
    let error = typed.unwrap_err();
    check_pause_meanwhile(&error, &events);
    assert_eq!(error.typed_characters, 50);
    assert_eq!(client.keys_down(), 0);
}

#[test]
fn a_pause_during_the_wait_for_a_window_ends_the_wait() {
    let Some((mut fixture, _client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let permit = session(backend).core.authorize_input(1).unwrap();
    change_displays(backend);
    let program = ["sleep", "60"].map(String::from);
    let started = Instant::now();
    let (result, events) = polled_each(Duration::ZERO, |meanwhile| {
        backend.run_program(TAB, &permit, &program, meanwhile)
    });
    check_pause_meanwhile(&result.unwrap_err(), &events);
    // The program opens no window, so an unchanged session waits for 2 seconds.
    assert!(started.elapsed() < Duration::from_secs(1));
}

#[test]
fn a_text_ends_before_the_worker_stops_waiting_for_it() {
    let Some((mut fixture, _client)) = x11_fixture(None) else {
        return;
    };
    let text = "ä".repeat(250);
    let mut type_within = |limit| {
        let permit = InputPermit::for_test();
        without_polls(|meanwhile| fixture.0.type_text(TAB, &permit, &text, limit, meanwhile))
    };
    assert_eq!(type_within(Duration::from_secs(10)), Ok(()));
    let error = type_within(Duration::ZERO).unwrap_err();
    assert_eq!(error.code, 3);
    assert_eq!(error.typed_characters, 50);
    assert!(
        !error.message.contains("50"),
        "the Worker states the number: {}",
        error.message
    );
}

#[test]
fn a_display_beside_another_one_is_captured_alone() {
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    client.open((400, 100, 240, 200), RED, ("notes", "Notes"));
    let backend = &mut fixture.0;
    let mut right = backend.sessions[TAB].displays[0].clone();
    right.display_id = "right".into();
    (right.origin_x, right.origin_y) = (400, 90);
    (right.physical_width, right.physical_height) = (240, 201);
    (right.logical_width, right.logical_height) = (240.0, 201.0);
    let mut outside = right.clone();
    outside.origin_x = 500;
    session(backend).displays.push(right.clone());
    configure(backend, "right", None);
    let pixel = screenshot(backend);
    assert_eq!(
        (pixel(0, 0), pixel(0, 10), pixel(239, 200)),
        (BLUE, RED, RED)
    );
    let area = Area::of_display(&right).unwrap();
    let x11 = session(backend).x11.as_mut().unwrap();
    let copy = x11.capture_without_shared_memory(area).unwrap();
    assert_eq!(x11.capture_shared_frame(area).unwrap(), copy);
    assert!(
        x11.capture_rgba(&CapturePermit::for_test(), &outside)
            .is_none(),
        "the server refuses the area"
    );
    assert!(!x11.is_lost());
}

/// Changes the arrangement of the monitors, and expects the end of the session. The size of the
/// screen stays the same.
fn check_new_arrangement(backend: &mut LinuxBackend) {
    assert_eq!(authority(&backend.poll(false)), []);
    let isolated = backend.sessions[TAB].isolated.as_ref().unwrap();
    let arranged = std::process::Command::new("xrandr")
        .args(["--setmonitor", "left", "320/0x480/0+0+0", "none"])
        .env("DISPLAY", &backend.sessions[TAB].active_display_id)
        .env("XAUTHORITY", isolated.x11_server().unwrap().authority_file)
        .status()
        .unwrap();
    assert!(arranged.success());
    let lost = ComputerBlockedReason::SessionAuthorityLost as i32;
    assert_eq!(authority(&backend.poll(false)), [(lost, false)]);
}

#[test]
fn a_new_arrangement_of_the_monitors_ends_the_session() {
    if program("xrandr").is_none() {
        return;
    }
    if let Some((mut fixture, _client)) = x11_fixture(None) {
        check_new_arrangement(&mut fixture.0);
    }
    if let Some(mut fixture) = PhysicalFixture::start() {
        check_new_arrangement(&mut fixture.x11.0);
    }
}

#[test]
fn a_new_viewer_gets_the_cursor_without_a_motion() {
    let config = MediaStreamConfig {
        separate_cursor: true,
        ..jpeg_viewer()
    };
    let Some((mut fixture, _client)) = x11_fixture(Some(config.clone())) else {
        return;
    };
    let backend = &mut fixture.0;
    assert_eq!(cursors(&watch(backend, 2)).len(), 1);
    assert_eq!(cursors(&watch(backend, 2)).len(), 0);
    backend
        .start_session(StartSessionRequest {
            tab_id: TAB.into(),
            mode: ComputerSessionMode::Virtual as i32,
            session_generation: 2,
            ..Default::default()
        })
        .unwrap();
    configure(backend, "", Some(config));
    let cursor = cursors(&watch(backend, 2)).pop().unwrap();
    assert!(
        !cursor.rgba.is_empty(),
        "the new viewer has no picture of it"
    );
}

fn cursors(events: &[BackendEvent]) -> Vec<crate::proto::leapmux::v1::MediaCursorUpdate> {
    events
        .iter()
        .filter_map(|event| match event {
            BackendEvent::MediaPacket(event) => match event.packet.as_ref()?.packet.as_ref()? {
                Packet::Cursor(cursor) => Some(cursor.clone()),
                _ => None,
            },
            _ => None,
        })
        .collect()
}

#[test]
fn a_small_viewer_beside_a_large_one_gets_a_still_patch() {
    let Some((mut fixture, _client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let viewer = |max_width, max_height| MediaStreamConfig {
        max_width,
        max_height,
        enable_still_patches: true,
        ..jpeg_viewer()
    };
    backend
        .update_stream_config(UpdateStreamConfigRequest {
            tab_id: TAB.into(),
            session_generation: 1,
            stream_config: Some(viewer(640, 480)),
            low_tier_config: Some(viewer(320, 240)),
            ..Default::default()
        })
        .unwrap();
    let mut patches = Vec::new();
    for _ in 0..30 {
        for event in backend.poll(true) {
            let BackendEvent::MediaPacket(event) = event else {
                continue;
            };
            if let Some(Packet::StillPatch(patch)) = event.packet.and_then(|p| p.packet) {
                patches.push((event.low_tier, patch.width, patch.height));
            }
        }
        std::thread::sleep(Duration::from_millis(16));
    }
    patches.sort_unstable();
    assert_eq!(patches, [(false, 640, 480), (true, 320, 240)]);
}

#[test]
fn a_recording_has_a_keyframe_after_the_requested_time_and_at_most_thirty_pictures_each_second() {
    let Some(library) = openh264_library() else {
        return;
    };
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    backend.set_openh264_path(library).unwrap();
    backend
        .start_recording_encoder(StartRecordingEncoderRequest {
            tab_id: TAB.into(),
            session_generation: 1,
            recording_id: "recording".into(),
            keyframe_interval_ms: 300,
        })
        .unwrap();
    let blinking = client.open((0, 0, 20, 20), BLUE, ("notes", "Notes"));
    let started = Instant::now();
    let (mut pictures, mut keyframes) = (0, 0);
    let mut is_visible = true;
    while started.elapsed() < Duration::from_millis(1_000) {
        // Each poll finds a change.
        if is_visible {
            client.unmap(blinking);
        } else {
            client.map(blinking);
        }
        is_visible = !is_visible;
        for event in backend.poll(true) {
            let BackendEvent::RecordingChunk(chunk) = event else {
                continue;
            };
            pictures += 1;
            let Some(Packet::Video(video)) = chunk.packet.and_then(|p| p.packet) else {
                panic!("the recording has an encoder")
            };
            assert_eq!(video.keyframe, !chunk.still_image.is_empty());
            keyframes += i32::from(video.keyframe);
        }
        std::thread::sleep(Duration::from_millis(5));
    }
    // A slow host takes fewer pictures.
    assert!((8..=32).contains(&pictures), "{pictures}");
    assert!((3..=4).contains(&keyframes), "{keyframes}");
}

#[test]
fn a_recording_has_the_change_directly_before_its_stop() {
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    backend
        .start_recording_encoder(StartRecordingEncoderRequest {
            tab_id: TAB.into(),
            session_generation: 1,
            recording_id: "recording".into(),
            ..Default::default()
        })
        .unwrap();
    let stop = |backend: &mut LinuxBackend, recording_id: &str| {
        backend
            .stop_recording_encoder(StopRecordingEncoderRequest {
                tab_id: TAB.into(),
                recording_id: recording_id.into(),
            })
            .unwrap();
    };
    let colors = |events: Vec<BackendEvent>| -> Vec<bool> {
        let pictures = events.into_iter().filter_map(|event| match event {
            BackendEvent::RecordingChunk(chunk) => Some(chunk.still_image),
            _ => None,
        });
        // This backend has no encoder, so each picture is a JPEG picture.
        let is_blue = |jpeg: Vec<u8>| {
            let (rgba, ..) = crate::platform::media::decode_jpeg_to_rgba(&jpeg).unwrap();
            rgba[0] < 50 && rgba[2] > 200
        };
        pictures.map(is_blue).collect()
    };
    assert_eq!(colors(backend.poll(true)), [false]);
    client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    // The frame rate of the recording permits no second picture now, also on a slow host.
    let recording = session(backend).recording.as_mut().unwrap();
    assert!(recording
        .pace
        .takes(Instant::now() + Duration::from_secs(60)));
    assert_eq!(colors(backend.poll(true)), [] as [bool; 0]);
    stop(backend, "another recording");
    assert!(session(backend).recording.is_some());
    stop(backend, "recording");
    assert_eq!(colors(backend.drain_events()), [true]);
    assert!(session(backend).recording.is_none());
    stop(backend, "recording");
    assert_eq!(colors(backend.poll(true)), [] as [bool; 0]);
}

#[test]
fn a_short_wait_of_the_transport_keeps_the_sound_program() {
    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    let backend = &mut fixture.x11.0;
    let session = session(backend);
    session.audio_enabled = true;
    session.core.configure(&jpeg_viewer());
    session.tried_desktop_audio = true;
    session.desktop_audio = Some(
        super::audio::DesktopAudio::read_from(
            std::process::Command::new("/bin/sh").args(["-c", "exec cat /dev/zero"]),
        )
        .unwrap(),
    );
    std::thread::sleep(Duration::from_millis(100));
    assert!(sounds(&backend.poll(true)) > 0);
    let program = |backend: &LinuxBackend| {
        let audio = backend.sessions[TAB].desktop_audio.as_ref();
        audio.map(super::audio::DesktopAudio::process_id)
    };
    let before = program(backend);
    assert!(before.is_some());
    assert_eq!(sounds(&backend.poll(false)), 0);
    std::thread::sleep(Duration::from_millis(50));
    assert!(sounds(&backend.poll(true)) > 0);
    assert_eq!(program(backend), before);
}

/// An indicator on a private X server, with an application below it.
fn indicator_fixture() -> Option<(XvfbBackendFixture, Client, hud::LinuxHudOverlay)> {
    let (fixture, client) = x11_fixture(None)?;
    let session = &fixture.0.sessions[TAB];
    let cookie = session.isolated.as_ref()?.x11_server()?.cookie;
    let window = client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    client.listen(window);
    let mut hud = hud::LinuxHudOverlay::new(crate::backend::PanicHotkey::default());
    hud.attach_x11_display(
        &session.active_display_id,
        Some(&cookie),
        &session.displays[0],
    );
    assert!(hud.has_native_x11_window());
    hud.apply(&UpdateOverlayRequest {
        active_control: true,
        controller_label: "Agent".into(),
        ..Default::default()
    });
    assert!(!hud.is_missing());
    Some((fixture, client, hud))
}

/// The number of the pixels with the color of the text in the area of the indicator.
fn text_pixels(backend: &mut LinuxBackend, left: u32, top: u32) -> usize {
    use crate::platform::indicator::theme;
    // Count both weights above half coverage. The accent and the test windows
    // each have at least one channel below this threshold.
    let threshold = theme::BACKGROUND[0].midpoint(theme::FOREGROUND[0]);
    let pixel = screenshot(backend);
    (0..300)
        .flat_map(|x| (0..30).map(move |y| (left + x, top + y)))
        .filter(|&(x, y)| pixel(x, y)[..3].iter().all(|&c| c > threshold))
        .count()
}

#[test]
fn the_indicator_passes_a_click_to_the_application_below_it() {
    let Some((mut fixture, client, _hud)) = indicator_fixture() else {
        return;
    };
    let backend = &mut fixture.0;
    let list = windows(backend);
    assert_eq!(list.len(), 1);
    assert_eq!(window_titles(backend).len(), 1);
    for (x, y) in [
        (320, 22),
        (0, 0),
        (639, 479),
        (0, 240),
        (320, 479),
        (639, 240),
    ] {
        let point = (f64::from(x), f64::from(y));
        assert_eq!(application_at(&list, point).unwrap().info.app_name, "Notes");
        act(backend, false, action("click", point.0, point.1)).unwrap();
        client.events_until((BUTTON_PRESS, x, y));
    }
}

#[test]
fn the_indicator_stays_on_top_and_complete_and_follows_the_display() {
    let Some((mut fixture, client, mut hud)) = indicator_fixture() else {
        return;
    };
    let backend = &mut fixture.0;
    let (left, top) = (140, 8);
    let complete = text_pixels(backend, left, top);
    assert!(complete > 100, "{complete}");

    let cover = client.window((0, 0, 640, 60), RED, true);
    client.set_class(cover, "notes", "Notes");
    client.map(cover);
    assert_eq!(text_pixels(backend, left, top), 0);
    hud.poll();
    assert_eq!(
        text_pixels(backend, left, top),
        0,
        "it does not fight at each poll"
    );
    std::thread::sleep(Duration::from_millis(520));
    hud.poll();
    // The server reports the exposed area after the window is on top again.
    client.sync();
    hud.poll();
    client.sync();
    assert_eq!(text_pixels(backend, left, top), complete);

    let mut right = backend.sessions[TAB].displays[0].clone();
    (right.origin_x, right.origin_y, right.physical_width) = (200, 200, 440);
    hud.move_to(&right);
    client.sync();
    client.unmap(cover);
    hud.poll();
    client.sync();
    assert_eq!(text_pixels(backend, left, top), 0);
    assert_eq!(text_pixels(backend, 240, 208), complete);
    hud.hide();
    client.sync();
    assert_eq!(text_pixels(backend, 240, 208), 0);
}

/// An actual application under the indicator, including its first row of controls.
#[test]
fn the_indicator_is_absent_from_application_and_element_searches() {
    const FORM: &str = r#"
import gi
gi.require_version("Gtk", "3.0")
from gi.repository import Gtk, GLib
GLib.set_prgname("address")
window = Gtk.Window(title="Address")
window.set_default_size(640, 480)
row = Gtk.Box()
field = Gtk.Entry()
field.get_accessible().set_name("City")
button = Gtk.Button(label="Save")
button.connect("clicked", lambda _: window.set_title("Saved " + field.get_text()))
row.pack_start(field, True, True, 0)
row.pack_start(button, True, True, 0)
box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL)
box.pack_start(row, False, False, 0)
window.add(box)
window.show_all()
Gtk.main()
"#;
    let Some(python) = super::test_requirements::python_module("gi") else {
        return;
    };
    let Some((mut fixture, client, mut hud)) = indicator_fixture() else {
        return;
    };
    let backend = &mut fixture.0;
    act(
        backend,
        false,
        samples::run(&[python.to_str().unwrap(), "-c", FORM]),
    )
    .unwrap();
    let address = client.find("address").unwrap();
    client.focus(address);
    std::thread::sleep(Duration::from_millis(520));
    hud.poll();
    assert!(!hud.is_missing());
    hud.poll();
    assert_eq!(
        client.connection.input_focus().wait().unwrap().focus,
        address
    );
    let apps = windows(backend);
    assert_eq!(apps.len(), 2);
    assert_eq!(apps[0].info.title, "Address");
    // Xvfb has no window manager for wmctrl. Check which window app_focus selects.
    let selected =
        super::find_window(&apps, |window| window.app_id == apps[0].info.app_id).unwrap();
    assert_eq!(selected.window_id, format!("0x{address:08x}"));
    assert!(super::find_window(&apps, |window| window.app_name == "LeapMux").is_err());
    let find = |backend: &mut LinuxBackend, name: &str| {
        let deadline = Instant::now() + Duration::from_secs(10);
        loop {
            let snapshot = inspect(backend, "snapshot").unwrap();
            let snapshot = replies::snapshot(&snapshot);
            assert!(!snapshot.text.contains("LeapMux"));
            if let Some(element) = snapshot.elements.iter().find(|e| e.name == name) {
                return samples::by_ref(&element.ref_id);
            }
            assert!(Instant::now() < deadline, "{snapshot:?}");
            std::thread::sleep(Duration::from_millis(50));
        }
    };
    let field = find(backend, "City");
    act(backend, false, samples::fill(field, "Seoul")).unwrap();
    let button = find(backend, "Save");
    act(backend, false, samples::action("click", button)).unwrap();
    wait_until("the application saved the city", || {
        window_titles(backend).contains(&"Saved Seoul".to_owned())
    });
}

/// Mutter does not draw the X11 border of a window without a window manager.
#[test]
fn the_border_of_the_indicator_is_a_part_of_its_content() {
    use crate::platform::indicator::theme;
    let Some((mut fixture, client, mut hud)) = indicator_fixture() else {
        return;
    };
    let indicator = client.find("leapmux-computer-use").unwrap();
    let geometry = client.connection.geometry(indicator).wait().unwrap();
    assert_eq!(geometry.border_width, 0);
    assert_eq!(
        (geometry.x, geometry.y, geometry.width, geometry.height),
        (0, 0, 640, 480)
    );
    for (private_entry, [r, g, b]) in [(false, theme::PRIMARY), (true, theme::WARNING)] {
        hud.apply(&UpdateOverlayRequest {
            active_control: true,
            private_entry,
            controller_label: "Agent".into(),
            ..Default::default()
        });
        client.sync();
        let pixel = screenshot(&mut fixture.0);
        for (x, y) in [
            (0, 0),
            (639, 0),
            (0, 479),
            (639, 479),
            (2, 240),
            (320, 477),
            (637, 240),
            (320, 2),
        ] {
            assert_eq!(pixel(x, y), [r, g, b, 255], "({x},{y})");
        }
        for (x, y) in [
            (3, 3),
            (320, 7),
            (320, 36),
            (320, 476),
            (636, 240),
            (3, 240),
        ] {
            assert_eq!(pixel(x, y), BLUE, "({x},{y})");
        }
        assert!((0..320).any(|x| pixel(x, 22) == [r, g, b, 255] && x > 3));
    }
}

#[test]
fn an_idle_indicator_adds_no_picture_to_the_view_or_the_recording() {
    let Some((mut fixture, _client, hud)) = indicator_fixture() else {
        return;
    };
    let backend = &mut fixture.0;
    session(backend).hud = Some(hud);
    configure(backend, "", Some(jpeg_viewer()));
    backend
        .start_recording_encoder(StartRecordingEncoderRequest {
            tab_id: TAB.into(),
            session_generation: 1,
            recording_id: "recording".into(),
            ..Default::default()
        })
        .unwrap();
    let pictures = |backend: &mut LinuxBackend, polls| {
        let events = watch(backend, polls);
        (videos(&events), recorded(&events))
    };
    assert_eq!(pictures(backend, 6), (1, 1));
    // A repeated request and a periodic raise must leave the desktop at rest.
    let overlay = |label: &str| UpdateOverlayRequest {
        tab_id: TAB.into(),
        session_generation: 1,
        controller_label: label.into(),
        active_control: true,
        ..Default::default()
    };
    backend.update_overlay(overlay("Agent")).unwrap();
    assert_eq!(pictures(backend, 32), (0, 0));
    backend.update_overlay(overlay("Viewer")).unwrap();
    assert_eq!(pictures(backend, 6), (1, 1));
}

#[test]
fn the_indicator_uses_the_x11_font_resolution_and_the_selected_work_area() {
    use crate::platform::indicator::theme;
    let Some((mut fixture, client, mut hud)) = indicator_fixture() else {
        return;
    };
    let root = client.root();
    client.set_values(root, "_NET_CURRENT_DESKTOP", &[1]);
    client.set_values(root, "_NET_WORKAREA", &[0, 0, 640, 480, 0, 24, 640, 456]);
    client.set_text(root, "RESOURCE_MANAGER", "Xft.dpi:\t144\n");
    client.sync();
    hud.move_to(&fixture.0.sessions[TAB].displays[0]);
    assert!(!hud.is_missing());
    let pixel = screenshot(&mut fixture.0);
    let [r, g, b] = theme::PRIMARY;
    assert_eq!(pixel(4, 240), [r, g, b, 255]);
    assert_eq!(pixel(5, 240), BLUE);
    // The second desktop has a 24-pixel panel, plus 12 pixels of clearance at 150%.
    assert_eq!(pixel(320, 35), BLUE);
    assert_ne!(pixel(320, 36), BLUE);
    assert_ne!(pixel(320, 77), BLUE);
    assert_eq!(pixel(320, 78), BLUE);
}

#[test]
fn a_sway_that_does_not_start_gives_its_place_to_xvfb() {
    let Some(xvfb) = program("Xvfb") else {
        return;
    };
    let parent = tempfile::tempdir().unwrap();
    let mut backend =
        LinuxBackend::new_isolated_for_test(session::LinuxAuthoritySnapshot::default());
    let compositors = vec![
        (
            VirtualCompositorKind::SwayHeadless,
            PathBuf::from("/bin/false"),
        ),
        (VirtualCompositorKind::Xvfb, xvfb),
    ];
    let (desktop, x11) = backend
        .start_virtual_desktop(compositors.clone(), "tab", parent.path(), (640, 480))
        .unwrap();
    assert_eq!(desktop.plan.kind, VirtualCompositorKind::Xvfb);
    drop(x11);
    drop(desktop);
    let diagnostics = backend.availability().diagnostics;
    assert!(
        diagnostics
            .iter()
            .any(|text| text.starts_with("sway did not start: Sway exited")),
        "{diagnostics:?}"
    );
    let error = backend
        .start_virtual_desktop(compositors[..1].to_vec(), "tab", parent.path(), (640, 480))
        .err()
        .unwrap();
    assert!(
        error.message.contains("sway did not start"),
        "{}",
        error.message
    );
    assert_eq!(std::fs::read_dir(parent.path()).unwrap().count(), 0);
}

/// Sway gives the focus to a new window after the window is visible.
fn wait_for_focus(client: &Client, window: u32) {
    let deadline = Instant::now() + Duration::from_secs(5);
    while client.connection.input_focus().wait().unwrap().focus != window {
        assert!(Instant::now() < deadline);
        std::thread::sleep(Duration::from_millis(10));
    }
}

#[test]
fn each_key_and_each_character_reaches_an_application_on_sway() {
    let Some((mut fixture, directory)) = sway_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let Some(client) = sway_client(backend, directory.path()) else {
        return;
    };
    let window = client.open((0, 0, 200, 200), BLUE, ("notes", "Notes"));
    client.listen(window);
    wait_for_windows(backend, 1);
    wait_for_focus(&client, window);
    let letters = ["a", "b", "c", "d", "e", "f", "g", "h", "i", "j"];
    for key in letters {
        act(backend, false, press(key)).unwrap();
        std::thread::sleep(Duration::from_millis(20));
    }
    let received: Vec<_> = client
        .key_presses(10)
        .iter()
        .map(|(code, _)| *code)
        .collect();
    assert_eq!(received, letters.map(|key| client.code(key)));

    // A key can stay down, and each symbol has its modifiers.
    let hold = |kind: &str| key(kind, "Control");
    act(backend, false, hold("key_down")).unwrap();
    act(backend, false, press("c")).unwrap();
    act(backend, false, action("click", 300.0, 200.0)).unwrap();
    act(backend, false, hold("key_up")).unwrap();
    act(backend, false, press("+")).unwrap();
    let presses = client.key_presses(4);
    assert!(
        presses.contains(&(client.code("c"), CONTROL)),
        "{presses:?}"
    );
    assert!(presses.contains(&(client.code("+"), SHIFT)), "{presses:?}");
    act(backend, false, hold("key_down")).unwrap();
    let reply = backend.release_held_inputs(TAB, 1).unwrap();
    assert!(reply.held_inputs_released);
    client.key_presses(1);
    assert_eq!(client.keys_down(), 0);

    let text = "Grüße, мир! ".repeat(40);
    act(backend, false, samples::text(&text)).unwrap();
    let shifts = [client.code("Shift")];
    let count = text.chars().count();
    let expected: Vec<_> = text
        .chars()
        .map(|character| {
            let symbol = super::keys::character_symbol(character).unwrap();
            client.connection.key(symbol).unwrap().code
        })
        .collect();
    let mut received = Vec::new();
    while received.len() < count {
        let more = client.key_presses(1);
        assert!(!more.is_empty(), "{} of {count} characters", received.len());
        received.extend(
            more.iter()
                .map(|(code, _)| *code)
                .filter(|code| !shifts.contains(code)),
        );
    }
    assert_eq!(received, expected);
}

#[test]
fn a_window_action_on_sway_does_what_it_reports() {
    let Some((mut fixture, directory)) = sway_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let Some(client) = sway_client(backend, directory.path()) else {
        return;
    };
    client.open((0, 0, 200, 200), BLUE, ("notes", "Notes"));
    // The application drew its first size, so it replaces no later one with it.
    wait_for_pixels(backend, &[((780, 580), BLUE)]);
    let id = wait_for_windows(backend, 1)[0].info.window_id.clone();
    let window_action = |kind: &str, x, y| samples::window(kind, &id, x, y);
    act(backend, false, window_action("window_resize", 320.0, 240.0)).unwrap();
    act(backend, false, window_action("window_move", 40.0, 60.0)).unwrap();
    let area = ComputerRect {
        x: 40.0,
        y: 60.0,
        width: 320.0,
        height: 240.0,
    };
    let deadline = Instant::now() + Duration::from_secs(5);
    loop {
        let window = windows(backend).remove(0);
        // A floating window has no title bar.
        if (window.info.bounds, window.content) == (Some(area), Some(area)) {
            break;
        }
        assert!(Instant::now() < deadline, "{window:?}");
        std::thread::sleep(Duration::from_millis(10));
    }
    // Sway limits the size of a floating window and still reports a success.
    let error = act(
        backend,
        false,
        window_action("window_resize", 9_000.0, 9_000.0),
    );
    assert_eq!(
        error.unwrap_err().reason,
        RpcErrorReason::ComputerUnavailable
    );
}

#[test]
fn a_viewer_of_a_sway_desktop_sees_one_pointer() {
    let Some((mut fixture, _directory)) = sway_fixture(Some(MediaStreamConfig {
        separate_cursor: true,
        ..jpeg_viewer()
    })) else {
        return;
    };
    let backend = &mut fixture.0;
    act(backend, false, action("move", 70.0, 90.0)).unwrap();
    assert_eq!(cursors(&watch(backend, 2)), []);
    // The picture itself holds the pointer.
    let pixel = screenshot(backend);
    let desktop = pixel(400, 500);
    let has_pointer = (70..86)
        .flat_map(|x| (90..106).map(move |y| (x, y)))
        .any(|(x, y)| pixel(x, y) != desktop);
    assert!(has_pointer);
}

#[test]
fn an_open_password_manager_is_visible_and_usable() {
    let check = |backend: &mut LinuxBackend, client: &Client, window: u32, point: (i16, i16)| {
        client.listen(window);
        // The point is not below the pointer.
        let pixel = (point.0 as u32 - 20, point.1 as u32);
        wait_for_pixels(backend, &[(pixel, RED)]);
        let (x, y) = (f64::from(point.0), f64::from(point.1));
        act(backend, false, action("click", x, y)).unwrap();
        client.events_until((BUTTON_PRESS, point.0, point.1));
        client.focus(window);
        act(backend, false, press("a")).unwrap();
        assert_eq!(client.key_presses(1), [(client.code("a"), 0)]);
        let titles = window_titles(backend);
        assert!(titles.contains(&"Master password".into()), "{titles:?}");
    };
    let vault = |client: &Client| {
        let vault = client.window((300, 200, 100, 80), RED, false);
        client.set_class(vault, "keepassxc", "KeePassXC");
        client.set_text(vault, "WM_NAME", "Master password");
        client.map(vault);
        vault
    };
    if let Some((mut fixture, client)) = x11_fixture(None) {
        let window = vault(&client);
        check(&mut fixture.0, &client, window, (350, 240));
    }
    let Some((mut fixture, directory)) = sway_fixture(None) else {
        return;
    };
    let Some(client) = sway_client(&fixture.0, directory.path()) else {
        return;
    };
    let window = vault(&client);
    check(&mut fixture.0, &client, window, (500, 400));
}

/// Xwayland starts without a key, and it accepts only the user that started it.
#[test]
fn the_x_server_of_a_sway_desktop_refuses_another_user() {
    use std::os::unix::process::CommandExt;

    // SAFETY: The call has no precondition and cannot fail.
    let is_root = unsafe { libc::getuid() } == 0;
    if !is_root || program("xrandr").is_none() {
        // Only root can start a program of another user.
        return;
    }
    let Some((fixture, directory)) = sway_fixture(None) else {
        return;
    };
    let Some(_client) = sway_client(&fixture.0, directory.path()) else {
        return;
    };
    let display = std::fs::read_to_string(directory.path().join("display")).unwrap();
    let connects = |user: u32| {
        std::process::Command::new("xrandr")
            .env("DISPLAY", &display)
            .uid(user)
            .stdout(std::process::Stdio::null())
            .stderr(std::process::Stdio::null())
            .status()
            .unwrap()
            .success()
    };
    assert!(connects(0));
    assert!(!connects(65_534));
}

/// A Qt application waits for this service and never starts it.
#[test]
fn the_accessibility_service_starts_with_the_desktop() {
    let launcher = ["/usr/libexec", "/usr/lib/at-spi2-core"]
        .iter()
        .map(|directory| Path::new(directory).join("at-spi-bus-launcher"))
        .find(|launcher| launcher.exists());
    if launcher.is_none() || program("dbus-daemon").is_none() {
        return;
    }
    let Some((fixture, _client)) = x11_fixture(None) else {
        return;
    };
    let isolated = fixture.0.sessions[TAB].isolated.as_ref().unwrap();
    let address = isolated.plan.dbus_address.clone();
    let deadline = Instant::now() + Duration::from_secs(5);
    loop {
        let is_running = zbus::blocking::connection::Builder::address(address.as_str())
            .and_then(zbus::blocking::connection::Builder::build)
            .and_then(|bus| {
                bus.call_method(
                    Some("org.freedesktop.DBus"),
                    "/org/freedesktop/DBus",
                    Some("org.freedesktop.DBus"),
                    "NameHasOwner",
                    &"org.a11y.Bus",
                )?
                .body()
                .deserialize::<bool>()
            });
        if is_running.unwrap_or(false) {
            break;
        }
        assert!(Instant::now() < deadline);
        std::thread::sleep(Duration::from_millis(20));
    }
}

#[test]
fn a_frame_with_tabs_shows_the_application_with_the_focus() {
    let Some((fixture, client)) = x11_fixture(None) else {
        return;
    };
    let frame = client.window((100, 100, 200, 120), BLUE, true);
    let tabs = [
        ((0, 0, 200, 100), BLUE, ("notes", "Notes")),
        ((0, 0, 200, 100), RED, ("keepassxc", "KeePassXC")),
    ]
    .map(|(area, color, class)| {
        let window = client.window(area, color, false);
        client.set_class(window, class.0, class.1);
        client.set_values(window, "WM_STATE", &[1, 0]);
        // SAFETY: The connection is valid, and both windows exist.
        unsafe {
            (client.library.xcb_reparent_window)(client.connection.raw(), window, frame, 0, 20);
        }
        client.map(window);
        window
    });
    client.map(frame);
    client.focus(tabs[1]);
    client.set_values(client.root(), "_NET_ACTIVE_WINDOW", &tabs[1..]);
    for list in [tabs, [tabs[1], tabs[0]]] {
        client.set_values(client.root(), "_NET_CLIENT_LIST", &list);
        client.sync();
        // The frame shows the tab with the focus, so an element at a point belongs to that one.
        let list = windows(&fixture.0);
        let shown = application_at(&list, (150.0, 180.0)).unwrap();
        assert_eq!(shown.info.app_name, "KeePassXC");
        let focused: Vec<_> = list
            .iter()
            .filter(|window| window.info.focused)
            .map(|window| window.info.app_name.as_str())
            .collect();
        assert_eq!(focused, ["KeePassXC"]);
    }
}

#[test]
fn the_expected_application_is_the_one_with_the_input_focus() {
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let notes = client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    let vault = client.window((300, 200, 100, 80), RED, true);
    client.set_class(vault, "keepassxc", "KeePassXC");
    client.map(vault);
    // A window manager does not know a popup, so its active window stays the application.
    client.set_values(client.root(), "_NET_ACTIVE_WINDOW", &[notes]);
    let mut expects = |app: &str| {
        let key = samples::expecting(press("a"), app, "");
        act(&mut fixture.0, false, key).is_ok()
    };
    client.focus(vault);
    assert!(expects("KeePassXC") && !expects("Notes"));
    client.focus(notes);
    assert!(expects("Notes") && !expects("KeePassXC"));
}

#[test]
fn a_click_in_the_shadow_of_a_window_belongs_to_the_window_below() {
    const SHAPE: u8 = 0;
    const INPUT_REGION: u8 = 2;
    for kind in [SHAPE, INPUT_REGION] {
        let Some((mut fixture, client)) = x11_fixture(None) else {
            return;
        };
        let notes = client.open((0, 0, 200, 200), RED, ("notes", "Notes"));
        client.listen(notes);
        let editor = client.window((150, 0, 300, 300), BLUE, false);
        client.set_class(editor, "editor", "Editor");
        client.listen(editor);
        // GTK draws the shadow of a window inside the window, and passes the clicks there. A
        // window with round corners has a smaller shape.
        client.set_region(editor, kind, [40, 40, 220, 220]);
        client.map(editor);
        let backend = &mut fixture.0;
        for (x, name, window) in [(160, "Notes", notes), (195, "Editor", editor)] {
            let list = windows(backend);
            let shown = application_at(&list, (x.into(), 60.0)).unwrap();
            assert_eq!(shown.info.app_name, name);
            act(backend, false, action("click", x.into(), 60.0)).unwrap();
            let pressed = client.collect(1, |event| {
                (event.kind() == BUTTON_PRESS).then_some((event.window(), event.root_x))
            });
            assert_eq!(pressed, [(window, x)]);
        }
    }
}

/// The X server reports the region of a complete window without its right and lower border.
#[test]
fn the_border_of_a_window_belongs_to_it() {
    const BORDER_WIDTH: u16 = 1 << 4;
    let Some((fixture, client)) = x11_fixture(None) else {
        return;
    };
    client.open((0, 0, 640, 480), BLUE, ("notes", "Notes"));
    let editor = client.open((100, 100, 200, 100), RED, ("editor", "Editor"));
    client.configure(editor, BORDER_WIDTH, &[10]);
    let list = windows(&fixture.0);
    let name_at = |x, y| &*application_at(&list, (x, y)).unwrap().info.app_name;
    // The window has its border outside of its size: from 100 to 320, and from 100 to 220.
    for (x, y) in [(100.0, 100.0), (319.0, 150.0), (200.0, 219.0)] {
        assert_eq!(name_at(x, y), "Editor", "{x}");
    }
    assert_eq!(name_at(320.0, 150.0), "Notes");
}

#[test]
fn a_program_that_holds_the_x_server_ends_only_its_own_session() {
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    // SAFETY: The connection is valid.
    unsafe { (client.library.xcb_grab_server)(client.connection.raw()) };
    client.sync();
    check_silent_x_server(&mut fixture.0, Duration::from_secs(8), move || drop(client));
}

#[test]
fn an_x_server_that_hangs_ends_only_its_session() {
    let Some((mut fixture, _client)) = x11_fixture(None) else {
        return;
    };
    let isolated = session(&mut fixture.0).isolated.as_ref().unwrap();
    let server = isolated.process_groups()[0];
    isolated.signal_compositor(libc::SIGSTOP);
    check_silent_x_server(&mut fixture.0, Duration::from_secs(8), move || {
        // SAFETY: The call has no memory argument, and the test did not end the server yet.
        unsafe { libc::kill(-server, libc::SIGCONT) };
    });
}

/// Expects that an X server that does not answer ends its session and holds nothing else.
/// `release` lets it answer again after `limit`, so that a call without a limit ends also.
fn check_silent_x_server(
    backend: &mut LinuxBackend,
    limit: Duration,
    release: impl FnOnce() + Send + 'static,
) {
    let releasing = std::thread::spawn(move || {
        std::thread::sleep(limit);
        release();
    });
    let started = Instant::now();
    let events = backend.poll(true);
    assert!(started.elapsed() < Duration::from_secs(5));
    let lost = ComputerBlockedReason::SessionAuthorityLost as i32;
    assert_eq!(authority(&events), [(lost, false)]);

    let started = Instant::now();
    backend.poll(true);
    assert!(started.elapsed() < Duration::from_millis(500));
    // A new connection has the same limit.
    let session = session(backend);
    let server = session.isolated.as_ref().unwrap().x11_server().unwrap();
    let error = X11Connection::open(&session.active_display_id, Some(&server.cookie))
        .err()
        .unwrap();
    assert!(error.contains("does not answer"), "{error}");
    assert!(started.elapsed() < Duration::from_secs(4));
    releasing.join().unwrap();
}

#[test]
fn a_click_in_another_window_on_sway_arrives_at_its_point() {
    let Some((mut fixture, directory)) = sway_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let Some(client) = sway_client(backend, directory.path()) else {
        return;
    };
    for (color, class) in [(BLUE, ("notes", "Notes")), (RED, ("editor", "Editor"))] {
        let window = client.open((0, 0, 200, 200), color, class);
        client.listen(window);
        // The order of the windows on the screen is the one of their first pictures.
        wait_for_pixels(backend, &[((780, 580), color)]);
    }
    wait_for_pixels(backend, &[((380, 580), BLUE), ((420, 20), RED)]);
    for (x, y) in [
        (100, 100),
        (500, 300),
        (120, 90),
        (700, 500),
        (400, 599),
        (399, 0),
    ] {
        act(backend, false, action("click", x.into(), y.into())).unwrap();
        let events = client.events_until((BUTTON_RELEASE, x, y));
        assert!(events.contains(&(BUTTON_PRESS, x, y)), "{events:?}");
    }
}

/// Waits until a picture has each color at its point.
fn wait_for_pixels(backend: &mut LinuxBackend, expected: &[((u32, u32), [u8; 4])]) {
    let deadline = Instant::now() + Duration::from_secs(5);
    loop {
        let pixel = screenshot(backend);
        let present: Vec<_> = expected.iter().map(|((x, y), _)| pixel(*x, *y)).collect();
        if expected.iter().map(|(_, color)| color).eq(&present) {
            return;
        }
        assert!(Instant::now() < deadline, "{present:?}");
        std::thread::sleep(Duration::from_millis(20));
    }
}

/// The ID and the name of each process of the process groups that did not end.
fn processes(groups: &[libc::pid_t]) -> Vec<(libc::pid_t, String)> {
    let entries = std::fs::read_dir("/proc").unwrap().flatten();
    entries
        .filter_map(|entry| {
            let id = entry.file_name().to_str()?.parse().ok()?;
            let stat = std::fs::read_to_string(entry.path().join("stat")).ok()?;
            // The name is in parentheses, and it can hold each character.
            let (name, fields) = stat.split_once('(')?.1.rsplit_once(") ")?;
            let mut fields = fields.split(' ');
            let (state, group) = (fields.next()?, fields.nth(1)?.parse().ok()?);
            (groups.contains(&group) && !matches!(state, "Z" | "X")).then(|| (id, name.into()))
        })
        .collect()
}

#[test]
fn a_new_layout_of_the_sway_output_ends_the_session() {
    for change in ["mode 1024x768", "scale 2", "position 100 0"] {
        let Some((mut fixture, _directory)) = sway_fixture(Some(jpeg_viewer())) else {
            return;
        };
        let backend = &mut fixture.0;
        settle(backend);
        run_sway_command(backend, &format!("output HEADLESS-1 {change}"));
        let deadline = Instant::now() + Duration::from_secs(5);
        let mut events = Vec::new();
        while events.len() < 2 && Instant::now() < deadline {
            // An action and an inspection find the change also without a viewer.
            events.extend(authority(&watch(backend, 1)));
        }
        let lost = ComputerBlockedReason::SessionAuthorityLost as i32;
        assert_eq!(events, [(lost, false), (0, true)], "{change}");
        backend
            .start_session(StartSessionRequest {
                tab_id: TAB.into(),
                mode: ComputerSessionMode::Virtual as i32,
                session_generation: 2,
                ..Default::default()
            })
            .unwrap();
        assert!(inspect(backend, "screenshot").is_ok(), "{change}");
    }
}

#[test]
fn a_sway_that_hangs_does_not_hold_the_companion() {
    run_with_limit(|| {
        let Some((mut fixture, _directory)) = sway_fixture(Some(jpeg_viewer())) else {
            return;
        };
        let backend = &mut fixture.0;
        settle(backend);
        act(backend, false, key("key_down", "Shift")).unwrap();
        let isolated = session(backend).isolated.as_ref().unwrap();
        isolated.signal_compositor(libc::SIGSTOP);
        // Other programs wait for Sway also, so its queue is full.
        let socket = isolated.plan.sway_socket.clone().unwrap();
        let waiting: Vec<_> =
            std::iter::from_fn(|| super::sway_ipc::connect(&socket).ok()).collect();
        assert!(!waiting.is_empty());
        session(backend).waiting = super::WaitingConsumers::ALL;
        std::thread::sleep(Duration::from_millis(40));
        // The first release of the key waits for an answer.
        let lost = ComputerBlockedReason::SessionAuthorityLost as i32;
        assert_eq!(authority(&backend.poll(true)), [(lost, false)]);
        for _ in 0..5 {
            let started = Instant::now();
            assert_eq!(authority(&backend.poll(true)), []);
            assert!(started.elapsed() < Duration::from_millis(500));
        }
        assert!(!session(backend).held.lock().is_empty());
        session(backend)
            .isolated
            .as_ref()
            .unwrap()
            .signal_compositor(libc::SIGCONT);
        drop(waiting);
        let deadline = Instant::now() + Duration::from_secs(5);
        while !session(backend).held.lock().is_empty() {
            assert!(Instant::now() < deadline);
            backend.poll(true);
        }
    });
}

#[test]
fn the_x_server_of_a_sway_desktop_is_an_xwayland_server() {
    let Some((fixture, directory)) = sway_fixture(None) else {
        return;
    };
    let Some(_client) = sway_client(&fixture.0, directory.path()) else {
        return;
    };
    let display = std::fs::read_to_string(directory.path().join("display")).unwrap();
    let mut x11 = super::X11SessionState::open(&display, None).unwrap();
    assert!(x11.is_xwayland());
    // Without its output, only the extension shows it.
    x11.displays.clear();
    assert!(x11.is_xwayland());

    let Some((mut fixture, _client)) = x11_fixture(None) else {
        return;
    };
    assert!(!session(&mut fixture.0).x11.as_ref().unwrap().is_xwayland());
}

#[test]
fn the_end_of_a_desktop_leaves_no_process_and_no_file() {
    use std::os::unix::fs::MetadataExt;

    // Another test can start a server with the same display number a moment later.
    let server_socket = |display: &str| {
        let socket = format!("/tmp/.X11-unix/X{}", display.strip_prefix(':').unwrap());
        let metadata = std::fs::metadata(socket).ok()?;
        // A file system can use the number of a removed file again.
        Some((metadata.ino(), metadata.ctime(), metadata.ctime_nsec()))
    };
    let check = |mut fixture: XvfbBackendFixture, display: &str| {
        let isolated = fixture.0.sessions[TAB].isolated.as_ref().unwrap();
        let groups = isolated.process_groups();
        let directory = PathBuf::from(&isolated.plan.env["XDG_RUNTIME_DIR"]);
        let socket = server_socket(display);
        assert!(!processes(&groups).is_empty() && directory.exists() && socket.is_some());
        fixture.0.shutdown();
        // The kernel needs a moment for the end of a process after `SIGKILL`.
        wait_until("a process stays", || processes(&groups).is_empty());
        assert!(!directory.exists());
        assert_ne!(server_socket(display), socket);
    };
    if let Some((fixture, _client)) = x11_fixture(None) {
        let display = fixture.0.sessions[TAB].active_display_id.clone();
        check(fixture, &display);
    }
    let Some((fixture, directory)) = sway_fixture(None) else {
        return;
    };
    let Some(client) = sway_client(&fixture.0, directory.path()) else {
        return;
    };
    client.open((0, 0, 200, 200), BLUE, ("notes", "Notes"));
    let display = std::fs::read_to_string(directory.path().join("display")).unwrap();
    check(fixture, &display);
}

impl PhysicalFixture {
    /// Gives the session an indicator, as the start of a physical session does, and shows it.
    fn show_indicator(&mut self) {
        let backend = &mut self.x11.0;
        let session = session(backend);
        let cookie = session
            .isolated
            .as_ref()
            .unwrap()
            .x11_server()
            .unwrap()
            .cookie;
        let mut hud = hud::LinuxHudOverlay::new(crate::backend::PanicHotkey::default());
        hud.attach_x11_display(
            &session.active_display_id,
            Some(&cookie),
            &session.displays[0],
        );
        assert!(hud.has_native_x11_window());
        session.hud = Some(hud);
        backend
            .update_overlay(UpdateOverlayRequest {
                tab_id: TAB.into(),
                session_generation: 1,
                active_control: true,
                controller_label: "Agent".into(),
                ..Default::default()
            })
            .unwrap();
        self.client.sync();
    }

    /// Starts a recording, and a program in the place of the one that reads the sound.
    fn start_recording_and_sound(&mut self) -> u32 {
        let backend = &mut self.x11.0;
        backend
            .start_recording_encoder(StartRecordingEncoderRequest {
                tab_id: TAB.into(),
                session_generation: 1,
                recording_id: "recording".into(),
                ..Default::default()
            })
            .unwrap();
        let session = session(backend);
        session.audio_enabled = true;
        session.core.configure(&jpeg_viewer());
        session.tried_desktop_audio = true;
        let audio = super::audio::DesktopAudio::read_from(
            std::process::Command::new("/bin/sleep").arg("30"),
        )
        .unwrap();
        session.desktop_audio.insert(audio).process_id()
    }

    fn check_no_recording_and_no_sound(&mut self, sound_program: u32) {
        let session = session(&mut self.x11.0);
        assert!(session.recording.is_none());
        assert!(session.desktop_audio.is_none());
        assert!(!Path::new(&format!("/proc/{sound_program}")).exists());
    }
}

const INDICATOR_TEXT: (u32, u32) = (140, 8);

#[test]
fn a_lost_indicator_pauses_the_session() {
    for hide in ["kill", "unmap"] {
        let Some(mut fixture) = PhysicalFixture::start() else {
            return;
        };
        fixture.show_indicator();
        assert_eq!(fixture.poll(), []);
        let (left, top) = INDICATOR_TEXT;
        assert!(text_pixels(&mut fixture.x11.0, left, top) > 100);
        let client = &fixture.client;
        let indicator = client.find("leapmux-computer-use").unwrap();
        if hide == "kill" {
            // SAFETY: The connection is valid.
            unsafe { (client.library.xcb_kill_client)(client.connection.raw(), indicator) };
            client.sync();
        } else {
            client.unmap(indicator);
        }
        let error = act(&mut fixture.x11.0, false, action("click", 40.0, 40.0)).unwrap_err();
        assert_eq!(
            error.reason,
            RpcErrorReason::ComputerAwaitingHandback,
            "{hide}"
        );
        // The action that found it paused the session.
        let lost = ComputerBlockedReason::SessionAuthorityLost as i32;
        let events = fixture.x11.0.drain_events();
        assert_eq!(authority(&events), [(lost, false)], "{hide}");
        // The new session of a handback opens a new indicator.
        assert_eq!(fixture.poll(), [(0, true)], "{hide}");
    }
}

#[test]
fn a_session_keeps_its_indicator_in_its_place_and_on_its_display() {
    const X_Y_WIDTH_AND_HEIGHT: u16 = 0xf;
    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    fixture.show_indicator();
    let (left, top) = INDICATOR_TEXT;
    let complete = text_pixels(&mut fixture.x11.0, left, top);
    assert!(complete > 100, "{complete}");
    let indicator = fixture.client.find("leapmux-computer-use").unwrap();
    let cover = fixture.client.window((0, 0, 640, 60), RED, true);
    fixture.client.set_class(cover, "notes", "Notes");
    for change in ["cover", "move"] {
        if change == "cover" {
            fixture.client.map(cover);
        } else {
            fixture
                .client
                .configure(indicator, X_Y_WIDTH_AND_HEIGHT, &[600, 400, 9, 9]);
        }
        assert_eq!(text_pixels(&mut fixture.x11.0, left, top), 0, "{change}");
        std::thread::sleep(Duration::from_millis(520));
        for _ in 0..2 {
            // The second poll draws the area that the first one exposed.
            assert_eq!(fixture.poll(), []);
            fixture.client.sync();
        }
        let present = text_pixels(&mut fixture.x11.0, left, top);
        assert_eq!(present, complete, "{change}");
    }
    fixture.client.unmap(cover);

    let backend = &mut fixture.x11.0;
    let mut right = backend.sessions[TAB].displays[0].clone();
    right.display_id = "right".into();
    (right.origin_x, right.origin_y) = (200, 200);
    right.physical_width = 440;
    session(backend).displays.push(right);
    let whole = session(backend).displays[0].display_id.clone();
    configure(backend, "right", None);
    fixture.client.sync();
    let backend = &mut fixture.x11.0;
    // The screenshot of the first display shows the position on the complete screen.
    session(backend).active_display_id = whole;
    assert_eq!(text_pixels(backend, left, top), 0);
    assert_eq!(text_pixels(backend, 240, 208), complete);
}

/// A viewer and an agent can answer a prompt and unlock the screen.
#[test]
fn a_lock_screen_and_a_password_prompt_are_ordinary_content() {
    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    fixture.show_indicator();
    fixture.start_recording_and_sound();
    fixture.login.is_locked.store(true, SeqCst);
    let client = &fixture.client;
    // A locker covers the display and the indicator, and it takes the complete input. The window
    // manager reports no active window.
    let locker = client.window((0, 0, 640, 480), RED, true);
    client.set_class(locker, "i3lock", "i3lock");
    client.map(locker);
    client.set_values(client.root(), "_NET_ACTIVE_WINDOW", &[0]);
    client.grab_input(locker);
    let prompt = client.window((200, 200, 100, 80), BLUE, true);
    client.set_class(
        prompt,
        "polkit-gnome-authentication-agent-1",
        "Polkit-gnome-authentication-agent-1",
    );
    client.map(prompt);

    let backend = &mut fixture.x11.0;
    configure(backend, "", Some(jpeg_viewer()));
    let events = backend.poll(true);
    assert_eq!((videos(&events), recorded(&events)), (1, 1));
    assert_eq!(authority(&events), []);
    let pixel = screenshot(backend);
    assert_eq!((pixel(20, 240), pixel(250, 240)), (RED, BLUE));

    act(backend, false, action("click", 40.0, 300.0)).unwrap();
    client.events_until((BUTTON_PRESS, 40, 300));
    act(backend, false, press("a")).unwrap();
    assert_eq!(client.key_presses(1), [(client.code("a"), 0)]);
    assert_eq!(fixture.poll(), []);
}

/// A display manager such as LightDM locks a login with a sign-in screen on another console.
#[test]
fn a_sign_in_screen_on_another_console_interrupts_the_session_until_its_end() {
    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    fixture.start_recording_and_sound();
    let PhysicalFixture {
        x11, client, login, ..
    } = &mut fixture;
    let backend = &mut x11.0;
    let desktop = super::audio::DesktopAudio::read_from(
        std::process::Command::new("/bin/sh").args(["-c", "exec cat /dev/zero"]),
    );
    session(backend).desktop_audio = Some(desktop.unwrap());
    let events = watch(backend, 12);
    assert_eq!((videos(&events), recorded(&events)), (1, 1));
    act(backend, false, key("key_down", "Shift")).unwrap();
    assert_eq!(client.keys_down(), 1);

    login.show_session("greeter");
    // A request can come before the next poll.
    let click = || action("click", 40.0, 40.0);
    let refused = act(backend, false, click()).unwrap_err();
    assert_eq!(refused.reason, RpcErrorReason::ComputerInterrupted);
    assert!(refused.message.contains("sign-in screen"), "{refused:?}");
    let events = backend.poll(true);
    assert_eq!(interruptions(&events), [refused.message.as_str()]);
    assert_eq!(client.keys_down(), 0, "the held key goes up");
    client.open((0, 0, 640, 480), RED, ("mail", "Mail"));
    for query in ["screenshot", "windows", "clipboard"] {
        let refused = inspect(backend, query).unwrap_err();
        assert_eq!(refused.reason, RpcErrorReason::ComputerInterrupted);
    }
    let events = watch(backend, 12);
    assert_eq!((videos(&events), recorded(&events)), (0, 0));
    assert!(sounds(&events) > 0, "the sound continues");
    assert!(interruptions(&events).is_empty() && authority(&events).is_empty());

    login.is_inactive.store(false, SeqCst);
    let events = watch(backend, 12);
    assert_eq!(interruptions(&events), [""]);
    assert_eq!(authority(&events), [], "no handback is necessary");
    assert_eq!((videos(&events), recorded(&events)), (1, 1));
    assert!(sounds(&events) > 0);
    assert_eq!(session(backend).core.check(1), Ok(()));
    act(backend, false, click()).unwrap();
}

/// Nothing on a still desktop tells its viewers that they need a picture again.
#[test]
fn a_still_desktop_gives_each_side_a_picture_after_the_sign_in_screen() {
    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    fixture.start_recording_and_sound();
    let PhysicalFixture { x11, login, .. } = &mut fixture;
    let backend = &mut x11.0;
    let count = |events: &[BackendEvent]| (videos(events), recorded(events));
    assert_eq!(count(&watch(backend, 12)), (1, 1));
    let needs_keyframe = |backend: &mut LinuxBackend| {
        let recording = session(backend).recording.as_ref().unwrap();
        recording.keyframes.is_first()
    };
    assert!(!needs_keyframe(backend));
    login.show_session("greeter");
    assert_eq!(count(&watch(backend, 12)), (0, 0));
    login.is_inactive.store(false, SeqCst);
    assert_eq!(interruptions(&backend.poll(false)), [""]);
    assert!(needs_keyframe(backend));
    assert_eq!(count(&watch(backend, 12)), (1, 1));
}

#[test]
fn another_person_after_the_sign_in_screen_ends_the_session() {
    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    fixture.login.show_session("greeter");
    assert_eq!(fixture.poll(), []);
    fixture.login.show_session("user");
    let lost = ComputerBlockedReason::SessionAuthorityLost as i32;
    let events = fixture.x11.0.poll(false);
    assert_eq!(authority(&events), [(lost, false)]);
    assert!(interruptions(&events).is_empty(), "the pause replaces it");
    fixture.login.show_session("greeter");
    assert_eq!(fixture.poll(), [(0, true)]);
    fixture.login.is_inactive.store(false, SeqCst);
    let events = fixture.x11.0.poll(false);
    assert!(events.is_empty(), "{events:?}");
    let refused = act(&mut fixture.x11.0, false, action("click", 40.0, 40.0)).unwrap_err();
    assert_eq!(refused.reason, RpcErrorReason::ComputerAwaitingHandback);
}

#[test]
fn the_stop_shortcut_pauses_also_during_the_sign_in_screen() {
    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    fixture.login.show_session("greeter");
    assert_eq!(interruptions(&fixture.x11.0.poll(false)).len(), 1);
    fixture.press_stop_shortcut();
    let stop = ComputerBlockedReason::LocalKillSwitch as i32;
    let events = fixture.x11.0.poll(false);
    assert_eq!(authority(&events), [(stop, false), (0, true)]);
    fixture.login.is_inactive.store(false, SeqCst);
    let events = fixture.x11.0.poll(false);
    assert!(events.is_empty(), "the pause ended it: {events:?}");
}

/// Private Entry takes the pointer away from each other viewer, and they know no shape after it.
#[test]
fn the_pointer_has_its_image_again_after_private_entry() {
    let Some((mut fixture, _client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let with_pointer = || MediaStreamConfig {
        separate_cursor: true,
        ..jpeg_viewer()
    };
    configure(backend, "", Some(with_pointer()));
    assert_ne!(cursors(&watch(backend, 3))[0].rgba, [] as [u8; 0]);
    for private_entry in [true, false] {
        backend
            .update_overlay(UpdateOverlayRequest {
                tab_id: TAB.into(),
                session_generation: 1,
                private_entry,
                ..Default::default()
            })
            .unwrap();
        assert_eq!(cursors(&watch(backend, 3)).len(), 0);
    }
    // Each viewer sends its configuration again.
    configure(backend, "", Some(with_pointer()));
    assert_ne!(cursors(&watch(backend, 3))[0].rgba, [] as [u8; 0]);
}

#[test]
fn another_user_during_the_first_picture_stops_the_action() {
    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    let notes = fixture.client.find("notes").unwrap();
    fixture.client.listen(notes);
    let login = fixture.login.clone();
    let backend = &mut fixture.x11.0;
    backend.after_action_capture = Some(Box::new(move || login.show_session("user")));
    let error = act(backend, true, action("click", 40.0, 40.0)).unwrap_err();
    assert_eq!(error.reason, RpcErrorReason::ComputerAwaitingHandback);
    fixture.client.sync();
    let event = fixture.client.connection.poll_event();
    assert!(event.is_none(), "no input reached the application");
}

#[test]
fn a_pause_ends_the_recording_and_the_sound() {
    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    let sound_program = fixture.start_recording_and_sound();
    assert_eq!(fixture.poll(), []);
    assert!(session(&mut fixture.x11.0).recording.is_some());
    fixture.login.show_session("user");
    let lost = ComputerBlockedReason::SessionAuthorityLost as i32;
    assert_eq!(fixture.poll(), [(lost, false)]);
    fixture.check_no_recording_and_no_sound(sound_program);
}

#[test]
fn private_entry_ends_the_recording_and_the_sound() {
    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    let sound_program = fixture.start_recording_and_sound();
    fixture
        .x11
        .0
        .update_overlay(UpdateOverlayRequest {
            tab_id: TAB.into(),
            session_generation: 1,
            private_entry: true,
            ..Default::default()
        })
        .unwrap();
    fixture.check_no_recording_and_no_sound(sound_program);
}

#[test]
fn a_new_physical_session_needs_a_keyboard_and_an_indicator() {
    use super::PhysicalDesktop::LocalX11;

    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    let backend = &mut fixture.x11.0;
    let display = backend.sessions[TAB].displays[0].clone();
    let server = backend.sessions[TAB]
        .isolated
        .as_ref()
        .unwrap()
        .x11_server()
        .unwrap();
    let open = || super::X11SessionState::open(&display.display_id, Some(&server)).unwrap();
    let x11 = backend.physical_display((LocalX11, Some(open()))).unwrap();
    // This server refuses each connection without a key, also the one of the indicator.
    let error = backend.open_indicator(Some(&x11), &display).err().unwrap();
    assert_eq!(error.reason, RpcErrorReason::ComputerHostPaused);
    assert!(error.message.contains("indicator"), "{}", error.message);

    backend.keyboards = None;
    let error = backend
        .physical_display((LocalX11, Some(open())))
        .err()
        .unwrap();
    assert!(error.message.contains("keyboard"), "{}", error.message);
}

/// A browser can apply the text before its accessibility tree publishes the value.
#[test]
fn a_fill_checks_the_text_after_the_application_paints() {
    check_delayed_fill("paint");
}

#[test]
fn a_fill_waits_for_delayed_text_even_without_a_picture_comparison() {
    check_delayed_fill("delay");
}

#[test]
fn a_fill_can_read_a_field_after_one_accessibility_timeout() {
    check_delayed_fill("busy");
}

fn check_delayed_fill(mode: &str) {
    const FORM: &str = r#"
import gi, os, sys
gi.require_version("Gtk","3.0")
from gi.repository import GLib, Gtk
GLib.set_prgname("delayed")
entry=Gtk.Entry()
entry.get_accessible().set_name("City")
entry.set_text("old")
window=Gtk.Window(title="Delayed")
window.add(entry)
def changed(field):
    if field.get_text() == "Seoul" and window.get_title() != "Published":
        field.set_text("old")
        def publish():
            if sys.argv[2] == "paint" and not os.path.exists(sys.argv[1]):
                return True
            window.set_title("Published")
            field.set_text("Seoul")
            return False
        if sys.argv[2] == "busy":
            # Hold the GTK main loop beyond one AT-SPI call, after accepting the input.
            def busy():
                import time
                time.sleep(0.75)
                return publish()
            GLib.idle_add(busy)
        else:
            GLib.timeout_add(10 if sys.argv[2] == "paint" else 650, publish)
entry.connect("changed",changed)
window.show_all()
Gtk.main()
"#;
    let Some(python) = super::test_requirements::python_module("gi") else {
        return;
    };
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let dir = tempfile::tempdir().unwrap();
    let marker = dir.path().join("publish");
    act(
        backend,
        false,
        samples::run(&[
            python.to_str().unwrap(),
            "-c",
            FORM,
            marker.to_str().unwrap(),
            mode,
        ]),
    )
    .unwrap();
    client.focus(client.find("delayed").unwrap());
    let mut target = None;
    wait_until("the field is readable", || {
        let reply = inspect(backend, "snapshot").unwrap();
        target = replies::snapshot(&reply)
            .elements
            .iter()
            .find(|el| el.name == "City")
            .and_then(|el| samples::by_ref(&el.ref_id));
        target.is_some()
    });
    let mut captures = 0;
    backend.after_action_capture = Some(Box::new(move || {
        captures += 1;
        if captures == 2 {
            std::fs::write(&marker, "").unwrap();
        }
    }));
    let result = act(backend, mode == "paint", samples::fill(target, "Seoul")).unwrap();
    wait_until("the application published the new text", || {
        window_titles(backend).contains(&"Published".to_owned())
    });
    assert_eq!(
        result.effect.unwrap().status(),
        ComputerActionEffectStatus::Confirmed
    );
}
