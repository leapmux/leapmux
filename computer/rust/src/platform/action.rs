//! The rules of an action that do not depend on the operating system.

use crate::backend::{BackendError, PanicHotkey};
use crate::proto::leapmux::v1::{
    computer_action, computer_input, computer_target, ComputerAction, ComputerActionEffect,
    ComputerActionEffectStatus, ComputerButtonInput, ComputerDisplay, ComputerInput,
    ComputerKeyInput, ComputerModifier, ComputerMouseButton, ComputerPosition, ComputerScroll,
    ComputerTarget, ComputerWindow, RpcErrorReason,
};
use crate::session::InputPermit;
use crate::shots::{Element, ShotRing, OCR_ROLE};

/// Where an action of the pointer acts.
#[derive(Clone, Debug, PartialEq)]
pub(crate) enum Target {
    /// An element, a line of recognized text or a pick.
    Ref(String),
    /// A part of a line of recognized text.
    LinePart { ref_id: String, text: String },
    /// A point of the desktop space, which `ComputerRect` in `computer.proto` defines.
    Desktop(f64, f64),
    /// A pixel of a screenshot.
    Shot { id: String, x: f64, y: f64 },
    /// A point from 0 to 1000 on each axis of the active display.
    Normalized(f64, f64),
}

/// A target, and its present point in the desktop space.
#[derive(Clone, Debug, PartialEq)]
pub(crate) struct Place {
    pub(crate) point: (f64, f64),
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
pub(crate) enum Button {
    Left,
    Middle,
    Right,
}

/// What an action does with the pointer.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum PointerKind {
    Move,
    Down,
    Up,
    /// The number of clicks.
    Click(u16),
    Drag,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum KeyPhase {
    Down,
    Up,
    /// Presses the key, and releases it.
    Press,
}

#[derive(Clone, Copy, Debug, PartialEq)]
pub(crate) enum WindowChange {
    Focus,
    /// The new top left corner.
    Move(f64, f64),
    /// The new size.
    Resize(f64, f64),
    Close,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum AppVerb {
    Open,
    Focus,
    Quit,
}

/// What an action does. `T` is the type of its targets: a `Target` after `Action::parse`, and a
/// `Place` after `Action::locate`.
///
/// It has no `Debug`, because it can hold a typed text, which no log may show.
pub(crate) enum Operation<T = Target> {
    Pointer {
        kind: PointerKind,
        target: T,
        /// Set only for a drag.
        end: Option<T>,
        button: Button,
        modifiers: Vec<Modifier>,
    },
    Scroll {
        /// `None` scrolls at the present position of the pointer.
        target: Option<T>,
        delta: (f64, f64),
        modifiers: Vec<Modifier>,
    },
    Key {
        phase: KeyPhase,
        key: String,
        modifiers: Vec<Modifier>,
    },
    Type(String),
    Fill {
        target: T,
        text: String,
    },
    ClipboardWrite(String),
    Menu(Vec<String>),
    App {
        verb: AppVerb,
        app: String,
    },
    /// A program and its arguments.
    Run(Vec<String>),
    Window {
        id: String,
        change: WindowChange,
    },
}

/// A checked action of an agent or of a viewer.
pub(crate) struct Action<T = Target> {
    pub(crate) expect_app: String,
    pub(crate) expect_window: String,
    pub(crate) operation: Operation<T>,
}

impl Target {
    /// # Errors
    /// Returns an error for an absent target, and for a number out of range. Each action needs its
    /// target, because an action at a point that nobody gave would change something else.
    fn parse(target: Option<ComputerTarget>) -> Result<Self, BackendError> {
        use computer_target::Target as Request;

        let target = target
            .and_then(|target| target.target)
            .ok_or_else(|| BackendError::invalid_argument("the action needs a target"))?;
        Ok(match target {
            Request::RefId(ref_id) => Self::Ref(ref_id),
            Request::Desktop(ComputerPosition { x, y }) => {
                Self::Desktop(in_range(x)?, in_range(y)?)
            }
            Request::Shot(shot) => Self::Shot {
                id: shot.shot_id,
                x: in_range(shot.x)?,
                y: in_range(shot.y)?,
            },
            Request::Normalized(ComputerPosition { x, y }) => {
                Self::Normalized(in_range(x)?, in_range(y)?)
            }
            Request::LinePart(part) => Self::LinePart {
                ref_id: part.ref_id,
                text: required(part.text, "the part of the line is empty")?,
            },
        })
    }

    /// Finds the point of the target in the desktop space.
    ///
    /// # Errors
    /// Returns an error for a point outside its screenshot, for an unknown ref, for a ref whose
    /// element is not visible, and for a part that the line does not hold exactly once.
    fn locate(self, shots: &ShotRing, display: &ComputerDisplay) -> Result<Place, BackendError> {
        let at = |x, y| Place { point: (x, y) };
        Ok(match self {
            Self::Desktop(x, y) => at(x, y),
            Self::Shot { id, x, y } => {
                let point = shots
                    .resolve_shot_point(&id, x, y)
                    .map_err(BackendError::invalid_argument)?;
                at(point.x, point.y)
            }
            Self::Normalized(x, y) => {
                let point = ShotRing::resolve_normalized(display, x, y)
                    .map_err(BackendError::invalid_argument)?;
                at(point.x, point.y)
            }
            Self::LinePart { ref_id, text } => {
                let point = shots.resolve_line_part(&ref_id, &text)?;
                at(point.x, point.y)
            }
            Self::Ref(ref_id) => {
                let element = shots.element(&ref_id).map_err(BackendError::not_found)?;
                let point = element.click_point.ok_or_else(|| not_visible(&ref_id))?;
                Place { point }
            }
        })
    }
}

/// Checks a coordinate, a distance or a size. Each system has at most 32 bits for one.
fn in_range(number: f64) -> Result<f64, BackendError> {
    if (f64::from(i32::MIN)..=f64::from(i32::MAX)).contains(&number) {
        Ok(number)
    } else {
        Err(BackendError::invalid_argument(
            "computer coordinates are out of range",
        ))
    }
}

/// Checks a name, an ID or a title.
fn required(text: String, message: &str) -> Result<String, BackendError> {
    if text.trim().is_empty() {
        Err(BackendError::invalid_argument(message))
    } else {
        Ok(text)
    }
}

impl Button {
    fn parse(button: i32) -> Result<Self, BackendError> {
        match ComputerMouseButton::try_from(button) {
            Ok(ComputerMouseButton::Unspecified | ComputerMouseButton::Left) => Ok(Self::Left),
            Ok(ComputerMouseButton::Middle) => Ok(Self::Middle),
            Ok(ComputerMouseButton::Right) => Ok(Self::Right),
            Err(_) => Err(BackendError::invalid_argument("unknown mouse button")),
        }
    }
}

impl PointerKind {
    fn clicks(count: u32) -> Result<Self, BackendError> {
        match count {
            0 => Ok(Self::Click(1)),
            1..=3 => Ok(Self::Click(count as u16)),
            _ => Err(BackendError::invalid_argument(
                "an action clicks at most three times",
            )),
        }
    }
}

impl Operation {
    fn button(kind: PointerKind, input: ComputerButtonInput) -> Result<Self, BackendError> {
        Ok(Self::Pointer {
            kind,
            target: Target::parse(input.target)?,
            end: None,
            button: Button::parse(input.button)?,
            modifiers: parse_modifiers(&input.modifiers)?,
        })
    }

    fn scroll(scroll: ComputerScroll) -> Result<Self, BackendError> {
        Ok(Self::Scroll {
            target: scroll
                .target
                .map(|target| Target::parse(Some(target)))
                .transpose()?,
            delta: (in_range(scroll.delta_x)?, in_range(scroll.delta_y)?),
            modifiers: parse_modifiers(&scroll.modifiers)?,
        })
    }

    fn key(phase: KeyPhase, input: ComputerKeyInput) -> Result<Self, BackendError> {
        if input.key.is_empty() || input.key.chars().any(char::is_control) {
            return Err(BackendError::invalid_argument("invalid key"));
        }
        Ok(Self::Key {
            phase,
            key: input.key,
            modifiers: parse_modifiers(&input.modifiers)?,
        })
    }

    fn input(input: ComputerInput) -> Result<Self, BackendError> {
        use computer_input::Event;

        match input.event.ok_or_else(no_action)? {
            Event::Move(target) => Self::button(
                PointerKind::Move,
                ComputerButtonInput {
                    target: Some(target),
                    ..Default::default()
                },
            ),
            Event::MouseDown(input) => Self::button(PointerKind::Down, input),
            Event::MouseUp(input) => Self::button(PointerKind::Up, input),
            Event::Scroll(scroll) => Self::scroll(scroll),
            Event::Press(key) => Self::key(KeyPhase::Press, key),
            Event::KeyDown(key) => Self::key(KeyPhase::Down, key),
            Event::KeyUp(key) => Self::key(KeyPhase::Up, key),
            Event::Type(text) => Ok(Self::Type(text)),
        }
    }

    fn app(verb: AppVerb, app: String) -> Result<Self, BackendError> {
        let app = required(app, "application is required")?;
        Ok(Self::App { verb, app })
    }

