//! The state of an element at the time of an action.

use std::time::Instant;

use super::actions::AccessibleNode;
use super::placement::{Placement, Region, MENU_WINDOWS};
use super::tree::{Tree, TREE_LIMIT};
use super::{role, AccessibilityBus};
use crate::platform::linux::desktop_window::{windows_of, DesktopWindow};
use crate::platform::target::{NativeElement, NoState};
use crate::proto::leapmux::v1::{ComputerRect, ComputerWindow};
use crate::shots::{click_point, Element};

/// The roles of the rows that a list fills with other entries while it scrolls.
const ROWS: [u32; 4] = [
    32, // list item
    56, // table cell
    90, // table row
    91, // tree item
];

/// The state of an element at one moment.
#[derive(Clone, Debug, Default)]
pub(in crate::platform::linux) struct AtspiElement {
    /// For a part of a formatted text, the field that gets the new text.
    node: Option<AccessibleNode>,
    role: String,
    name: String,
    /// All zeros for an element without a part on the screen.
    bounds: ComputerRect,
    pub(in crate::platform::linux) click_point: Option<(f64, f64)>,
    /// The window on the screen that shows the element.
    pub(in crate::platform::linux) window: Option<ComputerWindow>,
    /// The element is in an open menu, which is a window of its own.
    pub(in crate::platform::linux) is_in_menu: bool,
    is_in_row: bool,
    takes_text: bool,
    has_several_lines: bool,
}

impl NativeElement for AtspiElement {
    type Handle = AccessibleNode;

    fn handle(&self) -> Option<&AccessibleNode> {
        self.node.as_ref()
    }

    fn application(&self) -> &str {
        let Some(window) = &self.window else {
            return "";
        };
        if window.app_name.eq_ignore_ascii_case("google-chrome")
            && (window.app_id == "google-chrome" || window.app_id.ends_with(".Google-chrome"))
        {
            "google-chrome"
        } else {
            &window.app_id
        }
    }

    fn role(&self) -> &str {
        &self.role
    }

    fn name(&self) -> &str {
        &self.name
    }

    fn bounds(&self) -> ComputerRect {
        self.bounds
    }

    fn is_in_row(&self) -> bool {
        self.is_in_row
    }

    fn takes_text(&self) -> bool {
        self.takes_text
    }

    fn is_password(&self) -> bool {
        self.role == "password text"
    }

    fn has_several_lines(&self) -> bool {
        self.has_several_lines
    }

    /// Firefox gives a new value to a page as an input of the user, so an editor and a terminal of a
    /// page get it. Chromium takes no value at all.
    fn needs_keys(&self) -> bool {
        false
    }
}

impl AtspiElement {
    /// What LeapMux knows about the element of an application that does not answer.
    pub(in crate::platform::linux) fn without_answer(
        node: AccessibleNode,
        expected: &Element,
        window: Option<ComputerWindow>,
    ) -> Self {
        Self {
            node: Some(node),
            role: expected.role.clone(),
            name: expected.name.clone(),
            bounds: expected.bounds,
            click_point: expected.click_point,
            window,
            // Then a `fill` fails at the focus. "This element takes no text" would be a guess.
            takes_text: true,
            ..Self::default()
        }
    }
}

/// A window on the screen with its element.
struct ShownWindow<'a> {
    window: &'a DesktopWindow,
    root: AccessibleNode,
    placement: Placement,
}

/// Where a node is in the windows of its application.
struct Ancestry {
    /// The window of the application that holds the node. An open menu can have one of its own.
    window: AccessibleNode,
    region: Region,
    /// The node is a row of a list, or a part of one.
    is_in_row: bool,
}

/// Reports whether a window belongs to the application of an element.
pub(in crate::platform::linux) fn is_of_application(
    window: &ComputerWindow,
    expected: &Element,
) -> bool {
    window.app_id == expected.app_id && window.app_name == expected.app_name
}

