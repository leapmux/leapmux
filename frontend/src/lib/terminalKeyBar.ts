import { createSignal } from 'solid-js'

export const TERMINAL_HOST_SELECTOR = '[data-terminal-id]'
export const TERMINAL_KEY_BAR_SELECTOR = '[data-terminal-key-bar]'
export const TERMINAL_KEY_BAR_HIDE_SELECTOR = '[data-terminal-key-bar-hide]'

/**
 * Whether a terminal wrapper element is mounted, active on screen, and outside
 * any `inert` ancestor. Shared across `TerminalView`, `TerminalKeyBar`, and
 * `dismissSoftKeyboardOnTap` so focus resolution and touch taps never drift.
 */
export function isInteractiveTerminalWrapper(wrapper: HTMLElement | null | undefined): wrapper is HTMLElement {
  return Boolean(
    wrapper
    && wrapper.isConnected
    && wrapper.dataset.active !== 'false'
    && wrapper.closest('[inert]') === null,
  )
}

export type TerminalModifierKey = 'ctrl' | 'alt'

export interface TerminalModifiers {
  readonly ctrl: boolean
  readonly alt: boolean
}

export type TerminalActionKeyId
  = | 'esc'
    | 'tab'
    | 'ctrl-c'
    | 'arrow-left'
    | 'arrow-up'
    | 'arrow-down'
    | 'arrow-right'
    | 'pipe'
    | 'slash'
    | 'dash'
    | 'tilde'

export type TerminalKeySpec
  = | {
    readonly kind: 'modifier'
    readonly id: TerminalModifierKey
    readonly label: string
  }
  | {
    readonly kind: 'key'
    readonly id: TerminalActionKeyId
    readonly label: string
    readonly ariaLabel?: string
    readonly mono?: boolean
  }

export const TERMINAL_KEY_BAR_KEYS: readonly TerminalKeySpec[] = [
  { kind: 'key', id: 'esc', label: 'Esc' },
  { kind: 'key', id: 'tab', label: 'Tab' },
  { kind: 'key', id: 'ctrl-c', label: '^C', ariaLabel: 'Control C', mono: true },
  { kind: 'modifier', id: 'ctrl', label: 'Ctrl' },
  { kind: 'modifier', id: 'alt', label: 'Alt' },
  { kind: 'key', id: 'arrow-left', label: '←', ariaLabel: 'Arrow Left', mono: true },
  { kind: 'key', id: 'arrow-up', label: '↑', ariaLabel: 'Arrow Up', mono: true },
  { kind: 'key', id: 'arrow-down', label: '↓', ariaLabel: 'Arrow Down', mono: true },
  { kind: 'key', id: 'arrow-right', label: '→', ariaLabel: 'Arrow Right', mono: true },
  { kind: 'key', id: 'pipe', label: '|', ariaLabel: 'Pipe', mono: true },
  { kind: 'key', id: 'slash', label: '/', ariaLabel: 'Slash', mono: true },
  { kind: 'key', id: 'dash', label: '-', ariaLabel: 'Dash', mono: true },
  { kind: 'key', id: 'tilde', label: '~', ariaLabel: 'Tilde', mono: true },
]