    fn window(id: String, change: WindowChange) -> Result<Self, BackendError> {
        let id = required(id, "window ID is required")?;
        Ok(Self::Window { id, change })
    }
}

fn no_action() -> BackendError {
    BackendError::invalid_argument("the action is missing")
}

impl Action {
    /// Checks each value of an action, and leaves no open question to a backend.
    ///
    /// # Errors
    /// Returns an error for:
    /// - an absent action, and an absent target, except the one of a scroll
    /// - an unknown button or modifier, and more than three clicks
    /// - a number that is not finite or not in the range of `i32`, and a size that is not positive
    /// - an empty key, application, window, menu or command
    pub(crate) fn parse(action: ComputerAction) -> Result<Self, BackendError> {
        use computer_action::Action as Request;

        let operation = match action.action.ok_or_else(no_action)? {
            Request::Input(input) => Operation::input(input)?,
            Request::Click(click) => Operation::Pointer {
                kind: PointerKind::clicks(click.click_count)?,
                target: Target::parse(click.target)?,
                end: None,
                button: Button::parse(click.button)?,
                modifiers: parse_modifiers(&click.modifiers)?,
            },
            Request::Drag(drag) => Operation::Pointer {
                kind: PointerKind::Drag,
                target: Target::parse(drag.from)?,
                end: Some(Target::parse(drag.to)?),
                button: Button::parse(drag.button)?,
                modifiers: parse_modifiers(&drag.modifiers)?,
            },
            Request::Fill(fill) => Operation::Fill {
                target: Target::parse(fill.target)?,
                text: fill.text,
            },
            Request::ClipboardWrite(text) => Operation::ClipboardWrite(text),
            Request::Menu(path) => {
                if path.items.is_empty() || path.items.iter().any(|item| item.trim().is_empty()) {
                    return Err(BackendError::invalid_argument("menu path is required"));
                }
                Operation::Menu(path.items)
            }
            Request::AppOpen(app) => Operation::app(AppVerb::Open, app)?,
            Request::AppFocus(app) => Operation::app(AppVerb::Focus, app)?,
            Request::AppQuit(app) => Operation::app(AppVerb::Quit, app)?,
            Request::AppRun(command) => {
                if command
                    .args
                    .first()
                    .is_none_or(|program| program.trim().is_empty())
                {
                    return Err(BackendError::invalid_argument("a program is required"));
                }
                Operation::Run(command.args)
            }
            Request::WindowFocus(id) => Operation::window(id, WindowChange::Focus)?,
            Request::WindowMove(change) => {
                let ComputerPosition { x, y } = change.position.ok_or_else(|| {
                    BackendError::invalid_argument("the new position of the window is required")
                })?;
                let corner = WindowChange::Move(in_range(x)?, in_range(y)?);
                Operation::window(change.window_id, corner)?
            }
            Request::WindowResize(change) => {
                if !(change.width > 0.0 && change.height > 0.0) {
                    return Err(BackendError::invalid_argument(
                        "window dimensions must be positive",
                    ));
                }
                let size = WindowChange::Resize(in_range(change.width)?, in_range(change.height)?);
                Operation::window(change.window_id, size)?
            }
            Request::WindowClose(id) => Operation::window(id, WindowChange::Close)?,
        };
        Ok(Self {
            expect_app: action.expect_app,
            expect_window: action.expect_window,
            operation,
        })
    }

    /// Finds the point of each target.
    ///
    /// # Errors
    /// Returns the error of `Target::locate`.
    pub(crate) fn locate(
        self,
        shots: &ShotRing,
        display: &ComputerDisplay,
    ) -> Result<Action<Place>, BackendError> {
        let locate = |target: Target| target.locate(shots, display);
        let operation = match self.operation {
            Operation::Pointer {
                kind,
                target,
                end,
                button,
                modifiers,
            } => Operation::Pointer {
                kind,
                target: locate(target)?,
                end: end.map(locate).transpose()?,
                button,
                modifiers,
            },
            Operation::Scroll {
                target,
                delta,
                modifiers,
            } => Operation::Scroll {
                target: target.map(locate).transpose()?,
                delta,
                modifiers,
            },
            Operation::Fill { target, text } => Operation::Fill {
                target: locate(target)?,
                text,
            },
            Operation::Key {
                phase,
                key,
                modifiers,
            } => Operation::Key {
                phase,
                key,
                modifiers,
            },
            Operation::Type(text) => Operation::Type(text),
            Operation::ClipboardWrite(text) => Operation::ClipboardWrite(text),
            Operation::Menu(path) => Operation::Menu(path),
            Operation::App { verb, app } => Operation::App { verb, app },
            Operation::Run(command) => Operation::Run(command),
            Operation::Window { id, change } => Operation::Window { id, change },
        };
        Ok(Action {
            expect_app: self.expect_app,
            expect_window: self.expect_window,
            operation,
        })
    }
}

impl<T> Operation<T> {
    /// Returns where the pointer is after the action: its target, or the end of a drag. `None` for
    /// an action that moves no pointer.
    pub(crate) fn last_target(&self) -> Option<&T> {
        match self {
            Self::Pointer { target, end, .. } => Some(end.as_ref().unwrap_or(target)),
            Self::Scroll { target, .. } => target.as_ref(),
            Self::Fill { target, .. } => Some(target),
            Self::Key { .. }
            | Self::Type(_)
            | Self::ClipboardWrite(_)
            | Self::Menu(_)
            | Self::App { .. }
            | Self::Run(_)
            | Self::Window { .. } => None,
        }
    }

    /// Reports whether the action moves or presses the pointer, or turns its wheel.
    pub(crate) fn is_pointer_input(&self) -> bool {
        matches!(self, Self::Pointer { .. } | Self::Scroll { .. })
    }

    /// Reports whether the action only ends a press. No check may refuse it, because the key or
    /// the button would stay down.
    pub(crate) fn is_release(&self) -> bool {
        matches!(
            self,
            Self::Pointer {
                kind: PointerKind::Up,
                ..
            } | Self::Key {
                phase: KeyPhase::Up,
                ..
            }
        )
    }

    /// Returns whether a picture of the desktop can show what this action does. The content of the
    /// clipboard has no place on the desktop, so a comparison finds nothing, or a change that
    /// something else made.
    pub(crate) const fn shows_on_desktop(&self) -> bool {
        !matches!(self, Self::ClipboardWrite(_))
    }

