//! How the shared rules for the element of an action read and change the desktop of macOS.

use std::time::{Duration, Instant};

use super::accessibility::{self, AxHandle, MacAxElement};
use super::desktop_window::{covers, DesktopWindow};
use super::input::{self, Clicks};
use super::keyboard::KeyboardLayout;
use super::{companion_pid, MacosBackend, HIT_SEARCH_LIMIT, MAX_HIT_ELEMENTS};
use crate::backend::BackendError;
use crate::inspect::ElementSearch;
use crate::platform::action::{self, Button, KeyPhase, Modifier, PointerKind};
use crate::platform::known_elements::KnownElements;
use crate::platform::target::{is_same_area, Cover, Desktop, NativeElement, NoState};
use crate::proto::leapmux::v1::{ComputerFindQuery, ComputerRect, ComputerWindow};
use crate::runner::Meanwhile;
use crate::session::InputPermit;
use crate::shots::Element;

impl NativeElement for MacAxElement {
    type Handle = AxHandle;

    fn handle(&self) -> Option<&AxHandle> {
        self.handle.as_ref()
    }

    fn application(&self) -> &str {
        &self.app_id
    }

    fn role(&self) -> &str {
        &self.role
    }

    fn name(&self) -> &str {
        &self.title
    }

    fn bounds(&self) -> ComputerRect {
        self.bounds
    }

    fn is_in_row(&self) -> bool {
        self.is_in_row
    }

    fn takes_text(&self) -> bool {
        const FIELDS: [&str; 4] = ["AXTextField", "AXTextArea", "AXComboBox", "AXSearchField"];
        FIELDS.contains(&self.role.as_str()) || self.is_password_field()
    }

    fn has_several_lines(&self) -> bool {
        self.role == "AXTextArea"
    }

    /// WebKit gives a new value to the field that has the focus, which can be another one, and
    /// reports a success: `AccessibilityRenderObject::setValue`.
    fn needs_keys(&self) -> bool {
        let is_web_editor =
            self.has_several_lines() && accessibility::tree_attribute(&self.app_id).is_some();
        let is_remote = self.handle.as_ref().is_some_and(AxHandle::is_remote);
        is_web_editor || (self.in_web_area || is_remote) && self.takes_text()
    }

    fn is_password(&self) -> bool {
        self.is_password_field()
    }
}

/// The window list says where a window is, and the application says which one shows the element. The
/// two have only the area and the title in common.
fn window_of<'a>(
    windows: &'a [DesktopWindow],
    element: &MacAxElement,
) -> Option<&'a DesktopWindow> {
    let mut candidates = windows.iter().filter(|window| {
        let area = window.info.bounds.unwrap_or_default();
        window.info.pid == element.pid
            && window.is_ordinary()
            && element.window.width > 0.0
            && is_same_area(&area, &element.window)
    });
    let first = candidates.clone().next();
    candidates
        .find(|window| window.info.title == element.window_title)
        .or(first)
}

/// The desktop during one action of a session.
pub(super) struct ActionDesktop<'a, 'm> {
    pub(super) backend: &'a mut MacosBackend,
    pub(super) tab_id: &'a str,
    pub(super) generation: u64,
    pub(super) windows: &'a [DesktopWindow],
    pub(super) meanwhile: &'a mut Meanwhile<'m>,
}

/// What a test replaces.
impl MacosBackend {
    /// Applies the state that a test gave for the next poll during a request.
    #[cfg(test)]
    pub(super) fn change_test_authority(&mut self) {
        if let Some(changed) = self.test_desktop.authority_during_wait.take() {
            self.test_authority_override = Some(changed);
        }
    }

    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            reason = "Only a test build reads a synthetic desktop"
        )
    )]
    fn read_element(&self, handle: &AxHandle) -> Result<MacAxElement, NoState> {
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.read(handle);
        }
        handle.read()
    }

    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            reason = "Only a test build reads a synthetic desktop"
        )
    )]
    fn page_at(&self, point: (f64, f64), app_pid: i32) -> Option<String> {
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.page_addresses[1].map(Into::into);
        }
        accessibility::page_at(point, app_pid)
    }

    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            reason = "Only a test build reads a synthetic desktop"
        )
    )]
    fn page_of(&self, handle: &AxHandle) -> Result<Option<String>, NoState> {
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.page();
        }
        handle.page()
    }

    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            reason = "Only a test build reads a synthetic desktop"
        )
    )]
    fn element_has_focus(&self, handle: &AxHandle) -> bool {
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.has_focus(handle);
        }
        handle.has_focus()
    }

    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            clippy::needless_pass_by_ref_mut,
            reason = "Only a test build changes a synthetic desktop"
        )
    )]
    fn set_element_value(&mut self, permit: &InputPermit, handle: &AxHandle, text: &str) -> bool {
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.set_value(handle, text);
        }
        handle.set_value(permit, text)
    }

    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            clippy::needless_pass_by_ref_mut,
            reason = "Only a test build changes a synthetic desktop"
        )
    )]
    fn set_element_focus(&mut self, permit: &InputPermit, handle: &AxHandle) -> bool {
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.set_focus(handle);
        }
        handle.set_focus(permit)
    }

    /// Types a text at the place of the focus. Returns false when macOS did not take it.
    ///
    /// # Errors
    /// Returns the reason when the permit ended before the end of the text.
    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            clippy::needless_pass_by_ref_mut,
            reason = "Only a test build changes a synthetic desktop"
        )
    )]
    pub(super) fn type_text(
        &mut self,
        permit: &InputPermit,
        text: &str,
    ) -> Result<bool, BackendError> {
        #[cfg(test)]
        if !self.live_os {
            self.test_desktop.type_text(text);
            return Ok(true);
        }
        input::post_text_smart(permit, text)
    }
}

impl ActionDesktop<'_, '_> {
    /// The hit test searches a whole application. A widget behind a document can belong to
    /// the same process as a transparent panel in front of it.
    fn hit_is_behind(&self, index: usize, hit: &MacAxElement) -> bool {
        let window = &self.windows[index].info;
        let matches = |other: &ComputerWindow| {
            other.pid == window.pid
                && other
                    .bounds
                    .is_some_and(|area| is_same_area(&area, &hit.window))
        };
        hit.window.width > 0.0
            && !matches(window)
            && self.windows[index + 1..]
                .iter()
                .any(|other| matches(&other.info))
    }

    /// An overlay of the Dock can cover the display and be empty at most points.
    fn shows_element(&self, point: (f64, f64), index: usize) -> bool {
        let pid = self.windows[index].info.pid;
        let Some(top) = self.backend.hit(point, pid, 1).into_iter().next() else {
            return false;
        };
        if !top.covers(point) || top.role == "AXWindow" {
            return false;
        }
        let hit = top
            .handle
            .as_ref()
            .and_then(|handle| self.read(handle).ok());
        hit.is_none_or(|hit| !self.hit_is_behind(index, &hit))
    }