const ESC = '\x1B'
const ERASE_CHAR = '\x7F'
const NO_MODIFIERS: TerminalModifiers = { ctrl: false, alt: false }
// SGR / SGR-pixels (`CSI < b ; x ; y M/m`), URXVT (`CSI b ; x ; y M`), and X10 (`CSI M b x y`),
// matched on the slice after the leading ESC byte.
const MOUSE_TRACKING_BODY_RE = /^\[(?:<\d+;\d+;\d+[Mm]|\d+;\d+;\d+M|M[\s\S]{3})$/

const ARROW_FINALS: Record<'arrow-left' | 'arrow-up' | 'arrow-down' | 'arrow-right', string> = {
  'arrow-left': 'D',
  'arrow-up': 'A',
  'arrow-down': 'B',
  'arrow-right': 'C',
}

const SYMBOL_CHARS: Record<'pipe' | 'slash' | 'dash' | 'tilde', string> = {
  pipe: '|',
  slash: '/',
  dash: '-',
  tilde: '~',
}

/**
 * Map a single ASCII character to its standard C0/DEL control byte when
 * combined with Ctrl, or null when no standard control mapping exists.
 */
export function ctrlByteForChar(char: string): string | null {
  if (char.length !== 1)
    return null
  const code = char.charCodeAt(0)
  if (code >= 0x61 && code <= 0x7A)
    return String.fromCharCode(code - 0x60)
  if (code >= 0x41 && code <= 0x5A)
    return String.fromCharCode(code - 0x40)
  switch (char) {
    case '@':
    case ' ':
      return '\x00'
    case '[':
      return '\x1B'
    case '\\':
      return '\x1C'
    case ']':
      return '\x1D'
    case '^':
    case '~':
      return '\x1E'
    case '_':
    case '/':
    case '-':
      return '\x1F'
    case '?':
      return ERASE_CHAR
    default:
      return null
  }
}

/**
 * Apply one-shot mobile key-bar modifiers to incoming user text.
 *
 * Single mappable ASCII characters transform into their Ctrl/Alt sequences.
 * Multi-character commits, non-ASCII text, and unmappable characters pass
 * through unchanged while still consuming the active one-shot modifiers.
 * Empty input and terminal mouse-tracking reports never consume modifiers.
 */
export function applyTerminalModifiers(
  data: string,
  modifiers: TerminalModifiers,
): { data: string, consumed: boolean } {
  if (!modifiers.ctrl && !modifiers.alt)
    return { data, consumed: false }
  if (data.length === 0 || (data.startsWith(ESC) && MOUSE_TRACKING_BODY_RE.test(data.slice(1))))
    return { data, consumed: false }

  if (data.length === 1) {
    const code = data.charCodeAt(0)
    if (code >= 0x20 && code <= 0x7E) {
      if (modifiers.ctrl) {
        const ctrlByte = ctrlByteForChar(data)
        if (ctrlByte === null)
          return { data, consumed: true }
        return {
          data: modifiers.alt
            ? `${ESC}${ctrlByte}`
            : ctrlByte,
          consumed: true,
        }
      }
      return { data: `${ESC}${data}`, consumed: true }
    }
    if ((data === '\r' || data === ERASE_CHAR) && modifiers.alt && !modifiers.ctrl)
      return { data: `${ESC}${data}`, consumed: true }
    return { data, consumed: true }
  }

  return { data, consumed: true }
}

/** Encode a key-bar action key with the current one-shot modifiers and terminal cursor mode. */
export function encodeTerminalKeyBarKey(
  keyId: TerminalActionKeyId,
  modifiers: TerminalModifiers,
  opts?: { applicationCursorKeysMode?: boolean },
): string {
  switch (keyId) {
    case 'ctrl-c':
      return '\x03'
    case 'esc':
      return modifiers.alt
        ? `${ESC}${ESC}`
        : ESC
    case 'tab':
      return modifiers.alt
        ? `${ESC}\t`
        : '\t'
    case 'arrow-left':
    case 'arrow-up':
    case 'arrow-down':
    case 'arrow-right': {
      const final = ARROW_FINALS[keyId]
      if (modifiers.ctrl && modifiers.alt)
        return `${ESC}[1;7${final}`
      if (modifiers.ctrl)
        return `${ESC}[1;5${final}`
      if (modifiers.alt)
        return `${ESC}[1;3${final}`
      return opts?.applicationCursorKeysMode
        ? `${ESC}O${final}`
        : `${ESC}[${final}`
    }
    case 'pipe':
    case 'slash':
    case 'dash':
    case 'tilde':
      return applyTerminalModifiers(SYMBOL_CHARS[keyId], modifiers).data
  }
}

export interface TerminalKeyBarModifierStore {
  modifiersFor: (terminalId: string | null) => TerminalModifiers
  toggle: (terminalId: string, modifier: TerminalModifierKey) => void
  consume: (terminalId: string, data: string) => string
  consumeKey: (
    terminalId: string,
    keyId: TerminalActionKeyId,
    opts?: { applicationCursorKeysMode?: boolean },
  ) => string
  clear: () => void
  clearForTerminal: (terminalId: string) => void
}

interface ModifierStoreState {
  readonly terminalId: string | null
  readonly ctrl: boolean
  readonly alt: boolean
}

const EMPTY_STATE: ModifierStoreState = {
  terminalId: null,
  ctrl: false,
  alt: false,
}

/**
 * Create a reactive store holding one-shot key-bar modifiers scoped to a
 * single terminal instance.
 */
export function createTerminalKeyBarModifierStore(): TerminalKeyBarModifierStore {
  const [state, setState] = createSignal<ModifierStoreState>(EMPTY_STATE)

  const clear = () => {
    setState(prev => (prev.terminalId === null && !prev.ctrl && !prev.alt
      ? prev
      : EMPTY_STATE))
  }

  const modifiersFor = (terminalId: string | null): TerminalModifiers => {
    const cur = state()
    if (terminalId === null || cur.terminalId !== terminalId)
      return NO_MODIFIERS
    return { ctrl: cur.ctrl, alt: cur.alt }
  }

  return {
    modifiersFor,
    toggle(terminalId, modifier) {
      setState((prev) => {
        const base = prev.terminalId === terminalId
          ? prev
          : EMPTY_STATE
        const ctrl = modifier === 'ctrl'
          ? !base.ctrl
          : base.ctrl
        const alt = modifier === 'alt'
          ? !base.alt
          : base.alt
        if (!ctrl && !alt)
          return EMPTY_STATE
        return { terminalId, ctrl, alt }
      })
    },
    consume(terminalId, data) {
      const cur = state()
      if (cur.terminalId !== terminalId || (!cur.ctrl && !cur.alt))
        return data
      const result = applyTerminalModifiers(data, { ctrl: cur.ctrl, alt: cur.alt })
      if (result.consumed)
        clear()
      return result.data
    },
    consumeKey(terminalId, keyId, opts) {
      const activeModifiers = modifiersFor(terminalId)
      const encoded = encodeTerminalKeyBarKey(keyId, activeModifiers, opts)
      if (state().terminalId === terminalId)
        clear()
      return encoded
    },
    clear,
    clearForTerminal(terminalId) {
      if (state().terminalId === terminalId)
        clear()
    },
  }
}

export const terminalKeyBarStore: TerminalKeyBarModifierStore = createTerminalKeyBarModifierStore()
