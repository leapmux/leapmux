import type { TerminalTabCreation } from './useTabCreation'
import type { CommandRequest, CommandTarget, PageRect } from '~/context/CommandTerminalContext'
import type { Tab } from '~/stores/tab.types'
import type { TabView } from '~/stores/tabView'
import { createEffect, createRoot, on, onCleanup, untrack } from 'solid-js'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { DEFAULT_TERMINAL_COLS, DEFAULT_TERMINAL_ROWS } from '~/lib/terminal'

/** A terminal that printed nothing for this long is done for now, so the page checks again. */
export const COMMAND_QUIET_MS = 2_000
/**
 * While a command keeps printing with pauses, the page checks at most this
 * often. A check of a Browser tab opens its stream again.
 */
export const COMMAND_CHECK_INTERVAL_MS = 10_000

/** The size of a window that shows about 80 columns and a plan of `leapmux setup`. */
const WINDOW_WIDTH_PX = 760
const WINDOW_HEIGHT_PX = 460
/** Preferred width beside a page before trying a shorter or narrower placement. */
const WIDE_WINDOW_WIDTH_PX = 480
/** Smallest useful terminal when the workspace is tight and the command has priority. */
const MIN_WINDOW_WIDTH_PX = 360
const MIN_WINDOW_HEIGHT_PX = 180
const WINDOW_MARGIN_PX = 16

/** The geometry of a floating window, in fractions of the workspace area. */
export interface FloatingGeometry {
  x: number
  y: number
  width: number
  height: number
}

function overlaps(a: PageRect, b: PageRect): boolean {
  return a.left < b.left + b.width && b.left < a.left + a.width
    && a.top < b.top + b.height && b.top < a.top + a.height
}

/**
 * Where a command terminal opens in the workspace `area`: in the lower right
 * corner, unless that covers `avoid` (the command, its buttons and the problem
 * that it solves). Then beside or below `avoid`, when the space there holds a
 * readable terminal, and else in the lower right corner anyway.
 */
export function floatingTerminalGeometry(area: PageRect, avoid?: PageRect): FloatingGeometry {
  const margin = WINDOW_MARGIN_PX
  const right = area.left + area.width - margin
  const bottom = area.top + area.height - margin
  const width = Math.max(1, Math.min(WINDOW_WIDTH_PX, area.width - 2 * margin))
  const height = Math.max(1, Math.min(Math.max(WINDOW_HEIGHT_PX, area.height / 2), area.height - 2 * margin))
  const corner: PageRect = { left: right - width, top: bottom - height, width, height }
  const candidates: PageRect[] = [corner]
  if (avoid) {
    const besideRight = Math.min(width, right - (avoid.left + avoid.width) - margin)
    const besideLeft = Math.min(width, avoid.left - margin - (area.left + margin))
    const below = Math.min(height, bottom - (avoid.top + avoid.height) - margin)
    const above = Math.min(height, avoid.top - margin - (area.top + margin))
    if (besideRight >= WIDE_WINDOW_WIDTH_PX)
      candidates.push({ left: right - besideRight, top: bottom - height, width: besideRight, height })
    if (below >= MIN_WINDOW_HEIGHT_PX)
      candidates.push({ left: right - width, top: bottom - below, width, height: below })
    if (besideLeft >= WIDE_WINDOW_WIDTH_PX)
      candidates.push({ left: area.left + margin, top: bottom - height, width: besideLeft, height })
    if (above >= MIN_WINDOW_HEIGHT_PX)
      candidates.push({ left: right - width, top: area.top + margin, width, height: above })
    if (besideRight >= MIN_WINDOW_WIDTH_PX && besideRight < WIDE_WINDOW_WIDTH_PX)
      candidates.push({ left: right - besideRight, top: bottom - height, width: besideRight, height })
    if (besideLeft >= MIN_WINDOW_WIDTH_PX && besideLeft < WIDE_WINDOW_WIDTH_PX)
      candidates.push({ left: area.left + margin, top: bottom - height, width: besideLeft, height })
  }
  const chosen = candidates.find(rect => !avoid || !overlaps(rect, avoid)) ?? corner
  return {
    x: (chosen.left - area.left) / area.width,
    y: (chosen.top - area.top) / area.height,
    width: chosen.width / area.width,
    height: chosen.height / area.height,
  }
}