    /// Reports whether a list, menu or panel of the same application gets the click.
    fn is_below_layer(&self, point: (f64, f64), element: &MacAxElement, index: usize) -> bool {
        const LISTS: [&str; 4] = ["AXMenu", "AXList", "AXTable", "AXOutline"];
        let hit = self.backend.hit(point, element.pid, MAX_HIT_ELEMENTS);
        let Some(top) = hit.first() else {
            return false;
        };
        // A tooltip lets each click through.
        let is_free = |layer: &MacAxElement| {
            layer.role == "AXHelpTag" || layer.handle.is_some() && layer.handle == element.handle
        };
        if hit.iter().any(is_free) {
            return false;
        }
        let window = top.handle.as_ref().and_then(|top| self.read(top).ok());
        if window
            .as_ref()
            .is_some_and(|hit| self.hit_is_behind(index, hit))
        {
            return false;
        }
        hit.iter().any(|layer| LISTS.contains(&layer.role.as_str()))
            || window.is_some_and(|top| {
                element.window.width > 0.0
                    && top.window.width > 0.0
                    && !is_same_area(&top.window, &element.window)
            })
    }

    /// Reports whether an element is on a web page that the application does not show any more. Safari
    /// keeps a page that the user left, for the button Back, and its elements can still give their
    /// old place.
    ///
    /// The addresses tell it, because the same page always has the same one. Without an address, the
    /// element counts as shown.
    fn is_on_left_page(&self, point: (f64, f64), element: &MacAxElement) -> bool {
        let Some(handle) = element
            .handle
            .as_ref()
            .filter(|handle| element.in_web_area || handle.is_remote())
        else {
            return false;
        };
        let Some(shown) = self.backend.page_at(point, handle.app_pid()) else {
            return false;
        };
        match self.backend.page_of(handle) {
            Ok(own) => own.is_some_and(|own| own != shown),
            // The page that the application shows answers, so this element is on another one. macOS
            // can suspend the process of a page that the user left.
            Err(NoState::Gone | NoState::Silent) => true,
        }
    }

    /// Returns the window or the list that gets a click in place of an element.
    fn window_above(&self, point: (f64, f64), element: &MacAxElement) -> Option<Cover> {
        let started = Instant::now();
        let own = window_of(self.windows, element);
        // The desktop of the Finder has no window of its own.
        let mut is_absent = element.window.width > 0.0;
        for (index, window) in self.windows.iter().enumerate() {
            let info = &window.info;
            // The control indicator covers the display, and lets each click through.
            if info.pid == companion_pid() || !covers(info, point) {
                continue;
            }
            if own == Some(window) || started.elapsed() >= HIT_SEARCH_LIMIT {
                return None;
            }
            if info.pid == element.pid {
                is_absent = false;
                // An application can have several documents. A window without a title, or above the
                // ordinary ones, can be a list, a tooltip, or the window of the element itself.
                let is_document = window.is_ordinary() && !info.title.is_empty() && own.is_some();
                if is_document || self.is_below_layer(point, element, index) {
                    return Some(if info.title.is_empty() {
                        Cover::List
                    } else {
                        Cover::Window(info.clone())
                    });
                }
                // LeapMux cannot identify the window of an item in an open menu, of some popovers, and
                // of an application that does not answer. The first window of the application then
                // ends the search, because each later window is behind it.
                own?;
            } else if window.is_ordinary() || self.shows_element(point, index) {
                return Some(Cover::Window(info.clone()));
            }
        }
        is_absent.then_some(Cover::Nothing)
    }

    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            reason = "Only tests supply a synthetic selection"
        )
    )]
    fn selection_matches(&self, field: &AxHandle, length: usize) -> Option<bool> {
        #[cfg(test)]
        if !self.backend.live_os {
            return self
                .backend
                .test_desktop
                .selection_length
                .map(|n| n == length);
        }
        field.all_selected(length)
    }

    fn select_web_text(
        &mut self,
        permit: &InputPermit,
        field: &AxHandle,
        length: usize,
    ) -> Result<(), BackendError> {
        let wait = |desktop: &mut Self| {
            let mut selected = None;
            crate::platform::target::wait_until(
                desktop,
                permit,
                Duration::from_millis(500),
                |desktop| {
                    selected = desktop.selection_matches(field, length);
                    selected != Some(false)
                },
            )?;
            Ok::<_, BackendError>(selected)
        };
        permit.check()?;
        let accepted = !self.backend.live_os || field.select_all(permit, length);
        if !accepted || wait(self)? != Some(true) {
            permit.check()?;
            if !self.has_focus(field) {
                return Err(action::takes_no_focus());
            }
            self.press(permit, "a", &[Modifier::Meta])?;
            if wait(self)? == Some(false) {
                return Err(BackendError::failed_precondition(
                    crate::proto::leapmux::v1::RpcErrorReason::Unspecified,
                    "LeapMux could not select the old text. Check the field and select its text before using type",
                ));
            }
        }
        Ok(())
    }

    fn press(
        &mut self,
        permit: &InputPermit,
        key: &str,
        modifiers: &[Modifier],
    ) -> Result<(), BackendError> {
        let backend = &mut *self.backend;
        let layout = backend.live_os.then(KeyboardLayout::active).flatten();
        let session = backend
            .sessions
            .get_mut(self.tab_id)
            .expect("authorized session exists");
        let sender = (&backend.send_input, permit);
        let is_sent = session.send_key(sender, layout.as_ref(), KeyPhase::Press, key, modifiers)?;
        action::require_dispatched(permit, is_sent)
    }
}

impl Desktop for ActionDesktop<'_, '_> {
    fn calendar(&self, field: &AxHandle) -> crate::platform::calendar::Field<AxHandle> {
        let mut result = field.calendar();
        if let Ok(node) = self.read(field) {
            result.segmented |= [node.role, node.subrole].iter().any(|r| {
                matches!(
                    r.as_str(),
                    "AXDateField" | "AXTimeField" | "AXDateTimeArea" | "AXDatePicker"
                )
            });
        }
        result
    }
    fn press_part(&mut self, permit: &InputPermit, key: &str) -> Result<(), BackendError> {
        self.press(permit, key, &[])
    }

    fn reveal(&self, permit: &InputPermit, handle: &AxHandle) -> bool {
        handle.reveal(permit)
    }

    type Element = MacAxElement;

    fn sleep(&mut self, time: Duration) {
        #[cfg(test)]
        self.backend.change_test_authority();
        self.meanwhile.sleep(self.backend, time);
    }

    fn known(&self) -> &KnownElements<AxHandle> {
        &self.backend.sessions[self.tab_id].elements
    }

    fn read(&self, handle: &AxHandle) -> Result<MacAxElement, NoState> {
        self.backend.read_element(handle)
    }

    fn last_state(&self, handle: &AxHandle, expected: &Element) -> MacAxElement {
        MacAxElement {
            handle: Some(handle.clone()),
            pid: handle.app_pid(),
            app_id: expected.app_id.clone(),
            app_name: expected.app_name.clone(),
            role: expected.role.clone(),
            title: expected.name.clone(),
            bounds: expected.bounds,
            ..Default::default()
        }
    }