    /// Limits the effect that a comparison of the desktop found to what it proves for this action.
    /// The desktop accepted the action already, and that confirms one that no picture shows.
    ///
    /// The desktop shows the result of some actions only after a program started or ended, so a
    /// desktop without a change then proves nothing. An agent repeats an action without an effect.
    pub(crate) fn proven_effect(&self, mut effect: ComputerActionEffect) -> ComputerActionEffect {
        if matches!(
            self,
            Self::Pointer {
                kind: PointerKind::Drag,
                ..
            }
        ) {
            // A change of pixels can show just a selection or a hover.
            effect.set_status(ComputerActionEffectStatus::Unverified);
            effect.error_message="Check the target before repeating the drag. A change on screen does not prove that the target accepted the drop.".into();
            return effect;
        }
        if !self.shows_on_desktop() {
            return ComputerActionEffect {
                status: ComputerActionEffectStatus::Confirmed as i32,
                ..Default::default()
            };
        }
        let takes_effect_later = matches!(
            self,
            Self::App {
                verb: AppVerb::Open | AppVerb::Quit,
                ..
            } | Self::Run(_)
        );
        if takes_effect_later && effect.status() == ComputerActionEffectStatus::None {
            effect.set_status(ComputerActionEffectStatus::Unverified);
        }
        effect
    }
}

pub(crate) fn unavailable() -> BackendError {
    BackendError::unavailable("the current desktop cannot perform the requested action")
}

/// # Errors
/// Returns an error for an input that the system or the stop shortcut refused.
pub(crate) fn require_dispatched(
    permit: &InputPermit,
    dispatched: bool,
) -> Result<(), BackendError> {
    if dispatched {
        return Ok(());
    }
    permit.check()?;
    Err(unavailable())
}

/// The error for an element that has no part on the screen.
fn not_visible(ref_id: &str) -> BackendError {
    BackendError::failed_precondition(
        RpcErrorReason::Unspecified,
        format!(
            "element {ref_id} is not visible. Scroll to it, or bring its window to the front. Then \
             take a new snapshot"
        ),
    )
}

/// Where the element of a ref is at the time of an action.
///
/// Only another window prevents the action. The element on top inside the same window says nothing,
/// because a web page and a toolkit put layers over their fields.
pub(crate) enum Lookup<E> {
    Found {
        element: E,
        /// The present point of the element, also after it moved.
        point: (f64, f64),
    },
    /// The application has no such element any more.
    Gone,
    /// The element has another name now, such as a row of a list that shows another file.
    Renamed(String),
    /// No part of the element is on the screen.
    Hidden,
    /// Another window is above the element: one of another application, or one with a title of the
    /// same application.
    Covered(ComputerWindow),
    /// An open list or menu of the same application is above the element, and the action is a click.
    /// The click would take an entry of the list.
    BelowList,
}

impl<E> Lookup<E> {
    /// # Errors
    /// Returns the reason for the agent, with its next step.
    fn found(self, ref_id: &str) -> Result<(E, (f64, f64)), BackendError> {
        let refuse = |message| {
            Err(BackendError::failed_precondition(
                RpcErrorReason::Unspecified,
                message,
            ))
        };
        match self {
            Self::Found { element, point } => Ok((element, point)),
            Self::Gone => Err(BackendError::not_found(format!(
                "element {ref_id} is gone. Take a new snapshot"
            ))),
            Self::Renamed(name) => Err(BackendError::not_found(format!(
                "element {ref_id} is {name:?} now. Find the element again, and use its new ref"
            ))),
            Self::Hidden => Err(not_visible(ref_id)),
            Self::Covered(window) => {
                let cover = if window.title.is_empty() {
                    format!("a window of {}", window.app_name)
                } else {
                    format!("the window {:?} of {}", window.title, window.app_name)
                };
                refuse(format!(
                    "{cover} covers element {ref_id}. Move or close that window, or focus the one \
                     with the element"
                ))
            }
            Self::BelowList => refuse(format!(
                "an open list or menu covers element {ref_id}. Press Escape to close it, or click \
                 its entry by the ref of the entry"
            )),
        }
    }
}

/// A date or time picker accepts one part at a time.
#[cfg(target_os = "macos")]
pub(crate) fn segmented_field_effect() -> ComputerActionEffect {
    ComputerActionEffect {
        status: ComputerActionEffectStatus::Unverified as i32,
        error_message: "LeapMux entered nothing. Click each part of the date or time in the order shown. Use press for each digit, then press Tab and check the result".into(),
        ..Default::default()
    }
}

/// The error for a `fill` of an element that is no field.
pub(crate) fn takes_no_text() -> BackendError {
    BackendError::failed_precondition(
        RpcErrorReason::Unspecified,
        "this element takes no text. Take a snapshot, and fill an input field that is not \
         read-only. For another control, such as a list or a date, click it and use the keys",
    )
}

/// The error for a field that did not take the focus. The text would go to another place.
pub(crate) fn takes_no_focus() -> BackendError {
    BackendError::failed_precondition(
        RpcErrorReason::Unspecified,
        "the field did not take the focus, so LeapMux typed nothing. Take a screenshot, click the \
         field, and then type the text",
    )
}

/// Returns the text that LeapMux can type into a field.
///
/// A field with one line gets no line break, as in a browser when a page or the clipboard gives it
/// such a text. The key of a line break would send the form.
///
/// # Errors
/// Returns an error for a tab character. Its key moves the focus, so the rest of the text would
/// arrive in another field.
pub(crate) fn text_for_keys(text: &str, has_several_lines: bool) -> Result<String, BackendError> {
    if text.contains('\t') {
        return Err(BackendError::invalid_argument(
            "this field cannot get a tab character, because the key moves to the next field. \
             Remove it from the text",
        ));
    }
    Ok(if has_several_lines {
        text.into()
    } else {
        text.replace(['\r', '\n'], "")
    })
}

/// Only a value from the target field can confirm a fill. A change elsewhere on the
/// screen, including a focus ring, gives no evidence about the text.
pub(crate) enum FieldValue {
    Text(String),
    Password,
    Missing,
    Interrupted,
}

pub(crate) fn filled_effect(
    mut effect: ComputerActionEffect,
    text: &str,
    value: &FieldValue,
) -> ComputerActionEffect {
    use ComputerActionEffectStatus::{Confirmed, None as NoEffect, Unverified};
    let note = match value {
        FieldValue::Text(shown) if !shown.is_empty() && is_same_text(shown, text) => {
            effect.set_status(Confirmed);
            return effect;
        }
        FieldValue::Text(shown) if !shown.is_empty() => {
            effect.set_status(Unverified);
            if text.contains('\n') {
                "The field shows another text. An editor can indent \
                 lines by itself. Write the text with `clipboard write`, and paste it"
            } else {
                "The field shows another text. The application may format its text. Check the result"
            }
        }
        FieldValue::Password => "LeapMux never reads the text of a password field. Check the result in the application",
        FieldValue::Missing | FieldValue::Text(_) => "The field shows no text. Another field may have received it, or the editor may hide its text. Check a screenshot before continuing",
        FieldValue::Interrupted => "",
    };
    if effect.status() != NoEffect {
        effect.set_status(Unverified);
    }
    effect.error_message = note.into();
    effect
}

/// Compares two texts of a field. A field can end its lines in another way, and add a line break
/// at the end.
pub(crate) fn is_same_text(value: &str, text: &str) -> bool {
    if value == text {
        return true;
    }
    let lines = |s: &str| s.replace("\r\n", "\n").replace('\r', "\n");
    let shown = lines(value);
    let requested = lines(text);
    shown == requested
        || (!requested.is_empty() && shown.strip_suffix('\n') == Some(requested.as_str()))
}

/// What an action does with the element of a ref.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Use {
    Click,
    Fill,
}

/// Reports whether an element of an application is still the same one when its name was `old` and is
/// `new` now. `is_in_row` is for a row of a list and for each part of a row.
///
/// The count at the end of a name can change, such as the one of the new messages. Outside a list
/// each number can change, such as a size. A list can use one element for another entry after a
/// scroll, and then a number often distinguishes the entries.
///
/// A field that takes text needs no such check, because a click on it only gives it the focus. Its
/// name can hold a state: a terminal of Visual Studio Code adds the program that runs.
pub(crate) fn is_same_name(is_in_row: bool, old: &str, new: &str) -> bool {
    let has_letters = |name: &str| name.chars().any(char::is_alphabetic);
    if old == new {
        return true;
    }
    if !has_letters(old) || !has_letters(new) {
        return false;
    }
    let without_numbers = |name: &str| -> String {
        let name = without_count(name).chars();
        name.filter(|c| !c.is_numeric() && !matches!(c, '.' | ','))
            .collect()
    };
    without_count(old) == without_count(new)
        || !is_in_row && without_numbers(old) == without_numbers(new)
}

/// Removes the count in brackets at the end of a name, as in "Inbox (3)".
fn without_count(name: &str) -> &str {
    let count = name
        .strip_suffix(')')
        .and_then(|name| name.rsplit_once('('))
        .filter(|(_, count)| {
            count
                .chars()
                .all(|c| c.is_numeric() || matches!(c, '+' | ','))
        });
    count.map_or(name, |(name, _)| name).trim_end()
}

/// The elements that the refs of an action describe: the one of the target, and the one of the end of
/// a drag.
///
/// # Errors
/// Returns an error for a ref that the session does not know.
pub(crate) fn expected_elements(
    shots: &ShotRing,
    operation: &Operation,
) -> Result<[Option<Element>; 2], BackendError> {
    let places = match operation {
        Operation::Fill { target, .. } => [Some(target), None],
        Operation::Scroll { target, .. } => [target.as_ref(), None],
        Operation::Pointer {
            kind: PointerKind::Click(_) | PointerKind::Down | PointerKind::Drag | PointerKind::Move,
            target,
            end,
            ..
        } => [Some(target), end.as_ref()],
        _ => [None, None],
    };
    let mut expected = [None, None];
    for (place, expected) in places.into_iter().zip(&mut expected) {
        let Some(Target::Ref(ref_id)) = place else {
            continue;
        };
        let element = shots.element(ref_id).map_err(BackendError::not_found)?;
        if !element.offscreen
            && matches!(
                operation,
                Operation::Scroll { .. }
                    | Operation::Pointer {
                        kind: PointerKind::Move,
                        ..
                    }
            )
        {
            continue;
        }
        // The text recognition knows an area of the picture, and no element.
        *expected = (element.role != OCR_ROLE).then(|| element.clone());
    }
    Ok(expected)
}

/// Finds each element of `expected_elements`, and moves the action to its present place. Returns the
/// element of the target, or `None` for an action without such a ref.
///
/// A search can poll the backend, so nothing here has a borrowed part of the session.
///
/// # Errors
/// Returns an error for a ref whose element the action cannot reach, and the one of `find`.
pub(crate) fn locate_elements<E>(
    expected: [Option<Element>; 2],
    operation: &mut Operation,
    mut find: impl FnMut(&Element) -> Result<Lookup<E>, BackendError>,
) -> Result<Option<E>, BackendError> {
    // Revealing the destination can move the source. Resolve both again after the last scroll.
    let mut expected = expected;
    if matches!(
        operation,
        Operation::Pointer {
            kind: PointerKind::Drag,
            ..
        }
    ) && expected.iter().flatten().any(|el| el.offscreen)
    {
        for el in expected.iter_mut().flatten().filter(|el| el.offscreen) {
            find(el)?.found("drag target")?;
            el.offscreen = false;
        }
    }
    let places = match operation {
        Operation::Fill { target, .. } => [Some(target), None],
        Operation::Pointer { target, end, .. } => [Some(target), end.as_mut()],
        Operation::Scroll { target, .. } => [target.as_mut(), None],
        _ => [None, None],
    };
    let mut first = None;
    for (place, expected) in places.into_iter().zip(expected) {
        let Some((place, expected)) = place.zip(expected) else {
            continue;
        };
        let Target::Ref(ref_id) = place else {
            unreachable!("only a ref has an expected element");
        };
        let (element, (x, y)) = find(&expected)?.found(ref_id)?;
        *place = Target::Desktop(x, y);
        first.get_or_insert(element);
    }
    Ok(first)
}

/// Returns the pointer position for the reply to an action.
pub(crate) fn reported_pointer(operation: &Operation<Place>) -> Option<ComputerPosition> {
    let (x, y) = operation.last_target()?.point;
    Some(ComputerPosition { x, y })
}

/// Compares the focused window with `expect_app` and `expect_window` of the action. A release
/// always passes.
///
/// # Errors
/// Returns `ComputerExpectationMismatch` when a text does not match, also without a focused
/// window.
pub(crate) fn require_expected_target<T>(
    action: &Action<T>,
    focused: Option<&ComputerWindow>,
) -> Result<(), BackendError> {
    if action.operation.is_release() {
        return Ok(());
    }
    let contains = |text: &str, expected: &str| {
        text.to_lowercase()
            .contains(&expected.trim().to_lowercase())
    };
    let mismatch = |what: &str, expected: &str| {
        BackendError::failed_precondition(
            RpcErrorReason::ComputerExpectationMismatch,
            format!("the {what} does not match {expected:?}"),
        )
    };
    let has_app = focused.is_some_and(|window| {
        contains(&window.app_name, &action.expect_app)
            || contains(&window.app_id, &action.expect_app)
    });
    if !action.expect_app.is_empty() && !has_app {
        return Err(mismatch("focused application", &action.expect_app));
    }
    let has_title = focused.is_some_and(|window| contains(&window.title, &action.expect_window));
    if !action.expect_window.is_empty() && !has_title {
        return Err(mismatch(
            "title of the focused window",
            &action.expect_window,
        ));
    }
    Ok(())
}

/// The names that `KeyboardEvent.key` of a browser gives to the keys that print no character,
/// except the keys that no backend can press, such as `CapsLock`. The viewer sends these names,
/// so the key table of each backend must have all of them.
#[cfg(test)]
pub(crate) const BROWSER_KEY_NAMES: [&str; 38] = [
    "Alt",
    "ArrowDown",
    "ArrowLeft",
    "ArrowRight",
    "ArrowUp",
    "Backspace",
    "Control",
    "Delete",
    "End",
    "Enter",
    "Escape",
    "F1",
    "F2",
    "F3",
    "F4",
    "F5",
    "F6",
    "F7",
    "F8",
    "F9",
    "F10",
    "F11",
    "F12",
    "F13",
    "F14",
    "F15",
    "F16",
    "F17",
    "F18",
    "F19",
    "F20",
    "Home",
    "Insert",
    "Meta",
    "PageDown",
    "PageUp",
    "Shift",
    "Tab",
];

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Modifier {
    Control,
    Alt,
    Shift,
    Meta,
}

impl Modifier {
    /// Returns the modifier that a key name gives, or `None` for every other key.
    pub(crate) fn parse(value: &str) -> Option<Self> {
        match value.trim().to_ascii_lowercase().as_str() {
            "ctrl" | "control" | "control_l" => Some(Self::Control),
            "alt" | "option" | "opt" | "alt_l" => Some(Self::Alt),
            "shift" | "shift_l" => Some(Self::Shift),
            "meta" | "super" | "command" | "cmd" | "win" | "super_l" => Some(Self::Meta),
            _ => None,
        }
    }

