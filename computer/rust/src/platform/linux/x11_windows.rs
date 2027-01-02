//! The window list of an X11 desktop.
//!
//! The list comes from the X server itself, so it needs no window manager, it is complete, and
//! it also holds the menus that a window manager does not know.

use super::desktop_window::DesktopWindow;
use crate::proto::leapmux::v1::{ComputerRect, ComputerWindow};

/// The instance and the class of the local control indicator.
///
/// The indicator is not in the window list, because it is no application of the desktop.
pub(super) const INDICATOR_CLASS: [&str; 2] = ["leapmux-computer-use", "LeapMux"];

/// One window as the X server describes it.
#[derive(Clone, Debug, Default)]
struct ServerWindow {
    /// The child of the root window. A window manager puts the window of an application into a
    /// frame, which is then this child.
    top_level: u32,
    /// The window of the application.
    id: u32,
    /// The instance and the class of `WM_CLASS`.
    class: Option<(String, String)>,
    title: String,
    pid: Option<u32>,
    /// The name of the process, for a window without a class.
    process: Option<String>,
    transient_for: Option<u32>,
    bounds: ComputerRect,
    content: ComputerRect,
    /// As in `DesktopWindow`.
    input_regions: Vec<Vec<ComputerRect>>,
    visible: bool,
    override_redirect: bool,
    /// The window manager manages the window.
    managed: bool,
}

/// The windows of an X11 desktop in front-to-back order, with the hidden ones at the end.
#[derive(Clone, Debug, Default)]
struct ServerDesktop {
    windows: Vec<ServerWindow>,
    /// The active window of the window manager, and the window with the input focus, with each
    /// window that holds it. The two differ when a window that no window manager controls has the
    /// input focus.
    focus: Vec<u32>,
    /// A window of the window manager, and the name of the program.
    window_manager: Option<(u32, String)>,
    /// The bits of a window ID that do not identify its X client.
    resource_id_mask: u32,
}

/// The application of a window that shows no identity of its own.
#[derive(Clone)]
struct Identity {
    app_id: String,
    app_name: String,
}

impl ServerDesktop {
    fn own_identity(window: &ServerWindow) -> Option<Identity> {
        let (instance, class) = window.class.as_ref()?;
        Some(Identity {
            app_id: format!("{instance}.{class}"),
            app_name: if class.is_empty() { instance } else { class }.clone(),
        })
    }

    fn is_same_client(&self, a: u32, b: u32) -> bool {
        a & !self.resource_id_mask == b & !self.resource_id_mask
    }

    /// Finds the application of `window`. A menu can have no class, so its owner, another window
    /// of the same X client, or another window of the same process identifies it.
    fn identity(&self, window: &ServerWindow) -> Option<Identity> {
        let of_window = |matches: &dyn Fn(&ServerWindow) -> bool| {
            self.windows
                .iter()
                .filter(|other| matches(other))
                .find_map(Self::own_identity)
        };
        Self::own_identity(window)
            .or_else(|| of_window(&|other| window.transient_for == Some(other.id)))
            .or_else(|| of_window(&|other| self.is_same_client(window.id, other.id)))
            .or_else(|| {
                let (id, name) = self.window_manager.as_ref()?;
                (!name.is_empty() && self.is_same_client(window.id, *id)).then(|| Identity {
                    app_id: name.clone(),
                    app_name: name.clone(),
                })
            })
            .or_else(|| of_window(&|other| window.pid.is_some() && window.pid == other.pid))
            .or_else(|| {
                let name = window.process.clone()?;
                Some(Identity {
                    app_id: name.clone(),
                    app_name: name,
                })
            })
    }

    /// Reports whether a window can receive the keyboard input. A frame with the focus counts for
    /// its window. When the frame has tabs, only the one with the focus counts.
    fn has_focus(&self, window: &ServerWindow) -> bool {
        let is_focused = |id| self.focus.contains(&id);
        is_focused(window.id)
            || is_focused(window.top_level)
                && !self
                    .windows
                    .iter()
                    .any(|other| other.top_level == window.top_level && is_focused(other.id))
    }