    fn similar(&mut self, handle: &AxHandle, expected: &Element) -> Vec<MacAxElement> {
        let search = ElementSearch::find(&ComputerFindQuery {
            text: expected.name.clone(),
            role: expected.role.clone(),
            limit: u32::MAX,
            ..Default::default()
        });
        search.ok().map_or_default(|search| {
            let pid = handle.app_pid();
            let found = self.backend.current_elements(pid, &search, self.meanwhile);
            found.elements
        })
    }

    fn click_point(&self, element: &MacAxElement) -> Option<(f64, f64)> {
        let displays = self.backend.current_displays();
        element.clone().into_element(&displays).click_point
    }

    fn cover(&self, point: (f64, f64), element: &MacAxElement) -> Option<Cover> {
        self.window_above(point, element).or_else(|| {
            self.is_on_left_page(point, element)
                .then_some(Cover::Nothing)
        })
    }

    fn set_value(&mut self, permit: &InputPermit, handle: &AxHandle, text: &str) -> bool {
        self.backend.set_element_value(permit, handle, text)
    }

    fn set_focus(&mut self, permit: &InputPermit, element: &MacAxElement) -> bool {
        let active = self.backend.current_authority_snapshot().frontmost_pid;
        let handle = element.handle.as_ref().filter(|_| active == element.pid);
        handle.is_some_and(|handle| self.backend.set_element_focus(permit, handle))
    }

    fn has_focus(&self, handle: &AxHandle) -> bool {
        self.backend.element_has_focus(handle)
    }

    fn shown_text(&self, handle: &AxHandle) -> std::task::Poll<Option<String>> {
        std::task::Poll::Ready(self.read(handle).ok().and_then(|field| {
            (field.has_value && !field.is_password_field()).then_some(field.value)
        }))
    }

    fn click(&mut self, permit: &InputPermit, point: (f64, f64)) -> Result<(), BackendError> {
        let backend = &mut *self.backend;
        let session = backend
            .sessions
            .get_mut(self.tab_id)
            .expect("authorized session exists");
        let mut input = session.input(&backend.send_input, permit, 0, None);
        input.port.clicks = Clicks::OfAction(0);
        let click = PointerKind::Click(1);
        let is_sent = input.pointer_action(click, point, None, Button::Left, Vec::new());
        action::require_dispatched(permit, is_sent)
    }

    fn replace_text(&mut self, element: &MacAxElement, text: &str) -> Result<(), BackendError> {
        // Another user can sign in while LeapMux waits for the focus.
        self.backend.require_desktop(self.tab_id, self.generation)?;
        let core = &self.backend.sessions[self.tab_id].core;
        let permit = &core.authorize_input(self.generation)?;
        // Safari can process Command+A after the text that follows it. Select the old
        // value directly and verify the selection before sending anything to the page.
        if element.in_web_area {
            let field = element.handle().ok_or_else(action::unavailable)?;
            // A focus handler can reformat a number or add a mask to an empty field.
            let current = self.read(field).map_err(|_| action::unavailable())?;
            permit.check()?;
            if !self.has_focus(field) {
                return Err(action::takes_no_focus());
            }
            let hidden_editor = current.has_several_lines()
                && current.value.is_empty()
                && accessibility::tree_attribute(&current.app_id).is_some();
            if !current.has_value || hidden_editor {
                self.press(permit, "a", &[Modifier::Meta])?;
            } else if !current.value.is_empty() {
                self.select_web_text(permit, field, current.value.encode_utf16().count())?;
            } else if text.is_empty() {
                return Ok(());
            }
            if !self.has_focus(field) {
                return Err(action::takes_no_focus());
            }
        } else {
            self.press(permit, "a", &[Modifier::Meta])?;
        }
        if text.is_empty() {
            return self.press(permit, "Backspace", &[]);
        }
        let is_typed = self.backend.type_text(permit, text)?;
        action::require_dispatched(permit, is_typed)
    }
}

#[cfg(test)]
mod tests {
    use std::slice;
    use std::time::Duration;

    use super::super::accessibility::ElementAction;
    use super::super::input::InputEvent;
    use super::super::test_desktop::{Call, TestDesktop};
    use super::super::tests::{act, authorized, by_ref, element, inspect, start, EDITOR};
    use super::*;
    use crate::backend::{Execution, PlatformBackend as _};
    use crate::diff::RgbaFrame;
    use crate::inspect::samples::refs;
    use crate::platform::action::samples::{self, at};
    use crate::platform::macos::permissions::SessionAuthoritySnapshot;
    use crate::proto::leapmux::computer_ipc::v1::ExecuteActionRequest;
    use crate::proto::leapmux::v1::{
        ComputerAction, ComputerActionEffect, ComputerActionEffectStatus, RpcErrorReason,
    };
    use crate::runner::samples::{polled_each, Served as _};

    const MAIL: i32 = 43;
    const PAGE: i32 = 44;

    /// A window with the button "Send", the field "Subject" and the area "Text", and their refs.
    fn editor() -> (MacosBackend, [String; 3]) {
        editor_with(vec![
            element("AXButton", "Send", 40.0),
            element("AXTextField", "Subject", 80.0),
            element("AXTextArea", "Text", 120.0),
        ])
    }

    fn editor_with<const N: usize>(elements: Vec<MacAxElement>) -> (MacosBackend, [String; N]) {
        let mut backend = MacosBackend::new_isolated_for_test(SessionAuthoritySnapshot {
            frontmost_pid: EDITOR,
            ..authorized("Editor")
        });
        start(&mut backend, None);
        let desktop = &mut backend.test_desktop;
        desktop.open_window(EDITOR, "Editor", 0);
        desktop.activate_app(EDITOR, "", "Editor");
        // The indicator is in front of each window.
        desktop.show_indicator();
        desktop.snapshot.elements = elements;
        let reply = inspect(&mut backend, "snapshot", "", false).unwrap();
        (backend, refs(&reply).try_into().unwrap())
    }

    /// Returns where a click on a ref arrives.
    fn click(backend: &mut MacosBackend, ref_id: &str) -> Result<(f64, f64), String> {
        let reply = act(backend, by_ref("click", ref_id));
        let sent = backend.test_desktop.take_input();
        let point = reply.map_err(|error| {
            assert_eq!(sent, []);
            error.message
        })?;
        let (expected, events) = (point.pointer.unwrap(), sent.len());
        assert_eq!(events, 2);
        let InputEvent::Mouse { point, .. } = sent[0] else {
            panic!("{sent:?}");
        };
        assert_eq!(point, (expected.x, expected.y));
        Ok(point)
    }

    fn change(desktop: &mut TestDesktop, position: usize, title: &str, y: f64) {
        let old = desktop.snapshot.elements[position].clone();
        desktop.snapshot.elements[position] = MacAxElement {
            value: old.value.clone(),
            ..element(&old.role, title, y)
        };
    }

