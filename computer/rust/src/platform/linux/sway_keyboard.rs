//! The keyboard of a private Sway desktop.
//!
//! It stays for the life of the desktop. An application learns of a keyboard only through an
//! event, so it loses the keys of a keyboard that appears for one press, as with `wtype`.

use std::collections::{BTreeMap, HashSet};
use std::fmt::Write;

use super::keys;

/// The codes of `linux/input-event-codes.h` for the keys that print a character, in runs of
/// consecutive codes. Each run holds the characters without and with Shift.
const PRINTING_KEYS: &[(u32, &str, &str)] = &[
    (2, "1234567890-=", "!@#$%^&*()_+"),
    (16, "qwertyuiop[]", "QWERTYUIOP{}"),
    (30, "asdfghjkl;'`", "ASDFGHJKL:\"~"),
    (43, "\\zxcvbnm,./", "|ZXCVBNM<>?"),
];

const SHIFT_CODE: u32 = 42;

/// The codes of the other keys.
const OTHER_KEYS: &[(u32, u32)] = &[
    (1, keys::ESCAPE),
    (14, keys::BACKSPACE),
    (15, keys::TAB),
    (28, keys::RETURN),
    (29, keys::CONTROL),
    (SHIFT_CODE, keys::SHIFT),
    (56, keys::ALT),
    (57, 0x20),
    (58, keys::CAPS_LOCK),
    (102, keys::HOME),
    (103, keys::UP),
    (104, keys::PAGE_UP),
    (105, keys::LEFT),
    (106, keys::RIGHT),
    (107, keys::END),
    (108, keys::DOWN),
    (109, keys::PAGE_DOWN),
    (110, keys::INSERT),
    (111, keys::DELETE),
    (125, keys::META),
    (127, keys::MENU),
];

/// The code of a function key, from F1 to F24.
fn function_key_code(number: u32) -> u32 {
    match number {
        1..=10 => 58 + number,
        11 | 12 => 76 + number,
        _ => 170 + number,
    }
}

/// The codes for the symbols that a US keyboard lacks. No other key of the keymap uses them, and an
/// X11 application knows no code above 247.
///
/// Chromium drops a key whose code is not in its table, without regard to the symbol: see
/// `WaylandKeyboard::DispatchKey` in `ui/ozone/platform/wayland/host/wayland_keyboard.cc`. That
/// table has only 17 of the codes from 200 to 247. A browser also acts on some of its codes, such
/// as the one for "back", and then types nothing. So these are only codes for which Chromium types
/// the symbol. `chromium_gets_each_symbol_that_the_keyboard_lacks` tests each of them.
const EXTRA_CODES: [u32; 35] = [
    71, 72, 73, 75, 76, 77, 78, 79, 80, 81, 82, 98, 117, 121, // number block
    85, 86, 89, 90, 91, 92, 93, 94, 122, 123, 124, // Asian keyboards
    118, 169, 174, 207, 208, 209, 210, 234, 235, 244,
];

/// The mask bits that XKB gives to the modifiers of a keyboard.
const SHIFT_MASK: u32 = 1;
const LOCK_MASK: u32 = 1 << 1;
const CONTROL_MASK: u32 = 1 << 2;
const ALT_MASK: u32 = 1 << 3;
const META_MASK: u32 = 1 << 6;

fn modifier_mask(symbol: u32) -> u32 {
    match symbol {
        keys::SHIFT => SHIFT_MASK,
        keys::CONTROL => CONTROL_MASK,
        keys::ALT => ALT_MASK,
        keys::META => META_MASK,
        _ => 0,
    }
}

/// A key of the keymap that gives a symbol.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) struct Key {
    code: u32,
    pub(super) needs_shift: bool,
}

/// What a new keymap does to the keys that an application possibly did not read yet.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum KeymapChange {
    None,
    /// Each key keeps its symbol.
    Extended,
    /// A key has another symbol now.
    Replaced,
}

/// A US keyboard, and extra keys for the symbols that it lacks.
#[derive(Clone, Default)]
struct Keymap {
    /// The symbols of `EXTRA_CODES`, in the same order.
    extra: Vec<u32>,
}

