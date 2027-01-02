//! macOS Accessibility (`AXUIElement`) backed by `macos_bridge.m`: the snapshot of a window, the
//! element at a point with its parents, and the application and window actions. The value of a
//! password field never leaves this module.

use std::cell::RefCell;
use std::collections::BTreeMap;
use std::ffi::{c_void, CString};
use std::fmt;
use std::io::{self, Write};

use crate::inspect::ElementSearch;
use crate::platform::action::WindowChange;
use crate::platform::macos::bridge::{self, LmxAxNode, LmxAxNodeList, LmxAxSearch, LmxInputPermit};
use crate::platform::menu::MenuMiss;
use crate::platform::target::{field_area, NativeElement, NoState};
use crate::proto::leapmux::v1::{ComputerApp, ComputerDisplay, ComputerPick, ComputerRect};
use crate::session::InputPermit;
use crate::shots::{click_point, Element};

/// The parts of the bundle IDs of the browsers that use the Chromium code directly.
const CHROMIUM_BROWSERS: &[&str] = &[
    "com.google.chrome",
    "org.chromium.chromium",
    "com.brave.browser",
    "com.microsoft.edgemac",
    "com.operasoftware",
    "com.vivaldi",
    "company.thebrowser.browser",
];

/// The parts of the bundle IDs of Electron applications.
const ELECTRON_APPS: &[&str] = &[
    "electron",
    "com.microsoft.vscode",
    "com.todesktop",
    "com.tinyspeck.slackmacgap",
    "com.hnc.discord",
];

/// Returns the attribute that makes an application build the accessibility tree of its web
/// content, or `None` for an application that always has its tree.
///
/// `AXManualAccessibility` exists only in Electron. A browser builds the tree for a screen
/// reader, which sets `AXEnhancedUserInterface`.
#[must_use]
pub fn tree_attribute(bundle_id: &str) -> Option<&'static str> {
    let bundle_id = bundle_id.to_ascii_lowercase();
    let is_one_of = |hints: &[&str]| hints.iter().any(|hint| bundle_id.contains(hint));
    if is_one_of(CHROMIUM_BROWSERS) {
        Some("AXEnhancedUserInterface")
    } else if is_one_of(ELECTRON_APPS) {
        Some("AXManualAccessibility")
    } else {
        None
    }
}

/// The result of a change to the attribute of `tree_attribute`.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum TreeSwitch {
    Refused,
    Changed,
    /// The attribute had the value before. A screen reader also sets it.
    Unchanged,
}

/// Changes the attribute `attribute` of an application.
#[must_use]
pub fn switch_tree(pid: i32, attribute: &str, is_enabled: bool) -> TreeSwitch {
    let c_attribute = bridge::to_cstring_lossy(attribute);
    // SAFETY: `c_attribute` is a valid C string.
    match unsafe { bridge::lmx_macos_ax_set_app_attribute(pid, c_attribute.as_ptr(), is_enabled) } {
        1 => TreeSwitch::Changed,
        2 => TreeSwitch::Unchanged,
        _ => TreeSwitch::Refused,
    }
}

/// The applications that build their accessibility tree for a session.
#[derive(Debug, Default)]
pub struct EnabledTrees {
    /// The attribute of each process that the session switched on, or `None` for a process that
    /// the session leaves as it is.
    apps: BTreeMap<i32, Option<&'static str>>,
}

impl EnabledTrees {
    /// Makes an application build its tree. Returns whether it only starts to do so now, so that
    /// its web content is not complete yet. A browser waits about two seconds first.
    pub fn enable(
        &mut self,
        app: &ComputerApp,
        switch: &dyn Fn(i32, &str, bool) -> TreeSwitch,
    ) -> bool {
        let Some(attribute) = tree_attribute(&app.app_id) else {
            return false;
        };
        if self.apps.contains_key(&app.pid) {
            return false;
        }
        let result = switch(app.pid, attribute, true);
        if result == TreeSwitch::Refused {
            let _ = writeln!(
                io::stderr(),
                "leapmux-computer-use: {} did not turn on its accessibility tree. A snapshot can miss its web content",
                app.app_id
            );
            return false;
        }
        let is_changed = result == TreeSwitch::Changed;
        self.apps.insert(app.pid, is_changed.then_some(attribute));
        is_changed
    }

    /// Ends the additional work of the applications.
    pub fn disable(&mut self, switch: &dyn Fn(i32, &str, bool) -> TreeSwitch) {
        for (pid, attribute) in std::mem::take(&mut self.apps) {
            if let Some(attribute) = attribute {
                // A process that ended refuses the change.
                let _ = switch(pid, attribute, false);
            }
        }
    }
}

/// The values of `LmxAxState`. Each other one is `LmxAxSilent`.
const PRESENT: i32 = 1;
const GONE: i32 = 2;

/// An element of an application, which stays the same one while it moves or changes. Two handles are
/// equal for the same element.
#[derive(Clone)]
pub struct AxHandle {
    element: Handle,
    /// The process that LeapMux asked for the element, and that owns its window. WebKit draws each
    /// page in a process of its own, so the element itself gives another one.
    app_pid: i32,
    /// Another process draws the element, as the one of a page in Safari.
    is_remote: bool,
}

impl PartialEq for AxHandle {
    fn eq(&self, other: &Self) -> bool {
        self.element == other.element
    }
}

enum Handle {
    /// A retained `AXUIElement`. It is never null.
    Native(*const c_void),
    /// The position of the element on the desktop of a test.
    #[cfg(test)]
    Test(usize),
}

// SAFETY: An `AXUIElement` is an immutable object, and Core Foundation counts its owners atomically.
unsafe impl Send for Handle {}
// SAFETY: As above.
unsafe impl Sync for Handle {}

impl Clone for Handle {
    fn clone(&self) -> Self {
        match self {
            // SAFETY: The element is live, because this handle retains it.
            Self::Native(element) => Self::Native(unsafe { bridge::lmx_macos_ax_retain(*element) }),
            #[cfg(test)]
            Self::Test(position) => Self::Test(*position),
        }
    }
}

impl Drop for Handle {
    fn drop(&mut self) {
        match self {
            // SAFETY: This handle retained the element once.
            Self::Native(element) => unsafe { bridge::lmx_macos_ax_release(*element) },
            #[cfg(test)]
            Self::Test(_) => {}
        }
    }
}

