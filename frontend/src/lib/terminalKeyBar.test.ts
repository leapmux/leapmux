import { describe, expect, it } from 'vitest'
import {
  applyTerminalModifiers,
  createTerminalKeyBarModifierStore,
  ctrlByteForChar,
  encodeTerminalKeyBarKey,
  TERMINAL_KEY_BAR_KEYS,
} from './terminalKeyBar'

const NONE = { ctrl: false, alt: false } as const
const CTRL = { ctrl: true, alt: false } as const
const ALT = { ctrl: false, alt: true } as const
const CTRL_ALT = { ctrl: true, alt: true } as const

describe('TERMINAL_KEY_BAR_KEYS', () => {
  it('lists keys in the mobile bar order', () => {
    expect(TERMINAL_KEY_BAR_KEYS.map(spec => spec.id)).toEqual([
      'esc',
      'tab',
      'ctrl-c',
      'ctrl',
      'alt',
      'arrow-left',
      'arrow-up',
      'arrow-down',
      'arrow-right',
      'pipe',
      'slash',
      'dash',
      'tilde',
    ])
  })

  it('gives bare punctuation symbol keys explicit spoken ariaLabel names', () => {
    const byId = new Map(TERMINAL_KEY_BAR_KEYS.map(spec => [spec.id, spec]))
    for (const [id, expected] of [
      ['pipe', 'Pipe'],
      ['slash', 'Slash'],
      ['dash', 'Dash'],
      ['tilde', 'Tilde'],
    ] as const) {
      const spec = byId.get(id)
      expect(spec?.kind).toBe('key')
      if (spec?.kind === 'key')
        expect(spec.ariaLabel).toBe(expected)
    }
  })
})

describe('ctrlByteForChar', () => {
  it('maps lowercase and uppercase ASCII letters to C0 control bytes', () => {
    expect(ctrlByteForChar('a')).toBe('\x01')
    expect(ctrlByteForChar('A')).toBe('\x01')
    expect(ctrlByteForChar('c')).toBe('\x03')
    expect(ctrlByteForChar('C')).toBe('\x03')
    expect(ctrlByteForChar('z')).toBe('\x1A')
    expect(ctrlByteForChar('Z')).toBe('\x1A')
  })

  it('maps control-compatible punctuation and space', () => {
    expect(ctrlByteForChar('@')).toBe('\x00')
    expect(ctrlByteForChar(' ')).toBe('\x00')
    expect(ctrlByteForChar('[')).toBe('\x1B')
    expect(ctrlByteForChar('\\')).toBe('\x1C')
    expect(ctrlByteForChar(']')).toBe('\x1D')
    expect(ctrlByteForChar('^')).toBe('\x1E')
    expect(ctrlByteForChar('~')).toBe('\x1E')
    expect(ctrlByteForChar('_')).toBe('\x1F')
    expect(ctrlByteForChar('/')).toBe('\x1F')
    expect(ctrlByteForChar('-')).toBe('\x1F')
    expect(ctrlByteForChar('?')).toBe('\x7F')
  })

  it('returns null for empty, multi-character, and unmappable inputs', () => {
    expect(ctrlByteForChar('')).toBeNull()
    expect(ctrlByteForChar('1')).toBeNull()
    expect(ctrlByteForChar('!')).toBeNull()
    expect(ctrlByteForChar('|')).toBeNull()
    expect(ctrlByteForChar('ab')).toBeNull()
    expect(ctrlByteForChar('안')).toBeNull()
  })
})

