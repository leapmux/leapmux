//! The key codes and the modifier flags that press a key on the active keyboard layout.
//!
//! A virtual keycode is a position on the keyboard. The position of `a` on a US keyboard gives
//! `q` on a French one, and there `Cmd+A` would quit the application. A key that prints a
//! character therefore goes through the active layout, and only the other keys have a fixed
//! position.

use super::bridge;
use super::input::{modifier_flags, K_CG_EVENT_FLAG_ALTERNATE, K_CG_EVENT_FLAG_SHIFT};
use crate::platform::action::Modifier;

/// The Carbon modifiers as `UCKeyTranslate` takes them: shifted right by 8 bits.
const COMMAND_STATE: u32 = 0x01;
const SHIFT_STATE: u32 = 0x02;
const OPTION_STATE: u32 = 0x08;

/// The keys of an ANSI keyboard that print a character, with the US layout: the key code, the
/// character, and the character with Shift.
const US_KEYS: [(u16, char, char); 48] = [
    (0x00, 'a', 'A'),
    (0x01, 's', 'S'),
    (0x02, 'd', 'D'),
    (0x03, 'f', 'F'),
    (0x04, 'h', 'H'),
    (0x05, 'g', 'G'),
    (0x06, 'z', 'Z'),
    (0x07, 'x', 'X'),
    (0x08, 'c', 'C'),
    (0x09, 'v', 'V'),
    (0x0B, 'b', 'B'),
    (0x0C, 'q', 'Q'),
    (0x0D, 'w', 'W'),
    (0x0E, 'e', 'E'),
    (0x0F, 'r', 'R'),
    (0x10, 'y', 'Y'),
    (0x11, 't', 'T'),
    (0x12, '1', '!'),
    (0x13, '2', '@'),
    (0x14, '3', '#'),
    (0x15, '4', '$'),
    (0x16, '6', '^'),
    (0x17, '5', '%'),
    (0x18, '=', '+'),
    (0x19, '9', '('),
    (0x1A, '7', '&'),
    (0x1B, '-', '_'),
    (0x1C, '8', '*'),
    (0x1D, '0', ')'),
    (0x1E, ']', '}'),
    (0x1F, 'o', 'O'),
    (0x20, 'u', 'U'),
    (0x21, '[', '{'),
    (0x22, 'i', 'I'),
    (0x23, 'p', 'P'),
    (0x25, 'l', 'L'),
    (0x26, 'j', 'J'),
    (0x27, '\'', '"'),
    (0x28, 'k', 'K'),
    (0x29, ';', ':'),
    (0x2A, '\\', '|'),
    (0x2B, ',', '<'),
    (0x2C, '/', '?'),
    (0x2D, 'n', 'N'),
    (0x2E, 'm', 'M'),
    (0x2F, '.', '>'),
    (0x31, ' ', ' '),
    (0x32, '`', '~'),
];

/// The key codes of F1 to F20.
const FUNCTION_KEYS: [u16; 20] = [
    0x7A, 0x78, 0x63, 0x76, 0x60, 0x61, 0x62, 0x64, 0x65, 0x6D, 0x67, 0x6F, 0x69, 0x6B, 0x71, 0x6A,
    0x40, 0x4F, 0x50, 0x5A,
];

/// A key press: the position of the key, and the flags of the modifiers that it needs.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct KeyStroke {
    pub keycode: u16,
    pub flags: u64,
}

/// The `uchr` data of a keyboard layout.
pub struct KeyboardLayout {
    data: Vec<u8>,
    keyboard_type: u32,
}

impl KeyboardLayout {
    /// Reads the layout that the user selected. Returns `None` for a layout without the data.
    #[must_use]
    pub fn active() -> Option<Self> {
        let mut keyboard_type = 0;
        // SAFETY: `keyboard_type` is writable, and `take_byte_buf` frees the returned bytes.
        let data = bridge::take_byte_buf(unsafe {
            bridge::lmx_macos_copy_keyboard_layout(&raw mut keyboard_type)
        });
        (!data.is_empty()).then_some(Self {
            data,
            keyboard_type,
        })
    }

    /// Finds the key that gives `character`, and the flags that it needs. A layout can give other
    /// characters while Command is down, so the search uses that state for a chord with it.
    fn stroke(&self, character: char, with_command: bool) -> Option<KeyStroke> {
        let base = if with_command { COMMAND_STATE } else { 0 };
        [
            (0, 0),
            (SHIFT_STATE, K_CG_EVENT_FLAG_SHIFT),
            (OPTION_STATE, K_CG_EVENT_FLAG_ALTERNATE),
            (
                SHIFT_STATE | OPTION_STATE,
                K_CG_EVENT_FLAG_SHIFT | K_CG_EVENT_FLAG_ALTERNATE,
            ),
        ]
        .into_iter()
        .find_map(|(state, flags)| {
            // Without the keypad, which gives digits on a layout whose digit row needs Shift.
            (0..0x80)
                .filter(|keycode| !matches!(keycode, 0x41..=0x5C | 0x5F))
                .find(|&keycode| self.character(keycode, base | state) == Some(character))
                .map(|keycode| KeyStroke { keycode, flags })
        })
    }