impl PartialEq for Handle {
    fn eq(&self, other: &Self) -> bool {
        match (self, other) {
            // SAFETY: Both elements are live.
            (Self::Native(one), Self::Native(other)) => unsafe {
                bridge::lmx_macos_ax_is_same(*one, *other)
            },
            #[cfg(test)]
            (Self::Test(one), Self::Test(other)) => one == other,
            #[cfg(test)]
            _ => false,
        }
    }
}

impl fmt::Debug for AxHandle {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        formatter.write_str("AxHandle")
    }
}

impl AxHandle {
    /// Retains the element of a node, or returns `None` for a node without one.
    fn of(raw: &LmxAxNode) -> Option<Self> {
        // SAFETY: The node owns a live element, or none.
        let element = unsafe { bridge::lmx_macos_ax_retain(raw.element) };
        (!element.is_null()).then_some(Self {
            element: Handle::Native(element),
            app_pid: raw.pid,
            is_remote: raw.is_remote,
        })
    }

    /// The element at a position on the desktop of a test.
    #[cfg(test)]
    pub const fn synthetic(position: usize, app_pid: i32, is_remote: bool) -> Self {
        Self {
            element: Handle::Test(position),
            app_pid,
            is_remote,
        }
    }

    /// The process of the application that shows the element.
    #[must_use]
    pub const fn app_pid(&self) -> i32 {
        self.app_pid
    }

    #[must_use]
    pub const fn is_remote(&self) -> bool {
        self.is_remote
    }

    #[cfg(test)]
    pub const fn position(&self) -> Option<usize> {
        match &self.element {
            Handle::Native(_) => None,
            Handle::Test(position) => Some(*position),
        }
    }

    /// Returns the live element, or null for the one of a test.
    const fn element(&self) -> *const c_void {
        match &self.element {
            Handle::Native(element) => *element,
            #[cfg(test)]
            Handle::Test(_) => std::ptr::null(),
        }
    }

    /// Reads the element again, with the area and the window that show it now.
    ///
    /// # Errors
    /// Returns an error for an element that is gone, and without an answer.
    pub fn read(&self) -> Result<MacAxElement, NoState> {
        let mut raw = LmxAxNode::default();
        // SAFETY: The element is live, and `raw` is writable.
        match unsafe { bridge::lmx_macos_ax_read(self.element(), self.app_pid, &raw mut raw) } {
            PRESENT => Ok(take_node(raw)),
            GONE => Err(NoState::Gone),
            _ => Err(NoState::Silent),
        }
    }

    /// Replaces the value of the element. Returns false when the application refuses it.
    #[must_use]
    pub fn set_value(&self, _: &InputPermit, value: &str) -> bool {
        let value = bridge::to_cstring_lossy(value);
        // SAFETY: The element is live, and the value is a valid C string.
        unsafe { bridge::lmx_macos_ax_set_value(self.element(), value.as_ptr()) }
    }

    /// Gives the element the keyboard of its application. The application stays where it is.
    #[must_use]
    pub fn set_focus(&self, _: &InputPermit) -> bool {
        // SAFETY: The element is live.
        unsafe { bridge::lmx_macos_ax_set_focus(self.element()) }
    }

    /// Returns the address of the web page with the element, or `None` for an element without one.
    ///
    /// # Errors
    /// Returns an error for an element that is gone, and for a page that does not answer.
    pub fn page(&self) -> Result<Option<String>, NoState> {
        let mut address = std::ptr::null_mut();
        // SAFETY: The element is live, and `address` is writable.
        let state = unsafe { bridge::lmx_macos_ax_page_of(self.element(), &raw mut address) };
        let address = take_text(address);
        match state {
            PRESENT => Ok(address),
            GONE => Err(NoState::Gone),
            _ => Err(NoState::Silent),
        }
    }

    pub fn select_all(&self, _: &InputPermit, length: usize) -> bool {
        // SAFETY: The handle owns the live field.
        unsafe { bridge::lmx_macos_ax_select_all(self.element(), length) }
    }

    pub fn all_selected(&self, length: usize) -> Option<bool> {
        let mut selected = false;
        // SAFETY: The handle owns the live field. The output lives through the call.
        unsafe { bridge::lmx_macos_ax_all_selected(self.element(), length, &raw mut selected) }
            .then_some(selected)
    }

    #[must_use]
    pub fn calendar(&self) -> crate::platform::calendar::Field<Self> {
        use crate::platform::calendar::{pattern_hint, Field, Segment};
        if self.element().is_null() {
            return Field::default();
        }
        let mut pattern = std::ptr::null_mut();
        // SAFETY: The handle owns its element and the bridge transfers both results.
        let nodes = take_nodes(unsafe {
            bridge::lmx_macos_ax_date_parts(self.element(), self.app_pid, &raw mut pattern)
        });
        let mut result = Field {
            pattern: pattern_hint(&take_text(pattern).unwrap_or_default()),
            segmented: nodes.is_truncated || !nodes.elements.is_empty(),
            parts: Vec::new(),
        };
        if nodes.is_truncated {
            return result;
        }
        for node in nodes.elements {
            if node.is_password_field() {
                continue;
            }
            let Some(handle) = node.handle else {
                continue;
            };
            let (mut low, mut high) = (0, 0);
            // SAFETY: The retained part and both output variables live through the call.
            let range = unsafe {
                bridge::lmx_macos_ax_range(handle.element(), &raw mut low, &raw mut high)
            }
            .then_some((low, high));
            let (range, shown) = if let Some(period) =
                period_value(&node.value, node.has_value).filter(|_| node.title.is_empty())
            {
                (Some((0, 1)), period.to_owned())
            } else {
                (range, node.value)
            };
            result.parts.push(Segment {
                handle,
                label: node.title,
                range,
                shown,
            });
        }
        result
    }

    #[must_use]
    pub fn is_inside(&self, root: &Self) -> bool {
        // SAFETY: Both handles retain their AX elements during the call.
        self == root || unsafe { bridge::lmx_macos_ax_inside(self.element(), root.element()) }
    }

    pub fn reveal(&self, permit: &InputPermit) -> bool {
        // SAFETY: The element and permit live through the call.
        unsafe { bridge::lmx_macos_ax_reveal(self.element(), native_permit(permit)) }
    }