impl Keymap {
    /// Each key of a US keyboard: its code, its symbol, and its symbol with Shift.
    fn us_keys() -> impl Iterator<Item = (u32, u32, Option<u32>)> {
        let printing = PRINTING_KEYS.iter().flat_map(|&(first, plain, shifted)| {
            (first..)
                .zip(plain.chars().zip(shifted.chars()))
                .map(|(code, (plain, shifted))| (code, plain.into(), Some(shifted.into())))
        });
        let other = OTHER_KEYS
            .iter()
            .map(|&(code, symbol)| (code, symbol, None));
        let function = (1..=keys::FUNCTION_KEYS)
            .map(|number| (function_key_code(number), keys::F1 + number - 1, None));
        printing.chain(other).chain(function)
    }

    fn find(&self, symbol: u32) -> Option<Key> {
        Self::us_keys()
            .find_map(|(code, plain, shifted)| {
                let needs_shift = shifted == Some(symbol);
                (plain == symbol || needs_shift).then_some(Key { code, needs_shift })
            })
            .or_else(|| {
                let index = self.extra.iter().position(|extra| *extra == symbol)?;
                Some(Key {
                    code: *EXTRA_CODES.get(index)?,
                    needs_shift: false,
                })
            })
    }

    /// Adds a key for each symbol of `required` that has none, and then for the symbols of
    /// `later` as long as there is room.
    ///
    /// The present extra keys stay when there is room, because an X11 application can read its
    /// keymap later than the events of the keys.
    fn add(&mut self, required: &[u32], later: impl IntoIterator<Item = u32>) -> KeymapChange {
        let room = EXTRA_CODES.len();
        let missing: HashSet<_> = required
            .iter()
            .filter(|symbol| self.find(**symbol).is_none())
            .collect();
        if missing.is_empty() {
            return KeymapChange::None;
        }
        let replaces = self.extra.len() + missing.len() > room;
        if replaces {
            self.extra.clear();
        }
        for symbol in required.iter().copied().chain(later) {
            if self.extra.len() == room {
                break;
            }
            if self.find(symbol).is_none() {
                self.extra.push(symbol);
            }
        }
        if replaces {
            KeymapChange::Replaced
        } else {
            KeymapChange::Extended
        }
    }

    /// The keymap in the text format of XKB. The compositor completes it and sends it to the
    /// applications.
    fn text(&self) -> String {
        /// The code of a key in XKB is higher by this number.
        const XKB_OFFSET: u32 = 8;
        let mut codes = String::new();
        let mut symbols = String::new();
        let extra = EXTRA_CODES
            .into_iter()
            .zip(&self.extra)
            .map(|(code, symbol)| (code, *symbol, None));
        for (code, plain, shifted) in Self::us_keys().chain(extra) {
            let _ = writeln!(codes, "<K{code}> = {};", code + XKB_OFFSET);
            let _ = match shifted {
                Some(shifted) => {
                    writeln!(symbols, "key <K{code}> {{ [ {plain:#x}, {shifted:#x} ] }};")
                }
                None => writeln!(symbols, "key <K{code}> {{ [ {plain:#x} ] }};"),
            };
        }
        format!(
            "xkb_keymap {{\n\
             xkb_keycodes \"leapmux\" {{\nminimum = 8;\nmaximum = 255;\n{codes}}};\n\
             xkb_types \"leapmux\" {{ include \"complete\" }};\n\
             xkb_compatibility \"leapmux\" {{ include \"complete\" }};\n\
             xkb_symbols \"leapmux\" {{\n{symbols}\
             modifier_map Shift {{ <K42> }};\n\
             modifier_map Lock {{ <K58> }};\n\
             modifier_map Control {{ <K29> }};\n\
             modifier_map Mod1 {{ <K56> }};\n\
             modifier_map Mod4 {{ <K125> }};\n\
             }};\n}};\n"
        )
    }
}

/// A request to the virtual keyboard of the compositor.
#[derive(Clone, Debug, PartialEq, Eq)]
pub(super) enum KeyboardRequest {
    /// The complete keymap, in the text format of XKB. `replaces` states that a key gets another
    /// symbol, so each application must read its earlier keys first.
    Keymap {
        text: String,
        replaces: bool,
    },
    Key {
        code: u32,
        down: bool,
    },
    Modifiers {
        depressed: u32,
        locked: u32,
    },
}

