//! The keys and the mouse buttons that a session holds down.

use std::collections::BTreeMap;
use std::sync::{Arc, Mutex, MutexGuard, PoisonError};

use crate::platform::action::{held_key_name, Button, Modifier};

/// An input that must go up.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum HeldInput<'a, C> {
    /// The name of the key, and what its release needs.
    Key(&'a str, &'a C),
    /// The button, and where the session moved the pointer last. A release at another point would
    /// drag the held item there.
    Button(Button, (f64, f64)),
}

#[derive(Clone, Debug)]
struct HeldKey {
    name: String,
    is_overdue: bool,
}

/// The keys and the buttons that are down, each one from its press until the system accepted its
/// release.
///
/// An input is overdue when it must go up and is still down, because its release failed. `poll`
/// of each backend repeats the release, also for an active session.
///
/// `C` is what the system needs for the release of a key. A name can identify another key after a
/// change of the keyboard layout. A release that looks for the key again then leaves the pressed
/// one down.
#[derive(Clone, Debug)]
pub struct HeldInputs<C> {
    keys: BTreeMap<C, HeldKey>,
    /// Each button that is down, and whether its release is overdue.
    buttons: BTreeMap<Button, bool>,
    /// Where the session moved the pointer last.
    pub cursor: (f64, f64),
}

impl<C> Default for HeldInputs<C> {
    fn default() -> Self {
        Self {
            keys: BTreeMap::new(),
            buttons: BTreeMap::new(),
            cursor: (0.0, 0.0),
        }
    }
}

impl<C: Ord> HeldInputs<C> {
    pub fn key_down(&mut self, name: &str, code: C) {
        let key = HeldKey {
            name: held_key_name(name).into(),
            is_overdue: false,
        };
        self.keys.insert(code, key);
    }

    /// What went down under the name of a key.
    #[must_use]
    pub fn code_of(&self, name: &str) -> Option<&C> {
        let name = held_key_name(name);
        let held = self.keys.iter().find(|(_, key)| key.name == name);
        held.map(|(code, _)| code)
    }

    pub fn key_up(&mut self, code: &C) {
        self.keys.remove(code);
    }

    /// Records that the release of a key failed. A key that this session does not hold needs no
    /// release.
    pub fn key_up_failed(&mut self, code: &C) {
        if let Some(key) = self.keys.get_mut(code) {
            key.is_overdue = true;
        }
    }

    pub fn button_down(&mut self, button: Button) {
        self.buttons.insert(button, false);
    }

    pub fn button_up(&mut self, button: Button) {
        self.buttons.remove(&button);
    }

    /// As `key_up_failed`, for a button.
    pub fn button_up_failed(&mut self, button: Button) {
        if let Some(is_overdue) = self.buttons.get_mut(&button) {
            *is_overdue = true;
        }
    }

