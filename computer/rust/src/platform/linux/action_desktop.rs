//! How the shared rules for the element of an action read and change the desktop of Linux.

use std::time::Duration;

use super::accessibility::{is_of_application, AccessibilityBus, AccessibleNode, AtspiElement};
use super::desktop_window::{application_at, topmost_at, windows_of, DesktopWindow};
use super::{
    no_application, perform_key_action, tracked_input, DesktopPort, LinuxBackend, TYPING_LIMIT,
};
use crate::backend::BackendError;
use crate::platform::action::{self, Button, KeyPhase, Modifier, Operation, PointerKind, Use};
use crate::platform::known_elements::KnownElements;
use crate::platform::target::{self, ActionTarget, Cover, Desktop, NoState};
use crate::platform::tracked_input::TrackedInput;
use crate::proto::leapmux::v1::ComputerRect;
use crate::runner::Meanwhile;
use crate::session::InputPermit;
use crate::shots::Element;

/// The desktop during one action of a session.
pub(super) struct ActionDesktop<'a, 'm> {
    pub(super) backend: &'a mut LinuxBackend,
    pub(super) tab_id: &'a str,
    pub(super) bus: AccessibilityBus,
    pub(super) windows: &'a [DesktopWindow],
    pub(super) display: &'a ComputerRect,
    pub(super) meanwhile: &'a mut Meanwhile<'m>,
}

impl Desktop for ActionDesktop<'_, '_> {
    fn calendar(&self, field: &AccessibleNode) -> crate::platform::calendar::Field<AccessibleNode> {
        self.bus.calendar(field)
    }
    fn press_part(&mut self, permit: &InputPermit, key: &str) -> Result<(), BackendError> {
        self.send(permit, |input| {
            perform_key_action(input, KeyPhase::Press, key, Vec::new())
        })
    }

    fn reveal(&self, permit: &InputPermit, handle: &AccessibleNode) -> bool {
        self.bus.reveal(permit, handle)
    }

    type Element = AtspiElement;

    fn sleep(&mut self, time: Duration) {
        self.meanwhile.sleep(self.backend, time);
    }

    fn known(&self) -> &KnownElements<AccessibleNode> {
        &self.backend.sessions[self.tab_id].elements
    }

    fn read(&self, handle: &AccessibleNode) -> Result<AtspiElement, NoState> {
        let place = (self.windows, self.display);
        self.bus.read_element(place, handle)
    }

    fn last_state(&self, handle: &AccessibleNode, expected: &Element) -> AtspiElement {
        let windows = windows_of(self.windows, |window| is_of_application(window, expected));
        let window = windows.first().map(|window| window.info.clone());
        AtspiElement::without_answer(handle.clone(), expected, window)
    }

    fn similar(&mut self, _: &AccessibleNode, expected: &Element) -> Vec<AtspiElement> {
        let (meanwhile, backend) = (&mut *self.meanwhile, &mut *self.backend);
        let poll = &mut || meanwhile.poll(backend);
        self.bus.similar_elements(self.windows, expected, poll)
    }

    fn click_point(&self, element: &AtspiElement) -> Option<(f64, f64)> {
        element.click_point
    }

    fn cover(&self, point: (f64, f64), element: &AtspiElement) -> Option<Cover> {
        let Some(own) = &element.window else {
            return Some(Cover::Nothing);
        };
        let top = topmost_at(self.windows, point)?;
        if top.info.window_id == own.window_id {
            return None;
        }
        // On X11, an open menu or list has a window of its own, which is on no task bar.
        let is_layer = !top.is_application && (top.info.pid == own.pid || element.is_in_menu);
        if !is_layer {
            return Some(Cover::Window(top.info.clone()));
        }
        (!element.is_in_menu).then_some(Cover::List)
    }

    fn set_value(&mut self, permit: &InputPermit, handle: &AccessibleNode, text: &str) -> bool {
        self.bus.set_text(permit, handle, text)
    }

    fn set_focus(&mut self, permit: &InputPermit, element: &AtspiElement) -> bool {
        // The keys go to the window with the focus, so another window needs a click first.
        let window = element.window.as_ref().filter(|window| window.focused);
        let handle = window.and(target::NativeElement::handle(element));
        handle.is_some_and(|handle| self.bus.grab_focus(permit, handle))
    }

    fn has_focus(&self, handle: &AccessibleNode) -> bool {
        self.bus.has_focus(handle)
    }

    fn shown_text(&self, handle: &AccessibleNode) -> std::task::Poll<Option<String>> {
        self.bus.field_text(handle)
    }

    fn click(&mut self, permit: &InputPermit, point: (f64, f64)) -> Result<(), BackendError> {
        self.send(permit, |input| {
            let click = PointerKind::Click(1);
            Ok(input.pointer_action(click, point, None, Button::Left, Vec::new()))
        })
    }

