//! The element that an action acts on: where it is now, what covers it, and the new text of a field.
//! Each system gives its elements and its input with the traits here, and the rules are the same.
//!
//! An application keeps its elements, so a ref finds its element again also after it moved. Only
//! another window prevents the action. The element on top inside the same window says nothing,
//! because a web page and a toolkit put layers over their fields.

use std::time::{Duration, Instant};

use super::action::{self, is_same_name, is_same_text, Lookup, Use};
use super::known_elements::{position_of_equal, KnownElements};
use crate::backend::BackendError;
use crate::proto::leapmux::v1::{ComputerRect, ComputerWindow};
use crate::session::InputPermit;
use crate::shots::Element;

/// How long a field can need to take the focus.
pub(super) const FOCUS_LIMIT: Duration = Duration::from_secs(1);

/// How long an application can need to show new text. Chromium on a busy
/// desktop can take more than half a second to publish its update over AT-SPI.
pub(super) const TEXT_LIMIT: Duration = if cfg!(target_os = "linux") {
    Duration::from_millis(1500)
} else {
    Duration::from_millis(500)
};

/// Why an element gives no state.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum NoState {
    /// The application has no such element any more.
    Gone,
    /// The application does not answer.
    Silent,
}

/// What gets a click in place of an element.
#[derive(Debug, PartialEq)]
pub(crate) enum Cover {
    /// Another window: one of another application, or one with a title of the same application.
    Window(ComputerWindow),
    /// An open list or menu of the same application.
    List,
    /// The application does not show the element there, for example because its window is minimized.
    Nothing,
}

/// The state of an element at one moment.
pub(crate) trait NativeElement {
    /// Two handles are equal for the same element.
    type Handle: Clone + PartialEq;

    /// Only a hand-made element of a test has none.
    fn handle(&self) -> Option<&Self::Handle>;
    fn role(&self) -> &str;
    fn application(&self) -> &str;
    fn name(&self) -> &str;
    fn bounds(&self) -> ComputerRect;
    /// Reports whether the element is a row of a list, or a part of one. A list shows another entry in
    /// it after a scroll.
    fn is_in_row(&self) -> bool;
    /// Reports whether the element is a field for a text.
    fn takes_text(&self) -> bool;
    fn has_several_lines(&self) -> bool;
    /// Reports whether only the keys fill the field, although it accepts a value.
    ///
    /// An editor and a terminal of a web page draw their own text, and read only the keys of a
    /// hidden field. That field accepts a value, and then nothing happens.
    fn needs_keys(&self) -> bool;

    fn is_password(&self) -> bool;
}

/// The desktop during one action.
pub(crate) trait Desktop {
    type Element: NativeElement;

    /// Waits for a moment, in which the video continues: see `Meanwhile`.
    fn sleep(&mut self, time: Duration);
    fn now(&self) -> Instant {
        Instant::now()
    }

    /// The elements behind the refs of the session.
    fn known(&self) -> &KnownElements<HandleOf<Self>>;

    /// Reads an element again.
    ///
    /// # Errors
    /// Returns an error for an element that is gone, and without an answer.
    fn read(&self, handle: &HandleOf<Self>) -> Result<Self::Element, NoState>;
    fn reveal(&self, permit: &InputPermit, handle: &HandleOf<Self>) -> bool;
    fn calendar(&self, field: &HandleOf<Self>) -> super::calendar::Field<HandleOf<Self>>;
    fn press_part(&mut self, permit: &InputPermit, key: &str) -> Result<(), BackendError>;

    /// What LeapMux knows about the element of an application that does not answer.
    fn last_state(&self, handle: &HandleOf<Self>, expected: &Element) -> Self::Element;

    /// Searches the application of an element for the ones with its role and its name. The
    /// video continues meanwhile, so ask the permit after it.
    fn similar(&mut self, handle: &HandleOf<Self>, expected: &Element) -> Vec<Self::Element>;