/// The state of the keyboard. It turns symbols and text into requests, and sends nothing.
#[derive(Clone, Default)]
pub(super) struct Keyboard {
    keymap: Keymap,
    /// The code of each symbol that is down. A new keymap can give the symbol another code, and
    /// a release with that one would leave the pressed key down.
    pressed: BTreeMap<u32, u32>,
    depressed: u32,
    locked: u32,
}

impl Keyboard {
    /// The number of characters in one part of a text. The events of a part fit into the
    /// buffer of 4 KiB that Sway keeps for an application. Sway ends the connection of an
    /// application whose buffer overflows.
    pub(super) const PART: usize = 10;

    /// The number of later characters whose symbols a new keymap also gets.
    const PREVIEW: usize = 1000;

    /// The keymap that the compositor needs before the first key.
    pub(super) fn first_keymap(&self) -> KeyboardRequest {
        KeyboardRequest::Keymap {
            text: self.keymap.text(),
            replaces: false,
        }
    }

    /// Reports whether a key gives `symbol` only together with Shift.
    pub(super) fn needs_shift(&self, symbol: u32) -> bool {
        self.keymap.find(symbol).is_some_and(|key| key.needs_shift)
    }

    fn modifiers(&self) -> KeyboardRequest {
        KeyboardRequest::Modifiers {
            depressed: self.depressed,
            locked: self.locked,
        }
    }

    /// Presses the key of `symbol`, or releases the one that went down for it.
    pub(super) fn key(&mut self, symbol: u32, down: bool) -> Vec<KeyboardRequest> {
        let mut requests = Vec::new();
        let code = if let Some(code) = self.pressed.get(&symbol) {
            *code
        } else if !down {
            // Its press never went out.
            return requests;
        } else {
            self.add_keys(&[symbol], std::iter::empty(), &mut requests);
            let Some(key) = self.keymap.find(symbol) else {
                return requests;
            };
            key.code
        };
        if down {
            self.pressed.insert(symbol, code);
        } else {
            self.pressed.remove(&symbol);
        }
        requests.push(KeyboardRequest::Key { code, down });
        let mask = modifier_mask(symbol);
        if down {
            self.depressed |= mask;
        } else {
            self.depressed &= !mask;
        }
        if symbol == keys::CAPS_LOCK && down {
            self.locked ^= LOCK_MASK;
        } else if mask == 0 {
            return requests;
        }
        requests.push(self.modifiers());
        requests
    }

    fn add_keys(
        &mut self,
        required: &[u32],
        later: impl IntoIterator<Item = u32>,
        requests: &mut Vec<KeyboardRequest>,
    ) {
        let change = self.keymap.add(required, later);
        if change != KeymapChange::None {
            requests.push(KeyboardRequest::Keymap {
                text: self.keymap.text(),
                replaces: change == KeymapChange::Replaced,
            });
            if (self.depressed, self.locked) != (0, 0) {
                requests.push(self.modifiers());
            }
        }
    }

    /// Types the first characters of `text`. Returns the requests and the length of these
    /// characters in bytes, or `None` for a control character without a key.
    ///
    /// The held modifiers do not apply to the text, and they are active again after it.
    pub(super) fn type_part(&mut self, text: &str) -> Option<(Vec<KeyboardRequest>, usize)> {
        let part: String = text.chars().take(Self::PART).collect();
        let symbols: Vec<_> = part
            .chars()
            .map(keys::character_symbol)
            .collect::<Option<_>>()?;
        let mut requests = Vec::new();
        // A new keymap costs each application some milliseconds, so it also gets the symbols of
        // the later parts.
        let later = text
            .chars()
            .skip(Self::PART)
            .take(Self::PREVIEW)
            .filter_map(keys::character_symbol);
        self.add_keys(&symbols, later, &mut requests);
        let without_modifiers = KeyboardRequest::Modifiers {
            depressed: 0,
            locked: 0,
        };
        let has_modifiers = (self.depressed, self.locked) != (0, 0);
        if has_modifiers {
            requests.push(without_modifiers.clone());
        }
        for symbol in symbols {
            let Key { code, needs_shift } = self.keymap.find(symbol)?;
            let key = |code, down| KeyboardRequest::Key { code, down };
            // The key of a held Shift is down already.
            let presses_shift = needs_shift && self.depressed & SHIFT_MASK == 0;
            if presses_shift {
                requests.push(key(SHIFT_CODE, true));
            }
            if needs_shift {
                requests.push(KeyboardRequest::Modifiers {
                    depressed: SHIFT_MASK,
                    locked: 0,
                });
            }
            requests.extend([key(code, true), key(code, false)]);
            if presses_shift {
                requests.push(key(SHIFT_CODE, false));
            }
            if needs_shift {
                requests.push(without_modifiers.clone());
            }
        }
        if has_modifiers {
            requests.push(self.modifiers());
        }
        Some((requests, part.len()))
    }
}

