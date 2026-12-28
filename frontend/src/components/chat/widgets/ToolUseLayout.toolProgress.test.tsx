import type { ToolLayoutContext } from '../renderContext'
import type { ToolProgressEntry } from '~/stores/chatToolProgress'
import { render } from '@solidjs/testing-library'
import SquareTerminal from 'lucide-solid/icons/square-terminal'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createToolProgressStore } from '~/stores/chatToolProgress'
import { TOOL_ELAPSED_TICK_MS } from './ToolRunningBadge'
import { ToolUseLayout } from './ToolUseLayout'

/** The tool_use row the live-store case renders: one span of one provider session. */
const SPAN = { spanId: 'toolu_A', agentSessionId: 'sess-1' }

const BASE_NOW = 1_700_000_000_000

function startedSecondsAgo(seconds: number): number {
  return Date.now() - seconds * 1000
}

/**
 * Render a tool card over a live progress signal, the way a real row does: the
 * context hands the layout a THUNK, and only the badge inside calls it.
 */
function renderCard(initial?: ToolProgressEntry, opts?: { premeasureMode?: boolean }) {
  const [progress, setProgress] = createSignal<ToolProgressEntry | undefined>(initial)
  const [selecting, setSelecting] = createSignal(false)
  const context: ToolLayoutContext = {
    textSelectionActive: selecting,
    toolProgress: { liveTail: progress },
    ...(opts?.premeasureMode !== undefined
      ? { premeasureMode: opts.premeasureMode }
      : {}),
  }
  const result = render(() => (
    <ToolUseLayout
      icon={SquareTerminal}
      toolName="Bash"
      title="npm run build"
      summary={<span data-testid="summary">the summary line</span>}
      context={context}
    />
  ))
  return { ...result, setProgress, setSelecting }
}

describe('ToolUseLayout running-tool badge', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(BASE_NOW)
  })

  afterEach(() => {
    // Restore spies before uninstalling fake timers so `globalThis.setInterval`
    // returns to the real implementation in `dom-shared`.
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  it('renders the elapsed time in the card header', () => {
    const { container } = renderCard({ startedAtMs: startedSecondsAgo(90) })
    expect(container.textContent).toContain('npm run build')
    expect(container.textContent).toContain('1m 30s')
  })

  it('renders the permission check in the card header while a reviewer holds the call', () => {
    const { container } = renderCard({ startedAtMs: startedSecondsAgo(90), permissionCheck: true })
    expect(container.textContent).toContain('npm run build')
    expect(container.textContent).toContain('Checking permission…')
    expect(container.textContent).not.toContain('1m 30s')
  })

  it('renders no badge when nothing is running', () => {
    const { container, queryByTestId } = renderCard(undefined)
    expect(container.textContent).toContain('npm run build')
    // The card must carry no badge element at all, not an empty one.
    expect(queryByTestId('tool-running-badge')).toBeNull()
  })

  /**
   * The property the whole design exists for. A 5-second tick must replace the
   * badge's text node and NOTHING else -- if it re-rendered the card, a text
   * selection the user holds across the title or the summary would collapse.
   *
   * Asserted as DOM node identity rather than as "the text still reads the same",
   * because a re-render produces identical text in fresh nodes and would pass a
   * text-only assertion while breaking the selection.
   */
  it('replaces no node outside the badge when the elapsed time ticks', () => {
    const { container, getByText, getByTestId } = renderCard({ startedAtMs: startedSecondsAgo(30) })
    const title = getByText('npm run build')
    const summary = getByTestId('summary')
    const icon = container.querySelector('svg')
    expect(container.textContent).toContain('30s')

    vi.advanceTimersByTime(30_000)

    expect(container.textContent).toContain('1m')
    expect(getByText('npm run build')).toBe(title)
    expect(getByTestId('summary')).toBe(summary)
    expect(container.querySelector('svg')).toBe(icon)
  })

  it('replaces no node outside the badge when a tool crosses the 5-second threshold mid-render', () => {
    const { getByText, getByTestId, setProgress } = renderCard(undefined)
    const title = getByText('npm run build')
    const summary = getByTestId('summary')

    setProgress({ startedAtMs: Date.now() })
    vi.advanceTimersByTime(TOOL_ELAPSED_TICK_MS)

    expect(getByTestId('tool-running-badge').textContent).toBe('5s')
    expect(getByText('npm run build')).toBe(title)
    expect(getByTestId('summary')).toBe(summary)
  })

  it('writes nothing at all while a text selection is live', () => {
    const { container, setSelecting } = renderCard({ startedAtMs: startedSecondsAgo(30) })
    setSelecting(true)
    vi.advanceTimersByTime(30_000)
    expect(container.textContent).toContain('30s')
    expect(container.textContent).not.toContain('1m')
  })

  it('forwards premeasureMode so hidden measuring copies do not tick', () => {
    const setIntervalSpy = vi.spyOn(globalThis, 'setInterval')
    const { container } = renderCard({ startedAtMs: startedSecondsAgo(30) }, { premeasureMode: true })
    expect(container.textContent).toContain('30s')
    expect(setIntervalSpy).not.toHaveBeenCalled()
    vi.advanceTimersByTime(30_000)
    expect(container.textContent).toContain('30s')
  })

  /**
   * The same two properties over the REAL store, which is what TileRenderer wires
   * in. A store update merges into an existing entry instead of replacing it, so
   * it exercises the fine-grained path the signal cases above cannot reach.
   */
  it('holds every node of the card and honours the selection over a live store', () => {
    const store = createToolProgressStore()
    store.apply('a1', { ...SPAN, elapsedMs: 30_000 })
    const [selecting, setSelecting] = createSignal(false)
    const context: ToolLayoutContext = {
      textSelectionActive: selecting,
      toolProgress: {
        liveTail: () => store.get('a1', SPAN),
      },
    }
    const { getByText, getByTestId } = render(() => (
      <ToolUseLayout
        icon={SquareTerminal}
        toolName="Bash"
        title="npm run build"
        summary={<span data-testid="summary">the summary line</span>}
        context={context}
      />
    ))
    const title = getByText('npm run build')
    const summary = getByTestId('summary')
    const badge = getByTestId('tool-running-badge')
    expect(badge.textContent).toBe('30s')

    const badgeTextNode = badge.firstChild

    vi.advanceTimersByTime(30_000)
    expect(badge.textContent).toBe('1m')
    expect(getByText('npm run build')).toBe(title)
    expect(getByTestId('summary')).toBe(summary)
    // Even the badge's own element survives: only its text node is rewritten.
    expect(getByTestId('tool-running-badge')).toBe(badge)
    // And that text node is MUTATED, not replaced. A replacement is what would
    // collapse a real browser selection that spans the badge, so this is the
    // mechanical reason the card is safe to update at all -- the freeze covers
    // the case where the user is mid-drag, and this covers every other update.
    expect(badge.firstChild).toBe(badgeTextNode)

    setSelecting(true)
    vi.advanceTimersByTime(30_000)
    expect(badge.textContent).toBe('1m')
  })
})