    /// Returns the center of the visible part of an element.
    fn click_point(&self, element: &Self::Element) -> Option<(f64, f64)>;

    /// Returns what gets a click at a point in place of an element, or `None` when the window of
    /// the element gets it.
    fn cover(&self, point: (f64, f64), element: &Self::Element) -> Option<Cover>;

    /// Replaces the value of an element. Returns false when the application refuses it.
    fn set_value(&mut self, permit: &InputPermit, handle: &HandleOf<Self>, text: &str) -> bool;

    /// Gives an element the focus. Returns false when the keys would reach another window, and when
    /// the application refuses it.
    fn set_focus(&mut self, permit: &InputPermit, element: &Self::Element) -> bool;

    /// Reports whether an element, or one inside of it, has the focus. An input can be inside of a
    /// search field. An element around it does not count: the page has the focus when no field has
    /// it.
    fn has_focus(&self, handle: &HandleOf<Self>) -> bool;

    /// Returns the text that an element shows, or `None` for a password field and for an element that
    /// gives no value.
    /// A timeout on an individual read leaves the text pending until the verification limit.
    fn shown_text(&self, handle: &HandleOf<Self>) -> std::task::Poll<Option<String>>;

    /// # Errors
    /// Returns an error when the system did not take the input.
    fn click(&mut self, permit: &InputPermit, point: (f64, f64)) -> Result<(), BackendError>;

    /// Selects the text at the place of the focus, and replaces it. An empty text deletes it.
    ///
    /// # Errors
    /// Returns an error when the session does not permit the input any more, and when the system did
    /// not take it.
    fn replace_text(&mut self, element: &Self::Element, text: &str) -> Result<(), BackendError>;
}

type HandleOf<D> = <<D as Desktop>::Element as NativeElement>::Handle;

/// The element of an action.
#[derive(Debug)]
pub(crate) struct ActionTarget<E> {
    pub(crate) element: E,
    /// An open list or menu of the application is above the element.
    pub(crate) is_below_list: bool,
}

/// The text that an action gave to a field.
pub(crate) struct Filled<H> {
    text: String,
    field: H,
    is_password: bool,
    verified: Option<String>,
}

/// Returns the area of a field for a click. The input of an editor in a web page has no width, at the
/// place of its cursor.
pub(crate) fn field_area(area: &ComputerRect) -> ComputerRect {
    ComputerRect {
        width: area.width.max(1.0),
        height: area.height.max(1.0),
        ..*area
    }
}

#[cfg(target_os = "macos")]
pub(crate) fn is_same_area(one: &ComputerRect, other: &ComputerRect) -> bool {
    let edges = |area: &ComputerRect| [area.x, area.y, area.width, area.height];
    let mut pairs = edges(one).into_iter().zip(edges(other));
    pairs.all(|(a, b)| (a - b).abs() <= 1.0)
}

/// Waits until `is_done`, and returns false after `limit`.
///
/// # Errors
/// Returns the reason at once when the permit ends, such as after the stop shortcut.
pub(crate) fn wait_until<D: Desktop>(
    desktop: &mut D,
    permit: &InputPermit,
    limit: Duration,
    mut is_done: impl FnMut(&D) -> bool,
) -> Result<bool, BackendError> {
    let deadline = desktop.now() + limit;
    loop {
        permit.check()?;
        if is_done(desktop) {
            return Ok(true);
        }
        if desktop.now() >= deadline {
            return Ok(false);
        }
        desktop.sleep(Duration::from_millis(10));
    }
}