    /// Identifies the application of each window. The result leaves out the control indicator.
    fn describe(&self, display_id: &str) -> Vec<DesktopWindow> {
        let is_indicator = |window: &ServerWindow| {
            let class = window.class.as_ref();
            class.is_some_and(|(instance, class)| [instance, class] == INDICATOR_CLASS)
        };
        self.windows
            .iter()
            .filter(|window| !is_indicator(window))
            .map(|window| {
                let identity = self.identity(window).unwrap_or_else(|| Identity {
                    app_id: "unknown".into(),
                    app_name: "unknown".into(),
                });
                let info = ComputerWindow {
                    window_id: format!("0x{:08x}", window.id),
                    app_id: identity.app_id,
                    app_name: identity.app_name,
                    pid: window
                        .pid
                        .and_then(|pid| i32::try_from(pid).ok())
                        .unwrap_or(0),
                    title: window.title.clone(),
                    display_id: display_id.into(),
                    bounds: Some(window.bounds),
                    focused: self.has_focus(window),
                    ..Default::default()
                };
                DesktopWindow {
                    info,
                    content: Some(window.content),
                    input_regions: window.input_regions.clone(),
                    visible: window.visible,
                    is_application: window.managed || !window.override_redirect,
                }
            })
            .collect()
    }
}

/// Reads the values of `_NET_ACTIVE_WINDOW`. Xfwm4 adds a timestamp after the window.
fn active_window(values: &[u32]) -> Option<u32> {
    values.first().copied().filter(|window| *window != 0)
}

/// Subtracts the invisible shadow of `_GTK_FRAME_EXTENTS` (left, right, top, bottom) from a
/// window area. Returns `area` unchanged when the property is missing, shorter than four values,
/// or leaves no positive width or height.
fn without_frame_extents(area: ComputerRect, extents: &[u32]) -> ComputerRect {
    let [left, right, top, bottom] = match extents {
        [left, right, top, bottom, ..] => [*left, *right, *top, *bottom].map(f64::from),
        _ => return area,
    };
    let width = area.width - left - right;
    let height = area.height - top - bottom;
    if width <= 0.0 || height <= 0.0 {
        return area;
    }
    ComputerRect {
        x: area.x + left,
        y: area.y + top,
        width,
        height,
    }
}

/// Trims the invisible shadow of `_GTK_FRAME_EXTENTS` from the outer bounds of a window on each
/// edge that coincides with the application window. A window manager frame outside that edge, such
/// as a title bar or border, stays intact.
fn visible_bounds(outer: ComputerRect, raw_content: ComputerRect, extents: &[u32]) -> ComputerRect {
    let [left, right, top, bottom] = match extents {
        [left, right, top, bottom, ..] => [*left, *right, *top, *bottom],
        _ => return outer,
    };
    let outer_right = outer.x + outer.width;
    let outer_bottom = outer.y + outer.height;
    let content_right = raw_content.x + raw_content.width;
    let content_bottom = raw_content.y + raw_content.height;
    let trimmed = [
        if outer.x < raw_content.x { 0 } else { left },
        if outer_right > content_right {
            0
        } else {
            right
        },
        if outer.y < raw_content.y { 0 } else { top },
        if outer_bottom > content_bottom {
            0
        } else {
            bottom
        },
    ];
    without_frame_extents(outer, &trimmed)
}

#[cfg(target_os = "linux")]
pub(super) use reader::WindowReader;

#[cfg(target_os = "linux")]
mod reader {
    use super::{
        active_window, visible_bounds, without_frame_extents, ComputerRect, DesktopWindow,
        ServerDesktop, ServerWindow,
    };
    use crate::platform::linux::desktop_window::process_name;
    use crate::platform::linux::xcb::{
        Extension, GeometryReply, Pending, PropertyReply, TranslateReply, X11Connection,
    };