    #[must_use]
    pub fn parent_label(&self) -> String {
        // SAFETY: The handle retains the AX element. The bridge returns an owned string.
        take_text(unsafe { bridge::lmx_macos_ax_parent_label(self.element()) }).unwrap_or_default()
    }

    /// Reports whether the element, or one inside of it, receives the keyboard.
    #[must_use]
    pub fn has_focus(&self) -> bool {
        // SAFETY: The element is live.
        unsafe { bridge::lmx_macos_ax_has_focus(self.element()) }
    }
}

/// Returns the address of the web page that an application shows at a point, or `None`.
#[must_use]
pub fn page_at((x, y): (f64, f64), app_pid: i32) -> Option<String> {
    // SAFETY: The bridge returns null or an allocated text, which `take_text` frees.
    take_text(unsafe { bridge::lmx_macos_ax_page_at(app_pid, x, y) })
}

/// Copies an allocated text of the bridge, and frees it.
fn take_text(raw: *mut std::ffi::c_char) -> Option<String> {
    let text = (!raw.is_null()).then(|| bridge::cstr_to_string(raw));
    // SAFETY: The bridge allocated the text, and it is freed once here. Null is permitted.
    unsafe { bridge::lmx_free_string(raw) };
    text
}

/// An AX node as the application reports it. It can hold the value of a password field.
#[derive(Clone, Debug, Default)]
pub struct MacAxElement {
    pub handle: Option<AxHandle>,
    /// The process of the application that shows the element.
    pub pid: i32,
    pub app_id: String,
    pub app_name: String,
    pub role: String,
    pub subrole: String,
    pub title: String,
    pub value: String,
    /// The element gives a value that is no secret, also an empty one.
    pub has_value: bool,
    pub bounds: ComputerRect,
    /// The area that can show the element: its window, without what a scroll area hides.
    pub clip: ComputerRect,
    /// The element is a row of a list, or a part of one. Only `AxHandle::read` tells it.
    pub is_in_row: bool,
    /// Safari can report the PID of the browser for an element of a web page.
    pub in_web_area: bool,
    /// The window, sheet, popover or menu that shows the element. Only `AxHandle::read` gives it.
    pub window_title: String,
    pub window: ComputerRect,
}

fn period_value(text: &str, has_value: bool) -> Option<&str> {
    crate::platform::calendar::is_period(text).then_some(if has_value { text } else { "" })
}

#[test]
fn an_uncommitted_period_has_no_number() {
    assert_eq!(period_value("PM", false), Some(""));
    assert_eq!(period_value("오후", true), Some("오후"));
    assert_eq!(period_value("3", true), None);
}

impl MacAxElement {
    fn copy(raw: &LmxAxNode) -> Self {
        Self {
            handle: AxHandle::of(raw),
            pid: raw.pid,
            app_id: bridge::cstr_to_string(raw.app_id),
            app_name: bridge::cstr_to_string(raw.app_name),
            role: bridge::cstr_to_string(raw.role),
            subrole: bridge::cstr_to_string(raw.subrole),
            title: bridge::cstr_to_string(raw.title),
            value: bridge::cstr_to_string(raw.value),
            has_value: raw.has_value,
            bounds: ComputerRect {
                x: raw.x,
                y: raw.y,
                width: raw.width,
                height: raw.height,
            },
            clip: ComputerRect {
                x: raw.clip_x,
                y: raw.clip_y,
                width: raw.clip_width,
                height: raw.clip_height,
            },
            is_in_row: raw.in_row,
            in_web_area: raw.in_web_area,
            window_title: bridge::cstr_to_string(raw.window_title),
            window: ComputerRect {
                x: raw.window_x,
                y: raw.window_y,
                width: raw.window_width,
                height: raw.window_height,
            },
        }
    }

    pub(super) fn is_password_field(&self) -> bool {
        is_secure_ax_element(&self.role, &self.subrole)
    }

    /// Reports whether the element covers a point.
    #[must_use]
    pub fn covers(&self, (x, y): (f64, f64)) -> bool {
        let area = &self.bounds;
        x >= area.x && x < area.x + area.width && y >= area.y && y < area.y + area.height
    }

    /// Reports whether the reply to a search holds the element.
    pub(super) fn is_wanted_by(&self, search: &ElementSearch) -> bool {
        let value = (!self.is_password_field()).then_some(self.value.as_str());
        search.accepts(&self.role, &self.title, value)
    }

    /// Returns the element for a reply, without the value of a password field. A click on it needs a
    /// part that one of `displays` shows.
    #[must_use]
    pub fn into_element(self, displays: &[ComputerDisplay]) -> Element {
        let is_password_field = self.is_password_field();
        let bounds = if self.takes_text() {
            field_area(&self.bounds)
        } else {
            self.bounds
        };
        let mut element = Element {
            click_point: displays.iter().find_map(|display| {
                let area = ComputerRect {
                    x: f64::from(display.origin_x),
                    y: f64::from(display.origin_y),
                    width: display.logical_width,
                    height: display.logical_height,
                };
                click_point(&bounds, &[&self.clip, &area])
            }),
            app_id: self.app_id,
            app_name: self.app_name,
            role: self.role,
            name: self.title,
            value: self.value,
            value_available: self.has_value,
            bounds,
            ..Default::default()
        };
        if is_password_field {
            element.hide_value();
        }
        element
    }
}

/// Returns true when an AX element is a macOS password / secure text entry control.
#[must_use]
pub fn is_secure_ax_element(role: &str, subrole: &str) -> bool {
    role.eq_ignore_ascii_case("AXSecureTextField")
        || subrole.eq_ignore_ascii_case("AXSecureTextField")
        || role.to_ascii_lowercase().contains("password")
        || subrole.to_ascii_lowercase().contains("password")
}

/// Activates an ordinary application.
#[must_use]
pub fn focus_app(_: &InputPermit, pid: i32) -> bool {
    // SAFETY: The call takes no pointer.
    unsafe { bridge::lmx_macos_focus_app(pid) }
}

/// Requests graceful termination of an ordinary application.
#[must_use]
pub fn quit_app(_: &InputPermit, pid: i32) -> bool {
    // SAFETY: The call takes no pointer.
    unsafe { bridge::lmx_macos_quit_app(pid) }
}

/// An application on the disk.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct InstalledApp {
    pub path: String,
    pub app_id: String,
    pub name: String,
}