    fn character(&self, keycode: u16, modifier_state: u32) -> Option<char> {
        // SAFETY: `data` is a complete `uchr` resource, and the call only reads it.
        let unit = unsafe {
            bridge::lmx_macos_layout_character(
                self.data.as_ptr(),
                self.keyboard_type,
                keycode,
                modifier_state,
            )
        };
        char::from_u32(u32::from(unit)).filter(|character| *character != '\0')
    }
}

/// Resolves a key name of a browser, or a single character, with the modifiers of its chord.
///
/// A letter ignores its case, so `Cmd+P` does not press Shift. A character that the layout does
/// not have, such as `c` on a Cyrillic one, uses its position on a US keyboard.
#[must_use]
pub(super) fn key_stroke(
    key: &str,
    modifiers: &[Modifier],
    layout: Option<&KeyboardLayout>,
) -> Option<KeyStroke> {
    let mut stroke = single_character(key).map_or_else(
        || {
            Some(KeyStroke {
                keycode: named_keycode(key)?,
                flags: 0,
            })
        },
        |character| character_stroke(character, modifiers.contains(&Modifier::Meta), layout),
    )?;
    stroke.flags |= modifier_flags(modifiers);
    Some(stroke)
}

fn single_character(text: &str) -> Option<char> {
    let mut characters = text.chars();
    characters.next().filter(|_| characters.next().is_none())
}

fn character_stroke(
    character: char,
    with_command: bool,
    layout: Option<&KeyboardLayout>,
) -> Option<KeyStroke> {
    let lowercase = character.to_lowercase().next().unwrap_or(character);
    layout
        .and_then(|layout| {
            layout
                .stroke(lowercase, with_command)
                .or_else(|| layout.stroke(character, with_command))
        })
        .or_else(|| {
            US_KEYS.iter().find_map(|&(keycode, plain, shifted)| {
                let flags = match lowercase {
                    _ if plain == lowercase => 0,
                    _ if shifted == lowercase => K_CG_EVENT_FLAG_SHIFT,
                    _ => return None,
                };
                Some(KeyStroke { keycode, flags })
            })
        })
}

/// The key codes of the modifiers.
const MODIFIER_KEYS: [(Modifier, u16); 4] = [
    (Modifier::Meta, 0x37),
    (Modifier::Shift, 0x38),
    (Modifier::Alt, 0x3A),
    (Modifier::Control, 0x3B),
];

/// Returns the modifier that a key code of `key_stroke` presses.
#[must_use]
pub(super) fn modifier_of(keycode: u16) -> Option<Modifier> {
    let key = MODIFIER_KEYS.iter().find(|(_, code)| *code == keycode);
    key.map(|(modifier, _)| *modifier)
}

/// The position of a key that prints no character.
fn named_keycode(name: &str) -> Option<u16> {
    let name = name.trim().to_ascii_lowercase();
    if let Some(modifier) = Modifier::parse(&name) {
        let key = MODIFIER_KEYS.iter().find(|(key, _)| *key == modifier);
        return key.map(|(_, code)| *code);
    }
    if let Some(number) = name
        .strip_prefix('f')
        .and_then(|digits| digits.parse::<usize>().ok())
    {
        return FUNCTION_KEYS.get(number.checked_sub(1)?).copied();
    }
    Some(match name.as_str() {
        "return" | "enter" => 0x24,
        "tab" => 0x30,
        "space" => 0x31,
        "backspace" => 0x33,
        "escape" | "esc" => 0x35,
        "insert" | "help" => 0x72,
        "home" => 0x73,
        "pageup" => 0x74,
        "delete" => 0x75,
        "end" => 0x77,
        "pagedown" => 0x79,
        "left" | "arrowleft" => 0x7B,
        "right" | "arrowright" => 0x7C,
        "down" | "arrowdown" => 0x7D,
        "up" | "arrowup" => 0x7E,
        _ => return None,
    })
}

#[cfg(test)]
mod tests {
    use super::super::input::K_CG_EVENT_FLAG_COMMAND;
    use super::*;