    #[test]
    fn a_field_of_a_web_page_can_need_the_keys() {
        let field = |app_id: &str, role: &str| MacAxElement {
            app_id: app_id.into(),
            ..element(role, "", 120.0)
        };
        for (app_id, role, expected) in [
            ("com.microsoft.VSCode", "AXTextArea", true),
            ("com.google.Chrome", "AXTextArea", true),
            ("com.google.Chrome", "AXTextField", false),
            ("com.apple.TextEdit", "AXTextArea", false),
        ] {
            assert_eq!(
                field(app_id, role).needs_keys(),
                expected,
                "{app_id}, {role}"
            );
        }
        // A field of a page in Safari.
        for (role, expected) in [("AXTextField", true), ("AXSlider", false)] {
            let in_page = MacAxElement {
                handle: Some(AxHandle::synthetic(0, EDITOR, true)),
                ..field("com.apple.Safari", role)
            };
            assert_eq!(in_page.needs_keys(), expected, "{role}");
        }
        let takes_text = |role| field("", role).takes_text();
        assert!(takes_text("AXComboBox") && takes_text("AXSecureTextField"));
        assert!(!takes_text("AXButton") && !takes_text("AXSlider"));
    }

    #[test]
    fn a_layer_inside_the_same_window_prevents_no_action() {
        let (mut backend, [button, field, _]) = editor();
        // A page draws its text in another element above the field.
        let mut layer = element("AXGroup", "", 0.0);
        layer.bounds.height = 900.0;
        backend.test_desktop.snapshot.elements.push(layer);
        assert_eq!(click(&mut backend, &button), Ok((50.0, 50.0)));
        for kind in ["mouse_down", "mouse_up", "drag"] {
            act(&mut backend, by_ref(kind, &button)).unwrap();
        }
        let to_field = samples::drag(at(20.0, 300.0), samples::by_ref(&field));
        let end = act(&mut backend, to_field).unwrap().pointer.unwrap();
        assert_eq!((end.x, end.y), (50.0, 90.0));
        act(&mut backend, by_ref("fill", &field)).unwrap();
        assert_eq!(
            backend.test_desktop.element_actions,
            [ElementAction::SetValue("Subject".into(), "new text".into())]
        );
    }

    /// WebKit draws each page in a process of its own, and the window belongs to the application.
    #[test]
    fn a_ref_of_a_page_works_in_the_window_of_its_application() {
        let page = |with_id: bool| {
            let (mut backend, [button, field, _]) = editor();
            let desktop = &mut backend.test_desktop;
            desktop.page_process = Some(PAGE);
            if with_id {
                // An application without a bundle ID has an empty ID only in its elements.
                desktop.windows[1].info.app_id = "/opt/editor".into();
            }
            (backend, button, field)
        };
        for with_id in [false, true] {
            let (mut backend, button, field) = page(with_id);
            assert_eq!(click(&mut backend, &button), Ok((50.0, 50.0)));
            let drag = samples::drag(samples::by_ref(&button), samples::by_ref(&field));
            act(&mut backend, drag).unwrap();
            backend.test_desktop.take_input();
            // A window of another application still covers it.
            backend.test_desktop.open_window(MAIL, "Mail", 0);
            assert!(click(&mut backend, &button).unwrap_err().contains("Mail"));
            backend.test_desktop.windows.remove(0);
            // The page draws its button again.
            backend.test_desktop.gone = vec![0];
            let elements = &mut backend.test_desktop.snapshot.elements;
            elements.push(element("AXButton", "Send", 340.0));
            assert_eq!(click(&mut backend, &button), Ok((50.0, 350.0)));
            backend.test_desktop.is_hung = true;
            assert_eq!(click(&mut backend, &field), Ok((50.0, 90.0)));
        }
    }

    /// Safari keeps a page that the user left, and its elements still give their old place.
    #[test]
    fn a_ref_of_a_page_that_the_user_left_never_reaches_the_new_page() {
        const OLD: Option<&str> = Some("https://old.example/form");
        const NEW: Option<&str> = Some("https://new.example/");
        for (page_process, addresses, is_hung, is_refused) in [
            (Some(PAGE), [OLD, NEW], false, true),
            (Some(PAGE), [OLD, OLD], false, false),
            // Nothing tells the address, for example because a menu is at this point.
            (Some(PAGE), [OLD, None], false, false),
            (Some(PAGE), [None, NEW], false, false),
            // macOS suspended the old page, and the new one answers.
            (Some(PAGE), [OLD, NEW], true, true),
            // The page that the application shows is busy.
            (Some(PAGE), [OLD, None], true, false),
            // The application draws its elements itself.
            (None, [OLD, NEW], false, false),
        ] {
            let (mut backend, _) = editor();
            backend.test_desktop.page_process = page_process;
            let reply = inspect(&mut backend, "snapshot", "", false).unwrap();
            let [button, field, _]: [String; 3] = refs(&reply).try_into().unwrap();
            backend.test_desktop.page_addresses = addresses;
            backend.test_desktop.focus = Some(1);
            backend.test_desktop.is_hung = is_hung;
            let case = format!("{page_process:?} {addresses:?} {is_hung}");
            if is_refused {
                let refused = click(&mut backend, &button).unwrap_err();
                assert!(refused.contains("Then take a new snapshot"), "{refused}");
                act(&mut backend, by_ref("fill", &field)).unwrap_err();
                assert_eq!(backend.test_desktop.typed, [""; 0], "{case}");
                assert_eq!(backend.test_desktop.take_input(), [], "{case}");
                // The window in front is the more useful reason.
                backend.test_desktop.open_window(MAIL, "Mail", 0);
                assert!(click(&mut backend, &button).unwrap_err().contains("Mail"));
            } else {
                assert_eq!(click(&mut backend, &button), Ok((50.0, 50.0)), "{case}");
                act(&mut backend, by_ref("fill", &field)).unwrap();
            }
        }
    }

    #[test]
    fn a_page_in_the_browser_process_also_loses_its_refs_on_navigation() {
        let (mut backend, [button, field, _]) = editor();
        let desktop = &mut backend.test_desktop;
        for element in &mut desktop.snapshot.elements {
            element.in_web_area = true;
        }
        desktop.page_addresses = [Some("https://old.example/"), Some("https://new.example/")];
        assert!(click(&mut backend, &button).is_err());
        act(&mut backend, fill(&field, "test")).unwrap_err();
        assert_eq!(backend.test_desktop.element_actions, []);
        assert_eq!(backend.test_desktop.typed, [""; 0]);
    }

    /// WebKit gives a new value to the field that has the focus, and reports a success.
    #[test]
    fn a_field_of_a_page_gets_the_focus_and_then_the_keys() {
        let (mut backend, [_, field, _]) = editor();
        backend.test_desktop.page_process = Some(PAGE);
        backend.test_desktop.focus = Some(1);
        act(&mut backend, fill(&field, "text")).unwrap();
        assert_eq!(
            slice::from_ref(&ElementAction::SetFocus("Subject".into())),
            backend.test_desktop.element_actions
        );
        assert_eq!(backend.test_desktop.typed, ["text"]);
        // Without a click. The two events are the chord that selects the old text.
        let sent = backend.test_desktop.take_input();
        assert!(sent.len() == 2 && !sent.iter().any(is_click), "{sent:?}");
    }