/// Finds an ordinary application by its bundle ID, or by its name in the directories of macOS for
/// applications, such as `TextEdit`.
#[must_use]
pub fn find_installed_app(app_id_or_name: &str) -> Option<InstalledApp> {
    // SAFETY: The bridge returns an allocated string, which is freed once here.
    let directories = unsafe {
        let raw = bridge::lmx_macos_application_directories();
        let directories = bridge::cstr_to_string(raw);
        bridge::lmx_free_string(raw);
        directories
    };
    let directories: Vec<_> = directories.lines().collect();
    find_app_in(app_id_or_name, &directories)
}

fn find_app_in(app_id_or_name: &str, directories: &[&str]) -> Option<InstalledApp> {
    let c_name = bridge::to_cstring_lossy(app_id_or_name);
    let directories: Vec<_> = directories
        .iter()
        .map(|directory| bridge::to_cstring_lossy(directory))
        .collect();
    let pointers: Vec<_> = directories.iter().map(|item| item.as_ptr()).collect();
    // SAFETY: The name and each directory are C strings that live during the call.
    let mut raw = unsafe {
        bridge::lmx_macos_find_installed_app(c_name.as_ptr(), pointers.as_ptr(), pointers.len())
    };
    let app = (!raw.path.is_null()).then(|| InstalledApp {
        path: bridge::cstr_to_string(raw.path),
        app_id: bridge::cstr_to_string(raw.app_id),
        name: bridge::cstr_to_string(raw.app_name),
    });
    // SAFETY: The bridge allocated the strings, and they are freed once here.
    unsafe { bridge::lmx_free_installed_app(&raw mut raw) };
    app
}

/// Starts an application of `find_installed_app`.
#[must_use]
pub fn open_app(_: &InputPermit, app: &InstalledApp) -> bool {
    let c_path = bridge::to_cstring_lossy(&app.path);
    // SAFETY: `c_path` is a valid C string.
    unsafe { bridge::lmx_macos_open_app(c_path.as_ptr()) }
}

/// Lets the bridge ask `permit` directly before each change, because it reads the window or the menu
/// first. The result holds a pointer to `permit`, which must live during its use.
fn native_permit(permit: &InputPermit) -> LmxInputPermit {
    unsafe extern "C" fn is_ended(permit: *const c_void) -> bool {
        // SAFETY: The caller of the bridge keeps the permit alive during the call.
        unsafe { &*permit.cast::<InputPermit>() }.is_ended()
    }
    LmxInputPermit {
        is_ended,
        context: std::ptr::from_ref(permit).cast(),
    }
}

#[must_use]
pub(crate) fn perform_window_action(
    permit: &InputPermit,
    change: WindowChange,
    window_id: &str,
    pid: i32,
) -> bool {
    let window_id = window_id.strip_prefix("win-").unwrap_or(window_id);
    let (action, x, y) = match change {
        WindowChange::Focus => (0, 0.0, 0.0),
        WindowChange::Move(x, y) => (1, x, y),
        WindowChange::Resize(width, height) => (2, width, height),
        WindowChange::Close => (3, 0.0, 0.0),
    };
    let permit = native_permit(permit);
    // SAFETY: The permit lives during the call, and `action` is a value of `LmxWindowAction`.
    window_id
        .parse()
        .is_ok_and(|id| unsafe { bridge::lmx_macos_window_action(id, pid, action, x, y, permit) })
}

/// Selects an exact menu path in the application `pid`.
///
/// # Errors
/// Returns the reason when it selects nothing, also when another application is active now.
pub(crate) fn select_menu_item(
    permit: &InputPermit,
    pid: i32,
    path: &[String],
) -> Result<(), MenuMiss> {
    let Ok(items) = path
        .iter()
        .map(|item| CString::new(item.as_str()))
        .collect::<Result<Vec<_>, _>>()
    else {
        return Err(MenuMiss::NotRun);
    };
    let pointers: Vec<_> = items.iter().map(|item| item.as_ptr()).collect();
    let permit = native_permit(permit);
    // SAFETY: The pointers, the C strings and the permit live during the call.
    let result = unsafe {
        bridge::lmx_macos_select_menu_item(pid, pointers.as_ptr(), pointers.len(), permit)
    };
    let titles = bridge::cstr_to_string(result.entries);
    // SAFETY: The bridge allocated the string, or it is null. Nothing else frees it.
    unsafe { bridge::lmx_free_string(result.entries) };
    menu_outcome(result.outcome, result.level, &titles)
}

/// Converts a `LmxMenuResult`. `titles` has one title in each line.
fn menu_outcome(outcome: i32, level: usize, titles: &str) -> Result<(), MenuMiss> {
    let entries = titles.lines().map(str::to_owned).collect();
    Err(match outcome {
        0 => return Ok(()),
        1 => MenuMiss::NoMenuBar,
        2 => MenuMiss::NoEntry { level, entries },
        3 => MenuMiss::SeveralEntries { level },
        4 => MenuMiss::NoAnswer,
        _ => MenuMiss::NotRun,
    })
}

/// The elements of a window, level by level.
#[derive(Clone, Debug, Default)]
pub struct AxSnapshot {
    pub elements: Vec<MacAxElement>,
    /// The window holds more elements than the snapshot.
    pub is_truncated: bool,
    /// The application left a question without an answer, so elements can be missing. `is_truncated`
    /// is true then.
    pub is_unanswered: bool,
}

/// Copies the nodes of the bridge, and frees the list.
fn take_nodes(mut raw: LmxAxNodeList) -> AxSnapshot {
    let snapshot = AxSnapshot {
        // SAFETY: `raw.items` is null or points to `raw.count` initialized nodes.
        elements: unsafe { bridge::copy_items(raw.items, raw.count, MacAxElement::copy) },
        is_truncated: raw.truncated,
        is_unanswered: raw.unanswered,
    };
    // SAFETY: The bridge allocated `raw`, and it is freed once here.
    unsafe { bridge::lmx_free_ax_node_list(&raw mut raw) };
    snapshot
}

/// Copies a node of the bridge, and frees it.
fn take_node(mut raw: LmxAxNode) -> MacAxElement {
    let element = MacAxElement::copy(&raw);
    // SAFETY: The bridge allocated the texts and retained the element, and both are freed once here.
    unsafe { bridge::lmx_free_ax_node(&raw mut raw) };
    element
}

