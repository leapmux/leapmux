import type { ITheme } from '@xterm/xterm'
import type { BrowserPreferences, TerminalRendererPreference } from './browserPreferences'
import type { TerminalImeHandle } from './terminalIme'
import type { TerminalResizer, TerminalSize } from './terminalResizer'
import type { UntrustedLinkConfirm, UntrustedLinkHandler } from './untrustedLinks'
import type {
  ResolvedThemeMode,
  TerminalThemeMode,
  TerminalThemeValue,
  ThemeMode,
  ThemeValue,
} from '~/styles/themes'
import { FitAddon } from '@xterm/addon-fit'
import { SerializeAddon } from '@xterm/addon-serialize'
import { WebglAddon } from '@xterm/addon-webgl'
import { Terminal } from '@xterm/xterm'
import { TERMINAL_SCROLLBACK_LINES } from '~/generated/contracts/terminal'
import { SETTING_TERMINAL_FONT_SIZE_DEFAULT } from '~/generated/contracts/user-settings'
import { mixOklab, paletteColorToHex } from '~/styles/colorMath'
import { DEFAULT_THEME_ID, MATCH_UI, resolveThemeSelection, resolveVariant, themeById } from '~/styles/themes'
import { scrollbarWidthPx } from '~/styles/tokens'
import { loadBrowserPrefs } from './browserPreferences'
import { copyTextToClipboard } from './clipboard'
import { FONT_LOAD_MAX_RETRIES, fontLoadRetryDelayMs, fontVariantAvailable, fontVariantSpecs, tryLoadFontVariant } from './fontFaces'
import { DEFAULT_MONO_FONT_FAMILY } from './fontStack'
import { createLogger } from './logger'
import { sleep } from './sleep'
import { matchWebglCellBackground } from './terminalCellBackground'
import { readTerminalLinkLabel } from './terminalLinkLabel'
import { correctReflow } from './terminalReflow'
import { createTerminalResizer } from './terminalResizer'
import { DEFAULT_TERMINAL_THEME_VALUE, DEFAULT_THEME_VALUE, parseTerminalThemeValue, parseThemeValue } from './themeStore'
import { activateUntrustedLink, STRICT_UNTRUSTED_LINK_POLICY } from './untrustedLinks'
import { reportRepeatedSelections } from './xtermInternals'

const log = createLogger('terminal')
// A token distinguishes successive loads even when the user returns to an earlier family.
const fontLoadTokens = new WeakMap<Terminal, object>()
// xterm's DOM and canvas measurement strategies both measure this glyph.
const MEASUREMENT_GLYPH = 'W'
const pendingFontMeasurements = new WeakSet<Terminal>()
const geometryListeners = new WeakMap<Terminal, () => void>()

/** Subscribe the container that currently owns the terminal's layout. */
export function onTerminalGeometryChange(terminal: Terminal, listener: () => void): () => void {
  geometryListeners.set(terminal, listener)
  return () => {
    if (geometryListeners.get(terminal) === listener)
      geometryListeners.delete(terminal)
  }
}

/** Remeasure after a late font load, when the owning container is visible. */
export function refreshTerminalFontMetrics(terminal: Terminal): void {
  if (!pendingFontMeasurements.delete(terminal))
    return
  terminal.refreshFontMetrics()
  // The grid can stay the same size even when the glyph spacing changes.
  terminal.refresh(0, terminal.rows - 1)
}

// TextEncoder construction is not free, so one stateless instance serves
// every call site in this module.
const utf8Encoder = new TextEncoder()

// Default PTY dimensions used by OpenTerminal / RestartTerminal callers
// when no measured size is available yet (new-terminal dialog before
// xterm mount, or a restart on a tab whose ResizeObserver hasn't
// reported dims). Kept in this module so the openTerminal call sites
// and the restart fallback share a single source of truth.
export const DEFAULT_TERMINAL_COLS = 80
export const DEFAULT_TERMINAL_ROWS = 25

// The bytes a terminal puts on the wire for Enter, Ctrl+D (EOT), and
// erase-one-character, matching what xterm itself sends for those keys. Kept
// beside the dimension constants for the same reason: every module that speaks
// the PTY's input dialect — the exited-tab Enter/Ctrl+D gate in
// useTerminalOperations, the IME replacement path in terminalIme — shares one
// source of truth instead of redefining the byte it needs.
export const ENTER_KEY_CR = 0x0D
export const CTRL_D_EOT = 0x04
export const ERASE_CHARACTER = '\x7F'

type ResolvedTerminalRenderer = 'webgl' | 'canvas'

export interface TerminalFontOptions {
  fontFamily?: string
  fontSize?: number
  cols?: number
  rows?: number
}

