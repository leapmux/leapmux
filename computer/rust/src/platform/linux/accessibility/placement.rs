//! The places of the elements on the desktop.
//!
//! An application says where its elements are in its own units. On an X11 desktop with a scale
//! factor, the units of most toolkits are larger than a pixel: a window of 1200 pixels is 600
//! units wide. The desktop knows the area of the window in pixels, so that area gives the factor.
//! No setting of the desktop gives it, because each application decides for itself.

use std::collections::{HashMap, VecDeque};
use std::sync::{Mutex, OnceLock, PoisonError};
use std::time::Instant;

use super::actions::AccessibleNode;
use super::connection::BusConnection;
use super::role;
use crate::platform::target::field_area;
use crate::proto::leapmux::v1::ComputerRect;
use crate::shots::click_point;

/// The position and the size of an element, as its application gives them.
pub(super) type Extents = (i32, i32, i32, i32);

/// The space of a position that an application reports, by the numbers of `AtspiCoordType`.
#[derive(Clone, Copy)]
pub(super) enum Space {
    Screen = 0,
    /// The window of the element. An open menu has a window of its own in each toolkit.
    Window = 1,
}

/// The roles of an element that has its children in a window of its own: a menu, and in Chromium
/// also the frame around a menu.
pub(super) const MENU_WINDOWS: [u32; 4] = [role::FRAME, role::MENU, role::POPUP_MENU, role::WINDOW];

/// The part of a window that holds an element. It decides how the application gives the position.
#[derive(Clone, Debug, Default, PartialEq)]
pub(super) struct Region {
    /// The outermost web page around the element, or the element itself when it is that page.
    pub(super) page: Option<AccessibleNode>,
    /// The element is inside an open menu, which is a window of its own.
    pub(super) is_in_menu: bool,
    /// A Qt Quick view can have a screen of its own inside the window.
    pub(super) has_local_screen: bool,
}

impl Region {
    /// The region of `child`, an element inside one of this region.
    pub(super) fn inside(
        &self,
        connection: &BusConnection,
        (parent, parent_role, is_window): (&AccessibleNode, u32, bool),
        (child, child_role): (&AccessibleNode, u32),
    ) -> Self {
        let is_page = child_role == role::DOCUMENT_WEB;
        Self {
            page: self.page.clone().or_else(|| is_page.then(|| child.clone())),
            has_local_screen: self.has_local_screen
                || Self::starts_local_screen(
                    connection,
                    (parent, parent_role),
                    (child, child_role),
                ),
            is_in_menu: self.is_in_menu || !is_window && MENU_WINDOWS.contains(&parent_role),
        }
    }

    /// An embedded Qt Quick view fills its host. It gives the position of its
    /// host in the window as its own position on the screen. The controls of
    /// the view use this space too. Ordinary controls beside it do not.
    pub(super) fn starts_local_screen(
        connection: &BusConnection,
        (parent, parent_role): (&AccessibleNode, u32),
        (child, child_role): (&AccessibleNode, u32),
    ) -> bool {
        if parent_role != role::FILLER || child_role != role::FILLER {
            return false;
        }
        let Some(rect) = parent.extents(connection, Space::Window) else {
            return false;
        };
        rect.2 > 0
            && rect.3 > 0
            && child.extents(connection, Space::Screen) == Some(rect)
            && parent
                .extents(connection, Space::Screen)
                .is_some_and(|screen| screen != rect)
    }
}

/// How the positions of an application become pixels of the desktop.
#[derive(Clone, Copy, Debug)]
struct Units {
    /// The place of the position (0, 0) in the desktop space.
    origin: (f64, f64),
    /// The number of the pixels of one unit.
    scale: f64,
}

impl Units {
    /// The pixels of the screen.
    const PIXELS: Self = Self {
        origin: (0.0, 0.0),
        scale: 1.0,
    };

    fn area(&self, (x, y, width, height): Extents) -> ComputerRect {
        ComputerRect {
            x: self.origin.0 + f64::from(x) * self.scale,
            y: self.origin.1 + f64::from(y) * self.scale,
            width: f64::from(width) * self.scale,
            height: f64::from(height) * self.scale,
        }
    }
}

