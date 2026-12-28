/// <reference types="vitest/globals" />
import type { ToolProgressEntry } from '~/stores/chatToolProgress'
import { render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createToolProgressStore } from '~/stores/chatToolProgress'
import { hoverForTooltip } from '~/test-support/clipStub'
import { retryDetailText, TOOL_ELAPSED_TICK_MS, ToolRunningBadge } from './ToolRunningBadge'

const RETRY = {
  attempt: 2,
  maxRetries: 5,
  retryDelayMs: 4000,
  errorStatus: 529,
  errorCategory: 'overloaded',
}

/** The tool_use row the live-store cases render: one span of one provider session. */
const SPAN = { spanId: 'toolu_A', agentSessionId: 'sess-1' }

const BASE_NOW = 1_700_000_000_000

/** Build a start anchor `seconds` before the current fake system time. */
function startedSecondsAgo(seconds: number): number {
  return Date.now() - seconds * 1000
}

/**
 * Render the badge over signals, so a test can change the live progress or the
 * selection state and observe what the badge did with it.
 */
function renderBadge(initial?: ToolProgressEntry, opts?: { premeasureMode?: boolean }) {
  const [progress, setProgress] = createSignal<ToolProgressEntry | undefined>(initial)
  const [selecting, setSelecting] = createSignal(false)
  const result = render(() => (
    <ToolRunningBadge
      toolProgress={progress}
      textSelectionActive={selecting}
      {...(opts?.premeasureMode !== undefined
        ? { premeasureMode: opts.premeasureMode }
        : {})}
    />
  ))
  return { ...result, setProgress, setSelecting }
}

