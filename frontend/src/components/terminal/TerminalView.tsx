import type { ITheme, Terminal } from '@xterm/xterm'
import type { Component } from 'solid-js'
import type { TerminalBufferMatch } from './terminalSearch'
import type { TerminalSelectionSource } from './TerminalSelectionToolbar'
import type { TerminalInstance } from '~/lib/terminal'
import type { SentSize } from '~/lib/terminalResizer'
import type { StartupCloseAction, TerminalTab } from '~/stores/tab.types'
import { createEffect, createMemo, createSignal, For, Match, on, onCleanup, onMount, Show, Switch, untrack } from 'solid-js'
import { PaneFindBar } from '~/components/common/PaneFindBar'
import { StartupCloseButton, StartupErrorBody, StartupSpinner } from '~/components/common/StartupPanel'
import { useUntrustedLinkConfirm } from '~/components/common/untrustedLinkConfirm'
import { usePreferences } from '~/context/PreferencesContext'
import { SEARCH_DEBOUNCE_MS } from '~/generated/contracts/search'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { scheduleDeferredFrame } from '~/lib/animationFrame'
import { createKeyedRows } from '~/lib/keyedRows'
import { createLogger } from '~/lib/logger'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { isMac } from '~/lib/shortcuts/platform'
import { claimSoftKeyboardTransfer, hasPendingSoftKeyboardTransfer } from '~/lib/softKeyboard'
import { applyTerminalData, bufferHasVisibleContent, createTerminalInstance, onTerminalGeometryChange, onTerminalInput, refreshTerminalFont, refreshTerminalFontMetrics, resolveTerminalTheme, resolveTerminalThemeMode, serializeXtermBuffer, shouldTerminalHandleKeyEvent } from '~/lib/terminal'
import { matchDomCellBackground } from '~/lib/terminalCellBackground'
import { attachTerminalIme } from '~/lib/terminalIme'
import { isInteractiveTerminalWrapper, TERMINAL_HOST_SELECTOR, terminalKeyBarStore } from '~/lib/terminalKeyBar'
import { themeStore } from '~/lib/themeStore'
import { webglPool } from '~/lib/webglTerminalPool'
import { contentYieldsFocus } from '~/stores/focusRequest.store'
import { tabDisplayLabel, terminalDisplayStatus } from '~/stores/tab.helpers'
import { TERMINAL_DISCONNECTED } from '~/stores/tab.types'
import { RestartTerminalButton } from './RestartTerminalButton'
import { highlightTerminalMatch, searchTerminalBuffer } from './terminalSearch'
import { TerminalSelectionToolbar } from './TerminalSelectionToolbar'
import { forgetTerminalInput, installTerminalTestHooks, recordTerminalInput } from './terminalTestHooks'
import * as styles from './TerminalView.css'
import '@xterm/xterm/css/xterm.css'

interface TerminalViewProps {
  terminals: TerminalTab[]
  /** Whether this client's watch stream reaches a worker. See `WorkerOnlineStore.isOnline`. */
  isWorkerStreamOnline: (workerId: string) => boolean
  activeTerminalId: string | null
  visible: boolean
  /** Whether the enclosing tile is the layout-focused tile. See TerminalContainer.tileFocused. */
  tileFocused: boolean
  /**
   * Whether a tab rename is open ANYWHERE in the shell. Absent means "no", for
   * a caller that has no tab bar around it.
   *
   * Focusing an xterm while the inline rename input is open blurs that input,
   * and its blur handler COMMITS and unmounts it -- so the rename ends on its
   * own and the user's next keystrokes land in the terminal. `useTabOperations`
   * gates its own two automatic focus paths on the same accessor; this is the
   * third, and it was the one left open.
   */
  tabEditing?: () => boolean
  /**
   * Resume cursor for a terminal, read at mount to seed its snapshot apply.
   *
   * A lookup rather than a field on `TerminalTab`, because it is written at
   * PTY-read frequency and `tabView`'s join subscribes to every metadata field
   * it reads -- carrying it on the tab made a busy terminal re-run the
   * account-wide join per output chunk. See `TerminalMeta.lastOffset`.
   */
  getLastOffset?: (id: string) => number | undefined
  onInput: (id: string, data: Uint8Array, meta?: { fromUser?: boolean }) => void
  /** Send a size to the PTY. The promise settles when the Worker confirms it; see `~/lib/terminalResizer`. */
  onResize: (id: string, cols: number, rows: number) => Promise<void>
  /** Called once the terminal has painted any non-whitespace content. */
  onContentReady: (id: string) => void
  /** Restarts a terminal from its startup-error panel. Absent when nobody can restart it here. */
  onRestart?: ((id: string, shell?: string) => Promise<void>) | undefined
  /** Closes a terminal from its startup-error panel. Undefined when the tab cannot be closed. */
  startupCloseAction?: (id: string) => StartupCloseAction | undefined
  /**
   * Whether this client currently holds user presence for terminal PTY sizing.
   * Defaults to true when omitted (standalone/unit-test callers).
   */
  presenceActive?: boolean
  /**
   * Monotonic epoch bumped whenever this client yields presence or disconnects
   * after being live. Defaults to 0 when omitted.
   */
  presenceEpoch?: number
  /** Whether nobody can comment or ask here, because the workspace is archived. */
  workspaceArchived?: boolean | undefined
}

const instances = new Map<string, TerminalInstance>()
const log = createLogger('terminalView')
// TextEncoder construction is not free, and every keystroke passes through
// one (the shared input gate below and the programmatic write path). The
// encoder is stateless, so one instance serves every call site in this module.
const utf8Encoder = new TextEncoder()
// Tracks which terminals have already had their initial screen snapshot
// applied. This must outlive TerminalContainer mount/unmount because the
// container re-mounts whenever its surrounding tile is restructured —
// e.g. converting a tile into a grid, swapping cells, or any other
// structural edit that changes a node's identity in the layout tree. A
// local-to-onMount latch would reset on every re-mount and re-apply the
// snapshot on top of live data.
const screenApplied = new Set<string>()
// Last presence epoch whose dimensions each terminal reported to the Worker.
// Cleared on disposal so a terminal remounted after another client held
// presence (e.g. after switching workspaces) re-syncs its PTY size once shown.
const syncedPresenceEpoch = new Map<string, number>()
let lastActiveTerminalId: string | null = null