describe('applyTerminalModifiers', () => {
  it('passes input through without consuming when no modifier is active', () => {
    expect(applyTerminalModifiers('c', NONE)).toEqual({ data: 'c', consumed: false })
  })

  it('never consumes active modifiers on empty input', () => {
    expect(applyTerminalModifiers('', CTRL)).toEqual({ data: '', consumed: false })
    expect(applyTerminalModifiers('', ALT)).toEqual({ data: '', consumed: false })
    expect(applyTerminalModifiers('', CTRL_ALT)).toEqual({ data: '', consumed: false })
  })

  it('transforms mappable ASCII with Ctrl and passes unmappable printable ASCII through while consuming', () => {
    expect(applyTerminalModifiers('c', CTRL)).toEqual({ data: '\x03', consumed: true })
    expect(applyTerminalModifiers('1', CTRL)).toEqual({ data: '1', consumed: true })
  })

  it('prefixes printable ASCII, CR, and DEL with ESC when Alt is active alone', () => {
    expect(applyTerminalModifiers('b', ALT)).toEqual({ data: '\x1Bb', consumed: true })
    expect(applyTerminalModifiers('\r', ALT)).toEqual({ data: '\x1B\r', consumed: true })
    expect(applyTerminalModifiers('\x7F', ALT)).toEqual({ data: '\x1B\x7F', consumed: true })
  })

  it('passes CR, DEL, and other single control characters through unchanged under Ctrl or Ctrl+Alt while consuming', () => {
    expect(applyTerminalModifiers('\r', CTRL)).toEqual({ data: '\r', consumed: true })
    expect(applyTerminalModifiers('\x7F', CTRL)).toEqual({ data: '\x7F', consumed: true })
    expect(applyTerminalModifiers('\t', CTRL)).toEqual({ data: '\t', consumed: true })
    expect(applyTerminalModifiers('\r', CTRL_ALT)).toEqual({ data: '\r', consumed: true })
    expect(applyTerminalModifiers('\x7F', CTRL_ALT)).toEqual({ data: '\x7F', consumed: true })
    expect(applyTerminalModifiers('\t', CTRL_ALT)).toEqual({ data: '\t', consumed: true })
    expect(applyTerminalModifiers('\t', ALT)).toEqual({ data: '\t', consumed: true })
  })

  it('applies ESC plus control byte for Ctrl+Alt on mappable ASCII and passes unmappable ASCII through', () => {
    expect(applyTerminalModifiers('a', CTRL_ALT)).toEqual({ data: '\x1B\x01', consumed: true })
    expect(applyTerminalModifiers('1', CTRL_ALT)).toEqual({ data: '1', consumed: true })
  })

  it('passes non-ASCII, multi-character commits, emoji, and bracketed paste through unchanged while consuming', () => {
    for (const payload of ['안', 'hello', '안녕', '🎉', '\x7Fa', '\x1B[200~abc\x1B[201~']) {
      expect(applyTerminalModifiers(payload, CTRL), payload).toEqual({ data: payload, consumed: true })
      expect(applyTerminalModifiers(payload, ALT), payload).toEqual({ data: payload, consumed: true })
      expect(applyTerminalModifiers(payload, CTRL_ALT), payload).toEqual({ data: payload, consumed: true })
    }
  })

  it('enforces the printable ASCII boundary (0x20..0x7E) for single code units', () => {
    // 0x20 (space) and 0x7E (~) are the inclusive printable ASCII boundaries.
    expect(applyTerminalModifiers(' ', CTRL)).toEqual({ data: '\x00', consumed: true })
    expect(applyTerminalModifiers(' ', ALT)).toEqual({ data: '\x1B ', consumed: true })
    expect(applyTerminalModifiers(' ', CTRL_ALT)).toEqual({ data: '\x1B\x00', consumed: true })
    expect(applyTerminalModifiers('~', CTRL)).toEqual({ data: '\x1E', consumed: true })
    expect(applyTerminalModifiers('~', ALT)).toEqual({ data: '\x1B~', consumed: true })
    expect(applyTerminalModifiers('~', CTRL_ALT)).toEqual({ data: '\x1B\x1E', consumed: true })

    // 0x1F (just below 0x20) and 0x80 (just above 0x7F) pass through unchanged while consuming.
    expect(applyTerminalModifiers('\x1F', ALT)).toEqual({ data: '\x1F', consumed: true })
    expect(applyTerminalModifiers('\x80', ALT)).toEqual({ data: '\x80', consumed: true })
  })

  it('passes mouse-tracking protocol reports through without consuming armed modifiers', () => {
    for (const report of ['\x1B[<64;10;12M', '\x1B[<0;5;8m', '\x1B[32;10;12M', '\x1B[M !!']) {
      expect(applyTerminalModifiers(report, CTRL), report).toEqual({ data: report, consumed: false })
      expect(applyTerminalModifiers(report, ALT), report).toEqual({ data: report, consumed: false })
      expect(applyTerminalModifiers(report, CTRL_ALT), report).toEqual({ data: report, consumed: false })
    }

    // Bare ESC and non-mouse escape sequences still consume armed modifiers.
    for (const nonMouse of ['\x1B', '\x1B[', '\x1B[<abc']) {
      expect(applyTerminalModifiers(nonMouse, CTRL), nonMouse).toEqual({ data: nonMouse, consumed: true })
    }
  })
})

