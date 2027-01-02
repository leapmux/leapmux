//! How the shared rules for the element of an action read and change the desktop of Windows.

use std::time::Duration;

use super::accessibility::{self, UiaHandle, UiaNode};
use super::{send_text, WindowsBackend, MAX_HIT_NODES};
use crate::backend::BackendError;
use crate::inspect::ElementSearch;
use crate::platform::action::{self, Button, KeyPhase, Modifier, PointerKind};
use crate::platform::known_elements::KnownElements;
use crate::platform::target::{Cover, Desktop, NativeElement, NoState};
use crate::proto::leapmux::v1::{ComputerDisplay, ComputerFindQuery, ComputerRect, ComputerWindow};
use crate::runner::Meanwhile;
use crate::session::InputPermit;
use crate::shots::Element;

impl NativeElement for UiaNode {
    type Handle = UiaHandle;

    fn handle(&self) -> Option<&UiaHandle> {
        self.handle.as_ref()
    }

    fn application(&self) -> &str {
        self.exe_name.as_deref().unwrap_or_default()
    }

    fn role(&self) -> &str {
        &self.control_type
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
        self.is_password || ["Edit", "Document", "ComboBox"].contains(&self.control_type.as_str())
    }

    fn is_password(&self) -> bool {
        self.is_password
    }

    fn has_several_lines(&self) -> bool {
        self.has_several_lines
    }

    fn needs_keys(&self) -> bool {
        self.is_web && self.has_several_lines && self.takes_text()
    }
}

// Windows sends UTF-16 units. Stop counting once the text exceeds the
// short-input limit, even for a large paste.
fn short_line(text: &str) -> bool {
    text.encode_utf16().nth(256).is_none() && !text.contains(['\r', '\n'])
}

/// The desktop during one action of a session.
pub(super) struct ActionDesktop<'a, 'm> {
    pub(super) used_value_pattern: bool,
    pub(super) backend: &'a mut WindowsBackend,
    pub(super) tab_id: &'a str,
    pub(super) generation: u64,
    pub(super) display: &'a ComputerDisplay,
    pub(super) meanwhile: &'a mut Meanwhile<'m>,
}

/// What a test replaces.
impl WindowsBackend {
    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            reason = "only a test desktop is a part of the backend"
        )
    )]
    fn read_element(&self, handle: &UiaHandle) -> Result<UiaNode, NoState> {
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.read(handle);
        }
        handle.read()
    }

    /// Presses a button without the pointer.
    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            clippy::needless_pass_by_ref_mut,
            reason = "only a test desktop is a part of the backend"
        )
    )]
    pub(super) fn invoke(&mut self, permit: &InputPermit, handle: &UiaHandle) -> bool {
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.act(handle, None);
        }
        handle.invoke(permit)
    }
}

impl Desktop for ActionDesktop<'_, '_> {
    fn calendar(&self, field: &UiaHandle) -> crate::platform::calendar::Field<UiaHandle> {
        field.calendar()
    }
    fn press_part(&mut self, permit: &InputPermit, key: &str) -> Result<(), BackendError> {
        let host = self.backend.host_input();
        let session = self.backend.session_mut(self.tab_id)?;
        let mut input = session.pressed.input(permit, host);
        let sent = input.key_action(KeyPhase::Press, key, Vec::new());
        action::require_dispatched(permit, sent)
    }

    fn reveal(&self, permit: &InputPermit, handle: &UiaHandle) -> bool {
        handle.reveal(permit)
    }

    type Element = UiaNode;

    fn sleep(&mut self, time: Duration) {
        #[cfg(test)]
        self.backend.change_test_authority();
        self.meanwhile.sleep(self.backend, time);
    }

    fn known(&self) -> &KnownElements<UiaHandle> {
        &self.backend.sessions[self.tab_id].elements
    }

    fn read(&self, handle: &UiaHandle) -> Result<UiaNode, NoState> {
        self.backend.read_element(handle)
    }

    fn last_state(&self, handle: &UiaHandle, expected: &Element) -> UiaNode {
        UiaNode {
            handle: Some(handle.clone()),
            exe_name: Some(expected.app_id.clone()),
            control_type: expected.role.clone(),
            name: expected.name.clone(),
            bounds: expected.bounds,
            window: self.window_of(handle, expected),
            ..Default::default()
        }
    }

    fn similar(&mut self, handle: &UiaHandle, expected: &Element) -> Vec<UiaNode> {
        let search = ElementSearch::find(&ComputerFindQuery {
            text: expected.name.clone(),
            role: expected.role.clone(),
            limit: u32::MAX,
            ..Default::default()
        });
        let found =
            self.window_of(handle, expected)
                .zip(search.ok())
                .and_then(|(window, search)| {
                    let nodes = self.backend.uia_nodes(&window, &search, self.meanwhile);
                    nodes.ok()
                });
        found.map_or_default(|found| found.nodes)
    }

    fn click_point(&self, element: &UiaNode) -> Option<(f64, f64)> {
        let window = element.window.as_ref();
        accessibility::element_from_node(element.clone(), window, self.display).click_point
    }