    /// Atoms of the core protocol.
    const WM_NAME: u32 = 39;
    const WM_CLASS: u32 = 67;
    const WM_TRANSIENT_FOR: u32 = 68;

    const INPUT_OUTPUT: u16 = 1;
    const IS_VIEWABLE: u8 = 2;
    /// A frame holds the window of the application directly, or below one or two containers.
    const MAX_FRAME_DEPTH: usize = 3;
    /// Maximum length of a text property, in units of 4 bytes.
    const MAX_TEXT: u32 = 1024;

    /// Reads the window list of one X server.
    pub(in crate::platform::linux) struct WindowReader {
        wm_state: u32,
        net_wm_name: u32,
        net_wm_pid: u32,
        net_active_window: u32,
        net_client_list: u32,
        net_supporting_wm_check: u32,
        virtual_terminal: u32,
        gtk_frame_extents: u32,
        shape: Option<Extension>,
    }

    /// A child of the root window that has pixels on the screen.
    struct TopLevel {
        id: u32,
        bounds: ComputerRect,
        override_redirect: bool,
        /// The windows of the applications. A frame with tabs has more than one.
        clients: Vec<u32>,
        input_regions: Vec<Vec<ComputerRect>>,
    }

    /// The fixed part of a region of a window. Its areas follow.
    #[repr(C)]
    struct AreasReply {
        header: [u8; 8],
        count: u32,
        pad: [u8; 20],
    }

    impl WindowReader {
        pub(in crate::platform::linux) fn new(connection: &X11Connection) -> Self {
            let [wm_state, net_wm_name, net_wm_pid, net_active_window, net_client_list, net_supporting_wm_check, virtual_terminal, gtk_frame_extents] =
                [
                    "WM_STATE",
                    "_NET_WM_NAME",
                    "_NET_WM_PID",
                    "_NET_ACTIVE_WINDOW",
                    "_NET_CLIENT_LIST",
                    "_NET_SUPPORTING_WM_CHECK",
                    "XFree86_VT",
                    "_GTK_FRAME_EXTENTS",
                ]
                .map(|name| connection.atom(name))
                .map(Pending::value);
            Self {
                wm_state,
                net_wm_name,
                net_wm_pid,
                net_active_window,
                net_client_list,
                net_supporting_wm_check,
                virtual_terminal,
                gtk_frame_extents,
                shape: connection.extension("SHAPE"),
            }
        }

        /// The number of the Linux console that shows the screen. Only a server that owns a
        /// console has one.
        pub(in crate::platform::linux) fn virtual_terminal(
            &self,
            connection: &X11Connection,
        ) -> Option<u32> {
            let reply = connection
                .property(connection.root(), self.virtual_terminal, 1)
                .wait()?;
            reply.values().first().copied()
        }