    pub(crate) fn key_name(self) -> &'static str {
        match self {
            Self::Control => "Control",
            Self::Alt => "Alt",
            Self::Shift => "Shift",
            Self::Meta => "Meta",
        }
    }
}

/// The name under which `HeldInputs` keeps a pressed key. Each alias of a modifier gives the same
/// name, so that the release of `Control` also ends a press of `ctrl`.
pub(crate) fn held_key_name(key: &str) -> &str {
    Modifier::parse(key).map_or(key, |modifier| modifier.key_name())
}

fn parse_modifiers(values: &[i32]) -> Result<Vec<Modifier>, BackendError> {
    let mut modifiers = Vec::new();
    for value in values {
        let modifier = match ComputerModifier::try_from(*value) {
            Ok(ComputerModifier::Control) => Modifier::Control,
            Ok(ComputerModifier::Alt) => Modifier::Alt,
            Ok(ComputerModifier::Shift) => Modifier::Shift,
            Ok(ComputerModifier::Meta) => Modifier::Meta,
            Ok(ComputerModifier::Unspecified) | Err(_) => {
                return Err(BackendError::invalid_argument("unknown key modifier"));
            }
        };
        if !modifiers.contains(&modifier) {
            modifiers.push(modifier);
        }
    }
    Ok(modifiers)
}

/// Refuses a remote press of the stop shortcut. The pause after the shortcut says that someone
/// pressed it on the computer, and a hot key of Windows does not tell who pressed its keys.
///
/// Call it for a physical desktop, before the first event of the action. A virtual desktop has no
/// local user, so the shortcut is an ordinary key there.
///
/// `held` gives each modifier that LeapMux already holds down on the desktop. A monitor compares
/// the modifiers when Escape goes down, so nothing else needs a check. A release always passes.
///
/// # Errors
/// Returns an error for the shortcut.
pub(crate) fn refuse_stop_shortcut<T>(
    operation: &Operation<T>,
    held: impl IntoIterator<Item = Modifier>,
    shortcut: PanicHotkey,
) -> Result<(), BackendError> {
    let Operation::Key {
        phase: KeyPhase::Down | KeyPhase::Press,
        key,
        modifiers,
    } = operation
    else {
        return Ok(());
    };
    // The names of Escape in the key table of each backend, which also ignores the spaces.
    let is_escape = ["escape", "esc"]
        .iter()
        .any(|name| key.trim().eq_ignore_ascii_case(name));
    let down: Vec<_> = modifiers.iter().copied().chain(held).collect();
    let is_down = |modifier| down.contains(&modifier);
    if is_escape
        && shortcut.matches(
            is_down(Modifier::Control),
            is_down(Modifier::Alt),
            is_down(Modifier::Shift),
        )
    {
        return Err(BackendError::invalid_argument(
            "Only the person at the computer can press the stop shortcut",
        ));
    }
    Ok(())
}

/// Refuses the start of a program. Only Linux has it.
///
/// # Errors
/// Returns an error for the start of a program.
#[cfg(any(target_os = "macos", target_os = "windows", test))]
pub(crate) fn refuse_program<T>(operation: &Operation<T>) -> Result<(), BackendError> {
    if matches!(operation, Operation::Run(_)) {
        return Err(BackendError::invalid_argument(
            "Only a Linux desktop can start a program",
        ));
    }
    Ok(())
}

pub(super) fn with_modifiers<T>(
    adapter: &mut T,
    modifiers: &[Modifier],
    mut send: impl FnMut(&mut T, Modifier, bool) -> bool,
    run: impl FnOnce(&mut T) -> bool,
) -> bool {
    let pressed = modifiers
        .iter()
        .take_while(|&&key| send(adapter, key, true))
        .count();
    let mut ok = pressed == modifiers.len() && run(adapter);
    for &key in modifiers[..pressed].iter().rev() {
        ok &= send(adapter, key, false);
    }
    ok
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum PointerPhase {
    Down,
    Drag,
    Up,
}

pub(super) fn drag(
    start: (f64, f64),
    end: (f64, f64),
    mut pause: impl FnMut(std::time::Duration),
    mut send: impl FnMut((f64, f64), PointerPhase) -> bool,
) -> bool {
    if !send(start, PointerPhase::Down) {
        return false;
    }
    // The receiving process must see motion after it starts dragging. Give it
    // time to process the last move before releasing over the destination.
    let mut previous = start;
    for step in 1..=8 {
        pause(std::time::Duration::from_millis(16));
        let t = f64::from(step) / 8.0;
        let point = if step == 8 {
            end
        } else {
            (
                start.0 + (end.0 - start.0) * t,
                start.1 + (end.1 - start.1) * t,
            )
        };
        if !send(point, PointerPhase::Drag) {
            let _ = send(previous, PointerPhase::Up);
            return false;
        }
        previous = point;
    }
    pause(std::time::Duration::from_millis(80));
    send(end, PointerPhase::Up)
}

/// The actions of the tests, as the Worker sends them.
#[cfg(test)]
#[expect(
    clippy::unnecessary_wraps,
    reason = "an action takes an optional target"
)]
pub(crate) mod samples {
    use super::{
        computer_action, computer_input, computer_target, ComputerAction, ComputerButtonInput,
        ComputerInput, ComputerKeyInput, ComputerModifier, ComputerMouseButton, ComputerPosition,
        ComputerScroll, ComputerTarget,
    };
    use crate::proto::leapmux::v1::{
        ComputerClick, ComputerCommand, ComputerDrag, ComputerFill, ComputerMenuPath,
        ComputerShotPosition, ComputerWindowMove, ComputerWindowResize,
    };
    use computer_action::Action as Kind;
    use computer_input::Event;
    use computer_target::Target;

    /// Each action of the pointer, as `action` takes it.
    pub(crate) const POINTER_ACTIONS: [&str; 7] = [
        "move",
        "mouse_down",
        "mouse_up",
        "click",
        "dblclick",
        "triple_click",
        "drag",
    ];

    impl From<Target> for ComputerTarget {
        fn from(target: Target) -> Self {
            Self {
                target: Some(target),
            }
        }
    }

    pub(crate) fn at(x: f64, y: f64) -> Option<ComputerTarget> {
        Some(Target::Desktop(ComputerPosition { x, y }).into())
    }

    pub(crate) fn by_ref(ref_id: &str) -> Option<ComputerTarget> {
        Some(Target::RefId(ref_id.into()).into())
    }

    pub(crate) fn in_shot(shot_id: &str, x: f64, y: f64) -> Option<ComputerTarget> {
        let shot_id = shot_id.into();
        Some(Target::Shot(ComputerShotPosition { shot_id, x, y }).into())
    }

    pub(crate) fn normalized(x: f64, y: f64) -> Option<ComputerTarget> {
        Some(Target::Normalized(ComputerPosition { x, y }).into())
    }

    pub(crate) fn clipboard_write(text: &str) -> ComputerAction {
        of(Kind::ClipboardWrite(text.into()))
    }

    pub(crate) fn of(action: Kind) -> ComputerAction {
        ComputerAction {
            action: Some(action),
            ..Default::default()
        }
    }

    pub(crate) fn input(event: Event) -> ComputerAction {
        of(Kind::Input(ComputerInput { event: Some(event) }))
    }

    /// An action of the pointer, or a `fill` with the text "new text". A drag also ends at the
    /// target.
    pub(crate) fn action(kind: &str, target: Option<ComputerTarget>) -> ComputerAction {
        let button = || ComputerButtonInput {
            target: target.clone(),
            ..Default::default()
        };
        let click = |click_count| {
            of(Kind::Click(ComputerClick {
                target: target.clone(),
                click_count,
                ..Default::default()
            }))
        };
        match kind {
            "move" => input(Event::Move(target.unwrap_or_default())),
            "mouse_down" => input(Event::MouseDown(button())),
            "mouse_up" => input(Event::MouseUp(button())),
            "click" => click(1),
            "dblclick" => click(2),
            "triple_click" => click(3),
            "drag" => drag(target.clone(), target),
            "scroll" => scroll(target, (0.0, 0.0)),
            "fill" => fill(target, "new text"),
            other => panic!("{other} is no action on a target"),
        }
    }