    #[test]
    fn a_web_field_receives_text_only_after_the_selection_covers_the_old_value() {
        for length in [Some(1), Some(2), None] {
            let (mut backend, [_, field, _]) = editor();
            let desktop = &mut backend.test_desktop;
            desktop.focus = Some(1);
            desktop.selection_length = length;
            let target = &mut desktop.snapshot.elements[1];
            target.in_web_area = true;
            target.has_value = true;
            target.value = "🍏".into();
            let reply = act(&mut backend, fill(&field, "pear"));
            if length == Some(1) {
                assert!(reply.unwrap_err().message.contains("select"));
                assert_eq!(backend.test_desktop.typed, [""; 0]);
            } else {
                reply.unwrap();
                assert_eq!(backend.test_desktop.typed, ["pear"]);
            }
        }
    }

    #[test]
    fn a_segmented_date_or_time_gives_instructions_without_writing() {
        for role in ["AXDateField", "AXTimeField", "AXDateTimeArea"] {
            for subrole in [false, true] {
                let mut field = element(if subrole { "AXTextField" } else { role }, "Start", 40.0);
                if subrole {
                    field.subrole = role.into();
                }
                field.value = "2026-03-04".into();
                field.has_value = true;
                let (mut backend, [field]) = editor_with(vec![field]);
                let unknown = act(&mut backend, fill(&field, "2027-01-15"));
                assert!(unknown.is_err());
                let reply = act(&mut backend, fill(&field, "January")).unwrap();
                let effect = reply.effect.unwrap();
                assert_eq!(effect.status(), ComputerActionEffectStatus::Unverified);
                assert!(effect.error_message.contains("each part"));
                assert_eq!(backend.test_desktop.element_actions, []);
                assert_eq!(backend.test_desktop.take_input(), []);
                assert_eq!(backend.test_desktop.typed, [""; 0]);
            }
        }
    }

    #[test]
    fn a_field_can_reformat_its_value_when_it_gets_focus() {
        for (before, after, selected, succeeds) in [
            ("$1,000", "1000", 4, true),
            ("", "mask", 0, false),
            ("", "mask", 4, true),
        ] {
            let (mut backend, [_, field, _]) = editor();
            let desktop = &mut backend.test_desktop;
            desktop.focus = Some(1);
            desktop.value_on_focus = Some(after.into());
            desktop.selection_length = Some(selected);
            let target = &mut desktop.snapshot.elements[1];
            target.in_web_area = true;
            target.has_value = true;
            target.value = before.into();
            let reply = act(&mut backend, fill(&field, "123"));
            assert_eq!(reply.is_ok(), succeeds, "{before:?} {after:?} {selected}");
            assert_eq!(backend.test_desktop.typed.len(), usize::from(succeeds));
        }
    }

    #[test]
    fn a_ref_can_move_into_view_after_a_scroll() {
        let mut row = element("AXButton", "Send", 40.0);
        row.clip.y = 200.0;
        let (mut backend, [button]) = editor_with(vec![row]);
        assert!(click(&mut backend, &button)
            .unwrap_err()
            .contains("Scroll to it"));
        backend.test_desktop.is_hung = true;
        assert!(click(&mut backend, &button)
            .unwrap_err()
            .contains("Scroll to it"));
        backend.test_desktop.is_hung = false;
        backend.test_desktop.snapshot.elements[0].clip.y = 0.0;
        assert_eq!(click(&mut backend, &button), Ok((50.0, 50.0)));
        change(&mut backend.test_desktop, 0, "Send", 370.0);
        assert_eq!(click(&mut backend, &button), Ok((50.0, 380.0)));
    }

    #[test]
    fn a_scroll_can_hide_a_button_without_moving_its_frame() {
        let (mut backend, [button, _, _]) = editor();
        backend.test_desktop.snapshot.elements[0].clip.y = 200.0;
        assert!(click(&mut backend, &button)
            .unwrap_err()
            .contains("Scroll to it"));
        assert_eq!(backend.test_desktop.element_actions, []);
    }

    #[test]
    fn a_tiny_web_input_cannot_confirm_the_text_of_a_terminal() {
        for (width, is_buffer) in [
            (1.0, true),
            (7.0, true),
            (20.0, true),
            (21.0, false),
            (60.0, false),
        ] {
            let (mut backend, [_, field, _]) = editor();
            backend.test_desktop.focus = Some(1);
            let target = &mut backend.test_desktop.snapshot.elements[1];
            target.in_web_area = true;
            target.has_value = true;
            target.bounds.width = width;
            let reply = backend
                .executed(ExecuteActionRequest {
                    tab_id: "t".into(),
                    session_generation: 1,
                    action: Some(fill(&field, "pear")),
                    verify_effect: true,
                })
                .unwrap();
            assert_eq!(backend.test_desktop.typed, ["pear"]);
            let effect = reply.effect.unwrap();
            if is_buffer {
                assert_eq!(effect.status(), ComputerActionEffectStatus::Unverified);
                assert!(effect.error_message.contains("screenshot"));
            } else {
                assert_eq!(effect.status(), ComputerActionEffectStatus::Confirmed);
            }
        }
    }

    #[test]
    fn a_click_follows_an_element_that_moved() {
        let (mut backend, [button, field, _]) = editor();
        change(&mut backend.test_desktop, 0, "Send", 240.0);
        assert_eq!(click(&mut backend, &button), Ok((50.0, 250.0)));
        let drag = samples::drag(samples::by_ref(&field), samples::by_ref(&button));
        let end = act(&mut backend, drag).unwrap().pointer.unwrap();
        assert_eq!((end.x, end.y), (50.0, 250.0));
        backend.test_desktop.take_input();
        // A scroll area hides it now.
        change(&mut backend.test_desktop, 0, "Send", 950.0);
        let hidden = click(&mut backend, &button).unwrap_err();
        assert!(hidden.contains("is not visible"), "{hidden}");
    }

    /// The search for an equal element takes up to two seconds.
    #[test]
    fn a_change_of_the_desktop_in_the_search_for_an_element_ends_the_action() {
        let (mut backend, [button, ..]) = editor();
        backend.test_desktop.gone = vec![0];
        backend.test_desktop.authority_during_wait = Some(SessionAuthoritySnapshot {
            on_console: false,
            ..authorized("Editor")
        });
        let request = ExecuteActionRequest {
            tab_id: "t".into(),
            session_generation: 1,
            action: Some(by_ref("click", &button)),
            ..Default::default()
        };
        let (reply, events) = polled_each(Duration::ZERO, |meanwhile| {
            backend.execute_action(request, meanwhile)
        });
        assert_eq!(events.len(), 1, "only the loss: {events:?}");
        let refused = reply.err().unwrap();
        assert_eq!(refused.reason, RpcErrorReason::ComputerAwaitingHandback);
        assert_eq!(backend.test_desktop.take_input(), []);
    }

