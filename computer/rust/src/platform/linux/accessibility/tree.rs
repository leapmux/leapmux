//! The search through the elements of one window.
//!
//! Each fact about an element is one call to the application, and a large page has thousands of
//! elements. So the search reads one level of the tree after the other, with several calls at the
//! same time, and it asks for the area of an element only when the reply shows the element.

use std::collections::HashSet;
use std::sync::atomic::{AtomicUsize, Ordering::Relaxed};
use std::sync::{OnceLock, PoisonError};
use std::time::{Duration, Instant};

use super::actions::{AccessibleNode, Facts, Presence, WindowNode};
use super::connection::BusConnection;
use super::placement::{Placement, Region};
use super::{role, AccessibilityBus, Found};
use crate::inspect::{unanswered, ElementSearch};
use crate::platform::linux::desktop_window::{front_window, DesktopWindow};
use crate::proto::leapmux::v1::ComputerRect;
use crate::shots::{click_point, Element};

/// Time limit for the walk through the tree of a window. The backend serves no other request in this
/// time.
pub(super) const TREE_LIMIT: Duration = Duration::from_secs(2);

/// Time limit of a complete search. A walk that reached its limit leaves the time to read the
/// elements that it found.
const SEARCH_LIMIT: Duration = Duration::from_secs(3);

/// How long the first search in a Chromium window waits for the elements of its page. A page with
/// 24,000 elements needs 0.8 s without another load.
const OPEN_LIMIT: Duration = Duration::from_secs(2);

/// The number of calls at the same time. An application answers one call after the other, so more
/// calls only remove the wait for the D-Bus daemon between two answers.
const PARALLEL_CALLS: usize = 4;

/// The roles that only group or place other elements, or show a text. Such an element tells nothing
/// when it has no name, no text and no action.
pub(super) const BOXES: [u32; 31] = [
    20, // filler
    24, // glass pane
    role::INTERNAL_FRAME,
    role::LABEL,
    30, // layered pane
    31, // list
    32, // list item
    38, // page tab list
    role::PANEL,
    46, // root pane
    49, // scroll pane
    50, // separator
    53, // split pane
    54, // status bar
    55, // table
    56, // table cell
    63, // tool bar
    67, // unknown
    68, // viewport
    71, // header
    72, // footer
    role::PARAGRAPH,
    85,  // section
    86,  // redundant object
    87,  // form
    90,  // table row
    99,  // grouping
    105, // block quote
    109, // article
    110, // landmark
    role::STATIC,
];

/// An element of the tree with the facts that decide whether the reply shows it.
struct Entry {
    node: AccessibleNode,
    role: u32,
    name: String,
    region: Region,
    /// The positions of the visible children in `Tree::entries`.
    children: Vec<usize>,
}

/// The visible elements of a window. The first one is the window itself.
pub(super) struct Tree {
    entries: Vec<Entry>,
    is_complete: bool,
    /// The elements that ended before this tree had them. The tree also misses the ones that came in
    /// their place.
    ended: Vec<AccessibleNode>,
}

/// Calls `read` for each item with several calls at the same time. The result has the order of the
/// items, and `None` for each one that `deadline` prevented. This thread calls `poll` after each of its
/// calls.
fn in_parallel<T: Sync, R: Send + Sync>(
    items: &[T],
    deadline: Instant,
    poll: &mut dyn FnMut(),
    read: impl Fn(&T) -> R + Sync,
) -> Vec<Option<R>> {
    let results: Vec<OnceLock<R>> = items.iter().map(|_| OnceLock::new()).collect();
    let next = AtomicUsize::new(0);
    let work = |poll: &mut dyn FnMut()| loop {
        let index = next.fetch_add(1, Relaxed);
        let Some((item, result)) = items.get(index).zip(results.get(index)) else {
            return;
        };
        if Instant::now() >= deadline {
            return;
        }
        // Nobody else has this index.
        let _ = result.set(read(item));
        poll();
    };
    std::thread::scope(|scope| {
        for _ in 1..PARALLEL_CALLS.min(items.len()) {
            scope.spawn(|| work(&mut || {}));
        }
        work(poll);
    });
    results.into_iter().map(OnceLock::into_inner).collect()
}

/// Reports whether a text shows nothing but a space or the mark of a list.
fn is_blank(text: &str) -> bool {
    text.chars()
        .all(|c| c.is_whitespace() || matches!(c, '•' | '◦' | '▪' | '▫' | '‣' | '⁃' | '·'))
}

impl Tree {
    /// Reads the visible elements below `window`.
    pub(super) fn read(
        connection: &BusConnection,
        window: &AccessibleNode,
        deadline: Instant,
        poll: &mut dyn FnMut(),
    ) -> Self {
        Self::read_tree(connection, window, deadline, poll, false)
    }

    fn read_tree(
        connection: &BusConnection,
        window: &AccessibleNode,
        deadline: Instant,
        poll: &mut dyn FnMut(),
        offscreen: bool,
    ) -> Self {
        let mut tree = Self {
            entries: Vec::new(),
            is_complete: true,
            ended: Vec::new(),
        };
        let application = window.application();
        // Each node with the position of its parent.
        let mut level = vec![(None, window.clone())];
        while !level.is_empty() {
            // The window list already states that the window itself is visible.
            let presence = in_parallel(&level, deadline, poll, |(parent, node)| {
                if parent.is_none() {
                    Presence::Visible
                } else {
                    node.presence(connection)
                }
            });
            tree.is_complete &= presence.iter().all(Option::is_some);
            let mut shown = Vec::new();
            for (item, presence) in level.into_iter().zip(presence) {
                match presence {
                    Some(Presence::Visible) => shown.push(item),
                    Some(Presence::Ended) => tree.ended.push(item.1),
                    Some(Presence::Hidden) if offscreen && item.1.can_scroll(connection) => {
                        shown.push(item);
                    }
                    Some(Presence::Hidden) | None => {}
                }
            }
            let facts = in_parallel(&shown, deadline, poll, |(_, node)| {
                let role = node.role(connection)?;
                // An element that ended has no role, and some toolkits also give none to a live one.
                if role == 0 && node.presence(connection) == Presence::Ended {
                    return None;
                }
                let name = node.name(connection).unwrap_or_default();
                let children = node.content_children(connection, role);
                Some((role, name, children))
            });
            tree.is_complete &= facts.iter().all(Option::is_some);
            level = Vec::new();
            for ((parent, node), facts) in shown.into_iter().zip(facts) {
                let Some(facts) = facts else {
                    continue;
                };
                let Some((role, name, children)) = facts else {
                    tree.ended.push(node);
                    continue;
                };
                let position = tree.entries.len();
                let mut region = Region::default();
                if let Some(parent) = parent {
                    let is_window = parent == 0;
                    let parent: &mut Entry = &mut tree.entries[parent];
                    parent.children.push(position);
                    region = parent.region.inside(
                        connection,
                        (&parent.node, parent.role, is_window),
                        (&node, role),
                    );
                }
                level.extend(
                    children
                        .into_iter()
                        .filter(|child| child.application() == application && !child.is_null())
                        .map(|child| (Some(position), child)),
                );
                tree.entries.push(Entry {
                    node,
                    role,
                    name,
                    region,
                    children: Vec::new(),
                });
            }
        }
        tree
    }

    /// Reports whether a web page has no element. Chromium shows such a page until it has built
    /// the tree, and then the complete tree at once. Firefox first shows only the frame around the
    /// page. A page often holds other pages that stay empty, such as the one of an advertisement.
    fn has_empty_page(&self) -> bool {
        self.entries.iter().any(|entry| {
            let is_page = match &entry.region.page {
                Some(page) => *page == entry.node,
                None => entry.role == role::INTERNAL_FRAME,
            };
            is_page && entry.children.is_empty()
        })
    }