    pub(crate) fn drag(from: Option<ComputerTarget>, to: Option<ComputerTarget>) -> ComputerAction {
        of(Kind::Drag(ComputerDrag {
            from,
            to,
            ..Default::default()
        }))
    }

    pub(crate) fn scroll(
        target: Option<ComputerTarget>,
        (delta_x, delta_y): (f64, f64),
    ) -> ComputerAction {
        input(Event::Scroll(ComputerScroll {
            target,
            delta_x,
            delta_y,
            modifiers: Vec::new(),
        }))
    }

    pub(crate) fn fill(target: Option<ComputerTarget>, text: &str) -> ComputerAction {
        let text = text.into();
        of(Kind::Fill(ComputerFill { target, text }))
    }

    /// An action of one key: `press`, `key_down` or `key_up`.
    pub(crate) fn key(kind: &str, key: &str) -> ComputerAction {
        let key = ComputerKeyInput {
            key: key.into(),
            modifiers: Vec::new(),
        };
        input(match kind {
            "press" => Event::Press(key),
            "key_down" => Event::KeyDown(key),
            "key_up" => Event::KeyUp(key),
            other => panic!("{other} is no action of a key"),
        })
    }

    /// As `key`, for a text such as `Ctrl+Shift+p`.
    pub(crate) fn chord(kind: &str, text: &str) -> ComputerAction {
        if text == "+" {
            return key(kind, text);
        }
        let mut names: Vec<_> = text.split('+').collect();
        let name = names.pop().expect("the text has a key");
        let modifiers: Vec<_> = names
            .into_iter()
            .map(|name| match super::Modifier::parse(name) {
                Some(super::Modifier::Control) => ComputerModifier::Control,
                Some(super::Modifier::Alt) => ComputerModifier::Alt,
                Some(super::Modifier::Shift) => ComputerModifier::Shift,
                Some(super::Modifier::Meta) => ComputerModifier::Meta,
                None => panic!("{name} is no modifier"),
            })
            .collect();
        with_modifiers(key(kind, name), &modifiers)
    }

    pub(crate) fn text(text: &str) -> ComputerAction {
        input(Event::Type(text.into()))
    }

    pub(crate) fn menu(items: &[&str]) -> ComputerAction {
        of(Kind::Menu(ComputerMenuPath {
            items: items.iter().map(|&item| item.into()).collect(),
        }))
    }

    pub(crate) fn app(kind: &str, app: &str) -> ComputerAction {
        let app = app.into();
        of(match kind {
            "app_open" => Kind::AppOpen(app),
            "app_focus" => Kind::AppFocus(app),
            "app_quit" => Kind::AppQuit(app),
            other => panic!("{other} is no action on an application"),
        })
    }

    /// Starts a program.
    pub(crate) fn run(args: &[&str]) -> ComputerAction {
        let args = args.iter().map(|&arg| arg.into()).collect();
        of(Kind::AppRun(ComputerCommand { args }))
    }

    /// An action on a window. `x` and `y` are its new corner, or its new size.
    pub(crate) fn window(kind: &str, window_id: &str, x: f64, y: f64) -> ComputerAction {
        let window_id = window_id.into();
        of(match kind {
            "window_focus" => Kind::WindowFocus(window_id),
            "window_move" => Kind::WindowMove(ComputerWindowMove {
                window_id,
                position: Some(ComputerPosition { x, y }),
            }),
            "window_resize" => Kind::WindowResize(ComputerWindowResize {
                window_id,
                width: x,
                height: y,
            }),
            "window_close" => Kind::WindowClose(window_id),
            other => panic!("{other} is no action on a window"),
        })
    }

    /// The same action with the focused window that it expects.
    pub(crate) fn expecting(action: ComputerAction, app: &str, window: &str) -> ComputerAction {
        ComputerAction {
            expect_app: app.into(),
            expect_window: window.into(),
            ..action
        }
    }

    /// The same action of the pointer with another button.
    pub(crate) fn with_button(
        mut action: ComputerAction,
        button: ComputerMouseButton,
    ) -> ComputerAction {
        *match &mut action.action {
            Some(Kind::Click(click)) => &mut click.button,
            Some(Kind::Drag(drag)) => &mut drag.button,
            Some(Kind::Input(ComputerInput {
                event: Some(Event::MouseDown(input) | Event::MouseUp(input)),
            })) => &mut input.button,
            _ => panic!("the action has no button"),
        } = button as i32;
        action
    }

    /// The same action of the pointer or of a key with these modifiers.
    pub(crate) fn with_modifiers(
        mut action: ComputerAction,
        modifiers: &[ComputerModifier],
    ) -> ComputerAction {
        *match &mut action.action {
            Some(Kind::Click(click)) => &mut click.modifiers,
            Some(Kind::Drag(drag)) => &mut drag.modifiers,
            Some(Kind::Input(ComputerInput { event: Some(event) })) => match event {
                Event::MouseDown(input) | Event::MouseUp(input) => &mut input.modifiers,
                Event::Scroll(scroll) => &mut scroll.modifiers,
                Event::Press(key) | Event::KeyDown(key) | Event::KeyUp(key) => &mut key.modifiers,
                Event::Move(_) | Event::Type(_) => panic!("the action has no modifiers"),
            },
            _ => panic!("the action has no modifiers"),
        } = modifiers.iter().map(|&modifier| modifier as i32).collect();
        action
    }
}

#[cfg(test)]
mod tests {
    use super::samples::{self, at, by_ref};
    use super::*;
    use crate::proto::leapmux::v1::{
        ComputerClick, ComputerMenuPath, ComputerRect, ComputerWindowMove,
    };
    use crate::shots::{click_point, RefSource};
    use computer_action::Action as Kind;

    fn operation(action: ComputerAction) -> Operation {
        match Action::parse(action) {
            Ok(action) => action.operation,
            Err(error) => panic!("{error:?}"),
        }
    }

    /// The message of a refusal. Each one is an invalid argument.
    fn refusal(action: ComputerAction) -> String {
        let error = Action::parse(action).err().expect("the action is refused");
        assert_eq!(
            (error.code, error.reason),
            (3, RpcErrorReason::Unspecified),
            "{}",
            error.message
        );
        error.message
    }

    /// An action whose points are known already.
    fn located(action: ComputerAction) -> Operation<Place> {
        match Action::parse(action)
            .and_then(|action| action.locate(&ShotRing::default(), &ComputerDisplay::default()))
        {
            Ok(action) => action.operation,
            Err(error) => panic!("{error:?}"),
        }
    }

    #[test]
    fn a_name_stays_the_same_with_another_count() {
        for is_in_row in [false, true] {
            let same = |old, new| is_same_name(is_in_row, old, new);
            assert!(same("Inbox (3)", "Inbox (12)") && same("Inbox", "Inbox (99+)"));
            assert!(same("", "") && !same("Play", "Pause") && !same("Delete", "Delete all"));
            // A name without a letter has only its number.
            assert!(!same("1", "2") && !same("(1)", "(2)"));
        }
        assert!(is_same_name(false, "Work - 25.3 MB", "Work - 127 MB"));
        assert!(!is_same_name(true, "part 1.txt", "part 2.txt"));
        assert!(!is_same_name(true, "copy (1).txt", "copy (2).txt"));
    }

    #[test]
    fn a_field_with_one_line_gets_no_line_break() {
        let text = |text, lines| text_for_keys(text, lines).unwrap();
        assert_eq!(text("Maria\r\n", false), "Maria");
        assert_eq!(text("first\nsecond", true), "first\nsecond");
        assert_eq!(text("", false), "");
    }

    #[test]
    fn a_text_with_a_tab_is_refused_before_a_part_of_it_reaches_another_field() {
        for has_several_lines in [false, true] {
            let error = text_for_keys("user\tpassword", has_several_lines).unwrap_err();
            assert!(!error.message.contains("user"), "{}", error.message);
        }
    }

    #[test]
    fn a_fill_preserves_the_line_breaks_in_the_request() {
        assert!(!is_same_text("onetwo", "one\rtwo"));
        assert!(!is_same_text("one", "one\n\n"));
        assert!(is_same_text("one\r\ntwo\n", "one\ntwo"));
    }

    #[test]
    fn the_text_of_a_field_after_a_fill_decides_its_effect() {
        let unchanged = || ComputerActionEffect {
            status: ComputerActionEffectStatus::None as i32,
            ..Default::default()
        };
        let effect =
            |text, value: &str| filled_effect(unchanged(), text, &FieldValue::Text(value.into()));
        let confirmed = effect("one\r\ntwo", "one\ntwo\n");
        assert_eq!(confirmed.status(), ComputerActionEffectStatus::Confirmed);
        let formatted = effect("5550147000", "(555) 014-7000");
        assert_eq!(formatted.status(), ComputerActionEffectStatus::Unverified);
        assert!(formatted.error_message.contains("format its text"));
        // An editor for code indents each line again.
        let indented = effect("if a:\n  b", "if a:\n    b");
        assert_eq!(indented.status(), ComputerActionEffectStatus::Unverified);
        assert!(indented.error_message.contains("`clipboard write`"));
        let interrupted = filled_effect(unchanged(), "secret", &FieldValue::Interrupted);
        assert_eq!(interrupted.status(), ComputerActionEffectStatus::None);
        assert_eq!(interrupted.error_message, "");
        for shown in ["", "\n"] {
            assert_ne!(
                effect("", shown).status(),
                ComputerActionEffectStatus::Confirmed
            );
        }
    }