    #[test]
    fn only_an_element_that_is_gone_needs_a_new_snapshot() {
        let (mut backend, [button, field, _]) = editor();
        backend.test_desktop.gone = vec![0];
        backend.test_desktop.take_input();
        let to_button = samples::drag(samples::by_ref(&field), samples::by_ref(&button));
        let by_kind = ["click", "mouse_down", "drag", "fill"].map(|kind| by_ref(kind, &button));
        for action in by_kind.into_iter().chain([to_button]) {
            let refused = act(&mut backend, action).unwrap_err();
            assert_eq!(refused.code, 5, "{refused:?}");
            let expected = format!("element {button} is gone. Take a new snapshot");
            assert_eq!(refused.message, expected);
        }
        assert_eq!(backend.test_desktop.take_input(), []);
        // Nothing refuses a release, and the movement of the pointer reaches no control.
        for kind in ["mouse_up", "move"] {
            act(&mut backend, by_ref(kind, &button)).unwrap();
        }

        // The page drew its button again, in another place.
        let elements = &mut backend.test_desktop.snapshot.elements;
        elements.push(element("AXButton", "Send", 340.0));
        backend.test_desktop.take_input();
        assert_eq!(click(&mut backend, &button), Ok((50.0, 350.0)));
        // Each row has such a button now, and none of them is at the old place.
        let elements = &mut backend.test_desktop.snapshot.elements;
        elements.push(element("AXButton", "Send", 380.0));
        assert!(click(&mut backend, &button).unwrap_err().contains("gone"));
    }

    #[test]
    fn a_new_name_is_another_element_unless_only_its_number_changed() {
        let (mut backend, [button, field, _]) = editor();
        change(&mut backend.test_desktop, 0, "Send (2)", 40.0);
        click(&mut backend, &button).unwrap();
        change(&mut backend.test_desktop, 0, "Stop", 40.0);
        let renamed = click(&mut backend, &button).unwrap_err();
        assert!(renamed.contains("is \"Stop\" now"), "{renamed}");
        backend.test_desktop.snapshot.elements[0] = element("AXCheckBox", "Send", 40.0);
        assert!(click(&mut backend, &button).unwrap_err().contains("gone"));
        // A terminal shows its program in its name.
        change(&mut backend.test_desktop, 1, "Terminal 1, bash", 80.0);
        act(&mut backend, by_ref("fill", &field)).unwrap();
        click(&mut backend, &field).unwrap();
    }

    #[test]
    fn a_row_shows_another_entry_after_a_scroll() {
        let row = |title: &str| MacAxElement {
            is_in_row: true,
            ..element("AXStaticText", title, 40.0)
        };
        let (mut backend, [part]) = editor_with(vec![row("part 1.txt")]);
        click(&mut backend, &part).unwrap();
        backend.test_desktop.snapshot.elements = vec![row("part 2.txt")];
        let renamed = click(&mut backend, &part).unwrap_err();
        assert!(renamed.contains("part 2.txt"), "{renamed}");
    }

    #[test]
    fn the_input_of_an_editor_has_no_width() {
        let mut input = element("AXTextArea", "hello.py", 40.0);
        input.bounds.width = 0.0;
        let (mut backend, [input]) = editor_with(vec![input]);
        assert_eq!(click(&mut backend, &input), Ok((10.5, 50.0)));
    }

    #[test]
    fn a_hit_in_a_background_widget_does_not_belong_to_a_transparent_overlay() {
        for pid in [MAIL, EDITOR] {
            let (mut backend, [button, _, _]) = editor();
            let desktop = &mut backend.test_desktop;
            let area = ComputerRect {
                width: 180.0,
                height: 180.0,
                ..Default::default()
            };
            desktop.open_window(pid, "Widgets", -1);
            let mut widget = desktop.windows.remove(0);
            widget.info.bounds = Some(area);
            desktop.windows.push(widget);
            desktop.open_window(pid, "Widgets", 23);
            desktop.windows[0].info.bounds.as_mut().unwrap().width = 1440.0;
            desktop.snapshot.elements.push(MacAxElement {
                pid,
                window: area,
                bounds: area,
                ..element("AXList", "Widget", 40.0)
            });
            assert_eq!(click(&mut backend, &button), Ok((50.0, 50.0)));
            let desktop = &mut backend.test_desktop;
            desktop.windows[0].info.bounds = Some(area);
            assert!(click(&mut backend, &button).is_err());
        }
    }

    #[test]
    fn a_ref_is_below_another_window() {
        let (mut backend, [button, field, _]) = editor();
        let mut refusal = |change: &dyn Fn(&mut TestDesktop)| {
            let windows = backend.test_desktop.windows.clone();
            change(&mut backend.test_desktop);
            let results = ["click", "drag", "fill"].map(|kind| {
                let reply = act(&mut backend, by_ref(kind, &button));
                reply.map_err(|error| error.message).err()
            });
            backend.test_desktop.windows = windows;
            backend.test_desktop.elsewhere = None;
            backend.test_desktop.take_input();
            assert_eq!(results[0], results[1]);
            results[0].clone().map(|message| {
                assert_eq!(results[2].as_ref(), Some(&message));
                let (cover, _) = message.split_once(" covers element").unwrap();
                cover.to_owned()
            })
        };
        let titled = |desktop: &mut TestDesktop, pid, app: &str, level, title: &str| {
            desktop.open_window(pid, app, level);
            desktop.windows[0].info.title = title.into();
        };
        // The other application shows no element there, or does not answer.
        assert_eq!(
            refusal(&|desktop| titled(desktop, MAIL, "Mail", 0, "Inbox")).as_deref(),
            Some("the window \"Inbox\" of Mail")
        );
        assert_eq!(
            refusal(&|desktop| desktop.open_window(MAIL, "Mail", 0)).as_deref(),
            Some("a window of Mail")
        );
        // Another document of the same application has the same area.
        assert_eq!(
            refusal(&|desktop| titled(desktop, EDITOR, "Editor", 0, "Other")).as_deref(),
            Some("the window \"Other\" of Editor")
        );
        // The window of the Dock covers the display, and it is empty at this point.
        assert_eq!(
            refusal(&|desktop| desktop.open_window(MAIL, "Dock", 20)),
            None
        );
        let show = |desktop: &mut TestDesktop, role: &str| {
            desktop.open_window(MAIL, "Dock", 20);
            desktop.elsewhere = Some(MacAxElement {
                pid: MAIL,
                ..element(role, "Trash", 40.0)
            });
        };
        assert_eq!(
            refusal(&|desktop| show(desktop, "AXDockItem")).as_deref(),
            Some("a window of Dock")
        );
        assert_eq!(refusal(&|desktop| show(desktop, "AXWindow")), None);
        act(&mut backend, by_ref("fill", &field)).unwrap();

        // The window is minimized, and the click would reach the desktop.
        backend.test_desktop.windows.clear();
        let hidden = click(&mut backend, &button).unwrap_err();
        assert!(hidden.contains("is not visible"), "{hidden}");
        for element in &mut backend.test_desktop.snapshot.elements {
            element.window = ComputerRect::default();
        }
        click(&mut backend, &button).unwrap();
    }

