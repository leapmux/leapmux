use std::collections::VecDeque;
use std::time::{Duration, Instant};

use zbus::blocking::{proxy, Proxy};
use zbus::proxy::CacheProperties;
use zbus::zvariant::{OwnedObjectPath, OwnedValue};

use super::connection::BusConnection;
use super::placement::{Extents, Placement, Region, Space};
use super::tree::BOXES;
use super::{role, AccessibilityBus};
use crate::platform::linux::desktop_window::{front_window, topmost_at, DesktopWindow};
use crate::platform::menu::MenuMiss;
use crate::proto::leapmux::v1::{ComputerRect, ComputerWindow};
use crate::session::InputPermit;
use crate::shots::{click_point, Element};

const ACCESSIBLE: &str = "org.a11y.atspi.Accessible";
const COMPONENT: &str = "org.a11y.atspi.Component";
const EDITABLE_TEXT: &str = "org.a11y.atspi.EditableText";

/// Time limit of a search for the element at a point.
const SEARCH_LIMIT: Duration = Duration::from_secs(2);

/// Time limit of the search for an item of a menu, through all levels. The Worker waits 15 s for the
/// answer.
const MENU_LIMIT: Duration = Duration::from_secs(6);

/// The path of a missing object.
const NO_OBJECT: &str = "/org/a11y/atspi/null";

/// The names of an action that does what a click does. Each toolkit has its own ones: Qt has
/// `Press` and `Toggle`, and GTK has `click`. A browser names the action after its effect, such as
/// `jump` for a link. Chromium gives `doDefault` to each element that has no such action.
const MAIN_ACTIONS: [&str; 11] = [
    "click", "press", "activate", "toggle", "jump", "check", "uncheck", "cycle", "select", "open",
    "switch",
];

/// The states of an element, by the numbers of `AtspiStateType`.
#[derive(Clone, Copy, Debug)]
pub(super) struct States(u64);

impl States {
    const ACTIVE: u32 = 1;
    /// The element ended, and the application still knows its address.
    const DEFUNCT: u32 = 6;
    const EDITABLE: u32 = 7;
    const FOCUSED: u32 = 12;
    const MULTI_LINE: u32 = 17;
    const SHOWING: u32 = 25;
    const READ_ONLY: u32 = 43;

    fn has(self, state: u32) -> bool {
        self.0 & 1 << state != 0
    }
}

/// Whether an element is there, and on the screen.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum Presence {
    Visible,
    /// Such as an item of a closed menu.
    Hidden,
    /// The element ended, or its application does not answer.
    Ended,
}

/// An element of an application on the bus.
#[derive(Clone, Debug, PartialEq, Eq, Hash)]
pub(in crate::platform::linux) struct AccessibleNode(String, OwnedObjectPath);

impl AccessibleNode {
    pub(super) fn can_scroll(&self, connection: &BusConnection) -> bool {
        const VISIBLE: u32 = 30;
        self.has_state(connection, VISIBLE)
    }

    /// Creates the only kind of proxy that can read a property of an application.
    ///
    /// A cache of the properties is forbidden here, because it sends `GetAll`. Qt reads the
    /// second argument of each call of `org.freedesktop.DBus.Properties` without a check
    /// (5.15 to 6.9.0), and `GetAll` has one argument, so the call ends the application.
    fn proxy<'a>(
        &'a self,
        connection: &BusConnection,
        interface: &'static str,
    ) -> Option<Proxy<'a>> {
        proxy::Builder::new(connection)
            .destination(self.0.as_str())
            .ok()?
            .path(self.1.as_str())
            .ok()?
            .interface(interface)
            .ok()?
            .cache_properties(CacheProperties::No)
            .build()
            .ok()
    }

    /// The name of the application on the bus.
    pub(super) fn application(&self) -> &str {
        &self.0
    }

    /// Reports whether this is the address of no element.
    pub(super) fn is_null(&self) -> bool {
        self.1.as_str() == NO_OBJECT
    }

    /// The start of the text that a label or an input shows, without the places of the elements
    /// in it. `None` for an element without the interface for a text.
    fn text(&self, connection: &BusConnection, max_characters: usize) -> Option<String> {
        const EMBEDDED_ELEMENT: char = '\u{fffc}';
        let text = self.proxy(connection, "org.a11y.atspi.Text")?;
        // Firefox gives no text at all when the end is behind the last character.
        let count: i32 = connection.answer(text.get_property("CharacterCount"))?;
        let end = count.min(max_characters.try_into().unwrap_or(i32::MAX));
        let text: String = connection.answer(text.call("GetText", &(0, end)))?;
        Some(text.replace(EMBEDDED_ELEMENT, ""))
    }

    /// The text of an input, or of a label or a box without a name. Firefox gives the text of a
    /// page only in this way. Empty for each other element, also for a password field.
    pub(super) fn value(
        &self,
        connection: &BusConnection,
        role: u32,
        name: &str,
    ) -> Option<String> {
        const MAX_CHARACTERS: usize = 1000;
        let shows_text = match role {
            role::TEXT | role::ENTRY => true,
            _ => name.is_empty() && BOXES.contains(&role),
        };
        let text = shows_text.then(|| self.text(connection, MAX_CHARACTERS));
        text.flatten()
    }

    /// The number of the role in `AtspiRole`.
    pub(super) fn role(&self, connection: &BusConnection) -> Option<u32> {
        connection.answer(self.proxy(connection, ACCESSIBLE)?.call("GetRole", &()))
    }

    /// The process of the application. The D-Bus daemon answers this, so an application that hangs
    /// costs no time here.
    pub(super) fn process(&self, connection: &BusConnection) -> Option<i32> {
        let process: u32 = bus_daemon(connection)?
            .call("GetConnectionUnixProcessID", &(&*self.0,))
            .ok()?;
        process.try_into().ok()
    }

    /// The name of the role `role` of this element.
    ///
    /// Qt gives the name `text` to a password field, and GTK 4 the name `text box`. Only the
    /// number shows it, so a password field always has the same name here.
    pub(super) fn role_name(&self, connection: &BusConnection, role: u32) -> Option<String> {
        if role == role::PASSWORD_TEXT {
            return Some("password text".into());
        }
        let accessible = self.proxy(connection, ACCESSIBLE)?;
        connection.answer(accessible.call("GetRoleName", &()))
    }

    /// The name of the toolkit, for the root of an application.
    pub(super) fn toolkit(&self, connection: &BusConnection) -> Option<String> {
        let application = self.proxy(connection, "org.a11y.atspi.Application")?;
        connection.answer(application.get_property("ToolkitName"))
    }

    /// Reads the attributes, and returns whether the application answered. Only the call itself
    /// matters: see `AccessibilityBus::open_window`.
    pub(super) fn read_attributes(&self, connection: &BusConnection) -> bool {
        let accessible = self.proxy(connection, ACCESSIBLE);
        let answer = accessible
            .and_then(|accessible| connection.answer(accessible.call_method("GetAttributes", &())));
        answer.is_some()
    }

    pub(super) fn name(&self, connection: &BusConnection) -> Option<String> {
        let accessible = self.proxy(connection, ACCESSIBLE)?;
        connection.answer(accessible.get_property("Name"))
    }

    fn states(&self, connection: &BusConnection) -> Option<States> {
        let accessible = self.proxy(connection, ACCESSIBLE)?;
        let parts: Vec<u32> = connection.answer(accessible.call("GetState", &()))?;
        let part = |index: usize| u64::from(parts.get(index).copied().unwrap_or(0));
        Some(States(part(0) | part(1) << 32))
    }

    fn has_state(&self, connection: &BusConnection, state: u32) -> bool {
        self.states(connection)
            .is_some_and(|states| states.has(state))
    }

    pub(super) fn presence(&self, connection: &BusConnection) -> Presence {
        match self.states(connection) {
            Some(states) if !states.has(States::DEFUNCT) => {
                if states.has(States::SHOWING) {
                    Presence::Visible
                } else {
                    Presence::Hidden
                }
            }
            _ => Presence::Ended,
        }
    }

    /// Reports whether the element is on the screen. The items of a closed menu are not.
    pub(super) fn is_showing(&self, connection: &BusConnection) -> bool {
        self.has_state(connection, States::SHOWING)
    }

    pub(super) fn has_several_lines(&self, connection: &BusConnection) -> bool {
        self.has_state(connection, States::MULTI_LINE)
    }

    fn has_interface(&self, connection: &BusConnection, interface: &str) -> bool {
        let interfaces: Option<Vec<String>> = self
            .proxy(connection, ACCESSIBLE)
            .and_then(|accessible| connection.answer(accessible.call("GetInterfaces", &())));
        interfaces.is_some_and(|interfaces| interfaces.iter().any(|name| name == interface))
    }

    /// Reports whether the element has no name. A window without one is an open menu or list.
    pub(super) fn is_unnamed(&self, connection: &BusConnection) -> bool {
        self.name(connection).is_none_or(|name| name.is_empty())
    }

    /// Reports whether the element takes text.
    ///
    /// Browsers expose both `EDITABLE` and `READ_ONLY` on `<input readonly>`, so
    /// `READ_ONLY` takes precedence.
    pub(super) fn is_editable(&self, connection: &BusConnection) -> bool {
        self.states(connection)
            .is_some_and(|states| states.has(States::EDITABLE) && !states.has(States::READ_ONLY))
    }

    pub(super) fn children(&self, connection: &BusConnection) -> Option<Vec<Self>> {
        let accessible = self.proxy(connection, ACCESSIBLE)?;
        let children: Vec<(String, OwnedObjectPath)> =
            connection.answer(accessible.call("GetChildren", &()))?;
        let children = children.into_iter();
        Some(
            children
                .map(|(destination, path)| Self(destination, path))
                .collect(),
        )
    }

    /// Chromium can give the body of a scrolled page the height of the viewport
    /// at the top of the document. The body then loses SHOWING while the links
    /// in it still have it. Skip only this outer section. The caller still checks
    /// the visibility of each child and never visits a hidden subtree elsewhere.
    pub(super) fn content_children(&self, connection: &BusConnection, role: u32) -> Vec<Self> {
        if role == role::PASSWORD_TEXT {
            // A child can contain the password.
            return Vec::new();
        }
        let children = self.children(connection).unwrap_or_default();
        let [body] = children.as_slice() else {
            return children;
        };
        if role == role::DOCUMENT_WEB
            && body.application() == self.application()
            && !body.is_null()
            && body.role(connection) == Some(role::SECTION)
            && body.presence(connection) == Presence::Hidden
        {
            return body.children(connection).unwrap_or_default();
        }
        children
    }

    /// The parent in the same application.
    pub(super) fn parent(&self, connection: &BusConnection) -> Option<Self> {
        let accessible = self.proxy(connection, ACCESSIBLE)?;
        let parent: OwnedValue = connection.answer(accessible.get_property("Parent"))?;
        let (destination, path) = <(String, OwnedObjectPath)>::try_from(parent).ok()?;
        (destination == self.0 && path.as_str() != NO_OBJECT).then_some(Self(destination, path))
    }

    /// The position of the action that does what a click does.
    fn main_action(&self, connection: &BusConnection) -> Option<(Proxy<'_>, i32)> {
        let action = self.proxy(connection, "org.a11y.atspi.Action")?;
        let count: i32 = connection.answer(action.get_property("NActions"))?;
        let index = (0..count.clamp(0, 32)).find(|index| {
            let name: Option<String> = connection.answer(action.call("GetName", &(*index,)));
            name.is_some_and(|name| {
                MAIN_ACTIONS
                    .iter()
                    .any(|main| name.eq_ignore_ascii_case(main))
            })
        })?;
        Some((action, index))
    }

    pub(super) fn has_main_action(&self, connection: &BusConnection) -> bool {
        self.main_action(connection).is_some()
    }

    /// Does what a click does. Returns false when the permit ended before that.
    fn activate(&self, connection: &BusConnection, permit: &InputPermit) -> Option<bool> {
        // The search for the action asks the application, which can take some time.
        let (action, index) = self.main_action(connection)?;
        if permit.is_ended() {
            return Some(false);
        }
        connection.answer(action.call("DoAction", &(index,)))
    }
}