describe('ToolRunningBadge', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(BASE_NOW)
  })

  afterEach(() => {
    // Restore spies before uninstalling fake timers so `globalThis.setInterval`
    // and `clearInterval` return to the real implementations in `dom-shared`.
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  it('renders nothing when no tool is running', () => {
    const { container } = renderBadge(undefined)
    expect(container.textContent).toBe('')
  })

  it('renders nothing for an entry that reports neither an elapsed time nor a retry', () => {
    // An entry with only an output tail or no fields must not produce an empty
    // badge box. Text alone cannot see the box, so the element must be absent.
    const { container, queryByTestId } = renderBadge({})
    expect(container.textContent).toBe('')
    expect(queryByTestId('tool-running-badge')).toBeNull()
  })

  it('renders nothing below the 5-second display threshold and hides negative deltas', () => {
    for (const msAgo of [-5000, 0, 1000, 4400]) {
      const { container, queryByTestId, unmount } = renderBadge({ startedAtMs: Date.now() - msAgo })
      expect(container.textContent).toBe('')
      expect(queryByTestId('tool-running-badge')).toBeNull()
      unmount()
    }
  })

  it('formats the elapsed time the way the result divider formats a duration', () => {
    for (const [seconds, text] of [
      [5, '5s'],
      [30, '30s'],
      [60, '1m'],
      [90, '1m 30s'],
      [3600, '1h'],
      [3690, '1h 1m 30s'],
    ] as const) {
      const { container, unmount } = renderBadge({ startedAtMs: startedSecondsAgo(seconds) })
      expect(container.textContent).toBe(text)
      unmount()
    }
  })

  it('advances on the shared 5-second cadence from start to multi-minute durations', () => {
    const { container, queryByTestId } = renderBadge({ startedAtMs: Date.now() })
    expect(queryByTestId('tool-running-badge')).toBeNull()

    vi.advanceTimersByTime(TOOL_ELAPSED_TICK_MS)
    expect(container.textContent).toBe('5s')

    vi.advanceTimersByTime(TOOL_ELAPSED_TICK_MS)
    expect(container.textContent).toBe('10s')

    vi.advanceTimersByTime(50_000)
    expect(container.textContent).toBe('1m')
  })

  it('shows a replayed elapsed anchor immediately and advances every 5 seconds', () => {
    const { container } = renderBadge({ startedAtMs: startedSecondsAgo(23) })
    expect(container.textContent).toBe('23s')

    vi.advanceTimersByTime(TOOL_ELAPSED_TICK_MS)
    expect(container.textContent).toBe('28s')
  })

  it('rounds minor timer jitter on the first 5-second beat so 4.998s displays 5s', () => {
    const { container } = renderBadge({ startedAtMs: Date.now() - 4998 })
    expect(container.textContent).toBe('5s')
  })

  it('starts no interval for dormant cards and clears the interval when the last running tool finishes', () => {
    const setIntervalSpy = vi.spyOn(globalThis, 'setInterval')
    const clearIntervalSpy = vi.spyOn(globalThis, 'clearInterval')

    const { setProgress, unmount } = renderBadge(undefined)
    expect(setIntervalSpy).not.toHaveBeenCalled()

    setProgress({ startedAtMs: Date.now() })
    expect(setIntervalSpy).toHaveBeenCalledTimes(1)

    setProgress(undefined)
    expect(clearIntervalSpy).toHaveBeenCalledTimes(1)
    unmount()
  })

  it('renders a static badge in premeasureMode without subscribing to the 5-second ticker', () => {
    const setIntervalSpy = vi.spyOn(globalThis, 'setInterval')
    const { container } = renderBadge({ startedAtMs: startedSecondsAgo(30) }, { premeasureMode: true })

    expect(container.textContent).toBe('30s')
    expect(setIntervalSpy).not.toHaveBeenCalled()

    vi.advanceTimersByTime(TOOL_ELAPSED_TICK_MS * 3)
    expect(container.textContent).toBe('30s')
  })

  it('shows the retry attempt instead of the elapsed time while a subagent retries', () => {
    const { container } = renderBadge({ startedAtMs: startedSecondsAgo(90), retry: RETRY })
    expect(container.textContent).toContain('Retrying 2/5')
    expect(container.textContent).not.toContain('1m 30s')
  })

  it('shows the permission check instead of the elapsed time while a reviewer holds the call', () => {
    const { container } = renderBadge({ startedAtMs: startedSecondsAgo(90), permissionCheck: true })
    expect(container.textContent).toBe('Checking permission…')
    expect(container.textContent).not.toContain('1m 30s')
  })

  // The check says what holds the call RIGHT NOW, so it wins over the retry of
  // a previous attempt and over the elapsed time.
  it('shows the permission check instead of a retry', () => {
    const { container } = renderBadge({ startedAtMs: startedSecondsAgo(90), retry: RETRY, permissionCheck: true })
    expect(container.textContent).toBe('Checking permission…')
    expect(container.textContent).not.toContain('Retrying 2/5')
  })

  it('keeps the warning variant off while the permission check is the shown state', () => {
    const { getByTestId } = renderBadge({ startedAtMs: startedSecondsAgo(90), retry: RETRY, permissionCheck: true })
    expect(getByTestId('tool-running-badge')).toHaveAttribute('data-variant', 'secondary')
    const { getByTestId: retryBadge } = renderBadge({ startedAtMs: startedSecondsAgo(90), retry: RETRY })
    expect(retryBadge('tool-running-badge')).toHaveAttribute('data-variant', 'warning')
  })

  it('states the permission check reason in the tooltip', () => {
    const { getByTestId } = renderBadge({ permissionCheck: true })
    expect(hoverForTooltip(getByTestId('tool-running-badge'))?.textContent)
      .toBe('An automatic reviewer checks this call before it runs.')
  })

  // The tooltip must agree with the label. While the permission check is the
  // shown state, its reason is the one the tooltip states -- not the reason of
  // a retry that a previous attempt left on the entry.
  it('states the permission check reason in the tooltip instead of the retry reason', () => {
    const { getByTestId } = renderBadge({ retry: RETRY, permissionCheck: true })
    expect(hoverForTooltip(getByTestId('tool-running-badge'))?.textContent)
      .toBe('An automatic reviewer checks this call before it runs.')
  })

  it('falls back to total wall-clock elapsed time once the retry or permission check resolves', () => {
    const startedAtMs = startedSecondsAgo(90)
    const { container, setProgress } = renderBadge({ startedAtMs, retry: RETRY })
    expect(container.textContent).toContain('Retrying 2/5')
    vi.advanceTimersByTime(15_000)
    setProgress({ startedAtMs })
    expect(container.textContent).toBe('1m 45s')
  })

  it('keeps the reason out of the badge itself -- only the attempt shows', () => {
    const { container } = renderBadge({ retry: RETRY })
    expect(container.textContent).toBe('Retrying 2/5')
    expect(container.textContent).not.toContain('overloaded')
  })

  // The selection guard. Replacing this text node while the user holds a
  // selection across it would collapse the selection.
  it('freezes on its last value across 5-second ticks while a text selection is live', () => {
    const { container, setSelecting } = renderBadge({ startedAtMs: startedSecondsAgo(30) })
    expect(container.textContent).toBe('30s')

    setSelecting(true)
    vi.advanceTimersByTime(TOOL_ELAPSED_TICK_MS * 3)
    expect(container.textContent).toBe('30s')
  })

  it('flushes the latest accumulated elapsed time when the selection ends', () => {
    const { container, setSelecting } = renderBadge({ startedAtMs: startedSecondsAgo(30) })
    setSelecting(true)
    vi.advanceTimersByTime(60_000)
    expect(container.textContent).toBe('30s')

    setSelecting(false)
    // The memo tracks the selection signal too, so ending the selection re-runs
    // it and returns the accumulated elapsed time immediately.
    expect(container.textContent).toBe('1m 30s')
  })

  /**
   * The freeze must hold against the REAL store, which is what production wires
   * in. `getToolProgress` hands back a live store proxy, and merging updates
   * into an entry does NOT change that proxy's identity -- so a badge that held
   * the entry object itself would hold a reference that keeps reporting the
   * newest value. The freeze would then read as working against fresh object
   * literals (every test above) and do nothing at all in the app.
   */
  it('freezes against a live store entry, whose identity never changes', () => {
    const store = createToolProgressStore()
    store.apply('a1', { ...SPAN, elapsedMs: 30_000 })
    const [selecting, setSelecting] = createSignal(false)
    const { container } = render(() => (
      <ToolRunningBadge toolProgress={() => store.get('a1', SPAN)} textSelectionActive={selecting} />
    ))
    expect(container.textContent).toBe('30s')

    setSelecting(true)
    vi.advanceTimersByTime(30_000)
    expect(container.textContent).toBe('30s')

    setSelecting(false)
    expect(container.textContent).toBe('1m')
  })

  it('freezes a live store retry the same way', () => {
    const store = createToolProgressStore()
    store.apply('a1', { ...SPAN, retry: RETRY })
    const [selecting, setSelecting] = createSignal(false)
    const { container } = render(() => (
      <ToolRunningBadge toolProgress={() => store.get('a1', SPAN)} textSelectionActive={selecting} />
    ))
    expect(container.textContent).toBe('Retrying 2/5')

    setSelecting(true)
    store.apply('a1', {
      ...SPAN,
      retry: { ...RETRY, attempt: 3 },
    })
    expect(container.textContent).toBe('Retrying 2/5')

    setSelecting(false)
    expect(container.textContent).toBe('Retrying 3/5')
  })

  /**
   * The two production teardown paths, driven reactively. `drop` runs when the
   * tool's result row lands and `clearAgent` at every turn/agent boundary; both
   * delete a key out from under a badge that is subscribed through it. A
   * non-reactive `get` returning undefined does not prove the mounted badge ever
   * hears about it -- the store must notify through the deleted parent.
   */
  it('disappears when the span is dropped, as it is when the result row lands', () => {
    const store = createToolProgressStore()
    store.apply('a1', { ...SPAN, elapsedMs: 30_000 })
    const { container } = render(() => (
      <ToolRunningBadge toolProgress={() => store.get('a1', SPAN)} />
    ))
    expect(container.textContent).toBe('30s')
    store.drop('a1', SPAN)
    expect(container.textContent).toBe('')
  })

  it('disappears when the agent is cleared, as it is at every turn boundary', () => {
    const store = createToolProgressStore()
    store.apply('a1', { ...SPAN, elapsedMs: 30_000 })
    const { container } = render(() => (
      <ToolRunningBadge toolProgress={() => store.get('a1', SPAN)} />
    ))
    expect(container.textContent).toBe('30s')
    store.clearAgent('a1')
    expect(container.textContent).toBe('')
  })

  it('reappears when the same span starts running again', () => {
    // A second tool call can reuse a span id after a clear. The badge must come
    // back rather than stay dead because its subscription was torn down.
    const store = createToolProgressStore()
    store.apply('a1', { ...SPAN, elapsedMs: 30_000 })
    const { container } = render(() => (
      <ToolRunningBadge toolProgress={() => store.get('a1', SPAN)} />
    ))
    store.clearAgent('a1')
    expect(container.textContent).toBe('')
    store.apply('a1', { ...SPAN, elapsedMs: 60_000 })
    expect(container.textContent).toBe('1m')
  })

  it('holds a badge that would have disappeared, until the selection ends', () => {
    const { container, setProgress, setSelecting } = renderBadge({ startedAtMs: startedSecondsAgo(30) })
    setSelecting(true)
    setProgress(undefined)
    expect(container.textContent).toBe('30s')
    setSelecting(false)
    expect(container.textContent).toBe('')
  })

  /**
   * The freeze needs a value to hold, and on the FIRST run it has none. This is
   * not a rare state: the selection signal is chat-wide, so a user who selects
   * text and then scrolls mounts every new row with it already true.
   *
   * Without the guard the badge returns the memo's undefined `prev` on every run
   * and shows NOTHING for the whole life of the selection -- it never freezes on
   * a value, it never has one. The seeded first paint is safe for the reason the
   * freeze exists: it inserts a node rather than replacing one.
   */
  it('shows the live value when it mounts under a selection that is already live', () => {
    const [progress] = createSignal<ToolProgressEntry | undefined>({ startedAtMs: startedSecondsAgo(90) })
    const { container } = render(() => (
      <ToolRunningBadge toolProgress={progress} textSelectionActive={() => true} />
    ))
    expect(container.textContent).toBe('1m 30s')
  })

  it('shows a retry that mounts under a selection that is already live', () => {
    const [progress] = createSignal<ToolProgressEntry | undefined>({ retry: RETRY })
    const { container } = render(() => (
      <ToolRunningBadge toolProgress={progress} textSelectionActive={() => true} />
    ))
    expect(container.textContent).toBe('Retrying 2/5')
  })

  it('still freezes every tick AFTER the first, when it mounted under a selection', () => {
    const [progress] = createSignal<ToolProgressEntry | undefined>({ startedAtMs: startedSecondsAgo(30) })
    const { container } = render(() => (
      <ToolRunningBadge toolProgress={progress} textSelectionActive={() => true} />
    ))
    expect(container.textContent).toBe('30s')
    vi.advanceTimersByTime(30_000)
    expect(container.textContent).toBe('30s')
  })

  /**
   * One span, one text node, across the elapsed -> retry -> elapsed transition.
   *
   * A retry starting or resolving is a CONTENT change, not a structural one, so
   * it must not rebuild the node the user may be selecting across -- the same
   * property the store-backed test in ToolUseLayout.toolProgress.test.tsx pins
   * for a 5-second tick. Two <Show> branches, one wrapped in a Tooltip and one
   * not, would build a fresh span and a fresh text node at each transition.
   */
  it('keeps its span and its text node when a retry starts and resolves', () => {
    const startedAtMs = startedSecondsAgo(90)
    const { getByTestId, setProgress } = renderBadge({ startedAtMs })
    const badge = getByTestId('tool-running-badge')
    const textNode = badge.firstChild
    expect(badge.textContent).toBe('1m 30s')

    setProgress({ startedAtMs, retry: RETRY })
    expect(getByTestId('tool-running-badge')).toBe(badge)
    expect(badge.firstChild).toBe(textNode)
    expect(badge.textContent).toBe('Retrying 2/5')

    vi.advanceTimersByTime(30_000)
    setProgress({ startedAtMs })
    expect(getByTestId('tool-running-badge')).toBe(badge)
    expect(badge.firstChild).toBe(textNode)
    expect(badge.textContent).toBe('2m')
  })

  it('keeps its span and its text node when the permission check starts and ends', () => {
    const startedAtMs = startedSecondsAgo(90)
    const { getByTestId, setProgress } = renderBadge({ startedAtMs })
    const badge = getByTestId('tool-running-badge')
    const textNode = badge.firstChild
    expect(badge.textContent).toBe('1m 30s')

    setProgress({ startedAtMs, permissionCheck: true })
    expect(getByTestId('tool-running-badge')).toBe(badge)
    expect(badge.firstChild).toBe(textNode)
    expect(badge.textContent).toBe('Checking permission…')

    vi.advanceTimersByTime(30_000)
    setProgress({ startedAtMs })
    expect(getByTestId('tool-running-badge')).toBe(badge)
    expect(badge.firstChild).toBe(textNode)
    expect(badge.textContent).toBe('2m')
  })

  /**
   * The badge steps in whole seconds, so short durations must render whole
   * seconds. formatDuration -- which every OTHER duration in the chat uses --
   * switches to one decimal below 10 seconds, and "5.0s" beside "30s" and
   * "1m 30s" reads as a different unit.
   */
  it('renders a short elapsed time in whole seconds, never as a decimal', () => {
    for (const [seconds, text] of [
      [5, '5s'],
      [9, '9s'],
      [10, '10s'],
    ] as const) {
      const { container, unmount } = renderBadge({ startedAtMs: startedSecondsAgo(seconds) })
      expect(container.textContent).toBe(text)
      unmount()
    }
  })
})