#[cfg(target_os = "linux")]
pub(super) use protocol::{VirtualKeyboard, MANAGER};

/// The protocol `virtual-keyboard-unstable-v1`. No crate of the companion has it, so this
/// module declares it as `wayland-scanner` would.
#[cfg(target_os = "linux")]
mod protocol {
    use std::fs::File;
    use std::io::{self, Seek, Write};
    use std::os::fd::{AsRawFd, FromRawFd, OwnedFd, RawFd};
    use std::sync::Arc;

    use wayland_client::backend::protocol::{
        AllowNull, Argument, ArgumentType, Interface, Message, MessageDesc,
    };
    use wayland_client::backend::{smallvec::smallvec, Backend, ObjectData, ObjectId};
    use wayland_client::protocol::{
        __interfaces::WL_SEAT_INTERFACE, wl_registry, wl_registry::WlRegistry, wl_seat::WlSeat,
    };
    use wayland_client::{Connection, Proxy};

    use super::KeyboardRequest;

    pub(in crate::platform::linux) const MANAGER: &str = "zwp_virtual_keyboard_manager_v1";

    const fn request(name: &'static str, signature: &'static [ArgumentType]) -> MessageDesc {
        MessageDesc {
            name,
            signature,
            since: 1,
            is_destructor: false,
            child_interface: None,
            arg_interfaces: &[],
        }
    }

    static KEYBOARD_INTERFACE: Interface = Interface {
        name: "zwp_virtual_keyboard_v1",
        version: 1,
        requests: &[
            request(
                "keymap",
                &[ArgumentType::Uint, ArgumentType::Fd, ArgumentType::Uint],
            ),
            request("key", &[ArgumentType::Uint; 3]),
            request("modifiers", &[ArgumentType::Uint; 4]),
        ],
        events: &[],
        c_ptr: None,
    };

    static MANAGER_INTERFACE: Interface = Interface {
        name: MANAGER,
        version: 1,
        requests: &[MessageDesc {
            child_interface: Some(&KEYBOARD_INTERFACE),
            arg_interfaces: &[&WL_SEAT_INTERFACE],
            ..request(
                "create_virtual_keyboard",
                &[ArgumentType::Object(AllowNull::No), ArgumentType::NewId],
            )
        }],
        events: &[],
        c_ptr: None,
    };

    /// Neither interface has events.
    struct WithoutEvents;

    impl ObjectData for WithoutEvents {
        fn event(
            self: Arc<Self>,
            _: &Backend,
            _: Message<ObjectId, OwnedFd>,
        ) -> Option<Arc<dyn ObjectData>> {
            None
        }

        fn destroyed(&self, _: ObjectId) {}
    }

    fn closed(_: impl std::error::Error) -> io::Error {
        io::Error::new(io::ErrorKind::NotConnected, "Sway closed the connection")
    }

    pub(in crate::platform::linux) struct VirtualKeyboard {
        backend: Backend,
        id: ObjectId,
    }

    impl VirtualKeyboard {
        /// Adds a keyboard to `seat`. `manager` is the number of the global object `MANAGER`.
        pub(in crate::platform::linux) fn create(
            connection: &Connection,
            registry: &WlRegistry,
            manager: u32,
            seat: &WlSeat,
        ) -> io::Result<Self> {
            let manager = connection
                .send_request(
                    registry,
                    wl_registry::Request::Bind {
                        name: manager,
                        id: (&MANAGER_INTERFACE, 1),
                    },
                    Some(Arc::new(WithoutEvents)),
                )
                .map_err(closed)?;
            let backend = connection.backend();
            let message = Message {
                sender_id: manager,
                opcode: 0,
                args: smallvec![
                    Argument::Object(seat.id()),
                    Argument::NewId(ObjectId::null())
                ],
            };
            let id = backend
                .send_request(message, Some(Arc::new(WithoutEvents)), None)
                .map_err(closed)?;
            Ok(Self { backend, id })
        }