export interface TerminalInstance {
  terminal: Terminal
  fitAddon: FitAddon
  /**
   * Serializes the current xterm buffer (visible viewport + scrollback)
   * into an escape-sequence stream that, when written to a freshly reset
   * Terminal, reproduces the same visible state. Used to capture live
   * terminal content on workspace switch-away so the post-initial-snapshot
   * output the user has been watching can be restored on switch-back —
   * `tab.screen` only carries the initial bytes from `ListTerminals` and
   * is otherwise never refreshed with live data.
   */
  serializeAddon: SerializeAddon
  /**
   * Whether xterm parses replayed output now. `onTerminalInput` drops the
   * automatic replies of xterm to that output.
   */
  replaying: boolean
  /**
   * Whether this terminal is allowed to use the WebGL renderer at all
   * (renderer preference resolves to 'webgl'). When false the terminal stays
   * on the DOM renderer for its whole life and the pool never grants it a
   * context.
   */
  webglAllowed: boolean
  /**
   * Resolves after the initial font variant loads settle. The WebGL pool
   * waits for this promise. A failed variant can still use a fallback until a
   * retry succeeds. DOM-only terminals load only the regular face.
   */
  fontsReady: Promise<void>
  /**
   * The live WebGL addon while this terminal holds a pooled context, else
   * undefined (DOM renderer). Managed exclusively by attachWebgl/detachWebgl
   * driven by the WebGL terminal pool.
   */
  webglAddon?: WebglAddon
  /**
   * Install the prompt that a hyperlink in this terminal must pass.
   *
   * Called by the view on EVERY mount, not once at construction: the instance
   * is cached per terminal id and survives a remount of the view, while the
   * prompt belongs to the app shell around it. A shell that an error boundary
   * replaced leaves the old prompt unable to render anything, so the newest
   * mount is the only one that can supply a live one.
   */
  setConfirmLink: (handler: UntrustedLinkHandler) => void
  /**
   * Moves the terminal to a new size together with its shell. Live output passes
   * through it too. The instance owns it, because a size can still be on its way
   * when a view remounts.
   */
  resizer: TerminalResizer
  /** Send raw input data to the PTY backing this terminal. */
  sendInput?: (data: Uint8Array) => void
  /**
   * Whether this terminal's shell is currently EXITED. Updated reactively by
   * `TerminalContainer` so the instance-scoped custom key handler can suppress
   * held `Ctrl+D` autorepeat without capturing stale mount-time props across
   * cross-tile remounts.
   */
  exited?: boolean
  /**
   * The IME layer, attached once the terminal is open (it needs
   * `terminal.element`). Owns every composed keystroke; see `./terminalIme`
   * for why xterm's own composition handling cannot be left in charge. The
   * VIEW owns both ends of this field's lifecycle: `TerminalView` attaches it
   * after open() and releases it in `disposeTerminalInstance` — this module
   * never touches it, so `dispose()` below does not release it.
   */
  ime?: TerminalImeHandle
  /**
   * The highest byte offset whose write xterm has PARSED (its write callback
   * fired). Undefined while nothing has parsed, and from a snapshot's reset
   * until the snapshot's write completes. The dispose path pairs this with
   * the serialized screen so the stored screen and the tab's `lastOffset`
   * describe the same bytes; the live cursor in tab metadata may run ahead of
   * this, because a write is queued before it parses.
   */
  lastParsedOffset?: number
  dispose: () => void
}

/**
 * Serialize the current xterm buffer (active viewport + full scrollback)
 * into a UTF-8 byte stream of ANSI escape sequences. Writing the result
 * as a snapshot via `applyTerminalData` restores the same visible state — that's the
 * exact path used when a terminal's pane is re-created, so the bytes can be
 * stored straight into the tab's `screen` metadata and replayed from there.
 */
export function serializeXtermBuffer(instance: TerminalInstance): Uint8Array {
  const encoded = utf8Encoder.encode(instance.serializeAddon.serialize())
  // Node's TextEncoder (used by jsdom/vitest) returns a Buffer — a
  // Uint8Array subclass — whose prototype chain doesn't pass
  // `instanceof Uint8Array` across realms. Wrap as a plain view over the
  // same bytes so consumers see a predictable type without copying.
  return new Uint8Array(encoded.buffer, encoded.byteOffset, encoded.byteLength)
}

/** Get the stored terminal theme preference from browser storage. */
export function getTerminalThemePreference(prefs: BrowserPreferences = loadBrowserPrefs()): TerminalThemeValue {
  return parseTerminalThemeValue(prefs.terminalTheme) ?? DEFAULT_TERMINAL_THEME_VALUE
}

/** Get the stored terminal renderer preference from browser storage. */
export function getTerminalRendererPreference(prefs: BrowserPreferences = loadBrowserPrefs()): TerminalRendererPreference {
  const stored = prefs.terminalRenderer
  if (stored === 'auto' || stored === 'webgl' || stored === 'canvas')
    return stored
  return 'auto'
}

/** Resolve the renderer preference, defaulting Linux desktop Tauri away from WebGL. */
export function resolveTerminalRendererPreference(
  pref: TerminalRendererPreference,
): ResolvedTerminalRenderer {
  if (pref === 'canvas' || pref === 'webgl')
    return pref
  return isLinuxDesktopTauri()
    ? 'canvas'
    : 'webgl'
}

function isLinuxDesktopTauri(): boolean {
  if (typeof window === 'undefined' || typeof navigator === 'undefined')
    return false
  if (typeof window.__TAURI_INTERNALS__ === 'undefined')
    return false
  // Android UA also contains "Linux", so exclude mobile explicitly.
  return /\bLinux\b/i.test(navigator.userAgent) && !/android|mobile/i.test(navigator.userAgent)
}