describe('retryDetailText', () => {
  it('states the category, the status and the delay when the agent gave all three', () => {
    expect(retryDetailText(RETRY)).toBe('Retrying after overloaded · HTTP 529 · next attempt in 4.0s.')
  })

  it('omits a status the failure did not carry', () => {
    expect(retryDetailText({ ...RETRY, errorStatus: null })).toBe('Retrying after overloaded · next attempt in 4.0s.')
  })

  /**
   * `error_category` is the agent's own snake_case wire token, and this string
   * is a sentence a user reads. A tooltip that says "Retrying after
   * connection_error." shows the wire format to the user.
   *
   * The transformation stays generic -- underscores to spaces -- rather than a
   * table of one provider's tokens: each provider owns its own category set, and
   * a table of Claude's would not belong in this shared widget.
   */
  it('reads the category as words, never as its snake_case wire token', () => {
    for (const [category, words] of [
      ['connection_error', 'connection error'],
      ['server_error', 'server error'],
      ['authentication_failed', 'authentication failed'],
      ['rate_limit', 'rate limit'],
      ['overloaded', 'overloaded'],
    ] as const) {
      const text = retryDetailText({
        ...RETRY,
        errorCategory: category,
        errorStatus: null,
        retryDelayMs: 0,
      })
      expect(text).toBe(`Retrying after ${words}.`)
      expect(text).not.toContain('_')
    }
  })

  it('omits a delay the agent did not report', () => {
    expect(retryDetailText({ ...RETRY, retryDelayMs: 0 })).toBe('Retrying after overloaded · HTTP 529.')
  })

  it('states the failure generically when the category is empty', () => {
    expect(retryDetailText({
      attempt: 1,
      maxRetries: 3,
      retryDelayMs: 0,
      errorStatus: null,
      errorCategory: '',
    }))
      .toBe('Retrying after an API error.')
  })
})