/**
 * Where a disposing terminal's scrollback goes.
 *
 * Registered once by `AppShell` (the same module-level sink pattern as
 * `setLayoutBridge`), because this module must not depend
 * on the store graph. Left unset in tests that render a `TerminalView` without
 * a metadata store, where dropping the buffer is the correct behaviour.
 */
let screenSink: ((tabId: string, screen: Uint8Array, parsedOffset?: number) => void) | null = null

export function setTerminalScreenSink(sink: ((tabId: string, screen: Uint8Array, parsedOffset?: number) => void) | null): void {
  screenSink = sink
}

/**
 * Tear down a terminal's xterm instance.
 *
 * `captureScreen` defaults to true — the buffer is serialized into the
 * metadata store so the tab can repaint from it later. Pass `false` when the
 * TAB ITSELF is being destroyed: there is no future reader, and the write
 * would land on a row the retention sweep is about to reclaim (or already
 * has), stranding a full serialized scrollback in the store.
 */
export function disposeTerminalInstance(id: string, opts?: { captureScreen?: boolean }): void {
  const instance = instances.get(id)
  if (!instance)
    return
  const captureScreen = opts?.captureScreen ?? true
  // Serialize the live buffer BEFORE tearing the instance down.
  //
  // This is the right altitude for the capture: the bytes live in the xterm
  // instance, and this is the one place every path that destroys one passes
  // through. Hanging it off the workspace switch instead covered only that
  // caller — a terminal tab dragged to another workspace, or a floating window
  // closed with a terminal in it, unmounts its view and disposes here with no
  // switch involved, losing the scrollback silently. Nothing re-fetches it
  // either: `hydrated` is already true, so the tab comes back with whatever
  // bytes the FIRST hydration returned.
  //
  // `bufferHasVisibleContent` guards a real hazard: a freshly-mounted xterm
  // still parsing its snapshot through the write queue serializes BLANK, and
  // writing that back would erase the bytes `ListTerminals` returned.
  if (captureScreen && screenSink && instance.lastParsedOffset !== undefined && bufferHasVisibleContent(instance.terminal)) {
    try {
      // Pair the serialized (parsed) screen with the offset it actually
      // covers. A capture taken mid-parse would otherwise store a screen
      // that covers fewer bytes than the tab's lastOffset claims; on remount
      // the overlap trim then discards the never-painted span as "already
      // rendered" and a chunk of output goes missing until a snapshot
      // rebuilds. Rewinding lastOffset to the parsed offset (in the sink)
      // makes the next catch-up re-deliver exactly that span.
      screenSink(id, serializeXtermBuffer(instance), instance.lastParsedOffset)
    }
    catch {
      // A serialization failure must never block teardown — the WebGL context
      // and the xterm instance below leak if we let it propagate.
    }
  }
  // Relinquish any pooled WebGL context synchronously so the slot frees up for
  // another terminal immediately. This is the single teardown chokepoint reached
  // by every path — explicit close, HMR dispose, and the unmount microtask below.
  webglPool.release(id, { dispose: true })
  // Before instance.dispose(): the IME layer's listeners and its preview
  // node hang off `terminal.element`, which xterm removes from the document
  // as it tears down. The view owns both ends of the ime field's lifecycle —
  // it attaches the layer after open(), and this is the only teardown
  // chokepoint.
  instance.ime?.dispose()
  // `delete`, not `= undefined`: the field is optional without `undefined`,
  // so omitting the key is the spelling for "no IME layer".
  delete instance.ime
  if (instance.terminal.textarea && document.activeElement === instance.terminal.textarea)
    instance.terminal.textarea.blur()
  instance.dispose()
  instances.delete(id)
  screenApplied.delete(id)
  syncedPresenceEpoch.delete(id)
  forgetTerminalInput(id)
  terminalKeyBarStore.clearForTerminal(id)
  notifyTerminalDeactivated(id)
}

export function getTerminalInstance(id: string): TerminalInstance | undefined {
  return instances.get(id)
}

/**
 * The id of the terminal that holds keyboard focus, from the DOM.
 *
 * Answers for EVERY mounted terminal, placed in a tile or not, because
 * `data-terminal-id` is on the wrapper this module renders. That is what a
 * caller needs for the quake panel's shell: it has no tab, so the
 * tab-shaped "which tab is focused?" lookups cannot reach it, yet the keybinding
 * layer's `terminalFocused` context is true whenever it holds focus.
 */
export function focusedTerminalId(): string | undefined {
  const el = document.activeElement?.closest<HTMLElement>(TERMINAL_HOST_SELECTOR)
  if (!isInteractiveTerminalWrapper(el))
    return undefined
  return el.dataset.terminalId || undefined
}

/** Whether a mounted terminal instance is currently interactive on screen. */
export function isTerminalInteractive(id: string): boolean {
  const wrapper = instances.get(id)?.terminal.element?.closest<HTMLElement>(TERMINAL_HOST_SELECTOR)
  return isInteractiveTerminalWrapper(wrapper)
}

/** Whether a mounted terminal currently has DECCKM application cursor keys enabled. */
export function isTerminalApplicationCursorKeysMode(id: string): boolean {
  return Boolean(instances.get(id)?.terminal.modes?.applicationCursorKeysMode)
}

/** Move DOM focus back to a mounted terminal's helper textarea if not already focused. */
export function focusTerminalInstance(id: string): void {
  const inst = instances.get(id)
  if (inst?.terminal.textarea && document.activeElement !== inst.terminal.textarea)
    inst.terminal.focus()
}

const terminalFindOpeners = new Map<string, (initialQuery?: string) => void>()

/** Open the contextual in-terminal Find bar for a mounted terminal. */
export function openTerminalFind(id: string, initialQuery?: string): boolean {
  const opener = terminalFindOpeners.get(id)
  if (!opener)
    return false
  opener(initialQuery)
  return true
}