/// Finds where the element of a ref is now.
///
/// # Errors
/// Returns the reason when the permit ended during the search.
pub(crate) fn locate<D: Desktop>(
    desktop: &mut D,
    permit: &InputPermit,
    expected: &Element,
    purpose: Use,
) -> Result<Lookup<ActionTarget<D::Element>>, BackendError> {
    let Some(handle) = desktop.known().get(expected).cloned() else {
        return Ok(Lookup::Gone);
    };
    // Scrolling can change the visible part without changing the element's frame.
    let live = |desktop: &D, element| {
        let point = desktop.click_point(&element);
        reach(desktop, element, point, purpose)
    };
    let mut new_name = None;
    if expected.offscreen {
        let same = |el: &D::Element| el.role() == expected.role && el.name() == expected.name;
        let Ok(original) = desktop.read(&handle) else {
            return Ok(Lookup::Gone);
        };
        if !same(&original) {
            return Ok(Lookup::Gone);
        }
        if desktop.click_point(&original).is_none() {
            permit.check()?;
            if !desktop.reveal(permit, &handle) {
                permit.check()?;
                return Err(BackendError::unavailable("The application did not scroll this control into view. Scroll manually and search again."));
            }
            wait_until(desktop, permit, FOCUS_LIMIT, |d| {
                d.read(&handle)
                    .is_ok_and(|el| !same(&el) || d.click_point(&el).is_some())
            })?;
        }
        permit.check()?;
        return Ok(match desktop.read(&handle) {
            Ok(el) if same(&el) => live(desktop, el),
            _ => Lookup::Gone,
        });
    }
    match desktop.read(&handle) {
        // An application without an answer still receives the input later, in its order.
        Err(NoState::Silent) => {
            let element = desktop.last_state(&handle, expected);
            return Ok(reach(desktop, element, expected.click_point, purpose));
        }
        // An application can use an element again for another control.
        Ok(element) if element.role() == expected.role => {
            let (old, new) = (&expected.name, element.name());
            if element.takes_text() || is_same_name(element.is_in_row(), old, new) {
                return Ok(live(desktop, element));
            }
            new_name = Some(new.to_owned());
        }
        Ok(_) | Err(NoState::Gone) => {}
    }
    // An application can replace its elements with new ones that look the same.
    let mut similar = desktop.similar(&handle, expected);
    permit.check()?;
    let candidates = similar
        .iter()
        .map(|found| (found.role(), found.name(), found.bounds()));
    let equal = position_of_equal(expected, candidates).and_then(|position| {
        let handle = similar.swap_remove(position).handle()?.clone();
        desktop.read(&handle).ok()
    });
    Ok(match equal {
        Some(element) => live(desktop, element),
        None => new_name.map_or(Lookup::Gone, Lookup::Renamed),
    })
}

/// Checks that an action can reach an element at its present place.
fn reach<D: Desktop>(
    desktop: &D,
    element: D::Element,
    point: Option<(f64, f64)>,
    purpose: Use,
) -> Lookup<ActionTarget<D::Element>> {
    let Some(point) = point else {
        return Lookup::Hidden;
    };
    let is_below_list = match desktop.cover(point, &element) {
        Some(Cover::Window(window)) => return Lookup::Covered(window),
        Some(Cover::List) if purpose == Use::Click => return Lookup::BelowList,
        Some(Cover::List) => true,
        Some(Cover::Nothing) => return Lookup::Hidden,
        None => false,
    };
    Lookup::Found {
        element: ActionTarget {
            element,
            is_below_list,
        },
        point,
    }
}

/// Selects the field at a point without a ref from the elements there, the innermost one first: the
/// innermost one that takes a text, or the innermost one.
///
/// # Errors
/// Returns an error for a point without an element.
pub(crate) fn field_of<E: NativeElement>(mut hit: Vec<E>) -> Result<ActionTarget<E>, BackendError> {
    if hit.is_empty() {
        return Err(BackendError::not_found(
            "no element was found at this position",
        ));
    }
    let position = hit.iter().position(E::takes_text);
    Ok(ActionTarget {
        element: hit.swap_remove(position.unwrap_or(0)),
        is_below_list: false,
    })
}