    #[test]
    fn a_changed_picture_cannot_confirm_a_fill() {
        use ComputerActionEffectStatus::{Confirmed, None as NoEffect, Unverified};
        for (value, expected, note) in [
            (FieldValue::Text("apple".into()), Confirmed, ""),
            (FieldValue::Text("other".into()), Unverified, "another text"),
            (FieldValue::Text(String::new()), Unverified, "Another field"),
            (FieldValue::Missing, Unverified, "shows no text"),
            (FieldValue::Password, Unverified, "password field"),
            (FieldValue::Interrupted, Unverified, ""),
        ] {
            let changed = ComputerActionEffect {
                status: Confirmed as i32,
                ..Default::default()
            };
            let effect = filled_effect(changed, "apple", &value);
            assert_eq!(effect.status(), expected);
            if note.is_empty() {
                assert_eq!(effect.error_message, "");
            } else {
                assert!(effect.error_message.contains(note));
            }
        }
        for value in [
            FieldValue::Missing,
            FieldValue::Password,
            FieldValue::Text(String::new()),
        ] {
            let unchanged = ComputerActionEffect {
                status: NoEffect as i32,
                ..Default::default()
            };
            assert_eq!(filled_effect(unchanged, "apple", &value).status(), NoEffect);
        }
    }

    #[test]
    fn an_action_moves_to_the_present_place_of_its_element() {
        let mut shots = ShotRing::default();
        let button = Element {
            role: "button".into(),
            click_point: Some((1.0, 1.0)),
            ..Default::default()
        };
        let text = Element {
            role: OCR_ROLE.into(),
            ..button.clone()
        };
        let refs = shots.register(crate::shots::RefSource::Snapshot, vec![button, text]);
        let place = |ref_id: &String| Target::Ref(ref_id.clone());
        let drag = |end: &String| Operation::Pointer {
            kind: PointerKind::Drag,
            target: place(&refs[0]),
            end: Some(place(end)),
            button: Button::Left,
            modifiers: Vec::new(),
        };
        let found = |_: &Element| {
            Ok(Lookup::Found {
                element: "found",
                point: (7.0, 8.0),
            })
        };
        let mut operation = drag(&refs[1]);
        let expected = expected_elements(&shots, &operation).unwrap();
        assert_eq!(
            locate_elements(expected, &mut operation, found).unwrap(),
            Some("found")
        );
        // A text that the text recognition found has only its area.
        let Operation::Pointer { target, end, .. } = operation else {
            unreachable!("a drag stays a drag");
        };
        assert_eq!(target, Target::Desktop(7.0, 8.0));
        assert_eq!(end, Some(Target::Ref(refs[1].clone())));

        let window = |title: &str| ComputerWindow {
            title: title.into(),
            app_name: "Editor".into(),
            ..Default::default()
        };
        for (lookup, message) in [
            (Lookup::Gone, format!("element {} is gone", refs[0])),
            (Lookup::Renamed("Pause".into()), "is \"Pause\" now".into()),
            (Lookup::Hidden, "is not visible. Scroll to it".into()),
            (
                Lookup::Covered(window("Notes")),
                "the window \"Notes\" of Editor covers".into(),
            ),
            (
                Lookup::Covered(window("")),
                "a window of Editor covers".into(),
            ),
            (Lookup::BelowList, "Press Escape to close it".into()),
        ] {
            let lookup: std::cell::Cell<Option<Lookup<()>>> = Some(lookup).into();
            let find = |_: &Element| Ok(lookup.take().unwrap());
            let mut operation = drag(&refs[0]);
            let expected = expected_elements(&shots, &operation).unwrap();
            let error = locate_elements(expected, &mut operation, find).unwrap_err();
            assert!(error.message.contains(&message), "{}", error.message);
        }
    }

    #[test]
    fn an_action_without_a_target_is_refused() {
        let no_target = "the action needs a target";
        for absent in [None, Some(ComputerTarget::default())] {
            for kind in samples::POINTER_ACTIONS.into_iter().chain(["fill"]) {
                assert_eq!(
                    refusal(samples::action(kind, absent.clone())),
                    no_target,
                    "{kind}"
                );
            }
            let point = at(1.0, 2.0);
            for (from, to) in [(absent.clone(), point.clone()), (point, absent)] {
                assert_eq!(refusal(samples::drag(from, to)), no_target);
            }
        }
        for action in [
            ComputerAction::default(),
            samples::of(Kind::Input(ComputerInput::default())),
        ] {
            assert_eq!(refusal(action), "the action is missing");
        }
    }

    #[test]
    fn only_a_scroll_without_a_target_turns_the_wheel_at_the_pointer() {
        let target = |target| match operation(samples::scroll(target, (0.0, 40.0))) {
            Operation::Scroll { target, delta, .. } => {
                assert_eq!(delta, (0.0, 40.0));
                target
            }
            _ => panic!("the action is a scroll"),
        };
        assert_eq!(target(None), None);
        // The corner of the desktop is an ordinary point.
        assert_eq!(target(at(0.0, 0.0)), Some(Target::Desktop(0.0, 0.0)));
        // Somebody gave a target, and this companion does not know it.
        let unknown = Some(ComputerTarget::default());
        assert_eq!(
            refusal(samples::scroll(unknown, (0.0, 40.0))),
            "the action needs a target"
        );
    }

    #[test]
    fn no_button_means_the_left_one() {
        use ComputerMouseButton as Requested;

        let parsed = |action| match operation(action) {
            Operation::Pointer { button, .. } => button,
            _ => panic!("the action is one of the pointer"),
        };
        for kind in ["mouse_down", "mouse_up", "click", "drag"] {
            let action = || samples::action(kind, at(1.0, 2.0));
            assert_eq!(parsed(action()), Button::Left, "{kind}");
            for (requested, expected) in [
                (Requested::Unspecified, Button::Left),
                (Requested::Left, Button::Left),
                (Requested::Middle, Button::Middle),
                (Requested::Right, Button::Right),
            ] {
                let action = samples::with_button(action(), requested);
                assert_eq!(parsed(action), expected, "{kind} {requested:?}");
            }
        }
        let unknown = samples::of(Kind::Click(ComputerClick {
            target: at(1.0, 2.0),
            button: 4,
            ..Default::default()
        }));
        assert_eq!(refusal(unknown), "unknown mouse button");
    }

    #[test]
    fn no_click_count_means_one_click_and_three_is_the_most() {
        let click = |click_count| {
            samples::of(Kind::Click(ComputerClick {
                target: at(1.0, 2.0),
                click_count,
                ..Default::default()
            }))
        };
        for (click_count, expected) in [(0, 1), (1, 1), (2, 2), (3, 3)] {
            assert!(
                matches!(
                    operation(click(click_count)),
                    Operation::Pointer { kind: PointerKind::Click(clicks), .. } if clicks == expected
                ),
                "{click_count}"
            );
        }
        for click_count in [4, u32::MAX] {
            assert_eq!(
                refusal(click(click_count)),
                "an action clicks at most three times"
            );
        }
    }

    #[test]
    fn an_empty_text_is_a_text() {
        assert!(matches!(operation(samples::text("")), Operation::Type(text) if text.is_empty()));
        assert!(matches!(
            operation(samples::fill(by_ref("e2"), "")),
            Operation::Fill { target: Target::Ref(ref_id), text } if ref_id == "e2" && text.is_empty()
        ));
        let write = operation(samples::clipboard_write(""));
        assert!(matches!(write, Operation::ClipboardWrite(text) if text.is_empty()));
    }

    #[test]
    fn a_number_out_of_range_is_refused() {
        let too_large = f64::from(i32::MAX) + 1.0;
        for number in [f64::NAN, f64::INFINITY, too_large, -too_large - 1.0] {
            for action in [
                samples::action("click", at(number, 0.0)),
                samples::action("move", at(0.0, number)),
                samples::action("click", samples::in_shot("s1", number, 0.0)),
                samples::action("click", samples::normalized(0.0, number)),
                samples::drag(at(0.0, 0.0), at(0.0, number)),
                samples::scroll(None, (number, 0.0)),
                samples::scroll(None, (0.0, number)),
                samples::window("window_move", "w1", 0.0, number),
            ] {
                assert_eq!(
                    refusal(action),
                    "computer coordinates are out of range",
                    "{number}"
                );
            }
        }
        for number in [f64::from(i32::MIN), 0.0, f64::from(i32::MAX)] {
            assert!(matches!(
                operation(samples::action("click", at(number, number))),
                Operation::Pointer { target, .. } if target == Target::Desktop(number, number)
            ));
        }
    }

    #[test]
    fn a_window_change_needs_a_position_or_a_positive_size() {
        let resize = |width, height| samples::window("window_resize", "w1", width, height);
        for (width, height) in [(0.0, 10.0), (10.0, 0.0), (-1.0, 10.0), (10.0, f64::NAN)] {
            assert_eq!(
                refusal(resize(width, height)),
                "window dimensions must be positive"
            );
        }
        assert_eq!(
            refusal(resize(f64::INFINITY, 10.0)),
            "computer coordinates are out of range"
        );
        let change = |action| match operation(action) {
            Operation::Window { id, change } => {
                assert_eq!(id, "w1");
                change
            }
            _ => panic!("the action changes a window"),
        };
        assert_eq!(change(resize(3.0, 4.0)), WindowChange::Resize(3.0, 4.0));
        for (kind, expected) in [
            ("window_focus", WindowChange::Focus),
            ("window_move", WindowChange::Move(-3.0, 0.0)),
            ("window_close", WindowChange::Close),
        ] {
            let action = samples::window(kind, "w1", -3.0, 0.0);
            assert_eq!(change(action), expected, "{kind}");
        }
        let no_position = samples::of(Kind::WindowMove(ComputerWindowMove {
            window_id: "w1".into(),
            position: None,
        }));
        assert_eq!(
            refusal(no_position),
            "the new position of the window is required"
        );
    }