/// The connection of each application, and the D-Bus daemon that knows their processes.
fn registry_roots(connection: &BusConnection) -> Option<Vec<AccessibleNode>> {
    let root = AccessibleNode(
        "org.a11y.atspi.Registry".into(),
        OwnedObjectPath::try_from("/org/a11y/atspi/accessible/root").ok()?,
    );
    root.children(connection)
}

fn bus_daemon(connection: &BusConnection) -> Option<Proxy<'static>> {
    const NAME: &str = "org.freedesktop.DBus";
    Proxy::new(connection, NAME, "/org/freedesktop/DBus", NAME).ok()
}

/// What the bus knows about a window of the desktop.
pub(super) enum WindowNode {
    Found(AccessibleNode),
    /// The application does not answer, or it has no element for this window.
    Unreadable,
    /// The application is not on the bus.
    Absent,
}

/// Selects the element of the window with a title from the windows of its application.
///
/// The title can belong to two windows, and an application can change it a moment after the window
/// list. When the window is the front one, it is the active window of its application then, or its
/// only one. An open list is a window without a title, and without a window manager no window is
/// active.
fn select_window(
    connection: &BusConnection,
    windows: Vec<AccessibleNode>,
    title: &str,
    is_front: bool,
) -> Option<AccessibleNode> {
    let (titled, others): (Vec<_>, Vec<_>) = windows
        .into_iter()
        .partition(|node| node.name(connection).as_deref() == Some(title));
    let mut candidates = match (titled.len(), is_front) {
        (1, _) => titled,
        (_, false) => return None,
        (0, true) => others,
        (_, true) => titled,
    };
    if candidates.len() > 1 {
        let is_active = |node: &AccessibleNode| node.has_state(connection, States::ACTIVE);
        let has_active = candidates.iter().any(is_active);
        candidates.retain(|node| {
            if has_active {
                is_active(node)
            } else {
                !node.is_unnamed(connection)
            }
        });
    }
    candidates.pop().filter(|_| candidates.is_empty())
}

/// The facts about an element that the application knows without its area.
pub(super) struct Facts {
    /// The number of the role in `AtspiRole`.
    pub(super) role: u32,
    pub(super) name: String,
    pub(super) value: Option<String>,
}

impl AccessibleNode {
    /// The position and the size.
    pub(super) fn extents(&self, connection: &BusConnection, space: Space) -> Option<Extents> {
        let component = self.proxy(connection, COMPONENT)?;
        connection.answer(component.call("GetExtents", &(space as u32,)))
    }

    /// Creates the element for a caller, without its area.
    pub(super) fn element(
        &self,
        connection: &BusConnection,
        facts: Facts,
        window: &DesktopWindow,
    ) -> Option<Element> {
        let mut element = Element {
            app_id: window.info.app_id.clone(),
            app_name: window.info.app_name.clone(),
            role: self.role_name(connection, facts.role)?,
            name: facts.name,
            value_available: facts.value.is_some(),
            value: facts.value.unwrap_or_default(),
            ..Element::default()
        };
        if facts.role == role::PASSWORD_TEXT {
            element.hide_value();
        }
        Some(element)
    }

    /// Adds the area to an element of this node. Returns `None` for a node outside the window.
    pub(super) fn place(
        &self,
        connection: &BusConnection,
        mut element: Element,
        (placement, region): (&Placement, &Region),
        display: &ComputerRect,
    ) -> Option<Element> {
        element.bounds = placement.bounds(connection, self, region)?;
        element.click_point = click_point(&element.bounds, &placement.clips(display, region));
        Some(element)
    }

    /// Finds the innermost element at a position of a window.
    pub(super) fn innermost_at(
        mut self,
        connection: &BusConnection,
        (x, y): (i32, i32),
    ) -> Option<Self> {
        const MAX_DEPTH: usize = 32;
        for _ in 0..MAX_DEPTH {
            // An element inside a password field can hold its value.
            if self.role(connection)? == role::PASSWORD_TEXT {
                return Some(self);
            }
            let position = (x, y, Space::Window as u32);
            let answer: Option<(String, OwnedObjectPath)> =
                self.proxy(connection, COMPONENT).and_then(|component| {
                    connection.answer(component.call("GetAccessibleAtPoint", &position))
                });
            let Some((destination, path)) = answer else {
                return Some(self);
            };
            if destination != self.0 || path.as_str() == NO_OBJECT || path == self.1 {
                return Some(self);
            }
            self = Self(destination, path);
        }
        None
    }
}

fn input_pattern(properties: &std::collections::HashMap<String, String>) -> &str {
    if properties
        .get("text-input-type")
        .is_some_and(|value| value == "month")
    {
        return "yyyy-mm";
    }
    properties
        .get("placeholder-text")
        .or_else(|| properties.get("placeholder"))
        .filter(|text| text.eq_ignore_ascii_case("dd.mm.yyyy"))
        .map_or("", String::as_str)
}

/// Reads the attributes of a calendar candidate, retrying briefly on an entry when the first
/// `GetAttributes` call returns no pattern.
///
/// Firefox can return empty or partial attributes on the very first `GetAttributes` call to a
/// content-process node before its accessibility attribute cache populates, while a follow-up
/// read on the same node returns `placeholder-text`.
fn read_calendar_attributes(
    role: u32,
    mut read: impl FnMut() -> Option<std::collections::HashMap<String, String>>,
    mut pause: impl FnMut(Duration),
) -> std::collections::HashMap<String, String> {
    let mut properties = read().unwrap_or_default();
    if role != role::ENTRY
        || !input_pattern(&properties).is_empty()
        || properties.contains_key("type")
    {
        return properties;
    }
    for delay in [50, 100, 150] {
        pause(Duration::from_millis(delay));
        if let Some(next) = read() {
            properties = next;
            if !input_pattern(&properties).is_empty() || properties.contains_key("type") {
                return properties;
            }
        }
    }
    properties
}