/** Blur a mounted terminal's helper textarea when it currently holds DOM focus. */
export function blurTerminalInstance(id: string): void {
  const textarea = instances.get(id)?.terminal.textarea
  if (textarea && document.activeElement === textarea)
    textarea.blur()
}

/**
 * Send text to one terminal's PTY, by id.
 *
 * The same `sendInput` an `onData` keystroke takes, so a synthesized control
 * sequence goes through the identical gate, input log and RPC. A terminal that
 * is not mounted is silently skipped -- the caller resolved the id from
 * the focused element, so a missing instance means a dispose in between.
 */
export function writeToTerminalInstance(id: string, data: string): void {
  const instance = instances.get(id)
  instance?.sendInput?.(utf8Encoder.encode(data))
}

/** Scroll one terminal's buffer by a page, by id. Sibling of `writeToTerminalInstance`. */
export function pageScrollTerminalInstance(id: string, direction: -1 | 1): void {
  instances.get(id)?.terminal.scrollPages(direction)
}

/**
 * Send text to the terminal that holds keyboard focus.
 *
 * The ONE resolver for "which terminal does a chord act on". It answers from
 * the DOM, so it reaches every mounted terminal -- one placed in a tile, and
 * the shell behind a quake panel, which has no tab and no tile for a
 * tab-shaped lookup to walk.
 *
 * This replaced a second, tile-shaped resolver that read the focused tile's
 * active tab out of a handler map. The two could disagree: a tile takes focus
 * on CLICK, so tabbing into another tile's xterm moved DOM focus without moving
 * the focused tile, and the chord then typed into the tile the user had left.
 * Every `terminal.*` binding is `when: 'terminalFocused'`, which is itself a
 * DOM question, so this resolver is the one that matches the guard.
 */
export function writeToFocusedTerminal(data: string): void {
  const id = focusedTerminalId()
  if (id !== undefined)
    writeToTerminalInstance(id, data)
}

/** Scroll the terminal that holds keyboard focus. Sibling of `writeToFocusedTerminal`. */
export function pageScrollFocusedTerminal(direction: -1 | 1): boolean {
  const id = focusedTerminalId()
  if (id === undefined)
    return false
  pageScrollTerminalInstance(id, direction)
  return true
}

/** Called when a terminal instance enters the map — used to flush buffered watch data. */
type TerminalInstanceReadyListener = (id: string) => void
// A Set, not a single slot: a second consumer (a test rendering two connection
// hooks, or a future second workspace provider) registering its listener must
// not silently seize and disable the first. Each registered listener is
// notified; callers unsubscribe by passing the same reference to the remover.
const terminalInstanceReadyListeners = new Set<TerminalInstanceReadyListener>()

export function addTerminalInstanceReadyListener(cb: TerminalInstanceReadyListener): () => void {
  terminalInstanceReadyListeners.add(cb)
  return () => terminalInstanceReadyListeners.delete(cb)
}

function notifyTerminalInstanceReady(id: string): void {
  for (const cb of terminalInstanceReadyListeners)
    cb(id)
}

/** Called when a terminal hides off screen or disposes — used to reconcile focus-dependent chrome. */
type TerminalDeactivatedListener = (id: string) => void
const terminalDeactivatedListeners = new Set<TerminalDeactivatedListener>()

export function addTerminalDeactivatedListener(cb: TerminalDeactivatedListener): () => void {
  terminalDeactivatedListeners.add(cb)
  return () => terminalDeactivatedListeners.delete(cb)
}

function notifyTerminalDeactivated(id: string): void {
  for (const cb of terminalDeactivatedListeners)
    cb(id)
}

// During Vite HMR the module is re-evaluated, replacing `instances` with a
// fresh empty Map. Without this hook the previous Terminal objects (and
// their WebGL contexts, listeners, rAF callbacks) leak: nothing references
// them anymore but they're still wired into the DOM, and stray refresh
// callbacks fire against a renderer service that's mid-tear-down — which
// is the origin of `this._renderer.value.dimensions` crashes seen after
// HMR reloads.
if (import.meta.hot) {
  import.meta.hot.dispose(() => {
    for (const id of [
      ...instances.keys(),
    ])
      disposeTerminalInstance(id)
    lastActiveTerminalId = null
  })
}

// This does nothing in a build without the test hooks (see terminalTestHooks.ts).
installTerminalTestHooks({
  instance: id => instances.get(id),
  activeId: () => lastActiveTerminalId,
})

/**
 * Per-terminal container. The xterm Terminal is constructed once per id
 * and stored in the module-level `instances` map; on re-mount the existing
 * Terminal's DOM element is re-parented into the new container ref rather
 * than calling `terminal.open()` again (which is no-op-on-second-call and
 * would leave the canvas detached in the previous, unmounted container).
 */
interface TerminalContainerProps {
  terminalId: string
  active: boolean
  visible: boolean
  /**
   * Whether the enclosing tile is the layout-focused tile. The xterm
   * focus effect below gates on this so a terminal that becomes the
   * active tab on its tile as a SIDE EFFECT (e.g. the user dragged a
   * different tab away and MRU rotated the terminal to the top of the
   * source tile) doesn't steal keyboard focus from wherever the
   * user is actually working. Clicking the terminal's tab still moves
   * `focusedTileId` to its tile first, so the common case still ends
   * with the cursor blinking in xterm.
   */
  tileFocused: boolean
  /** See TerminalViewProps.tabEditing. */
  tabEditing?: () => boolean
  screen?: Uint8Array
  lastOffset?: number
  cols?: number
  rows?: number
  fontFamily: string
  fontSize: number
  theme: ITheme
  contentReady: boolean
  exited: boolean
  startupMessage?: string
  onInput: (id: string, data: Uint8Array, meta?: { fromUser?: boolean }) => void
  /** Send a size to the PTY. The promise settles when the Worker confirms it; see `~/lib/terminalResizer`. */
  onResize: (id: string, cols: number, rows: number) => Promise<void>
  onContentReady: (id: string) => void
  presenceActive: boolean
  presenceEpoch: number
  /** What a selection is about. Absent while the Worker of the terminal is unknown. */
  selectionSource: TerminalSelectionSource | undefined
  workspaceArchived: boolean
}

