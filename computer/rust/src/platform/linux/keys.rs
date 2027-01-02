//! The symbols of the keys, which X11 and the keymaps of Wayland share.

use crate::platform::action::{Button, Modifier};

/// What the press and the release of a key need.
#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
pub(super) struct KeyCode {
    /// The key code of an X11 server. 0 on Sway, whose keyboard finds the key of a symbol itself.
    pub(super) x11: u8,
    pub(super) symbol: u32,
}

/// The `evdev` code of a mouse button, from `linux/input-event-codes.h`.
pub(super) const fn evdev_button(button: Button) -> u32 {
    match button {
        Button::Left => 0x110,
        Button::Right => 0x111,
        Button::Middle => 0x112,
    }
}

pub(super) const BACKSPACE: u32 = 0xff08;
pub(super) const TAB: u32 = 0xff09;
pub(super) const RETURN: u32 = 0xff0d;
pub(super) const ESCAPE: u32 = 0xff1b;
pub(super) const HOME: u32 = 0xff50;
pub(super) const LEFT: u32 = 0xff51;
pub(super) const UP: u32 = 0xff52;
pub(super) const RIGHT: u32 = 0xff53;
pub(super) const DOWN: u32 = 0xff54;
pub(super) const PAGE_UP: u32 = 0xff55;
pub(super) const PAGE_DOWN: u32 = 0xff56;
pub(super) const END: u32 = 0xff57;
pub(super) const INSERT: u32 = 0xff63;
pub(super) const MENU: u32 = 0xff67;
pub(super) const F1: u32 = 0xffbe;
pub(super) const SHIFT: u32 = 0xffe1;
pub(super) const CONTROL: u32 = 0xffe3;
pub(super) const CAPS_LOCK: u32 = 0xffe5;
pub(super) const ALT: u32 = 0xffe9;
pub(super) const META: u32 = 0xffeb;
pub(super) const DELETE: u32 = 0xffff;

/// The number of the function keys with a name.
pub(super) const FUNCTION_KEYS: u32 = 24;

/// Returns the symbol that types a character, or `None` for a control character without a key.
pub(super) fn character_symbol(character: char) -> Option<u32> {
    /// The symbols of the characters that have no older symbol of X11.
    const UNICODE: u32 = 0x0100_0000;
    match character {
        '\n' | '\r' => Some(RETURN),
        '\t' => Some(TAB),
        '\u{8}' => Some(BACKSPACE),
        '\u{1b}' => Some(ESCAPE),
        '\u{7f}' => Some(DELETE),
        _ if character.is_control() => None,
        '\u{20}'..='\u{ff}' => Some(character.into()),
        _ => Some(UNICODE | u32::from(character)),
    }
}

/// Returns the symbol of a key.
///
/// `name` is a character such as `+`, a name of a browser such as `PageUp`, or a name of X11
/// such as `Page_Up` or `eacute`. An ASCII letter gives the key of that letter, so `A` and `a`
/// are the same key.
pub(super) fn symbol(name: &str) -> Option<u32> {
    let mut characters = name.chars();
    if let (Some(character), None) = (characters.next(), characters.next()) {
        return character_symbol(character.to_ascii_lowercase());
    }
    if let Some(modifier) = Modifier::parse(name) {
        return Some(match modifier {
            Modifier::Control => CONTROL,
            Modifier::Alt => ALT,
            Modifier::Shift => SHIFT,
            Modifier::Meta => META,
        });
    }
    let small = name.to_ascii_lowercase();
    let function_key = small
        .strip_prefix('f')
        .and_then(|number| number.parse::<u32>().ok())
        .filter(|number| (1..=FUNCTION_KEYS).contains(number));
    if let Some(number) = function_key {
        return Some(F1 + number - 1);
    }
    Some(match small.as_str() {
        "enter" | "return" => RETURN,
        "esc" | "escape" => ESCAPE,
        "tab" => TAB,
        "backspace" => BACKSPACE,
        "delete" => DELETE,
        "insert" => INSERT,
        "space" => u32::from(' '),
        "up" | "arrowup" => UP,
        "down" | "arrowdown" => DOWN,
        "left" | "arrowleft" => LEFT,
        "right" | "arrowright" => RIGHT,
        "home" => HOME,
        "end" => END,
        "pageup" | "page_up" | "prior" => PAGE_UP,
        "pagedown" | "page_down" | "next" => PAGE_DOWN,
        "capslock" | "caps_lock" => CAPS_LOCK,
        "contextmenu" | "menu" => MENU,
        _ => return x11_symbol(name),
    })
}

#[cfg(target_os = "linux")]
fn x11_symbol(name: &str) -> Option<u32> {
    use std::ffi::{c_char, c_ulong, CString};

    super::xcb::system_library!(
        /// Only the names of the keys come from Xlib, and this function needs no connection.
        #[expect(non_snake_case, reason = "the name of the C function")]
        KeyNames, "libX11.so.6", {
            XStringToKeysym(*const c_char) -> c_ulong;
        }
    );

    let name = CString::new(name).ok()?;
    // SAFETY: The function only reads the C string.
    let symbol = unsafe { (KeyNames::get().ok()?.XStringToKeysym)(name.as_ptr()) };
    u32::try_from(symbol).ok().filter(|symbol| *symbol != 0)
}

#[cfg(not(target_os = "linux"))]
fn x11_symbol(_name: &str) -> Option<u32> {
    None
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::platform::action::BROWSER_KEY_NAMES;

    #[test]
    fn each_key_name_of_a_browser_has_a_symbol() {
        let mut symbols: Vec<_> = BROWSER_KEY_NAMES
            .iter()
            .chain(&["CapsLock", "ContextMenu"])
            .map(|name| symbol(name).unwrap_or_else(|| panic!("{name}")))
            .collect();
        let count = symbols.len();
        symbols.sort_unstable();
        symbols.dedup();
        assert_eq!(symbols.len(), count, "each key has its own symbol");
    }

    #[test]
    fn each_spelling_of_a_key_gives_the_same_symbol() {
        for names in [
            &["PageUp", "pageup", "Page_Up", "Prior"][..],
            &["PageDown", "Page_Down", "Next"],
            &["Control", "ctrl", "Control_L"],
            &["cmd", "Meta", "Super_L"],
            &["F5", "f5"],
            &[" ", "Space"],
            &["Enter", "return", "\n"],
            &["A", "a"],
        ] {
            for name in names {
                assert_eq!(symbol(name), symbol(names[0]), "{name}");
            }
            assert!(symbol(names[0]).is_some());
        }
        assert_eq!(symbol("F1"), Some(0xffbe));
        assert_eq!(symbol("F24"), Some(0xffd5));
    }

    #[test]
    fn a_character_gives_the_symbol_that_types_it() {
        assert_eq!(symbol("+"), Some(0x2b));
        assert_eq!(symbol("é"), Some(0xe9));
        assert_eq!(symbol("ф"), Some(0x0100_0444));
        assert_eq!(character_symbol('A'), Some(0x41));
        assert_eq!(character_symbol('😀'), Some(0x0101_f600));
        assert_eq!(character_symbol('\u{0}'), None);
        assert_eq!(character_symbol('\u{85}'), None);
    }

    #[test]
    fn an_unknown_name_gives_no_symbol() {
        for name in ["", "NoSuchKey", "F0", "F99", "a b"] {
            assert_eq!(symbol(name), None, "{name:?}");
        }
    }
}