        /// Returns the windows in front-to-back order, with the hidden ones at the end. `None`
        /// means that the server is lost.
        pub(in crate::platform::linux) fn read(
            &self,
            connection: &X11Connection,
            display_id: &str,
        ) -> Option<Vec<DesktopWindow>> {
            let root = connection.root();
            let clients = connection.property(root, self.net_client_list, 4096);
            let window_manager = connection.property(root, self.net_supporting_wm_check, 1);
            let tree = connection.query_tree(root).wait()?;
            let clients = clients.wait();
            let clients = clients.as_ref().map_or(&[][..], |reply| reply.values());

            let mut top_levels = visible_top_levels(connection, self.shape, tree.children());
            let hidden = self.assign_clients(connection, root, clients, &mut top_levels);
            let focus = self.focus(connection, root);
            for top_level in &mut top_levels {
                // The tab with the focus is the one that the frame shows.
                top_level
                    .clients
                    .sort_by_key(|client| !focus.contains(client));
            }
            let descriptions = top_levels
                .iter()
                .flat_map(|top_level| {
                    let own = top_level.clients.is_empty().then_some(top_level.id);
                    let ids = top_level.clients.iter().copied().chain(own);
                    ids.map(move |id| (Some(top_level), self.describe(connection, id)))
                })
                .chain(
                    hidden
                        .into_iter()
                        .map(|id| (None, self.describe(connection, id))),
                )
                .collect::<Vec<_>>();
            let windows = descriptions
                .into_iter()
                .filter_map(|(top_level, description)| description.wait(top_level))
                .collect();
            let desktop = ServerDesktop {
                windows,
                focus,
                window_manager: window_manager
                    .wait()
                    .and_then(|reply| reply.values().first().copied())
                    .map(|id| {
                        let name = connection.property(id, self.net_wm_name, MAX_TEXT);
                        (id, text(name).unwrap_or_default())
                    }),
                resource_id_mask: connection.resource_id_mask(),
            };
            // A window that closed during the read has no description. A lost server has none
            // for any window.
            (!connection.is_lost()).then(|| desktop.describe(display_id))
        }

        /// Finds the application window of each top-level window. Returns the application windows
        /// that are not on the screen.
        fn assign_clients(
            &self,
            connection: &X11Connection,
            root: u32,
            clients: &[u32],
            top_levels: &mut [TopLevel],
        ) -> Vec<u32> {
            let mut hidden = Vec::new();
            // The list of the window manager needs few requests, because it leads from the
            // application to the frame.
            let mut level: Vec<_> = clients.iter().map(|&client| (client, client)).collect();
            for _ in 0..=MAX_FRAME_DEPTH {
                let requests: Vec<_> = level
                    .iter()
                    .map(|&(client, window)| (client, window, connection.query_tree(window)))
                    .collect();
                level.clear();
                for (client, window, tree) in requests {
                    let Some(tree) = tree.wait() else { continue };
                    if tree.parent() != root {
                        level.push((client, tree.parent()));
                        continue;
                    }
                    match top_levels
                        .iter_mut()
                        .find(|top_level| top_level.id == window)
                    {
                        Some(top_level) => top_level.clients.push(client),
                        None => hidden.push(client),
                    }
                }
            }
            // The list can lack a window that opened a moment ago, and a small window manager
            // has no list.
            let mut level: Vec<_> = (0..top_levels.len())
                .filter(|&index| top_levels[index].clients.is_empty())
                .map(|index| (index, top_levels[index].id))
                .collect();
            for _ in 0..=MAX_FRAME_DEPTH {
                let requests: Vec<_> = level
                    .iter()
                    .map(|&(index, window)| {
                        let state = connection.property(window, self.wm_state, 0);
                        (index, window, state, connection.query_tree(window))
                    })
                    .collect();
                level.clear();
                for (index, window, state, tree) in requests {
                    if state.wait().is_some_and(|state| state.exists()) {
                        top_levels[index].clients.push(window);
                    } else if let Some(tree) = tree.wait() {
                        level.extend(tree.children().iter().map(|&child| (index, child)));
                    }
                }
                level.retain(|&(index, _)| top_levels[index].clients.is_empty());
            }
            hidden
        }

