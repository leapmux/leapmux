//! The key and pointer events of an action, and the inputs that they hold down. Nothing here
//! depends on the operating system.

use super::action::{self, Button, KeyPhase, Modifier, PointerKind, PointerPhase};
use crate::held_inputs::{HeldInputs, SharedInput};
use crate::session::InputPermit;

/// Sends one event to a desktop.
///
/// `held` holds what is down before the event. Its lock is busy during each call that gets it, so the
/// call must not wait for an application.
pub(crate) trait InputPort {
    /// What the press and the release of a key need.
    type Code: Clone + Ord;

    /// A press that fails can still reach the desktop later. Its release then follows at once,
    /// because the desktop handles both in this order.
    const FAILED_PRESS_CAN_ARRIVE: bool;
    /// Give the receiver time to start a drag. The held input lock stays free.
    fn pause(duration: std::time::Duration) {
        std::thread::sleep(duration);
    }

    /// Finds the key of a name, or returns `None` when the present keyboard has none.
    fn key_code(&mut self, key: &str) -> Option<Self::Code>;

    fn send_key(&mut self, code: &Self::Code, down: bool, held: &HeldInputs<Self::Code>) -> bool;

    /// Moves the pointer, and then presses or releases a button when `down` is set.
    fn send_pointer(
        &mut self,
        point: (f64, f64),
        button: Button,
        down: Option<bool>,
        held: &HeldInputs<Self::Code>,
    ) -> bool;
}

/// Sends the events of an action, and records each input that stays down.
///
/// After the stop shortcut, it refuses each further event, also a release: a release at the next point
/// of a drag would complete the drag. What is down then goes up where the pointer is, through
/// `HeldInputs::release_all`.
pub(crate) struct TrackedInput<'a, P: InputPort> {
    pub(crate) port: P,
    pub(crate) held: &'a SharedInput<P::Code>,
    pub(crate) permit: &'a InputPermit,
}