interface Options {
  tabs: Pick<TabView, 'getById'>
  account: () => string | undefined
  workspace: () => string | null | undefined
  focusedTile: () => string | null | undefined
  writable: (workspaceId: string) => boolean
  available: (workerId: string, userId: string) => boolean
  openTerminal: (input: TerminalTabCreation) => Promise<boolean>
  select: (tab: Tab) => void
  closePreferences: () => void
  failed: (error: unknown) => void
  /**
   * The workspace area where a floating window can open, in page pixels.
   * Undefined on a phone layout, which has no floating windows: the terminal
   * then opens in the tile of the page.
   */
  floatingArea?: () => PageRect | undefined
  /** Opens an empty floating window of the workspace and returns its tile. */
  openWindow?: (workspaceId: string, geometry: FloatingGeometry) => { windowId: string, tileId: string } | null | undefined
  /** Closes the window of this tile if it holds nothing. */
  closeEmptyWindow?: (tileId: string, workspaceId: string) => void
  /** Brings the floating window of this tab to the front. */
  raise?: (tab: Tab) => void
  /** Whether a floating window of the workspace stays visible beside Preferences. */
  preferencesBesideWorkspace?: () => boolean
  /** The output offset of a terminal, which grows with each output. */
  outputOffset?: (terminalId: string) => number | undefined
}

function ended(tab: Tab | undefined): boolean {
  return !tab || tab.type !== TabType.TERMINAL || tab.status === TerminalStatus.EXITED || tab.status === TerminalStatus.STARTUP_FAILED
}