    fn cover(&self, point: (f64, f64), element: &UiaNode) -> Option<Cover> {
        let own = element.window.as_ref()?;
        let Some(top) = self.backend.window_at(point) else {
            return Some(Cover::Nothing);
        };
        if top.window_id == own.window_id {
            return None;
        }
        // An application can have several windows with a title. One without a title can be an open
        // list, a menu, or a tooltip, which lets each click through.
        if top.pid != own.pid || !top.title.is_empty() {
            return Some(Cover::Window(top));
        }
        let hit = self.backend.uia_hit(point, MAX_HIT_NODES);
        let is_free = hit.iter().any(|layer| {
            layer.control_type == "ToolTip"
                || layer.handle.is_some() && layer.handle == element.handle
        });
        (!is_free).then_some(Cover::List)
    }

    fn set_value(&mut self, permit: &InputPermit, handle: &UiaHandle, text: &str) -> bool {
        // ValuePattern can echo the new text while the application still
        // uses the old value. Prefer keyboard input for ordinary short fills.
        #[cfg(test)]
        if !self.backend.live_os {
            self.used_value_pattern = (!short_line(text)
                || self.backend.test_desktop.cannot_take_keys)
                && self.backend.test_desktop.act(handle, Some(text));
            return self.used_value_pattern;
        }
        self.used_value_pattern =
            (!short_line(text) || handle.cannot_take_keys()) && handle.set_value(permit, text);
        self.used_value_pattern
    }

    fn set_focus(&mut self, permit: &InputPermit, element: &UiaNode) -> bool {
        let focused = self.backend.focused_window();
        let is_active = focused.zip(element.window.as_ref()).is_some_and(
            |(focused, window): (ComputerWindow, _)| focused.window_id == window.window_id,
        );
        let Some(handle) = element.handle.as_ref().filter(|_| is_active) else {
            return false;
        };
        #[cfg(test)]
        if !self.backend.live_os {
            return self.backend.test_desktop.focus == handle.position();
        }
        handle.set_focus(permit)
    }

    fn has_focus(&self, handle: &UiaHandle) -> bool {
        #[cfg(test)]
        if !self.backend.live_os {
            return self.backend.test_desktop.focus == handle.position();
        }
        let focused = accessibility::focused_element().and_then(|element| element.handle);
        focused.is_some_and(|focused| focused.is_inside(handle))
    }

    fn shown_text(&self, handle: &UiaHandle) -> std::task::Poll<Option<String>> {
        std::task::Poll::Ready(
            self.read(handle)
                .ok()
                .and_then(|field| (field.has_value && !field.is_password).then_some(field.value)),
        )
    }

    fn click(&mut self, permit: &InputPermit, point: (f64, f64)) -> Result<(), BackendError> {
        let host = self.backend.host_input();
        let session = self.backend.session_mut(self.tab_id)?;
        let mut input = session.pressed.input(permit, host);
        let click = PointerKind::Click(1);
        let is_sent = input.pointer_action(click, point, None, Button::Left, Vec::new());
        action::require_dispatched(permit, is_sent)
    }

    fn replace_text(&mut self, element: &Self::Element, text: &str) -> Result<(), BackendError> {
        let handle = element.handle().ok_or_else(action::unavailable)?;
        let is_win32_edit = handle.is_win32_edit();
        if !self.has_focus(handle) {
            return Err(action::takes_no_focus());
        }
        // The separate desktop of Windows can open while LeapMux waits for the focus.
        let session = self
            .backend
            .require_authorized(self.tab_id, self.generation)?;
        let permit = &session.core.authorize_input(self.generation)?;
        let host = self.backend.host_input();
        #[cfg(test)]
        self.backend.test_desktop.typed.push(text.into());
        let session = self
            .backend
            .sessions
            .get_mut(self.tab_id)
            .expect("authorized session exists");
        let mut input = session.pressed.input(permit, host);
        let is_selected = if is_win32_edit {
            input.key_action(KeyPhase::Press, "Home", vec![Modifier::Control])
                && input.key_action(
                    KeyPhase::Press,
                    "End",
                    vec![Modifier::Control, Modifier::Shift],
                )
        } else {
            input.key_action(KeyPhase::Press, "a", vec![Modifier::Control])
        };
        action::require_dispatched(permit, is_selected)?;
        let is_sent = if text.is_empty() {
            input.key_action(KeyPhase::Press, "Delete", Vec::new())
        } else {
            // A long stream of keys may still be in the input queue when
            // verification reads the field. Never paste a password.
            let paste = !element.is_password
                && (text.encode_utf16().nth(32).is_some() || text.contains('\n'));
            send_text(&mut input, &mut self.backend.clipboard, text, paste)?
        };
        action::require_dispatched(permit, is_sent)
    }
}

impl ActionDesktop<'_, '_> {
    /// Finds the window of an element that gives none: the one that showed it, or another one of its
    /// application, the one with the focus first.
    fn window_of(&self, handle: &UiaHandle, expected: &Element) -> Option<ComputerWindow> {
        let displays = std::slice::from_ref(self.display);
        let focused = self.backend.focused_window().into_iter();
        let windows: Vec<_> = focused
            .chain(self.backend.titled_windows(displays))
            .collect();
        let last = windows
            .iter()
            .find(|window| window.window_id == handle.window_id());
        last.or_else(|| {
            windows
                .iter()
                .find(|window| window.app_id == expected.app_id)
        })
        .cloned()
    }
}