/// Reads the elements of the focused window of an application that `search` wants. Calls `poll` after
/// each element that it read.
#[must_use]
pub fn live_ax_snapshot(pid: i32, search: &ElementSearch, poll: &mut dyn FnMut()) -> AxSnapshot {
    let walk = RefCell::new(RunningWalk { search, poll });
    // SAFETY: `walk` lives during the call. The bridge returns an owned list, which `take_nodes`
    // frees.
    take_nodes(unsafe { bridge::lmx_macos_ax_snapshot(pid, native_search(&walk)) })
}

/// What the bridge needs for each element of a walk.
struct RunningWalk<'a> {
    search: &'a ElementSearch,
    poll: &'a mut dyn FnMut(),
}

/// The search for the bridge. It holds a pointer to `walk`, which must live during its use.
fn native_search(walk: &RefCell<RunningWalk<'_>>) -> LmxAxSearch {
    let search = walk.borrow().search;
    LmxAxSearch {
        max_nodes: search.max_elements,
        max_read: search.max_read,
        keeps: is_node_wanted,
        context: std::ptr::from_ref(walk).cast(),
    }
}

/// # Safety
/// `node` must be a node of the bridge, and `walk` the pointer of `native_search`.
unsafe extern "C" fn is_node_wanted(node: *const LmxAxNode, walk: *const c_void) -> bool {
    // SAFETY: The caller keeps both pointers valid during the call, and it makes each call on the
    // thread of the walk.
    let (node, walk) = unsafe { (&*node, &*walk.cast::<RefCell<RunningWalk<'_>>>()) };
    let walk = &mut *walk.borrow_mut();
    (walk.poll)();
    MacAxElement::copy(node).is_wanted_by(walk.search)
}

/// The change of an element in a unit test, with the title of the element.
#[cfg(test)]
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum ElementAction {
    SetValue(String, String),
    SetFocus(String),
}

/// Reads the element that an application shows at a point, and then its parents. The list is empty
/// when the application shows nothing there, or when it does not answer.
#[must_use]
pub fn hit((x, y): (f64, f64), pid: i32, max_elements: usize) -> Vec<MacAxElement> {
    // SAFETY: The bridge returns an owned list, which `take_nodes` frees.
    take_nodes(unsafe { bridge::lmx_macos_ax_hit(x, y, pid, max_elements) }).elements
}

/// Describes a picked element. The Worker assigns the pick ID.
#[must_use]
pub fn element_pick(
    element: Element,
    ref_id: String,
    display_id: String,
    generation: u64,
) -> ComputerPick {
    // A label has its text in the value.
    let name = if element.name.is_empty() && element.role == "AXStaticText" {
        element.value.clone()
    } else {
        element.name
    };
    ComputerPick {
        display_id,
        ref_id,
        breadcrumb: format!("{} > {}", element.app_name, element.role),
        ocr_text: if element.value.is_empty() {
            name.clone()
        } else {
            element.value
        },
        app_id: element.app_id,
        app_name: element.app_name,
        role: element.role,
        name,
        bounds: Some(element.bounds),
        session_generation: generation,
        ..Default::default()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const WINDOW: ComputerRect = ComputerRect {
        x: 1500.0,
        y: 100.0,
        width: 400.0,
        height: 300.0,
    };

    fn node(role: &str, y: f64) -> MacAxElement {
        MacAxElement {
            app_id: "com.example.Editor".into(),
            app_name: "Editor".into(),
            role: role.into(),
            bounds: ComputerRect {
                x: 1600.0,
                y,
                width: 100.0,
                height: 20.0,
            },
            clip: WINDOW,
            ..Default::default()
        }
    }

    fn displays() -> Vec<ComputerDisplay> {
        let display = |origin_x| ComputerDisplay {
            origin_x,
            logical_width: 1440.0,
            logical_height: 900.0,
            ..Default::default()
        };
        vec![display(0), display(1440)]
    }

    #[test]
    fn a_menu_path_without_an_item_has_its_reason() {
        assert_eq!(menu_outcome(0, 2, ""), Ok(()));
        let miss = |outcome, titles| menu_outcome(outcome, 1, titles).unwrap_err();
        assert_eq!(miss(1, ""), MenuMiss::NoMenuBar);
        let entries = vec!["Undo".to_owned(), "Copy".to_owned()];
        let no_entry = MenuMiss::NoEntry { level: 1, entries };
        assert_eq!(miss(2, "Undo\nCopy"), no_entry);
        assert_eq!(miss(3, ""), MenuMiss::SeveralEntries { level: 1 });
        assert_eq!(miss(4, ""), MenuMiss::NoAnswer);
        assert_eq!(miss(5, ""), MenuMiss::NotRun);
    }

    #[test]
    fn only_a_password_field_hides_its_value() {
        let element = |app_name: &str, role: &str| {
            let node = MacAxElement {
                app_name: app_name.into(),
                title: "Secret Key".into(),
                value: "hunter2".into(),
                ..node(role, 120.0)
            };
            node.into_element(&displays())
        };
        // A password manager is an ordinary application.
        for app_name in ["Editor", "1Password"] {
            let label = element(app_name, "AXStaticText");
            assert_eq!(
                (label.name.as_str(), label.value.as_str(), label.redacted),
                ("Secret Key", "hunter2", false)
            );
            let password = element(app_name, "AXSecureTextField");
            assert!(password.redacted);
            let text = format!("{password:?}")
                + &format!(
                    "{:?}",
                    element_pick(password, "e1".into(), "cg-1".into(), 5)
                );
            assert!(text.contains("Secret Key"), "{text}");
            assert!(!text.contains("hunter2"), "{text}");
        }
    }

    #[test]
    fn an_action_clicks_the_visible_part_of_an_element_on_any_display() {
        let click = |y| node("AXButton", y).into_element(&displays()).click_point;
        assert_eq!(click(200.0), Some((1650.0, 210.0)));
        // The window hides the lower half of this row, and all of the next one.
        assert_eq!(click(390.0), Some((1650.0, 395.0)));
        assert_eq!(click(420.0), None);
        // The application element has no area.
        assert_eq!(
            MacAxElement::default()
                .into_element(&displays())
                .click_point,
            None
        );
    }

    #[test]
    fn a_scroll_area_hides_its_rows_and_a_popover_leaves_its_window() {
        let child_clip = |role: &str, y, height| {
            let role = bridge::to_cstring_lossy(role);
            let parent = LmxAxNode {
                role: role.as_ptr().cast_mut(),
                x: 1500.0,
                y,
                width: 400.0,
                height,
                clip_x: WINDOW.x,
                clip_y: WINDOW.y,
                clip_width: WINDOW.width,
                clip_height: WINDOW.height,
                ..Default::default()
            };
            let mut child = LmxAxNode::default();
            // SAFETY: Both nodes and the role live during the call, which reads no real element.
            unsafe { bridge::lmx_macos_test_child_clip(&raw const parent, &raw mut child) };
            (child.clip_y, child.clip_height)
        };
        // The window shows 100 to 400.
        assert_eq!(child_clip("AXGroup", 150.0, 50.0), (100.0, 300.0));
        assert_eq!(child_clip("AXScrollArea", 300.0, 500.0), (300.0, 100.0));
        assert_eq!(child_clip("AXScrollArea", 700.0, 500.0), (0.0, 0.0));
        assert_eq!(child_clip("AXPopover", 380.0, 200.0), (380.0, 200.0));
    }

    #[test]
    fn a_web_field_in_the_browser_process_also_needs_keys() {
        use crate::platform::target::NativeElement;
        for (parent_role, needs_keys) in [(c"AXWebArea", true), (c"AXGroup", false)] {
            let parents = [c"AXGroup", parent_role, c"AXWindow"].map(|role| LmxAxNode {
                role: role.as_ptr().cast_mut(),
                ..Default::default()
            });
            let mut node = LmxAxNode {
                role: c"AXTextField".as_ptr().cast_mut(),
                app_id: c"com.apple.Safari".as_ptr().cast_mut(),
                ..Default::default()
            };
            // SAFETY: All strings are static. The hook reads only the supplied nodes.
            unsafe {
                bridge::lmx_macos_test_ax_place(parents.as_ptr(), parents.len(), &raw mut node);
            }
            let field = MacAxElement::copy(&node);
            // SAFETY: The hook owns no other text in the result.
            unsafe { bridge::lmx_free_string(node.window_title) };
            assert_eq!(field.needs_keys(), needs_keys);
        }
    }

    #[test]
    fn a_moved_element_gets_its_area_and_its_window_from_its_parents() {
        let parent = |role: &std::ffi::CStr, title: &std::ffi::CStr, y, height| LmxAxNode {
            role: role.as_ptr().cast_mut(),
            title: title.as_ptr().cast_mut(),
            x: 1500.0,
            y,
            width: 400.0,
            height,
            ..Default::default()
        };
        let window = || parent(c"AXWindow", c"Notes", 100.0, 300.0);
        let popover = parent(c"AXPopover", c"", 380.0, 200.0);
        let place = |parents: &[LmxAxNode]| {
            let role = bridge::to_cstring_lossy("AXButton");
            let mut node = LmxAxNode {
                role: role.as_ptr().cast_mut(),
                ..Default::default()
            };
            // SAFETY: The texts live during the call, which only copies them.
            unsafe {
                bridge::lmx_macos_test_ax_place(parents.as_ptr(), parents.len(), &raw mut node);
            }
            let element = MacAxElement::copy(&node);
            // SAFETY: The hook allocated this text.
            unsafe { bridge::lmx_free_string(node.window_title) };
            let (clip, window) = (element.clip, element.window);
            let areas = [(clip.y, clip.height), (window.y, window.height)];
            (areas, element.window_title, element.is_in_row)
        };
        let scroll_area = parent(c"AXScrollArea", c"", 300.0, 500.0);
        let group = parent(c"AXGroup", c"", 0.0, 1.0);
        assert_eq!(
            place(&[group, scroll_area, window()]),
            ([(300.0, 100.0), (100.0, 300.0)], "Notes".into(), false)
        );
        // The popover leaves its window.
        assert_eq!(
            place(&[popover, window()]),
            ([(380.0, 200.0); 2], String::new(), false)
        );
        let cell = parent(c"AXCell", c"", 120.0, 20.0);
        assert!(place(&[cell, window()]).2);
    }

    /// The process of a page, which draws the element, never comes into the handle.
    #[test]
    fn a_handle_keeps_the_application_and_is_equal_for_the_same_element() {
        let png = crate::platform::media::encode_rgba_to_png(&[9; 4], 1, 1).unwrap();
        // SAFETY: `png` is readable for its length. The bridge returns an owned object of Core
        // Foundation, which stands for an element here.
        let object = unsafe { bridge::lmx_macos_test_picture(png.as_ptr(), png.len()) };
        let of_app = |pid| {
            MacAxElement::copy(&LmxAxNode {
                pid,
                is_remote: true,
                element: object.cast(),
                ..Default::default()
            })
        };
        let [one, other] = [of_app(7), of_app(8)];
        let handles = [one, other].map(|element| element.handle.unwrap());
        assert!(handles[0].is_remote());
        assert_eq!(handles.each_ref().map(AxHandle::app_pid), [7, 8]);
        assert_eq!(handles[0], handles[1]);
        // SAFETY: The object is freed once here, and the handles retain it.
        unsafe { bridge::lmx_macos_picture_free(object) };
    }

    #[test]
    fn a_page_inside_of_another_one_belongs_to_the_outermost_one() {
        let page = |parents: &[(&std::ffi::CStr, Option<&std::ffi::CStr>)]| {
            let roles: Vec<_> = parents.iter().map(|(role, _)| role.as_ptr()).collect();
            let addresses: Vec<_> = parents
                .iter()
                .map(|(_, address)| address.map_or(std::ptr::null(), std::ffi::CStr::as_ptr))
                .collect();
            // SAFETY: Both lists hold `parents.len()` texts, which live during the call. The result is
            // null or an allocated text, which is freed once here.
            unsafe {
                let (roles, addresses) = (roles.as_ptr(), addresses.as_ptr());
                take_text(bridge::lmx_macos_test_outermost_page(
                    roles,
                    addresses,
                    parents.len(),
                ))
            }
        };
        let window = (c"AXWindow", None);
        let inner = (c"AXWebArea", Some(c"https://ad.example/"));
        let outer = (c"AXWebArea", Some(c"https://news.example/"));
        // Only a page has an address that counts. A link has one also.
        let link = (c"AXLink", Some(c"https://link.example/"));
        let found = page(&[link, inner, (c"AXGroup", None), outer, window]);
        assert_eq!(found.as_deref(), Some("https://news.example/"));
        assert_eq!(page(&[link, window]), None);
        // The address of an inner page proves nothing about the outermost one.
        assert_eq!(page(&[inner, (c"AXWebArea", None), window]), None);
    }

    #[test]
    fn the_bridge_asks_the_permit_before_each_change() {
        let signal = crate::stop::StopSignal::new();
        let permit = InputPermit::until_stop(signal.permit());
        signal.press();
        // SAFETY: The permit lives during the call, which changes nothing after its end.
        let asked = unsafe { bridge::lmx_macos_test_changes_ask(native_permit(&permit)) };
        assert!(asked);
    }

    #[test]
    fn a_pick_holds_the_text_of_a_label_and_of_an_input() {
        let pick = |role: &str, title: &str, value: &str| {
            let node = MacAxElement {
                title: title.into(),
                value: value.into(),
                ..node(role, 120.0)
            };
            let element = node.into_element(&displays());
            let pick = element_pick(element, "e7".into(), "cg-2".into(), 3);
            assert_eq!((pick.ref_id.as_str(), pick.pick_id.as_str()), ("e7", ""));
            (pick.name, pick.ocr_text)
        };
        let text = |name: &str, text: &str| (name.to_string(), text.to_string());
        assert_eq!(
            pick("AXStaticText", "", "Total: 42"),
            text("Total: 42", "Total: 42")
        );
        assert_eq!(pick("AXTextField", "", "typed"), text("", "typed"));
        assert_eq!(pick("AXButton", "Build", ""), text("Build", "Build"));
    }

    #[test]
    fn a_browser_and_an_electron_application_have_their_own_attribute() {
        for (bundle_id, attribute) in [
            ("com.google.Chrome", Some("AXEnhancedUserInterface")),
            ("com.google.Chrome.canary", Some("AXEnhancedUserInterface")),
            ("com.microsoft.edgemac", Some("AXEnhancedUserInterface")),
            (
                "company.thebrowser.Browser",
                Some("AXEnhancedUserInterface"),
            ),
            ("com.microsoft.VSCode", Some("AXManualAccessibility")),
            ("com.tinyspeck.slackmacgap", Some("AXManualAccessibility")),
            ("com.apple.TextEdit", None),
            ("", None),
        ] {
            assert_eq!(tree_attribute(bundle_id), attribute, "{bundle_id}");
        }
    }

    #[test]
    fn a_session_switches_each_tree_once_and_leaves_the_one_of_a_screen_reader() {
        let app = |pid, app_id: &str| ComputerApp {
            pid,
            app_id: app_id.into(),
            ..Default::default()
        };
        let calls = std::cell::RefCell::new(Vec::new());
        let switch = |pid, attribute: &str, is_enabled| {
            calls
                .borrow_mut()
                .push((pid, attribute.to_string(), is_enabled));
            match pid {
                3 => TreeSwitch::Unchanged,
                4 => TreeSwitch::Refused,
                _ => TreeSwitch::Changed,
            }
        };
        let mut trees = EnabledTrees::default();
        assert!(trees.enable(&app(1, "com.google.Chrome"), &switch));
        assert!(!trees.enable(&app(1, "com.google.Chrome"), &switch));
        assert!(!trees.enable(&app(2, "com.apple.TextEdit"), &switch));
        assert!(!trees.enable(&app(3, "com.brave.Browser"), &switch));
        // An application that refused the change gets another one at the next snapshot.
        assert!(!trees.enable(&app(4, "com.hnc.Discord"), &switch));
        assert!(!trees.enable(&app(4, "com.hnc.Discord"), &switch));
        trees.disable(&switch);
        trees.disable(&switch);
        let calls = calls.into_inner();
        let made: Vec<_> = calls.iter().map(|(pid, _, on)| (*pid, *on)).collect();
        assert_eq!(
            made,
            [(1, true), (3, true), (4, true), (4, true), (1, false)]
        );
        assert_eq!(calls[0].1, calls[4].1);
    }

    fn walk_for(
        search: &ElementSearch,
        depth: i32,
        children: i32,
        read_us: i32,
        limit_ms: i32,
    ) -> AxSnapshot {
        let mut poll = || {};
        let walk = RefCell::new(RunningWalk {
            search,
            poll: &mut poll,
        });
        // SAFETY: The hook walks a tree of numbers, and `walk` lives during the call.
        take_nodes(unsafe {
            bridge::lmx_macos_test_ax_walk(depth, children, native_search(&walk), read_us, limit_ms)
        })
    }

    fn walk(depth: i32, children: i32, read_us: i32, limit_ms: i32) -> AxSnapshot {
        let snapshot = ElementSearch::snapshot();
        walk_for(&snapshot, depth, children, read_us, limit_ms)
    }

    /// An error can come in place of an element, and inside of its reply in place of its children.
    #[test]
    fn a_walk_states_that_a_question_got_no_answer() {
        const SUCCESS: i32 = 0;
        const FAILURE: i32 = -25_200;
        const INVALID_ELEMENT: i32 = -25_202;
        const CANNOT_COMPLETE: i32 = -25_204;
        const UNSUPPORTED: i32 = -25_205;
        const NO_VALUE: i32 = -25_212;
        let walk = |element_error, children_error| {
            let (search, mut poll) = (ElementSearch::snapshot(), || {});
            let walk = RefCell::new(RunningWalk {
                search: &search,
                poll: &mut poll,
            });
            // SAFETY: The hook walks a tree of texts, and `walk` lives during the call.
            let found = take_nodes(unsafe {
                bridge::lmx_macos_test_ax_walk_with_errors(
                    element_error,
                    children_error,
                    native_search(&walk),
                )
            });
            let count = found.elements.len();
            (count, found.is_truncated, found.is_unanswered)
        };
        for (element_error, children_error, expected) in [
            // The last elements of a tree have no children.
            (SUCCESS, NO_VALUE, (2, false, false)),
            (SUCCESS, UNSUPPORTED, (2, false, false)),
            (SUCCESS, CANNOT_COMPLETE, (2, true, true)),
            (CANNOT_COMPLETE, NO_VALUE, (1, true, true)),
            (FAILURE, NO_VALUE, (1, true, true)),
            // The application removed it during the walk.
            (INVALID_ELEMENT, NO_VALUE, (1, false, false)),
        ] {
            let found = walk(element_error, children_error);
            assert_eq!(found, expected, "{element_error}, {children_error}");
        }
    }

    fn search_text(text: &str, limit: u32) -> ElementSearch {
        let query = crate::proto::leapmux::v1::ComputerFindQuery {
            text: text.into(),
            limit,
            ..Default::default()
        };
        ElementSearch::find(&query).unwrap()
    }

    #[test]
    fn a_search_finds_an_element_for_which_a_snapshot_has_no_room() {
        // The elements of a level have its number as their title, and the last level has 50.
        let found = walk_for(&search_text("7", 200), 7, 50, 0, 2_000);
        assert_eq!((found.elements.len(), found.is_truncated), (50, false));
        assert!(found.elements.iter().all(|element| element.title == "7"));
        assert_eq!(walk(7, 50, 0, 2_000).elements.len(), 200);

        // The limit counts only the elements that match, and it ends the walk.
        let first = walk_for(&search_text("7", 3), 7, 50, 0, 2_000);
        assert_eq!((first.elements.len(), first.is_truncated), (3, true));

        // No match is a complete answer, and a walk that ended early is none.
        let nothing = walk_for(&search_text("none", 3), 7, 50, 0, 2_000);
        assert_eq!((nothing.elements.len(), nothing.is_truncated), (0, false));
        let late = walk_for(&search_text("none", 3), 300, 1, 5_000, 50);
        assert_eq!((late.elements.len(), late.is_truncated), (0, true));
    }

    #[test]
    fn a_search_never_compares_the_value_of_a_password_field() {
        let mut field = node("AXTextField", 120.0);
        field.title = "PIN".into();
        field.value = "hunter2".into();
        assert!(field.is_wanted_by(&search_text("hunter", 1)));
        field.subrole = "AXSecureTextField".into();
        assert!(!field.is_wanted_by(&search_text("hunter", 1)));
        assert!(field.is_wanted_by(&search_text("pin", 1)));
    }

    #[test]
    fn a_snapshot_reaches_a_deep_element_and_states_what_it_misses() {
        let deep = walk(12, 1, 0, 2_000);
        assert_eq!((deep.elements.len(), deep.is_truncated), (13, false));
        assert_eq!(deep.elements[12].title, "12");

        // A long list on one level does not hide the next one.
        let wide = walk(3, 50, 0, 2_000);
        assert_eq!((wide.elements.len(), wide.is_truncated), (151, false));
        assert_eq!(wide.elements[150].title, "3");
        for (depth, children) in [(300, 1), (5, 50), (2, 5_000)] {
            let cut = walk(depth, children, 0, 2_000);
            assert_eq!((cut.elements.len(), cut.is_truncated), (200, true));
        }
    }

    #[test]
    fn a_slow_application_ends_the_snapshot_at_its_time_limit() {
        let started = std::time::Instant::now();
        let slow = walk(300, 1, 5_000, 50);
        assert!(started.elapsed() < std::time::Duration::from_millis(500));
        assert!((1..=10).contains(&slow.elements.len()));
        // Each question got its answer.
        assert!(slow.is_truncated && !slow.is_unanswered);
    }

    #[test]
    fn the_state_of_a_control_is_its_value() {
        let read = |role: &str, value, is_boolean| {
            let c_role = bridge::to_cstring_lossy(role);
            let mut node = LmxAxNode::default();
            // SAFETY: Both strings and the node live during the call.
            unsafe {
                bridge::lmx_macos_test_ax_node(
                    c_role.as_ptr(),
                    c"Remember me".as_ptr(),
                    value,
                    is_boolean,
                    &raw mut node,
                );
            }
            let element = MacAxElement::copy(&node);
            for text in [node.role, node.subrole, node.title, node.value] {
                // SAFETY: The hook allocated the text, and it is freed once here.
                unsafe { bridge::lmx_free_string(text) };
            }
            (element.title, element.value)
        };
        let named = |value: &str| ("Remember me".to_string(), value.to_string());
        assert_eq!(read("AXCheckBox", 1.0, false), named("1"));
        assert_eq!(read("AXSlider", 0.25, false), named("0.25"));
        assert_eq!(read("AXSwitch", 0.0, true), named("0"));
        assert_eq!(
            read("AXSecureTextField", 1234.0, false),
            named(""),
            "the label stays"
        );
    }

    #[test]
    fn an_application_is_found_by_its_name_and_by_its_bundle_id() {
        // Each lookup reads the disk and starts nothing.
        let by_name = find_installed_app("TextEdit").unwrap();
        assert_eq!(by_name.app_id, "com.apple.TextEdit");
        assert_eq!(by_name.name, "TextEdit");
        assert_eq!(find_installed_app("com.apple.TextEdit"), Some(by_name));
        for unknown in ["", "../TextEdit", "LeapMux No Such Application"] {
            assert_eq!(find_installed_app(unknown), None, "{unknown:?}");
        }

        let directory = std::env::temp_dir().join(format!("leapmux-apps-{}", std::process::id()));
        let write = |name: &str, extra: &str| {
            let contents = directory.join(format!("{name}.app/Contents"));
            std::fs::create_dir_all(&contents).unwrap();
            let plist = format!(
                "<plist version=\"1.0\"><dict><key>CFBundlePackageType</key><string>APPL</string>\
                 <key>CFBundleIdentifier</key><string>test.leapmux.{name}</string>\
                 <key>CFBundleDisplayName</key><string>1Password</string>{extra}</dict></plist>"
            );
            std::fs::write(contents.join("Info.plist"), plist).unwrap();
        };
        write("LeapMuxVault", "");
        write("LeapMuxAgent", "<key>LSUIElement</key><true/>");
        let place = directory.to_string_lossy().into_owned();
        let find = |name: &str| find_app_in(name, &["/no such directory", &place]);
        // The name that the user sees differs from the one of the file.
        let vault = find("LeapMuxVault").unwrap();
        assert_eq!(
            (vault.app_id.as_str(), vault.name.as_str()),
            ("test.leapmux.LeapMuxVault", "1Password")
        );
        assert_eq!(find("LeapMuxAgent"), None);
        std::fs::remove_dir_all(&directory).unwrap();
    }
}