/**
 * Resolve the terminal's MODE to 'dark' or 'light'.
 *
 * `match-ui` means the whole preference follows the app, so the answer is the
 * UI's own mode. `TerminalThemeValue` holds the two halves to one decision, so
 * this sentinel and the palette's arrive together and never on their own. A
 * pinned mode answers for itself, and `system` reads the OS -- the same thing
 * it means in the Theme row.
 *
 * `uiMode` and `prefersDark` are passed in explicitly so callers in a reactive
 * context can wire them to signals — reading them inside the function would
 * bypass Solid's dependency tracking and the terminal would stop following the
 * UI theme after the first resolution.
 */
export function resolveTerminalThemeMode(
  pref: TerminalThemeMode,
  uiMode: ThemeMode,
  prefersDark: boolean,
): ResolvedThemeMode {
  const mode = pref === MATCH_UI
    ? uiMode
    : pref
  if (mode === 'light' || mode === 'dark')
    return mode
  return prefersDark ? 'dark' : 'light'
}

/**
 * The xterm theme for a resolved (palette, mode) pair.
 *
 * MEMOIZED, and that is load-bearing rather than an optimisation. `TerminalView`
 * guards its palette-rebuild effect with `theme === lastTheme`, which worked
 * when this returned one of two module constants. Building a fresh object per
 * call would make that guard never fire, and every reactive tick would rewrite
 * `options.theme` on every xterm instance in every tile -- each write recomputes
 * the whole colour table.
 *
 * The sixteen ANSI colours come from the theme's own `terminal` set; the
 * background, foreground, cursor and selection come from that same theme's UI
 * palette, so the terminal chrome always agrees with the palette it claims to
 * be. A theme this build does not carry falls back to Default, the same way
 * `themeById` answers everywhere else.
 */
type CompleteTerminalTheme = ITheme & {
  background: string
  foreground: string
  cursor: string
  selectionBackground: string
  selectionForeground: string
  selectionInactiveBackground: string
}

const terminalThemeCache = new Map<string, CompleteTerminalTheme>()

/**
 * The background an xterm paints when the SURFACE BEHIND IT owns the colour:
 * `backgroundHex` at zero alpha.
 *
 * It keeps the RGB of the palette, because xterm reads the RGB and ignores the
 * alpha in three places: the reply to a program that asks for the background,
 * the report of a dark or a light scheme, and the text colour of an inverse
 * cell.
 *
 * Eight-digit hex, and it has to be: xterm parses `#rrggbbaa` and a
 * COMMA-separated `rgba()` directly, and falls through to a canvas probe for
 * anything else -- a probe that THROWS on a non-opaque colour and is swallowed,
 * leaving an opaque default with nothing logged. `transparent`,
 * `rgb(0 0 0 / 0)` and `color-mix(...)` all take that path.
 */
function transparentTerminalBackground(backgroundHex: string): string {
  return `${backgroundHex}00`
}

export function terminalThemeFor(
  name: string,
  mode: ResolvedThemeMode,
  variant?: string,
  transparentBackground = false,
): CompleteTerminalTheme {
  const theme = themeById(name)
  const resolved = resolveVariant(theme, variant, mode)
  // Keyed on the RESOLVED VARIANT id, which is already globally unique and
  // already carries the polarity. Two unknown names both fall back to Default
  // and share one entry rather than growing the cache, exactly as before.
  //
  // The transparency flag is part of the key because it changes the built
  // theme. Without it the first caller would decide the entry for everyone: a
  // quake terminal opening first would hand every tile terminal a transparent
  // background, and a tile terminal opening first would leave the quake panel
  // opaque. Both are silent, because the reference guard in TerminalView then
  // reports the stale object as unchanged.
  const cacheKey = transparentBackground
    ? `${resolved.id}:transparent`
    : resolved.id
  const cached = terminalThemeCache.get(cacheKey)
  if (cached)
    return cached
  // Normalized to hex on the way out of CSS. xterm parses a hex literal or a
  // COMMA-separated `rgb()`; Default states these four as space-separated CSS
  // Color 4, which xterm cannot read, so it fell through to a canvas probe and
  // -- wherever no 2D context is available -- `parseColor` swallowed the throw
  // and painted black on white instead of the theme, with nothing logged.
  //
  // Selection uses the theme's `--primary` (softened slightly on dark themes so
  // it stays distinct from the 100% `--primary` cursor) paired with
  // `--primary-foreground`, rather than the subtle `--accent` surface. `--accent`
  // sits at 1.2:1-1.8:1 against dark backgrounds, which makes terminal
  // selections hard to spot -- especially over translucent surfaces. Pairing
  // `--primary-foreground` also keeps selected ANSI-colored text legible across
  // every theme, and `selectionInactiveBackground` stays above the same text
  // contrast floor because xterm applies `selectionForeground` to unfocused
  // selections too.
  const backgroundHex = paletteColorToHex(resolved.palette['--background']!)
  const primaryHex = paletteColorToHex(resolved.palette['--primary']!)
  const built: CompleteTerminalTheme = {
    ...resolved.terminal,
    background: transparentBackground
      ? transparentTerminalBackground(backgroundHex)
      : backgroundHex,
    foreground: paletteColorToHex(resolved.palette['--foreground']!),
    cursor: primaryHex,
    selectionBackground: mode === 'dark'
      ? mixOklab(backgroundHex, primaryHex, 88)
      : primaryHex,
    selectionForeground: paletteColorToHex(resolved.palette['--primary-foreground']!),
    selectionInactiveBackground: mode === 'dark'
      ? mixOklab(backgroundHex, primaryHex, 72)
      : mixOklab(backgroundHex, primaryHex, 82),
    // xterm draws the left border of its overview ruler whenever the ruler is
    // on, and no option turns it off. The default colour is white.
    overviewRulerBorder: '#00000000',
  }
  terminalThemeCache.set(cacheKey, built)
  return built
}

