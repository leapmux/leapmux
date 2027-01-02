//! Windows UI Automation (`IUIAutomation2` with time limits + `IUIAutomationCacheRequest`),
//! `EnumWindows` + `QueryFullProcessImageNameW` window enumeration, `UIA_IsPasswordPropertyId`
//! redaction, `ElementFromPointBuildCache` hit-testing with the parents of the element, and direct
//! `InvokePattern` / `ValuePattern` background-app actions on an element that a ref keeps.

use crate::inspect::ElementSearch;
use crate::platform::action::WindowChange;
use crate::platform::menu::MenuMiss;
use crate::platform::target::{field_area, NativeElement, NoState};
use crate::proto::leapmux::v1::{ComputerDisplay, ComputerPick, ComputerRect, ComputerWindow};
use crate::session::InputPermit;
use crate::shots::{click_point, Element};

#[cfg(target_os = "windows")]
use super::diagnostics;

/// Removes the suffix of an executable, which Windows compares without regard to case.
fn app_name_from_exe(exe_name: &str) -> &str {
    match exe_name.rsplit_once('.') {
        Some((name, suffix)) if suffix.eq_ignore_ascii_case("exe") && !name.is_empty() => name,
        _ => exe_name,
    }
}

/// Returns the ID and the name of an application from its executable. A process that Windows does
/// not let us read has its process ID as both.
fn identify_app(exe_name: Option<String>, pid: u32) -> (String, String) {
    exe_name.map_or_else(
        || (format!("pid-{pid}"), format!("pid-{pid}")),
        |app_id| {
            let app_name = app_name_from_exe(&app_id).to_string();
            (app_id, app_name)
        },
    )
}

/// What Windows reports about a top-level window.
#[derive(Clone, Debug, Default)]
pub struct RawWindow {
    pub handle: usize,
    pub pid: u32,
    /// The name of the executable, or `None` for a process that Windows does not let us read.
    pub exe_name: Option<String>,
    pub title: String,
    pub bounds: ComputerRect,
    pub focused: bool,
}

/// Describes a window for a caller.
#[must_use]
pub fn computer_window(raw: RawWindow, display_id: &str) -> ComputerWindow {
    let (app_id, app_name) = identify_app(raw.exe_name, raw.pid);
    ComputerWindow {
        window_id: format!("hwnd-{}", raw.handle),
        app_id,
        app_name,
        pid: raw.pid as i32,
        title: raw.title,
        display_id: display_id.into(),
        bounds: Some(raw.bounds),
        focused: raw.focused,
        ..Default::default()
    }
}

/// Returns the display that shows the largest part of a window, and `None` for a window that no
/// display shows, such as a minimized one.
#[must_use]
pub fn display_for_rect<'a>(
    displays: &'a [ComputerDisplay],
    bounds: &ComputerRect,
) -> Option<&'a ComputerDisplay> {
    let common_area = |display: &ComputerDisplay| {
        let common = |start: f64, size: f64, origin: i32, display_size: i32| {
            let end = (start + size).min(f64::from(origin) + f64::from(display_size));
            (end - start.max(f64::from(origin))).max(0.0)
        };
        common(
            bounds.x,
            bounds.width,
            display.origin_x,
            display.physical_width,
        ) * common(
            bounds.y,
            bounds.height,
            display.origin_y,
            display.physical_height,
        )
    };
    displays
        .iter()
        .map(|display| (common_area(display), display))
        .filter(|(area, _)| *area > 0.0)
        // The first display wins when two of them show the same part.
        .reduce(|largest, next| if next.0 > largest.0 { next } else { largest })
        .map(|(_, display)| display)
}

/// Reports whether a window has pixels on the desktop that the user sees.
///
/// `cloaked` is the value of `DWMWA_CLOAKED`. A window of another virtual desktop and a
/// suspended application keep the visible style, and Windows only cloaks them. An unknown value
/// counts as visible, because a window list must miss none.
#[must_use]
pub const fn is_on_screen(is_visible: bool, cloaked: Option<u32>) -> bool {
    is_visible && matches!(cloaked, None | Some(0))
}

/// Reports whether Windows passes injected input of this process to another process.
///
/// Each value is the integrity level of a process. Windows discards input for a process with a
/// higher level than the sender, and `SendInput` still reports success. A process that does not
/// tell its level has higher rights, too.
#[must_use]
pub const fn can_receive_input(own: Option<u32>, receiver: Option<u32>) -> bool {
    match (own, receiver) {
        (Some(own), Some(receiver)) => receiver <= own,
        _ => false,
    }
}

/// An element of an application, which stays the same one while it moves or changes. Two handles are
/// equal for the same element.
#[derive(Clone)]
pub struct UiaHandle {
    element: Handle,
    /// The ID of the window that showed the element when it got its ref, or an empty text. The process
    /// of an application from the Store does not own its window.
    window_id: String,
}

#[derive(Clone)]
enum Handle {
    #[cfg(target_os = "windows")]
    Native(windows::Win32::UI::Accessibility::IUIAutomationElement),
    /// The position of the element on the desktop of a test.
    #[cfg(test)]
    Test(usize),
}

// SAFETY: `ComUsage` keeps the multithreaded apartment alive, and each thread of the companion is a
// member of it. A pointer of this apartment is valid on each of its threads.
#[cfg(target_os = "windows")]
unsafe impl Send for Handle {}
// SAFETY: As above.
#[cfg(target_os = "windows")]
unsafe impl Sync for Handle {}

impl PartialEq for UiaHandle {
    fn eq(&self, other: &Self) -> bool {
        match (&self.element, &other.element) {
            #[cfg(target_os = "windows")]
            (Handle::Native(one), Handle::Native(other)) => {
                create_uia_and_cache().is_ok_and(|(uia, _)| is_same(&uia, one, other))
            }
            #[cfg(test)]
            (Handle::Test(one), Handle::Test(other)) => one == other,
            #[cfg(all(test, target_os = "windows"))]
            _ => false,
        }
    }
}

impl std::fmt::Debug for UiaHandle {
    fn fmt(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        formatter.write_str("UiaHandle")
    }
}

/// What UI Automation reports about an element, before the redaction.
#[derive(Clone, Debug, Default)]
pub struct UiaNode {
    pub handle: Option<UiaHandle>,
    pub pid: u32,
    /// The name of the executable, or `None` for a process that Windows does not let us read.
    pub exe_name: Option<String>,
    pub control_type: String,
    pub name: String,
    pub value: String,
    /// The element gives a value that is no secret, also an empty one.
    pub has_value: bool,
    pub is_password: bool,
    pub offscreen: bool,
    /// Chromium draws the element, in a browser or in an application.
    pub is_web: bool,
    pub has_several_lines: bool,
    pub bounds: ComputerRect,
    /// The element is a row of a list, or a part of one. Only `UiaHandle::read` tells it.
    pub is_in_row: bool,
    /// The top-level window that shows the element. Only `UiaHandle::read` gives it.
    pub window: Option<ComputerWindow>,
}

pub(super) fn is_row(role: &str) -> bool {
    matches!(role, "ListItem" | "TreeItem" | "DataItem")
}

impl UiaNode {
    /// Reports whether the reply to a search holds the node.
    pub(super) fn is_wanted_by(&self, search: &ElementSearch) -> bool {
        let value = (!self.is_password).then_some(self.value.as_str());
        search.accepts(&self.control_type, &self.name, value)
    }
}

/// Turns a UI Automation node into an element that a caller may see: a password field gives its
/// label and never its value. `window` is the top-level window that shows the element.
#[must_use]
pub fn element_from_node(
    node: UiaNode,
    window: Option<&ComputerWindow>,
    display: &ComputerDisplay,
) -> Element {
    let bounds = if node.takes_text() {
        field_area(&node.bounds)
    } else {
        node.bounds
    };
    let (app_id, app_name) = identify_app(node.exe_name, node.pid);
    let display_bounds = ComputerRect {
        x: f64::from(display.origin_x),
        y: f64::from(display.origin_y),
        width: f64::from(display.physical_width),
        height: f64::from(display.physical_height),
    };
    let window_bounds = window.and_then(|window| window.bounds);
    let clips: Vec<_> = window_bounds.iter().chain([&display_bounds]).collect();
    let mut element = Element {
        app_id,
        app_name,
        role: node.control_type,
        name: node.name,
        value: node.value,
        value_available: node.has_value,
        click_point: if node.offscreen {
            None
        } else {
            click_point(&bounds, &clips)
        },
        bounds,
        ..Default::default()
    };
    if node.is_password {
        element.hide_value();
    }
    element
}

#[cfg(target_os = "windows")]
fn query_process_exe_name(pid: u32) -> Option<String> {
    use windows_sys::Win32::Foundation::CloseHandle;
    use windows_sys::Win32::System::Threading::{
        OpenProcess, QueryFullProcessImageNameW, PROCESS_QUERY_LIMITED_INFORMATION,
    };

    if pid == 0 {
        return None;
    }
    // SAFETY: Read-only limited query handle on process `pid`.
    let handle = unsafe { OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, 0, pid) };
    if handle.is_null() {
        return None;
    }
    let mut buf = [0_u16; 512];
    let mut len = buf.len() as u32;
    // SAFETY: `handle` is valid and `buf` holds `len` UTF-16 code units.
    let ok = unsafe { QueryFullProcessImageNameW(handle, 0, buf.as_mut_ptr(), &raw mut len) };
    // SAFETY: `handle` was returned by `OpenProcess`.
    unsafe { CloseHandle(handle) };
    if ok == 0 || len == 0 {
        return None;
    }
    let full = String::from_utf16_lossy(&buf[..(len as usize)]);
    std::path::Path::new(&full)
        .file_name()
        .map(|f| f.to_string_lossy().into_owned())
}