impl<P: InputPort> TrackedInput<'_, P> {
    fn key(&mut self, key: &str, down: bool) -> bool {
        let pressed = self.held.lock().code_of(key).filter(|_| !down).cloned();
        let Some(code) = pressed.or_else(|| self.port.key_code(key)) else {
            // Nothing can hold such a key down.
            return !down;
        };
        let mut held = self.held.lock();
        if self.permit.is_ended() {
            return false;
        }
        let sent = self.port.send_key(&code, down, &held);
        match (down, sent) {
            (true, true) => held.key_down(key, code),
            (true, false) if P::FAILED_PRESS_CAN_ARRIVE => {
                // The release can fail also, and the key must then stay recorded.
                if !self.port.send_key(&code, false, &held) {
                    held.key_down(key, code.clone());
                    held.key_up_failed(&code);
                }
            }
            (true, false) => {}
            (false, true) => held.key_up(&code),
            (false, false) => held.key_up_failed(&code),
        }
        sent
    }

    fn pointer(&mut self, point: (f64, f64), button: Button, down: Option<bool>) -> bool {
        let mut held = self.held.lock();
        if self.permit.is_ended() {
            return false;
        }
        held.cursor = point;
        let sent = self.port.send_pointer(point, button, down, &held);
        match (down, sent) {
            (Some(true), true) => held.button_down(button),
            (Some(true), false) if P::FAILED_PRESS_CAN_ARRIVE => {
                if !self.port.send_pointer(point, button, Some(false), &held) {
                    held.button_down(button);
                    held.button_up_failed(button);
                }
            }
            (Some(false), true) => held.button_up(button),
            (Some(false), false) => held.button_up_failed(button),
            (Some(true), false) | (None, _) => {}
        }
        sent
    }

    /// Holds the modifiers that are not down yet, and releases them after `run`.
    pub(crate) fn with_modifiers(
        &mut self,
        mut modifiers: Vec<Modifier>,
        run: impl FnOnce(&mut Self) -> bool,
    ) -> bool {
        let held: Vec<_> = self.held.lock().modifiers().collect();
        modifiers.retain(|modifier| !held.contains(modifier));
        action::with_modifiers(
            self,
            &modifiers,
            |input, modifier, down| input.key(modifier.key_name(), down),
            run,
        )
    }

    /// A release needs no modifier.
    pub(crate) fn key_action(
        &mut self,
        phase: KeyPhase,
        key: &str,
        mut modifiers: Vec<Modifier>,
    ) -> bool {
        if phase == KeyPhase::Up {
            return self.key(key, false);
        }
        modifiers.retain(|modifier| Modifier::parse(key) != Some(*modifier));
        self.with_modifiers(modifiers, |input| {
            input.key(key, true) && (phase == KeyPhase::Down || input.key(key, false))
        })
    }

    /// `end` is the end point of a drag.
    pub(crate) fn pointer_action(
        &mut self,
        kind: PointerKind,
        point: (f64, f64),
        end: Option<(f64, f64)>,
        button: Button,
        modifiers: Vec<Modifier>,
    ) -> bool {
        self.with_modifiers(modifiers, |input| match kind {
            PointerKind::Move => input.pointer(point, button, None),
            PointerKind::Down => input.pointer(point, button, Some(true)),
            PointerKind::Up => input.pointer(point, button, Some(false)),
            PointerKind::Click(clicks) => (0..clicks).all(|_| {
                input.pointer(point, button, Some(true))
                    && input.pointer(point, button, Some(false))
            }),
            PointerKind::Drag => end.is_some_and(|end| {
                action::drag(point, end, P::pause, |location, phase| {
                    let down = match phase {
                        PointerPhase::Down => Some(true),
                        PointerPhase::Drag => None,
                        PointerPhase::Up => Some(false),
                    };
                    input.pointer(location, button, down)
                })
            }),
        })
    }

    /// Moves the pointer without a button, before an event of its own such as a scroll.
    pub(crate) fn move_pointer(&mut self, point: (f64, f64)) -> bool {
        self.pointer(point, Button::Left, None)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::held_inputs::HeldInput;
    use crate::stop::StopSignal;

    /// Records the events, and fails the ones that `fails` selects. The code of a key is its name.
    struct FakePort<const CAN_ARRIVE: bool = true> {
        events: Vec<String>,
        fails: fn(&str) -> bool,
    }

    /// The name of an input that must go up.
    fn name(input: HeldInput<'_, String>) -> String {
        match input {
            HeldInput::Key(name, _) => name.into(),
            HeldInput::Button(button, _) => format!("{button:?}"),
        }
    }

    /// The inputs whose release `held` still misses. They are up after the call.
    fn overdue(held: &SharedInput<String>) -> Vec<String> {
        let mut released = Vec::new();
        held.lock().release_overdue(|input| {
            released.push(name(input));
            true
        });
        released
    }

    impl<const CAN_ARRIVE: bool> FakePort<CAN_ARRIVE> {
        fn send(&mut self, event: String) -> bool {
            let sent = !(self.fails)(&event);
            self.events.push(event);
            sent
        }
    }

    impl<const CAN_ARRIVE: bool> InputPort for FakePort<CAN_ARRIVE> {
        fn pause(_: std::time::Duration) {}
        type Code = String;

        const FAILED_PRESS_CAN_ARRIVE: bool = CAN_ARRIVE;

        fn key_code(&mut self, key: &str) -> Option<String> {
            (key != "absent").then(|| key.into())
        }

        fn send_key(&mut self, key: &String, down: bool, _: &HeldInputs<String>) -> bool {
            self.send(format!("{key} {}", if down { "down" } else { "up" }))
        }

        fn send_pointer(
            &mut self,
            point: (f64, f64),
            button: Button,
            down: Option<bool>,
            _: &HeldInputs<String>,
        ) -> bool {
            self.send(match down {
                Some(true) => format!("{button:?} down"),
                Some(false) => format!("{button:?} up"),
                None => format!("move {} {}", point.0, point.1),
            })
        }
    }

    fn run(
        held: &SharedInput<String>,
        fails: fn(&str) -> bool,
        action: impl FnOnce(&mut TrackedInput<'_, FakePort>) -> bool,
    ) -> (bool, Vec<String>) {
        let mut input = TrackedInput {
            port: FakePort {
                events: Vec::new(),
                fails,
            },
            held,
            permit: &InputPermit::for_test(),
        };
        let done = action(&mut input);
        (done, input.port.events)
    }

    #[test]
    fn an_input_stays_held_until_its_release_succeeds() {
        let held = SharedInput::default();
        let press = |input: &mut TrackedInput<'_, FakePort>| {
            input.key_action(KeyPhase::Press, "c", vec![Modifier::Control])
        };
        let (done, events) = run(&held, |event| event == "Control up", press);
        assert!(!done);
        assert_eq!(events, ["Control down", "c down", "c up", "Control up"]);
        assert_eq!(
            held.lock().key_names(),
            ["Control"],
            "a modifier is tracked also"
        );
        // The held modifier is not pressed again.
        let (done, events) = run(&held, |_| false, press);
        assert!(done);
        assert_eq!(events, ["c down", "c up"]);

        let held = SharedInput::default();
        let click = |input: &mut TrackedInput<'_, FakePort>| {
            let click = PointerKind::Click(1);
            input.pointer_action(click, (1.0, 2.0), None, Button::Left, Vec::new())
        };
        let (done, _) = run(&held, |event| event == "Left up", click);
        assert!(!done);
        assert!(held.lock().buttons().eq([Button::Left]));
    }

    #[test]
    fn a_failed_press_without_a_release_stays_held_only_when_it_can_still_arrive() {
        fn held_after_failures<const CAN_ARRIVE: bool>() -> SharedInput<String> {
            let held = SharedInput::default();
            let mut input = TrackedInput {
                port: FakePort::<CAN_ARRIVE> {
                    events: Vec::new(),
                    fails: |_| true,
                },
                held: &held,
                permit: &InputPermit::for_test(),
            };
            assert!(!input.key_action(KeyPhase::Down, "a", Vec::new()));
            assert!(!input.pointer_action(
                PointerKind::Down,
                (1.0, 2.0),
                None,
                Button::Left,
                Vec::new()
            ));
            held
        }
        let held = held_after_failures::<true>();
        // The next poll repeats both releases.
        assert_eq!(overdue(&held), ["a", "Left"]);
        assert!(held.lock().is_empty());
        assert!(held_after_failures::<false>().lock().is_empty());
    }

    /// Without the release, the next plain key would be a shortcut.
    #[test]
    fn a_failed_press_that_can_arrive_is_released_at_once() {
        let held = SharedInput::default();
        let press = |key: &'static str, modifiers: Vec<Modifier>| {
            move |input: &mut TrackedInput<'_, FakePort>| {
                input.key_action(KeyPhase::Press, key, modifiers)
            }
        };
        let save = press("s", vec![Modifier::Control]);
        let (done, events) = run(&held, |event| event == "Control down", save);
        assert!(!done);
        assert_eq!(events, ["Control down", "Control up"]);
        assert!(held.lock().is_empty());
        let (_, events) = run(&held, |_| false, press("w", Vec::new()));
        assert_eq!(events, ["w down", "w up"]);

        // The modifier went down before, and it goes up last.
        let save = press("s", vec![Modifier::Control]);
        let (done, events) = run(&held, |event| event == "s down", save);
        assert!(!done);
        assert_eq!(events, ["Control down", "s down", "s up", "Control up"]);
        assert!(held.lock().is_empty());

        for kind in [
            PointerKind::Down,
            PointerKind::Click(1),
            PointerKind::Click(2),
            PointerKind::Drag,
        ] {
            let (done, events) = run(
                &held,
                |event| event == "Left down",
                |input| {
                    input.pointer_action(kind, (1.0, 2.0), Some((3.0, 4.0)), Button::Left, vec![])
                },
            );
            assert!(!done);
            assert_eq!(events, ["Left down", "Left up"], "{kind:?}");
            assert!(held.lock().is_empty(), "{kind:?}");
        }
    }

    #[test]
    fn a_failed_release_is_overdue_only_for_an_input_that_is_down() {
        let release = |input: &mut TrackedInput<'_, FakePort>| {
            input.key_action(KeyPhase::Up, "a", Vec::new())
                | input.pointer_action(PointerKind::Up, (1.0, 2.0), None, Button::Left, Vec::new())
        };
        let held = SharedInput::default();
        assert!(!run(&held, |_| true, release).0);
        assert!(held.lock().is_empty());

        for key in ["a", "b"] {
            held.lock().key_down(key, key.into());
        }
        for button in [Button::Left, Button::Right] {
            held.lock().button_down(button);
        }
        assert!(!run(&held, |_| true, release).0);
        assert_eq!(overdue(&held), ["a", "Left"]);
        assert_eq!(held.lock().key_names(), ["b"], "nobody released it");
        assert!(held.lock().buttons().eq([Button::Right]));
    }

    #[test]
    fn a_key_goes_up_under_each_of_its_names() {
        let held = SharedInput::default();
        let key = |kind, name: &'static str| {
            move |input: &mut TrackedInput<'_, FakePort>| input.key_action(kind, name, Vec::new())
        };
        run(&held, |_| false, key(KeyPhase::Down, "ctrl"));
        assert_eq!(held.lock().key_names(), ["Control"]);
        run(&held, |_| false, key(KeyPhase::Up, "control"));
        assert!(held.lock().is_empty());
        // Alt that goes down and up alone would open the menu of an application.
        let release = |input: &mut TrackedInput<'_, FakePort>| {
            input.key_action(KeyPhase::Up, "x", vec![Modifier::Alt])
        };
        assert_eq!(run(&held, |_| false, release).1, ["x up"]);
        // A chord of a modifier with itself presses it once.
        let (_, events) = run(
            &held,
            |_| false,
            |input| input.key_action(KeyPhase::Press, "Shift", vec![Modifier::Shift]),
        );
        assert_eq!(events, ["Shift down", "Shift up"]);
    }

    #[test]
    fn only_the_release_of_a_key_that_the_keyboard_lacks_succeeds() {
        let held = SharedInput::default();
        for (phase, is_done) in [
            (KeyPhase::Down, false),
            (KeyPhase::Press, false),
            (KeyPhase::Up, true),
        ] {
            let absent = |input: &mut TrackedInput<'_, FakePort>| {
                input.key_action(phase, "absent", Vec::new())
            };
            let (done, events) = run(&held, |_| false, absent);
            assert_eq!((done, events.len()), (is_done, 0), "{phase:?}");
        }
    }

    /// Presses the stop shortcut after `remaining` events, and permits no later one.
    struct StoppingPort {
        signal: StopSignal,
        remaining: usize,
        down: Vec<String>,
        /// The point of the last pointer event.
        cursor: (f64, f64),
    }

    impl StoppingPort {
        fn send(&mut self, input: &str, down: Option<bool>) -> bool {
            assert!(self.remaining > 0, "{input} comes after the stop");
            match down {
                Some(true) => self.down.push(input.into()),
                Some(false) => self.down.retain(|held| held != input),
                None => {}
            }
            self.remaining -= 1;
            if self.remaining == 0 {
                self.signal.press();
            }
            true
        }
    }

    impl InputPort for StoppingPort {
        fn pause(_: std::time::Duration) {}
        type Code = String;

        const FAILED_PRESS_CAN_ARRIVE: bool = false;

        fn key_code(&mut self, key: &str) -> Option<String> {
            Some(key.into())
        }

        fn send_key(&mut self, key: &String, down: bool, _: &HeldInputs<String>) -> bool {
            self.send(key, Some(down))
        }

        fn send_pointer(
            &mut self,
            point: (f64, f64),
            button: Button,
            down: Option<bool>,
            _: &HeldInputs<String>,
        ) -> bool {
            self.cursor = point;
            self.send(&format!("{button:?}"), down)
        }
    }

    /// Runs an action once for each place of the stop shortcut between its events. Returns the number
    /// of the events.
    fn stop_at_each_event(action: impl Fn(&mut TrackedInput<'_, StoppingPort>) -> bool) -> usize {
        for remaining in 0.. {
            let signal = StopSignal::new();
            let held = SharedInput::default();
            let permit = InputPermit::until_stop(signal.permit());
            if remaining == 0 {
                signal.press();
            }
            let mut input = TrackedInput {
                port: StoppingPort {
                    signal,
                    remaining,
                    down: Vec::new(),
                    cursor: (0.0, 0.0),
                },
                held: &held,
                permit: &permit,
            };
            let is_done = action(&mut input);
            let (mut down, cursor) = (input.port.down, input.port.cursor);
            // The release thread and the pause of the session do this.
            held.lock().release_all(|input| {
                // A button that goes up at another point completes the drag.
                if let HeldInput::Button(_, point) = input {
                    assert_eq!(point, cursor, "after {remaining} events");
                }
                let name = name(input);
                let place = down.iter().position(|held| *held == name);
                down.remove(place.expect("only an input that is down goes up"));
                true
            });
            assert_eq!(down, [] as [&str; 0], "after {remaining} events");
            if !permit.is_ended() {
                assert!(is_done);
                return remaining - 1;
            }
        }
        unreachable!("an action has an end")
    }

    #[test]
    fn nothing_follows_the_stop_shortcut_and_each_pressed_input_goes_up_once() {
        let pointer = |kind, modifiers: &'static [Modifier]| {
            move |input: &mut TrackedInput<'_, StoppingPort>| {
                let end = Some((3.0, 4.0));
                input.pointer_action(kind, (1.0, 2.0), end, Button::Left, modifiers.to_vec())
            }
        };
        let chord = |input: &mut TrackedInput<'_, StoppingPort>| {
            input.key_action(
                KeyPhase::Press,
                "s",
                vec![Modifier::Control, Modifier::Shift],
            )
        };
        assert_eq!(stop_at_each_event(chord), 6);
        assert_eq!(stop_at_each_event(pointer(PointerKind::Move, &[])), 1);
        assert_eq!(stop_at_each_event(pointer(PointerKind::Click(3), &[])), 6);
        assert_eq!(
            stop_at_each_event(pointer(PointerKind::Drag, &[Modifier::Alt])),
            12
        );
    }

    /// The release thread and an action meet at each moment of the action.
    #[test]
    fn nothing_is_down_after_the_stop_whenever_it_comes() {
        struct Desktop(std::sync::Arc<std::sync::Mutex<Vec<String>>>);

        impl Desktop {
            fn turn(&self, input: &str, down: bool) -> bool {
                let mut inputs = self.0.lock().unwrap();
                inputs.retain(|held| held != input);
                inputs.extend(down.then(|| input.into()));
                true
            }
        }

        impl InputPort for Desktop {
            fn pause(_: std::time::Duration) {}
            type Code = String;

            const FAILED_PRESS_CAN_ARRIVE: bool = false;

            fn key_code(&mut self, key: &str) -> Option<String> {
                Some(key.into())
            }

            fn send_key(&mut self, key: &String, down: bool, _: &HeldInputs<String>) -> bool {
                self.turn(key, down)
            }

            fn send_pointer(
                &mut self,
                _: (f64, f64),
                button: Button,
                down: Option<bool>,
                _: &HeldInputs<String>,
            ) -> bool {
                down.is_none_or(|down| self.turn(&format!("{button:?}"), down))
            }
        }

        crate::test_limit::run_with_limit(|| {
            for round in 0..200 {
                let signal = StopSignal::new();
                let inputs = std::sync::Arc::default();
                let held = SharedInput::default();
                let (sender, released) = std::sync::mpsc::channel();
                let (desktop, shared) = (Desktop(std::sync::Arc::clone(&inputs)), held.clone());
                let _watch = signal.release_at_stop(signal.permit(), move || {
                    shared
                        .lock()
                        .release_all(|input| desktop.turn(&name(input), false));
                    sender.send(()).unwrap();
                });
                let permit = InputPermit::until_stop(signal.permit());
                let presser = std::thread::spawn(move || {
                    for _ in 0..round * 20 {
                        std::hint::spin_loop();
                    }
                    signal.press();
                });
                let mut input = TrackedInput {
                    port: Desktop(std::sync::Arc::clone(&inputs)),
                    held: &held,
                    permit: &permit,
                };
                let drag = PointerKind::Drag;
                let end = Some((3.0, 4.0));
                while input.pointer_action(drag, (1.0, 2.0), end, Button::Left, vec![Modifier::Alt])
                {
                }
                presser.join().unwrap();
                released.recv().unwrap();
                assert_eq!(*inputs.lock().unwrap(), [] as [&str; 0], "round {round}");
            }
        });
    }

    #[test]
    fn each_pointer_action_has_its_events() {
        let events = |kind: PointerKind, modifiers: Vec<Modifier>| {
            let held = SharedInput::default();
            let (done, events) = run(
                &held,
                |_| false,
                |input| {
                    input.pointer_action(
                        kind,
                        (1.0, 2.0),
                        Some((3.0, 4.0)),
                        Button::Right,
                        modifiers,
                    )
                },
            );
            assert!(done);
            events
        };
        assert_eq!(events(PointerKind::Move, Vec::new()), ["move 1 2"]);
        assert_eq!(
            events(PointerKind::Click(2), vec![Modifier::Shift]),
            [
                "Shift down",
                "Right down",
                "Right up",
                "Right down",
                "Right up",
                "Shift up"
            ]
        );
        let drag = events(PointerKind::Drag, Vec::new());
        assert_eq!(drag.len(), 10);
        assert_eq!(drag[0], "Right down");
        assert_eq!(drag[8..], ["move 3 4", "Right up"]);
        assert_eq!(events(PointerKind::Down, Vec::new()), ["Right down"]);
        assert_eq!(events(PointerKind::Up, Vec::new()), ["Right up"]);
    }
}