/**
 * The Default theme's terminal, which every theme's terminal is now a sibling
 * of. Named exports because the tests read them, and because "the terminal
 * Default paints" is worth being able to name.
 *
 * The sixteen ANSI colours are Dimidium's; see ~/styles/themes/default.ts.
 *
 * DECLARED AFTER `terminalThemeFor`, not beside the other constants at the top:
 * these initialisers call it, and it closes over `terminalThemeCache`. A `const`
 * is in its temporal dead zone until its own declaration runs, so evaluating
 * these earlier threw `Cannot access 'terminalThemeCache' before initialization`
 * at import time -- which took down every module that transitively imports this
 * one, not just the terminal.
 */
export const darkTerminalTheme: ITheme = terminalThemeFor(DEFAULT_THEME_ID, 'dark')
export const lightTerminalTheme: ITheme = terminalThemeFor(DEFAULT_THEME_ID, 'light')

/**
 * Resolve the effective terminal theme from both preferences.
 *
 * `ui` is the UI preference (palette id + mode), which is what the terminal's
 * `match-ui` sentinel refers to. Both halves carry the sentinel or neither
 * does, so `ui` supplies the whole answer or none of it.
 */
export function resolveTerminalTheme(
  pref: TerminalThemeValue,
  ui: ThemeValue,
  prefersDark: boolean,
  transparentBackground = false,
): CompleteTerminalTheme {
  const mode = resolveTerminalThemeMode(pref.mode, ui.mode, prefersDark)
  // The variant follows whichever preference supplied the palette: a row on the
  // sentinel wears the app's variant, a detached row wears its own. Reading the
  // app's variant under a detached palette would name a variant of the wrong
  // theme, which `resolveVariant` would then discard for the theme's default.
  const { theme, chosen } = resolveThemeSelection(pref, ui)
  return terminalThemeFor(theme.id, mode, chosen?.[mode], transparentBackground)
}

/**
 * One terminal-data frame to apply, in the shape the caller knows it by:
 * a snapshot replaces the visible state, a delta extends it. The union
 * states the delta-range contract in the type — a delta's range is
 * [endOffset - data.length, endOffset) — where a boolean flag and two
 * adjacent same-typed offsets left it to a doc comment.
 *
 * `replayed` tells a catch-up delta from live output. A snapshot is always
 * replayed output.
 */
export type TerminalDataPayload
  = | { kind: 'snapshot', data: Uint8Array, endOffset: number, onParsed?: () => void }
    | { kind: 'delta', data: Uint8Array, endOffset: number, currentOffset: number, replayed: boolean, ptySize: TerminalSize, onParsed?: () => void }

/**
 * Apply a TerminalData event (or an initial snapshot from ListTerminals)
 * to an xterm instance. Returns the new resume cursor — callers store
 * this as the tab's `lastOffset` and echo it on the next resubscribe.
 *
 * - kind=snapshot: backend is replacing the terminal's visible state
 *   (client's after_offset was stale or outside the retained ring). The
 *   xterm buffer is reset before the payload is written so the new bytes
 *   don't append to stale content. The returned cursor is `endOffset`
 *   unconditionally — even if smaller than the caller's current offset,
 *   since the buffer now exactly reflects those `endOffset` bytes.
 * - kind=delta: payload is a delta whose range is
 *   [endOffset - data.length, endOffset). A delta may OVERLAP what this
 *   terminal already rendered: the worker registers a new watcher for live
 *   events first and takes its catch-up snapshot after, so any byte the
 *   live path already delivered also rides in the catch-up range. The
 *   offsets are authoritative on both ends, so the already-rendered prefix
 *   is trimmed here — rendering stays exactly-once no matter how the two
 *   deliveries interleave. A gap (delta starts BEYOND the current offset)
 *   means bytes were missed; nothing here can recover them, so the delta
 *   writes as-is and the next snapshot rebuilds the screen. The returned
 *   cursor is `max(currentOffset, endOffset)` so out-of-order duplicates
 *   can't rewind it.
 *
 * xterm answers the queries inside a snapshot or a replayed delta as it parses
 * them. `onTerminalInput` drops those replies.
 */