/// Reports whether two areas are the same one after each was rounded to its own units.
pub(super) fn is_same_area(a: &ComputerRect, b: &ComputerRect, tolerance: f64) -> bool {
    [
        (a.x, b.x),
        (a.y, b.y),
        (a.x + a.width, b.x + b.width),
        (a.y + a.height, b.y + b.height),
    ]
    .iter()
    .all(|(a, b)| (a - b).abs() <= tolerance)
}

/// Where the elements of a window are on the desktop.
pub(super) struct Placement {
    window: AccessibleNode,
    /// The area that the window shows.
    pub(super) content: ComputerRect,
    /// The units of the positions in the window.
    units: Units,
    /// The units of the positions on the screen. Only a menu needs them.
    screen_units: OnceLock<Option<Units>>,
    /// For each web page of a window with a scale factor: whether its positions are pixels of the
    /// screen. `None` when nothing proves one or the other.
    pages: Mutex<HashMap<AccessibleNode, Option<bool>>>,
}

impl Placement {
    /// Returns `None` when the size of the window does not agree with any scale factor. The
    /// positions then can be wrong, and a click would act at another place.
    ///
    /// The element that has exactly the area of the content gives the place. It is not always the
    /// window:
    /// - A browser draws a shadow around its window on Wayland, and its positions start at the
    ///   corner of the shadow. Sway cuts the shadow away. In Chromium, the window includes it.
    /// - GTK 3 adds the title bar of the window manager to the window.
    pub(super) fn of(
        connection: &BusConnection,
        window: &AccessibleNode,
        content: &ComputerRect,
    ) -> Option<Self> {
        /// A window without a scale factor has at least the size of its content. The smallest factor
        /// of a desktop is larger than the difference that rounding can make.
        const SMALLER: f64 = 0.95;
        let is_smaller = |(_, _, width, height): Extents| {
            (1.0..content.width * SMALLER).contains(&f64::from(width))
                && (1.0..content.height * SMALLER).contains(&f64::from(height))
        };
        let units = if window
            .extents(connection, Space::Window)
            .is_some_and(is_smaller)
        {
            scaled_units(connection, window, content)?
        } else {
            plain_units(connection, window, content)
        };
        Some(Self {
            window: window.clone(),
            content: *content,
            units,
            screen_units: OnceLock::new(),
            pages: Mutex::default(),
        })
    }

    /// The area of `node`, or `None` when no part of it is on the screen.
    pub(super) fn present_bounds(
        &self,
        connection: &BusConnection,
        node: &AccessibleNode,
        region: &Region,
    ) -> Option<ComputerRect> {
        if node.is_showing(connection) {
            self.bounds(connection, node, region)
        } else {
            None
        }
    }