#[test]
fn calendar_attributes_retries_cold_entry_until_pattern_appears() {
    let mut calls = 0;
    let attrs = read_calendar_attributes(
        role::ENTRY,
        || {
            calls += 1;
            match calls {
                1 => Some(std::collections::HashMap::from([(
                    "tag".into(),
                    "input".into(),
                )])),
                _ => Some(std::collections::HashMap::from([(
                    "placeholder-text".into(),
                    "DD.MM.YYYY".into(),
                )])),
            }
        },
        |_| {},
    );
    assert_eq!(calls, 2);
    assert_eq!(input_pattern(&attrs), "DD.MM.YYYY");

    let mut timeout_calls = 0;
    let attrs = read_calendar_attributes(
        role::ENTRY,
        || {
            timeout_calls += 1;
            if timeout_calls == 1 {
                None
            } else {
                Some(std::collections::HashMap::from([(
                    "placeholder-text".into(),
                    "DD.MM.YYYY".into(),
                )]))
            }
        },
        |_| {},
    );
    assert_eq!(timeout_calls, 2);
    assert_eq!(input_pattern(&attrs), "DD.MM.YYYY");

    let mut warm_calls = 0;
    let attrs = read_calendar_attributes(
        role::ENTRY,
        || {
            warm_calls += 1;
            Some(std::collections::HashMap::from([(
                "placeholder-text".into(),
                "DD.MM.YYYY".into(),
            )]))
        },
        |_| panic!("warm entry must not sleep"),
    );
    assert_eq!(warm_calls, 1);
    assert_eq!(input_pattern(&attrs), "DD.MM.YYYY");

    let mut plain_calls = 0;
    let attrs = read_calendar_attributes(
        role::ENTRY,
        || {
            plain_calls += 1;
            Some(std::collections::HashMap::from([(
                "tag".into(),
                "input".into(),
            )]))
        },
        |_| {},
    );
    assert_eq!(plain_calls, 4);
    assert_eq!(input_pattern(&attrs), "");
}
#[test]
fn placeholder_is_exposed_by_both_browsers() {
    for key in ["placeholder-text", "placeholder"] {
        let attrs = std::collections::HashMap::from([(key.to_owned(), "DD.MM.YYYY".to_owned())]);
        assert_eq!(input_pattern(&attrs), "DD.MM.YYYY");
    }
}
#[test]
fn a_month_entry_needs_the_declared_input_type() {
    let attrs = std::collections::HashMap::from([("text-input-type".into(), "month".into())]);
    assert_eq!(input_pattern(&attrs), "yyyy-mm");
    assert_eq!(input_pattern(&std::collections::HashMap::new()), "");
}
fn part_role(role: &str, label: &str) -> bool {
    matches!(role, "spin button" | "spinbutton")
        || role == "entry" && crate::platform::calendar::is_period(label)
}
#[test]
fn firefox_period_is_a_text_entry() {
    assert!(part_role("entry", "AM/PM"));
    assert!(!part_role("password text", "AM/PM"));
    assert!(!part_role("entry", "Notes"));
}
fn segmented_role(role: &str) -> bool {
    matches!(role, "date editor" | "time editor" | "spin box")
}
#[test]
fn a_spin_box_alone_cannot_confirm_a_calendar_value() {
    assert!(segmented_role("spin box"));
    assert!(!segmented_role("entry"));
}
impl AccessibilityBus {
    #[cfg(test)]
    pub(in crate::platform::linux) fn enabled(&self, node: &AccessibleNode) -> bool {
        const ENABLED: u32 = 8;
        node.has_state(&self.connection, ENABLED)
    }

    pub(in crate::platform::linux) fn calendar(
        &self,
        field: &AccessibleNode,
    ) -> crate::platform::calendar::Field<AccessibleNode> {
        use crate::platform::calendar::{pattern_hint, Field, Segment};
        let c = &self.connection;
        let attrs = |node: &AccessibleNode| -> Option<std::collections::HashMap<String, String>> {
            c.answer(node.proxy(c, ACCESSIBLE)?.call("GetAttributes", &()))
        };
        let mut result = Field::default();
        let Some(role) = field.role(c) else {
            return result;
        };
        if role == role::PASSWORD_TEXT {
            return result;
        }
        let properties = read_calendar_attributes(role, || attrs(field), std::thread::sleep);
        result.segmented = field.role_name(c, role).is_some_and(|r| segmented_role(&r))
            || properties.get("type").is_some_and(|kind| {
                matches!(kind.as_str(), "date" | "month" | "datetime-local" | "time")
            });
        result.pattern = pattern_hint(input_pattern(&properties));
        let mut queue = VecDeque::from([(field.clone(), 0)]);
        let mut count = 0;
        while let Some((parent, level)) = queue.pop_front() {
            for node in parent.children(c).unwrap_or_default() {
                count += 1;
                if count > 32 {
                    if result.segmented {
                        result.parts.clear();
                    }
                    return result;
                }
                let Some(role) = node.role(c) else { continue };
                if role == role::PASSWORD_TEXT {
                    continue;
                }
                let role_name = node.role_name(c, role).unwrap_or_default();
                if level < 2
                    && matches!(
                        role_name.as_str(),
                        "panel" | "section" | "grouping" | "filler"
                    )
                {
                    queue.push_back((node, level + 1));
                    continue;
                }
                let label = node.name(c).unwrap_or_default();
                if !part_role(&role_name, &label) {
                    continue;
                }
                result.segmented = true;
                if role_name == "entry" {
                    let shown = node.text(c, 32).unwrap_or_default();
                    result.parts.push(Segment {
                        handle: node,
                        label,
                        range: None,
                        shown,
                    });
                    continue;
                }
                let value = node.proxy(c, "org.a11y.atspi.Value");
                let read = |key: &str| -> Option<u32> {
                    let n: f64 = c.answer(value.as_ref()?.get_property(key))?;
                    (n.is_finite() && n >= 0.0 && n <= f64::from(u32::MAX) && n.fract() == 0.0)
                        .then_some(n as u32)
                };
                let range = read("MinimumValue").zip(read("MaximumValue"));
                let shown = crate::platform::calendar::part_value(
                    attrs(&node).and_then(|m| m.get("valuetext").cloned()),
                    range,
                    || read("CurrentValue"),
                )
                .or_else(|| node.text(c, 32))
                .unwrap_or_default();
                result.parts.push(Segment {
                    handle: node.clone(),
                    label,
                    range,
                    shown,
                });
            }
        }
        result
    }

    pub(in crate::platform::linux) fn is_inside(
        &self,
        node: &AccessibleNode,
        root: &AccessibleNode,
    ) -> bool {
        std::iter::successors(Some(node.clone()), |child| child.parent(&self.connection))
            .take(128)
            .any(|item| item == *root)
    }

    pub(in crate::platform::linux) fn reveal(
        &self,
        permit: &InputPermit,
        node: &AccessibleNode,
    ) -> bool {
        const ANYWHERE: u32 = 6;
        node.proxy(&self.connection, COMPONENT)
            .is_some_and(|component| {
                !permit.is_ended()
                    && component
                        .call::<_, _, bool>("ScrollTo", &(ANYWHERE,))
                        .unwrap_or(false)
            })
    }

    /// Finds the element of a window. `is_front` states that the window has the focus, or that it is
    /// the topmost one.
    ///
    /// # Errors
    /// Returns an error when the registry does not answer.
    pub(super) fn window_node(
        &self,
        window: &ComputerWindow,
        is_front: bool,
    ) -> Result<WindowNode, String> {
        let connection = &self.connection;
        let applications = registry_roots(connection)
            .ok_or("the registry of the accessibility bus does not answer")?;
        let is_owner =
            |node: &AccessibleNode| window.pid != 0 && node.process(connection) == Some(window.pid);
        let mut is_absent = true;
        for application in applications.into_iter().filter(is_owner) {
            is_absent = false;
            let windows: Vec<_> = application
                .children(connection)
                .unwrap_or_default()
                .into_iter()
                .filter(|node| node.application() == application.application() && !node.is_null())
                .collect();
            if let Some(found) = select_window(connection, windows, &window.title, is_front) {
                return Ok(WindowNode::Found(found));
            }
        }
        Ok(if is_absent {
            WindowNode::Absent
        } else {
            WindowNode::Unreadable
        })
    }

    pub(super) fn application_window(
        &self,
        windows: &[DesktopWindow],
        window: &DesktopWindow,
    ) -> Option<AccessibleNode> {
        let front = front_window(windows, |_| true);
        let is_front = front.is_some_and(|front| front.info.window_id == window.info.window_id);
        match self.window_node(&window.info, is_front) {
            Ok(WindowNode::Found(node)) => Some(node),
            _ => None,
        }
    }

    /// As `application_window`, and opens the tree of a Chromium application below the window.
    fn opened_window(
        &self,
        windows: &[DesktopWindow],
        window: &DesktopWindow,
        poll: &mut dyn FnMut(),
    ) -> Option<AccessibleNode> {
        let node = self.application_window(windows, window)?;
        self.open_window(&node, poll);
        Some(node)
    }