export function applyTerminalData(instance: TerminalInstance, payload: TerminalDataPayload): number {
  if (payload.kind === 'snapshot') {
    // xterm resets synchronously but parses writes asynchronously. Queue the
    // reset behind earlier writes, or they can append a second copy of the
    // saved screen. Queue the snapshot now so later deltas cannot pass it.
    writeReplay(instance, payload.data, () => {
      instance.terminal.reset()
      delete instance.lastParsedOffset
    }, () => {
      instance.lastParsedOffset = payload.endOffset
      payload.onParsed?.()
    })
    return payload.endOffset
  }
  const { data, endOffset, currentOffset, replayed, ptySize, onParsed } = payload
  const deltaStart = endOffset - data.byteLength
  const unrendered = currentOffset > deltaStart
    ? data.subarray(currentOffset - deltaStart)
    : data
  if (unrendered.byteLength === 0) {
    onParsed?.()
    return Math.max(currentOffset, endOffset)
  }
  const cursor = Math.max(currentOffset, endOffset)
  const parsed = () => {
    instance.lastParsedOffset = cursor
    onParsed?.()
  }
  if (replayed)
    writeReplay(instance, unrendered, undefined, parsed)
  else
    instance.resizer.write(unrendered, ptySize, parsed)
  return cursor
}

/**
 * Write replayed output, and mark the instance while xterm parses it.
 *
 * xterm runs its queue in order and calls back after each write, so the empty
 * write marks the start behind every earlier write. A live write that waits in
 * the queue keeps its replies.
 */
function writeReplay(
  instance: TerminalInstance,
  data: Uint8Array,
  onStart: (() => void) | undefined,
  onParsed: () => void,
): void {
  instance.terminal.write(new Uint8Array(), () => {
    instance.replaying = true
    onStart?.()
  })
  instance.terminal.write(data, () => {
    instance.replaying = false
    onParsed()
  })
}

/**
 * Subscribe to the data that xterm sends to the PTY: what the user produces,
 * and the automatic replies to the queries in live output.
 *
 * It drops an automatic reply to replayed output. The program that sent the
 * query can have given up or exited while the terminal was hidden, and the
 * shell then reads the reply as typed text. Nothing tells whether a program
 * still waits. One that does falls back when its wait ends, as it does in a
 * terminal that never answers.
 *
 * Input of the user always passes, because xterm can yield to the event loop
 * in the middle of a replay.
 */
export function onTerminalInput(
  instance: TerminalInstance,
  listener: (data: string, meta: { fromUser: boolean }) => void,
): void {
  // xterm fires `onUserInput` and then `onData` in one synchronous call.
  // Touch-scrolling an alternate-screen TUI, mouse-wheel scrolling, and mouse
  // tracking reports also pass `wasUserInput = true`, so mark emissions raised
  // synchronously inside pointer/scroll events as non-keyboard input while
  // keeping them eligible to pass through during replay.
  let fromUser = false
  let pointerDriven = false
  let clearScheduled = false
  const markPointerDriven = () => {
    pointerDriven = true
    if (!clearScheduled) {
      clearScheduled = true
      queueMicrotask(() => {
        clearScheduled = false
        pointerDriven = false
      })
    }
  }
  const clearPointerDriven = () => {
    pointerDriven = false
  }
  const element = instance.terminal.element
  if (element && typeof element.addEventListener === 'function') {
    for (const type of ['touchmove', 'wheel', 'mousedown', 'mousemove', 'mouseup'])
      element.addEventListener(type, markPointerDriven, { capture: true, passive: true })
    for (const type of ['keydown', 'beforeinput', 'input', 'compositionend'])
      element.addEventListener(type, clearPointerDriven, { capture: true, passive: true })
  }
  instance.terminal.onUserInput(() => {
    fromUser = true
  })
  instance.terminal.onData((data) => {
    const automatic = !fromUser
    fromUser = false
    if (automatic && instance.replaying)
      return
    listener(data, { fromUser: !automatic && !pointerDriven })
  })
}

/**
 * Returns true when any line in the active buffer contains at least one
 * non-whitespace character (after trimming trailing spaces, which xterm
 * pads unused cells with). Used to decide when to drop the "Starting
 * terminal…" overlay — the moment the shell has actually painted its
 * prompt, not just the moment the PTY spawned.
 */
export function bufferHasVisibleContent(terminal: Terminal): boolean {
  const buffer = terminal.buffer.active
  for (let i = 0; i < buffer.length; i++) {
    const line = buffer.getLine(i)
    if (!line)
      continue
    if (line.translateToString(true).trim().length > 0)
      return true
  }
  return false
}

/**
 * Ask nobody and open nothing.
 *
 * What a terminal starts with, until a mounted view installs the shell's real
 * prompt. It fails CLOSED, because a link whose risk the app cannot disclose
 * must not open on its own.
 */
const refuseLinkWithoutPrompt: UntrustedLinkConfirm = async () => {
  log.warn('refused a terminal link: no confirm prompt is wired to this terminal')
  return false
}