    #[test]
    fn an_empty_name_is_refused() {
        for kind in ["app_open", "app_focus", "app_quit"] {
            for app in ["", " "] {
                let message = refusal(samples::app(kind, app));
                assert_eq!(message, "application is required", "{kind}");
            }
        }
        for kind in [
            "window_focus",
            "window_move",
            "window_resize",
            "window_close",
        ] {
            let message = refusal(samples::window(kind, " ", 1.0, 1.0));
            assert_eq!(message, "window ID is required", "{kind}");
        }
        for items in [&[][..], &["File", " "]] {
            assert_eq!(refusal(samples::menu(items)), "menu path is required");
        }
        let no_items = samples::of(Kind::Menu(ComputerMenuPath::default()));
        assert_eq!(refusal(no_items), "menu path is required");
        let run = samples::run;
        for args in [&[][..], &["", "-l"]] {
            assert_eq!(refusal(run(args)), "a program is required");
        }
        // An empty argument is an ordinary one.
        assert!(matches!(
            operation(run(&["ls", ""])),
            Operation::Run(command) if command == ["ls", ""]
        ));
    }

    #[test]
    fn a_key_is_one_key() {
        let parsed = |key: &str| match Action::parse(samples::key("press", key)) {
            Ok(Action {
                operation: Operation::Key { phase, key, .. },
                ..
            }) => {
                assert_eq!(phase, KeyPhase::Press);
                Ok(key)
            }
            Ok(_) => panic!("the action presses a key"),
            Err(error) => Err(error.message),
        };
        for key in ["a", "+", " ", "Enter", "é"] {
            assert_eq!(parsed(key), Ok(key.into()));
        }
        for invalid in ["", "\n", "a\u{7}"] {
            assert_eq!(parsed(invalid), Err("invalid key".into()), "{invalid:?}");
        }
        for (kind, expected) in [("key_down", KeyPhase::Down), ("key_up", KeyPhase::Up)] {
            assert!(matches!(
                operation(samples::key(kind, "a")),
                Operation::Key { phase, .. } if phase == expected
            ));
        }
    }

    #[test]
    fn action_dispatch_releases_modifiers_in_reverse_order_when_input_fails() {
        use ComputerModifier::{Alt, Control, Shift, Unspecified};

        let pressed = |modifiers| samples::with_modifiers(samples::key("press", "p"), modifiers);
        let Operation::Key { modifiers, .. } = operation(pressed(&[Control, Shift, Control, Alt]))
        else {
            panic!("the action presses a key");
        };
        let mut events = Vec::new();
        assert!(!with_modifiers(
            &mut events,
            &modifiers,
            |events, modifier, down| {
                events.push((modifier, down));
                true
            },
            |_| false,
        ));
        assert_eq!(
            events,
            [
                (Modifier::Control, true),
                (Modifier::Shift, true),
                (Modifier::Alt, true),
                (Modifier::Alt, false),
                (Modifier::Shift, false),
                (Modifier::Control, false),
            ],
        );
        assert_eq!(refusal(pressed(&[Unspecified])), "unknown key modifier");
        let unknown = samples::of(Kind::Click(ComputerClick {
            target: at(1.0, 2.0),
            modifiers: vec![5],
            ..Default::default()
        }));
        assert_eq!(refusal(unknown), "unknown key modifier");
    }

    #[test]
    fn drag_sends_intermediate_motion_and_never_claims_a_drop_from_pixels() {
        let mut motion = Vec::new();
        let mut pauses = Vec::new();
        assert!(drag(
            (0.0, 0.0),
            (320.0, 20.0),
            |time| pauses.push(time.as_millis()),
            |point, phase| {
                if phase == PointerPhase::Drag {
                    motion.push(point);
                }
                true
            }
        ));
        assert_eq!(pauses, [16, 16, 16, 16, 16, 16, 16, 16, 80]);
        assert!(motion.len() >= 4);
        assert_eq!(motion.last(), Some(&(320.0, 20.0)));
        let op = operation(samples::drag(at(0.0, 0.0), at(320.0, 20.0)));
        let effect = op.proven_effect(ComputerActionEffect {
            status: ComputerActionEffectStatus::Confirmed as i32,
            ..Default::default()
        });
        assert_eq!(effect.status(), ComputerActionEffectStatus::Unverified);
        assert!(effect.error_message.contains("target"));
    }

    #[test]
    fn action_dispatch_drag_releases_button_when_motion_fails() {
        let mut events = Vec::new();
        assert!(!drag(
            (10.0, 20.0),
            (30.0, 40.0),
            |_| {},
            |point, phase| {
                events.push((point, phase));
                phase != PointerPhase::Drag
            }
        ));
        assert_eq!(
            events,
            [
                ((10.0, 20.0), PointerPhase::Down),
                ((12.5, 22.5), PointerPhase::Drag),
                ((10.0, 20.0), PointerPhase::Up),
            ],
        );
    }

    #[test]
    fn a_still_desktop_proves_no_failure_of_a_program_that_starts_or_ends() {
        use ComputerActionEffectStatus::{Confirmed, None as NoEffect, Unverified};

        let status = |operation: &Operation, status: ComputerActionEffectStatus| {
            let effect = ComputerActionEffect {
                status: status as i32,
                changed_percent: 7.0,
                ..Default::default()
            };
            let proven = operation.proven_effect(effect);
            assert!((proven.changed_percent - 7.0).abs() < f64::EPSILON);
            proven.status()
        };
        for (name, action) in [
            ("app_open", samples::app("app_open", "Notes")),
            ("app_quit", samples::app("app_quit", "Notes")),
            ("app_run", samples::run(&["ls"])),
        ] {
            let operation = operation(action);
            assert_eq!(status(&operation, NoEffect), Unverified, "{name}");
            assert_eq!(status(&operation, Confirmed), Confirmed, "{name}");
            assert_eq!(status(&operation, Unverified), Unverified, "{name}");
        }
        for (name, action) in [
            ("app_focus", samples::app("app_focus", "Notes")),
            (
                "window_close",
                samples::window("window_close", "w1", 0.0, 0.0),
            ),
            ("press", samples::key("press", "a")),
            ("click", samples::action("click", at(1.0, 2.0))),
        ] {
            assert_eq!(status(&operation(action), NoEffect), NoEffect, "{name}");
        }
    }

    #[test]
    fn only_an_action_that_no_picture_shows_needs_no_comparison() {
        use ComputerActionEffectStatus::{Confirmed, None as NoEffect, Unverified};

        let write = operation(samples::clipboard_write("text"));
        assert!(!write.shows_on_desktop());
        for status in [Confirmed, NoEffect, Unverified] {
            let found = ComputerActionEffect {
                status: status as i32,
                changed_percent: 7.0,
                changed_rect: Some(ComputerRect::default()),
                ..Default::default()
            };
            // A change on the desktop has another cause.
            let expected = ComputerActionEffect {
                status: Confirmed as i32,
                ..Default::default()
            };
            assert_eq!(write.proven_effect(found), expected);
        }
        // A pointer can show a button or a tooltip, and a release can open a menu.
        for action in [
            samples::action("move", at(1.0, 2.0)),
            samples::key("key_up", "Meta"),
            samples::app("app_focus", "Notes"),
            samples::key("press", "a"),
        ] {
            assert!(operation(action).shows_on_desktop());
        }
    }

    /// The points of an action on the elements of `shots`.
    fn locate(shots: &ShotRing, action: ComputerAction) -> Result<Operation<Place>, BackendError> {
        let action = Action::parse(action)?.locate(shots, &ComputerDisplay::default())?;
        Ok(action.operation)
    }

    #[test]
    fn a_ref_without_a_live_lookup_needs_a_visible_area() {
        let window = ComputerRect {
            x: 100.0,
            y: 100.0,
            width: 200.0,
            height: 100.0,
        };
        let row = |y, height| {
            let bounds = ComputerRect {
                x: 100.0,
                y,
                width: 200.0,
                height,
            };
            Element {
                role: "row".into(),
                click_point: click_point(&bounds, &[&window]),
                bounds,
                ..Default::default()
            }
        };
        let mut shots = ShotRing::default();
        let refs = shots.register(
            RefSource::Snapshot,
            vec![row(120.0, 20.0), row(120.0, 0.0), row(400.0, 20.0)],
        );
        let clicked = locate(&shots, samples::action("click", by_ref(&refs[0])));
        let pointer = reported_pointer(&clicked.expect("the row is visible")).unwrap();
        assert_eq!((pointer.x, pointer.y), (200.0, 130.0));
        for hidden in &refs[1..] {
            for action in [
                samples::action("click", by_ref(hidden)),
                samples::drag(by_ref(&refs[0]), by_ref(hidden)),
            ] {
                let error = locate(&shots, action).err().expect("the row is hidden");
                assert_eq!(error.code, 9);
                assert!(error.message.contains("not visible"), "{}", error.message);
            }
        }
    }