    /// Reads the element at a point of the desktop. Returns `None` for a menu.
    pub(in crate::platform::linux) fn element_at(
        &self,
        windows: &[DesktopWindow],
        display: &ComputerRect,
        point: (f64, f64),
    ) -> Option<(Element, AccessibleNode)> {
        let connection = &self.connection;
        let window = topmost_application_at(windows, point)?;
        let (node, placement, region) = self.find_at(windows, window, point)?;
        let role = node.role(connection)?;
        let name = node.name(connection).unwrap_or_default();
        let value = node.value(connection, role, &name);
        let element = node.element(connection, Facts { role, name, value }, window)?;
        let element = node.place(connection, element, (&placement, &region), display)?;
        Some((element, node))
    }

    /// Finds the innermost element of a window at a point of the desktop.
    pub(in crate::platform::linux) fn node_at(
        &self,
        windows: &[DesktopWindow],
        window: &DesktopWindow,
        point: (f64, f64),
    ) -> Option<AccessibleNode> {
        self.find_at(windows, window, point).map(|(node, ..)| node)
    }

    fn find_at(
        &self,
        windows: &[DesktopWindow],
        window: &DesktopWindow,
        point: (f64, f64),
    ) -> Option<(AccessibleNode, Placement, Region)> {
        let root = self.opened_window(windows, window, &mut || {})?;
        let placement = Placement::of(&self.connection, &root, window.content.as_ref()?)?;
        let deadline = Instant::now() + SEARCH_LIMIT;
        let (node, region) = placement.element_at(&self.connection, point, deadline)?;
        Some((node, placement, region))
    }

    /// Replaces the text of an element. Returns false when the element has no function for it.
    pub(in crate::platform::linux) fn set_text(
        &self,
        permit: &InputPermit,
        target: &AccessibleNode,
        text: &str,
    ) -> bool {
        // Firefox reports a success for such a field, and changes nothing.
        !target.has_state(&self.connection, States::READ_ONLY)
            && !permit.is_ended()
            && target
                .proxy(&self.connection, EDITABLE_TEXT)
                .and_then(|proxy| proxy.call("SetTextContents", &(text,)).ok())
                .unwrap_or(false)
    }

    /// Finds the field that a new text for `node` replaces. Each part of a formatted text is
    /// editable, and only the outermost one gets the focus and the keys. An application that can set
    /// the text of one part, such as of a paragraph, does only that.
    pub(super) fn field_of(&self, node: &AccessibleNode) -> AccessibleNode {
        let connection = &self.connection;
        let mut field = node.clone();
        if node.has_interface(connection, EDITABLE_TEXT) {
            return field;
        }
        while let Some(parent) = field
            .parent(connection)
            .filter(|parent| parent.is_editable(connection))
        {
            field = parent;
        }
        field
    }

    /// Gives the focus to an element without the pointer. An open list of the application closes
    /// then. Returns false when the element takes no focus in this way.
    pub(in crate::platform::linux) fn grab_focus(
        &self,
        permit: &InputPermit,
        node: &AccessibleNode,
    ) -> bool {
        !permit.is_ended()
            && node
                .proxy(&self.connection, COMPONENT)
                .and_then(|proxy| proxy.call("GrabFocus", &()).ok())
                .unwrap_or(false)
    }

    /// Reports whether an element has the focus, or an element inside it, as in a box that holds an
    /// input.
    pub(in crate::platform::linux) fn has_focus(&self, node: &AccessibleNode) -> bool {
        const MAX_ELEMENTS: usize = 64;
        let connection = &self.connection;
        let mut queue = VecDeque::from([node.clone()]);
        for _ in 0..MAX_ELEMENTS {
            let Some(node) = queue.pop_front() else {
                break;
            };
            if node.has_state(connection, States::FOCUSED) {
                return true;
            }
            queue.extend(node.children(connection).unwrap_or_default());
        }
        false
    }

    /// The present text of a field, or `None` for a password field and for one that gives no text.
    pub(in crate::platform::linux) fn field_text(
        &self,
        node: &AccessibleNode,
    ) -> std::task::Poll<Option<String>> {
        let connection = &self.connection;
        connection.forget_silence();
        let text = node
            .role(connection)
            .filter(|role| *role != role::PASSWORD_TEXT)
            .and_then(|_| node.text(connection, usize::MAX));
        if connection.has_silence() {
            std::task::Poll::Pending
        } else {
            std::task::Poll::Ready(text)
        }
    }

    /// Selects an item through the menu bar of a window. `path` holds the title of each menu
    /// and of the item. The search polls through `poll`.
    ///
    /// # Errors
    /// Returns the reason when it selects nothing. When the permit ended meanwhile, such as after the
    /// stop shortcut, the permit has the reason.
    pub(in crate::platform::linux) fn select_menu_item(
        &self,
        permit: &InputPermit,
        (windows, window): (&[DesktopWindow], &DesktopWindow),
        path: &[String],
        poll: &mut dyn FnMut(),
    ) -> Result<(), MenuMiss> {
        let connection = &self.connection;
        let window = self.opened_window(windows, window, poll);
        let started = Instant::now();
        let mut may_continue = || {
            poll();
            !permit.is_ended() && started.elapsed() < MENU_LIMIT
        };
        let menu_bar = window
            .ok_or(MenuMiss::NoMenuBar)
            .and_then(|window| find_menu_bar(connection, window, &mut may_continue));
        let item = menu_bar.and_then(|menu_bar| {
            path.iter()
                .enumerate()
                .try_fold(menu_bar, |menu, (level, title)| {
                    find_menu_item(connection, &menu, (level, title), &mut may_continue)
                })
        });
        // An entry without an answer looks as if it is not there.
        let item = item.map_err(|miss| {
            if connection.has_silence() {
                MenuMiss::NoAnswer
            } else {
                miss
            }
        })?;
        if item.activate(connection, permit) == Some(true) {
            Ok(())
        } else {
            Err(MenuMiss::NotRun)
        }
    }
}

/// Returns the window that receives the pointer at a point, or `None` when a menu is there.
fn topmost_application_at(windows: &[DesktopWindow], point: (f64, f64)) -> Option<&DesktopWindow> {
    topmost_at(windows, point).filter(|window| window.is_application)
}

/// Finds the first menu bar of a window. The search goes from the outer elements to the inner
/// ones, because the menu bar is near the window. It ends when `may_continue` returns false.
fn find_menu_bar(
    connection: &BusConnection,
    window: AccessibleNode,
    may_continue: &mut dyn FnMut() -> bool,
) -> Result<AccessibleNode, MenuMiss> {
    let app = window.0.clone();
    let mut queue = VecDeque::from([window]);
    while let Some(node) = queue.pop_front() {
        if !may_continue() {
            return Err(MenuMiss::NoAnswer);
        }
        if node.0 != app {
            continue;
        }
        if node.role(connection) == Some(role::MENU_BAR) {
            return Ok(node);
        }
        queue.extend(node.children(connection).unwrap_or_default());
    }
    Err(MenuMiss::NoMenuBar)
}

/// Finds the only item with a title in a menu, which is the one of `level`. The items of a closed menu
/// are not on the screen, so the search also takes these. It ends when `may_continue` returns false.
fn find_menu_item(
    connection: &BusConnection,
    menu: &AccessibleNode,
    (level, title): (usize, &str),
    may_continue: &mut dyn FnMut() -> bool,
) -> Result<AccessibleNode, MenuMiss> {
    let mut queue = VecDeque::from(menu.children(connection).unwrap_or_default());
    let mut matched = None;
    let mut entries = Vec::new();
    while let Some(node) = queue.pop_front() {
        if !may_continue() {
            return Err(MenuMiss::NoAnswer);
        }
        if node.0 != menu.0 {
            continue;
        }
        let Some(role) = node.role(connection) else {
            continue;
        };
        let is_item = matches!(
            role,
            role::MENU | role::MENU_ITEM | role::CHECK_MENU_ITEM | role::RADIO_MENU_ITEM
        );
        let name = is_item.then(|| node.name(connection).unwrap_or_default());
        let name = name.filter(|name| !name.is_empty());
        if name.as_deref() == Some(title) {
            if matched.is_some() {
                return Err(MenuMiss::SeveralEntries { level });
            }
            matched = Some(node);
        } else if let Some(name) = name {
            entries.push(name);
        } else if matches!(role, role::MENU | role::POPUP_MENU | role::PANEL) {
            // Qt puts a `popup menu` between a menu and its items.
            queue.extend(node.children(connection).unwrap_or_default());
        }
    }
    matched.ok_or(MenuMiss::NoEntry { level, entries })
}

#[cfg(test)]
mod tests {
    use std::sync::{Arc, Mutex};

    use super::*;
    use crate::inspect::ElementSearch;
    use crate::platform::action::{Lookup, Use};
    use crate::platform::linux::accessibility::OpenedWindows;
    use crate::platform::linux::action_desktop::samples::locate;
    use crate::platform::linux::test_bus::TestBus;
    use crate::platform::target::NativeElement;
    use crate::stop::StopSignal;

    const SERVICE: &str = "org.a11y.atspi.Registry";

    /// A password field whose role name does not show it.
    const QT_PASSWORD: &str = "Qt password";

    struct BusAddress(String);

    #[zbus::interface(name = "org.a11y.Bus")]
    impl BusAddress {
        fn get_address(&self) -> &str {
            &self.0
        }
    }