export function createTerminalInstance(
  opts?: TerminalFontOptions & { theme?: ITheme },
): TerminalInstance {
  const prefs = loadBrowserPrefs()
  const theme = opts?.theme ?? resolveTerminalTheme(
    getTerminalThemePreference(prefs),
    parseThemeValue(prefs.theme) ?? DEFAULT_THEME_VALUE,
    typeof window !== 'undefined'
    && typeof window.matchMedia === 'function'
    && window.matchMedia('(prefers-color-scheme: dark)').matches,
    true,
  )
  const fontFamily = opts?.fontFamily || DEFAULT_MONO_FONT_FAMILY
  const fontSize = opts?.fontSize || SETTING_TERMINAL_FONT_SIZE_DEFAULT

  let linkHandler: UntrustedLinkHandler = {
    confirm: refuseLinkWithoutPrompt,
    policy: () => STRICT_UNTRUSTED_LINK_POLICY,
  }
  const terminal = new Terminal({
    cursorBlink: true,
    // The CLI's rendered `terminal read` keeps the same scrollback, so it
    // prints the lines that this terminal can scroll back to.
    scrollback: TERMINAL_SCROLLBACK_LINES,
    // Let terminal applications negotiate the CSI-u keyboard protocol. xterm
    // keeps legacy input until an application opts in, then reports modifiers,
    // event types, alternate keys, and associated text as requested.
    vtExtensions: { kittyKeyboard: true },
    // Read by `FitAddon` as the gutter to keep clear, and by the viewport as
    // the slider's own width; see `scrollbarWidthPx` in `~/styles/tokens`,
    // which is also what sizes every other scrollbar in the app. The theme
    // hides the one border that the ruler always draws, so it shows nothing.
    //
    // Setting `width` is also what turns the overview ruler ON. That costs an
    // empty canvas per terminal and nothing else: this app registers no
    // decorations, so the ruler has nothing to paint, and xterm gives the
    // element `pointer-events: none` -- it cannot swallow a drag meant for the
    // slider underneath it. It does make a 2D canvas context load-bearing,
    // though: the ruler's constructor THROWS on a null one, so a terminal
    // cannot be built without it -- which is why the canvas stub in
    // `vitest.setup.ts` answers `2d`.
    scrollbar: { width: scrollbarWidthPx },
    fontSize,
    fontFamily,
    theme,
    // Always enabled on every terminal: xterm reads `allowTransparency` once at
    // `open()` and ignores later writes, and every terminal's container paints
    // the background at the user's configured opacity (opaque-backed in a tiled
    // pane, see-through in a floating window or the Quake panel). Enabling it
    // uniformly also lets a terminal tab move between a tiled pane and a
    // floating window without recreating the xterm instance or losing
    // transparency.
    allowTransparency: true,
    // Without this, xterm cuts the line of the cursor when the terminal gets
    // narrower, and a shell that redraws late, such as fish, leaves it cut. The
    // resizer lets each shell count its rows at the right size.
    reflowCursorLine: true,
    ...(opts?.cols
      ? { cols: opts.cols }
      : {}),
    ...(opts?.rows
      ? { rows: opts.rows }
      : {}),
    // Supplying this is what keeps xterm's own `defaultActivate` unreachable,
    // and that handler is broken under the desktop shell in two ways at once.
    // It calls `window.confirm`, which Tauri replaces with an ASYNCHRONOUS
    // shim: the shim returns a promise, every promise is truthy, so the answer
    // is read as yes before the user sees the question -- and the promise then
    // rejects, because the shell grants no `dialog:allow-confirm` permission.
    // It then calls `window.open`, which returns null in a webview that has no
    // new-window handler, so the link never opened even when the user said yes.
    //
    // `allowNonHttpProtocols` stays UNSET on purpose. It leaves xterm's own
    // scheme allowlist in force, so a `file:` or `javascript:` URI never
    // becomes a clickable link at all. `classifyUntrustedLink` refuses the same
    // set a second time, for a link that reaches here from anywhere else.
    linkHandler: {
      // Reads `confirmLink` at CLICK time, never at construction. The
      // instance outlives the view that mounted it -- `TerminalView` caches
      // one per terminal id across remounts -- so a prompt captured here once
      // would still point at the shell that has since been torn down and
      // replaced, and the click would then wait on a dialog nobody renders.
      activate: (_event, uri, range) => {
        void activateUntrustedLink(uri, readTerminalLinkLabel(terminal, range), linkHandler.confirm, linkHandler.policy())
      },
    },
  })

  correctReflow(terminal)
  reportRepeatedSelections(terminal)

  const fitAddon = new FitAddon()
  terminal.loadAddon(fitAddon)

  // The serialize addon mirrors writes into an internal buffer so we can
  // ask xterm for an escape-sequence dump that reproduces the visible
  // state. Loaded unconditionally — there is no renderer-specific path
  // to gate on, and the per-write overhead is negligible compared to
  // the WebGL atlas work.
  const serializeAddon = new SerializeAddon()
  terminal.loadAddon(serializeAddon)

  // Renderer selection is deferred: terminals start on xterm's DOM renderer
  // and the WebGL terminal pool lazily attaches a bounded number of WebGL
  // contexts to the on-screen terminals that most need one (see
  // webglTerminalPool). `webglAllowed` records whether this terminal may ever
  // receive a context; the DOM renderer is the fallback for everyone else.
  const preference = getTerminalRendererPreference(prefs)
  const webglAllowed = resolveTerminalRendererPreference(preference) === 'webgl'

  // Both renderers use the regular face to measure cells. Only WebGL
  // rasterizes every variant into an atlas that must wait for those loads.
  const fontsReady = loadTerminalFonts(terminal, fontFamily, fontSize, { webgl: webglAllowed })

  // Auto-copy the selection so users don't have to press Cmd/Ctrl+C
  // (mirrors iTerm2's "Copy on Select" behavior). Empty selections
  // (e.g. a click that clears highlight) are skipped so we don't
  // clobber whatever the user has on the clipboard.
  terminal.onSelectionChange(() => {
    const selection = terminal.getSelection()
    if (selection.length === 0)
      return
    // Silent on failure, unlike every other copy in the app. xterm fires this at
    // the end of a drag, and not for each step of it. The user pressed no Copy
    // button here, and the buttons that they do press still report what went wrong.
    void copyTextToClipboard(selection, { announceFailure: false })
  })

  const instance: TerminalInstance = {
    terminal,
    fitAddon,
    serializeAddon,
    replaying: false,
    resizer: createTerminalResizer(terminal),
    webglAllowed,
    fontsReady,
    setConfirmLink(handler) {
      linkHandler = handler
    },
    dispose() {
      fontLoadTokens.delete(terminal)
      pendingFontMeasurements.delete(terminal)
      geometryListeners.delete(terminal)
      instance.resizer.dispose()
      terminal.dispose()
    },
  }
  return instance
}