    /// The areas that limit the visible part of an element. A menu can be larger than its window.
    pub(super) fn clips<'a>(
        &'a self,
        display: &'a ComputerRect,
        region: &Region,
    ) -> Vec<&'a ComputerRect> {
        if region.is_in_menu {
            vec![display]
        } else {
            vec![&self.content, display]
        }
    }

    /// Returns the area of `node` in the desktop space, or `None` when the window hides it
    /// completely.
    pub(super) fn bounds(
        &self,
        connection: &BusConnection,
        node: &AccessibleNode,
        region: &Region,
    ) -> Option<ComputerRect> {
        let bounds = self.unclipped(connection, node, region)?;
        let clips: &[&ComputerRect] = if region.is_in_menu {
            &[]
        } else {
            &[&self.content]
        };
        click_point(&bounds, clips).map(|_| bounds)
    }

    pub(super) fn unclipped(
        &self,
        connection: &BusConnection,
        node: &AccessibleNode,
        region: &Region,
    ) -> Option<ComputerRect> {
        let (units, space) = self.units_of(connection, region)?;
        let extents = node.extents(connection, space)?;
        let mut bounds = units.area(extents);
        // An editor such as Visual Studio Code draws its text itself. Its input field is only a
        // line without a width, at the place of the cursor.
        if (extents.2 == 0 || extents.3 == 0) && node.is_editable(connection) {
            bounds = field_area(&bounds);
        }
        Some(bounds)
    }

    /// The units of the elements of a region, and the space of their positions.
    fn units_of(&self, connection: &BusConnection, region: &Region) -> Option<(Units, Space)> {
        if let Some(page) = region.page.as_ref().filter(|_| self.is_scaled()) {
            if self.has_pixels(connection, page)? {
                return Some((Units::PIXELS, Space::Screen));
            }
        }
        if region.is_in_menu {
            // The position of an element of a menu counts from the corner of the menu, and only
            // its position on the screen tells where the menu is.
            let units = self.screen_units.get_or_init(|| {
                let in_window = self.window.extents(connection, Space::Window)?;
                let on_screen = self.window.extents(connection, Space::Screen)?;
                let corner = self.units.area(in_window);
                let Units { scale, .. } = self.units;
                Some(Units {
                    origin: (
                        corner.x - f64::from(on_screen.0) * scale,
                        corner.y - f64::from(on_screen.1) * scale,
                    ),
                    scale,
                })
            });
            return Some(((*units)?, Space::Screen));
        }
        let space = if region.has_local_screen {
            Space::Screen
        } else {
            Space::Window
        };
        Some((self.units, space))
    }

    fn is_scaled(&self) -> bool {
        (self.units.scale - 1.0).abs() > f64::EPSILON
    }

    /// Reports whether a web page gives the positions of its elements in pixels of the screen, as
    /// in Chromium with a scale factor. The controls around the page have the units of the window
    /// there. The element that holds the page has the same area as the page, and proves it.
    fn has_pixels(&self, connection: &BusConnection, page: &AccessibleNode) -> Option<bool> {
        let mut pages = self.pages.lock().unwrap_or_else(PoisonError::into_inner);
        *pages.entry(page.clone()).or_insert_with(|| {
            let holder = page
                .parent(connection)?
                .extents(connection, Space::Window)?;
            let (x, y, width, height) = page.extents(connection, Space::Screen)?;
            let tolerance = self.units.scale + 1.0;
            let pixels = Units::PIXELS.area((x, y, width, height));
            if is_same_area(&pixels, &self.units.area(holder), tolerance) {
                return Some(true);
            }
            let is_same_size = (width - holder.2).abs() <= 1 && (height - holder.3).abs() <= 1;
            is_same_size.then_some(false)
        })
    }

    /// Reports whether the elements of a web page have no place, because nothing proves their units.
    pub(super) fn has_unknown_page(&self) -> bool {
        let pages = self.pages.lock().unwrap_or_else(PoisonError::into_inner);
        pages.values().any(Option::is_none)
    }

    /// Finds the innermost element of the window at a point of the desktop.
    pub(super) fn element_at(
        &self,
        connection: &BusConnection,
        point: (f64, f64),
        deadline: Instant,
    ) -> Option<(AccessibleNode, Region)> {
        let window = self.window.clone();
        let toolkit = || window.parent(connection)?.toolkit(connection);
        if self.is_scaled() || toolkit().as_deref() == Some("Qt") {
            // Chromium can miss a scaled control. Qt can miss an embedded view.
            let found = self.innermost(connection, (window, Region::default()), point, deadline);
            return Some(found);
        }
        // The pixel that holds the point, as for the pointer.
        let position = (
            (point.0 - self.units.origin.0).floor() as i32,
            (point.1 - self.units.origin.1).floor() as i32,
        );
        let node = window.innermost_at(connection, position)?;
        // Chromium can stop at the document when the body has scrolled off screen.
        if node.role(connection) == Some(role::DOCUMENT_WEB) {
            let region = Region {
                page: Some(node.clone()),
                ..Region::default()
            };
            return Some(self.innermost(connection, (node, region), point, deadline));
        }
        Some((node, Region::default()))
    }

    fn innermost(
        &self,
        connection: &BusConnection,
        (outer, region): (AccessibleNode, Region),
        point: (f64, f64),
        deadline: Instant,
    ) -> (AccessibleNode, Region) {
        let outer_role = outer.role(connection).unwrap_or_default();
        // The last child is on top of the other ones.
        for child in outer
            .content_children(connection, outer_role)
            .into_iter()
            .rev()
        {
            if Instant::now() >= deadline || child.application() != outer.application() {
                break;
            }
            let Some(child_role) = child.role(connection) else {
                continue;
            };
            let parent = (&outer, outer_role, outer == self.window);
            let region = region.inside(connection, parent, (&child, child_role));
            let pixel = ComputerRect {
                x: point.0.floor(),
                y: point.1.floor(),
                width: 1.0,
                height: 1.0,
            };
            // Firefox gives no position for the page itself.
            let is_page = child_role == role::DOCUMENT_WEB;
            let holds_point = child.is_showing(connection)
                && self
                    .bounds(connection, &child, &region)
                    .map_or(is_page, |area| click_point(&area, &[&pixel]).is_some());
            if holds_point {
                return self.innermost(connection, (child, region), point, deadline);
            }
        }
        (outer, region)
    }
}