describe('encodeTerminalKeyBarKey', () => {
  it('encodes Esc, Tab, and dedicated Ctrl+C', () => {
    expect(encodeTerminalKeyBarKey('esc', NONE)).toBe('\x1B')
    expect(encodeTerminalKeyBarKey('esc', CTRL)).toBe('\x1B')
    expect(encodeTerminalKeyBarKey('esc', ALT)).toBe('\x1B\x1B')
    expect(encodeTerminalKeyBarKey('esc', CTRL_ALT)).toBe('\x1B\x1B')

    expect(encodeTerminalKeyBarKey('tab', NONE)).toBe('\t')
    expect(encodeTerminalKeyBarKey('tab', CTRL)).toBe('\t')
    expect(encodeTerminalKeyBarKey('tab', ALT)).toBe('\x1B\t')
    expect(encodeTerminalKeyBarKey('tab', CTRL_ALT)).toBe('\x1B\t')

    expect(encodeTerminalKeyBarKey('ctrl-c', NONE)).toBe('\x03')
    expect(encodeTerminalKeyBarKey('ctrl-c', CTRL)).toBe('\x03')
    expect(encodeTerminalKeyBarKey('ctrl-c', ALT)).toBe('\x03')
    expect(encodeTerminalKeyBarKey('ctrl-c', CTRL_ALT)).toBe('\x03')
  })

  it('encodes arrow keys in normal, DECCKM, and modified forms', () => {
    expect(encodeTerminalKeyBarKey('arrow-left', NONE)).toBe('\x1B[D')
    expect(encodeTerminalKeyBarKey('arrow-up', NONE)).toBe('\x1B[A')
    expect(encodeTerminalKeyBarKey('arrow-down', NONE)).toBe('\x1B[B')
    expect(encodeTerminalKeyBarKey('arrow-right', NONE)).toBe('\x1B[C')

    expect(encodeTerminalKeyBarKey('arrow-left', NONE, { applicationCursorKeysMode: true })).toBe('\x1BOD')
    expect(encodeTerminalKeyBarKey('arrow-up', NONE, { applicationCursorKeysMode: true })).toBe('\x1BOA')
    expect(encodeTerminalKeyBarKey('arrow-down', NONE, { applicationCursorKeysMode: true })).toBe('\x1BOB')
    expect(encodeTerminalKeyBarKey('arrow-right', NONE, { applicationCursorKeysMode: true })).toBe('\x1BOC')

    expect(encodeTerminalKeyBarKey('arrow-up', ALT, { applicationCursorKeysMode: true })).toBe('\x1B[1;3A')
    expect(encodeTerminalKeyBarKey('arrow-up', CTRL, { applicationCursorKeysMode: true })).toBe('\x1B[1;5A')
    expect(encodeTerminalKeyBarKey('arrow-up', CTRL_ALT, { applicationCursorKeysMode: true })).toBe('\x1B[1;7A')
  })

  it('encodes shell symbol keys with and without modifiers', () => {
    expect(encodeTerminalKeyBarKey('pipe', NONE)).toBe('|')
    expect(encodeTerminalKeyBarKey('slash', NONE)).toBe('/')
    expect(encodeTerminalKeyBarKey('dash', NONE)).toBe('-')
    expect(encodeTerminalKeyBarKey('tilde', NONE)).toBe('~')

    expect(encodeTerminalKeyBarKey('pipe', CTRL)).toBe('|')
    expect(encodeTerminalKeyBarKey('slash', CTRL)).toBe('\x1F')
    expect(encodeTerminalKeyBarKey('dash', CTRL)).toBe('\x1F')
    expect(encodeTerminalKeyBarKey('tilde', CTRL)).toBe('\x1E')

    expect(encodeTerminalKeyBarKey('pipe', ALT)).toBe('\x1B|')
    expect(encodeTerminalKeyBarKey('slash', ALT)).toBe('\x1B/')
    expect(encodeTerminalKeyBarKey('dash', ALT)).toBe('\x1B-')
    expect(encodeTerminalKeyBarKey('tilde', ALT)).toBe('\x1B~')

    expect(encodeTerminalKeyBarKey('pipe', CTRL_ALT)).toBe('|')
    expect(encodeTerminalKeyBarKey('slash', CTRL_ALT)).toBe('\x1B\x1F')
    expect(encodeTerminalKeyBarKey('dash', CTRL_ALT)).toBe('\x1B\x1F')
    expect(encodeTerminalKeyBarKey('tilde', CTRL_ALT)).toBe('\x1B\x1E')
  })
})