    /// The elements with a name.
    pub(super) fn elements_with_name(
        self,
        name: &str,
    ) -> impl Iterator<Item = (AccessibleNode, Region)> + '_ {
        let entries = self.entries.into_iter();
        entries
            .filter(move |entry| entry.name == name)
            .map(|entry| (entry.node, entry.region))
    }

    /// The positions of the elements in the order of the document, without each text that only
    /// repeats the name of its parent, such as the text inside a link.
    fn in_document_order(&self) -> Vec<usize> {
        let mut order = Vec::with_capacity(self.entries.len());
        let mut stack: Vec<usize> = (!self.entries.is_empty())
            .then_some(0)
            .into_iter()
            .collect();
        while let Some(position) = stack.pop() {
            order.push(position);
            let entry = &self.entries[position];
            let hides_texts = self.is_named_by_its_texts(entry);
            stack.extend(
                entry
                    .children
                    .iter()
                    .rev()
                    .filter(|child| !(hides_texts && self.entries[**child].role == role::STATIC)),
            );
        }
        order
    }

    /// Reports whether the texts directly inside an element together are its name.
    fn is_named_by_its_texts(&self, entry: &Entry) -> bool {
        let letters = |text: &str| -> String { text.split_whitespace().collect() };
        let texts: String = entry
            .children
            .iter()
            .map(|child| &self.entries[*child])
            .filter(|child| child.role == role::STATIC)
            .map(|child| letters(&child.name))
            .collect();
        !texts.is_empty() && texts == letters(&entry.name)
    }

    /// Reports whether the element has its text in separate elements, as in Chromium. The text of
    /// the element itself then only repeats them.
    fn has_text_elements(&self, entry: &Entry) -> bool {
        entry
            .children
            .iter()
            .any(|child| self.entries[*child].role == role::STATIC)
    }
}

/// What a search finds out about one element.
enum Seen {
    /// The element only groups other elements.
    Box,
    /// The element is not the one that the search looks for, or it is outside the window.
    Other,
    /// The element ended since the tree had it.
    Ended,
    Match(Box<Element>),
}

impl Tree {
    /// Finds out about the element at a position of the tree.
    fn see(
        &self,
        connection: &BusConnection,
        position: usize,
        place: (&DesktopWindow, &Placement),
        display: &ComputerRect,
        search: &ElementSearch,
    ) -> Seen {
        let seen = self.see_present(connection, position, place, display, search);
        // An element that ended has no text and no area, so it looks like one of these.
        if matches!(seen, Seen::Box | Seen::Other)
            && self.entries[position].node.presence(connection) == Presence::Ended
        {
            return Seen::Ended;
        }
        seen
    }

    /// As `see`, for an element that did not end.
    fn see_present(
        &self,
        connection: &BusConnection,
        position: usize,
        (window, placement): (&DesktopWindow, &Placement),
        display: &ComputerRect,
        search: &ElementSearch,
    ) -> Seen {
        let Entry {
            node,
            role,
            name,
            region,
            ..
        } = &self.entries[position];
        let value = if self.has_text_elements(&self.entries[position]) {
            None
        } else {
            node.value(connection, *role, name)
        };
        let is_box = position != 0
            && BOXES.contains(role)
            && is_blank(name)
            && is_blank(value.as_deref().unwrap_or_default())
            && !node.has_main_action(connection);
        if is_box {
            return Seen::Box;
        }
        let facts = Facts {
            role: *role,
            name: name.clone(),
            value,
        };
        node.element(connection, facts, window)
            .filter(|element| search.accepts_element(element))
            .and_then(|mut element| {
                if search.offscreen {
                    element.bounds = placement.unclipped(connection, node, region)?;
                    element.click_point =
                        click_point(&element.bounds, &placement.clips(display, region));
                    Some(element)
                } else {
                    node.place(connection, element, (placement, region), display)
                }
            })
            .map_or(Seen::Other, |mut element| {
                if search.offscreen && !node.is_showing(connection) {
                    element.click_point = None;
                }
                if search.context {
                    element.parent = node
                        .parent(connection)
                        .and_then(|p| p.name(connection))
                        .unwrap_or_default();
                }
                Seen::Match(Box::new(element))
            })
    }
}

impl AccessibilityBus {
    /// Searches the elements of the window that has the focus, or of the topmost one on the
    /// display when none there has it.
    ///
    /// The other windows are not in the result. Another window can cover their elements, so a
    /// click on such an element would reach something else. macOS and Windows also read only one
    /// window.
    ///
    /// Calls `poll` between two questions to the application.
    ///
    /// A page can replace elements during the search, which then misses the new ones. So the search
    /// reads the window again. A page that changes all the time gives an incomplete result.
    ///
    /// # Errors
    /// Returns an error when the registry does not answer.
    pub(in crate::platform::linux) fn search(
        &self,
        windows: &[DesktopWindow],
        display: &ComputerRect,
        search: &ElementSearch,
        poll: &mut dyn FnMut(),
    ) -> Result<Found, String> {
        /// Most changes are over after a moment, and the caller waits.
        const MAX_READS: usize = 3;
        let is_on_display = |window: &DesktopWindow| {
            let bounds = window.info.bounds.as_ref();
            bounds.is_some_and(|bounds| click_point(bounds, &[display]).is_some())
        };
        let Some((window, content)) = front_window(windows, is_on_display)
            .and_then(|window| Some((window, window.content.as_ref()?)))
        else {
            // Nothing is missing, but a reply without a reason looks like an application without elements.
            return Ok(Found {
                notice: Some(
                    "No application window is on the display. An application that just started can \
                     need some seconds for its first one"
                        .into(),
                ),
                ..Found::default()
            });
        };
        let started = Instant::now();
        let mut reads = 0;
        // An application can keep elements that ended in its tree. They are no change.
        let mut known = HashSet::new();
        loop {
            let place = (window, content, display);
            let (mut found, ended) = self.read_window(place, search, poll)?;
            reads += 1;
            let known_count = known.len();
            known.extend(ended);
            if known.len() == known_count {
                return Ok(found);
            }
            if reads == MAX_READS || started.elapsed() > TREE_LIMIT {
                found.is_truncated = true;
                found.notice.get_or_insert_with(|| {
                    format!(
                        "{} replaced elements during the search, so elements are missing here. Try                          again, or use `leapmux computer screenshot`",
                        window.info.app_name
                    )
                });
                return Ok(found);
            }
        }
    }