    /// LeapMux does not always find the window of an element. The window of its application then ends
    /// the search for a cover, because each later one is behind it.
    #[test]
    fn a_window_behind_the_application_covers_nothing() {
        let button = |window: ComputerRect| MacAxElement {
            window,
            ..element("AXButton", "Send", 40.0)
        };
        let area = |width, height| ComputerRect {
            width,
            height,
            ..Default::default()
        };
        let in_window = button(area(756.0, 982.0));
        for (name, item, layer, is_hung) in [
            ("a button", in_window.clone(), None, false),
            ("without an answer", in_window, None, true),
            (
                "an item of a menu",
                MacAxElement {
                    role: "AXMenuItem".into(),
                    ..button(area(120.0, 300.0))
                },
                Some((area(120.0, 300.0), 101)),
                false,
            ),
            (
                "a button in a popover",
                button(area(200.0, 300.0)),
                Some((area(213.0, 313.0), 0)),
                false,
            ),
        ] {
            let (mut backend, [item]) = editor_with(vec![item]);
            let desktop = &mut backend.test_desktop;
            desktop.is_hung = is_hung;
            if let Some((area, level)) = layer {
                desktop.open_window(EDITOR, "Editor", level);
                desktop.windows[0].info.bounds = Some(area);
            }
            desktop.open_window(MAIL, "Mail", 0);
            desktop.windows[0].info.title = "Inbox".into();
            let behind = desktop.windows.remove(0);
            desktop.windows.push(behind);
            assert_eq!(click(&mut backend, &item), Ok((50.0, 50.0)), "{name}");
            // In front of the application, it covers the element.
            let front = backend.test_desktop.windows.pop().unwrap();
            backend.test_desktop.windows.insert(0, front);
            let refused = click(&mut backend, &item).unwrap_err();
            assert!(refused.contains("\"Inbox\" of Mail"), "{name}: {refused}");
        }
    }

    #[test]
    fn nothing_changes_after_a_stop_while_the_application_answers() {
        for (call, kind, position) in [
            (Call::Read, "fill", 1),
            (Call::Read, "fill", 2),
            (Call::Read, "click", 0),
            (Call::Read, "drag", 0),
            (Call::SetValue, "fill", 1),
            // A `fill` at a point asks the application for the field there.
            (Call::Hit, "fill", 1),
        ] {
            let (mut backend, refs) = editor();
            let action = if call == Call::Hit {
                samples::action(kind, samples::at(50.0, 90.0))
            } else {
                by_ref(kind, &refs[position])
            };
            let desktop = &mut backend.test_desktop;
            desktop.accepts_values = call != Call::SetValue;
            desktop.focus = Some(position);
            desktop.stop_during = Some((call, backend.stop.clone()));
            let refused = act(&mut backend, action).unwrap_err();
            assert!(refused.message.contains("stop shortcut"), "{refused:?}");
            let desktop = &backend.test_desktop;
            assert_eq!(desktop.element_actions, [], "{call:?} {kind}");
            assert_eq!(desktop.typed, [""; 0], "{call:?} {kind}");
            assert_eq!(desktop.take_input(), [], "{call:?} {kind}");
        }
    }

    #[test]
    fn an_open_list_takes_a_click_and_closes_with_the_focus_of_a_field() {
        let (mut backend, [button, field, _]) = editor();
        // The suggestions for another field have a window of their own, without a title.
        let mut list = element("AXList", "", 40.0);
        list.bounds.height = 100.0;
        list.window = list.bounds;
        let desktop = &mut backend.test_desktop;
        desktop.open_window(EDITOR, "Editor", 101);
        desktop.snapshot.elements.push(list);
        let refused = click(&mut backend, &button).unwrap_err();
        assert!(refused.contains("open list or menu covers"), "{refused}");
        act(&mut backend, by_ref("fill", &field)).unwrap();
        // The field takes only the keys, and a click would take an entry of the list.
        backend.test_desktop.accepts_values = false;
        backend.test_desktop.focus = Some(1);
        act(&mut backend, by_ref("fill", &field)).unwrap();
        let sent = backend.test_desktop.take_input();
        let is_key = |event: &InputEvent| matches!(event, InputEvent::Key { .. });
        assert!(sent.len() == 2 && sent.iter().all(is_key), "{sent:?}");
        assert_eq!(backend.test_desktop.typed, ["new text"]);
        backend.test_desktop.focus = None;
        let refused = act(&mut backend, by_ref("fill", &field)).unwrap_err();
        assert!(refused.message.contains("did not take the focus"));
        assert_eq!(backend.test_desktop.take_input(), []);

        // A tooltip lets each click through, and so does a window around the button itself.
        let layers = &mut backend.test_desktop.snapshot.elements;
        layers[3].role = "AXHelpTag".into();
        click(&mut backend, &button).unwrap();
        backend.test_desktop.snapshot.elements.truncate(3);
        click(&mut backend, &button).unwrap();
    }

    #[test]
    fn an_application_that_does_not_answer_gets_the_click_at_the_last_place() {
        let (mut backend, [button, ..]) = editor();
        backend.test_desktop.is_hung = true;
        assert_eq!(click(&mut backend, &button), Ok((50.0, 50.0)));
        backend.test_desktop.open_window(MAIL, "Mail", 0);
        assert!(click(&mut backend, &button).unwrap_err().contains("Mail"));
    }

    fn fill(field: &str, text: &str) -> ComputerAction {
        samples::fill(samples::by_ref(field), text)
    }

    fn is_click(event: &InputEvent) -> bool {
        matches!(event, InputEvent::Mouse { .. })
    }

    #[test]
    fn a_field_that_accepts_no_value_gets_the_keys() {
        let (mut backend, [button, field, area]) = editor();
        backend.test_desktop.accepts_values = false;
        let refused = act(&mut backend, fill(&button, "text")).unwrap_err();
        assert!(refused.message.contains("takes no text"), "{refused:?}");
        let refused = act(&mut backend, fill(&field, "user\tpassword")).unwrap_err();
        assert!(refused.message.contains("tab"), "{refused:?}");
        assert_eq!(backend.test_desktop.take_input(), []);

        // The focus needs no click. A field with one line gets no line break.
        backend.test_desktop.focus = Some(1);
        act(&mut backend, fill(&field, "one\ntwo")).unwrap();
        backend.test_desktop.focus = Some(2);
        act(&mut backend, fill(&area, "one\ntwo")).unwrap();
        assert_eq!(backend.test_desktop.typed, ["onetwo", "one\ntwo"]);
        // The two chords that select the old text.
        let sent = backend.test_desktop.take_input();
        assert!(sent.len() == 4 && !sent.iter().any(is_click), "{sent:?}");

        // An empty text deletes the old one.
        act(&mut backend, fill(&area, "")).unwrap();
        assert_eq!(backend.test_desktop.typed.len(), 2);
        assert_eq!(backend.test_desktop.take_input().len(), 4);

        // Another application is active, and the keys would go to it.
        backend.test_authority_override = Some(SessionAuthoritySnapshot {
            frontmost_pid: MAIL,
            ..authorized("Mail")
        });
        act(&mut backend, fill(&area, "text")).unwrap();
        let sent = backend.test_desktop.take_input();
        let [clicks, keys] = [&sent[..2], &sent[2..]];
        assert!(clicks.iter().all(is_click) && keys.len() == 2, "{sent:?}");
    }