const TerminalContainer: Component<TerminalContainerProps> = (props) => {
  const confirmLink = useUntrustedLinkConfirm()
  let ref: HTMLDivElement | undefined
  const [mounted, setMounted] = createSignal<{ terminal: Terminal, host: HTMLElement }>()
  let fontRevision = 0
  let lastFitCache: {
    width: number
    height: number
    dpr: number
    fontRevision: number
    cols: number
    rows: number
  } | undefined

  /** Whether this container shows the terminal, so that its size is the size of the terminal. */
  const isOnScreen = (instance: TerminalInstance) => {
    const host = ref
    return host !== undefined && host.isConnected
      && instances.get(props.terminalId) === instance && instance.terminal.element?.parentElement === host
      && props.active && props.visible && host.ownerDocument.visibilityState !== 'hidden'
  }

  /**
   * Send the size that fits this container to the Worker, and return it. If this
   * client regained presence since the last report for this terminal, send it
   * even when the terminal has that size already. Return nothing when the PTY
   * keeps its size.
   */
  const sendFittedSize = (instance: TerminalInstance): SentSize | undefined => {
    // A size that waited can be sent after the terminal left the screen. The
    // next container that shows it asks for its own.
    const host = ref
    if (!host || !isOnScreen(instance))
      return undefined

    const rect = host.getBoundingClientRect()
    const dpr = typeof window !== 'undefined' ? (window.devicePixelRatio || 1) : 1
    let cols: number
    let rows: number
    if (
      rect.width > 0
      && rect.height > 0
      && lastFitCache !== undefined
      && lastFitCache.width === rect.width
      && lastFitCache.height === rect.height
      && lastFitCache.dpr === dpr
      && lastFitCache.fontRevision === fontRevision
    ) {
      cols = lastFitCache.cols
      rows = lastFitCache.rows
    }
    else {
      refreshTerminalFontMetrics(instance.terminal)
      // The renderer can have no cell size yet. Then there is nothing to fit to.
      const size = instance.fitAddon.proposeDimensions()
      if (!size || Number.isNaN(size.cols) || Number.isNaN(size.rows))
        return undefined
      cols = size.cols
      rows = size.rows
      if (rect.width > 0 && rect.height > 0) {
        lastFitCache = {
          width: rect.width,
          height: rect.height,
          dpr,
          fontRevision,
          cols,
          rows,
        }
      }
    }
    // When another client holds user presence, keep the local xterm fitted to
    // this viewport without overwriting the active client's PTY dimensions.
    if (!props.presenceActive) {
      if (instance.terminal.cols !== cols || instance.terminal.rows !== rows)
        instance.terminal.resize(cols, rows)
      return undefined
    }
    const needsPresenceSync = syncedPresenceEpoch.get(props.terminalId) !== props.presenceEpoch
    syncedPresenceEpoch.set(props.terminalId, props.presenceEpoch)
    // A redundant resize can send SIGWINCH and redraw the prompt during snapshot restore.
    if (!needsPresenceSync && instance.terminal.cols === cols && instance.terminal.rows === rows)
      return undefined
    return {
      cols,
      rows,
      confirmed: props.onResize(props.terminalId, cols, rows),
    }
  }

  /**
   * Bring the terminal to the size of this container, now or after the shell
   * answered the previous size. Return whether the terminal is on screen.
   */
  const syncTerminalSize = (instance: TerminalInstance) => {
    if (!isOnScreen(instance))
      return false
    // oxlint-disable-next-line solid/reactivity -- a size that waited must fit to the props of the moment when it is sent.
    instance.resizer.resize(() => sendFittedSize(instance))
    return true
  }

  onMount(() => {
    if (!ref)
      return

    const id = props.terminalId
    // On a single-client cold mount (epoch 0 while active), avoid forcing a
    // redundant ResizeTerminal when the fitted size matches the initial hydrated size.
    if (props.presenceActive && props.presenceEpoch === 0 && !syncedPresenceEpoch.has(id))
      syncedPresenceEpoch.set(id, 0)
    let fresh = false
    let instance = instances.get(id)
    if (!instance) {
      fresh = true
      instance = createTerminalInstance({
        fontFamily: props.fontFamily,
        fontSize: props.fontSize,
        ...(props.cols !== undefined
          ? { cols: props.cols }
          : {}),
        ...(props.rows !== undefined
          ? { rows: props.rows }
          : {}),
        theme: props.theme,
      })
      instances.set(id, instance)
    }
    // On every mount, and for a cached instance too: the prompt belongs to the
    // app shell (`UntrustedLinkConfirmProvider`), and this component is the
    // newest thing that can reach a live one. See `TerminalInstance.setConfirmLink`.
    instance.setConfirmLink(confirmLink)
    instance.exited = props.exited
    createEffect(() => {
      instance.exited = props.exited
    })

    // xterm's `Terminal.open()` is idempotent in a way that breaks
    // re-mount: on the second call it sees `this.element` already set and
    // early-returns without re-parenting it to the new container. The
    // xterm DOM stays inside the previous (now-unmounted) ref, the new
    // ref is empty, and the canvas ends up detached from the document.
    // Re-parent the existing element ourselves when we know the instance
    // was already opened (any layout edit that changes a tile's identity
    // in the layout tree will remount its TerminalContainer below).
    if (instance.terminal.element && instance.terminal.element.parentElement !== ref) {
      ref.appendChild(instance.terminal.element)
    }
    else {
      instance.terminal.open(ref)
      matchDomCellBackground(instance.terminal)
    }

    if (fresh) {
      // Every input path is wired ONCE, on the mount that created the
      // instance, and each closure captures the instance directly — the
      // instance owns its input state (replaying, ime), so the module map is
      // never a routing hop for events that belong to one instance, and a
      // re-mount cannot mint a dead parallel path.
      const inst = instance
      const onInput = props.onInput
      // The one function every input path passes through — xterm's own data,
      // the IME layer, and the programmatic `sendInput` field below — so the
      // input log records each of them. It drops nothing: only xterm can
      // answer replayed output, and `onTerminalInput` drops those replies
      // before they reach it.
      const send = (data: Uint8Array, fromUser = true) => {
        recordTerminalInput(id, data)
        onInput(id, data, { fromUser })
      }
      const emit = (data: string, fromUser = true) => send(utf8Encoder.encode(data), fromUser)
      const emitUserText = (data: string) => emit(terminalKeyBarStore.consume(id, data), true)

      // Programmatic writes (keyboard shortcuts via writeToFocusedTerminal,
      // the e2e input hook, and mobile key-bar buttons) take the same path as
      // keystrokes without re-applying one-shot key-bar modifiers.
      inst.sendInput = data => send(data, true)

      // Attached on every platform: the IME rules, clipboard/OS shortcut
      // pass-throughs (required because Kitty keyboard mode otherwise cancels
      // `metaKey` and `Ctrl+Shift+C`/`V` chords and sends CSI-u sequences), and
      // the exited-tab Ctrl+D autorepeat guard all run before xterm's key and
      // composition machinery (`CoreBrowserTerminal._keyDown` consults this first).
      inst.terminal.attachCustomKeyEventHandler((e: KeyboardEvent) =>
        shouldTerminalHandleKeyEvent(e, inst, isMac()))

      onTerminalInput(inst, (data, meta) => {
        if (meta.fromUser)
          emitUserText(data)
        else
          emit(data, false)
      })

      // Take over composed input, which xterm mishandles badly enough that CJK
      // is unusable on WebKit (see ~/lib/terminalIme). Attached after open()
      // because it hooks `terminal.element`, and only on the mount that created
      // the instance: those listeners live on that element, so they travel with
      // it when a layout edit re-parents the terminal into a new container
      // above. attachTerminalIme fails loudly on an unexpected DOM shape; a
      // throw here would escape onMount to the route-level error boundary and
      // blank every tile, so keep the failure to the composition path and log.
      try {
        inst.ime = attachTerminalIme(inst.terminal, emitUserText)
      }
      catch (err) {
        log.error('IME layer failed to attach; composed input is disabled', { id, err })
      }
    }

    setMounted({ terminal: instance.terminal, host: ref })

    // Write screen snapshot if available (restore on refresh). Seed the
    // resume cursor from lastOffset (from the backend, carried through
    // the tab store) rather than screen.length — once the backend's ring
    // has wrapped they differ, and the offset is what the backend uses
    // to compute the catch-up delta on resubscribe.
    //
    // The screen may also arrive *after* mount when ListTerminals is
    // queued behind a worker reconnect, so a reactive effect applies it
    // the first time it becomes non-empty. The `screenApplied` set
    // latches per instance (not per mount) so subsequent reactive prop
    // changes — including remounts driven by layout restructuring —
    // don't re-apply the same snapshot on top of live data.
    createEffect(() => {
      if (screenApplied.has(props.terminalId))
        return
      const screen = props.screen
      if (!screen || screen.length === 0)
        return
      screenApplied.add(props.terminalId)
      const termId = props.terminalId
      const reportReady = props.onContentReady
      applyTerminalData(instance, {
        kind: 'snapshot',
        data: screen,
        endOffset: props.lastOffset ?? screen.length,
        onParsed: () => {
          if (bufferHasVisibleContent(instance.terminal))
            reportReady(termId)
        },
      })
    })

    // After the screen effect above, because effects run in creation order. A
    // listener flushes the frames that waited for this instance, and the stored
    // screen resets the terminal, so a frame flushed first would leave the view
    // while its offset stays applied. onMount, not createEffect: the listener
    // reads reactive state, and a tracked read would announce the instance again.
    if (fresh)
      onMount(() => notifyTerminalInstanceReady(id))

    // Hidden terminals update their font now and refit when they become visible.
    createEffect(on(() => [props.fontFamily, props.fontSize] as const, ([family, size]) => {
      if (refreshTerminalFont(instance, family, size)) {
        fontRevision++
        syncTerminalSize(instance)
      }
    }))

    const resizeObserver = createRafResizeObserver(() => {
      lastFitCache = undefined
      syncTerminalSize(instance)
    })
    resizeObserver?.observe(ref)
    const hostDocument = ref.ownerDocument
    const handleDocumentVisibility = () => {
      syncTerminalSize(instance)
    }
    hostDocument.addEventListener('visibilitychange', handleDocumentVisibility)

    let cancelGeometryFit: (() => void) | undefined
    const stopGeometryListener = onTerminalGeometryChange(instance.terminal, () => {
      fontRevision++
      cancelGeometryFit?.()
      cancelGeometryFit = scheduleDeferredFrame(() => {
        cancelGeometryFit = undefined
        syncTerminalSize(instance)
      })
    })

    onCleanup(() => {
      cancelGeometryFit?.()
      stopGeometryListener()
      resizeObserver?.disconnect()
      hostDocument.removeEventListener('visibilitychange', handleDocumentVisibility)
      // Let a destination container reparent the xterm during the same update.
      queueMicrotask(() => {
        if (instances.get(id) === instance && !instance.terminal.element?.isConnected)
          disposeTerminalInstance(id)
      })
    })
  })

  // The tile reads the active tab to compute visibility. A title or status
  // update can replace that tab without changing which terminal should focus.
  const onScreen = createMemo(() => props.active && props.visible)
  const tileFocused = createMemo(() => props.tileFocused)

  createEffect(on(onScreen, (visible, prevVisible) => {
    if (prevVisible !== true || visible)
      return
    const instance = instances.get(props.terminalId)
    if (instance?.terminal.textarea && ref?.ownerDocument.activeElement === instance.terminal.textarea)
      instance.terminal.textarea.blur()
    terminalKeyBarStore.clearForTerminal(props.terminalId)
    notifyTerminalDeactivated(props.terminalId)
  }))

  const [findOpen, setFindOpen] = createSignal(false)
  const [findQuery, setFindQuery] = createSignal('')
  const [findCase, setFindCase] = createSignal(false)
  const [findWord, setFindWord] = createSignal(false)
  const [findRegex, setFindRegex] = createSignal(false)
  const [findMatches, setFindMatches] = createSignal<readonly TerminalBufferMatch[]>([])
  const [findActiveIndex, setFindActiveIndex] = createSignal(-1)
  let disposeTerminalHighlight: (() => void) | undefined

  const [findFocusNonce, setFindFocusNonce] = createSignal(0)
  const [findComposing, setFindComposing] = createSignal(false)
  let findDebounceTimer: ReturnType<typeof setTimeout> | null = null

  const clearTerminalHighlight = (): void => {
    disposeTerminalHighlight?.()
    disposeTerminalHighlight = undefined
  }

  const selectTerminalMatch = (selectIdx: number): void => {
    clearTerminalHighlight()
    const inst = instances.get(props.terminalId)
    const found = untrack(findMatches)
    if (!inst || found.length === 0) {
      setFindActiveIndex(-1)
      return
    }
    const nextIdx = ((selectIdx % found.length) + found.length) % found.length
    setFindActiveIndex(nextIdx)
    disposeTerminalHighlight = highlightTerminalMatch(inst.terminal, found[nextIdx], found)
  }

  const runTerminalFind = (): void => {
    clearTerminalHighlight()
    const inst = instances.get(props.terminalId)
    const q = findQuery().trim()
    if (!findOpen() || !inst || !q) {
      setFindMatches([])
      setFindActiveIndex(-1)
      return
    }
    const found = searchTerminalBuffer(inst.terminal, q, {
      caseSensitive: findCase(),
      wholeWord: findWord(),
      regex: findRegex(),
    })
    setFindMatches(found)
    if (found.length === 0) {
      setFindActiveIndex(-1)
      return
    }
    const prevIdx = untrack(findActiveIndex)
    const nextIdx = Math.max(0, Math.min(prevIdx < 0 ? found.length - 1 : prevIdx, found.length - 1))
    setFindActiveIndex(nextIdx)
    disposeTerminalHighlight = highlightTerminalMatch(inst.terminal, found[nextIdx], found)
  }

  onMount(() => {
    const opener = (initialQuery?: string): void => {
      if (initialQuery !== undefined)
        setFindQuery(initialQuery)
      setFindOpen(true)
      setFindFocusNonce(n => n + 1)
    }
    terminalFindOpeners.set(props.terminalId, opener)
    onCleanup(() => {
      if (findDebounceTimer !== null) {
        clearTimeout(findDebounceTimer)
        findDebounceTimer = null
      }
      clearTerminalHighlight()
      if (terminalFindOpeners.get(props.terminalId) === opener)
        terminalFindOpeners.delete(props.terminalId)
    })
  })

  createEffect(() => {
    if (findDebounceTimer !== null) {
      clearTimeout(findDebounceTimer)
      findDebounceTimer = null
    }
    if (!findOpen()) {
      clearTerminalHighlight()
      return
    }
    const q = findQuery()
    const _c = findCase()
    const _w = findWord()
    const _r = findRegex()
    if (findComposing())
      return
    if (!q.trim()) {
      runTerminalFind()
      return
    }
    findDebounceTimer = setTimeout(() => {
      findDebounceTimer = null
      runTerminalFind()
    }, SEARCH_DEBOUNCE_MS)
  })

  /** Somebody else has the focus on purpose: an open rename, in-terminal Find, or the place that selected this terminal. */
  const leavesFocus = () => findOpen() || props.tabEditing?.() === true || contentYieldsFocus(props.terminalId)
  createEffect(on([onScreen, tileFocused], ([visible]) => {
    if (!visible)
      return
    const instance = instances.get(props.terminalId)
    if (instance === undefined)
      return

    let handedOff = false
    const tryClaimSoftKeyboard = () => {
      if (!tileFocused() || leavesFocus() || !hasPendingSoftKeyboardTransfer())
        return false
      // A modal creation dialog makes elements outside it inert while open.
      if (ref?.closest('dialog[open]') === null && document.querySelector('dialog[open]') !== null)
        return false
      // A claim consumes the bridge even if the browser cannot focus the
      // textarea while its tile becomes visible. Keep the normal frame
      // focus in that case.
      return claimSoftKeyboardTransfer(() => {
        instance.terminal.focus()
        handedOff = ref?.ownerDocument.activeElement === instance.terminal.textarea
      })
    }

    // When a coarse-pointer tap primed the soft keyboard for this terminal,
    // transfer focus immediately so the mobile browser keeps the keyboard up
    // instead of dropping it before the next animation frame. If a modal
    // creation dialog is still tearing down in the same Solid batch, retry in
    // a microtask right after the batch closes the dialog.
    if (!tryClaimSoftKeyboard() && tileFocused() && !leavesFocus() && hasPendingSoftKeyboardTransfer()) {
      let cancelled = false
      queueMicrotask(() => {
        if (!cancelled && onScreen())
          tryClaimSoftKeyboard()
      })
      onCleanup(() => {
        cancelled = true
      })
    }

    onCleanup(scheduleDeferredFrame(() => {
      // A rename can open after this frame is scheduled. Taking focus would commit it.
      if (syncTerminalSize(instance) && !handedOff && tileFocused() && !leavesFocus())
        instance.terminal.focus()
    }))
  }))

  // When this client regains user presence (or a terminal comes on screen after
  // another client held presence), push this viewport's dimensions back to the
  // Worker even if the local xterm's own cols/rows did not change.
  createEffect(on(
    [
      onScreen,
      () => props.presenceActive,
      () => props.presenceEpoch,
    ],
    ([visible, presenceActive, presenceEpoch]) => {
      if (!visible || !presenceActive)
        return
      if (syncedPresenceEpoch.get(props.terminalId) === presenceEpoch)
        return
      const instance = instances.get(props.terminalId)
      if (instance === undefined)
        return
      onCleanup(scheduleDeferredFrame(() => {
        syncTerminalSize(instance)
      }))
    },
  ))

  // Grant or relinquish a pooled WebGL context as this terminal moves on and
  // off screen. On-screen terminals (`active && visible`) strictly outrank
  // warm background terminals (`MAX_BACKGROUND_WEBGL_CONTEXTS`); any overflow
  // beyond the pool's capacity renders via xterm's DOM renderer. `focused` is passed
  // synchronously so the terminal the user is typing in always wins a slot,
  // even on an initial multi-tile render where mount order would otherwise
  // decide. Deliberately no `onCleanup(release)`: a cross-tile move unmounts
  // this container and mounts another for the same id, and the pool's
  // coalesced reconcile already keeps that transient safe — unmount-driven
  // release is owned solely by disposeTerminalInstance (guarded by the
  // element-`isConnected` check above), so a move never releases.
  //
  // `instances.get` is read non-reactively: the entry is created by `onMount`
  // above, which — being registered before this effect — always runs first, so
  // the instance is present on this effect's first (and every) run while the
  // container is mounted. The only removal is disposeTerminalInstance, which
  // unmounts the container (disposing this effect) in the same breath.
  createEffect(() => {
    const instance = instances.get(props.terminalId)
    if (onScreen() && instance) {
      webglPool.acquire(props.terminalId, instance, {
        focused: tileFocused(),
      })
    }
    else {
      webglPool.release(props.terminalId)
    }
  })

  return (
    <div
      class={styles.terminalWrapper}
      classList={{
        [styles.terminalWrapperHidden]: !props.active,
      }}
      data-terminal-id={props.terminalId}
      data-active={onScreen() ? 'true' : 'false'}
    >
      <div ref={ref} class={styles.xtermHost} />
      <Show when={findOpen()}>
        <PaneFindBar
          testIdPrefix="terminal-find"
          ariaLabel="Find in Terminal"
          placeholder="Find in Terminal…"
          style={{ 'position': 'absolute', 'top': '8px', 'right': '12px', 'z-index': '20', 'margin': '0' }}
          focusNonce={findFocusNonce()}
          query={findQuery()}
          onQueryChange={setFindQuery}
          onComposingChange={setFindComposing}
          countLabel={findQuery().trim()
            ? (findMatches().length === 0 ? '0 / 0' : `${findActiveIndex() + 1} / ${findMatches().length}`)
            : ''}
          caseSensitive={findCase()}
          onToggleCaseSensitive={() => setFindCase(v => !v)}
          wholeWord={findWord()}
          onToggleWholeWord={() => setFindWord(v => !v)}
          regexMode={findRegex()}
          onToggleRegexMode={() => setFindRegex(v => !v)}
          hasMatches={findMatches().length > 0}
          onPrevious={() => selectTerminalMatch(findActiveIndex() - 1)}
          onNext={() => selectTerminalMatch(findActiveIndex() + 1)}
          onClose={() => {
            setFindOpen(false)
            clearTerminalHighlight()
            instances.get(props.terminalId)?.terminal.focus()
          }}
        />
      </Show>
      <Show when={mounted()} keyed>
        {({ terminal, host }) => (
          <Show when={props.selectionSource}>
            {source => (
              <TerminalSelectionToolbar
                terminal={terminal}
                host={host}
                source={source()}
                enabled={onScreen() && !findOpen()}
                workspaceArchived={props.workspaceArchived}
              />
            )}
          </Show>
        )}
      </Show>
      <Show when={!props.contentReady}>
        <div class={styles.startupOverlay} data-testid="terminal-startup-overlay">
          <StartupSpinner label={props.startupMessage || 'Starting terminal…'} />
        </div>
      </Show>
    </div>
  )
}