export function createCommandTerminals(options: Options) {
  // Keep the actual tab id across pane remounts. Titles can change or coincide.
  const terminals = new Map<string, string>()
  // The pages that wait for a terminal to finish its work, per terminal key.
  const listeners = new Map<string, Set<() => void>>()
  const watches = new Map<string, () => void>()

  function origin({ workerId, tabId, launcher }: CommandTarget) {
    const userId = options.account()
    const workspaceId = options.workspace()
    if (!userId || !workspaceId || !workerId || !options.writable(workspaceId) || !options.available(workerId, userId))
      return
    const source = tabId && (options.tabs.getById(TabType.BROWSER, tabId) ?? options.tabs.getById(TabType.COMPUTER, tabId))
    if (tabId !== undefined && (!source || source.workerId !== workerId || source.workspaceId !== workspaceId))
      return
    if (launcher && launcher.workspaceId !== workspaceId)
      return
    const tileId = source ? source.tileId : launcher?.tileId ?? options.focusedTile()
    if (!tileId)
      return
    return { userId, workspaceId, workerId, tileId, ...(tabId ? { afterTabId: tabId } : {}) }
  }

  function notify(key: string) {
    for (const listener of [...listeners.get(key) ?? []])
      listener()
  }

  function stopWatch(key: string) {
    watches.get(key)?.()
    watches.delete(key)
  }

  // Tell the pages once the terminal printed nothing for a moment, and when it
  // ends or closes. A command that keeps printing with pauses gives at most one
  // check in each interval.
  function watch(key: string, terminalId: string) {
    stopWatch(key)
    const outputOffset = options.outputOffset
    createRoot((dispose) => {
      watches.set(key, dispose)
      let timer: ReturnType<typeof setTimeout> | undefined
      let checkedAt = Number.NEGATIVE_INFINITY
      onCleanup(() => clearTimeout(timer))
      const check = () => {
        const wait = checkedAt + COMMAND_CHECK_INTERVAL_MS - Date.now()
        if (wait > 0) {
          timer = setTimeout(check, wait)
          return
        }
        timer = undefined
        checkedAt = Date.now()
        notify(key)
      }
      // The first run covers a command that printed everything before its tab arrived.
      if (outputOffset) {
        createEffect(on(() => outputOffset(terminalId), () => {
          clearTimeout(timer)
          timer = setTimeout(check, COMMAND_QUIET_MS)
        }))
      }
      createEffect(() => {
        if (!ended(options.tabs.getById(TabType.TERMINAL, terminalId)))
          return
        untrack(() => {
          stopWatch(key)
          notify(key)
        })
      })
    })
  }

  function terminalKey(userId: string, location: { workspaceId: string, workerId: string }, command: string) {
    return JSON.stringify([userId, location.workspaceId, location.workerId, command])
  }

  function listen(key: string, onSettled: () => void) {
    const waiting = listeners.get(key) ?? new Set()
    waiting.add(onSettled)
    listeners.set(key, waiting)
  }

  function open(target: CommandTarget, command: string, request: CommandRequest = {}) {
    const placement = origin(target)
    if (!placement || !command)
      return
    const { userId, ...location } = placement
    const key = terminalKey(userId, location, command)
    if (request.onSettled)
      listen(key, request.onSettled)
    const id = terminals.get(key)
    if (id === '')
      return
    const area = options.floatingArea?.()
    const floating = Boolean(area && options.openWindow)
    // Preferences stays open beside the workspace, where the window is visible.
    if (!target.tabId && !target.launcher && !(floating && options.preferencesBesideWorkspace?.()))
      options.closePreferences()
    const tab = id ? options.tabs.getById(TabType.TERMINAL, id) : undefined
    if (tab && !ended(tab) && tab.workspaceId === location.workspaceId && tab.workerId === location.workerId) {
      // Raise before selecting so DOM reordering for z-order never blurs the focused terminal.
      options.raise?.(tab)
      options.select(tab)
      return
    }

    // A phone has no floating windows, so the terminal opens in the tile of the page.
    const window = area && options.openWindow?.(location.workspaceId, floatingTerminalGeometry(area, request.avoid))
    const into = window
      ? { workspaceId: location.workspaceId, workerId: location.workerId, tileId: window.tileId }
      : location
    let observed = false
    // An empty working directory starts the shell at the Worker's home. Never
    // inherit a repository's environment or a checkout from the active tab.
    terminals.set(key, '')
    void options.openTerminal({
      ...into,
      retryKey: key,
      seedGitFromActiveTab: false,
      request: { title: target.title, initialCommand: command, cols: DEFAULT_TERMINAL_COLS, rows: DEFAULT_TERMINAL_ROWS },
      onObserved: (opened) => {
        if (!opened)
          return
        observed = true
        terminals.set(key, opened.id)
        watch(key, opened.id)
      },
      onError: options.failed,
    }).catch(options.failed).finally(() => {
      if (terminals.get(key) === '')
        terminals.delete(key)
      // A terminal that never arrived leaves no empty window behind.
      if (window && !observed)
        options.closeEmptyWindow?.(window.tileId, location.workspaceId)
    })
  }

  /**
   * Tells a page that appears again, such as a row that a check rendered anew,
   * about the terminal of its command. Returns whether such a terminal exists.
   */
  function follow(target: CommandTarget, command: string, onSettled: () => void): boolean {
    const placement = origin(target)
    if (!placement || !command)
      return false
    const key = terminalKey(placement.userId, placement, command)
    if (!terminals.has(key))
      return false
    listen(key, onSettled)
    return true
  }

  /** Stops telling this page about the terminals that it started. */
  function forget(listener: () => void) {
    for (const [key, waiting] of listeners) {
      waiting.delete(listener)
      if (waiting.size === 0)
        listeners.delete(key)
    }
  }

  return { canOpen: (target: CommandTarget) => Boolean(origin(target)), open, follow, forget }
}