/// Reads the integrity level of a process. `None` means that Windows does not give it.
#[cfg(target_os = "windows")]
fn integrity_level(process: windows_sys::Win32::Foundation::HANDLE) -> Option<u32> {
    use windows_sys::Win32::Foundation::CloseHandle;
    use windows_sys::Win32::Security::{
        GetSidSubAuthority, GetSidSubAuthorityCount, GetTokenInformation, TokenIntegrityLevel,
        TOKEN_MANDATORY_LABEL, TOKEN_QUERY,
    };
    use windows_sys::Win32::System::Threading::OpenProcessToken;

    let mut token = std::ptr::null_mut();
    // SAFETY: `token` is a writable out-pointer, and the OS validates the process handle.
    if unsafe { OpenProcessToken(process, TOKEN_QUERY, &raw mut token) } == 0 {
        return None;
    }
    // The label and the identifier that it points at. The type gives them their alignment.
    let mut label = [0_u64; 16];
    let mut length = 0;
    // SAFETY: `label` has the stated number of writable bytes.
    let is_read = unsafe {
        GetTokenInformation(
            token,
            TokenIntegrityLevel,
            label.as_mut_ptr().cast(),
            std::mem::size_of_val(&label) as u32,
            &raw mut length,
        )
    };
    // SAFETY: `OpenProcessToken` returned this handle, and nothing uses it after this call.
    unsafe { CloseHandle(token) };
    if is_read == 0 {
        return None;
    }
    // SAFETY: The successful call stored a label whose identifier lies in the same memory. The
    // last part of that identifier is the level.
    unsafe {
        let sid = (*label.as_ptr().cast::<TOKEN_MANDATORY_LABEL>()).Label.Sid;
        let last_part = (*GetSidSubAuthorityCount(sid)).checked_sub(1)?;
        Some(*GetSidSubAuthority(sid, last_part.into()))
    }
}

/// Reports whether Windows passes the input of the companion to the process `pid`.
#[cfg(target_os = "windows")]
#[must_use]
pub fn process_accepts_input(pid: u32) -> bool {
    use std::sync::OnceLock;
    use windows_sys::Win32::Foundation::CloseHandle;
    use windows_sys::Win32::System::Threading::{
        GetCurrentProcess, OpenProcess, PROCESS_QUERY_LIMITED_INFORMATION,
    };

    static OWN_LEVEL: OnceLock<Option<u32>> = OnceLock::new();
    // SAFETY: The call returns a constant handle of this process, which needs no close.
    let own = *OWN_LEVEL.get_or_init(|| integrity_level(unsafe { GetCurrentProcess() }));
    // SAFETY: The handle permits only a query.
    let process = unsafe { OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, 0, pid) };
    if process.is_null() {
        return can_receive_input(own, None);
    }
    let receiver = integrity_level(process);
    // SAFETY: `OpenProcess` returned this handle, and nothing uses it after this call.
    unsafe { CloseHandle(process) };
    can_receive_input(own, receiver)
}

#[cfg(not(target_os = "windows"))]
#[must_use]
pub const fn process_accepts_input(_pid: u32) -> bool {
    true
}

/// Reads why Windows hides a window that has the visible style: 0 for a window that is not
/// hidden, and `None` when Windows does not tell.
#[cfg(target_os = "windows")]
fn cloaked_state(hwnd: windows_sys::Win32::Foundation::HWND) -> Option<u32> {
    use windows_sys::Win32::Graphics::Dwm::{DwmGetWindowAttribute, DWMWA_CLOAKED};

    let mut cloaked = 0_u32;
    // SAFETY: `cloaked` is a writable value of the stated size, and the OS validates the handle.
    let result = unsafe {
        DwmGetWindowAttribute(
            hwnd,
            DWMWA_CLOAKED as u32,
            (&raw mut cloaked).cast(),
            std::mem::size_of::<u32>() as u32,
        )
    };
    (result >= 0).then_some(cloaked)
}

/// Reads the area of a window. `None` means that Windows gives none.
#[cfg(target_os = "windows")]
fn window_bounds(hwnd: windows_sys::Win32::Foundation::HWND) -> Option<ComputerRect> {
    use windows_sys::Win32::Foundation::RECT;
    use windows_sys::Win32::UI::WindowsAndMessaging::GetWindowRect;

    let mut rect = RECT {
        left: 0,
        top: 0,
        right: 0,
        bottom: 0,
    };
    // SAFETY: `rect` is a writable out-pointer, and the OS validates the handle.
    (unsafe { GetWindowRect(hwnd, &raw mut rect) } != 0).then(|| ComputerRect {
        x: f64::from(rect.left),
        y: f64::from(rect.top),
        width: f64::from((rect.right - rect.left).max(0)),
        height: f64::from((rect.bottom - rect.top).max(0)),
    })
}

/// Reads one window. `None` means that Windows gives no area for it.
#[cfg(target_os = "windows")]
fn read_window(hwnd: windows_sys::Win32::Foundation::HWND) -> Option<RawWindow> {
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        GetForegroundWindow, GetWindowTextW, GetWindowThreadProcessId,
    };

    let bounds = window_bounds(hwnd)?;
    let mut title = [0_u16; 256];
    let mut pid = 0_u32;
    // SAFETY: Both out-pointers are writable, and the OS validates the handle.
    let (title_length, focused) = unsafe {
        GetWindowThreadProcessId(hwnd, &raw mut pid);
        (
            GetWindowTextW(hwnd, title.as_mut_ptr(), title.len() as i32).max(0),
            GetForegroundWindow() == hwnd,
        )
    };
    Some(RawWindow {
        handle: hwnd as usize,
        pid,
        exe_name: query_process_exe_name(pid),
        title: String::from_utf16_lossy(&title[..title_length as usize]),
        bounds,
        focused,
    })
}

/// Calls `visit` for each top-level window that the user can see. Returns `None` when Windows does
/// not list the windows, or when `visit` returns false.
#[cfg(target_os = "windows")]
pub(super) fn for_each_visible_window(
    mut visit: impl FnMut(windows_sys::Win32::Foundation::HWND) -> bool,
) -> Option<()> {
    use windows_sys::Win32::Foundation::{BOOL, HWND, LPARAM};
    use windows_sys::Win32::UI::WindowsAndMessaging::{EnumWindows, IsWindowVisible};

    unsafe extern "system" fn enum_proc<F: FnMut(HWND) -> bool>(
        hwnd: HWND,
        lparam: LPARAM,
    ) -> BOOL {
        // SAFETY: `lparam` points to `visit` for the synchronous duration of `EnumWindows`.
        let visit = unsafe { &mut *(lparam as *mut F) };
        // SAFETY: `EnumWindows` passes the handle of a top-level window.
        let is_visible = unsafe { IsWindowVisible(hwnd) } != 0;
        let cloaked = if is_visible {
            cloaked_state(hwnd)
        } else {
            None
        };
        BOOL::from(!is_on_screen(is_visible, cloaked) || visit(hwnd))
    }

    fn procedure_of<F: FnMut(HWND) -> bool>(
        _: &F,
    ) -> unsafe extern "system" fn(HWND, LPARAM) -> BOOL {
        enum_proc::<F>
    }

    let procedure = procedure_of(&visit);
    // SAFETY: `visit` outlives the synchronous call, and `procedure` has its type.
    let listed = unsafe { EnumWindows(Some(procedure), std::ptr::from_mut(&mut visit) as LPARAM) };
    (listed != 0).then_some(())
}

/// Lists the visible windows that have a title, for a query and for a window action. Each one
/// has the ID of the display that shows most of it.
#[cfg(target_os = "windows")]
#[must_use]
pub fn list_titled_windows(displays: &[ComputerDisplay]) -> Vec<ComputerWindow> {
    let mut windows = Vec::new();
    // A failure gives the windows that Windows listed until then.
    let _ = for_each_visible_window(|hwnd| {
        if let Some(raw) = read_window(hwnd).filter(|raw| !raw.title.is_empty()) {
            let display_id = display_for_rect(displays, &raw.bounds)
                .map_or("", |display| display.display_id.as_str());
            windows.push(computer_window(raw, display_id));
        }
        true
    });
    windows
}

#[cfg(not(target_os = "windows"))]
#[must_use]
pub const fn list_titled_windows(_displays: &[ComputerDisplay]) -> Vec<ComputerWindow> {
    Vec::new()
}

/// Returns the window that receives keyboard input.
#[cfg(target_os = "windows")]
#[must_use]
pub fn focused_window() -> Option<ComputerWindow> {
    use windows_sys::Win32::UI::WindowsAndMessaging::GetForegroundWindow;

    // SAFETY: The call takes no arguments.
    let hwnd = unsafe { GetForegroundWindow() };
    read_window(hwnd).map(|raw| computer_window(raw, ""))
}

#[cfg(not(target_os = "windows"))]
#[must_use]
pub const fn focused_window() -> Option<ComputerWindow> {
    None
}

/// Returns the process of the window that receives keyboard input.
#[cfg(target_os = "windows")]
#[must_use]
pub fn focused_process() -> Option<u32> {
    use windows_sys::Win32::UI::WindowsAndMessaging::GetForegroundWindow;

    // SAFETY: The call takes no arguments.
    window_process(unsafe { GetForegroundWindow() })
}

#[cfg(not(target_os = "windows"))]
#[must_use]
pub const fn focused_process() -> Option<u32> {
    None
}

/// Returns the process of the window that receives pointer input at a pixel of the desktop.
#[cfg(target_os = "windows")]
#[must_use]
pub fn process_at(x: i32, y: i32) -> Option<u32> {
    use windows_sys::Win32::Foundation::POINT;
    use windows_sys::Win32::UI::WindowsAndMessaging::WindowFromPoint;

    // SAFETY: The call only looks up a window.
    window_process(unsafe { WindowFromPoint(POINT { x, y }) })
}