    /// Searches the elements of a window once. Returns also the elements that ended meanwhile.
    fn read_window(
        &self,
        (window, content, display): (&DesktopWindow, &ComputerRect, &ComputerRect),
        search: &ElementSearch,
        poll: &mut dyn FnMut(),
    ) -> Result<(Found, Vec<AccessibleNode>), String> {
        let name = &window.info.app_name;
        let missing = |notice| {
            let found = Found {
                is_truncated: true,
                notice: Some(notice),
                ..Found::default()
            };
            (found, Vec::new())
        };
        let root = match self.window_node(&window.info, true)? {
            WindowNode::Found(root) => root,
            WindowNode::Absent => return Ok(missing(no_elements(name))),
            WindowNode::Unreadable => {
                return Ok(missing(format!(
                    "The elements of {name} cannot be read at the moment. Try again, or use \
                     `leapmux computer screenshot`"
                )))
            }
        };
        let unknown_places = || {
            format!(
                "LeapMux cannot tell where the elements of {name} are, because the scale factor of \
                 the window is not clear. Use `leapmux computer screenshot`, and click a point"
            )
        };
        self.open_window(&root, poll);
        let Some(placement) = Placement::of(&self.connection, &root, content) else {
            return Ok(missing(unknown_places()));
        };
        let started = Instant::now();
        let mut tree = Tree::read_tree(
            &self.connection,
            &root,
            started + TREE_LIMIT,
            poll,
            search.offscreen,
        );
        let mut ended = std::mem::take(&mut tree.ended);
        let notice = tree.has_empty_page().then(|| {
            format!(
                "The page in {name} shows no elements at the moment. Take another snapshot after \
                 it is loaded"
            )
        });
        let mut found = Found {
            is_truncated: !tree.is_complete || notice.is_some(),
            notice,
            ..Found::default()
        };
        let order = tree.in_document_order();
        let seen = in_parallel(&order, started + SEARCH_LIMIT, poll, |position| {
            let place = (window, &placement);
            tree.see(&self.connection, *position, place, display, search)
        });
        found.is_truncated |= seen.iter().any(Option::is_none);
        let mut shown = 0;
        for (seen, position) in seen.into_iter().zip(&order) {
            shown += usize::from(!matches!(seen, Some(Seen::Box) | None));
            let node = &tree.entries[*position].node;
            match seen {
                Some(Seen::Match(element)) => found.elements.push((*element, node.clone())),
                Some(Seen::Ended) => ended.push(node.clone()),
                Some(Seen::Box | Seen::Other) | None => {}
            }
        }
        if self.connection.has_silence() {
            found.is_truncated = true;
            found.notice = Some(unanswered(name));
            // Without an answer, nobody knows whether an element ended.
            ended.clear();
        }
        if placement.has_unknown_page() {
            found.is_truncated = true;
            found.notice = Some(unknown_places());
        }
        if found.elements.len() > search.max_elements {
            found.elements.truncate(search.max_elements);
            found.is_truncated = true;
        }
        // The window itself is always there.
        if shown < 2 && !found.is_truncated {
            found.is_truncated = true;
            found.notice = Some(no_elements(name));
        }
        Ok((found, ended))
    }

    /// Opens the elements of a window that hides them, before a part that reads them.
    ///
    /// An application can be too busy for an answer while it opens them, and another one can hang
    /// while LeapMux looks for the window. Neither hides an element from the part that follows.
    pub(super) fn open_window(&self, window: &AccessibleNode, poll: &mut dyn FnMut()) {
        self.open_chromium_window(window, poll);
        self.connection.forget_silence();
    }

    /// Opens the elements of a Chromium window that hides them, and waits for them.
    ///
    /// Chromium saves the work for its tree until an assistive technology runs. It takes a call of
    /// `GetAttributes` or `GetRelationSet` as the sign for one, because "most AT does not call
    /// AtkGetAttributes, but Orca does": see `atk_object::GetAttributes` in
    /// `ui/accessibility/platform/ax_platform_node_auralinux.cc`, which calls
    /// `AXPlatform::OnExtendedPropertiesUsedInWebContent`. It reads no setting of the desktop for
    /// it, such as `ScreenReaderEnabled`. The tree then stays open until the application ends.
    ///
    /// The call does not start the screen reader mode of Visual Studio Code. Electron reports a
    /// screen reader to its applications only for the complete mode of Chromium. Since Chromium
    /// 138, that mode also needs a call for the position of a character or of a line of text, such
    /// as `GetCharacterExtents`. So nothing here may make such a call: Visual Studio Code also
    /// writes its screen reader mode into the settings of the user.
    fn open_chromium_window(&self, window: &AccessibleNode, poll: &mut dyn FnMut()) {
        let connection = &self.connection;
        // The window of a closed tree has a child without an object.
        let is_closed = window
            .children(connection)
            .is_some_and(|children| children.iter().any(AccessibleNode::is_null));
        let toolkit = || window.parent(connection)?.toolkit(connection);
        if !is_closed || toolkit().as_deref() != Some("Chromium") {
            return;
        }
        // A window that stays closed must not add the wait to each later search.
        let is_new = self
            .opened
            .lock()
            .unwrap_or_else(PoisonError::into_inner)
            .insert(window.clone());
        if !is_new || !window.read_attributes(connection) {
            return;
        }
        let deadline = Instant::now() + OPEN_LIMIT;
        // Without the page, the tree has only the controls of the window, so this loop is cheap.
        while Instant::now() < deadline {
            connection.forget_silence();
            let tree = Tree::read(connection, window, deadline, poll);
            // Chromium can be too busy for an answer while it builds the tree.
            if !tree.has_empty_page() && !connection.has_silence() {
                break;
            }
            std::thread::sleep(Duration::from_millis(20));
            poll();
        }
    }
}

fn no_elements(app_name: &str) -> String {
    format!(
        "{app_name} shows no elements. It can show them after a new start with `leapmux computer \
         app open`. Run `leapmux guide computer` to see how"
    )
}

#[cfg(test)]
mod tests {
    use std::sync::atomic::{AtomicBool, AtomicU32};
    use std::sync::{Arc, Mutex};

    use zbus::blocking::Connection;
    use zbus::zvariant::OwnedObjectPath;

    use super::*;
    use crate::platform::action::{Lookup, Use};
    use crate::platform::linux::accessibility::AtspiElement;
    use crate::platform::linux::accessibility::OpenedWindows;
    use crate::platform::linux::action_desktop::samples::locate;
    use crate::platform::linux::test_bus::TestBus;
    use crate::platform::menu::MenuMiss;
    use crate::platform::target::ActionTarget;
    use crate::proto::leapmux::v1::{ComputerFindQuery, ComputerWindow};
    use crate::session::InputPermit;

    const SERVICE: &str = "org.a11y.atspi.Registry";
    const ROOT: &str = "/org/a11y/atspi/accessible/root";
    const NULL: &str = "/org/a11y/atspi/null";

    const FRAME: u32 = role::FRAME;
    const BUTTON: u32 = 43;
    const SECTION: u32 = role::SECTION;
    const LINK: u32 = 88;

    /// A program with the tree of Chromium.
    #[derive(Default)]
    struct Chromium {
        is_closed: AtomicBool,
        /// The program ignores the call that opens the tree.
        stays_closed: bool,
        /// When the page has its elements.
        page_time: Mutex<Option<Instant>>,
        page_delay: Duration,
        /// How long the program answers nothing after the call that opens the tree.
        opening_time: Duration,
        /// The end of that time.
        opening_end: Mutex<Option<Instant>>,
        /// How long the program needs for each answer.
        answer_delay: Duration,
        /// The program works, and answers too late.
        is_silent: AtomicBool,
        /// As `is_silent`, for the one question for the children of each element with this name.
        silent_about: &'static str,
        calls: AtomicU32,
        opening_calls: AtomicU32,
    }

    /// An element of the program.
    #[derive(Clone, Default)]
    struct Part {
        role: u32,
        name: String,
        /// The text of the interface `Text`.
        text: String,
        action: &'static str,
        is_hidden: bool,
        is_active: bool,
        /// The position in the window and the size.
        area: (i32, i32, i32, i32),
        /// The position on the screen.
        screen: (i32, i32),
        children: Vec<Self>,
        end: End,
        /// The program replaces the child after each question for it. Only the last one of `children`
        /// stays.
        replaces_child: bool,
    }

    /// When an element ends.
    #[derive(Clone, Copy, Default, PartialEq, Eq)]
    enum End {
        #[default]
        Never,
        /// Before a search asks the element.
        Early,
        /// After the search asked for the children.
        Late,
    }