        fn describe<'a>(&self, connection: &'a X11Connection, id: u32) -> Description<'a> {
            Description {
                id,
                class: connection.property(id, WM_CLASS, MAX_TEXT),
                net_name: connection.property(id, self.net_wm_name, MAX_TEXT),
                name: connection.property(id, WM_NAME, MAX_TEXT),
                pid: connection.property(id, self.net_wm_pid, 1),
                transient_for: connection.property(id, WM_TRANSIENT_FOR, 1),
                gtk_frame_extents: connection.property(id, self.gtk_frame_extents, 4),
                geometry: connection.geometry(id),
                position: connection.screen_position(id),
            }
        }

        /// Returns the windows that can receive the keyboard input: the active window of the
        /// window manager, and the window with the input focus. The X server sends the input to
        /// the second one, also when the window manager does not know it.
        fn focus(&self, connection: &X11Connection, root: u32) -> Vec<u32> {
            let active = connection.property(root, self.net_active_window, 1).wait();
            let mut focus: Vec<_> = active
                .and_then(|reply| active_window(reply.values()))
                .into_iter()
                .collect();
            let Some(mut window) = connection.key_receiver() else {
                return focus;
            };
            // The focus can be on a child of the application window.
            while window != root {
                let Some(tree) = connection.query_tree(window).wait() else {
                    break;
                };
                focus.push(window);
                window = tree.parent();
            }
            focus
        }
    }

    /// Requests the two regions that limit where a window receives the pointer: its shape, and
    /// its input region.
    fn input_regions(
        connection: &X11Connection,
        shape: Extension,
        window: u32,
    ) -> [Pending<'_, AreasReply>; 2] {
        const GET_RECTANGLES: u8 = 8;
        const BOUNDING: u8 = 0;
        const INPUT: u8 = 2;
        [BOUNDING, INPUT].map(|kind| {
            let kind = u32::from_ne_bytes([kind, 0, 0, 0]);
            let body = [window, kind].map(u32::to_ne_bytes).concat();
            // SAFETY: `AreasReply` has the layout of this reply.
            unsafe { connection.pending_reply(shape, GET_RECTANGLES, &body) }
        })
    }

    /// Reads a region of a window as areas of the screen. Returns `None` for the region that holds
    /// the complete window.
    fn read_region(
        reply: Pending<'_, AreasReply>,
        geometry: &GeometryReply,
    ) -> Option<Vec<ComputerRect>> {
        let reply = reply.wait()?;
        let border = i32::from(geometry.border_width);
        let (width, height) = (i32::from(geometry.width), i32::from(geometry.height));
        // SAFETY: `count` areas follow the reply.
        let areas: Vec<_> = unsafe { reply.trailing::<[u16; 4]>(reply.count as usize) }
            .iter()
            .map(|&[x, y, width, height]| {
                // The position is signed, and relative to the content of the window.
                let position = [x, y].map(|value| i32::from(value.cast_signed()));
                (position, [i32::from(width), i32::from(height)])
            })
            .collect();
        // The server reports a complete window without its right and its lower border.
        if let [([x, y], [area_width, area_height])] = areas[..] {
            if x <= -border && y <= -border && x + area_width >= width && y + area_height >= height
            {
                return None;
            }
        }
        let left = i32::from(geometry.x) + border;
        let top = i32::from(geometry.y) + border;
        Some(
            areas
                .into_iter()
                .map(|([x, y], [width, height])| ComputerRect {
                    x: f64::from(left + x),
                    y: f64::from(top + y),
                    width: width.into(),
                    height: height.into(),
                })
                .collect(),
        )
    }

    fn visible_top_levels(
        connection: &X11Connection,
        shape: Option<Extension>,
        children: &[u32],
    ) -> Vec<TopLevel> {
        let requests: Vec<_> = children
            .iter()
            .rev()
            .map(|&id| {
                let regions = shape.map(|shape| input_regions(connection, shape, id));
                (
                    id,
                    connection.attributes(id),
                    connection.geometry(id),
                    regions,
                )
            })
            .collect();
        requests
            .into_iter()
            .filter_map(|(id, attributes, geometry, regions)| {
                let (attributes, geometry) = (attributes.wait()?, geometry.wait()?);
                // An input-only window has no pixels.
                (attributes.map_state == IS_VIEWABLE && attributes.class == INPUT_OUTPUT).then(
                    || {
                        let border = 2.0 * f64::from(geometry.border_width);
                        TopLevel {
                            id,
                            bounds: ComputerRect {
                                x: f64::from(geometry.x),
                                y: f64::from(geometry.y),
                                width: f64::from(geometry.width) + border,
                                height: f64::from(geometry.height) + border,
                            },
                            override_redirect: attributes.override_redirect != 0,
                            clients: Vec::new(),
                            input_regions: regions
                                .into_iter()
                                .flatten()
                                .filter_map(|region| read_region(region, &geometry))
                                .collect(),
                        }
                    },
                )
            })
            .collect()
    }

    /// The requests that describe one window.
    struct Description<'a> {
        id: u32,
        class: Pending<'a, PropertyReply>,
        net_name: Pending<'a, PropertyReply>,
        name: Pending<'a, PropertyReply>,
        pid: Pending<'a, PropertyReply>,
        transient_for: Pending<'a, PropertyReply>,
        gtk_frame_extents: Pending<'a, PropertyReply>,
        geometry: Pending<'a, GeometryReply>,
        position: Pending<'a, TranslateReply>,
    }

    impl Description<'_> {
        /// Returns `None` when the window is closed.
        fn wait(self, top_level: Option<&TopLevel>) -> Option<ServerWindow> {
            let first =
                |property: Pending<'_, PropertyReply>| property.wait()?.values().first().copied();
            let (geometry, position) = (self.geometry.wait()?, self.position.wait()?);
            let raw_content = ComputerRect {
                x: f64::from(position.x),
                y: f64::from(position.y),
                width: f64::from(geometry.width),
                height: f64::from(geometry.height),
            };
            let extents = self.gtk_frame_extents.wait();
            let extents = extents.as_ref().map_or(&[][..], |reply| reply.values());
            let content = without_frame_extents(raw_content, extents);
            let outer = top_level.map_or(raw_content, |top_level| top_level.bounds);
            let bounds = visible_bounds(outer, raw_content, extents);
            let class = parse_class(self.class);
            let pid = first(self.pid);
            Some(ServerWindow {
                top_level: top_level.map_or(self.id, |top_level| top_level.id),
                id: self.id,
                process: match (&class, pid) {
                    (None, Some(pid)) => process_name(pid),
                    _ => None,
                },
                class,
                title: text(self.net_name)
                    .or_else(|| text(self.name))
                    .unwrap_or_default(),
                pid,
                transient_for: first(self.transient_for),
                bounds,
                content,
                input_regions: top_level
                    .map_or_default(|top_level| top_level.input_regions.clone()),
                visible: top_level.is_some(),
                override_redirect: top_level.is_some_and(|top_level| top_level.override_redirect),
                managed: top_level.is_none_or(|top_level| !top_level.clients.is_empty()),
            })
        }
    }

    /// Decodes the UTF-8 text of `_NET_WM_NAME`, and the Latin-1 text of an old property.
    fn decode(bytes: &[u8]) -> String {
        std::str::from_utf8(bytes).map_or_else(
            |_| bytes.iter().copied().map(char::from).collect(),
            str::to_owned,
        )
    }

    fn text(property: Pending<'_, PropertyReply>) -> Option<String> {
        let reply = property.wait()?;
        let text = decode(reply.bytes().split(|byte| *byte == 0).next()?);
        (!text.is_empty()).then_some(text)
    }

    fn parse_class(property: Pending<'_, PropertyReply>) -> Option<(String, String)> {
        let reply = property.wait()?;
        let mut parts = reply.bytes().split(|byte| *byte == 0).map(decode);
        let class = (parts.next()?, parts.next().unwrap_or_default());
        (!class.0.is_empty() || !class.1.is_empty()).then_some(class)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const EDITOR: u32 = 0x0020_0001;
    const VAULT: u32 = 0x0040_0001;
    const MANAGER: u32 = 0x0060_0001;

    fn area(x: f64) -> ComputerRect {
        ComputerRect {
            x,
            y: 10.0,
            width: 100.0,
            height: 50.0,
        }
    }

    fn application(id: u32, class: (&str, &str)) -> ServerWindow {
        ServerWindow {
            top_level: id,
            id,
            class: Some((class.0.into(), class.1.into())),
            visible: true,
            managed: true,
            bounds: area(0.0),
            content: area(0.0),
            ..Default::default()
        }
    }

    fn popup(id: u32) -> ServerWindow {
        ServerWindow {
            top_level: id,
            id,
            visible: true,
            override_redirect: true,
            bounds: area(5.0),
            content: area(5.0),
            ..Default::default()
        }
    }

    fn describe(windows: Vec<ServerWindow>) -> Vec<DesktopWindow> {
        ServerDesktop {
            windows,
            focus: vec![VAULT],
            window_manager: Some((MANAGER, "Openbox".into())),
            resource_id_mask: 0x001f_ffff,
        }
        .describe("screen")
    }

    #[test]
    fn the_first_value_of_the_active_window_is_the_window() {
        assert_eq!(active_window(&[0x03a0_0006]), Some(0x03a0_0006));
        // Xfwm4 adds a timestamp.
        assert_eq!(
            active_window(&[0x03a0_0006, 0x04c3_b2a1]),
            Some(0x03a0_0006)
        );
        assert_eq!(active_window(&[0, 0x04c3_b2a1]), None);
        assert_eq!(active_window(&[]), None);
    }

    #[test]
    fn a_class_with_a_space_and_a_title_with_two_spaces_stay_complete() {
        let mut vault = application(VAULT, ("proton pass", "Proton Pass"));
        vault.title = "Vault  two spaces".into();
        vault.pid = Some(7);
        let windows = describe(vec![application(EDITOR, ("notes", "Notes")), vault]);
        let [notes, vault] = &windows[..] else {
            panic!("two windows")
        };
        assert_eq!(vault.info.app_id, "proton pass.Proton Pass");
        assert_eq!(vault.info.app_name, "Proton Pass");
        assert_eq!(vault.info.title, "Vault  two spaces");
        assert_eq!(vault.info.pid, 7);
        assert_eq!(vault.info.window_id, "0x00400001");
        assert!(vault.info.focused && !notes.info.focused);
    }

    #[test]
    fn a_menu_without_a_class_has_the_identity_of_its_application() {
        let mut vault = application(VAULT, ("keepassxc", "KeePassXC"));
        vault.pid = Some(7);
        let mut owned = popup(0x0080_0001);
        owned.transient_for = Some(VAULT);
        let same_client = popup(VAULT + 9);
        let mut same_process = popup(0x00a0_0001);
        same_process.pid = Some(7);
        for menu in [owned, same_client, same_process] {
            let windows = describe(vec![
                menu,
                application(EDITOR, ("notes", "Notes")),
                vault.clone(),
            ]);
            assert_eq!(windows[0].info.app_id, "keepassxc.KeePassXC");
            assert!(!windows[0].is_application);
        }
        let windows = describe(vec![
            popup(EDITOR + 9),
            application(EDITOR, ("notes", "Notes")),
            vault,
        ]);
        assert_eq!(windows[0].info.app_name, "Notes");
    }

    #[test]
    fn only_the_tab_with_the_focus_receives_the_keys() {
        const FRAME: u32 = MANAGER + 1;
        let tab = |id, class| ServerWindow {
            top_level: FRAME,
            ..application(id, class)
        };
        let focused = |focus: &[u32]| -> Vec<String> {
            ServerDesktop {
                windows: vec![
                    tab(EDITOR, ("notes", "Notes")),
                    tab(EDITOR + 9, ("mail", "Mail")),
                    application(VAULT, ("calculator", "Calculator")),
                ],
                focus: focus.to_vec(),
                window_manager: None,
                resource_id_mask: 0x001f_ffff,
            }
            .describe("screen")
            .into_iter()
            .filter(|window| window.info.focused)
            .map(|window| window.info.app_name)
            .collect()
        };
        assert_eq!(focused(&[EDITOR + 9, FRAME]), ["Mail"]);
        // The window manager gave the focus to the frame itself.
        assert_eq!(focused(&[FRAME]), ["Notes", "Mail"]);
        assert_eq!(focused(&[EDITOR, VAULT]), ["Notes", "Calculator"]);
        assert_eq!(focused(&[]), [""; 0]);
    }

    #[test]
    fn the_process_identifies_a_window_without_another_identity() {
        let windows = describe(vec![popup(0x0080_0001)]);
        assert_eq!(windows[0].info.app_id, "unknown");
        let mut known = popup(0x0080_0001);
        known.process = Some("notes".into());
        let windows = describe(vec![known]);
        assert_eq!(windows[0].info.app_id, "notes");
    }

    #[test]
    fn a_window_of_the_window_manager_is_no_application() {
        let windows = describe(vec![popup(MANAGER + 5)]);
        assert!(!windows[0].is_application);
        assert_eq!(windows[0].info.app_id, "Openbox");
    }

    #[test]
    fn the_indicator_is_not_in_the_window_list() {
        let mut indicator = popup(0x0080_0001);
        let [instance, class] = INDICATOR_CLASS.map(str::to_owned);
        indicator.class = Some((instance, class));
        let windows = describe(vec![indicator, application(EDITOR, ("notes", "Notes"))]);
        let listed: Vec<_> = windows
            .iter()
            .map(|window| &*window.info.app_name)
            .collect();
        assert_eq!(listed, ["Notes"]);
    }

    #[test]
    fn gtk_frame_extents_subtracts_shadow_from_content_and_visible_bounds() {
        let raw = ComputerRect {
            x: 35.0,
            y: -2.0,
            width: 1370.0,
            height: 858.0,
        };
        let expected = ComputerRect {
            x: 80.0,
            y: 43.0,
            width: 1280.0,
            height: 768.0,
        };
        assert_eq!(without_frame_extents(raw, &[45, 45, 45, 45]), expected);
        assert_eq!(visible_bounds(raw, raw, &[45, 45, 45, 45]), expected);

        // Maximized windows report zero extents.
        assert_eq!(without_frame_extents(raw, &[0, 0, 0, 0]), raw);
        assert_eq!(visible_bounds(raw, raw, &[0, 0, 0, 0]), raw);

        // 2x scaled client-side decorated window reports extents in device pixels.
        let raw_2x = ComputerRect {
            x: 70.0,
            y: -4.0,
            width: 2740.0,
            height: 1716.0,
        };
        let expected_2x = ComputerRect {
            x: 160.0,
            y: 86.0,
            width: 2560.0,
            height: 1536.0,
        };
        assert_eq!(
            without_frame_extents(raw_2x, &[90, 90, 90, 90]),
            expected_2x
        );
        assert_eq!(
            visible_bounds(raw_2x, raw_2x, &[90, 90, 90, 90]),
            expected_2x
        );

        // Asymmetric shadow.
        assert_eq!(
            without_frame_extents(raw, &[26, 20, 23, 29]),
            ComputerRect {
                x: 61.0,
                y: 21.0,
                width: 1324.0,
                height: 806.0,
            }
        );

        // A WM title bar outside raw_content stays intact in bounds.
        let framed = ComputerRect {
            x: 35.0,
            y: -27.0,
            width: 1370.0,
            height: 883.0,
        };
        assert_eq!(
            visible_bounds(framed, raw, &[45, 45, 45, 45]),
            ComputerRect {
                x: 80.0,
                y: -27.0,
                width: 1280.0,
                height: 838.0,
            }
        );

        // Missing, short, or oversized extents leave the area unchanged.
        assert_eq!(without_frame_extents(raw, &[]), raw);
        assert_eq!(without_frame_extents(raw, &[45, 45, 45]), raw);
        assert_eq!(without_frame_extents(raw, &[700, 700, 45, 45]), raw);
        assert_eq!(without_frame_extents(raw, &[45, 45, 500, 500]), raw);
    }
}