#[cfg(not(target_os = "windows"))]
#[must_use]
pub const fn process_at(_x: i32, _y: i32) -> Option<u32> {
    None
}

#[cfg(target_os = "windows")]
fn window_process(hwnd: windows_sys::Win32::Foundation::HWND) -> Option<u32> {
    use windows_sys::Win32::UI::WindowsAndMessaging::GetWindowThreadProcessId;

    let mut pid = 0_u32;
    // SAFETY: `pid` is a writable out-pointer, and the OS validates the handle.
    unsafe { GetWindowThreadProcessId(hwnd, &raw mut pid) };
    (pid != 0).then_some(pid)
}

/// Returns the top-level window that receives pointer input at a pixel of the desktop.
///
/// Windows resolves the point itself. A window list cannot: a click passes through a layered
/// window such as the HUD, and the documentation of `EnumWindows` states no order.
#[cfg(target_os = "windows")]
#[must_use]
pub fn window_at(x: i32, y: i32) -> Option<ComputerWindow> {
    use windows_sys::Win32::Foundation::POINT;
    use windows_sys::Win32::UI::WindowsAndMessaging::{GetAncestor, WindowFromPoint, GA_ROOT};

    // SAFETY: Both calls only look up a window, and the OS validates the handle.
    let root = unsafe { GetAncestor(WindowFromPoint(POINT { x, y }), GA_ROOT) };
    read_window(root).map(|raw| computer_window(raw, ""))
}

#[cfg(not(target_os = "windows"))]
#[must_use]
pub const fn window_at(_x: i32, _y: i32) -> Option<ComputerWindow> {
    None
}

pub(super) fn is_packaged_app_id(id: &str) -> bool {
    let Some((package_family, app_id)) = id.split_once('!') else {
        return false;
    };
    let Some((package, publisher_id)) = package_family.rsplit_once('_') else {
        return false;
    };
    !package.is_empty()
        && !app_id.is_empty()
        && publisher_id.len() == 13
        && [package, app_id].into_iter().all(|part| {
            part.bytes()
                .all(|byte| byte.is_ascii_alphanumeric() || matches!(byte, b'.' | b'-'))
        })
        && publisher_id
            .bytes()
            .all(|byte| byte.is_ascii_alphanumeric())
}

/// Launches a package that Windows has registered for the current user.
#[cfg(target_os = "windows")]
#[must_use]
pub fn open_packaged_app(_: &InputPermit, id: &str) -> bool {
    use windows::core::PCWSTR;
    use windows::Win32::System::Com::{CoCreateInstance, CLSCTX_INPROC_SERVER};
    use windows::Win32::UI::Shell::{
        ApplicationActivationManager, IApplicationActivationManager, AO_NOERRORUI,
    };

    let id = id
        .encode_utf16()
        .chain(std::iter::once(0))
        .collect::<Vec<_>>();
    // SAFETY: The backend keeps COM initialized. The API receives a NUL-terminated registered
    // application ID and no launch arguments.
    unsafe {
        CoCreateInstance::<_, IApplicationActivationManager>(
            &ApplicationActivationManager,
            None,
            CLSCTX_INPROC_SERVER,
        )
        .and_then(|manager| {
            manager.ActivateApplication(PCWSTR(id.as_ptr()), PCWSTR::null(), AO_NOERRORUI)
        })
        .is_ok()
    }
}

#[cfg(not(target_os = "windows"))]
#[must_use]
pub fn open_packaged_app(_: &InputPermit, _id: &str) -> bool {
    false
}

#[cfg(target_os = "windows")]
fn current_window_handle(window: &ComputerWindow) -> Option<windows_sys::Win32::Foundation::HWND> {
    use windows_sys::Win32::UI::WindowsAndMessaging::GetWindowThreadProcessId;

    let raw = window_handle(&window.window_id)?;
    let hwnd = raw as windows_sys::Win32::Foundation::HWND;
    let mut pid = 0;
    // SAFETY: pid is a writable stack slot and the OS validates the window handle.
    let thread = unsafe { GetWindowThreadProcessId(hwnd, &raw mut pid) };
    (thread != 0 && pid != 0 && pid as i32 == window.pid).then_some(hwnd)
}

/// How long a window action waits for the application that owns the window.
#[cfg(target_os = "windows")]
const WINDOW_ANSWER_LIMIT: std::time::Duration = std::time::Duration::from_millis(300);

/// Reports whether `check` becomes true within `WINDOW_ANSWER_LIMIT`.
#[cfg(target_os = "windows")]
fn becomes_true(mut check: impl FnMut() -> bool) -> bool {
    let deadline = std::time::Instant::now() + WINDOW_ANSWER_LIMIT;
    loop {
        if check() {
            return true;
        }
        if std::time::Instant::now() >= deadline {
            return false;
        }
        std::thread::sleep(std::time::Duration::from_millis(10));
    }
}

/// Reports whether an application answered a request to move or resize its window.
///
/// Each pair is a position or a size. An application can limit the size of its window, so a
/// change to another value is an answer also. An unchanged value is one only when it was
/// already the wanted one.
#[must_use]
pub fn window_answered(before: (f64, f64), now: (f64, f64), wanted: (f64, f64)) -> bool {
    now == wanted || now != before
}

/// Activates a window, and restores a minimized one first.
#[cfg(target_os = "windows")]
fn focus_window(hwnd: windows_sys::Win32::Foundation::HWND) -> bool {
    use windows_sys::Win32::System::Threading::{AttachThreadInput, GetCurrentThreadId};
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        GetForegroundWindow, GetWindowThreadProcessId, IsHungAppWindow, IsIconic,
        SetForegroundWindow, ShowWindowAsync, SW_RESTORE,
    };

    // SAFETY: Each call takes a window handle, which the OS validates, or no argument.
    let is_focused = || unsafe { GetForegroundWindow() == hwnd };
    // SAFETY: As above. The request goes to the message queue of the window, so an application
    // that does not answer cannot block this thread.
    unsafe {
        if IsIconic(hwnd) != 0 {
            ShowWindowAsync(hwnd, SW_RESTORE);
        }
        if SetForegroundWindow(hwnd) != 0 && becomes_true(is_focused) {
            return true;
        }
    }
    // Windows refuses the change while another program has the input. A thread that shares the
    // input of the foreground thread may make it. An application that does not answer would
    // block the shared input.
    // SAFETY: As above. The same two threads are detached again.
    unsafe {
        let foreground = GetForegroundWindow();
        if foreground.is_null() || IsHungAppWindow(foreground) != 0 || IsHungAppWindow(hwnd) != 0 {
            return false;
        }
        let own_thread = GetCurrentThreadId();
        let foreground_thread = GetWindowThreadProcessId(foreground, std::ptr::null_mut());
        if AttachThreadInput(own_thread, foreground_thread, 1) == 0 {
            return false;
        }
        SetForegroundWindow(hwnd);
        AttachThreadInput(own_thread, foreground_thread, 0);
    }
    becomes_true(is_focused)
}

/// Moves or resizes a window, and waits for the answer of its application. Windows posts the
/// request, so an application that does not answer cannot block this thread.
#[cfg(target_os = "windows")]
fn place_window(
    hwnd: windows_sys::Win32::Foundation::HWND,
    (x, y): (i32, i32),
    is_move: bool,
) -> bool {
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        SetWindowPos, SWP_ASYNCWINDOWPOS, SWP_NOACTIVATE, SWP_NOMOVE, SWP_NOSIZE, SWP_NOZORDER,
    };

    let read = || {
        window_bounds(hwnd).map(|area| {
            if is_move {
                (area.x, area.y)
            } else {
                (area.width, area.height)
            }
        })
    };
    let Some(before) = read() else {
        return false;
    };
    let unchanged = if is_move { SWP_NOSIZE } else { SWP_NOMOVE };
    let flags = SWP_ASYNCWINDOWPOS | SWP_NOACTIVATE | SWP_NOZORDER | unchanged;
    // SAFETY: The OS validates the handle. The flags make Windows ignore the other two values.
    let is_posted = unsafe { SetWindowPos(hwnd, std::ptr::null_mut(), x, y, x, y, flags) } != 0;
    is_posted
        && becomes_true(|| {
            read().is_some_and(|now| window_answered(before, now, (f64::from(x), f64::from(y))))
        })
}

/// Dispatches a window action to a current ordinary top-level window.
#[cfg(target_os = "windows")]
#[must_use]
pub(crate) fn control_window(
    _: &InputPermit,
    window: &ComputerWindow,
    change: WindowChange,
) -> bool {
    use windows_sys::Win32::UI::WindowsAndMessaging::{PostMessageW, WM_CLOSE};

    let Some(hwnd) = current_window_handle(window) else {
        return false;
    };
    match change {
        WindowChange::Focus => focus_window(hwnd),
        // SAFETY: hwnd identifies a window owned by the expected application.
        WindowChange::Close => unsafe { PostMessageW(hwnd, WM_CLOSE, 0, 0) != 0 },
        WindowChange::Move(x, y) => place_window(hwnd, (x as i32, y as i32), true),
        WindowChange::Resize(width, height) => {
            place_window(hwnd, (width as i32, height as i32), false)
        }
    }
}

#[cfg(not(target_os = "windows"))]
#[must_use]
pub(crate) fn control_window(
    _: &InputPermit,
    _window: &ComputerWindow,
    _change: WindowChange,
) -> bool {
    false
}