    /// An element with a small area, or a window with the size of `AREA`.
    fn part(role: u32, name: &str, children: Vec<Part>) -> Part {
        let area = if role == FRAME {
            (0, 0, 800, 600)
        } else {
            (10, 10, 100, 20)
        };
        Part {
            area,
            role,
            name: name.into(),
            action: "doDefault",
            children,
            ..Part::default()
        }
    }

    fn link(name: &str) -> Part {
        Part {
            action: "jump",
            ..part(LINK, name, vec![part(role::STATIC, name, Vec::new())])
        }
    }

    /// Puts an element into `depth` sections without a name.
    fn nested(depth: usize, inner: Part) -> Part {
        (0..depth).fold(inner, |inner, _| part(SECTION, "", vec![inner]))
    }

    struct Object {
        part: Part,
        path: String,
        program: Arc<Chromium>,
        has_ended: Arc<AtomicBool>,
        child_questions: AtomicUsize,
    }

    impl Object {
        fn answer(&self) {
            self.program.calls.fetch_add(1, Relaxed);
            let opening_end = *self.program.opening_end.lock().unwrap();
            if let Some(end) = opening_end {
                std::thread::sleep(end.saturating_duration_since(Instant::now()));
            }
            std::thread::sleep(if self.program.is_silent.load(Relaxed) {
                Duration::from_secs(1)
            } else {
                self.program.answer_delay
            });
        }
    }

    #[zbus::interface(name = "org.a11y.atspi.Accessible")]
    impl Object {
        #[zbus(property)]
        fn name(&self) -> &str {
            self.answer();
            &self.part.name
        }

        #[zbus(property)]
        fn parent(&self) -> (&'static str, OwnedObjectPath) {
            self.answer();
            let parent = self.path.rsplit_once('/').unwrap().0;
            (SERVICE, OwnedObjectPath::try_from(parent).unwrap())
        }

        fn get_role(&self) -> u32 {
            self.answer();
            if self.has_ended.load(Relaxed) {
                0
            } else {
                self.part.role
            }
        }

        fn get_role_name(&self) -> String {
            self.answer();
            format!("role {}", self.part.role)
        }

        fn get_state(&self) -> Vec<u32> {
            self.answer();
            if self.has_ended.load(Relaxed) {
                return vec![1 << 6, 0];
            }
            let showing = u32::from(!self.part.is_hidden) << 25;
            vec![showing | u32::from(self.part.is_active) << 1, 0]
        }

        fn get_children(&self) -> Vec<(&'static str, OwnedObjectPath)> {
            self.answer();
            if !self.part.name.is_empty() && self.part.name == self.program.silent_about {
                std::thread::sleep(Duration::from_secs(1));
            }
            let page_time = *self.program.page_time.lock().unwrap();
            let is_waiting = self.part.role == role::DOCUMENT_WEB
                && page_time.is_some_and(|time| Instant::now() < time);
            let paths = if self.part.role == FRAME && self.program.is_closed.load(Relaxed) {
                vec![NULL.to_owned()]
            } else if is_waiting || self.has_ended.load(Relaxed) {
                Vec::new()
            } else if self.part.replaces_child {
                let paths = child_paths(&self.path, &self.part);
                let question = self.child_questions.fetch_add(1, Relaxed);
                vec![paths[question.min(paths.len() - 1)].clone()]
            } else {
                child_paths(&self.path, &self.part)
            };
            if self.part.end == End::Late {
                self.has_ended.store(true, Relaxed);
            }
            paths
                .into_iter()
                .map(|path| (SERVICE, OwnedObjectPath::try_from(path).unwrap()))
                .collect()
        }

        fn get_attributes(&self) -> std::collections::HashMap<String, String> {
            self.program.opening_calls.fetch_add(1, Relaxed);
            if !self.program.stays_closed {
                *self.program.page_time.lock().unwrap() =
                    Some(Instant::now() + self.program.page_delay);
                self.program.is_closed.store(false, Relaxed);
            }
            *self.program.opening_end.lock().unwrap() =
                Some(Instant::now() + self.program.opening_time);
            std::collections::HashMap::new()
        }
    }

    struct Text(String);

    #[zbus::interface(name = "org.a11y.atspi.Text")]
    impl Text {
        #[zbus(property)]
        fn character_count(&self) -> i32 {
            self.0.chars().count() as i32
        }

        /// Firefox gives nothing for an end behind the text.
        fn get_text(&self, start: i32, end: i32) -> &str {
            let is_valid = start == 0 && end as usize <= self.0.chars().count();
            if is_valid {
                &self.0
            } else {
                ""
            }
        }
    }

    struct Area {
        area: (i32, i32, i32, i32),
        screen: (i32, i32),
        has_ended: Arc<AtomicBool>,
    }

    #[zbus::interface(name = "org.a11y.atspi.Component")]
    impl Area {
        fn get_extents(&self, space: u32) -> (i32, i32, i32, i32) {
            let (x, y, width, height) = self.area;
            if self.has_ended.load(Relaxed) {
                (-1, -1, -1, -1)
            } else if space == 0 {
                (self.screen.0, self.screen.1, width, height)
            } else {
                (x, y, width, height)
            }
        }

        #[expect(clippy::unused_self, reason = "zbus requires an instance receiver")]
        fn get_accessible_at_point(
            &self,
            x: i32,
            y: i32,
            space: u32,
        ) -> (&'static str, OwnedObjectPath) {
            assert!(x >= 0 && y >= 0 && space == 1);
            (SERVICE, OwnedObjectPath::try_from(NULL).unwrap())
        }
    }