    #[test]
    fn nothing_types_a_text_outside_of_its_field() {
        let mut page = element("AXWebArea", "", 0.0);
        page.bounds.height = 900.0;
        let (mut backend, [_, field, _]) = editor_with(vec![
            page,
            element("AXComboBox", "To", 80.0),
            element("AXTextField", "Input", 80.0),
        ]);
        backend.test_desktop.accepts_values = false;
        // No element has the focus, or the page around the field has it.
        for focus in [None, Some(0)] {
            backend.test_desktop.focus = focus;
            let refused = act(&mut backend, fill(&field, "text")).unwrap_err();
            let message = refused.message;
            assert!(message.contains("did not take the focus"), "{message}");
            let sent = backend.test_desktop.take_input();
            assert!(sent.len() == 2 && sent.iter().all(is_click), "{sent:?}");
        }
        assert_eq!(backend.test_desktop.typed, [""; 0]);
        // The input inside of the field has it.
        backend.test_desktop.focus = Some(2);
        act(&mut backend, fill(&field, "text")).unwrap();
        assert_eq!(backend.test_desktop.typed, ["text"]);
    }

    #[test]
    fn a_change_of_the_desktop_during_a_fill_types_and_reads_nothing_more() {
        let request = |field: &str| ExecuteActionRequest {
            tab_id: "t".into(),
            session_generation: 1,
            action: Some(fill(field, "text")),
            verify_effect: true,
        };
        let other_user = || SessionAuthoritySnapshot {
            on_console: false,
            ..authorized("Editor")
        };
        // The field does not take the focus.
        let (mut backend, [_, field, _]) = editor();
        backend.test_desktop.accepts_values = false;
        backend.test_desktop.authority_during_wait = Some(other_user());
        let (reply, events) = polled_each(Duration::ZERO, |meanwhile| {
            backend.execute_action(request(&field), meanwhile)
        });
        let refused = reply.err().unwrap();
        assert_eq!(refused.reason, RpcErrorReason::ComputerAwaitingHandback);
        assert_eq!(events.len(), 1, "only the loss: {events:?}");
        assert_eq!(backend.test_desktop.typed, [""; 0]);

        // The field gets the keys, and it shows another text.
        let (mut backend, [_, field, _]) = editor();
        backend.test_desktop.accepts_values = false;
        backend.test_desktop.focus = Some(1);
        backend.test_desktop.snapshot.elements[1].has_value = true;
        backend.test_desktop.formats = |_| "another text".into();
        backend.test_desktop.authority_during_wait = Some(other_user());
        let (reply, events) = polled_each(Duration::ZERO, |meanwhile| {
            backend.execute_action(request(&field), meanwhile)
        });
        assert_eq!(events.len(), 1, "only the loss: {events:?}");
        assert_eq!(backend.test_desktop.typed, ["text"]);
        let Ok(Execution::Reply(reply)) = reply else {
            panic!("the field has the text");
        };
        let effect = reply.effect.unwrap();
        assert_eq!(effect.status(), ComputerActionEffectStatus::Unverified);
        assert_eq!(effect.error_message, "", "nobody read the field again");
    }

    #[test]
    fn the_text_of_a_field_after_a_fill_decides_its_effect() {
        use ComputerActionEffectStatus::{Confirmed, None as NoEffect, Unverified};
        let (mut backend, [_, field, _]) = editor();
        let picture = RgbaFrame::solid(4, 4, [9, 9, 9, 255]);
        let picture = crate::platform::media::encode_rgba_to_png(&picture.rgba, 4, 4).unwrap();
        backend.test_desktop.picture = Some(picture);
        backend.test_desktop.accepts_values = false;
        backend.test_desktop.focus = Some(1);
        let effect = |backend: &mut MacosBackend, field: &str| -> ComputerActionEffect {
            let reply = backend.executed(ExecuteActionRequest {
                tab_id: "t".into(),
                session_generation: 1,
                action: Some(fill(field, "5550147000")),
                verify_effect: true,
            });
            reply.unwrap().effect.unwrap()
        };
        // The picture never changes. Only the value tells the effect.
        backend.test_desktop.snapshot.elements[1].has_value = true;
        assert_eq!(effect(&mut backend, &field).status(), Confirmed);
        backend.test_desktop.formats = |_| "(555) 014-7000".into();
        let formatted = effect(&mut backend, &field);
        assert_eq!(formatted.status(), Unverified);
        assert!(formatted.error_message.contains("another text"));
        // An empty result in a text field contradicts the requested value.
        backend.test_desktop.formats = |_| String::new();
        let empty = effect(&mut backend, &field);
        assert_eq!(empty.status(), NoEffect);
        assert!(empty.error_message.contains("Another field"));
        // A password field gives no text.
        backend.test_desktop.formats = |_| "other".into();
        backend.test_desktop.snapshot.elements[1].subrole = "AXSecureTextField".into();
        assert_eq!(effect(&mut backend, &field).status(), NoEffect);
    }

    #[test]
    fn an_empty_editor_never_confirms_a_fill() {
        let (mut backend, [_, _, area]) = editor();
        backend.test_desktop.focus = Some(2);
        backend.test_desktop.formats = |_| String::new();
        let field = &mut backend.test_desktop.snapshot.elements[2];
        field.has_value = true;
        field.app_id = "com.microsoft.VSCode".into();
        for previous in ["", "previous"] {
            backend.test_desktop.snapshot.elements[2].value = previous.into();
            let effect = backend
                .executed(ExecuteActionRequest {
                    tab_id: "t".into(),
                    session_generation: 1,
                    action: Some(fill(&area, "sample")),
                    verify_effect: true,
                })
                .unwrap()
                .effect
                .unwrap();
            assert_ne!(effect.status(), ComputerActionEffectStatus::Confirmed);
            assert!(effect.error_message.contains("Another field"));
        }
    }

    #[test]
    fn an_editor_of_a_browser_gets_the_keys_although_it_accepts_a_value() {
        let (mut backend, _) = editor();
        let desktop = &mut backend.test_desktop;
        desktop.focus = Some(2);
        desktop.apps[0].info.app_id = "com.microsoft.VSCode".into();
        for element in &mut desktop.snapshot.elements {
            element.app_id = "com.microsoft.VSCode".into();
        }
        let reply = inspect(&mut backend, "snapshot", "", false).unwrap();
        act(&mut backend, fill(&refs(&reply)[2], "text")).unwrap();
        assert_eq!(backend.test_desktop.typed, ["text"]);
        assert_eq!(
            slice::from_ref(&ElementAction::SetFocus("Text".into())),
            backend.test_desktop.element_actions
        );
    }
}