/// Selects an exact native Win32 menu path in the current window.
///
/// # Errors
/// Returns the reason when it selects nothing.
#[cfg(target_os = "windows")]
pub(crate) fn select_menu_item(
    _: &InputPermit,
    window: &ComputerWindow,
    path: &[String],
) -> Result<(), MenuMiss> {
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        GetForegroundWindow, GetMenu, GetMenuItemCount, GetMenuItemInfoW, GetMenuState,
        PostMessageW, MENUITEMINFOW, MF_BYPOSITION, MF_DISABLED, MF_GRAYED, MIIM_ID, MIIM_STRING,
        MIIM_SUBMENU, WM_COMMAND,
    };

    let hwnd = current_window_handle(window).ok_or(MenuMiss::NotRun)?;
    // SAFETY: The OS validates hwnd and the returned menu handle belongs to the foreground window.
    let mut menu = unsafe { GetMenu(hwnd) };
    if menu.is_null() {
        return Err(MenuMiss::NoMenuBar);
    }
    for (level, title) in path.iter().enumerate() {
        // SAFETY: The OS validates menu.
        let count = unsafe { GetMenuItemCount(menu) }.max(0);
        let mut selected = None;
        let mut entries = Vec::new();
        for index in 0..count as u32 {
            // SAFETY: A zeroed MENUITEMINFOW is valid with cbSize and fMask initialized.
            let mut item: MENUITEMINFOW = unsafe { std::mem::zeroed() };
            item.cbSize = std::mem::size_of::<MENUITEMINFOW>() as u32;
            item.fMask = MIIM_STRING | MIIM_ID | MIIM_SUBMENU;
            // SAFETY: The first query supplies the label length. item is a writable stack slot.
            if unsafe { GetMenuItemInfoW(menu, index, 1, &raw mut item) } == 0 {
                continue;
            }
            let mut label = vec![0; item.cch as usize + 1];
            item.dwTypeData = label.as_mut_ptr();
            item.cch += 1;
            // SAFETY: dwTypeData points at label, which holds cch writable UTF-16 code units.
            if unsafe { GetMenuItemInfoW(menu, index, 1, &raw mut item) } == 0 {
                continue;
            }
            let label = String::from_utf16_lossy(&label[..item.cch as usize]);
            let label = label
                .split_once('\t')
                .map_or(label.as_str(), |(title, _)| title);
            let label = label
                .replace("&&", "\0")
                .replace('&', "")
                .replace('\0', "&");
            if label == *title {
                if selected.is_some() {
                    return Err(MenuMiss::SeveralEntries { level });
                }
                // SAFETY: The OS validates the menu and index.
                let state = unsafe { GetMenuState(menu, index, MF_BYPOSITION) };
                let is_disabled = state & (MF_DISABLED | MF_GRAYED) != 0;
                selected = Some((item.wID, item.hSubMenu, is_disabled));
            } else if !label.is_empty() {
                entries.push(label);
            }
        }
        let Some((id, submenu, is_disabled)) = selected else {
            return Err(MenuMiss::NoEntry { level, entries });
        };
        if is_disabled {
            return Err(MenuMiss::NotRun);
        }
        if level + 1 == path.len() {
            let is_command = submenu.is_null() && id > 0 && u16::try_from(id).is_ok();
            // SAFETY: The menu command belongs to hwnd and we act only while it is foreground.
            let is_sent = is_command
                && unsafe {
                    GetForegroundWindow() == hwnd
                        && PostMessageW(hwnd, WM_COMMAND, id as usize, 0) != 0
                };
            return if is_sent {
                Ok(())
            } else {
                Err(MenuMiss::NotRun)
            };
        }
        // A command has no entries, and the next level then says so.
        menu = submenu;
    }
    Err(MenuMiss::NotRun)
}

#[cfg(not(target_os = "windows"))]
pub(crate) const fn select_menu_item(
    _: &InputPermit,
    _window: &ComputerWindow,
    _path: &[String],
) -> Result<(), MenuMiss> {
    Err(MenuMiss::NoMenuBar)
}

#[cfg(target_os = "windows")]
fn uia_control_type_label(id: i32) -> &'static str {
    match id {
        50000 => "Button",
        50002 => "CheckBox",
        50003 => "ComboBox",
        50004 => "Edit",
        50005 => "Hyperlink",
        50006 => "Image",
        50007 => "ListItem",
        50008 => "List",
        50009 => "Menu",
        50011 => "MenuItem",
        50013 => "RadioButton",
        50018 => "Tab",
        50019 => "TabItem",
        50020 => "Text",
        50021 => "ToolBar",
        50022 => "ToolTip",
        50023 => "Tree",
        50024 => "TreeItem",
        50029 => "DataItem",
        50030 => "Document",
        50032 => "Window",
        50033 => "Pane",
        _ => "Element",
    }
}

#[cfg(target_os = "windows")]
fn uia_element_to_node(el: &windows::Win32::UI::Accessibility::IUIAutomationElement) -> UiaNode {
    use windows::core::BSTR;
    use windows::Win32::UI::Accessibility::{
        UIA_AriaPropertiesPropertyId, UIA_DocumentControlTypeId, UIA_FrameworkIdPropertyId,
        UIA_ValueValuePropertyId, UIA_PROPERTY_ID,
    };

    // An element without the property gives an empty value of another type.
    let text = |property: UIA_PROPERTY_ID| {
        // SAFETY: The element has the property in its cache.
        unsafe { el.GetCachedPropertyValue(property) }
            .and_then(|value| BSTR::try_from(&value))
            .map(|value| value.to_string())
            .ok()
    };
    // SAFETY: Calling cached property accessors populated by `IUIAutomationCacheRequest`.
    unsafe {
        // An element that does not tell counts as a password field.
        let is_password = !el.CachedIsPassword().is_ok_and(|flag| !flag.as_bool());
        let value = (!is_password)
            .then(|| text(UIA_ValueValuePropertyId))
            .flatten();
        let control_type = el.CachedControlType().unwrap_or_default();
        let aria_properties = text(UIA_AriaPropertiesPropertyId).unwrap_or_default();
        let pid = el.CachedProcessId().unwrap_or(0) as u32;
        let rect = el.CachedBoundingRectangle().unwrap_or_default();
        UiaNode {
            handle: Some(UiaHandle {
                element: Handle::Native(el.clone()),
                window_id: String::new(),
            }),
            pid,
            exe_name: query_process_exe_name(pid),
            control_type: uia_control_type_label(control_type.0).into(),
            name: el.CachedName().map_or_default(|name| name.to_string()),
            has_value: value.is_some(),
            value: value.unwrap_or_default(),
            is_password,
            offscreen: el
                .CachedIsOffscreen()
                .is_ok_and(windows::core::BOOL::as_bool),
            is_web: text(UIA_FrameworkIdPropertyId).as_deref() == Some("Chrome"),
            has_several_lines: control_type == UIA_DocumentControlTypeId
                || aria_properties.contains("multiline=true"),
            is_in_row: false,
            window: None,
            bounds: ComputerRect {
                x: f64::from(rect.left),
                y: f64::from(rect.top),
                width: f64::from((rect.right - rect.left).max(0)),
                height: f64::from((rect.bottom - rect.top).max(0)),
            },
        }
    }
}

/// How long one call waits for an application that does not answer. The thread that calls UI
/// Automation also serves the other sessions. The defaults of Windows are 2 and 20 seconds.
#[cfg(target_os = "windows")]
const UIA_CALL_LIMIT_MS: u32 = 1_000;

#[cfg(target_os = "windows")]
fn create_uia_and_cache() -> Result<
    (
        windows::Win32::UI::Accessibility::IUIAutomation2,
        windows::Win32::UI::Accessibility::IUIAutomationCacheRequest,
    ),
    String,
> {
    use windows::Win32::System::Com::{CoCreateInstance, CLSCTX_INPROC_SERVER};
    use windows::Win32::UI::Accessibility::{
        CUIAutomation8, IUIAutomation2, UIA_AriaPropertiesPropertyId,
        UIA_BoundingRectanglePropertyId, UIA_ControlTypePropertyId, UIA_FrameworkIdPropertyId,
        UIA_IsOffscreenPropertyId, UIA_IsPasswordPropertyId, UIA_NamePropertyId,
        UIA_NativeWindowHandlePropertyId, UIA_ProcessIdPropertyId, UIA_ValueValuePropertyId,
    };

    // SAFETY: The backend keeps COM initialized. Only the class `CUIAutomation8` has the two
    // time limits.
    unsafe {
        let uia: IUIAutomation2 = CoCreateInstance(&CUIAutomation8, None, CLSCTX_INPROC_SERVER)
            .map_err(|e| format!("CoCreateInstance(CUIAutomation8) failed: {e}"))?;
        uia.SetConnectionTimeout(UIA_CALL_LIMIT_MS)
            .and_then(|()| uia.SetTransactionTimeout(UIA_CALL_LIMIT_MS))
            .map_err(|e| format!("IUIAutomation2 refused the time limit: {e}"))?;
        let cache = uia
            .CreateCacheRequest()
            .map_err(|e| format!("IUIAutomation::CreateCacheRequest failed: {e}"))?;
        let _ = cache.AddProperty(UIA_NamePropertyId);
        let _ = cache.AddProperty(UIA_ControlTypePropertyId);
        let _ = cache.AddProperty(UIA_BoundingRectanglePropertyId);
        let _ = cache.AddProperty(UIA_IsPasswordPropertyId);
        let _ = cache.AddProperty(UIA_IsOffscreenPropertyId);
        let _ = cache.AddProperty(UIA_ProcessIdPropertyId);
        let _ = cache.AddProperty(UIA_ValueValuePropertyId);
        let _ = cache.AddProperty(UIA_FrameworkIdPropertyId);
        let _ = cache.AddProperty(UIA_AriaPropertiesPropertyId);
        let _ = cache.AddProperty(UIA_NativeWindowHandlePropertyId);
        Ok((uia, cache))
    }
}