/**
 * Custom key event gate passed to `terminal.attachCustomKeyEventHandler`.
 *
 * Returns `false` when xterm must ignore the event (so the IME layer, browser
 * clipboard/OS shortcuts, LeapMux shortcuts, or the exited-tab Ctrl+D
 * autorepeat guard take precedence), and `true` to let xterm encode it.
 */
export function shouldTerminalHandleKeyEvent(
  e: KeyboardEvent,
  inst: Pick<TerminalInstance, 'terminal' | 'ime' | 'exited'>,
  mac: boolean,
): boolean {
  // Composed keystrokes belong to the IME layer; see ./terminalIme.
  if (inst.ime?.shouldBypassKeyEvent(e))
    return false

  if (mac) {
    // Under Kitty keyboard mode, xterm encodes `metaKey` chords as `SUPER`
    // CSI-u sequences and cancels the DOM event with `preventDefault()`,
    // blocking native macOS Copy/Paste/Cut (`Cmd+C`, `Cmd+V`, `Cmd+X`),
    // `Cmd+A`, and browser/OS shortcuts. Returning `false` restores native
    // handling and also keeps `Cmd+Arrow` out of xterm so LeapMux's shortcut
    // system sends line-start/line-end.
    if (e.metaKey || e.key === 'Meta') {
      if (
        e.type === 'keydown'
        && e.metaKey
        && !e.ctrlKey
        && !e.altKey
        && !e.shiftKey
        && e.key.toLowerCase() === 'a'
      ) {
        inst.terminal.selectAll()
        e.preventDefault()
      }
      return false
    }
    // Suppress ALT+Arrow on macOS so LeapMux's shortcut system sends
    // word-left / word-right escape sequences.
    if ((e.key === 'ArrowLeft' || e.key === 'ArrowRight') && e.altKey)
      return false
  }
  else {
    // On Linux and Windows, keep standard terminal clipboard shortcuts working
    // when Kitty keyboard mode is active (otherwise xterm cancels them and
    // emits CSI-u / CSI-~ sequences).
    if (e.ctrlKey && e.shiftKey && !e.altKey && !e.metaKey) {
      const key = e.key.toLowerCase()
      if (key === 'v' || key === 'f')
        return false
      if (key === 'c' && inst.terminal.hasSelection()) {
        if (e.type === 'keydown') {
          void copyTextToClipboard(inst.terminal.getSelection(), { announceFailure: false })
          e.preventDefault()
        }
        return false
      }
    }
    if (e.key === 'Insert' && !e.altKey && !e.metaKey && (e.shiftKey !== e.ctrlKey))
      return false
  }

  // Prevent a held `Ctrl+D` that just exited a fast shell from closing the tab
  // on OS key autorepeat: require a fresh `Ctrl+D` press once the terminal is
  // EXITED. Call `preventDefault()` so Windows/Linux browsers do not trigger
  // Bookmark Page on the suppressed repeat.
  if (
    inst.exited
    && e.type === 'keydown'
    && e.repeat
    && e.ctrlKey
    && !e.altKey
    && !e.metaKey
    && !e.shiftKey
    // oxlint-disable-next-line typescript/no-deprecated -- only `keyCode` gives the letter of the key on a layout that writes another script
    && (e.key.toLowerCase() === 'd' || e.keyCode === 68)
  ) {
    e.preventDefault()
    return false
  }

  return true
}

/**
 * Attach the WebGL renderer to a terminal, wiring context-loss handling.
 *
 * Called only by the WebGL terminal pool, which has already awaited the
 * instance's `fontsReady` and verified the terminal is on-screen and within
 * the context budget. The pool-supplied `onContextLoss` lets the pool free the
 * slot and re-attach elsewhere when the browser force-drops the GPU context.
 *
 * Returns whether the renderer attached. A false return (WebGL unavailable,
 * e.g. jsdom or a lost driver) leaves the terminal on the DOM renderer, which
 * is fully correct.
 */