    #[test]
    fn an_offscreen_ref_needs_a_live_point_before_dispatch() {
        let mut shots = ShotRing::default();
        let refs = shots.register(
            RefSource::Snapshot,
            vec![Element {
                role: "button".into(),
                ..Default::default()
            }],
        );
        for kind in ["click", "mouse_down", "fill"] {
            let mut action = Action::parse(samples::action(kind, by_ref(&refs[0]))).unwrap();
            let expected = expected_elements(&shots, &action.operation).unwrap();
            locate_elements(expected, &mut action.operation, |old| {
                assert!(old.click_point.is_none());
                Ok(Lookup::Found {
                    element: (),
                    point: (42.0, 19.0),
                })
            })
            .unwrap();
            let located = action.locate(&shots, &ComputerDisplay::default()).unwrap();
            assert_eq!(located.operation.last_target().unwrap().point, (42.0, 19.0));
        }
    }

    #[test]
    fn an_action_by_ref_expects_the_element_of_the_ref() {
        let mut shots = ShotRing::default();
        let element = |role: &str, x| Element {
            role: role.into(),
            name: "Save".into(),
            click_point: Some((x, 0.0)),
            ..Default::default()
        };
        let elements = vec![element("button", 1.0), element("list", 2.0)];
        let refs = shots.register(RefSource::Snapshot, elements);
        let text = shots.register(RefSource::Ocr, vec![element(OCR_ROLE, 3.0)]);
        let (button, list, text) = (by_ref(&refs[0]), by_ref(&refs[1]), by_ref(&text[0]));
        let shot_id = shots.record_shot(&ComputerDisplay::default(), 1, 10, 10);
        // The elements for which the action asks.
        let expected = |action| {
            let mut operation = Action::parse(action).map_err(|error| error.code)?.operation;
            let asked = std::cell::RefCell::new(Vec::new());
            let find = |element: &Element| {
                let point = element.click_point.unwrap();
                asked.borrow_mut().push((element.role.clone(), point.0));
                Ok(Lookup::Found { element: (), point })
            };
            let expected = expected_elements(&shots, &operation).map_err(|error| error.code)?;
            locate_elements(expected, &mut operation, find).map_err(|error| error.code)?;
            Ok::<_, i32>(asked.into_inner())
        };
        let is_button = || Ok(vec![("button".to_owned(), 1.0)]);
        for kind in ["click", "dblclick", "mouse_down", "fill"] {
            let action = samples::action(kind, button.clone());
            assert_eq!(expected(action), is_button(), "{kind}");
        }
        for kind in ["move", "mouse_up", "scroll"] {
            let action = samples::action(kind, button.clone());
            assert_eq!(expected(action), Ok(vec![]), "{kind}");
        }
        // Each end of a drag can have a ref.
        let drag =
            |from: &Option<_>, to: &Option<_>| expected(samples::drag(from.clone(), to.clone()));
        let is_list = ("list".to_owned(), 2.0);
        assert_eq!(drag(&button, &at(5.0, 5.0)), is_button());
        assert_eq!(drag(&at(5.0, 5.0), &list), Ok(vec![is_list.clone()]));
        let both = vec![("button".to_owned(), 1.0), is_list];
        assert_eq!(drag(&button, &list), Ok(both));

        let click = |target| expected(samples::action("click", target));
        assert_eq!(click(text), Ok(vec![]), "it has no element");
        assert_eq!(click(samples::in_shot(&shot_id, 1.0, 1.0)), Ok(vec![]));
        assert_eq!(click(at(1.0, 1.0)), Ok(vec![]));
        for unknown in ["e0", ""] {
            assert_eq!(click(by_ref(unknown)), Err(5), "{unknown:?}");
        }
    }

    #[test]
    fn the_reply_reports_the_point_that_the_pointer_reached() {
        let report = |action| reported_pointer(&located(action)).map(|point| (point.x, point.y));
        let target = || at(3.0, 4.0);
        for kind in samples::POINTER_ACTIONS
            .into_iter()
            .chain(["scroll", "fill"])
        {
            let action = samples::action(kind, target());
            assert_eq!(report(action), Some((3.0, 4.0)), "{kind}");
        }
        assert_eq!(
            report(samples::drag(target(), at(7.0, 8.0))),
            Some((7.0, 8.0))
        );
        for action in [
            samples::key("press", "a"),
            samples::text("a"),
            samples::window("window_move", "w1", 3.0, 4.0),
            // It happens at the present pointer position, which nobody knows.
            samples::scroll(None, (0.0, 40.0)),
        ] {
            assert_eq!(report(action), None);
        }
    }

    fn window(app: &str, title: &str, x: f64, focused: bool) -> ComputerWindow {
        ComputerWindow {
            app_id: format!("com.example.{}", app.replace(' ', "")),
            app_name: app.into(),
            title: title.into(),
            bounds: Some(ComputerRect {
                x,
                y: 0.0,
                width: 100.0,
                height: 100.0,
            }),
            focused,
            ..Default::default()
        }
    }

    #[test]
    fn an_expectation_compares_the_name_the_id_and_the_title() {
        fn check_action(
            action: ComputerAction,
            expect_app: &str,
            expect_window: &str,
            focused: Option<&ComputerWindow>,
        ) -> Result<(), RpcErrorReason> {
            let action = samples::expecting(action, expect_app, expect_window);
            Action::parse(action)
                .and_then(|action| require_expected_target(&action, focused))
                .map_err(|error| error.reason)
        }

        let chrome = window("Google Chrome", "Release Notes", 0.0, true);
        let check = |expect_app: &str, expect_window: &str, focused: Option<&ComputerWindow>| {
            let press = samples::key("press", "a");
            check_action(press, expect_app, expect_window, focused)
        };
        let mismatch = Err(RpcErrorReason::ComputerExpectationMismatch);
        assert_eq!(check("", "", None), Ok(()));
        assert_eq!(check("google chrome", "", Some(&chrome)), Ok(()));
        assert_eq!(check("com.example.googlechrome", "", Some(&chrome)), Ok(()));
        assert_eq!(check("chrome", "release", Some(&chrome)), Ok(()));
        assert_eq!(check("Safari", "", Some(&chrome)), mismatch);
        assert_eq!(check("chrome", "Settings", Some(&chrome)), mismatch);
        assert_eq!(check("chrome", "", None), mismatch);
        assert_eq!(check("", "release", None), mismatch);

        // A refused release would leave the key or the button down.
        for release in [
            samples::key("key_up", "a"),
            samples::action("mouse_up", at(1.0, 2.0)),
        ] {
            assert_eq!(check_action(release, "Safari", "", Some(&chrome)), Ok(()));
        }
    }

    #[test]
    fn nobody_presses_the_stop_shortcut_remotely() {
        use crate::held_inputs::HeldInputs;
        use ComputerModifier::{Alt, Control, Meta, Shift};
        use PanicHotkey::{ControlAlt, ControlAltShift, ControlShift};

        let passes = |action, held: &[&str], shortcut| {
            let mut inputs = HeldInputs::default();
            for key in held {
                inputs.key_down(key, *key);
            }
            match refuse_stop_shortcut(&operation(action), inputs.modifiers(), shortcut) {
                Ok(()) => true,
                Err(error) => {
                    assert_eq!(
                        (error.code, error.reason, error.message.as_str()),
                        (
                            3,
                            RpcErrorReason::Unspecified,
                            "Only the person at the computer can press the stop shortcut"
                        )
                    );
                    false
                }
            }
        };
        let chord = |kind, key: &str, modifiers| {
            samples::with_modifiers(samples::key(kind, key), modifiers)
        };

        for kind in ["press", "key_down"] {
            for (key, modifiers, held) in [
                ("Escape", &[Control, Alt][..], &[][..]),
                ("esc", &[Alt, Control], &[]),
                // The viewer holds the modifiers down, and then it presses the key.
                ("Escape", &[], &["Control", "Alt"]),
                ("ESC", &[Alt], &["ctrl", "a"]),
                (" Escape ", &[], &["Alt", "Control"]),
                // The monitors of Windows and Linux ignore this key.
                ("Escape", &[Meta], &["Control", "Alt"]),
            ] {
                for shortcut in [ControlAlt, ControlShift, ControlAltShift] {
                    assert!(
                        !passes(chord(kind, key, modifiers), held, shortcut),
                        "{kind} {key:?} {modifiers:?} {held:?} {shortcut:?}"
                    );
                }
            }
            // Only the configured shortcut counts beside `Ctrl+Alt+Escape`.
            for (held, refused) in [
                (&["Control", "Shift"][..], ControlShift),
                (&["Control", "Alt", "Shift"], ControlAltShift),
            ] {
                for shortcut in [ControlAlt, ControlShift, ControlAltShift] {
                    assert_eq!(
                        passes(chord(kind, "Escape", &[]), held, shortcut),
                        shortcut != refused,
                        "{held:?} {shortcut:?}"
                    );
                }
            }
            for (key, modifiers, held) in [
                ("Escape", &[][..], &[][..]),
                ("Escape", &[Alt], &[]),
                ("Escape", &[Shift], &["Control"]),
                ("Escape", &[], &["Control"]),
                // The Force Quit window of macOS.
                ("Escape", &[], &["Meta", "Alt"]),
                ("Delete", &[Control, Alt], &[]),
                ("e", &[], &["Control", "Alt"]),
                ("Alt", &[], &["Control", "Escape"]),
            ] {
                let action = chord(kind, key, modifiers);
                assert!(passes(action, held, ControlAlt), "{key} {held:?}");
            }
        }
        // A refused release would leave the key down.
        let release = samples::key("key_up", "Escape");
        assert!(passes(release, &["Control", "Alt"], ControlAlt));
        for other in [samples::text("Escape"), samples::scroll(None, (0.0, 40.0))] {
            assert!(passes(other, &["Control", "Alt"], ControlAlt));
        }
    }
}