    struct Object {
        title: &'static str,
        role: &'static str,
        parent: String,
        children: Vec<String>,
        is_showing: bool,
    }

    #[zbus::interface(name = "org.a11y.atspi.Accessible")]
    impl Object {
        #[zbus(property)]
        fn name(&self) -> &str {
            self.title
        }

        #[zbus(property)]
        fn parent(&self) -> (String, OwnedObjectPath) {
            let path = OwnedObjectPath::try_from(self.parent.as_str()).unwrap();
            (SERVICE.into(), path)
        }

        fn get_role_name(&self) -> &str {
            self.role
        }

        fn get_role(&self) -> u32 {
            match self.role {
                _ if self.title == QT_PASSWORD => role::PASSWORD_TEXT,
                "password text" => role::PASSWORD_TEXT,
                "text" => role::TEXT,
                "label" => role::LABEL,
                "menu bar" => role::MENU_BAR,
                "menu" => role::MENU,
                "menu item" => role::MENU_ITEM,
                "application" => role::APPLICATION,
                "popup menu" => role::POPUP_MENU,
                _ => 0,
            }
        }

        fn get_state(&self) -> Vec<u32> {
            let is_field = self.title == "Note";
            vec![
                u32::from(self.is_showing) << States::SHOWING
                    | u32::from(is_field) << States::EDITABLE,
                0,
            ]
        }

        fn get_children(&self) -> Vec<(&'static str, OwnedObjectPath)> {
            self.children
                .iter()
                .map(|path| (SERVICE, OwnedObjectPath::try_from(path.as_str()).unwrap()))
                .collect()
        }
    }

    struct Area((i32, i32, i32, i32));

    #[expect(clippy::unused_self, reason = "zbus requires an instance receiver")]
    #[zbus::interface(name = "org.a11y.atspi.Component")]
    impl Area {
        fn get_extents(&self, coordinates: u32) -> (i32, i32, i32, i32) {
            assert_eq!(coordinates, 1);
            self.0
        }

        fn get_accessible_at_point(
            &self,
            x: i32,
            y: i32,
            coordinates: u32,
        ) -> (&'static str, OwnedObjectPath) {
            let path = match (x, y, coordinates) {
                (22, 40, 1) => "/editable",
                (23, 40, 1) => "/gtk_password",
                (24, 40, 1) => "/qt_password",
                (25, 40, 1) => "/qt_button",
                (26, 40, 1) => "/qt_switch",
                (27, 40, 1) => "/focus_only",
                (28, 40, 1) => "/button_label",
                (29, 40, 1) => "/web_link",
                (30, 40, 1) => "/web_check_box",
                _ => "/org/a11y/atspi/null",
            };
            (SERVICE, OwnedObjectPath::try_from(path).unwrap())
        }
    }

    type Events = Arc<Mutex<Vec<String>>>;

    struct Editable(Events);

    #[zbus::interface(name = "org.a11y.atspi.EditableText")]
    impl Editable {
        fn set_text_contents(&mut self, incoming: &str) -> bool {
            self.0.lock().unwrap().push(incoming.into());
            true
        }
    }

    /// Collects the path and the name of each method that a client of the bus calls.
    struct MonitoredCalls(std::thread::JoinHandle<Vec<(String, String)>>);

    const LAST_CALL: &str = "EndOfTest";

    impl MonitoredCalls {
        fn start(bus: &TestBus) -> Self {
            let connection = bus.builder().build().unwrap();
            connection
                .call_method(
                    Some("org.freedesktop.DBus"),
                    "/org/freedesktop/DBus",
                    Some("org.freedesktop.DBus.Monitoring"),
                    "BecomeMonitor",
                    &(["type='method_call'"].as_slice(), 0_u32),
                )
                .unwrap();
            Self(std::thread::spawn(move || {
                zbus::blocking::MessageIterator::from(connection)
                    .filter_map(|message| {
                        let message = message.ok()?;
                        let header = message.header();
                        Some((header.path()?.to_string(), header.member()?.to_string()))
                    })
                    .take_while(|(_, member)| member != LAST_CALL)
                    .collect()
            }))
        }

        fn finish(self, bus: &TestBus) -> Vec<(String, String)> {
            let connection = bus.builder().build().unwrap();
            // The bus itself has no such method.
            connection
                .call_method(
                    Some("org.freedesktop.DBus"),
                    "/org/freedesktop/DBus",
                    Some("org.freedesktop.DBus"),
                    LAST_CALL,
                    &(),
                )
                .unwrap_err();
            self.0.join().unwrap()
        }
    }

    struct Text;

    #[expect(clippy::unused_self, reason = "zbus requires an instance receiver")]
    #[zbus::interface(name = "org.a11y.atspi.Text")]
    impl Text {
        #[zbus(property)]
        fn character_count(&self) -> i32 {
            10
        }