    /// Builds the `uchr` data of a layout with a table for no modifier and one for Shift.
    /// Each entry has the key code and the two characters.
    fn layout(keys: &[(u16, char, char)]) -> KeyboardLayout {
        const KEYS: usize = 0x80;
        const MODIFIERS: usize = 40;
        const TABLE_INDEX: usize = 64;
        const TABLES: usize = 80;
        let mut words = vec![0_u16; TABLES / 2 + 2 * KEYS];
        let mut long = |offset: usize, value: usize| {
            words[offset / 2] = value as u16;
            words[offset / 2 + 1] = (value >> 16) as u16;
        };
        long(8, 1); // One entry for all keyboard types.
        long(16, 0xFFFF);
        long(20, MODIFIERS);
        long(24, TABLE_INDEX);
        long(MODIFIERS + 4, 16); // The states without Control and Caps Lock.
        long(TABLE_INDEX + 4, 2);
        long(TABLE_INDEX + 8, TABLES);
        long(TABLE_INDEX + 12, TABLES + 2 * KEYS);
        words[0] = 0x1002; // kUCKeyLayoutHeaderFormat
        words[MODIFIERS / 2] = 0x3001; // kUCKeyModifiersToTableNumFormat
        words[TABLE_INDEX / 2] = 0x4001; // kUCKeyToCharTableIndexFormat
        words[TABLE_INDEX / 2 + 1] = KEYS as u16;
        // Each byte is a state. Two of four states have Shift, and they select the second table.
        for pair in 0..8 {
            words[MODIFIERS / 2 + 4 + pair] = if pair % 2 == 1 { 0x0101 } else { 0 };
        }
        for &(keycode, plain, shifted) in keys {
            words[TABLES / 2 + usize::from(keycode)] = plain as u16;
            words[TABLES / 2 + KEYS + usize::from(keycode)] = shifted as u16;
        }
        KeyboardLayout {
            data: words.into_iter().flat_map(u16::to_ne_bytes).collect(),
            keyboard_type: 40,
        }
    }

    const fn stroke(keycode: u16, flags: u64) -> KeyStroke {
        KeyStroke { keycode, flags }
    }

    #[test]
    fn each_key_name_of_a_browser_has_its_key_code() {
        for (name, keycode) in [
            ("Backspace", 0x33),
            ("Delete", 0x75),
            ("Enter", 0x24),
            ("Tab", 0x30),
            ("Escape", 0x35),
            (" ", 0x31),
            ("Insert", 0x72),
            ("Home", 0x73),
            ("End", 0x77),
            ("PageUp", 0x74),
            ("PageDown", 0x79),
            ("ArrowLeft", 0x7B),
            ("ArrowRight", 0x7C),
            ("ArrowDown", 0x7D),
            ("ArrowUp", 0x7E),
            ("F1", 0x7A),
            ("F5", 0x60),
            ("F12", 0x6F),
            ("F20", 0x5A),
            ("Meta", 0x37),
            ("Shift", 0x38),
            ("Alt", 0x3A),
            ("Control", 0x3B),
        ] {
            assert_eq!(
                key_stroke(name, &[], None),
                Some(stroke(keycode, 0)),
                "{name:?}"
            );
        }
        for name in crate::platform::action::BROWSER_KEY_NAMES {
            assert!(key_stroke(name, &[], None).is_some(), "{name:?}");
        }
        for name in ["", "F0", "F21", "Dead", "Unidentified", "é"] {
            assert_eq!(key_stroke(name, &[], None), None, "{name:?}");
        }
    }

    #[test]
    fn each_printable_ascii_character_has_a_key_without_a_layout() {
        let missing: String = (' '..='~')
            .filter(|character| key_stroke(&character.to_string(), &[], None).is_none())
            .collect();
        assert_eq!(missing, "");
        assert_eq!(
            key_stroke("?", &[], None),
            Some(stroke(0x2C, K_CG_EVENT_FLAG_SHIFT))
        );
        assert_eq!(
            key_stroke(",", &[Modifier::Meta], None),
            Some(stroke(0x2B, K_CG_EVENT_FLAG_COMMAND))
        );
        // The case of a letter does not press Shift. Only the modifier does.
        assert_eq!(key_stroke("P", &[], None), Some(stroke(0x23, 0)));
        assert_eq!(
            key_stroke("P", &[Modifier::Meta, Modifier::Shift], None),
            Some(stroke(
                0x23,
                K_CG_EVENT_FLAG_COMMAND | K_CG_EVENT_FLAG_SHIFT
            ))
        );
    }

    #[test]
    fn a_chord_presses_the_key_that_gives_the_character_on_the_active_layout() {
        // A part of the French layout. The keypad gives a digit without Shift.
        let french = layout(&[
            (0x00, 'q', 'Q'),
            (0x0C, 'a', 'A'),
            (0x12, '&', '1'),
            (0x53, '1', '1'),
        ]);
        let resolve = |key, modifiers: &[Modifier]| key_stroke(key, modifiers, Some(&french));
        assert_eq!(
            resolve("a", &[Modifier::Meta]),
            Some(stroke(0x0C, K_CG_EVENT_FLAG_COMMAND))
        );
        assert_eq!(resolve("q", &[]), Some(stroke(0x00, 0)));
        assert_eq!(resolve("A", &[]), Some(stroke(0x0C, 0)));
        assert_eq!(resolve("1", &[]), Some(stroke(0x12, K_CG_EVENT_FLAG_SHIFT)));
        // The layout has no "c", so its position on a US keyboard is the best choice.
        assert_eq!(resolve("c", &[]), Some(stroke(0x08, 0)));
        assert_eq!(resolve("Enter", &[]), Some(stroke(0x24, 0)));
    }
}