/// Replaces the text of a field.
///
/// # Errors
/// Returns an error when the field cannot take the text or when date verification fails.
pub(crate) fn fill<D: Desktop>(
    desktop: &mut D,
    permit: &InputPermit,
    target: &ActionTarget<D::Element>,
    (point, text): ((f64, f64), &str),
) -> Result<Filled<HandleOf<D>>, BackendError> {
    let element = &target.element;
    let field = element.handle().ok_or_else(action::unavailable)?.clone();
    let is_password = element.is_password();
    // The read of the element, and an application that refuses the value, can take seconds.
    permit.check()?;
    if !is_password {
        if let super::calendar::Outcome::Verified(verified) =
            super::calendar::fill(desktop, permit, target, point, text)?
        {
            return Ok(Filled {
                text: text.into(),
                field,
                is_password,
                verified: Some(verified),
            });
        }
    }
    if !element.takes_text() {
        return Err(action::takes_no_text());
    }
    if element.needs_keys() || !desktop.set_value(permit, &field, text) {
        replace_with_keys(desktop, permit, target, point, text)?;
    }
    Ok(Filled {
        text: text.into(),
        field,
        is_password,
        verified: None,
    })
}

/// WebKit can send AXValue to a different field. All keyboard fills first prove focus.
pub(super) fn replace_with_keys<D: Desktop>(
    desktop: &mut D,
    permit: &InputPermit,
    target: &ActionTarget<D::Element>,
    point: (f64, f64),
    text: &str,
) -> Result<(), BackendError> {
    let element = &target.element;
    let field = element.handle().ok_or_else(action::unavailable)?;
    if !element.takes_text() {
        return Err(action::takes_no_text());
    }
    let keys = action::text_for_keys(text, element.has_several_lines())?;
    let wait = |desktop: &mut D| {
        let has_focus = |desktop: &D| desktop.has_focus(field);
        wait_until(desktop, permit, FOCUS_LIMIT, has_focus)
    };
    permit.check()?;
    // The focus needs no free way to the field, and it closes an open list. A click would take an
    // entry of that list.
    if !desktop.set_focus(permit, element) || !wait(desktop)? {
        if target.is_below_list {
            return Err(action::takes_no_focus());
        }
        desktop.click(permit, point)?;
        if !wait(desktop)? {
            return Err(action::takes_no_focus());
        }
    }
    permit.check()?;
    if !desktop.has_focus(field) {
        return Err(action::takes_no_focus());
    }
    desktop.replace_text(element, &keys)
}

/// Reads the text that a field shows after a `fill`, and returns it with the text of the action. It
/// waits until the two are equal. A field that formats its text never shows the same one.
pub(crate) fn filled_text<D: Desktop>(
    desktop: &mut D,
    permit: &InputPermit,
    filled: Filled<HandleOf<D>>,
) -> (String, action::FieldValue) {
    let Filled {
        text,
        field,
        is_password,
        verified,
    } = filled;
    if let Some(actual) = verified {
        return (text, action::FieldValue::Text(actual));
    }
    if is_password {
        return (text, action::FieldValue::Password);
    }
    let mut value = None;
    let wait = wait_until(desktop, permit, TEXT_LIMIT, |desktop| {
        let std::task::Poll::Ready(shown) = desktop.shown_text(&field) else {
            return false;
        };
        value = shown;
        value
            .as_ref()
            .is_none_or(|shown| is_same_text(shown, &text))
    });
    let shown = match wait {
        Ok(_) => value.map_or(action::FieldValue::Missing, action::FieldValue::Text),
        Err(_) => action::FieldValue::Interrupted,
    };
    (text, shown)
}