/// The first nodes of an accessibility tree.
#[derive(Clone, Debug, Default)]
pub struct UiaNodes {
    pub nodes: Vec<UiaNode>,
    /// The tree holds more nodes.
    pub is_truncated: bool,
    /// The application left a question without an answer, so nodes can be missing. `is_truncated` is
    /// true then.
    pub is_unanswered: bool,
}

/// The application did not answer, or it refused the answer.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct NoAnswer;

/// The steps through a tree that costs one call to another process for each of them.
trait Tree {
    type Node;

    /// Returns `Ok(None)` for a node without children.
    fn first_child(&self, node: &Self::Node) -> Result<Option<Self::Node>, NoState>;

    /// Returns `Ok(None)` for the last child of its parent.
    fn next_sibling(&self, node: &Self::Node) -> Result<Option<Self::Node>, NoState>;
}

/// What `first_descendants` found.
#[derive(Debug, PartialEq)]
struct Descendants<K> {
    kept: Vec<K>,
    /// The tree holds more, or it can hold more in a part that `NoState` hides.
    is_truncated: bool,
    /// A part of the tree gave no answer.
    is_unanswered: bool,
}

/// Reads the descendants of `root`, each parent before its children, and returns the ones for which
/// `keep` gives a value.
///
/// It ends when it has read `max_read` of them, when it has kept `max_kept` of them, or when `is_late`
/// returns true.
fn first_descendants<T: Tree, K>(
    tree: &T,
    root: &T::Node,
    (max_read, max_kept): (usize, usize),
    mut keep: impl FnMut(&T::Node) -> Option<K>,
    mut is_late: impl FnMut() -> bool,
) -> Descendants<K> {
    let mut found = Descendants {
        kept: Vec::new(),
        is_truncated: false,
        is_unanswered: false,
    };
    let mut read = 0;
    // The ancestors of the last node, and the node itself.
    let mut path: Vec<T::Node> = Vec::new();
    loop {
        if is_late() {
            found.is_truncated = true;
            return found;
        }
        let mut step = |step: Result<Option<T::Node>, NoState>| {
            step.unwrap_or_else(|state| {
                // Nobody knows the siblings of a node that just ended.
                found.is_truncated = true;
                found.is_unanswered |= state == NoState::Silent;
                None
            })
        };
        let mut next = step(tree.first_child(path.last().unwrap_or(root)));
        while next.is_none() {
            let Some(node) = path.pop() else {
                return found;
            };
            next = step(tree.next_sibling(&node));
        }
        let Some(node) = next.filter(|_| read < max_read && found.kept.len() < max_kept) else {
            found.is_truncated = true;
            return found;
        };
        read += 1;
        found.kept.extend(keep(&node));
        path.push(node);
    }
}

/// The control view of UI Automation, whose nodes hold the properties of a cache request.
#[cfg(target_os = "windows")]
struct UiaTree {
    walker: windows::Win32::UI::Accessibility::IUIAutomationTreeWalker,
    cache: windows::Win32::UI::Accessibility::IUIAutomationCacheRequest,
}

/// Tells an element that ended from an application that does not answer.
#[cfg(target_os = "windows")]
fn no_state(error: &windows::core::Error) -> NoState {
    use windows::Win32::UI::Accessibility::UIA_E_ELEMENTNOTAVAILABLE;

    if error.code().0 as u32 == UIA_E_ELEMENTNOTAVAILABLE {
        NoState::Gone
    } else {
        NoState::Silent
    }
}

#[cfg(target_os = "windows")]
impl UiaTree {
    /// A missing element gives an error without a code. Each other error, such as the end of the
    /// time limit, says nothing about the tree.
    fn element(
        result: windows::core::Result<windows::Win32::UI::Accessibility::IUIAutomationElement>,
    ) -> Result<Option<windows::Win32::UI::Accessibility::IUIAutomationElement>, NoState> {
        match result {
            Ok(element) => Ok(Some(element)),
            Err(error) if error.code().is_ok() => Ok(None),
            Err(error) => Err(no_state(&error)),
        }
    }
}

#[cfg(target_os = "windows")]
impl Tree for UiaTree {
    type Node = windows::Win32::UI::Accessibility::IUIAutomationElement;

    fn first_child(&self, node: &Self::Node) -> Result<Option<Self::Node>, NoState> {
        // SAFETY: All three interfaces are valid.
        Self::element(unsafe {
            self.walker
                .GetFirstChildElementBuildCache(node, &self.cache)
        })
    }

    fn next_sibling(&self, node: &Self::Node) -> Result<Option<Self::Node>, NoState> {
        // SAFETY: As above.
        Self::element(unsafe {
            self.walker
                .GetNextSiblingElementBuildCache(node, &self.cache)
        })
    }
}

/// How long the read of a tree may take. An application can answer each call slowly.
#[cfg(target_os = "windows")]
const TREE_READ_LIMIT: std::time::Duration = std::time::Duration::from_secs(2);

/// Reads the nodes of `window` that `search` wants from UI Automation.
///
/// The walk stops at the limits of `search`. `FindAll` is faster for one element, but it always reads the
/// complete tree, and a page in a browser can have tens of thousands of elements.
///
/// # Errors
/// Returns an error when UI Automation does not give the window itself. An empty list would say
/// that the window has no elements.
#[cfg(target_os = "windows")]
pub fn query_live_uia_nodes(
    window: &ComputerWindow,
    search: &ElementSearch,
    poll: &mut dyn FnMut(),
) -> Result<UiaNodes, NoAnswer> {
    use windows::Win32::Foundation::HWND;

    let hwnd = current_window_handle(window).ok_or(NoAnswer)?;
    let (uia, cache) = create_uia_and_cache()
        .inspect_err(|reason| diagnostics::record(diagnostics::UI_AUTOMATION, reason.clone()))
        .map_err(|_| NoAnswer)?;
    diagnostics::clear(diagnostics::UI_AUTOMATION);
    // SAFETY: Calls COM methods on valid `IUIAutomation2` and `IUIAutomationCacheRequest`.
    let (root, walker) = unsafe {
        uia.ElementFromHandleBuildCache(HWND(hwnd), &cache)
            .and_then(|root| Ok((root, uia.ControlViewWalker()?)))
    }
    .map_err(|_| NoAnswer)?;
    let deadline = std::time::Instant::now() + TREE_READ_LIMIT;
    let found = first_descendants(
        &UiaTree { walker, cache },
        &root,
        (search.max_read, search.max_elements),
        |element| Some(uia_element_to_node(element)).filter(|node| node.is_wanted_by(search)),
        || {
            poll();
            std::time::Instant::now() >= deadline
        },
    );
    Ok(UiaNodes {
        nodes: found.kept,
        is_truncated: found.is_truncated,
        is_unanswered: found.is_unanswered,
    })
}

#[cfg(not(target_os = "windows"))]
pub fn query_live_uia_nodes(
    _window: &ComputerWindow,
    _search: &ElementSearch,
    _poll: &mut dyn FnMut(),
) -> Result<UiaNodes, NoAnswer> {
    Err(NoAnswer)
}

/// Reports whether two pointers stand for the same element.
#[cfg(target_os = "windows")]
fn is_same(
    uia: &windows::Win32::UI::Accessibility::IUIAutomation2,
    one: &windows::Win32::UI::Accessibility::IUIAutomationElement,
    other: &windows::Win32::UI::Accessibility::IUIAutomationElement,
) -> bool {
    // SAFETY: All three interfaces are valid.
    unsafe { uia.CompareElements(one, other) }.is_ok_and(windows::core::BOOL::as_bool)
}

/// Gives an element and its parents, the innermost one first. It ends at `TREE_READ_LIMIT`.
#[cfg(target_os = "windows")]
fn with_parents(
    uia: &windows::Win32::UI::Accessibility::IUIAutomation2,
    cache: &windows::Win32::UI::Accessibility::IUIAutomationCacheRequest,
    first: windows::Win32::UI::Accessibility::IUIAutomationElement,
) -> impl Iterator<Item = windows::Win32::UI::Accessibility::IUIAutomationElement> {
    let deadline = std::time::Instant::now() + TREE_READ_LIMIT;
    // SAFETY: The interface is valid.
    let walker = unsafe { uia.ControlViewWalker() }.ok();
    let cache = cache.clone();
    std::iter::successors(Some(first), move |element| {
        // SAFETY: All interfaces are valid. A missing parent gives an error without a code.
        unsafe { walker.as_ref()?.GetParentElementBuildCache(element, &cache) }.ok()
    })
    .take_while(move |_| std::time::Instant::now() < deadline)
}

/// Reads the element at a pixel of the desktop, and up to `max_nodes - 1` of its parents, the
/// innermost one first. The list is empty when no application answers.
#[cfg(target_os = "windows")]
#[must_use]
pub fn hit(x: i32, y: i32, max_nodes: usize) -> Vec<UiaNode> {
    use windows::Win32::Foundation::POINT;

    let Ok((uia, cache)) = create_uia_and_cache() else {
        return Vec::new();
    };
    // SAFETY: Both interfaces are valid.
    let first = unsafe { uia.ElementFromPointBuildCache(POINT { x, y }, &cache) };
    first.map_or_default(|first| {
        with_parents(&uia, &cache, first)
            .take(max_nodes)
            .map(|element| uia_element_to_node(&element))
            .collect()
    })
}

#[cfg(not(target_os = "windows"))]
#[must_use]
pub const fn hit(_x: i32, _y: i32, _max_nodes: usize) -> Vec<UiaNode> {
    Vec::new()
}

/// Reads the element that receives the keyboard.
#[cfg(target_os = "windows")]
#[must_use]
pub fn focused_element() -> Option<UiaNode> {
    let (uia, cache) = create_uia_and_cache().ok()?;
    // SAFETY: Both interfaces are valid.
    let element = unsafe { uia.GetFocusedElementBuildCache(&cache) }.ok()?;
    Some(uia_element_to_node(&element))
}

