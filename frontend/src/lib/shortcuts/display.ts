import type { Platform } from './types'
import { getBindingsForCommand } from './keybindings'
import { getPlatform } from './platform'

const MAC_MODIFIER_SYMBOLS: Record<string, string> = {
  $mod: '\u2318', // ⌘ Cmd
  Meta: '\u2318',
  Control: '\u2303', // ⌃
  Ctrl: '\u2303',
  Shift: '\u21E7', // ⇧
  Alt: '\u2325', // ⌥ Option
  Option: '\u2325',
}

const STANDARD_MODIFIER_LABELS: Record<string, string> = {
  $mod: 'Ctrl',
  Meta: 'Meta',
  Control: 'Ctrl',
  Ctrl: 'Ctrl',
  Shift: 'Shift',
  Alt: 'Alt',
  Option: 'Alt',
}

const KEY_DISPLAY_NAMES: Record<string, string> = {
  'Escape': 'Esc',
  'Enter': '\u23CE',
  'Backspace': '\u232B',
  'Delete': 'Del',
  'ArrowUp': '\u2191',
  'ArrowDown': '\u2193',
  'ArrowLeft': '\u2190',
  'ArrowRight': '\u2192',
  'Tab': 'Tab',
  'PageUp': 'PageUp',
  'PageDown': 'PageDown',
  ' ': 'Space',
  'Comma': ',',
  'Period': '.',
  'Slash': '/',
  'Backslash': '\\',
  'BracketLeft': '[',
  'BracketRight': ']',
  'Minus': '-',
  'Equal': '=',
  'Semicolon': ';',
  'Quote': '\'',
  // The author-facing name for the key under Esc. It is spelled by intent
  // rather than by character, because the character on that keycap differs by
  // layout -- see PHYSICAL_KEY_ALIASES in `./keybindings`.
  'grave': '`',
  'NumpadAdd': 'Num+',
  'NumpadSubtract': 'Num-',
  'NumpadMultiply': 'Num*',
  'NumpadDivide': 'Num/',
  'NumpadDecimal': 'Num.',
  'BrowserBack': 'Browser Back',
  'BrowserForward': 'Browser Forward',
}

/** The `event.code` names that hold one letter or one digit. */
const LETTER_OR_DIGIT_CODE_RE = /^(Key|Digit|Numpad)([A-Z0-9])$/

function displayKeyName(key: string): string {
  const name = KEY_DISPLAY_NAMES[key]
  if (name !== undefined)
    return name
  const [, kind, character] = LETTER_OR_DIGIT_CODE_RE.exec(key) ?? []
  if (character === undefined)
    return key.toUpperCase()
  return kind === 'Numpad'
    ? `Num${character}`
    : character
}

/** Mac modifier display order: ⌃ ⌥ ⇧ ⌘ (Apple HIG standard). */
const MAC_MODIFIER_ORDER = ['\u2303', '\u2325', '\u21E7', '\u2318']

/**
 * Format a single chord (e.g. '$mod+Shift+n') for display.
 */
function formatChord(chord: string, platform: Platform): string {
  // A modifier alone, such as the two taps of Shift, has no key after it.
  const parts = chord.split('+')
  const modifiers: string[] = []
  let key = ''

  for (const part of parts) {
    const modLabel = platform === 'mac'
      ? MAC_MODIFIER_SYMBOLS[part]
      : STANDARD_MODIFIER_LABELS[part]
    if (modLabel) {
      modifiers.push(modLabel)
    }
    else {
      key = part
    }
  }

  // Format the key part
  const displayKey = key && displayKeyName(key)

  if (platform === 'mac') {
    // Sort modifiers to follow Apple HIG order: ⌃ ⌥ ⇧ ⌘
    modifiers.sort((a, b) => MAC_MODIFIER_ORDER.indexOf(a) - MAC_MODIFIER_ORDER.indexOf(b))
    // Mac convention: modifiers run together, then key (no separators)
    return `${modifiers.join('')}${displayKey}`
  }

  // Windows/Linux: Modifier+Modifier+Key with + separators
  return [...modifiers, displayKey].filter(Boolean).join('+')
}

/**
 * Format a keybinding string for display.
 * Supports chords (space-separated sequences like '$mod+k $mod+s').
 */
export function formatShortcut(key: string, platform: Platform = getPlatform()): string {
  const chords = key.split(' ')
  return chords.map(c => formatChord(c, platform)).join(' ')
}

/**
 * Formatted shortcut(s) for a command, joined by `separator` when multiple
 * bindings exist (e.g. "F12 / ⌃⌥I"). Returns undefined when the command has
 * no bindings.
 */
export function getShortcutHintsText(commandId: string, separator = ' / '): string | undefined {
  const hints = getBindingsForCommand(commandId).map(key => formatShortcut(key))
  return hints.length > 0
    ? hints.join(separator)
    : undefined
}

/**
 * Formatted primary (first) shortcut for a command, for compact menu items
 * when a command carries alias bindings. Returns undefined when unbound.
 */
export function getPrimaryShortcutHintText(commandId: string): string | undefined {
  const first = getBindingsForCommand(commandId)[0]
  return first !== undefined
    ? formatShortcut(first)
    : undefined
}

/** Append a keyboard shortcut hint to text, e.g. "New Agent (⌘N)". */
export function shortcutHint(text: string, commandId: string): string {
  const hints = getShortcutHintsText(commandId)
  return hints
    ? `${text} (${hints})`
    : text
}