// A web view can apply a direct value write to whichever field has focus.
// Exercise the shared fill path without posting any operating system events.
#[cfg(test)]
mod calendar_tests {
    use super::*;
    use crate::platform::calendar::Field;
    struct Input(usize);
    impl NativeElement for Input {
        type Handle = usize;
        fn handle(&self) -> Option<&usize> {
            Some(&self.0)
        }
        fn role(&self) -> &'static str {
            "Edit"
        }
        fn application(&self) -> &'static str {
            if self.0 == 0 {
                "untested"
            } else {
                "msedge.exe"
            }
        }
        fn name(&self) -> &'static str {
            ["First", "Second", "Year", "Month", "Day"][self.0]
        }
        fn bounds(&self) -> ComputerRect {
            ComputerRect::default()
        }
        fn is_in_row(&self) -> bool {
            false
        }
        fn takes_text(&self) -> bool {
            true
        }
        fn has_several_lines(&self) -> bool {
            false
        }
        fn needs_keys(&self) -> bool {
            true
        }
        fn is_password(&self) -> bool {
            false
        }
    }
    struct Form {
        editing: Option<[String; 3]>,
        next_focus: Option<usize>,
        refuse_at: Option<usize>,
        now: Instant,
        focus_delay: Duration,
        fields: [String; 2],
        focus: usize,
        writes: Vec<usize>,
        lose_focus: bool,
        reject: bool,
    }
    impl Desktop for Form {
        type Element = Input;
        fn now(&self) -> Instant {
            self.now
        }
        fn sleep(&mut self, time: Duration) {
            self.now += time;
            self.focus_delay = self.focus_delay.saturating_sub(time);
            if self.focus_delay.is_zero() {
                if let Some(next) = self.next_focus.take() {
                    self.focus = next;
                    self.editing.as_mut().unwrap()[next - 2].clear();
                }
            }
        }
        fn known(&self) -> &KnownElements<usize> {
            unreachable!()
        }
        fn read(&self, h: &usize) -> Result<Input, NoState> {
            Ok(Input(*h))
        }
        fn reveal(&self, _: &InputPermit, _: &usize) -> bool {
            unreachable!()
        }
        fn calendar(&self, _: &usize) -> Field<usize> {
            if let Some(parts) = &self.editing {
                return Field {
                    segmented: true,
                    pattern: String::new(),
                    parts: parts
                        .iter()
                        .enumerate()
                        .map(|(i, shown)| crate::platform::calendar::Segment {
                            handle: i + 2,
                            label: Input(i + 2).name().into(),
                            range: None,
                            shown: shown.clone(),
                        })
                        .collect(),
                };
            }
            Field {
                pattern: "dd.mm.yyyy".into(),
                ..Field::default()
            }
        }
        fn press_part(&mut self, _: &InputPermit, key: &str) -> Result<(), BackendError> {
            if self.refuse_at == Some(self.focus) {
                self.refuse_at = None;
                return Err(BackendError::unavailable(
                    "The part stopped accepting input.",
                ));
            }
            if self.next_focus.is_some() {
                return Err(action::takes_no_focus());
            }
            let parts = self.editing.as_mut().unwrap();
            if key == "Tab" {
                self.fields[1] = parts.join("-");
                self.focus = 0;
            } else {
                parts[self.focus - 2].push_str(key);
            }
            Ok(())
        }
        fn last_state(&self, _: &usize, _: &Element) -> Input {
            unreachable!()
        }
        fn similar(&mut self, _: &usize, _: &Element) -> Vec<Input> {
            unreachable!()
        }
        fn click_point(&self, input: &Input) -> Option<(f64, f64)> {
            Some((f64::from(u16::try_from(input.0).unwrap()), 1.0))
        }
        fn cover(&self, _: (f64, f64), _: &Input) -> Option<Cover> {
            None
        }
        fn set_value(&mut self, _: &InputPermit, _: &usize, text: &str) -> bool {
            self.writes.push(self.focus);
            self.fields[self.focus] = text.into();
            true
        }
        fn set_focus(&mut self, _: &InputPermit, el: &Input) -> bool {
            self.focus = el.0;
            true
        }
        fn has_focus(&self, h: &usize) -> bool {
            *h == self.focus || *h == 1 && self.focus >= 2
        }
        fn shown_text(&self, h: &usize) -> std::task::Poll<Option<String>> {
            std::task::Poll::Ready(Some(self.fields[*h].clone()))
        }
        fn click(&mut self, _: &InputPermit, point: (f64, f64)) -> Result<(), BackendError> {
            self.next_focus = Some(point.0 as usize);
            Ok(())
        }
        fn replace_text(&mut self, el: &Input, text: &str) -> Result<(), BackendError> {
            assert_eq!(self.focus, el.0);
            self.writes.push(self.focus);
            self.fields[self.focus] = if self.reject && text == "15.01.2027" {
                "invalid".into()
            } else {
                text.into()
            };
            if self.lose_focus {
                self.focus = 0;
            }
            Ok(())
        }
    }
    #[test]
    fn a_date_waits_for_each_click_and_is_committed_before_verification() {
        let mut form = Form {
            next_focus: None,
            refuse_at: None,
            now: Instant::now(),
            focus_delay: Duration::from_millis(480),
            editing: Some(["2026".into(), "03".into(), "04".into()]),
            fields: ["untouched".into(), "2026-03-04".into()],
            focus: 0,
            writes: vec![],
            reject: false,
            lose_focus: false,
        };
        let target = ActionTarget {
            element: Input(1),
            is_below_list: false,
        };
        fill(
            &mut form,
            &InputPermit::for_test(),
            &target,
            ((1.0, 1.0), "2029-02-28"),
        )
        .unwrap();
        assert_eq!(form.fields, ["untouched", "2029-02-28"]);
    }

    #[test]
    fn a_part_failure_restores_the_original_before_returning() {
        let mut form = Form {
            editing: Some(["2026".into(), "03".into(), "04".into()]),
            next_focus: None,
            refuse_at: Some(3),
            now: Instant::now(),
            focus_delay: Duration::ZERO,
            fields: ["untouched".into(), "2026-03-04".into()],
            focus: 0,
            writes: vec![],
            reject: false,
            lose_focus: false,
        };
        let target = ActionTarget {
            element: Input(1),
            is_below_list: false,
        };
        let result = fill(
            &mut form,
            &InputPermit::for_test(),
            &target,
            ((1.0, 1.0), "2029-02-28"),
        );
        let error = result.err().unwrap();
        assert_eq!(form.fields, ["untouched", "2026-03-04"]);
        assert!(error.message.contains("restored the previous value"));
        assert!(error.message.contains("2026-03-04"));
    }

    #[test]
    fn an_unproven_order_fails_before_any_input() {
        let mut form = Form {
            next_focus: None,
            refuse_at: None,
            now: Instant::now(),
            focus_delay: Duration::ZERO,
            editing: Some(["2026".into(), "03".into(), "04".into()]),
            fields: ["untouched".into(), "2026-03-04".into()],
            focus: 0,
            writes: vec![],
            reject: false,
            lose_focus: false,
        };
        let target = ActionTarget {
            element: Input(0),
            is_below_list: false,
        };
        let result = fill(
            &mut form,
            &InputPermit::for_test(),
            &target,
            ((1.0, 1.0), "2029-02-28"),
        );
        assert!(result.is_err());
        assert_eq!(form.fields, ["untouched", "2026-03-04"]);
        assert_eq!(form.writes, [] as [usize; 0]);
    }
    #[test]
    fn patterned_fill_never_changes_the_other_field() {
        let values = [String::from("2027-11"), String::from("04.03.2026")];
        for (reject, lose_focus) in [(true, false), (true, true), (false, false)] {
            let mut form = Form {
                next_focus: None,
                refuse_at: None,
                now: Instant::now(),
                focus_delay: Duration::ZERO,
                editing: None,
                fields: values.clone(),
                focus: 0,
                writes: vec![],
                reject,
                lose_focus,
            };
            let target = ActionTarget {
                element: Input(1),
                is_below_list: false,
            };
            let result = fill(
                &mut form,
                &InputPermit::for_test(),
                &target,
                ((1.0, 1.0), "2027-01-15"),
            );
            assert_eq!(form.fields[0], values[0]);
            assert_eq!(result.is_err(), reject);
            if !reject {
                assert_eq!(form.fields[1], "15.01.2027");
            } else if lose_focus {
                assert_eq!(form.writes, [1]);
            } else {
                assert_eq!(form.fields, values);
                assert_eq!(form.writes, [1, 1]);
            }
        }
    }

    #[test]
    fn fill_refuses_an_element_that_takes_no_text_before_calling_set_value() {
        #[derive(Clone)]
        struct ReadOnlyInput;

        impl NativeElement for ReadOnlyInput {
            type Handle = usize;
            fn handle(&self) -> Option<&usize> {
                Some(&0)
            }
            fn role(&self) -> &'static str {
                "entry"
            }
            fn application(&self) -> &'static str {
                ""
            }
            fn name(&self) -> &'static str {
                "Fixed"
            }
            fn bounds(&self) -> ComputerRect {
                ComputerRect::default()
            }
            fn is_in_row(&self) -> bool {
                false
            }
            fn takes_text(&self) -> bool {
                false
            }
            fn has_several_lines(&self) -> bool {
                false
            }
            fn needs_keys(&self) -> bool {
                false
            }
            fn is_password(&self) -> bool {
                false
            }
        }

        struct SilentSetValue {
            set_value_calls: usize,
        }

        impl Desktop for SilentSetValue {
            type Element = ReadOnlyInput;
            fn now(&self) -> Instant {
                Instant::now()
            }
            fn sleep(&mut self, _: Duration) {}
            fn known(&self) -> &KnownElements<usize> {
                unreachable!()
            }
            fn read(&self, _: &usize) -> Result<ReadOnlyInput, NoState> {
                Ok(ReadOnlyInput)
            }
            fn reveal(&self, _: &InputPermit, _: &usize) -> bool {
                unreachable!()
            }
            fn calendar(&self, _: &usize) -> Field<usize> {
                Field::default()
            }
            fn press_part(&mut self, _: &InputPermit, _: &str) -> Result<(), BackendError> {
                unreachable!()
            }
            fn last_state(&self, _: &usize, _: &Element) -> ReadOnlyInput {
                unreachable!()
            }
            fn similar(&mut self, _: &usize, _: &Element) -> Vec<ReadOnlyInput> {
                unreachable!()
            }
            fn click_point(&self, _: &ReadOnlyInput) -> Option<(f64, f64)> {
                Some((1.0, 1.0))
            }
            fn cover(&self, _: (f64, f64), _: &ReadOnlyInput) -> Option<Cover> {
                None
            }
            fn set_value(&mut self, _: &InputPermit, _: &usize, _: &str) -> bool {
                // Chromium on Linux implements EditableText on `<input readonly>` and returns
                // true from SetTextContents even though the DOM value stays unchanged.
                self.set_value_calls += 1;
                true
            }
            fn set_focus(&mut self, _: &InputPermit, _: &ReadOnlyInput) -> bool {
                unreachable!()
            }
            fn has_focus(&self, _: &usize) -> bool {
                unreachable!()
            }
            fn shown_text(&self, _: &usize) -> std::task::Poll<Option<String>> {
                std::task::Poll::Ready(Some("fixed".into()))
            }
            fn click(&mut self, _: &InputPermit, _: (f64, f64)) -> Result<(), BackendError> {
                unreachable!()
            }
            fn replace_text(&mut self, _: &ReadOnlyInput, _: &str) -> Result<(), BackendError> {
                unreachable!()
            }
        }

        let mut desktop = SilentSetValue { set_value_calls: 0 };
        let target = ActionTarget {
            element: ReadOnlyInput,
            is_below_list: false,
        };
        let error = fill(
            &mut desktop,
            &InputPermit::for_test(),
            &target,
            ((1.0, 1.0), "text"),
        )
        .err()
        .expect("a read-only element must be refused before set_value");
        assert!(error.message.contains("read-only"), "{}", error.message);
        assert_eq!(desktop.set_value_calls, 0);
    }
}