#[cfg(not(target_os = "windows"))]
#[must_use]
pub const fn focused_element() -> Option<UiaNode> {
    None
}

impl UiaHandle {
    pub(super) fn calendar(&self) -> crate::platform::calendar::Field<Self> {
        #[cfg(not(target_os = "windows"))]
        {
            let _ = self;
            crate::platform::calendar::Field::default()
        }
        #[cfg(target_os = "windows")]
        {
            use crate::platform::calendar::{pattern_hint, Field, Segment};
            use windows::Win32::UI::Accessibility::{
                IUIAutomationRangeValuePattern, UIA_GroupControlTypeId, UIA_RangeValuePatternId,
                UIA_SpinnerControlTypeId,
            };
            let mut result = Field::default();
            let Some(root) = self.element() else {
                return result;
            };
            let Ok((uia, cache)) = create_uia_and_cache() else {
                return result;
            };
            // SAFETY: The retained element belongs to this COM apartment.
            let Ok(walker) = (unsafe { uia.ControlViewWalker() }) else {
                return result;
            };
            // SAFETY: The element is live and the getter does not change it.
            let help = unsafe { root.CurrentHelpText() }.map_or_default(|v| v.to_string());
            result.pattern = pattern_hint(&help);
            let tree = UiaTree { walker, cache };
            let mut queue = std::collections::VecDeque::from([(root.clone(), 0)]);
            let mut count = 0;
            while let Some((parent, depth)) = queue.pop_front() {
                let mut child = tree.first_child(&parent).ok().flatten();
                while let Some(item) = child {
                    count += 1;
                    if count > 32 {
                        if result.segmented {
                            result.parts.clear();
                        }
                        return result;
                    }
                    child = tree.next_sibling(&item).ok().flatten();
                    // SAFETY: The walker returns a cached interface for each child.
                    let kind = unsafe { item.CachedControlType() }.unwrap_or_default();
                    if kind == UIA_GroupControlTypeId && depth < 2 {
                        queue.push_back((item, depth + 1));
                        continue;
                    }
                    if kind != UIA_SpinnerControlTypeId {
                        continue;
                    }
                    result.segmented = true;
                    let node = uia_element_to_node(&item);
                    if node.is_password {
                        continue;
                    }
                    // SAFETY: The property belongs to this UI Automation element.
                    let props =
                        unsafe { item.CurrentAriaProperties() }.map_or_default(|v| v.to_string());
                    let prop = |key: &str| props.split(';').find_map(|p| p.strip_prefix(key));
                    let range = prop("valuemin=")
                        .and_then(|s| s.parse().ok())
                        .zip(prop("valuemax=").and_then(|s| s.parse().ok()));
                    let spoken = prop("valuetext=")
                        .filter(|v| !v.is_empty())
                        .or_else(|| prop("valuenow="))
                        .unwrap_or(&node.value)
                        .to_owned();
                    let shown = crate::platform::calendar::part_value(Some(spoken), range, || {
                        // SAFETY: Both calls use interfaces of this live UI Automation element.
                        let n = unsafe {
                            item.GetCurrentPatternAs::<IUIAutomationRangeValuePattern>(
                                UIA_RangeValuePatternId,
                            )
                            .ok()?
                            .CurrentValue()
                            .ok()?
                        };
                        (n.is_finite() && n >= 0.0 && n <= f64::from(u32::MAX) && n.fract() == 0.0)
                            .then_some(n as u32)
                    })
                    .unwrap_or_default();
                    if let Some(mut handle) = node.handle {
                        handle.window_id.clone_from(&self.window_id);
                        result.parts.push(Segment {
                            handle,
                            label: node.name,
                            range,
                            shown,
                        });
                    }
                }
            }
            result
        }
    }

    pub(super) fn reveal(&self, permit: &InputPermit) -> bool {
        #[cfg(target_os = "windows")]
        {
            use windows::Win32::UI::Accessibility::{
                IUIAutomationScrollItemPattern, UIA_ScrollItemPatternId,
            };
            self.element().is_some_and(|element| {
                // SAFETY: COM remains initialized and the pattern belongs to this live element.
                unsafe {
                    element
                        .GetCurrentPatternAs::<IUIAutomationScrollItemPattern>(
                            UIA_ScrollItemPatternId,
                        )
                        .is_ok_and(|pattern| !permit.is_ended() && pattern.ScrollIntoView().is_ok())
                }
            })
        }
        #[cfg(not(target_os = "windows"))]
        {
            let _ = (self, permit);
            false
        }
    }

    #[cfg_attr(
        not(target_os = "windows"),
        expect(clippy::unused_self, reason = "only Windows has a live UIA element")
    )]
    pub(super) fn parent_label(&self) -> String {
        #[cfg(target_os = "windows")]
        if let Some(((uia, cache), el)) = create_uia_and_cache().ok().zip(self.element()) {
            if let Some(parent) = with_parents(&uia, &cache, el.clone()).nth(1) {
                // SAFETY: The walker returned a cached UI Automation element.
                return unsafe { parent.CachedName() }.map_or_default(|s| s.to_string());
            }
        }
        String::new()
    }

    /// Remembers the window that shows the element.
    #[must_use]
    pub fn in_window(self, window: Option<&ComputerWindow>) -> Self {
        Self {
            window_id: window.map_or_default(|window| window.window_id.clone()),
            ..self
        }
    }

    /// The ID of `in_window`, or an empty text.
    #[must_use]
    pub fn window_id(&self) -> &str {
        &self.window_id
    }

    /// The element at a position on the desktop of a test.
    #[cfg(test)]
    pub const fn synthetic(position: usize) -> Self {
        Self {
            element: Handle::Test(position),
            window_id: String::new(),
        }
    }

    #[cfg(test)]
    #[cfg_attr(
        not(target_os = "windows"),
        expect(clippy::unnecessary_wraps, reason = "only Windows has other elements")
    )]
    pub const fn position(&self) -> Option<usize> {
        match &self.element {
            #[cfg(target_os = "windows")]
            Handle::Native(_) => None,
            Handle::Test(position) => Some(*position),
        }
    }
}

fn window_handle(id: &str) -> Option<usize> {
    id.strip_prefix("hwnd-")?.parse().ok()
}

// An embedded view can have its own native root. Use the window of the snapshot
// only when a live UI Automation ancestor still belongs to it. Stop at a Window
// so an owned dialog never becomes part of the window behind it.
fn containing_root(roots: impl Iterator<Item = (usize, bool)>, window_id: &str) -> Option<usize> {
    let expected = window_handle(window_id);
    let mut nearest = None;
    for (root, is_window) in roots {
        if Some(root) == expected {
            return Some(root);
        }
        nearest.get_or_insert(root);
        if is_window || expected.is_none() {
            break;
        }
    }
    nearest
}

#[cfg(target_os = "windows")]
impl UiaHandle {
    #[cfg_attr(
        not(test),
        expect(
            clippy::unnecessary_wraps,
            reason = "the element of a test desktop is no native one"
        )
    )]
    const fn element(&self) -> Option<&windows::Win32::UI::Accessibility::IUIAutomationElement> {
        match &self.element {
            Handle::Native(element) => Some(element),
            #[cfg(test)]
            Handle::Test(_) => None,
        }
    }

    /// Reads the element again, with the window that shows it now.
    ///
    /// # Errors
    /// Returns an error for an element that is gone, and without an answer.
    pub fn read(&self) -> Result<UiaNode, NoState> {
        use windows_sys::Win32::UI::WindowsAndMessaging::{GetAncestor, GA_ROOT};

        let (uia, cache) = create_uia_and_cache().map_err(|_| NoState::Silent)?;
        let element = self.element().ok_or(NoState::Gone)?;
        // SAFETY: Both interfaces are valid.
        let element =
            unsafe { element.BuildUpdatedCache(&cache) }.map_err(|error| no_state(&error))?;
        let mut node = uia_element_to_node(&element);
        // Most elements have no window of their own.
        let roots = with_parents(&uia, &cache, element).filter_map(|element| {
            // SAFETY: The element has both properties in its cache.
            let (kind, handle) = unsafe {
                (
                    element.CachedControlType(),
                    element.CachedNativeWindowHandle(),
                )
            };
            let kind = uia_control_type_label(kind.map_or(0, |kind| kind.0));
            node.is_in_row |= is_row(kind);
            let handle = handle.ok().filter(|handle| !handle.is_invalid())?;
            // SAFETY: The call only looks up a window, and the OS validates the handle.
            let root = unsafe { GetAncestor(handle.0, GA_ROOT) };
            (!root.is_null()).then_some((root as usize, kind == "Window" && root == handle.0))
        });
        node.window = containing_root(roots, self.window_id())
            .and_then(|root| read_window(root as _))
            .map(|raw| computer_window(raw, ""));
        Ok(node)
    }

    /// The standard Win32 Edit control does not implement Ctrl+A on its own.
    #[must_use]
    pub fn is_win32_edit(&self) -> bool {
        self.element().is_some_and(|element| {
            // SAFETY: The caller holds a live UI Automation interface.
            unsafe { element.CurrentClassName() }
                .is_ok_and(|class| class.to_string().eq_ignore_ascii_case("Edit"))
        })
    }

    /// A combo box can delegate the keyboard to its Edit child.
    /// A missing focus property does not prove that a field needs direct input.
    #[must_use]
    pub fn cannot_take_keys(&self) -> bool {
        use windows::Win32::UI::Accessibility::UIA_ComboBoxControlTypeId;
        self.element().is_some_and(|element| {
            // SAFETY: The caller holds a live UI Automation interface.
            unsafe {
                element
                    .CurrentIsKeyboardFocusable()
                    .is_ok_and(|flag| !flag.as_bool())
                    && element
                        .CurrentControlType()
                        .is_ok_and(|kind| kind != UIA_ComboBoxControlTypeId)
            }
        })
    }

    /// Replaces the value of the element through `ValuePattern`. Returns false when the application
    /// refuses it, and when the permit ended while it gave the pattern.
    #[must_use]
    pub fn set_value(&self, permit: &InputPermit, text: &str) -> bool {
        use windows::core::BSTR;
        use windows::Win32::UI::Accessibility::{IUIAutomationValuePattern, UIA_ValuePatternId};

        self.element().is_some_and(|element| {
            // SAFETY: The element and its pattern are valid interfaces.
            unsafe {
                element
                    .GetCurrentPatternAs::<IUIAutomationValuePattern>(UIA_ValuePatternId)
                    .is_ok_and(|pattern| {
                        !permit.is_ended() && pattern.SetValue(&BSTR::from(text)).is_ok()
                    })
            }
        })
    }

    /// Presses the element through `InvokePattern`. Returns false when it is no button, and when the
    /// permit ended while the application gave the pattern.
    #[must_use]
    pub fn invoke(&self, permit: &InputPermit) -> bool {
        use windows::Win32::UI::Accessibility::{
            IUIAutomationInvokePattern, UIA_InvokePatternId, UIA_E_TIMEOUT,
        };

        // An application that opens a dialog can answer only after the dialog closed. It received
        // the request, and a second one would press the button again.
        let is_received = |error: windows::core::Error| error.code().0 as u32 == UIA_E_TIMEOUT;
        self.element().is_some_and(|element| {
            // SAFETY: The element and its pattern are valid interfaces.
            unsafe {
                element
                    .GetCurrentPatternAs::<IUIAutomationInvokePattern>(UIA_InvokePatternId)
                    .is_ok_and(|pattern| {
                        !permit.is_ended() && pattern.Invoke().map_or_else(is_received, |()| true)
                    })
            }
        })
    }

    #[must_use]
    pub fn set_focus(&self, _: &InputPermit) -> bool {
        // SAFETY: The interface is valid.
        self.element()
            .is_some_and(|element| unsafe { element.SetFocus() }.is_ok())
    }

    /// Reports whether `outer` is this element or a parent of it, at any distance.
    #[must_use]
    pub fn is_inside(&self, outer: &Self) -> bool {
        let Some(((uia, cache), (inner, outer))) = create_uia_and_cache()
            .ok()
            .zip(self.element().zip(outer.element()))
        else {
            return false;
        };
        with_parents(&uia, &cache, inner.clone()).any(|element| is_same(&uia, &element, outer))
    }
}