describe('createTerminalKeyBarModifierStore', () => {
  it('returns inactive modifiers for null or non-owning terminals and toggles per terminal', () => {
    const store = createTerminalKeyBarModifierStore()
    expect(store.modifiersFor(null)).toEqual(NONE)
    expect(store.modifiersFor('term-1')).toEqual(NONE)

    store.toggle('term-1', 'ctrl')
    expect(store.modifiersFor('term-1')).toEqual(CTRL)
    expect(store.modifiersFor('term-2')).toEqual(NONE)

    store.toggle('term-1', 'alt')
    expect(store.modifiersFor('term-1')).toEqual(CTRL_ALT)

    store.toggle('term-1', 'ctrl')
    expect(store.modifiersFor('term-1')).toEqual(ALT)

    // Toggling on a second terminal clears the first terminal's modifiers.
    store.toggle('term-2', 'ctrl')
    expect(store.modifiersFor('term-1')).toEqual(NONE)
    expect(store.modifiersFor('term-2')).toEqual(CTRL)

    store.toggle('term-2', 'ctrl')
    expect(store.modifiersFor('term-2')).toEqual(NONE)
  })

  it('consumes modifiers once for the owning terminal and preserves them on empty or other-terminal input', () => {
    const store = createTerminalKeyBarModifierStore()
    store.toggle('term-1', 'ctrl')

    // Empty input and other terminals never consume the owning terminal's modifier.
    expect(store.consume('term-1', '')).toBe('')
    expect(store.modifiersFor('term-1')).toEqual(CTRL)
    expect(store.consume('term-2', 'c')).toBe('c')
    expect(store.modifiersFor('term-1')).toEqual(CTRL)

    // One-shot consumption transforms once and clears.
    expect(store.consume('term-1', 'c')).toBe('\x03')
    expect(store.modifiersFor('term-1')).toEqual(NONE)
    expect(store.consume('term-1', 'c')).toBe('c')
  })

  it('atomically encodes and clears owning terminal modifiers via consumeKey without touching other terminals', () => {
    const store = createTerminalKeyBarModifierStore()
    store.toggle('term-1', 'ctrl')

    // Consuming a key on another terminal encodes without modifiers and preserves term-1's state.
    expect(store.consumeKey('term-2', 'arrow-up', { applicationCursorKeysMode: true })).toBe('\x1BOA')
    expect(store.modifiersFor('term-1')).toEqual(CTRL)

    // Consuming on the owning terminal applies modifiers and clears them atomically.
    expect(store.consumeKey('term-1', 'arrow-up', { applicationCursorKeysMode: true })).toBe('\x1B[1;5A')
    expect(store.modifiersFor('term-1')).toEqual(NONE)
  })

  it('clears all modifiers via clear and scopes clearForTerminal to the owning terminal', () => {
    const store = createTerminalKeyBarModifierStore()

    store.toggle('term-1', 'ctrl')
    store.clearForTerminal('term-2')
    expect(store.modifiersFor('term-1')).toEqual(CTRL)

    store.clearForTerminal('term-1')
    expect(store.modifiersFor('term-1')).toEqual(NONE)

    store.toggle('term-1', 'alt')
    store.clear()
    expect(store.modifiersFor('term-1')).toEqual(NONE)
  })
})