        /// Sends the requests. `time` counts milliseconds.
        pub(in crate::platform::linux) fn send(
            &self,
            requests: &[KeyboardRequest],
            time: u32,
        ) -> io::Result<()> {
            for request in requests {
                match request {
                    KeyboardRequest::Keymap { text, .. } => self.send_keymap(text)?,
                    KeyboardRequest::Key { code, down } => {
                        self.send_values(1, &[time, *code, u32::from(*down)])?;
                    }
                    KeyboardRequest::Modifiers { depressed, locked } => {
                        self.send_values(2, &[*depressed, 0, *locked, 0])?;
                    }
                }
            }
            Ok(())
        }

        fn send_values(&self, opcode: u16, values: &[u32]) -> io::Result<()> {
            self.send_message(opcode, values.iter().copied().map(Argument::Uint).collect())
        }

        fn send_message(
            &self,
            opcode: u16,
            args: Vec<Argument<ObjectId, RawFd>>,
        ) -> io::Result<()> {
            let message = Message {
                sender_id: self.id.clone(),
                opcode,
                args: args.into(),
            };
            self.backend
                .send_request(message, None, None)
                .map(|_| ())
                .map_err(closed)
        }

        fn send_keymap(&self, text: &str) -> io::Result<()> {
            const XKB_V1: u32 = 1;
            // SAFETY: The kernel copies the fixed C string and returns a new descriptor.
            let fd = unsafe { libc::memfd_create(c"leapmux-keymap".as_ptr(), libc::MFD_CLOEXEC) };
            if fd < 0 {
                return Err(io::Error::last_os_error());
            }
            // SAFETY: `memfd_create` returned a descriptor that nothing else owns.
            let mut file = File::from(unsafe { OwnedFd::from_raw_fd(fd) });
            file.write_all(text.as_bytes())?;
            file.write_all(&[0])?;
            file.rewind()?;
            let size = u32::try_from(text.len() + 1).map_err(io::Error::other)?;
            // The backend duplicates the descriptor before the call returns.
            self.send_message(
                0,
                vec![
                    Argument::Uint(XKB_V1),
                    Argument::Fd(file.as_raw_fd()),
                    Argument::Uint(size),
                ],
            )
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::platform::action::BROWSER_KEY_NAMES;

    fn key(code: u32, down: bool) -> KeyboardRequest {
        KeyboardRequest::Key { code, down }
    }

    fn modifiers(depressed: u32, locked: u32) -> KeyboardRequest {
        KeyboardRequest::Modifiers { depressed, locked }
    }

    #[test]
    fn each_key_has_its_own_code() {
        let mut codes: Vec<_> = Keymap::us_keys().map(|(code, ..)| code).collect();
        codes.extend(EXTRA_CODES);
        let count = codes.len();
        codes.sort_unstable();
        codes.dedup();
        assert_eq!(codes.len(), count);
        assert!(
            codes.iter().all(|code| *code <= 247),
            "X11 has no higher code"
        );
        let code = |name| {
            Keymap::default()
                .find(keys::symbol(name).unwrap())
                .unwrap()
                .code
        };
        assert_eq!(
            ["a", "m", "0", "F10", "F11", "F13", "F24", "ArrowUp"].map(code),
            [30, 50, 11, 68, 87, 183, 194, 103]
        );
        for name in BROWSER_KEY_NAMES {
            assert!(
                !Keymap::default()
                    .find(keys::symbol(name).unwrap())
                    .unwrap()
                    .needs_shift
            );
        }
    }

    #[test]
    fn a_held_modifier_applies_to_the_next_key() {
        let mut keyboard = Keyboard::default();
        assert_eq!(
            keyboard.key(keys::CONTROL, true),
            [key(29, true), modifiers(CONTROL_MASK, 0)]
        );
        assert_eq!(keyboard.key(u32::from('c'), true), [key(46, true)]);
        assert_eq!(keyboard.key(u32::from('c'), false), [key(46, false)]);
        assert_eq!(
            keyboard.key(keys::CONTROL, false),
            [key(29, false), modifiers(0, 0)]
        );
        // Caps Lock changes its state at the press.
        assert_eq!(
            keyboard.key(keys::CAPS_LOCK, true),
            [key(58, true), modifiers(0, LOCK_MASK)]
        );
        assert_eq!(keyboard.key(keys::CAPS_LOCK, false), [key(58, false)]);
        // A key that never went down, because the application did not read its input.
        assert_eq!(keyboard.key(u32::from('é'), false), []);
        assert!(keyboard.needs_shift(u32::from('+')) && !keyboard.needs_shift(u32::from('=')));
    }

    #[test]
    fn a_held_key_goes_up_at_its_code_after_a_new_keymap() {
        let mut keyboard = Keyboard::default();
        let held = 0xe9;
        let requests = keyboard.key(held, true);
        let code = EXTRA_CODES[0];
        assert_eq!(requests.last(), Some(&key(code, true)));
        // The text needs more than each extra key, so the keymap loses the held symbol.
        let text: String = ('а'..='я').chain('α'..='ω').collect();
        let (first, last) = text.split_at(text.len() - 20);
        keyboard.type_part(first).unwrap();
        keyboard.type_part(last).unwrap();
        assert_eq!(keyboard.keymap.find(held), None);
        assert_eq!(keyboard.key(held, false), [key(code, false)]);
        // The next press uses the new keymap.
        assert_ne!(keyboard.key(held, true).last(), Some(&key(code, true)));
    }

    #[test]
    fn a_text_ignores_the_held_modifiers_and_restores_them() {
        let mut keyboard = Keyboard::default();
        let (requests, length) = keyboard.type_part("aB").unwrap();
        assert_eq!(length, 2);
        assert_eq!(
            requests,
            [
                key(30, true),
                key(30, false),
                key(SHIFT_CODE, true),
                modifiers(SHIFT_MASK, 0),
                key(48, true),
                key(48, false),
                key(SHIFT_CODE, false),
                modifiers(0, 0),
            ]
        );
        keyboard.key(keys::SHIFT, true);
        keyboard.key(keys::CAPS_LOCK, true);
        let (requests, _) = keyboard.type_part("aB").unwrap();
        assert_eq!(
            requests,
            [
                modifiers(0, 0),
                key(30, true),
                key(30, false),
                modifiers(SHIFT_MASK, 0),
                key(48, true),
                key(48, false),
                modifiers(0, 0),
                modifiers(SHIFT_MASK, LOCK_MASK),
            ]
        );
    }

    #[test]
    fn a_text_is_typed_in_parts_and_a_new_symbol_changes_the_keymap_once() {
        let mut keyboard = Keyboard::default();
        // 60 different characters without a key on a US keyboard.
        let text: String = ('а'..='я').chain('α'..='ω').chain("éßñ".chars()).collect();
        assert_eq!(text.chars().count(), 60);
        let (mut rest, mut keymaps, mut presses) = (text.as_str(), 0, 0);
        while !rest.is_empty() {
            let (requests, length) = keyboard.type_part(rest).unwrap();
            for request in requests {
                match request {
                    KeyboardRequest::Keymap { .. } => keymaps += 1,
                    KeyboardRequest::Key { down: true, code } => {
                        assert!(EXTRA_CODES.contains(&code));
                        presses += 1;
                    }
                    _ => {}
                }
            }
            rest = &rest[length..];
        }
        assert_eq!((keymaps, presses), (2, 60));
        assert!(keyboard.type_part("a\u{0}").is_none());
        assert_eq!(keyboard.type_part(""), Some((Vec::new(), 0)));
    }

    #[test]
    fn the_keymap_text_has_the_extra_symbols() {
        let mut keymap = Keymap::default();
        let change = keymap.add(&[u32::from('a'), u32::from('?')], [0xe9]);
        assert_eq!(change, KeymapChange::None);
        let change = keymap.add(&[0xe9, 0xe9], [u32::from('b'), 0x0100_0444]);
        assert_eq!(change, KeymapChange::Extended);
        assert_eq!(keymap.extra, [0xe9, 0x0100_0444]);
        let keyboard = Keyboard {
            keymap,
            ..Default::default()
        };
        let KeyboardRequest::Keymap { text, .. } = keyboard.first_keymap() else {
            panic!("a keyboard starts with its keymap")
        };
        for line in [
            "<K30> = 38;",
            "key <K30> { [ 0x61, 0x41 ] };",
            "key <K71> { [ 0xe9 ] };",
            "key <K72> { [ 0x1000444 ] };",
        ] {
            assert!(text.contains(line), "{line}");
        }
    }
}