/// Only a test compiles this module for another system.
#[cfg(not(target_os = "windows"))]
#[expect(clippy::unused_self, reason = "only Windows has the elements")]
impl UiaHandle {
    pub const fn read(&self) -> Result<UiaNode, NoState> {
        Err(NoState::Gone)
    }

    #[must_use]
    pub const fn is_win32_edit(&self) -> bool {
        false
    }

    #[must_use]
    pub const fn cannot_take_keys(&self) -> bool {
        false
    }

    #[must_use]
    pub const fn set_value(&self, _: &InputPermit, _text: &str) -> bool {
        false
    }

    #[must_use]
    pub const fn invoke(&self, _: &InputPermit) -> bool {
        false
    }

    #[must_use]
    pub const fn set_focus(&self, _: &InputPermit) -> bool {
        false
    }

    #[must_use]
    pub const fn is_inside(&self, _outer: &Self) -> bool {
        false
    }
}

/// Describes an element that the user picked. The Worker assigns the ID of the pick.
#[must_use]
pub fn pick_of_element(
    element: Element,
    ref_id: String,
    display_id: String,
    session_generation: u64,
) -> ComputerPick {
    ComputerPick {
        display_id,
        ref_id,
        breadcrumb: format!("{} > {}", element.app_name, element.role),
        // The text of an input is its value, and its name is only the label.
        ocr_text: if element.value.is_empty() {
            element.name.clone()
        } else {
            element.value
        },
        app_id: element.app_id,
        app_name: element.app_name,
        role: element.role,
        name: element.name,
        bounds: Some(element.bounds),
        session_generation,
        ..Default::default()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_web_view_can_have_a_native_root_inside_another_window() {
        // Windows Search gives the WebView pane its own root. The next pane belongs to
        // the window from which UI Automation found the result.
        let roots = [(131_756, false), (66_048, false), (66_048, true)];
        assert_eq!(
            containing_root(roots.into_iter(), "hwnd-66048"),
            Some(66_048)
        );
        for missing in ["", "hwnd-x", "hwnd-999"] {
            assert_eq!(containing_root(roots.into_iter(), missing), Some(131_756));
        }
        let dialog = [(19, true), (66_048, true)];
        assert_eq!(containing_root(dialog.into_iter(), "hwnd-66048"), Some(19));
        assert_eq!(
            containing_root([(19, false)].into_iter(), "hwnd-66048"),
            Some(19)
        );
        assert_eq!(containing_root(std::iter::empty(), "hwnd-66048"), None);
    }

    #[test]
    fn action_dispatch_open_accepts_registered_package_identifiers() {
        assert!(is_packaged_app_id(
            "Microsoft.WindowsNotepad_8wekyb3d8bbwe!App"
        ));
        for invalid in [
            "",
            "Notepad.exe",
            r"C:\Windows\Notepad.exe",
            "package_publisher!App!Other",
            "package_8wekyb3d8bbwe!App --arguments",
        ] {
            assert!(!is_packaged_app_id(invalid));
        }
    }

    fn rect(x: f64, y: f64, width: f64, height: f64) -> ComputerRect {
        ComputerRect {
            x,
            y,
            width,
            height,
        }
    }

    fn display() -> ComputerDisplay {
        ComputerDisplay {
            origin_x: -1920,
            physical_width: 1920,
            physical_height: 1080,
            ..Default::default()
        }
    }

    fn raw_window(exe_name: Option<&str>, title: &str) -> RawWindow {
        RawWindow {
            handle: 7,
            pid: 40,
            exe_name: exe_name.map(Into::into),
            title: title.into(),
            bounds: rect(-1000.0, 0.0, 500.0, 400.0),
            focused: true,
        }
    }

    #[test]
    fn a_window_has_the_name_of_its_program_and_its_title() {
        let describe = |exe_name, title| computer_window(raw_window(exe_name, title), "win-1");

        let vault = describe(Some("1Password.exe"), "Vault");
        assert_eq!(
            (vault.app_id.as_str(), vault.app_name.as_str()),
            ("1Password.exe", "1Password")
        );
        assert_eq!((vault.title.as_str(), vault.pid), ("Vault", 40));
        assert_eq!(
            (vault.window_id.as_str(), vault.display_id.as_str()),
            ("hwnd-7", "win-1")
        );

        // Windows does not let the companion read each process.
        let unknown = describe(None, "Registry Editor");
        assert_eq!(
            (unknown.app_id.as_str(), unknown.app_name.as_str()),
            ("pid-40", "pid-40")
        );
        assert_eq!(unknown.title, "Registry Editor");
    }

    #[test]
    fn a_window_belongs_to_the_display_that_shows_most_of_it() {
        let main = ComputerDisplay {
            display_id: "win-1".into(),
            physical_width: 2560,
            physical_height: 1440,
            ..Default::default()
        };
        let left = ComputerDisplay {
            display_id: "win-2".into(),
            ..display()
        };
        let displays = [main, left];
        let id = |bounds| {
            display_for_rect(&displays, &bounds).map(|display| display.display_id.as_str())
        };
        assert_eq!(id(rect(100.0, 100.0, 800.0, 600.0)), Some("win-1"));
        assert_eq!(id(rect(-1900.0, 100.0, 800.0, 600.0)), Some("win-2"));
        assert_eq!(id(rect(-600.0, 0.0, 1000.0, 600.0)), Some("win-2"));
        assert_eq!(id(rect(-400.0, 0.0, 1000.0, 600.0)), Some("win-1"));
        assert_eq!(id(rect(-500.0, 0.0, 1000.0, 600.0)), Some("win-1"), "equal");
        // Windows moves a minimized window to this position.
        assert_eq!(id(rect(-32_000.0, -32_000.0, 160.0, 28.0)), None);
        assert_eq!(id(rect(0.0, 0.0, 0.0, 0.0)), None);
        assert_eq!(display_for_rect(&[], &rect(0.0, 0.0, 10.0, 10.0)), None);
    }

    #[test]
    fn a_window_of_another_virtual_desktop_is_not_on_the_screen() {
        assert!(is_on_screen(true, Some(0)));
        // The application, the shell or the owner of the window can cloak it.
        for cloaked in [1, 2, 4] {
            assert!(!is_on_screen(true, Some(cloaked)));
        }
        assert!(is_on_screen(true, None), "nobody knows the state");
        assert!(!is_on_screen(false, Some(0)) && !is_on_screen(false, None));
    }

    #[test]
    fn a_process_with_higher_rights_receives_no_input() {
        const MEDIUM: u32 = 0x2000;
        const HIGH: u32 = 0x3000;
        assert!(can_receive_input(Some(MEDIUM), Some(MEDIUM)));
        assert!(can_receive_input(Some(MEDIUM), Some(0x1000)), "a sandbox");
        assert!(!can_receive_input(Some(MEDIUM), Some(HIGH)));
        assert!(!can_receive_input(Some(MEDIUM), None));
        assert!(can_receive_input(Some(HIGH), Some(HIGH)));
    }

    #[test]
    fn a_window_action_succeeds_only_after_an_answer() {
        let (before, wanted) = ((10.0, 10.0), (50.0, 60.0));
        assert!(window_answered(before, wanted, wanted));
        assert!(window_answered(before, (50.0, 90.0), wanted), "a limit");
        assert!(!window_answered(before, before, wanted), "no answer");
        assert!(window_answered(wanted, wanted, wanted), "nothing to do");
    }

    #[test]
    fn the_name_of_a_program_has_no_suffix_in_any_case() {
        for (exe_name, name) in [
            ("App.Exe", "App"),
            ("notepad.exe", "notepad"),
            ("SETUP.EXE", "SETUP"),
            ("my.tool.exe", "my.tool"),
            ("App.scr", "App.scr"),
            (".exe", ".exe"),
            ("System", "System"),
        ] {
            assert_eq!(app_name_from_exe(exe_name), name);
        }
    }

    /// A tree in which each node lists the numbers of its children.
    struct NumberTree {
        children: Vec<Vec<usize>>,
        steps: std::cell::Cell<usize>,
        /// The node that gives neither its children nor its next sibling, and why.
        unknown: Option<(usize, NoState)>,
    }

    impl NumberTree {
        /// 0 is the root, and the numbers are in document order.
        fn new(children: &[&[usize]]) -> Self {
            Self {
                children: children.iter().map(|list| list.to_vec()).collect(),
                steps: std::cell::Cell::new(0),
                unknown: None,
            }
        }

        fn step(&self, node: usize) -> Result<(), NoState> {
            self.steps.set(self.steps.get() + 1);
            match self.unknown {
                Some((unknown, state)) if unknown == node => Err(state),
                _ => Ok(()),
            }
        }
    }

    impl Tree for NumberTree {
        type Node = usize;

        fn first_child(&self, node: &usize) -> Result<Option<usize>, NoState> {
            self.step(*node)?;
            let children = self.children.get(*node);
            Ok(children.and_then(|children| children.first().copied()))
        }

        fn next_sibling(&self, node: &usize) -> Result<Option<usize>, NoState> {
            self.step(*node)?;
            let siblings = self.children.iter().find(|list| list.contains(node));
            let mut after = siblings
                .into_iter()
                .flatten()
                .skip_while(|sibling| *sibling != node);
            Ok(after.nth(1).copied())
        }
    }

    /// Reads the first nodes of a tree, as a snapshot does.
    fn read_first(
        tree: &NumberTree,
        limit: usize,
        is_late: impl FnMut() -> bool,
    ) -> (Vec<usize>, bool) {
        let found = first_descendants(tree, &0, (limit, limit), |node| Some(*node), is_late);
        assert!(!found.is_unanswered);
        (found.kept, found.is_truncated)
    }

    #[test]
    fn a_search_counts_only_the_nodes_that_it_keeps() {
        // 1 has the children 2 and 4, and 3 is below 2.
        let tree = NumberTree::new(&[&[1, 5], &[2, 4], &[3], &[], &[], &[]]);
        let find = |is_wanted: fn(&usize) -> bool, max_read, max_kept| {
            let keep = |node: &usize| Some(*node).filter(is_wanted);
            let found = first_descendants(&tree, &0, (max_read, max_kept), keep, || false);
            (found.kept, found.is_truncated)
        };
        let is_odd = |node: &usize| node % 2 == 1;
        assert_eq!(find(is_odd, 10, 10), (vec![1, 3, 5], false));
        // No more nodes follow the last match.
        assert_eq!(find(is_odd, 10, 3), (vec![1, 3, 5], false));
        assert_eq!(find(is_odd, 10, 2), (vec![1, 3], true));
        assert_eq!(find(is_odd, 3, 10), (vec![1, 3], true));
        assert_eq!(find(|_| false, 10, 1), (vec![], false));
        assert_eq!(find(|_| false, 4, 1), (vec![], true));
    }

    #[test]
    fn a_search_never_compares_the_value_of_a_password_field() {
        let query = crate::proto::leapmux::v1::ComputerFindQuery {
            text: "SECRET".into(),
            ..Default::default()
        };
        let search = ElementSearch::find(&query).unwrap();
        let mut field = node("notepad.exe", "PIN");
        assert!(field.is_wanted_by(&search));
        field.is_password = true;
        assert!(!field.is_wanted_by(&search));
    }

    #[test]
    fn a_part_of_a_tree_without_an_answer_makes_the_snapshot_incomplete() {
        let mut tree = NumberTree::new(&[&[1, 5], &[2, 4], &[3], &[], &[], &[]]);
        let mut read = |unknown| {
            tree.unknown = Some(unknown);
            first_descendants(&tree, &0, (10, 10), |node| Some(*node), || false)
        };
        let found = |kept: &[usize], is_unanswered| Descendants {
            kept: kept.to_vec(),
            is_truncated: true,
            is_unanswered,
        };
        // Nobody knows what is below 2 and after it. The other parts are still useful.
        assert_eq!(read((2, NoState::Silent)), found(&[1, 2, 5], true));
        assert_eq!(read((0, NoState::Silent)), found(&[], true));
        // The application answered that 2 ended.
        assert_eq!(read((2, NoState::Gone)), found(&[1, 2, 5], false));
    }

    #[test]
    fn a_snapshot_reads_the_tree_in_document_order_up_to_its_limit() {
        // 1 has the children 2 and 4, and 3 is below 2.
        let tree = NumberTree::new(&[&[1, 5], &[2, 4], &[3], &[], &[], &[]]);
        let read = |limit| read_first(&tree, limit, || false);
        assert_eq!(read(10), (vec![1, 2, 3, 4, 5], false));
        assert_eq!(read(5), (vec![1, 2, 3, 4, 5], false));
        assert_eq!(read(4), (vec![1, 2, 3, 4], true));
        assert_eq!(read(0), (vec![], true));
        assert_eq!(
            read_first(&NumberTree::new(&[]), 10, || false),
            (vec![], false)
        );
    }

    #[test]
    fn a_snapshot_of_a_large_page_does_not_read_all_of_it() {
        let children: Vec<usize> = (1..=50_000).collect();
        let tree = NumberTree::new(&[&children]);
        let (nodes, is_truncated) = read_first(&tree, 200, || false);
        assert_eq!((nodes.len(), is_truncated), (200, true));
        assert!(tree.steps.get() <= 402, "{} steps", tree.steps.get());

        // An application that answers slowly ends the read.
        let mut steps = 0;
        let (nodes, is_truncated) = read_first(&tree, 200, || {
            steps += 1;
            steps > 3
        });
        assert_eq!((nodes, is_truncated), (vec![1, 2, 3], true));
    }

    fn node(exe_name: &str, name: &str) -> UiaNode {
        UiaNode {
            pid: 40,
            exe_name: Some(exe_name.into()),
            control_type: "Text".into(),
            name: name.into(),
            value: "secret-value".into(),
            bounds: rect(-900.0, 100.0, 60.0, 28.0),
            ..Default::default()
        }
    }

    #[test]
    fn only_a_password_field_has_no_text() {
        let element = |node, title| {
            let window = computer_window(raw_window(Some("firefox.exe"), title), "");
            element_from_node(node, Some(&window), &display())
        };

        let mut unknown = node("", "Save");
        unknown.exe_name = None;
        for (node, app_name) in [
            (node("notepad.exe", "Save"), "notepad"),
            (node("1Password.exe", "Save"), "1Password"),
            (unknown, "pid-40"),
        ] {
            let visible = element(node, "Bitwarden Web Vault");
            assert!(!visible.redacted);
            assert_eq!(
                (visible.name.as_str(), visible.value.as_str()),
                ("Save", "secret-value")
            );
            assert_eq!(visible.app_name, app_name);
            assert_eq!(visible.click_point, Some((-870.0, 114.0)));
        }

        let mut password = node("notepad.exe", "Password");
        password.is_password = true;
        let hidden = element(password, "Notes");
        assert!(hidden.redacted);
        assert_eq!(
            (hidden.name.as_str(), hidden.value.as_str()),
            ("Password", "")
        );
    }

    #[test]
    fn a_click_on_an_element_uses_its_part_inside_the_window_and_the_display() {
        let click = |bounds, window_bounds| {
            let mut raw = raw_window(Some("notepad.exe"), "Notes");
            raw.bounds = window_bounds;
            let window = computer_window(raw, "");
            let node = UiaNode {
                bounds,
                ..node("notepad.exe", "Row")
            };
            element_from_node(node, Some(&window), &display()).click_point
        };
        let row = rect(-1000.0, 380.0, 500.0, 40.0);
        let window = rect(-1000.0, 0.0, 500.0, 400.0);
        assert_eq!(click(row, window), Some((-750.0, 390.0)));
        assert_eq!(click(rect(-1000.0, 500.0, 500.0, 40.0), window), None);
        // The window reaches the next display, which this session does not show.
        let wide = rect(-100.0, 0.0, 400.0, 400.0);
        assert_eq!(click(wide, wide), Some((-50.0, 200.0)));
    }

    #[test]
    fn a_pick_holds_the_text_of_an_input_and_never_of_a_password_field() {
        let mut password = node("1Password.exe", "Master key");
        password.is_password = true;
        let element = element_from_node(password, None, &display());
        let input = element_from_node(node("notepad.exe", "Search"), None, &display());
        let pick = pick_of_element(input, "e3".into(), "win-1".into(), 9);
        assert_eq!(
            (pick.name.as_str(), pick.ocr_text.as_str()),
            ("Search", "secret-value")
        );

        let pick = pick_of_element(element, "e4".into(), "win-1".into(), 9);
        assert_eq!(
            (pick.name.as_str(), pick.ref_id.as_str()),
            ("Master key", "e4")
        );
        assert_eq!(pick.ocr_text, "Master key");
        assert_eq!(pick.breadcrumb, "1Password > Text");
        assert!(pick.pick_id.is_empty(), "the Worker assigns the ID");
        assert!(!format!("{pick:?}").contains("secret-value"));
    }
}