export const TerminalView: Component<TerminalViewProps> = (props) => {
  const preferences = usePreferences()

  // The OS-level prefers-color-scheme comes from `themeStore`, which owns ONE
  // subscription for the app's whole life. This kept a private signal and its
  // own `matchMedia` listener PER TILE, so ten open terminals meant ten
  // subscriptions answering a question that has one answer -- and the private
  // copy lacked the `typeof window.matchMedia !== 'function'` guard that
  // `themeStore` documents, which jsdom needs. `app.tsx` already resolves the
  // structurally identical syntax-theme question from `systemMode()`.
  // React to terminal/UI theme preference and OS-theme changes — all
  // three feed into the resolved theme when the user picks `match-ui`.
  //
  // Skip redundant theme updates.
  // `resolveTerminalTheme` returns a cached ITheme per resolved variant (see
  // `terminalThemeFor`'s own cache), so a reference compare cheaply skips
  // redundant re-applies when a
  // theme-adjacent signal fires without changing the resolved theme (e.g.
  // prefers-color-scheme flips while the terminal theme is pinned to
  // light/dark). Because `instances` is the module-level map shared by every
  // mounted TerminalView, an unguarded re-fire costs tiles x instances xterm
  // palette rebuilds — each `options.theme` write recomputes the color table.
  // ONE accessor for the resolved theme: the effect below pushes it into the
  // LIVE instances, and the row below hands it to a container being mounted.
  // Two copies of the same three arguments could drift into painting one thing
  // and seeding another.
  // The opaque palette supplies `--terminal-background` for the container's
  // `color-mix`, while xterm itself always receives the transparent-background
  // variant (the same RGB at zero alpha) so the container owns the configured
  // opacity without fading terminal text. `terminalThemeFor` memoizes both, so
  // the second resolve costs a map lookup.
  const terminalTheme = createMemo(() => resolveTerminalTheme(
    preferences.terminalTheme(),
    preferences.theme(),
    themeStore.systemMode() === 'dark',
  ))
  const xtermTheme = createMemo(() => resolveTerminalTheme(
    preferences.terminalTheme(),
    preferences.theme(),
    themeStore.systemMode() === 'dark',
    true,
  ))

  let lastTheme: ITheme | undefined
  createEffect(() => {
    const theme = xtermTheme()
    if (theme === lastTheme)
      return
    lastTheme = theme
    for (const [, instance] of instances) {
      // Skip instances already on this theme. `instances` is the shared
      // module-level map, so every mounted TerminalView (one per tile) runs
      // this effect; without the per-instance guard a theme flip costs
      // tiles x instances palette rebuilds instead of one per instance, since
      // each write recomputes xterm's color table. `options.theme` returns the
      // stored reference and `resolveTerminalTheme` yields stable constants, so
      // the compare is exact.
      if (instance.terminal.options.theme !== theme)
        instance.terminal.options.theme = theme
    }
  })

  createEffect(() => {
    lastActiveTerminalId = props.activeTerminalId
  })

  // The container's own `data-theme`, so its chrome follows the TERMINAL's mode
  // rather than the app's. Only the mode: the container sits inside the app's
  // `data-ui-light` / `data-ui-dark` on <html> -- the attributes the palette
  // rules actually key on -- so a terminal on a different palette still takes
  // its surrounding scrollbars and borders from the app's, which is correct:
  // the chrome belongs to the app, the cells belong to the terminal.
  const terminalThemeMode = () => resolveTerminalThemeMode(
    preferences.terminalTheme().mode,
    preferences.theme().mode,
    themeStore.systemMode() === 'dark',
  )

  // The row list is keyed on TERMINAL IDS, not on the `TerminalTab` objects.
  //
  // A `TerminalTab` is a join result (see tabView), rebuilt whenever ANY field it
  // derives from `tabMetadata` changes -- an OSC title the shell emits on every
  // prompt, a status transition, a cols/rows write, the MRU stamp a click leaves.
  // `<For>` keys by item IDENTITY, so keying rows on the object made each of those
  // dispose the row and mount a fresh one: `TerminalContainer` unmounts, which
  // tears down the xterm instance, releases its pooled WebGL context, and
  // re-creates all of it from the serialized buffer. That round-trip is why it
  // LOOKED fine -- `disposeTerminalInstance` captures the scrollback on the way
  // out and the new instance repaints it -- but a shell that sets its title per
  // prompt rebuilt its terminal on every command.
  //
  // Ids are strings, so `shallowEqualArrays` means the `<For>` reconciles only
  // when a terminal is actually added, removed, or reordered. Every other field is
  // read reactively INSIDE the row, where a change belongs: Solid updates the
  // existing `TerminalContainer`'s props in place instead of replacing it.
  const { keys: terminalIds, byKey: terminalById } = createKeyedRows(() => props.terminals, t => t.id)

  return (
    <div
      class={styles.container}
      data-testid="terminal-view"
      data-theme={terminalThemeMode()}
      style={{
        '--terminal-background': terminalTheme().background,
        '--terminal-opacity': `${Math.round(preferences.terminalBackgroundOpacity() * 10000) / 100}%`,
      }}
    >
      <div class={styles.terminalInner}>
        <For each={terminalIds()}>
          {(id) => {
            // A memo, not a bare thunk: `terminalById` is rebuilt whenever ANY
            // tab's metadata changes anywhere in the account, so a thunk would
            // re-evaluate all six derived props on every row for a write that
            // touched none of them. `TerminalTab` is identity-stable across
            // recomputes (tabView compares with `shallowEqual`), so the memo
            // settles on `===` and the propagation stops here.
            const terminal = createMemo(() => terminalById().get(id))
            const selectionSource = createMemo((): TerminalSelectionSource | undefined => {
              const tab = terminal()
              return tab?.workerId
                ? { workerId: tab.workerId, terminalId: id, title: tabDisplayLabel(tab), workingDir: tab.workingDir ?? '' }
                : undefined
            })
            const displayStatus = createMemo(() => {
              const tab = terminal()
              return tab && terminalDisplayStatus(tab, props.isWorkerStreamOnline)
            })
            // The optional half of the row's props, with ABSENT keys rather
            // than undefined values, which is what exactOptionalPropertyTypes
            // demands. A getter so Solid's spread stays deferred and each
            // prop read re-runs only what it needs.
            const rowOptionalProps = (): Partial<TerminalContainerProps> => {
              const tab = terminal()
              const optional: Partial<TerminalContainerProps> = {}
              if (props.tabEditing !== undefined)
                optional.tabEditing = props.tabEditing
              if (tab?.screen !== undefined)
                optional.screen = tab.screen
              if (props.getLastOffset !== undefined) {
                const lastOffset = props.getLastOffset(id)
                if (lastOffset !== undefined)
                  optional.lastOffset = lastOffset
              }
              if (tab?.cols !== undefined)
                optional.cols = tab.cols
              if (tab?.rows !== undefined)
                optional.rows = tab.rows
              if (tab?.startupMessage !== undefined)
                optional.startupMessage = tab.startupMessage
              return optional
            }
            return (
              <Switch
                fallback={(
                  <TerminalContainer
                    terminalId={id}
                    active={id === props.activeTerminalId}
                    visible={props.visible}
                    tileFocused={props.tileFocused}
                    {...rowOptionalProps()}
                    fontFamily={preferences.monoFontFamily()}
                    fontSize={preferences.terminalFontSize()}
                    theme={xtermTheme()}
                    contentReady={(terminal()?.contentReady ?? false)
                      || displayStatus() === TerminalStatus.EXITED
                      || displayStatus() === TERMINAL_DISCONNECTED}
                    exited={terminal()?.status === TerminalStatus.EXITED}
                    onInput={props.onInput}
                    onResize={props.onResize}
                    onContentReady={props.onContentReady}
                    presenceActive={props.presenceActive ?? true}
                    presenceEpoch={props.presenceEpoch ?? 0}
                    selectionSource={selectionSource()}
                    workspaceArchived={props.workspaceArchived === true}
                  />
                )}
              >
                <Match when={terminal()?.status === TerminalStatus.STARTUP_FAILED}>
                  <div
                    class={styles.startupErrorPane}
                    classList={{ [styles.terminalWrapperHidden]: id !== props.activeTerminalId }}
                    data-testid="terminal-startup-error"
                  >
                    <StartupErrorBody
                      title="Terminal failed to start"
                      error={terminal()?.startupError ?? ''}
                    >
                      <Show when={!terminal()?.automationRunStartedAt && props.onRestart}>
                        {restart => (
                          <RestartTerminalButton
                            workerId={terminal()?.workerId ?? ''}
                            onRestart={shell => restart()(id, shell)}
                          />
                        )}
                      </Show>
                      <StartupCloseButton action={props.startupCloseAction?.(id)} />
                    </StartupErrorBody>
                  </div>
                </Match>
              </Switch>
            )
          }}
        </For>
      </div>
    </div>
  )
}