export function attachWebgl(instance: TerminalInstance, onContextLoss: () => void): boolean {
  if (!instance.webglAllowed)
    return false
  if (instance.webglAddon)
    return true
  try {
    const addon = new WebglAddon()
    instance.terminal.loadAddon(addon)
    matchWebglCellBackground(addon)
    addon.onContextLoss(() => {
      if (instance.webglAddon !== addon)
        return
      log.warn('terminal_renderer_webgl_context_lost')
      detachWebgl(instance)
      onContextLoss()
    })
    instance.webglAddon = addon
  }
  catch (error) {
    log.warn('terminal_renderer', { renderer: 'canvas', reason: 'webgl_unavailable', error })
    return false
  }
  geometryListeners.get(instance.terminal)?.()
  return true
}

/**
 * Detach the WebGL renderer, reverting the terminal to the DOM renderer.
 * Idempotent: a no-op when no WebGL addon is attached.
 */
export function detachWebgl(instance: TerminalInstance): void {
  const addon = instance.webglAddon
  if (!addon)
    return
  delete instance.webglAddon
  try {
    addon.dispose()
  }
  catch {
    // Terminal (and its addons) may already have been disposed.
  }
  geometryListeners.get(instance.terminal)?.()
}

/**
 * Start the face loads that this renderer needs. The first attempts settle
 * before the WebGL pool attaches. Failures retry in the background.
 */
export function loadTerminalFonts(
  terminal: Terminal,
  fontFamily: string,
  fontSize: number,
  options: { webgl: boolean, familyChanged?: boolean } = { webgl: true },
): Promise<void> {
  const token = {}
  fontLoadTokens.set(terminal, token)
  pendingFontMeasurements.delete(terminal)
  if (typeof document === 'undefined' || !document.fonts?.load)
    return Promise.resolve()
  const isCurrent = () => fontLoadTokens.get(terminal) === token
  const [regular, ...variants] = fontVariantSpecs(fontFamily, `${fontSize}px`)
  const needsMeasurement = !fontVariantAvailable(regular, MEASUREMENT_GLYPH)
  const load = async (spec: string) => {
    const loaded = await (spec === regular
      ? tryLoadFontVariant(spec, MEASUREMENT_GLYPH)
      : tryLoadFontVariant(spec))
    if (loaded && spec === regular && needsMeasurement && isCurrent()) {
      pendingFontMeasurements.add(terminal)
      geometryListeners.get(terminal)?.()
    }
    return loaded
  }
  const specs = options.webgl
    ? [regular, ...variants]
    : needsMeasurement
      ? [regular]
      : []
  if (specs.length === 0)
    return Promise.resolve()

  return Promise.all(specs.map(load)).then((settled) => {
    if (!isCurrent())
      return
    if (options.webgl && options.familyChanged)
      scheduleAtlasClear(terminal, isCurrent)
    const failed = specs.filter((_, i) => !settled[i])
    if (failed.length > 0) {
      void retryFontVariants(failed, isCurrent, load, () => {
        if (options.webgl)
          scheduleAtlasClear(terminal, isCurrent)
      })
    }
  })
}

async function retryFontVariants(
  specs: string[],
  isCurrent: () => boolean,
  load: (spec: string) => Promise<boolean>,
  onProgress: () => void,
): Promise<void> {
  let pending = specs
  for (let attempt = 0; attempt < FONT_LOAD_MAX_RETRIES && pending.length > 0; attempt++) {
    await sleep(fontLoadRetryDelayMs(attempt))
    if (!isCurrent() || typeof document === 'undefined' || !document.fonts?.load)
      return
    const settled = await Promise.all(pending.map(load))
    if (settled.some(Boolean) && isCurrent())
      onProgress()
    pending = pending.filter((_, i) => !settled[i])
  }
}

/**
 * Update the options on a live terminal. A family change starts new face
 * loads. A size-only change reuses the faces and xterm measures it directly.
 */
export function refreshTerminalFont(
  instance: TerminalInstance,
  fontFamily: string,
  fontSize: number,
): boolean {
  const options = instance.terminal.options
  const familyChanged = options.fontFamily !== fontFamily
  if (!familyChanged && options.fontSize === fontSize)
    return false
  options.fontFamily = fontFamily
  options.fontSize = fontSize
  if (familyChanged) {
    instance.fontsReady = loadTerminalFonts(instance.terminal, fontFamily, fontSize, {
      webgl: instance.webglAllowed,
      familyChanged: true,
    })
  }
  return true
}

/**
 * Clear the glyph atlas now and once more on the next animation frame. The
 * second pass covers the window where the renderer's first paint rasterized
 * fallback glyphs between a font load completing and this callback running.
 * Shared by the font-swap path and the cold-start retry so both drop stale
 * fallback glyphs identically.
 */
function scheduleAtlasClear(terminal: Terminal, isCurrent: () => boolean): void {
  if (!isCurrent())
    return
  clearAtlas(terminal)
  if (typeof requestAnimationFrame !== 'undefined') {
    requestAnimationFrame(() => {
      if (isCurrent())
        clearAtlas(terminal)
    })
  }
}

function clearAtlas(terminal: Terminal): void {
  try {
    terminal.clearTextureAtlas()
  }
  catch {
    // Terminal was disposed before fonts settled; nothing to do.
  }
}