impl AccessibilityBus {
    /// Reads an element again.
    ///
    /// # Errors
    /// Returns an error for an element that is in no window any more, and without an answer.
    pub(in crate::platform::linux) fn read_element(
        &self,
        (windows, display): (&[DesktopWindow], &ComputerRect),
        node: &AccessibleNode,
    ) -> Result<AtspiElement, NoState> {
        let connection = &self.connection;
        let role = node.role(connection);
        let Some((role, ancestry)) = role.and_then(|role| Some((role, self.ancestry(node, role)?)))
        else {
            return Err(if connection.has_silence() {
                NoState::Silent
            } else {
                NoState::Gone
            });
        };
        let Ancestry {
            window: outermost,
            mut region,
            is_in_row,
        } = ancestry;
        let pid = node.process(connection);
        let shown = self.shown_windows(windows, |window| Some(window.pid) == pid);
        let owner = shown.iter().find(|shown| shown.root == outermost);
        // An open menu can have a window of its own, which has no title.
        let is_menu = owner.is_none() && outermost.is_unnamed(connection);
        region.is_in_menu |= is_menu;
        let owner = owner.or_else(|| shown.first().filter(|_| is_menu));
        let bounds = owner.and_then(|owner| {
            let placement = &owner.placement;
            placement.present_bounds(connection, node, &region)
        });
        let click_point = owner.zip(bounds).and_then(|(owner, bounds)| {
            click_point(&bounds, &owner.placement.clips(display, &region))
        });
        let takes_text = node.is_editable(connection);
        let field = takes_text.then(|| self.field_of(node));
        Ok(AtspiElement {
            has_several_lines: field
                .as_ref()
                .is_some_and(|field| field.has_several_lines(connection)),
            node: field.or_else(|| Some(node.clone())),
            role: node.role_name(connection, role).unwrap_or_default(),
            name: node.name(connection).unwrap_or_default(),
            bounds: bounds.unwrap_or_default(),
            click_point,
            window: owner.map(|owner| owner.window.info.clone()),
            is_in_menu: region.is_in_menu,
            is_in_row,
            takes_text,
        })
    }

    /// Searches the windows of the application of an element for the ones with its role and its name.
    /// Each one has only the facts that distinguish it.
    pub(in crate::platform::linux) fn similar_elements(
        &self,
        windows: &[DesktopWindow],
        expected: &Element,
        poll: &mut dyn FnMut(),
    ) -> Vec<AtspiElement> {
        let connection = &self.connection;
        let mut similar = Vec::new();
        for shown in self.shown_windows(windows, |window| is_of_application(window, expected)) {
            let deadline = Instant::now() + TREE_LIMIT;
            let tree = Tree::read(connection, &shown.root, deadline, poll);
            similar.extend(
                tree.elements_with_name(&expected.name)
                    .filter_map(|(node, region)| {
                        let role = node.role_name(connection, node.role(connection)?)?;
                        let bounds = shown.placement.present_bounds(connection, &node, &region);
                        (role == expected.role).then(|| AtspiElement {
                            node: Some(node),
                            role,
                            name: expected.name.clone(),
                            bounds: bounds.unwrap_or_default(),
                            ..Default::default()
                        })
                    }),
            );
        }
        similar
    }

    fn shown_windows<'a>(
        &self,
        windows: &'a [DesktopWindow],
        is_owner: impl Fn(&ComputerWindow) -> bool,
    ) -> Vec<ShownWindow<'a>> {
        let shown = windows_of(windows, is_owner).into_iter();
        shown
            .filter_map(|window| {
                let root = self.application_window(windows, window)?;
                let placement = Placement::of(&self.connection, &root, window.content.as_ref()?)?;
                Some(ShownWindow {
                    window,
                    root,
                    placement,
                })
            })
            .collect()
    }

    /// Finds the window of a node, and whether an open menu holds the node. Returns `None` for a
    /// node that is not in a window any more.
    fn ancestry(&self, node: &AccessibleNode, role: u32) -> Option<Ancestry> {
        /// A page can have many elements around each other.
        const MAX_PARENTS: usize = 200;
        let connection = &self.connection;
        let mut region = Region {
            page: (role == role::DOCUMENT_WEB).then(|| node.clone()),
            ..Region::default()
        };
        let mut node = node.clone();
        let mut node_role = role;
        let mut ancestor_role = None;
        let mut is_in_row = ROWS.contains(&role);
        for _ in 0..MAX_PARENTS {
            let parent = node.parent(connection)?;
            let role = parent.role(connection)?;
            if role == role::APPLICATION {
                return Some(Ancestry {
                    window: node,
                    region,
                    is_in_row,
                });
            }
            // `node` is below the window, so a menu or a frame here is a window of its own.
            region.is_in_menu |= ancestor_role.is_some_and(|role| MENU_WINDOWS.contains(&role));
            // The last page on this way is the outermost one.
            if role == role::DOCUMENT_WEB {
                region.page = Some(parent.clone());
            }
            region.has_local_screen |=
                Region::starts_local_screen(connection, (&parent, role), (&node, node_role));
            node_role = role;
            is_in_row |= ROWS.contains(&role);
            (node, ancestor_role) = (parent, Some(role));
        }
        None
    }
}