    /// The modifiers that are down.
    pub fn modifiers(&self) -> impl Iterator<Item = Modifier> + '_ {
        self.modifier_codes().map(|(modifier, _)| modifier)
    }

    /// The modifiers that are down, with their codes.
    pub fn modifier_codes(&self) -> impl Iterator<Item = (Modifier, &C)> {
        let codes = self.keys.iter();
        codes.filter_map(|(code, key)| Some((Modifier::parse(&key.name)?, code)))
    }

    #[cfg(any(target_os = "macos", test))]
    pub fn buttons(&self) -> impl Iterator<Item = Button> + '_ {
        self.buttons.keys().copied()
    }

    /// The names of the keys that are down, in alphabetical order.
    #[cfg(test)]
    pub fn key_names(&self) -> Vec<&str> {
        let mut names: Vec<_> = self.keys.values().map(|key| &*key.name).collect();
        names.sort_unstable();
        names
    }

    #[must_use]
    pub fn is_empty(&self) -> bool {
        self.keys.is_empty() && self.buttons.is_empty()
    }

    /// Releases each held input with `send`, as `release_overdue` does.
    pub fn release_all(&mut self, send: impl FnMut(HeldInput<'_, C>) -> bool) {
        for key in self.keys.values_mut() {
            key.is_overdue = true;
        }
        for is_overdue in self.buttons.values_mut() {
            *is_overdue = true;
        }
        self.release_overdue(send);
    }

    /// Releases each overdue input with `send`, and forgets it only when `send` returns true. Every
    /// other input stays, so a later call tries it again.
    pub fn release_overdue(&mut self, mut send: impl FnMut(HeldInput<'_, C>) -> bool) {
        self.keys
            .retain(|code, key| !(key.is_overdue && send(HeldInput::Key(&key.name, code))));
        let cursor = self.cursor;
        self.buttons.retain(|button, is_overdue| {
            !(*is_overdue && send(HeldInput::Button(*button, cursor)))
        });
    }
}

/// The held inputs of one session, which the release thread shares with the backend thread.
///
/// A press, its check of the stop shortcut and its record are one step under the lock: see
/// `TrackedInput`. So a release after the shortcut comes before or after all three, and nothing is down
/// after it. Hold the lock only for one event, and never for a call that waits for an application.
#[derive(Debug)]
pub struct SharedInput<C>(Arc<Mutex<HeldInputs<C>>>);

impl<C> Clone for SharedInput<C> {
    fn clone(&self) -> Self {
        Self(self.0.clone())
    }
}

impl<C> Default for SharedInput<C> {
    fn default() -> Self {
        Self(Arc::default())
    }
}

impl<C> SharedInput<C> {
    pub fn lock(&self) -> MutexGuard<'_, HeldInputs<C>> {
        // A panic in the middle of an event leaves each other input still down.
        self.0.lock().unwrap_or_else(PoisonError::into_inner)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Releases the inputs that `release` selects, and returns each one that `fails` does not refuse.
    fn released(
        held: &mut HeldInputs<u16>,
        release: impl FnOnce(&mut HeldInputs<u16>, &mut dyn FnMut(HeldInput<'_, u16>) -> bool),
        fails: impl Fn(HeldInput<'_, u16>) -> bool,
    ) -> Vec<String> {
        let mut log = Vec::new();
        release(held, &mut |input| {
            let is_released = !fails(input);
            if is_released {
                log.push(match input {
                    HeldInput::Key(name, code) => format!("{name} {code}"),
                    HeldInput::Button(button, (x, y)) => format!("{button:?} at {x} {y}"),
                });
            }
            is_released
        });
        log
    }

    fn all(held: &mut HeldInputs<u16>, send: &mut dyn FnMut(HeldInput<'_, u16>) -> bool) {
        held.release_all(send);
    }

    fn overdue(held: &mut HeldInputs<u16>, send: &mut dyn FnMut(HeldInput<'_, u16>) -> bool) {
        held.release_overdue(send);
    }

    #[test]
    fn held_inputs_tracks_each_press_until_its_release() {
        let mut held = HeldInputs::default();
        assert!(held.is_empty());
        held.key_down("Shift", 42);
        held.key_down("Control", 29);
        held.button_down(Button::Left);
        held.cursor = (3.0, 4.0);
        held.key_up(&42);
        assert_eq!(held.key_names(), ["Control"]);
        assert!(held.buttons().eq([Button::Left]));
        assert_eq!(
            released(&mut held, all, |_| false),
            ["Control 29", "Left at 3 4"]
        );
        assert!(held.is_empty());
    }

    #[test]
    fn a_key_keeps_its_code_under_each_of_its_names() {
        let mut held = HeldInputs::default();
        for (code, (down, up)) in [("ctrl", "Control"), ("Shift", "shift"), ("cmd", "Meta")]
            .into_iter()
            .enumerate()
        {
            held.key_down(down, code);
            assert_eq!(held.code_of(up), Some(&code), "{down} {up}");
        }
        held.key_down("z", 44);
        // Another layout has this name at another code, which the release must not use.
        assert_eq!(held.code_of("z"), Some(&44));
        assert_eq!(held.code_of("y"), None);
        held.key_up(&44);
        assert_eq!(held.code_of("z"), None);
    }

    /// A release by the second name would otherwise leave the key down.
    #[test]
    fn two_names_of_one_key_are_one_held_key() {
        let mut held = HeldInputs::default();
        held.key_down("a", 0);
        held.key_down("A", 0);
        assert_eq!(held.key_names(), ["A"]);
        held.key_up(&0);
        assert!(held.is_empty());
    }

    #[test]
    fn only_a_modifier_that_is_down_is_a_held_modifier() {
        let mut held = HeldInputs::default();
        assert_eq!(held.modifiers().count(), 0);
        for (code, key) in ["ctrl", "a", "Option"].into_iter().enumerate() {
            held.key_down(key, code);
        }
        held.button_down(Button::Left);
        assert!(held.modifiers().eq([Modifier::Control, Modifier::Alt]));
        held.key_up(&0);
        assert!(held.modifiers().eq([Modifier::Alt]));
    }

    #[test]
    fn a_held_input_stays_held_until_its_release_succeeds() {
        let mut held = HeldInputs::default();
        held.key_down("Shift", 42);
        held.button_down(Button::Left);
        let is_shift = |input: HeldInput<'_, u16>| input == HeldInput::Key("Shift", &42);
        assert_eq!(released(&mut held, all, is_shift), ["Left at 0 0"]);
        assert!(!held.is_empty());
        assert_eq!(released(&mut held, overdue, |_| true), [""; 0]);
        assert_eq!(released(&mut held, overdue, |_| false), ["Shift 42"]);
        assert!(held.is_empty());
    }

    #[test]
    fn only_an_input_that_must_go_up_is_overdue() {
        let mut held = HeldInputs::default();
        held.key_down("Control", 29);
        held.key_down("Shift", 42);
        for button in [Button::Left, Button::Right] {
            held.button_down(button);
        }
        let none = |input: HeldInput<'_, u16>| -> bool { panic!("{input:?} is not overdue") };
        assert_eq!(released(&mut held, overdue, none), [""; 0]);

        held.key_up_failed(&29);
        held.button_up_failed(Button::Left);
        // A new press holds the input again.
        held.key_down("Control", 29);
        held.button_down(Button::Left);
        assert_eq!(released(&mut held, overdue, none), [""; 0]);

        held.key_up_failed(&29);
        held.button_up_failed(Button::Left);
        held.key_up_failed(&56);
        held.button_up_failed(Button::Middle);
        assert_eq!(
            released(&mut held, overdue, |_| false),
            ["Control 29", "Left at 0 0"]
        );
        assert_eq!(held.key_names(), ["Shift"]);
        assert!(held.buttons().eq([Button::Right]));
    }
}