/// The extents of the outer elements of a window, from the outer ones to the inner ones. An element
/// without `can_hold_content` can have no element with the area of the content inside.
fn outer_elements<'a>(
    connection: &'a BusConnection,
    window: &AccessibleNode,
    can_hold_content: impl Fn(Extents) -> bool + 'a,
) -> impl Iterator<Item = Extents> + 'a {
    /// The element is near the window, before the page.
    const MAX_ELEMENTS: usize = 64;
    let mut queue = VecDeque::from([window.clone()]);
    std::iter::from_fn(move || {
        let node = queue.pop_front()?;
        let extents = node.extents(connection, Space::Window);
        if extents.is_some_and(&can_hold_content) {
            queue.extend(node.children(connection).unwrap_or_default());
        }
        Some(extents.unwrap_or_default())
    })
    .take(MAX_ELEMENTS)
}

/// The units of an application whose units are pixels.
fn plain_units(
    connection: &BusConnection,
    window: &AccessibleNode,
    content: &ComputerRect,
) -> Units {
    let size = (content.width as i32, content.height as i32);
    let holds_content = move |(_, _, width, height): Extents| width >= size.0 && height >= size.1;
    let corner = outer_elements(connection, window, holds_content)
        .find(|(_, _, width, height)| (*width, *height) == size)
        .unwrap_or_default();
    Units {
        origin: (
            content.x - f64::from(corner.0),
            content.y - f64::from(corner.1),
        ),
        scale: 1.0,
    }
}

/// The units of an application that draws each unit with more than one pixel, or `None` when no
/// outer element has the shape of the content.
fn scaled_units(
    connection: &BusConnection,
    window: &AccessibleNode,
    content: &ComputerRect,
) -> Option<Units> {
    /// The largest factor that a desktop offers.
    const MAX_SCALE: f64 = 5.0;
    let (content_width, content_height) = (content.width, content.height);
    let scale_of = move |(_, _, width, height): Extents| {
        let scale = content_width / f64::from(width);
        let height = f64::from(height) * scale;
        // The application rounds each side to a complete unit.
        let has_shape = (height - content_height).abs() <= scale;
        (has_shape && scale > 1.0 && scale <= MAX_SCALE).then_some(scale)
    };
    let can_hold_content = move |(_, _, width, height): Extents| {
        f64::from(width) * MAX_SCALE >= content_width
            && f64::from(height) * MAX_SCALE >= content_height
    };
    let found = outer_elements(connection, window, can_hold_content)
        .filter(|(_, _, width, height)| *width > 0 && *height > 0)
        .find_map(|extents| Some((extents, scale_of(extents)?)));
    let ((x, y, ..), scale) = found?;
    Some(Units {
        origin: (
            content.x - f64::from(x) * scale,
            content.y - f64::from(y) * scale,
        ),
        scale,
    })
}