        fn get_text(&self, start: i32, end: i32) -> &'static str {
            assert_eq!((start, end), (0, 10));
            "typed text"
        }
    }

    /// The local user presses the stop shortcut when an application answers the question for its
    /// action.
    type StopAtQuestion = Arc<Mutex<Option<StopSignal>>>;

    /// An element whose second action has the given name.
    struct Button(&'static str, Events, StopAtQuestion);

    #[zbus::interface(name = "org.a11y.atspi.Action")]
    impl Button {
        #[expect(clippy::unused_self, reason = "zbus requires an instance receiver")]
        #[zbus(property, name = "NActions")]
        fn action_count(&self) -> i32 {
            2
        }

        fn get_name(&self, index: i32) -> &str {
            if let Some(stop) = &*self.2.lock().unwrap() {
                stop.press();
            }
            if index == 1 {
                self.0
            } else {
                "SetFocus"
            }
        }

        fn do_action(&mut self, index: i32) -> bool {
            assert_eq!(index, 1);
            self.1.lock().unwrap().push(self.0.into());
            true
        }
    }

    /// An application with the windows "Example notes", "Second window" and "Qt window".
    struct Fixture {
        bus: TestBus,
        events: Events,
        stop_at_question: StopAtQuestion,
        service: zbus::blocking::Connection,
    }

    const CONTENT: ComputerRect = ComputerRect {
        x: 100.0,
        y: 50.0,
        width: 800.0,
        height: 600.0,
    };

    const DISPLAY: ComputerRect = ComputerRect {
        x: 0.0,
        y: 0.0,
        width: 1280.0,
        height: 800.0,
    };

    impl Fixture {
        /// Returns `None` on a host without `dbus-daemon`.
        fn start() -> Option<Self> {
            let bus = TestBus::start()?;
            let events = Events::default();
            let stop_at_question = StopAtQuestion::default();
            let button = |name| Button(name, events.clone(), stop_at_question.clone());
            let mut builder = bus
                .builder()
                .name(SERVICE)
                .unwrap()
                .name("org.a11y.Bus")
                .unwrap()
                .serve_at("/org/a11y/bus", BusAddress(bus.address.clone()))
                .unwrap()
                .serve_at("/editable", Editable(events.clone()))
                .unwrap()
                .serve_at("/editable", Text)
                .unwrap()
                .serve_at("/qt_password", Editable(events.clone()))
                .unwrap()
                .serve_at("/qt_password", Text)
                .unwrap()
                .serve_at("/gtk_password", Editable(events.clone()))
                .unwrap()
                .serve_at("/gtk_password", Text)
                .unwrap()
                .serve_at("/save", button("click"))
                .unwrap()
                .serve_at("/qt_button", button("Press"))
                .unwrap()
                .serve_at("/qt_switch", button("Toggle"))
                .unwrap()
                .serve_at("/focus_only", button("ShowMenu"))
                .unwrap()
                .serve_at("/web_link", button("jump"))
                .unwrap()
                .serve_at("/web_check_box", button("uncheck"))
                .unwrap()
                .serve_at("/send", button("click"))
                .unwrap();
            for path in [
                "/editable",
                "/gtk_password",
                "/qt_password",
                "/hidden",
                "/save",
                "/other",
                "/send",
                "/button_label",
            ] {
                builder = builder.serve_at(path, Area((2, 30, 40, 20))).unwrap();
            }
            for path in ["/window", "/second", "/third", "/app"] {
                builder = builder.serve_at(path, Area((0, 0, 800, 600))).unwrap();
            }
            let labels: Vec<_> = (0..300).map(|index| format!("/label/{index}")).collect();
            let children = |paths: &[&str]| -> Vec<String> {
                paths.iter().map(|path| (*path).into()).collect()
            };
            let mut objects = vec![
                (
                    "/org/a11y/atspi/accessible/root",
                    "",
                    "desktop frame",
                    children(&["/app"]),
                ),
                (
                    "/app",
                    "Notes",
                    "application",
                    children(&["/window", "/second", "/third"]),
                ),
                ("/third", "Qt window", "frame", children(&["/qt_menu"])),
                (
                    "/window",
                    "Example notes",
                    "frame",
                    children(&[
                        "/editable",
                        "/gtk_password",
                        "/qt_password",
                        "/menu",
                        "/send",
                    ]),
                ),
                (
                    "/second",
                    "Second window",
                    "frame",
                    // The search for the menu bar reads it before the labels.
                    [children(&["/menu", "/other"]), labels].concat(),
                ),
                ("/other", "Other", "push button", Vec::new()),
                ("/send", "Send", "push button", children(&["/button_label"])),
                ("/button_label", "", "label", Vec::new()),
                ("/editable", "Note", "text", Vec::new()),
                (
                    "/gtk_password",
                    "Password",
                    "password text",
                    children(&["/hidden"]),
                ),
                ("/qt_password", QT_PASSWORD, "text", Vec::new()),
                ("/hidden", "Hidden descendant", "text", Vec::new()),
                ("/menu", "", "menu bar", children(&["/file"])),
                ("/file", "File", "menu", children(&["/save"])),
                ("/qt_menu", "", "menu bar", children(&["/qt_file"])),
                ("/qt_file", "File", "menu item", children(&["/qt_popup"])),
                ("/qt_popup", "", "popup menu", children(&["/save"])),
                ("/save", "Save", "menu item", Vec::new()),
            ];
            for path in [
                "/qt_button",
                "/qt_switch",
                "/focus_only",
                "/web_link",
                "/web_check_box",
            ] {
                objects.push((path, "", "check box", Vec::new()));
            }
            let parent_of = |path: &str| {
                objects
                    .iter()
                    .find(|(.., children)| children.iter().any(|child| child == path))
                    .map_or(NO_OBJECT, |(parent, ..)| *parent)
                    .to_string()
            };
            let parents: Vec<_> = objects.iter().map(|(path, ..)| parent_of(path)).collect();
            for ((path, title, role, children), parent) in objects.into_iter().zip(parents) {
                let object = Object {
                    title,
                    role,
                    parent,
                    children,
                    // The menu "File" is closed.
                    is_showing: path != "/save",
                };
                builder = builder.serve_at(path, object).unwrap();
            }
            for index in 0..300 {
                let label = Object {
                    title: "Row",
                    role: "label",
                    parent: "/second".into(),
                    children: Vec::new(),
                    is_showing: true,
                };
                let path = format!("/label/{index}");
                builder = builder.serve_at(path.clone(), Area((0, 0, 9, 9))).unwrap();
                builder = builder.serve_at(path, label).unwrap();
            }
            Some(Self {
                service: builder.build().unwrap(),
                bus,
                events,
                stop_at_question,
            })
        }

        fn connect(&self) -> AccessibilityBus {
            AccessibilityBus::connect(Some(&self.bus.address), OpenedWindows::default()).unwrap()
        }

        fn events(&self) -> Vec<String> {
            std::mem::take(&mut *self.events.lock().unwrap())
        }
    }

    fn window(title: &str) -> DesktopWindow {
        DesktopWindow {
            info: ComputerWindow {
                pid: std::process::id() as i32,
                app_name: "Notes".into(),
                title: title.into(),
                // The title bar and the border do not move the accessibility positions.
                bounds: Some(ComputerRect {
                    x: 95.0,
                    y: 20.0,
                    width: 810.0,
                    height: 635.0,
                }),
                ..Default::default()
            },
            content: Some(CONTENT),
            visible: true,
            is_application: true,
            ..Default::default()
        }
    }

    /// The elements with a name in the window "Example notes", in their order.
    const NAMES: [&str; 5] = ["Example notes", "Note", "Password", QT_PASSWORD, "Send"];

    fn names(elements: &[Element]) -> Vec<&str> {
        elements
            .iter()
            .map(|element| element.name.as_str())
            .filter(|name| !name.is_empty())
            .collect()
    }

    /// Each element of the window with the focus, and whether some are missing.
    fn search(
        bus: &AccessibilityBus,
        windows: &[DesktopWindow],
        limit: usize,
    ) -> (Vec<Element>, bool) {
        let mut search = ElementSearch::snapshot();
        search.max_elements = limit;
        let found = bus.search(windows, &DISPLAY, &search, &mut || {}).unwrap();
        let elements = found.elements.into_iter().map(|(element, _)| element);
        (elements.collect(), found.is_truncated)
    }

    /// Each element of a window with its node.
    fn controls(bus: &AccessibilityBus, window: &DesktopWindow) -> Vec<(Element, AccessibleNode)> {
        let windows = std::slice::from_ref(window);
        let search = ElementSearch::snapshot();
        let found = bus.search(windows, &DISPLAY, &search, &mut || {});
        found.unwrap().elements
    }

    #[test]
    fn action_dispatch_atspi_uses_owning_application_and_never_reads_a_password() {
        let Some(fixture) = Fixture::start() else {
            return;
        };
        let monitored = MonitoredCalls::start(&fixture.bus);
        let bus = fixture.connect();
        let mut window = window("Example notes");
        let read =
            |window: &DesktopWindow, limit| search(&bus, std::slice::from_ref(window), limit);
        let (snapshot, is_truncated) = read(&window, 200);
        assert!(!is_truncated);
        let edit = snapshot
            .iter()
            .find(|element| element.name == "Note")
            .expect("snapshot must include the editable control");
        assert_eq!(edit.app_name, "Notes");
        assert_eq!(edit.value, "typed text");
        assert_eq!((edit.bounds.x, edit.bounds.y), (102.0, 80.0));
        // A closed menu and the descendants of a password field are absent.
        assert_eq!(names(&snapshot), NAMES);
        for name in ["Password", QT_PASSWORD] {
            let field = snapshot.iter().find(|element| element.name == name);
            let field = field.unwrap();
            assert_eq!((&*field.role, &*field.value), ("password text", ""));
            assert!(field.redacted && field.click_point.is_some());
        }
        assert!(!edit.redacted);
        let center = edit.click_point.expect("the control is visible");
        assert_eq!(center, (122.0, 90.0));
        let (first, is_truncated) = read(&window, 1);
        assert_eq!(first.len(), 1);
        assert!(is_truncated);

        // A search counts only the elements that match, and a hidden value matches nothing.
        let find = |text: &str, role: &str, limit| {
            let query = crate::proto::leapmux::v1::ComputerFindQuery {
                text: text.into(),
                role: role.into(),
                limit,
                ..Default::default()
            };
            let search = ElementSearch::find(&query).unwrap();
            let windows = std::slice::from_ref(&window);
            let found = bus.search(windows, &DISPLAY, &search, &mut || {}).unwrap();
            let names = found.elements.into_iter().map(|(element, _)| element.name);
            (names.collect::<Vec<_>>(), found.is_truncated)
        };
        let all = vec!["Example notes".to_owned(), "Note".to_owned()];
        assert_eq!(find("NOTE", "", 0), (all, false));
        assert_eq!(find("note", "", 1), (vec!["Example notes".into()], true));
        // The elements before the match use nothing of the limit.
        assert_eq!(find("Send", "", 1), (vec!["Send".into()], false));
        assert_eq!(find("typed", "AXText", 0), (vec!["Note".into()], false));
        // Both password fields would give this text.
        assert_eq!(find("typed", "password text", 0), (vec![], false));

        let fill = |window: &DesktopWindow, point| {
            bus.node_at(&[], window, point).is_some_and(|target| {
                bus.set_text(&InputPermit::for_test(), &target, "fixture text")
            })
        };
        assert!(fill(&window, center));
        for password_field in [(123.0, 90.0), (124.0, 90.0)] {
            assert!(fill(&window, password_field));
        }
        let select = |path: [&str; 2]| {
            bus.select_menu_item(
                &InputPermit::for_test(),
                (&[], &window),
                &path.map(str::to_owned),
                &mut || {},
            )
        };
        assert_eq!(select(["File", "Save"]), Ok(()));
        let no_entry = |level, entry: &str| {
            let entries = vec![entry.to_owned()];
            Err(MenuMiss::NoEntry { level, entries })
        };
        assert_eq!(select(["File", "Missing"]), no_entry(1, "Save"));
        assert_eq!(select(["Nope", "New"]), no_entry(0, "File"));
        window.info.pid = 0;
        assert!(!fill(&window, center));
        let text = "fixture text";
        assert_eq!(fixture.events(), [text, text, text, "click"]);

        // A `GetAll` ends a Qt application.
        let calls = monitored.finish(&fixture.bus);
        assert!(calls.iter().any(|(_, member)| member == "Get"), "{calls:?}");
        let read: Vec<_> = calls
            .iter()
            .filter(|(_, member)| member == "GetText")
            .map(|(path, _)| path.as_str())
            .collect();
        assert!(read.contains(&"/editable"), "{read:?}");
        for password_field in ["/gtk_password", "/qt_password", "/hidden"] {
            assert!(!read.contains(&password_field), "{read:?}");
        }
        assert!(
            calls.iter().all(|(_, member)| member != "GetAll"),
            "{calls:?}"
        );
    }

    #[test]
    fn a_search_reads_only_the_window_with_the_focus() {
        let Some(fixture) = Fixture::start() else {
            return;
        };
        let bus = fixture.connect();
        let (notes, mut second) = (window("Example notes"), window("Second window"));
        let read = |windows: &[DesktopWindow]| search(&bus, windows, 10);
        // Nothing has the focus, so the topmost window counts. The 300 labels of the other one
        // are no missing elements.
        let (elements, is_truncated) = read(&[notes.clone(), second.clone()]);
        assert_eq!(names(&elements), NAMES);
        assert!(!is_truncated);
        second.info.focused = true;
        let (elements, is_truncated) = read(&[notes, second.clone()]);
        assert_eq!(elements.len(), 10);
        assert!(elements[0].name == "Second window" && is_truncated);
        second.visible = false;
        assert_eq!(read(&[second]), (Vec::new(), false));
    }

    #[test]
    fn a_menu_is_found_in_a_window_with_many_elements_and_in_a_qt_window() {
        let Some(fixture) = Fixture::start() else {
            return;
        };
        let bus = fixture.connect();
        let path = ["File".to_owned(), "Save".to_owned()];
        for title in ["Second window", "Qt window"] {
            let permit = InputPermit::for_test();
            let place = (&[][..], &window(title));
            let selected = bus.select_menu_item(&permit, place, &path, &mut || {});
            assert_eq!(selected, Ok(()), "{title}");
            assert_eq!(fixture.events(), ["click"]);
        }
    }

    /// An application can need some seconds for the answers of a search.
    #[test]
    fn nothing_changes_in_an_application_after_the_stop_shortcut() {
        let Some(fixture) = Fixture::start() else {
            return;
        };
        let bus = fixture.connect();
        let path = ["File".to_owned(), "Save".to_owned()];
        let notes = window("Example notes");
        let stop = StopSignal::new();
        let select = |permit: &InputPermit, poll: &mut dyn FnMut()| {
            bus.select_menu_item(permit, (&[], &notes), &path, poll)
        };

        // During the search, which ends at once.
        let permit = InputPermit::until_stop(stop.permit());
        let mut polls = 0;
        let mut press_at_third_poll = || {
            polls += 1;
            if polls == 3 {
                stop.press();
            }
        };
        assert_eq!(
            select(&permit, &mut press_at_third_poll),
            Err(MenuMiss::NoAnswer)
        );
        assert_eq!(polls, 3);

        // After the search, while the application tells the actions of the item.
        let permit = InputPermit::until_stop(stop.permit());
        *fixture.stop_at_question.lock().unwrap() = Some(stop);
        assert_eq!(select(&permit, &mut || {}), Err(MenuMiss::NotRun));
        assert!(permit.is_ended());

        let field = bus.node_at(&[], &notes, (122.0, 90.0)).unwrap();
        assert!(!bus.set_text(&permit, &field, "text"));
        assert_eq!(fixture.events(), [] as [&str; 0]);
    }

    #[test]
    fn a_press_uses_the_main_action_of_each_toolkit() {
        let Some(fixture) = Fixture::start() else {
            return;
        };
        let bus = fixture.connect();
        let window = window("Example notes");
        let press = |x| {
            bus.node_at(&[], &window, (x, 90.0))
                .and_then(|target| target.activate(&bus.connection, &InputPermit::for_test()))
                .unwrap_or(false)
        };
        assert!(press(125.0) && press(126.0));
        assert!(!press(127.0), "a focus or a context menu is no press");
        assert!(
            press(129.0) && press(130.0),
            "a link and a check box of Firefox"
        );
        assert_eq!(fixture.events(), ["Press", "Toggle", "jump", "uncheck"]);
    }

    /// The result of a search for the element of a ref at the time of a click, as a text.
    fn located(
        fixture: &Fixture,
        windows: &[DesktopWindow],
        control: (Element, AccessibleNode),
    ) -> String {
        match locate(fixture.connect(), (windows, &DISPLAY), control, Use::Click) {
            Lookup::Found { element, point } => {
                format!("{} at {point:?}", element.element.name())
            }
            Lookup::Gone => "gone".into(),
            Lookup::Renamed(name) => format!("renamed to {name}"),
            Lookup::Hidden => "hidden".into(),
            Lookup::Covered(window) => format!("covered by {:?}", window.title),
            Lookup::BelowList => "below a list".into(),
        }
    }

    #[test]
    fn a_ref_finds_its_element_again_below_a_layer_of_the_same_window() {
        let Some(fixture) = Fixture::start() else {
            return;
        };
        let bus = fixture.connect();
        let windows = [window("Example notes")];
        let controls = controls(&bus, &windows[0]);
        let control = |name: &str| {
            let mut controls = controls.iter();
            controls
                .find(|(element, _)| element.name == name)
                .unwrap()
                .clone()
        };
        let result = |control| located(&fixture, &windows, control);
        // All fields have the same place, and "Note" is on top of them.
        let center = (122.0, 90.0);
        let (on_top, _) = bus.element_at(&windows, &DISPLAY, center).unwrap();
        assert_eq!(on_top.name, "Note");
        for name in ["Note", "Send", "Password", QT_PASSWORD] {
            assert_eq!(result(control(name)), format!("{name} at {center:?}"));
        }

        // The element moved after the snapshot, and its text changed.
        let (note, address) = control("Note");
        let moved = Element {
            click_point: Some((500.0, 500.0)),
            bounds: ComputerRect::default(),
            value: "older text".into(),
            ..note
        };
        assert_eq!(result((moved.clone(), address)), "Note at (122.0, 90.0)");
        // The application replaced the element with an equal one.
        let old_path = OwnedObjectPath::try_from("/old/1").unwrap();
        let old_node = AccessibleNode(bus_name(&controls), old_path);
        let replaced = (moved.clone(), old_node.clone());
        assert_eq!(result(replaced), "Note at (122.0, 90.0)");

        // Another element is no replacement.
        let gone = Element {
            name: "Subject".into(),
            ..moved.clone()
        };
        assert_eq!(result((gone, old_node.clone())), "gone");
        let other_role = Element {
            role: "push button".into(),
            ..moved
        };
        assert_eq!(result((other_role, old_node)), "gone");
        let with_old_name = |name: &str| {
            let (element, address) = control(name);
            let name = "Older name".into();
            (Element { name, ..element }, address)
        };
        assert_eq!(result(with_old_name("Send")), "renamed to Send");
        // A field is the same one with each name.
        assert_eq!(result(with_old_name("Note")), "Note at (122.0, 90.0)");
        // Only another application has a visible window.
        let mut mail = window("Example notes");
        mail.info.pid = 1;
        assert_eq!(located(&fixture, &[mail], control("Note")), "hidden");
    }

    fn bus_name(controls: &[(Element, AccessibleNode)]) -> String {
        controls[0].1.application().into()
    }

    #[test]
    fn only_another_window_prevents_an_action_on_an_element() {
        let Some(fixture) = Fixture::start() else {
            return;
        };
        let bus = fixture.connect();
        let with_id = |window_id: &str, window: DesktopWindow| {
            let info = ComputerWindow {
                window_id: window_id.into(),
                ..window.info
            };
            DesktopWindow { info, ..window }
        };
        let notes = with_id("1", window("Example notes"));
        let mut controls = controls(&bus, &notes);
        controls.retain(|(element, _)| element.name == "Note");
        let note = controls.remove(0);
        let mut other = with_id("2", window("Terminal"));
        other.info.pid = 1;
        let second = with_id("3", window("Second window"));
        // A list or a menu of X11 is a window without an entry on the task bar.
        let list = DesktopWindow {
            is_application: false,
            ..with_id("4", window(""))
        };
        let on_top = |top: &DesktopWindow| [top.clone(), notes.clone()];
        let result = |top: &DesktopWindow| located(&fixture, &on_top(top), note.clone());
        assert_eq!(result(&other), "covered by \"Terminal\"");
        assert_eq!(result(&second), "covered by \"Second window\"");
        assert_eq!(result(&list), "below a list");
        // The focus reaches a field below a list, and it closes the list.
        let fill = |top: &DesktopWindow| {
            let place = (&on_top(top)[..], &DISPLAY);
            locate(fixture.connect(), place, note.clone(), Use::Fill)
        };
        let Lookup::Found { element, .. } = fill(&list) else {
            panic!("a list prevents the new text of a field");
        };
        assert!(element.is_below_list);
        assert!(matches!(fill(&other), Lookup::Covered(_)));

        // A window at another place covers nothing.
        other.info.bounds = Some(ComputerRect {
            x: 600.0,
            ..CONTENT
        });
        assert_eq!(result(&other), "Note at (122.0, 90.0)");
    }

    #[test]
    fn the_picker_asks_only_for_the_element_at_the_point() {
        let Some(fixture) = Fixture::start() else {
            return;
        };
        let monitored = MonitoredCalls::start(&fixture.bus);
        let bus = fixture.connect();
        let editor = window("Example notes");
        let at = |windows: &[DesktopWindow], x| {
            let found = bus.element_at(windows, &DISPLAY, (x, 90.0));
            found.map(|(element, _)| element)
        };
        let element = at(std::slice::from_ref(&editor), 122.0).unwrap();
        assert_eq!(
            (element.name.as_str(), element.role.as_str()),
            ("Note", "text")
        );
        assert_eq!(element.bounds.x, 102.0);
        for (x, name) in [(123.0, "Password"), (124.0, QT_PASSWORD)] {
            let field = at(std::slice::from_ref(&editor), x).unwrap();
            assert_eq!((&*field.name, &*field.value), (name, ""));
            assert!(field.redacted);
        }
        assert_eq!(
            at(std::slice::from_ref(&editor), 5.0),
            None,
            "no window is there"
        );
        // A menu above the window receives the pointer.
        let menu = DesktopWindow {
            is_application: false,
            ..window("")
        };
        assert_eq!(at(&[menu, editor], 122.0), None);

        let calls = monitored.finish(&fixture.bus);
        let lists: Vec<_> = calls
            .iter()
            .filter(|(_, member)| member == "GetChildren")
            .map(|(path, _)| path.as_str())
            // The list of the window itself shows whether Chromium hides its elements.
            .filter(|path| !["/org/a11y/atspi/accessible/root", "/app", "/window"].contains(path))
            .collect();
        assert_eq!(lists, [] as [&str; 0]);
    }

    /// One window with a password entry of GTK 4, and a program beside it.
    struct Gtk4 {
        path: &'static str,
        title: &'static str,
        children: Vec<(String, OwnedObjectPath)>,
    }

    #[zbus::interface(name = "org.a11y.atspi.Accessible")]
    impl Gtk4 {
        #[zbus(property)]
        fn name(&self) -> &str {
            self.title
        }

        fn get_role_name(&self) -> &str {
            match self.path {
                "/window" => "window",
                "/password" => "text box",
                _ => "application",
            }
        }

        fn get_role(&self) -> u32 {
            if self.path == "/password" {
                40
            } else {
                23
            }
        }

        #[expect(clippy::unused_self, reason = "zbus requires an instance receiver")]
        fn get_state(&self) -> Vec<u32> {
            vec![1 << 25, 0]
        }

        fn get_children(&self) -> Vec<(String, OwnedObjectPath)> {
            self.children.clone()
        }
    }

    struct PasswordArea((i32, i32, i32, i32));

    #[expect(clippy::unused_self, reason = "zbus requires an instance receiver")]
    #[zbus::interface(name = "org.a11y.atspi.Component")]
    impl PasswordArea {
        fn get_extents(&self, coordinates: u32) -> (i32, i32, i32, i32) {
            assert_eq!(coordinates, 1);
            self.0
        }

        fn get_accessible_at_point(
            &self,
            x: i32,
            y: i32,
            coordinates: u32,
        ) -> (&'static str, OwnedObjectPath) {
            assert_eq!((x, y, coordinates), (10, 35, 1));
            (SERVICE, OwnedObjectPath::try_from("/password").unwrap())
        }
    }

    #[test]
    fn a_password_entry_of_gtk_4_is_known_by_the_number_of_its_role() {
        let Some(bus) = TestBus::start() else { return };
        let object = |path: &'static str, child: Option<&str>| Gtk4 {
            path,
            title: "Sign in",
            children: child
                .map(|child| (SERVICE.into(), OwnedObjectPath::try_from(child).unwrap()))
                .into_iter()
                .collect(),
        };
        let root = "/org/a11y/atspi/accessible/root";
        let mut builder = bus.builder().name(SERVICE).unwrap();
        builder = builder.name("org.a11y.Bus").unwrap();
        builder = builder
            .serve_at("/org/a11y/bus", BusAddress(bus.address.clone()))
            .unwrap();
        for (path, child) in [
            (root, Some("/app")),
            ("/app", Some("/window")),
            ("/window", Some("/password")),
            ("/password", None),
        ] {
            builder = builder.serve_at(path, object(path, child)).unwrap();
        }
        for (path, area) in [
            ("/window", (0, 0, 800, 600)),
            ("/password", (2, 30, 40, 20)),
        ] {
            builder = builder.serve_at(path, PasswordArea(area)).unwrap();
        }
        let events = Events::default();
        let _service = builder
            .serve_at("/password", Editable(events.clone()))
            .unwrap()
            .build()
            .unwrap();
        let reader =
            AccessibilityBus::connect(Some(&bus.address), OpenedWindows::default()).unwrap();
        let sign_in = window("Sign in");
        let (elements, _) = search(&reader, std::slice::from_ref(&sign_in), 100);
        let roles: Vec<_> = elements.iter().map(|element| &element.role).collect();
        assert_eq!(roles, ["window", "password text"]);
        let field = reader.node_at(&[], &sign_in, (110.0, 85.0)).unwrap();
        assert!(reader.set_text(&InputPermit::for_test(), &field, "text"));
        assert_eq!(*events.lock().unwrap(), ["text"]);
    }

    #[test]
    fn a_program_that_does_not_answer_does_not_hide_the_others() {
        /// The registry with a silent program before the fixture.
        struct Registry(String);

        #[zbus::interface(name = "org.a11y.atspi.Accessible")]
        impl Registry {
            fn get_children(&self) -> Vec<(String, OwnedObjectPath)> {
                [self.0.as_str(), SERVICE]
                    .map(|name| (name.into(), OwnedObjectPath::try_from("/app").unwrap()))
                    .into()
            }
        }

        let Some(fixture) = Fixture::start() else {
            return;
        };
        // Nobody reads the messages of this connection.
        let silent = std::os::unix::net::UnixStream::connect(
            fixture.bus.address.strip_prefix("unix:path=").unwrap(),
        )
        .unwrap();
        let name = connect_without_an_answer(&silent);
        let root = "/org/a11y/atspi/accessible/root";
        let server = fixture.service.object_server();
        server.remove::<Object, _>(root).unwrap();
        server.at(root, Registry(name)).unwrap();
        let bus = fixture.connect();
        let started = Instant::now();
        let (elements, _) = search(&bus, &[window("Example notes")], 200);
        assert_eq!(names(&elements), NAMES);
        assert!(started.elapsed() < SEARCH_LIMIT);
    }

    #[test]
    fn read_only_editable_element_does_not_take_text() {
        /// A text field whose toolkit exposes both EDITABLE and READ_ONLY, as Chromium and
        /// Firefox do for `<input readonly>`.
        struct ReadOnlyField;

        #[expect(clippy::unused_self, reason = "zbus requires an instance receiver")]
        #[zbus::interface(name = "org.a11y.atspi.Accessible")]
        impl ReadOnlyField {
            #[zbus(property)]
            fn name(&self) -> &'static str {
                "Note"
            }

            #[zbus(property)]
            fn parent(&self) -> (&'static str, OwnedObjectPath) {
                (SERVICE, OwnedObjectPath::try_from("/window").unwrap())
            }

            fn get_role_name(&self) -> &'static str {
                "text"
            }

            fn get_role(&self) -> u32 {
                role::TEXT
            }

            fn get_state(&self) -> Vec<u32> {
                vec![
                    1_u32 << States::SHOWING | 1_u32 << States::EDITABLE,
                    1_u32 << (States::READ_ONLY - 32),
                ]
            }

            fn get_children(&self) -> Vec<(&'static str, OwnedObjectPath)> {
                Vec::new()
            }
        }

        let Some(fixture) = Fixture::start() else {
            return;
        };
        let bus = fixture.connect();
        let notes = window("Example notes");
        let note = controls(&bus, &notes)
            .into_iter()
            .find(|(element, _)| element.name == "Note")
            .unwrap();
        let locate_note = || {
            let place = (std::slice::from_ref(&notes), &DISPLAY);
            match locate(fixture.connect(), place, note.clone(), Use::Fill) {
                Lookup::Found { element, .. } => element.element,
                _ => panic!("expected the field to stay visible"),
            }
        };
        assert!(locate_note().takes_text());

        let server = fixture.service.object_server();
        server.remove::<Object, _>("/editable").unwrap();
        server.at("/editable", ReadOnlyField).unwrap();
        assert!(!locate_note().takes_text());
    }

    /// Completes the handshake of a D-Bus connection by hand, and returns its name.
    fn connect_without_an_answer(mut stream: &std::os::unix::net::UnixStream) -> String {
        use std::io::{BufRead, BufReader, Write};
        // SAFETY: The call has no precondition.
        let user = unsafe { libc::getuid() }.to_string();
        let user: String = user.bytes().map(|byte| format!("{byte:02x}")).collect();
        stream
            .write_all(format!("\0AUTH EXTERNAL {user}\r\n").as_bytes())
            .unwrap();
        let mut reader = BufReader::new(stream);
        let mut line = String::new();
        reader.read_line(&mut line).unwrap();
        assert!(line.starts_with("OK"), "{line}");
        stream.write_all(b"BEGIN\r\n").unwrap();
        let hello = zbus::message::Message::method_call("/org/freedesktop/DBus", "Hello")
            .unwrap()
            .destination("org.freedesktop.DBus")
            .unwrap()
            .interface("org.freedesktop.DBus")
            .unwrap()
            .build(&())
            .unwrap();
        stream.write_all(hello.data()).unwrap();
        // The reply holds the name, such as `:1.7`.
        let mut bytes = Vec::new();
        loop {
            let read = reader.fill_buf().unwrap().to_vec();
            reader.consume(read.len());
            bytes.extend(read);
            let start = bytes.windows(3).position(|window| window == b":1.");
            if let Some(start) = start {
                let end = bytes[start..].iter().position(|byte| *byte == 0);
                if let Some(end) = end {
                    return String::from_utf8(bytes[start..start + end].to_vec()).unwrap();
                }
            }
        }
    }
}