    struct Actions(&'static str);

    #[zbus::interface(name = "org.a11y.atspi.Action")]
    impl Actions {
        #[expect(clippy::unused_self, reason = "zbus requires an instance receiver")]
        #[zbus(property, name = "NActions")]
        fn action_count(&self) -> i32 {
            2
        }

        fn get_name(&self, index: i32) -> &str {
            if index == 0 {
                self.0
            } else {
                "showContextMenu"
            }
        }
    }

    struct Application(&'static str);

    #[zbus::interface(name = "org.a11y.atspi.Application")]
    impl Application {
        #[zbus(property)]
        fn toolkit_name(&self) -> &'static str {
            self.0
        }
    }

    struct BusAddress(String);

    #[zbus::interface(name = "org.a11y.Bus")]
    impl BusAddress {
        fn get_address(&self) -> &str {
            &self.0
        }
    }

    fn child_paths(path: &str, part: &Part) -> Vec<String> {
        (0..part.children.len())
            .map(|index| format!("{}/{index}", path.trim_end_matches('/')))
            .collect()
    }

    #[derive(Debug)]
    struct Reply {
        elements: Vec<Element>,
        nodes: Vec<AccessibleNode>,
        is_truncated: bool,
        notice: Option<String>,
    }

    /// The program on a private bus, and a session that searches its elements.
    struct Fixture {
        program: Arc<Chromium>,
        address: String,
        opened: OpenedWindows,
        _service: Connection,
        _bus: TestBus,
    }

    impl Fixture {
        /// Returns `None` on a host without `dbus-daemon`.
        fn start(program: Chromium, windows: Vec<Part>) -> Option<Self> {
            Self::with_toolkit(program, windows, "Chromium")
        }

        fn with_toolkit(
            program: Chromium,
            windows: Vec<Part>,
            toolkit: &'static str,
        ) -> Option<Self> {
            let bus = TestBus::start()?;
            let program = Arc::new(program);
            let mut builder = bus.builder().name(SERVICE).unwrap();
            builder = builder.name("org.a11y.Bus").unwrap();
            builder = builder
                .serve_at("/org/a11y/bus", BusAddress(bus.address.clone()))
                .unwrap();
            // The registry has one child, which is the program.
            let application = part(role::APPLICATION, "Browser", windows);
            let desktop = part(14, "", vec![application]);
            builder = builder
                .serve_at(format!("{ROOT}/0"), Application(toolkit))
                .unwrap();
            let mut waiting = vec![(ROOT.to_owned(), desktop)];
            while let Some((path, part)) = waiting.pop() {
                waiting.extend(
                    child_paths(&path, &part)
                        .into_iter()
                        .zip(part.children.iter().cloned()),
                );
                let has_ended = Arc::new(AtomicBool::new(part.end == End::Early));
                let area = Area {
                    area: part.area,
                    screen: part.screen,
                    has_ended: has_ended.clone(),
                };
                builder = builder.serve_at(path.clone(), area).unwrap();
                builder = builder
                    .serve_at(path.clone(), Actions(part.action))
                    .unwrap();
                builder = builder
                    .serve_at(path.clone(), Text(part.text.clone()))
                    .unwrap();
                let object = Object {
                    part,
                    path: path.clone(),
                    program: program.clone(),
                    has_ended,
                    child_questions: AtomicUsize::default(),
                };
                builder = builder.serve_at(path, object).unwrap();
            }
            Some(Self {
                program,
                address: bus.address.clone(),
                opened: OpenedWindows::default(),
                _service: builder.build().unwrap(),
                _bus: bus,
            })
        }

        /// Searches as one request of the Worker does.
        fn search(&self, window: &DesktopWindow, limit: usize, text: &str) -> Reply {
            let bus = AccessibilityBus::connect(Some(&self.address), self.opened.clone()).unwrap();
            let mut search = if text.is_empty() {
                ElementSearch::snapshot()
            } else {
                let text = text.into();
                let query = ComputerFindQuery {
                    text,
                    ..Default::default()
                };
                ElementSearch::find(&query).unwrap()
            };
            search.max_elements = limit;
            let windows = std::slice::from_ref(window);
            let found = bus.search(windows, &AREA, &search, &mut || {}).unwrap();
            let (elements, nodes) = found.elements.into_iter().unzip();
            Reply {
                elements,
                nodes,
                is_truncated: found.is_truncated,
                notice: found.notice,
            }
        }

        /// Looks for an element of a reply at the time of a click.
        fn locate(
            &self,
            windows: &[DesktopWindow],
            reply: &Reply,
        ) -> Lookup<ActionTarget<AtspiElement>> {
            let bus = AccessibilityBus::connect(Some(&self.address), self.opened.clone()).unwrap();
            let control = (reply.elements[0].clone(), reply.nodes[0].clone());
            locate(bus, (windows, &AREA), control, Use::Click)
        }

        fn names(&self) -> Vec<String> {
            let found = self.search(&window("Page"), 200, "");
            assert!(!found.is_truncated, "{:?}", found.notice);
            found
                .elements
                .into_iter()
                .map(|element| element.name)
                .collect()
        }
    }

    const AREA: ComputerRect = ComputerRect {
        x: 0.0,
        y: 0.0,
        width: 800.0,
        height: 600.0,
    };

    fn window(title: &str) -> DesktopWindow {
        DesktopWindow {
            info: ComputerWindow {
                pid: std::process::id() as i32,
                app_name: "Browser".into(),
                title: title.into(),
                bounds: Some(AREA),
                focused: true,
                ..Default::default()
            },
            content: Some(AREA),
            visible: true,
            is_application: true,
            ..Default::default()
        }
    }

    fn page(children: Vec<Part>) -> Vec<Part> {
        let document = part(role::DOCUMENT_WEB, "Page", children);
        vec![part(
            FRAME,
            "Page",
            vec![part(BUTTON, "Back", Vec::new()), document],
        )]
    }

    #[test]
    fn a_link_below_many_boxes_without_a_name_is_in_the_snapshot() {
        let boxes = (0..300).map(|_| part(SECTION, "", Vec::new()));
        let article = [nested(15, link("Talk"))].into_iter().chain(boxes);
        let Some(fixture) = Fixture::start(Chromium::default(), page(article.collect())) else {
            return;
        };
        assert_eq!(fixture.names(), ["Page", "Back", "Page", "Talk"]);
    }

    #[test]
    fn an_element_without_a_name_stays_when_it_tells_something() {
        let clickable = Part {
            action: "click",
            ..part(SECTION, "", Vec::new())
        };
        let firefox_paragraph = Part {
            text: "A \u{fffc} in a text".into(),
            ..part(role::PARAGRAPH, "", vec![link("link")])
        };
        // Chromium gives the text of a paragraph also in separate elements.
        let chrome_paragraph = Part {
            text: "Read \u{fffc}.".into(),
            ..part(
                role::PARAGRAPH,
                "",
                vec![part(role::STATIC, "Read ", Vec::new()), link("more")],
            )
        };
        let firefox_box = Part {
            text: "Text in a box".into(),
            ..part(SECTION, "", Vec::new())
        };
        let empty_field = part(role::ENTRY, "", Vec::new());
        let list_mark = part(role::STATIC, "• ", Vec::new());
        let hidden = Part {
            is_hidden: true,
            ..link("below the screen")
        };
        let page = page(vec![
            clickable,
            firefox_paragraph,
            chrome_paragraph,
            firefox_box,
            empty_field,
            list_mark,
            hidden,
        ]);
        let Some(fixture) = Fixture::start(Chromium::default(), page) else {
            return;
        };
        let found = fixture.search(&window("Page"), 200, "");
        let texts: Vec<_> = found.elements[3..]
            .iter()
            .map(|element| (&*element.role, &*element.name, &*element.value))
            .collect();
        assert_eq!(
            texts,
            [
                ("role 85", "", ""),
                ("role 73", "", "A  in a text"),
                ("role 88", "link", ""),
                ("role 116", "Read ", ""),
                ("role 88", "more", ""),
                ("role 85", "", "Text in a box"),
                ("role 79", "", ""),
            ]
        );
    }

    #[test]
    fn a_closed_chromium_window_opens_with_one_call() {
        let program = Chromium {
            is_closed: true.into(),
            page_delay: Duration::from_millis(300),
            ..Chromium::default()
        };
        let Some(fixture) = Fixture::start(program, page(vec![link("Talk")])) else {
            return;
        };
        for _ in 0..2 {
            assert_eq!(fixture.names(), ["Page", "Back", "Page", "Talk"]);
            assert_eq!(fixture.program.opening_calls.load(Relaxed), 1);
        }
    }

    #[test]
    fn a_window_that_stays_closed_delays_no_search_and_has_a_notice() {
        let program = Chromium {
            is_closed: true.into(),
            stays_closed: true,
            ..Chromium::default()
        };
        let Some(fixture) = Fixture::start(program, page(vec![link("Talk")])) else {
            return;
        };
        for _ in 0..3 {
            let started = Instant::now();
            let found = fixture.search(&window("Page"), 200, "");
            assert!(started.elapsed() < OPEN_LIMIT / 2);
            assert!(found.is_truncated && found.elements.len() == 1);
            let notice = found.notice.unwrap();
            assert!(notice.contains("Browser shows no elements"), "{notice}");
            assert!(notice.contains("leapmux guide computer"), "{notice}");
        }
        assert_eq!(fixture.program.opening_calls.load(Relaxed), 1);
    }

    #[test]
    fn a_page_that_opens_too_slowly_is_an_incomplete_snapshot() {
        let program = Chromium {
            is_closed: true.into(),
            page_delay: Duration::from_secs(3600),
            ..Chromium::default()
        };
        let Some(fixture) = Fixture::start(program, page(vec![link("Talk")])) else {
            return;
        };
        let mut times = Vec::new();
        for _ in 0..2 {
            let started = Instant::now();
            let found = fixture.search(&window("Page"), 200, "");
            times.push(started.elapsed());
            assert!(found.is_truncated && found.elements.len() == 3);
            assert!(found.notice.unwrap().contains("The page in Browser"));
        }
        assert!(
            times[0] >= OPEN_LIMIT && times[0] < OPEN_LIMIT * 2,
            "{times:?}"
        );
        assert!(times[1] < OPEN_LIMIT / 2, "only the first search waits");
    }

    #[test]
    fn a_search_counts_only_the_matches_against_its_limit() {
        let links = (0..30).map(|index| link(&format!("entry {index}")));
        let Some(fixture) = Fixture::start(Chromium::default(), page(links.collect())) else {
            return;
        };
        let find = |text: &str, limit| {
            let found = fixture.search(&window("Page"), limit, text);
            assert_eq!(found.notice, None);
            (found.elements.len(), found.is_truncated)
        };
        assert_eq!(find("entry 29", 1), (1, false));
        assert_eq!(find("entry 2", 11), (11, false));
        assert_eq!(find("entry 2", 10), (10, true));
        assert_eq!(find("no such entry", 10), (0, false));
    }

    /// Most of a long page is outside the window.
    #[test]
    fn a_search_asks_nothing_about_the_parts_of_a_hidden_element() {
        let calls = |is_hidden_part: bool| {
            let hidden = Part {
                is_hidden: true,
                ..part(SECTION, "", (0..100).map(|_| link("far")).collect())
            };
            // Keep the same outer section in both pages.
            let mut parts = vec![link("Talk")];
            parts.extend(is_hidden_part.then_some(hidden));
            let fixture =
                Fixture::start(Chromium::default(), page(vec![part(SECTION, "", parts)]))?;
            let found = fixture.search(&window("Page"), 200, "");
            assert_eq!((found.elements.len(), found.is_truncated), (4, false));
            Some(fixture.program.calls.load(Relaxed))
        };
        let (Some(without), Some(with)) = (calls(false), calls(true)) else {
            return;
        };
        // The one question is whether the element is visible.
        assert_eq!(with, without + 1);
    }

    #[test]
    fn a_slow_program_ends_the_search_at_its_limit() {
        let links = (0..400).map(|index| link(&format!("entry {index}")));
        let program = Chromium {
            answer_delay: Duration::from_millis(20),
            ..Chromium::default()
        };
        let Some(fixture) = Fixture::start(program, page(links.collect())) else {
            return;
        };
        let started = Instant::now();
        let found = fixture.search(&window("Page"), 1000, "");
        assert!(found.is_truncated && found.elements.len() > 1);
        assert!(
            started.elapsed() < SEARCH_LIMIT * 2,
            "{:?}",
            started.elapsed()
        );
    }

    /// A program that is busy for a moment answers all other questions, so the search ends long before
    /// its limit.
    #[test]
    fn a_reply_says_that_elements_are_missing_after_a_question_without_an_answer() {
        let program = Chromium {
            silent_about: "Comments",
            ..Chromium::default()
        };
        let comments = part(SECTION, "Comments", vec![link("Reply")]);
        let windows = page(vec![link("Talk"), comments]);
        let Some(fixture) = Fixture::start(program, windows) else {
            return;
        };
        let found = fixture.search(&window("Page"), 200, "");
        assert!(found.elements.iter().all(|element| element.name != "Reply"));
        assert!(found.is_truncated, "{found:?}");
        let notice = found.notice.unwrap();
        assert!(notice.contains("Browser did not answer"), "{notice}");
    }

    /// Chromium builds its tree after the call that opens it, and answers later. The second time is
    /// longer than the wait for the tree.
    #[test]
    fn a_snapshot_with_each_element_is_complete_after_a_slow_opening() {
        for opening_time in [1200, 2300].map(Duration::from_millis) {
            let program = Chromium {
                is_closed: true.into(),
                opening_time,
                ..Chromium::default()
            };
            let Some(fixture) = Fixture::start(program, page(vec![link("Talk")])) else {
                return;
            };
            assert_eq!(fixture.names(), ["Page", "Back", "Page", "Talk"]);
            assert_eq!(fixture.program.opening_calls.load(Relaxed), 1);
        }
    }

    #[test]
    fn a_menu_without_an_answer_is_no_menu_without_the_entry() {
        let program = Chromium {
            silent_about: "Edit",
            ..Chromium::default()
        };
        let item = |name| part(role::MENU_ITEM, name, Vec::new());
        let menu = |name, item_name| part(role::MENU, name, vec![item(item_name)]);
        let menus = vec![menu("File", "New"), menu("Edit", "Copy")];
        let frame = part(FRAME, "Page", vec![part(role::MENU_BAR, "", menus)]);
        let Some(fixture) = Fixture::start(program, vec![frame]) else {
            return;
        };
        let select = |path: [&str; 2]| {
            let opened = fixture.opened.clone();
            let bus = AccessibilityBus::connect(Some(&fixture.address), opened).unwrap();
            bus.select_menu_item(
                &InputPermit::for_test(),
                (&[], &window("Page")),
                &path.map(str::to_owned),
                &mut || {},
            )
        };
        let entries = vec!["New".to_owned()];
        assert_eq!(
            select(["File", "Copy"]),
            Err(MenuMiss::NoEntry { level: 1, entries })
        );
        assert_eq!(select(["Edit", "Copy"]), Err(MenuMiss::NoAnswer));
    }

    #[test]
    fn two_windows_with_one_title_are_distinguished_by_the_focus() {
        let titled = |name: &str, is_active| Part {
            is_active,
            ..part(FRAME, "Same title", vec![part(BUTTON, name, Vec::new())])
        };
        let windows = vec![titled("first", false), titled("second", true)];
        let Some(fixture) = Fixture::start(Chromium::default(), windows) else {
            return;
        };
        let names = |window: &DesktopWindow| -> Vec<String> {
            let found = fixture.search(window, 10, "");
            let names = found.elements.into_iter().map(|element| element.name);
            names.collect()
        };
        assert_eq!(names(&window("Same title")), ["Same title", "second"]);
        // The program changed its title after the window list.
        assert_eq!(names(&window("Older title")), ["Same title", "second"]);
        let bus = AccessibilityBus::connect(Some(&fixture.address), fixture.opened.clone());
        let is_found = |title: &str, is_front| {
            let node = bus
                .as_ref()
                .unwrap()
                .window_node(&window(title).info, is_front);
            matches!(node, Ok(WindowNode::Found(_)))
        };
        assert!(is_found("Same title", true) && !is_found("Same title", false));
        assert!(!is_found("Older title", false));
    }

    #[test]
    fn a_window_with_an_open_list_and_a_new_title_is_found() {
        let list = part(role::WINDOW, "", vec![part(BUTTON, "Entry", Vec::new())]);
        let page = part(FRAME, "New title", vec![part(BUTTON, "Send", Vec::new())]);
        let Some(fixture) = Fixture::start(Chromium::default(), vec![list, page]) else {
            return;
        };
        let found = fixture.search(&window("Older title"), 10, "Send");
        assert_eq!(found.elements.len(), 1);
    }

    #[test]
    fn an_empty_page_inside_a_page_is_no_missing_page() {
        let advertisement = part(role::DOCUMENT_WEB, "", Vec::new());
        let frame = part(role::INTERNAL_FRAME, "", Vec::new());
        let Some(fixture) = Fixture::start(
            Chromium::default(),
            page(vec![link("Talk"), nested(2, advertisement), frame]),
        ) else {
            return;
        };
        let found = fixture.search(&window("Page"), 200, "");
        assert_eq!((found.is_truncated, found.notice), (false, None));
    }

    /// An application can need longer for its window than the start of it waits.
    #[test]
    fn a_reply_about_a_desktop_without_a_window_says_so() {
        let Some(fixture) = Fixture::start(Chromium::default(), Vec::new()) else {
            return;
        };
        let bus =
            AccessibilityBus::connect(Some(&fixture.address), fixture.opened.clone()).unwrap();
        let search = ElementSearch::snapshot();
        let found = bus.search(&[], &AREA, &search, &mut || {}).unwrap();
        assert!(found.elements.is_empty() && !found.is_truncated);
        assert!(found.notice.unwrap().contains("No application window"));
    }

    /// Firefox shows its own controls and this frame first.
    #[test]
    fn a_frame_that_waits_for_its_page_is_an_incomplete_snapshot() {
        for has_page in [false, true] {
            let document = part(role::DOCUMENT_WEB, "Page", vec![link("Talk")]);
            let pages = Vec::from_iter(has_page.then_some(document));
            let frame = part(role::INTERNAL_FRAME, "", pages);
            let back = part(BUTTON, "Back", Vec::new());
            let window_part = part(FRAME, "Page", vec![back, frame]);
            let Some(fixture) = Fixture::start(Chromium::default(), vec![window_part]) else {
                return;
            };
            let found = fixture.search(&window("Page"), 200, "Talk");
            let notice = found.notice.unwrap_or_default();
            assert_eq!(found.is_truncated, !has_page);
            assert_eq!(notice.contains("The page in Browser"), !has_page);
            assert_eq!(found.elements.len(), usize::from(has_page));
        }
    }

    /// Many pages replace a part of themselves at any time.
    #[test]
    fn an_element_that_a_page_replaces_during_the_search_is_in_the_reply() {
        for end in [End::Early, End::Late] {
            let old = Part {
                end,
                ..part(SECTION, "Price", Vec::new())
            };
            let new = part(SECTION, "New price", Vec::new());
            let list = |children| Part {
                replaces_child: true,
                ..part(SECTION, "", children)
            };
            let search = |old_count: usize, text| {
                let mut children = vec![old.clone(); old_count];
                children.push(new.clone());
                let fixture = Fixture::start(Chromium::default(), page(vec![list(children)]))?;
                let found = fixture.search(&window("Page"), 200, text);
                let names = found.elements.into_iter().map(|element| element.name);
                let names = names.filter(|name| name.contains("rice"));
                Some((names.collect::<Vec<_>>(), found.is_truncated, found.notice))
            };
            for text in ["", "New price"] {
                let Some(once) = search(1, text) else {
                    return;
                };
                assert_eq!(once, (vec!["New price".to_owned()], false, None));
                // The page changes more often than the search reads it.
                let (names, is_truncated, notice) = search(5, text).unwrap();
                assert!(names.is_empty() && is_truncated, "{names:?}");
                assert!(notice.unwrap().contains("replaced elements"));
            }
        }
    }

    #[test]
    fn an_element_that_ended_and_stays_in_the_tree_is_no_change() {
        let ended = Part {
            end: End::Early,
            ..part(SECTION, "Old", Vec::new())
        };
        let Some(fixture) = Fixture::start(Chromium::default(), page(vec![ended, link("Talk")]))
        else {
            return;
        };
        assert_eq!(fixture.names(), ["Page", "Back", "Page", "Talk"]);
    }

    #[test]
    fn an_item_of_an_open_menu_has_its_place_on_the_screen() {
        // The window is at (50, 60) of the screen. The menu counts from its own corner.
        let item = Part {
            area: (0, 4, 120, 30),
            screen: (700, 164),
            ..part(35, "History", Vec::new())
        };
        let menu = Part {
            area: (0, 0, 120, 200),
            screen: (700, 160),
            ..part(FRAME, "", vec![part(role::MENU, "", vec![item])])
        };
        let browser = Part {
            area: (0, 0, 800, 600),
            screen: (50, 60),
            ..part(FRAME, "Page", vec![part(BUTTON, "Back", Vec::new()), menu])
        };
        let Some(fixture) = Fixture::start(Chromium::default(), vec![browser]) else {
            return;
        };
        let front = window("Page");
        let found = fixture.search(&front, 10, "History");
        let item = &found.elements[0];
        assert_eq!((item.bounds.x, item.bounds.y), (650.0, 104.0));
        let point = item.click_point.unwrap();

        // X11 has a window for the menu, and Sway has none in its list.
        let mut popup = DesktopWindow {
            is_application: false,
            ..window("")
        };
        popup.info.window_id = "menu".into();
        for windows in [vec![popup, front.clone()], vec![front]] {
            let Lookup::Found { point: present, .. } = fixture.locate(&windows, &found) else {
                panic!("the item is on top");
            };
            assert_eq!(present, point);
        }
    }

    #[test]
    fn an_element_of_a_window_that_is_not_on_the_screen_gets_no_click() {
        let titled = |title, button| part(FRAME, title, vec![part(BUTTON, button, Vec::new())]);
        let windows = vec![titled("Draft", "Send"), titled("Inbox", "Reply")];
        let Some(fixture) = Fixture::start(Chromium::default(), windows) else {
            return;
        };
        let found = fixture.search(&window("Draft"), 10, "Send");
        let locate = |title| fixture.locate(&[window(title)], &found);
        assert!(matches!(locate("Draft"), Lookup::Found { .. }));
        // The user minimized the window. Its elements still have a place.
        assert!(matches!(locate("Inbox"), Lookup::Hidden));
    }

    /// The application gets the input later, in its order.
    #[test]
    fn an_element_of_a_program_that_does_not_answer_gets_the_click_at_its_last_place() {
        let Some(fixture) = Fixture::start(Chromium::default(), page(vec![link("Talk")])) else {
            return;
        };
        let windows = [window("Page")];
        let found = fixture.search(&windows[0], 10, "Talk");
        fixture.program.is_silent.store(true, Relaxed);
        let Lookup::Found { point, .. } = fixture.locate(&windows, &found) else {
            panic!("a program that works is no reason for a refusal");
        };
        assert_eq!(Some(point), found.elements[0].click_point);
        // The element is gone when the program ended.
        let Some(other) = Fixture::start(Chromium::default(), page(Vec::new())) else {
            return;
        };
        assert!(matches!(other.locate(&windows, &found), Lookup::Gone));
    }

    #[test]
    fn embedded_controls_use_the_window_origin_once() {
        let button = |name, area, screen| Part {
            area,
            screen,
            ..part(BUTTON, name, vec![])
        };
        let wrapper = |area, screen, children| Part {
            area,
            screen,
            ..part(role::FILLER, "", children)
        };
        // The Qt Quick view fills its host. Its screen starts at the corner of the window.
        let control = button("Tracking", (200, 100, 40, 20), (300, 160));
        let embedded = wrapper((100, -60, 600, 450), (200, 0), vec![control]);
        let host = wrapper((200, 0, 600, 450), (300, 60), vec![embedded]);
        let normal = button("Apply", (600, 500, 60, 20), (700, 560));
        let frame = Part {
            screen: (100, 60),
            ..part(FRAME, "Settings", vec![host, normal])
        };
        let Some(fixture) = Fixture::with_toolkit(Chromium::default(), vec![frame], "Qt") else {
            return;
        };
        let mut window = window("Settings");
        let area = ComputerRect {
            x: 100.0,
            y: 60.0,
            ..AREA
        };
        window.content = Some(area);
        window.info.bounds = Some(area);
        let windows = [window];
        let bus =
            AccessibilityBus::connect(Some(&fixture.address), fixture.opened.clone()).unwrap();
        for (label, center) in [("Tracking", (420.0, 230.0)), ("Apply", (730.0, 570.0))] {
            let reply = fixture.search(&windows[0], 10, label);
            assert_eq!(reply.elements[0].click_point, Some(center));
            let Lookup::Found { point, .. } = fixture.locate(&windows, &reply) else {
                panic!("no click on {label}");
            };
            assert_eq!(point, center);
            let picked = bus.element_at(&windows, &AREA, center).unwrap().0;
            assert_eq!(picked.name, label);
        }
    }

    #[test]
    fn a_shadow_that_the_desktop_cuts_away_moves_no_element() {
        let sized = |area, children| Part {
            area,
            ..part(39, "", children)
        };
        let button = Part {
            area: (110, 60, 80, 20),
            ..part(BUTTON, "Save", Vec::new())
        };
        // The window is 800 x 600, and its shadow has 10 pixels on each side.
        let content = sized((10, 10, 800, 600), vec![button.clone()]);
        let outer = sized((0, 0, 820, 620), vec![content]);
        let with_shadow = Part {
            area: (0, 0, 820, 620),
            ..part(FRAME, "Shadow", vec![outer])
        };
        let plain = |title: &str, x| Part {
            area: (x, 20, 800, 600),
            ..part(FRAME, title, vec![button.clone()])
        };
        let windows = vec![with_shadow, plain("Firefox", 20), plain("No shadow", 0)];
        let Some(fixture) = Fixture::start(Chromium::default(), windows) else {
            return;
        };
        for (title, x) in [("Shadow", 100.0), ("Firefox", 90.0), ("No shadow", 110.0)] {
            let found = fixture.search(&window(title), 10, "Save");
            assert_eq!(found.elements[0].bounds.x, x, "{title}");
        }
    }

    /// A window of 800 x 600 pixels at the corner of the screen, whose program draws each unit with
    /// two pixels. Its page is at the unit (10, 50). `page_area` is the area on the screen that the
    /// page gives.
    fn scaled_browser(page_area: (i32, i32, i32, i32), talk: Part) -> Part {
        let back = Part {
            area: (100, 20, 40, 10),
            ..part(BUTTON, "Back", Vec::new())
        };
        let (x, y, width, height) = page_area;
        let document = Part {
            area: (-1, -1, width, height),
            screen: (x, y),
            ..part(role::DOCUMENT_WEB, "Page", vec![talk])
        };
        let holder = Part {
            area: (10, 50, 380, 240),
            ..part(role::PANEL, "", vec![document])
        };
        let content = Part {
            area: (0, 0, 400, 300),
            ..part(role::PANEL, "", vec![back, holder])
        };
        // GTK adds the title bar of the window manager to the window.
        Part {
            area: (-1, -11, 402, 312),
            screen: (-1, -11),
            ..part(FRAME, "Page", vec![content])
        }
    }

    #[test]
    fn a_scrolled_web_page_keeps_the_visible_links_inside_its_offscreen_section() {
        let visible = Part {
            area: (61, 171, 80, 40),
            screen: (60, 160),
            ..part(LINK, "Talk", Vec::new())
        };
        let hidden = Part {
            is_hidden: true,
            ..link("Jump to content")
        };
        let body = Part {
            area: (21, -699, 760, 480),
            is_hidden: true,
            ..part(SECTION, "Body", vec![hidden, visible])
        };
        let page = scaled_browser((20, 100, 760, 480), body);
        let Some(fixture) = Fixture::start(Chromium::default(), vec![page]) else {
            return;
        };
        let bus =
            AccessibilityBus::connect(Some(&fixture.address), fixture.opened.clone()).unwrap();
        let windows = [window("Page")];
        let center = (100.0, 180.0);
        let picked = bus.element_at(&windows, &AREA, center).unwrap().0;
        assert_eq!(fixture.names(), ["Page", "Back", "Page", "Talk"]);
        assert_eq!(picked.name, "Talk");
        let found = fixture.search(&windows[0], 10, "Talk");
        assert_eq!(found.notice, None);
        let Lookup::Found { point, .. } = fixture.locate(&windows, &found) else {
            panic!("the visible link needs a click point");
        };
        assert_eq!(point, center);
    }

    #[test]
    fn the_elements_of_a_window_with_a_scale_factor_are_where_their_pixels_are() {
        let link = |area, screen| Part {
            area,
            screen,
            ..part(LINK, "Talk", Vec::new())
        };
        // Chromium gives the positions of a page in pixels of the screen. Firefox has one kind of
        // units, and gives no position for the page in its window.
        let chromium = scaled_browser((20, 100, 760, 480), link((61, 171, 80, 40), (60, 160)));
        let firefox = scaled_browser((10, 50, 380, 240), link((30, 80, 40, 20), (30, 80)));
        for browser in [chromium, firefox] {
            let Some(fixture) = Fixture::start(Chromium::default(), vec![browser]) else {
                return;
            };
            let bus = AccessibilityBus::connect(Some(&fixture.address), fixture.opened.clone());
            let bus = bus.unwrap();
            let windows = [window("Page")];
            for (name, x, y, width, height) in [
                ("Back", 200.0, 40.0, 80.0, 20.0),
                ("Talk", 60.0, 160.0, 80.0, 40.0),
            ] {
                let found = fixture.search(&windows[0], 10, name);
                let element = &found.elements[0];
                let bounds = ComputerRect {
                    x,
                    y,
                    width,
                    height,
                };
                assert_eq!(element.bounds, bounds, "{name}");
                let center = (x + width / 2.0, y + height / 2.0);
                let Lookup::Found { point, .. } = fixture.locate(&windows, &found) else {
                    panic!("{name} is on the screen");
                };
                assert_eq!(point, center);
                let (picked, _) = bus.element_at(&windows, &AREA, center).unwrap();
                assert_eq!((&*picked.name, picked.bounds), (name, bounds));
            }
        }
    }

    #[test]
    fn a_window_whose_units_are_not_clear_gives_no_places_and_says_so() {
        let link = Part {
            area: (40, 40, 40, 20),
            ..part(LINK, "Talk", Vec::new())
        };
        // No factor makes this window as large as its pixels.
        let other_shape = Part {
            area: (0, 0, 400, 500),
            ..part(FRAME, "Page", vec![link.clone()])
        };
        // The page is neither in the units of its window nor in pixels.
        let other_page = scaled_browser((20, 100, 500, 300), link);
        for browser in [other_shape, other_page] {
            let Some(fixture) = Fixture::start(Chromium::default(), vec![browser]) else {
                return;
            };
            let found = fixture.search(&window("Page"), 10, "");
            assert!(found.elements.iter().all(|element| element.name != "Talk"));
            assert!(found.is_truncated);
            assert!(found.notice.unwrap().contains("computer screenshot"));
        }
    }

    #[test]
    fn a_program_that_is_not_on_the_bus_has_a_notice() {
        let Some(fixture) = Fixture::start(Chromium::default(), page(Vec::new())) else {
            return;
        };
        let mut terminal = window("Terminal");
        terminal.info.pid = 1;
        terminal.info.app_name = "XTerm".into();
        let found = fixture.search(&terminal, 200, "");
        assert!(found.is_truncated && found.elements.is_empty());
        assert!(found.notice.unwrap().starts_with("XTerm shows no elements"));
    }
}