    fn replace_text(&mut self, _: &Self::Element, text: &str) -> Result<(), BackendError> {
        let permit = self.backend.check_typing(self.tab_id)?;
        self.send(&permit, |input| {
            perform_key_action(input, KeyPhase::Press, "a", vec![Modifier::Control])
        })?;
        if text.is_empty() {
            return self.send(&permit, |input| {
                perform_key_action(input, KeyPhase::Press, "Delete", Vec::new())
            });
        }
        self.backend
            .type_text(self.tab_id, &permit, text, TYPING_LIMIT, self.meanwhile)
    }
}

impl ActionDesktop<'_, '_> {
    fn send(
        &mut self,
        permit: &InputPermit,
        send: impl FnOnce(&mut TrackedInput<'_, DesktopPort<'_>>) -> Result<bool, BackendError>,
    ) -> Result<(), BackendError> {
        let live_os = self.backend.live_os;
        let session = self.backend.session_mut(self.tab_id)?;
        let is_sent = send(&mut tracked_input(session, permit, live_os)?)?;
        action::require_dispatched(permit, is_sent)
    }
}

impl LinuxBackend {
    fn action_desktop<'a, 'm>(
        &'a mut self,
        tab_id: &'a str,
        (windows, display): (&'a [DesktopWindow], &'a ComputerRect),
        meanwhile: &'a mut Meanwhile<'m>,
    ) -> Result<ActionDesktop<'a, 'm>, BackendError> {
        let bus = self.sessions[tab_id].accessibility_bus()?;
        Ok(ActionDesktop {
            backend: self,
            tab_id,
            bus,
            windows,
            display,
            meanwhile,
        })
    }

    /// Finds the element that an action acts on, and moves the action to its present place. Returns
    /// `None` for an action without an element.
    pub(super) fn locate_element(
        &mut self,
        (tab_id, permit): (&str, &InputPermit),
        (windows, display): (&[DesktopWindow], &ComputerRect),
        operation: &mut Operation,
        meanwhile: &mut Meanwhile<'_>,
    ) -> Result<Option<ActionTarget<AtspiElement>>, BackendError> {
        let purpose = if matches!(operation, Operation::Fill { .. }) {
            Use::Fill
        } else {
            Use::Click
        };
        let expected = action::expected_elements(&self.sessions[tab_id].core.shots, operation)?;
        // An action at a point works also without the bus.
        if expected.iter().all(Option::is_none) {
            return Ok(None);
        }
        let mut desktop = self.action_desktop(tab_id, (windows, display), meanwhile)?;
        action::locate_elements(expected, operation, |expected| {
            target::locate(&mut desktop, permit, expected, purpose)
        })
    }

    /// Replaces the text and keeps the same accessibility connection for verification
    /// after the application paints.
    ///
    /// # Errors
    /// As `target::fill`.
    pub(super) fn fill(
        &mut self,
        (tab_id, permit): (&str, &InputPermit),
        place: (&[DesktopWindow], &ComputerRect),
        (target, point): (Option<&ActionTarget<AtspiElement>>, (f64, f64)),
        text: &str,
        meanwhile: &mut Meanwhile<'_>,
    ) -> Result<(target::Filled<AccessibleNode>, AccessibilityBus), BackendError> {
        let mut desktop = self.action_desktop(tab_id, place, meanwhile)?;
        let target = if let Some(target) = target {
            target
        } else {
            let window = application_at(place.0, point).ok_or_else(no_application)?;
            let hit = desktop
                .bus
                .node_at(place.0, window, point)
                .and_then(|node| desktop.read(&node).ok());
            &target::field_of(hit.into_iter().collect())?
        };
        let filled = target::fill(&mut desktop, permit, target, (point, text))?;
        Ok((filled, desktop.bus))
    }
}

#[cfg(test)]
pub(super) mod samples {
    use super::*;
    use crate::backend::PlatformBackend;
    use crate::platform::action::Lookup;
    use crate::platform::linux::LinuxAuthoritySnapshot;
    use crate::proto::leapmux::computer_ipc::v1::StartSessionRequest;
    use crate::proto::leapmux::v1::ComputerSessionMode;
    use crate::runner::samples::without_polls;
    use crate::shots::RefSource;

    /// Looks for the element of a ref in the applications on `bus`.
    pub(in crate::platform::linux) fn locate(
        bus: AccessibilityBus,
        (windows, display): (&[DesktopWindow], &ComputerRect),
        control: (Element, AccessibleNode),
        purpose: Use,
    ) -> Lookup<ActionTarget<AtspiElement>> {
        const TAB: &str = "elements";
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        let request = StartSessionRequest {
            tab_id: TAB.into(),
            mode: ComputerSessionMode::Virtual as i32,
            session_generation: 1,
            ..Default::default()
        };
        backend.start_session(request).unwrap();
        let session = backend.session_mut(TAB).unwrap();
        let shots = &mut session.core.shots;
        let refs = session
            .elements
            .register(shots, RefSource::Snapshot, vec![control]);
        let expected = shots.element(&refs[0]).unwrap().clone();
        without_polls(|meanwhile| {
            let mut desktop = ActionDesktop {
                backend: &mut backend,
                tab_id: TAB,
                bus,
                windows,
                display,
                meanwhile,
            };
            target::locate(&mut desktop, &InputPermit::for_test(), &expected, purpose).unwrap()
        })
    }
}
