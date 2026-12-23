import type { JSX } from 'solid-js'
import type { ChatOutlineProps } from './ChatOutline'
import type { Episode } from './episodes'
import type { Landmark } from '~/stores/chatLandmarks'
import { cleanup, fireEvent, render } from '@solidjs/testing-library'
import { createSignal, mergeProps } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { LandmarkKind, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { _resetMarkdownCache } from '~/lib/renderMarkdown'
import { hoverForTooltip, stubClipped, stubFitting, unhoverTooltip } from '~/test-support/clipStub'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { localMs } from '~/test-support/localTime'
import { ChatOutline } from './ChatOutline'
import { buildEpisodes } from './episodes'
import { timelineEntries } from './landmark'
import { formatLandmarkDay } from './landmarkTime'

const reducedMotion = vi.hoisted(() => ({ value: false }))

vi.mock('~/lib/prefersReducedMotion', () => ({
  prefersReducedMotion: () => reducedMotion.value,
}))

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
  reducedMotion.value = false
})

function lm(
  seq: number,
  kind: LandmarkKind,
  atMs: number,
  completion = MessageCompletion.UNSPECIFIED,
): Landmark {
  return {
    seq: BigInt(seq),
    kind,
    atMs,
    completion,
  }
}

function makeEpisodes(): Episode[] {
  const t0 = localMs(2026, 11, 26, 10, 0)
  const entries = timelineEntries([
    lm(10, LandmarkKind.USER_MESSAGE, t0),
    lm(12, LandmarkKind.FAILED_ROW, t0 + 60_000, MessageCompletion.ERROR),
    lm(14, LandmarkKind.FAILED_ROW, t0 + 120_000, MessageCompletion.ERROR),
    lm(20, LandmarkKind.TURN_END, t0 + 180_000, MessageCompletion.COMPLETE),
    lm(30, LandmarkKind.USER_MESSAGE, t0 + 600_000),
    lm(35, LandmarkKind.SUBAGENT_REPORT, t0 + 660_000),
    lm(40, LandmarkKind.TURN_END, t0 + 720_000, MessageCompletion.INTERRUPTED),
    lm(50, LandmarkKind.TURN_END, t0 + 780_000, MessageCompletion.ERROR),
  ], false)
  return buildEpisodes(entries, false)
}

function stubPointerMatchMedia(coarse: boolean) {
  vi.stubGlobal('matchMedia', vi.fn((query: string) => ({
    matches: coarse && query === '(pointer: coarse)',
    media: query,
    onchange: null,
    addListener: vi.fn(),
    removeListener: vi.fn(),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    dispatchEvent: vi.fn(),
  })))
}

describe('ChatOutline', () => {
  const now = localMs(2026, 11, 26, 14, 0)

  function renderChatOutline(
    overrides: Partial<ChatOutlineProps> = {},
    wrap?: (outline: JSX.Element) => JSX.Element,
  ) {
    const defaults: ChatOutlineProps = {
      id: 'outline-1',
      episodes: makeEpisodes(),
      currentSeq: undefined,
      returnPoint: undefined,
      nowMs: now,
      sheet: false,
      labelFor: () => undefined,
      warmLabels: () => {},
      warmAllPromptLabels: () => {},
      onJump: () => {},
      onClose: () => {},
    }
    return render(() => {
      const merged = mergeProps(defaults, overrides)
      const outline = <ChatOutline {...merged} />
      return wrap
        ? wrap(outline)
        : outline
    })
  }

  it('lists one row per episode with label and second line, omitting zero counts and writing "2 errors"', () => {
    const labels = new Map<bigint, string>([
      [10n, 'Fix the build'],
      [30n, 'Review PR'],
    ])
    const { getAllByTestId } = renderChatOutline({
      labelFor: seq => labels.get(seq),
    })

    const epRows = getAllByTestId('chat-outline-episode')
    expect(epRows).toHaveLength(2)
    expect(epRows[0]!.textContent).toContain('Review PR')
    expect(epRows[0]!.textContent).toContain('2 turns')
    expect(epRows[0]!.textContent).toContain('1 report')
    expect(epRows[0]!.textContent).toContain('1 error')

    expect(epRows[1]!.textContent).toContain('Fix the build')
    expect(epRows[1]!.textContent).toContain('10:00')
    expect(epRows[1]!.textContent).toContain('3m')
    expect(epRows[1]!.textContent).toContain('1 turn')
    expect(epRows[1]!.textContent).toContain('2 errors')
    expect(epRows[1]!.textContent).not.toContain('report')
  })

  it('shows the role label for a row whose resolved label is empty string', () => {
    const { getAllByTestId } = renderChatOutline({
      labelFor: () => '',
    })

    const epRows = getAllByTestId('chat-outline-episode')
    expect(epRows[0]!.textContent).toContain('Your message')
  })

  it('shows Before the first prompt for a startless episode and jumps to its firstSeq', () => {
    const t0 = localMs(2026, 11, 26, 10, 0)
    const entries = timelineEntries([
      lm(5, LandmarkKind.SUBAGENT_REPORT, t0),
      lm(8, LandmarkKind.TURN_END, t0 + 1000, MessageCompletion.COMPLETE),
    ], false)
    const episodes = buildEpisodes(entries, false)
    const onJump = vi.fn()

    const { getByTestId } = renderChatOutline({
      episodes,
      onJump,
    })

    const ep = getByTestId('chat-outline-episode')
    expect(ep.textContent).toContain('Before the first prompt')
    fireEvent.click(ep)
    expect(onJump).toHaveBeenCalledWith(5n)
  })

  it('jumps to the prompt seq on episode click, expands entries on chevron click, and jumps on entry click', () => {
    const onJump = vi.fn()
    const { getAllByTestId, getByText, queryAllByTestId } = renderChatOutline({
      onJump,
    })

    expect(queryAllByTestId('chat-outline-entry')).toHaveLength(0)
    expect(getByText('2 prompts')).toBeTruthy()

    fireEvent.click(getAllByTestId('chat-outline-episode')[1]!)
    expect(onJump).toHaveBeenCalledWith(10n)

    fireEvent.click(getAllByTestId('chat-outline-episode-toggle')[1]!)
    const entries = getAllByTestId('chat-outline-entry')
    expect(entries).toHaveLength(3)
    expect(entries.map(el => el.dataset.seq)).toEqual(['20', '14', '12'])
    // Expanding an episode keeps the prompt counter steady instead of counting nested entries.
    expect(getByText('2 prompts')).toBeTruthy()
    fireEvent.click(entries[0]!)
    expect(onJump).toHaveBeenCalledWith(20n)
  })

  it('filters by Needs you (attention lane only) and Errors (no interrupted turn) in descending order', () => {
    const { getByRole, getByText, getAllByTestId } = renderChatOutline()

    expect(getByText('2 prompts')).toBeTruthy()

    fireEvent.click(getByRole('radio', { name: 'Needs you' }))
    expect(getByText('3 items')).toBeTruthy()
    const attentionRoles = getAllByTestId('chat-outline-entry').map(el => el.dataset.role)
    expect(attentionRoles).toEqual(['turn-failed', 'turn-interrupted', 'turn-waiting'])

    fireEvent.click(getByRole('radio', { name: 'Errors' }))
    expect(getByText('3 items')).toBeTruthy()
    const errorEntries = getAllByTestId('chat-outline-entry')
    expect(errorEntries.map(el => el.dataset.role)).not.toContain('turn-interrupted')
    expect(errorEntries.map(el => el.dataset.seq)).toEqual(['50', '14', '12'])
  })

  it('filters episodes by prompt text, warms prompt labels once per non-empty search, and updates when a label resolves', () => {
    const [labels, setLabels] = createSignal(new Map<bigint, string>([
      [10n, 'Deploy backend'],
    ]))
    const warmAllPromptLabels = vi.fn()

    const { getByTestId, queryAllByTestId } = renderChatOutline({
      labelFor: seq => labels().get(seq),
      warmAllPromptLabels,
    })

    const input = getByTestId('chat-outline-filter-input') as HTMLInputElement
    fireEvent.input(input, {
      target: { value: 'deploy' },
    })
    expect(warmAllPromptLabels).toHaveBeenCalledTimes(1)
    expect(queryAllByTestId('chat-outline-episode').map(e => e.dataset.seq)).toEqual(['10'])

    fireEvent.input(input, {
      target: { value: 'review' },
    })
    expect(warmAllPromptLabels).toHaveBeenCalledTimes(1)
    expect(queryAllByTestId('chat-outline-episode')).toHaveLength(0)

    // Clearing and starting a fresh search warms again.
    fireEvent.input(input, {
      target: { value: '' },
    })
    fireEvent.input(input, {
      target: { value: 'review' },
    })
    expect(warmAllPromptLabels).toHaveBeenCalledTimes(2)

    // Episode 30's label resolves after the input -> joins the filtered list reactively.
    setLabels(new Map<bigint, string>([
      [10n, 'Deploy backend'],
      [30n, 'Review the PR'],
    ]))
    expect(queryAllByTestId('chat-outline-episode').map(e => e.dataset.seq)).toEqual(['30'])
  })

  it('marks the episode of currentSeq, renders the since row, and selects layout attribute from sheet', () => {
    const { getByTestId, getAllByTestId } = renderChatOutline({
      currentSeq: 35n,
      returnPoint: {
        seq: 25n,
        atMs: localMs(2026, 11, 26, 10, 5),
      },
      sheet: true,
    })

    expect(getByTestId('chat-outline').dataset.layout).toBe('sheet')
    const epRows = getAllByTestId('chat-outline-episode')
    expect(epRows[0]!.dataset.current).toBe('true')
    expect(epRows[1]!.dataset.current).toBeUndefined()
    const since = getByTestId('chat-outline-since')
    expect(since.textContent).toContain('New since 10:05')
    expect(since.textContent).toContain('2 turns')
  })

  it('calls onClose on Escape inside the outline and focuses the filter input on mount', () => {
    const onClose = vi.fn()
    const { getByTestId } = renderChatOutline({ onClose })

    const input = getByTestId('chat-outline-filter-input')
    expect(document.activeElement).toBe(input)
    fireEvent.keyDown(input, { key: 'Escape' })
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('focuses the sheet region without auto-focusing search on touch devices and closes when clicking the scrim', () => {
    stubPointerMatchMedia(true)

    const onClose = vi.fn()
    const { getByTestId } = renderChatOutline({
      sheet: true,
      onClose,
    })

    const sheet = getByTestId('chat-outline')
    const input = getByTestId('chat-outline-filter-input')
    expect(document.activeElement).toBe(sheet)
    expect(document.activeElement).not.toBe(input)

    fireEvent.click(getByTestId('chat-outline-scrim'))
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('auto-focuses the filter input in sheet layout on narrow desktop viewports with a fine pointer', () => {
    stubPointerMatchMedia(false)

    const { getByTestId } = renderChatOutline({ sheet: true })
    expect(document.activeElement).toBe(getByTestId('chat-outline-filter-input'))
  })

  it('warms labels in one batch when rows enter the IntersectionObserver viewport', () => {
    let callback!: IntersectionObserverCallback
    const observed: Element[] = []
    class FakeIO {
      constructor(cb: IntersectionObserverCallback) {
        callback = cb
      }

      observe = vi.fn((el: Element) => {
        observed.push(el)
      })

      unobserve = vi.fn()
      disconnect = vi.fn()
    }
    vi.stubGlobal('IntersectionObserver', FakeIO)

    const warmLabels = vi.fn()
    renderChatOutline({ warmLabels })

    expect(observed).toHaveLength(2)
    callback(
      observed.map(target => ({ target, isIntersecting: true } as IntersectionObserverEntry)),
      {} as IntersectionObserver,
    )
    expect(warmLabels).toHaveBeenCalledTimes(1)
    expect(warmLabels).toHaveBeenCalledWith([30n, 10n])
  })

  it('draws no date line when every row falls on the same local day', () => {
    const { queryAllByTestId } = renderChatOutline()
    expect(queryAllByTestId('chat-outline-day')).toHaveLength(0)
  })

  it('draws a date line before the first row of a new local day in episode, expanded, and flat filter views', () => {
    const day1Morning = localMs(2026, 11, 26, 10, 0)
    const day1Late = localMs(2026, 11, 26, 23, 50)
    const day2Midnight = localMs(2026, 11, 27, 0, 5)
    const day2Morning = localMs(2026, 11, 27, 9, 0)
    const day3Morning = localMs(2026, 11, 28, 8, 30)

    const entries = timelineEntries([
      // Episode 1: day 1 morning with an error.
      lm(10, LandmarkKind.USER_MESSAGE, day1Morning),
      lm(12, LandmarkKind.FAILED_ROW, day1Morning + 60_000, MessageCompletion.ERROR),
      lm(15, LandmarkKind.TURN_END, day1Morning + 120_000, MessageCompletion.COMPLETE),
      // Episode 2: starts day 1 late, spans midnight into day 2 (includes a zero-timestamp error).
      lm(20, LandmarkKind.USER_MESSAGE, day1Late),
      lm(22, LandmarkKind.FAILED_ROW, day2Midnight, MessageCompletion.ERROR),
      lm(23, LandmarkKind.FAILED_ROW, 0, MessageCompletion.ERROR),
      lm(25, LandmarkKind.TURN_END, day2Midnight + 60_000, MessageCompletion.COMPLETE),
      // Episode 3: starts day 2 morning with an error.
      lm(30, LandmarkKind.USER_MESSAGE, day2Morning),
      lm(35, LandmarkKind.TURN_END, day2Morning + 60_000, MessageCompletion.ERROR),
      // Episode 4: starts day 3 morning with an error.
      lm(40, LandmarkKind.USER_MESSAGE, day3Morning),
      lm(45, LandmarkKind.TURN_END, day3Morning + 60_000, MessageCompletion.ERROR),
    ], false)
    const episodes = buildEpisodes(entries, false)

    const { getByRole, getAllByTestId } = renderChatOutline({
      episodes,
      nowMs: day3Morning,
    })

    const list = getByRole('list')

    // Collapsed episode view (descending): date lines before episode 3 (day 2) and episode 2 (day 1).
    const collapsedHeaders = getAllByTestId('chat-outline-day')
    expect(collapsedHeaders.map(el => el.textContent)).toEqual([
      formatLandmarkDay(day2Morning),
      formatLandmarkDay(day1Late),
    ])
    const collapsedChildren = Array.from(list.children)
    expect(
      collapsedChildren[collapsedChildren.indexOf(collapsedHeaders[0]!) + 1]
        ?.querySelector('[data-testid="chat-outline-episode"]')
        ?.getAttribute('data-seq'),
    ).toBe('30')
    expect(
      collapsedChildren[collapsedChildren.indexOf(collapsedHeaders[1]!) + 1]
        ?.querySelector('[data-testid="chat-outline-episode"]')
        ?.getAttribute('data-seq'),
    ).toBe('20')

    // Expand episode 2 (index 2 in descending list, spans midnight): day headers stay monotonic
    // at top-level episode boundaries while nested entries list newest first.
    fireEvent.click(getAllByTestId('chat-outline-episode-toggle')[2]!)
    const expandedHeaders = getAllByTestId('chat-outline-day')
    expect(expandedHeaders.map(el => el.textContent)).toEqual([
      formatLandmarkDay(day2Morning),
      formatLandmarkDay(day1Late),
    ])
    expect(getAllByTestId('chat-outline-entry').map(el => el.dataset.seq)).toEqual(['25', '23', '22'])

    // Flat filter view ("Errors", descending): seq 45 (day 3), 35 (day 2), 23 (atMs 0), 22 (day 2), 12 (day 1).
    fireEvent.click(getByRole('radio', { name: 'Errors' }))
    expect(getAllByTestId('chat-outline-entry').map(el => el.dataset.seq)).toEqual(['45', '35', '23', '22', '12'])
    const errorHeaders = getAllByTestId('chat-outline-day')
    expect(errorHeaders.map(el => el.textContent)).toEqual([
      formatLandmarkDay(day2Morning),
      formatLandmarkDay(day1Morning),
    ])
    const errorChildren = Array.from(list.children)
    expect(
      errorChildren[errorChildren.indexOf(errorHeaders[0]!) + 1]
        ?.querySelector('[data-testid="chat-outline-entry"]')
        ?.getAttribute('data-seq'),
    ).toBe('35')
    expect(
      errorChildren[errorChildren.indexOf(errorHeaders[1]!) + 1]
        ?.querySelector('[data-testid="chat-outline-entry"]')
        ?.getAttribute('data-seq'),
    ).toBe('12')
  })

  it('preserves toggle focus and DOM identity on expand/collapse and keeps expansion keyed by episode firstSeq', () => {
    const baseEpisodes = makeEpisodes()
    const [episodes, setEpisodes] = createSignal(baseEpisodes)
    const { getAllByTestId } = renderChatOutline({
      get episodes() {
        return episodes()
      },
    })

    // In descending order: index 0 is seq 30n, index 1 is seq 10n.
    const toggle = getAllByTestId('chat-outline-episode-toggle')[1]!
    toggle.focus()
    expect(document.activeElement).toBe(toggle)

    fireEvent.click(toggle)
    expect(getAllByTestId('chat-outline-episode-toggle')[1]).toBe(toggle)
    expect(document.activeElement).toBe(toggle)

    // Prepend an older episode (seq 1n) and append a newer episode (seq 60n):
    // seq 10n stays expanded while both new episodes stay collapsed.
    const olderEntry = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE, localMs(2026, 11, 26, 9, 0)),
      lm(2, LandmarkKind.TURN_END, localMs(2026, 11, 26, 9, 1), MessageCompletion.COMPLETE),
    ], false)
    const newerEntry = timelineEntries([
      lm(60, LandmarkKind.USER_MESSAGE, localMs(2026, 11, 26, 11, 0)),
      lm(61, LandmarkKind.TURN_END, localMs(2026, 11, 26, 11, 1), MessageCompletion.COMPLETE),
    ], false)
    const olderEpisode = buildEpisodes(olderEntry, false)[0]!
    const newerEpisode = buildEpisodes(newerEntry, false)[0]!
    setEpisodes([olderEpisode, ...baseEpisodes, newerEpisode])
    const togglesAfter = getAllByTestId('chat-outline-episode-toggle')
    // Descending order: [60n, 30n, 10n (expanded), 1n].
    expect(togglesAfter.map(t => t.getAttribute('aria-expanded'))).toEqual(['false', 'false', 'true', 'false'])
  })

  it('dismisses on outside pointerdown while staying open on pointerdown inside the outline', () => {
    const onClose = vi.fn()
    const { getByTestId, getByText } = renderChatOutline(
      { onClose },
      outline => (
        <div>
          <button type="button" data-testid="outside-btn">Outside</button>
          {outline}
        </div>
      ),
    )

    // Pressing inside the outline (on non-focusable header text or interactive controls) stays open.
    fireEvent.pointerDown(getByText('Outline'))
    fireEvent.pointerDown(getByTestId('chat-outline-filter-input'))
    expect(onClose).not.toHaveBeenCalled()

    // Pressing outside dismisses without restoring focus to the episode header toggle.
    fireEvent.pointerDown(getByTestId('outside-btn'))
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenCalledWith({ restoreFocus: false })
  })

  it('dismisses when focus moves outside the outline while staying open for internal focus changes', () => {
    const onClose = vi.fn()
    const { getByTestId, getAllByTestId } = renderChatOutline(
      { onClose },
      outline => (
        <div>
          <button type="button" data-testid="outside-btn">Outside</button>
          {outline}
        </div>
      ),
    )

    // Moving focus between controls inside the outline keeps it open.
    getAllByTestId('chat-outline-episode')[0]!.focus()
    getByTestId('chat-outline-close').focus()
    expect(onClose).not.toHaveBeenCalled()

    // Moving focus outside the outline dismisses without stealing focus.
    getByTestId('outside-btn').focus()
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenCalledWith({ restoreFocus: false })
  })

  it('dismisses when Tab moves focus out of the document but ignores unrelated blur to null', () => {
    const onClose = vi.fn()
    const { getByTestId } = renderChatOutline({ onClose })

    const input = getByTestId('chat-outline-filter-input')

    // A bare focusout with null relatedTarget (such as clicking a disabled control or window blur) stays open.
    fireEvent.focusOut(input, { relatedTarget: null })
    expect(onClose).not.toHaveBeenCalled()

    // Tabbing out of the document fires Tab keydown followed by focusout with null relatedTarget.
    fireEvent.keyDown(input, { key: 'Tab' })
    fireEvent.focusOut(input, { relatedTarget: null })
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenCalledWith({ restoreFocus: false })
  })

  it('ignores modified Tab shortcuts when handling focusout to null', () => {
    const onClose = vi.fn()
    const { getByTestId } = renderChatOutline({ onClose })

    const input = getByTestId('chat-outline-filter-input')
    fireEvent.keyDown(input, { key: 'Tab', ctrlKey: true })
    fireEvent.focusOut(input, { relatedTarget: null })
    fireEvent.keyDown(input, { key: 'Tab', altKey: true })
    fireEvent.focusOut(input, { relatedTarget: null })
    fireEvent.keyDown(input, { key: 'Tab', metaKey: true })
    fireEvent.focusOut(input, { relatedTarget: null })
    expect(onClose).not.toHaveBeenCalled()
  })

  it('closes once on sheet scrim click and dismisses when clicking or focusing outside the sheet scrim', () => {
    const onClose = vi.fn()
    const { getByTestId } = renderChatOutline(
      { sheet: true, onClose },
      outline => (
        <div>
          <button type="button" data-testid="outside-sheet-btn">Composer</button>
          {outline}
        </div>
      ),
    )

    // Pressing and clicking the scrim fires onClose once via the scrim click handler.
    const scrim = getByTestId('chat-outline-scrim')
    fireEvent.pointerDown(scrim, { button: 0, isPrimary: true })
    expect(onClose).not.toHaveBeenCalled()
    fireEvent.click(scrim)
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenLastCalledWith()

    // Pressing outside the scrim (such as the composer below the transcript) dismisses without stealing focus.
    onClose.mockClear()
    fireEvent.pointerDown(getByTestId('outside-sheet-btn'))
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenLastCalledWith({ restoreFocus: false })

    // Focusing outside the sheet dismisses without stealing focus.
    onClose.mockClear()
    getByTestId('outside-sheet-btn').focus()
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenLastCalledWith({ restoreFocus: false })
  })

  it('dismisses even when an outside native pointerdown listener stops propagation and cleans up listeners on unmount', () => {
    const onClose = vi.fn()
    const { getByTestId, unmount } = renderChatOutline(
      { onClose },
      outline => (
        <div>
          <button
            type="button"
            data-testid="greedy-outside-btn"
            on:pointerdown={(e: PointerEvent) => e.stopPropagation()}
          >
            Greedy
          </button>
          {outline}
        </div>
      ),
    )

    const greedyBtn = getByTestId('greedy-outside-btn')
    fireEvent.pointerDown(greedyBtn)
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenLastCalledWith({ restoreFocus: false })

    onClose.mockClear()
    unmount()
    fireEvent.pointerDown(document.body)
    const afterBtn = document.createElement('button')
    document.body.appendChild(afterBtn)
    try {
      afterBtn.focus()
    }
    finally {
      afterBtn.remove()
    }
    expect(onClose).not.toHaveBeenCalled()
  })

  it('dismisses the sheet on scrim right-click, middle-click, secondary touch, drag-off, pointercancel, contextmenu, window blur, and direct non-bubbling click', () => {
    const onClose = vi.fn()
    const { getByTestId } = renderChatOutline(
      { sheet: true, onClose },
      outline => (
        <div>
          <div data-testid="outside-scrim-area">Outside</div>
          {outline}
        </div>
      ),
    )

    const scrim = getByTestId('chat-outline-scrim')
    const outside = getByTestId('outside-scrim-area')

    // Right-click, middle-click, and secondary touch on the scrim dismiss immediately.
    fireEvent.pointerDown(scrim, { button: 2, isPrimary: true })
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenLastCalledWith({ restoreFocus: false })

    fireEvent.pointerDown(scrim, { button: 1, isPrimary: true })
    expect(onClose).toHaveBeenCalledTimes(2)
    expect(onClose).toHaveBeenLastCalledWith({ restoreFocus: false })

    fireEvent.pointerDown(scrim, { button: 0, isPrimary: false, pointerId: 9 })
    expect(onClose).toHaveBeenCalledTimes(3)
    expect(onClose).toHaveBeenLastCalledWith({ restoreFocus: false })

    // Primary drag-off from the scrim dismisses on release outside the scrim.
    onClose.mockClear()
    fireEvent.pointerDown(scrim, { button: 0, isPrimary: true, pointerId: 1 })
    expect(onClose).not.toHaveBeenCalled()
    fireEvent.pointerUp(outside, { pointerId: 1 })
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenLastCalledWith({ restoreFocus: false })

    // Pointer cancel during a scrim press dismisses.
    onClose.mockClear()
    fireEvent.pointerDown(scrim, { button: 0, isPrimary: true, pointerId: 2 })
    fireEvent.pointerCancel(scrim, { pointerId: 2 })
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenLastCalledWith({ restoreFocus: false })

    // Context menu and window blur during a scrim press dismiss.
    onClose.mockClear()
    fireEvent.pointerDown(scrim, { button: 0, isPrimary: true, pointerId: 3 })
    fireEvent.contextMenu(scrim)
    expect(onClose).toHaveBeenCalledTimes(1)

    onClose.mockClear()
    fireEvent.pointerDown(scrim, { button: 0, isPrimary: true, pointerId: 4 })
    window.dispatchEvent(new Event('blur'))
    expect(onClose).toHaveBeenCalledTimes(1)

    // Direct non-delegated click listener satisfies WebKit's clickability heuristic on first tap.
    onClose.mockClear()
    scrim.dispatchEvent(new MouseEvent('click', { bubbles: false }))
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenLastCalledWith()
  })

  it('ignores Escape and Tab keydown while an IME composition is active', () => {
    const onClose = vi.fn()
    const { getByTestId } = renderChatOutline({ onClose })

    const input = getByTestId('chat-outline-filter-input')
    fireEvent.keyDown(input, { key: 'Escape', isComposing: true })
    fireEvent.keyDown(input, { key: 'Escape', keyCode: 229 })
    fireEvent.keyDown(input, { key: 'Tab', isComposing: true })
    fireEvent.focusOut(input, { relatedTarget: null })
    fireEvent.keyDown(input, { key: 'Tab', keyCode: 229 })
    fireEvent.focusOut(input, { relatedTarget: null })
    expect(onClose).not.toHaveBeenCalled()
  })

  it('does not recreate Tooltip MutationObservers on unchanged sibling rows when toggling one episode', () => {
    const disconnects = vi.fn()
    const observes = vi.fn()
    class SpyMutationObserver {
      observe = observes
      disconnect = disconnects
      takeRecords = () => []
    }
    vi.stubGlobal('MutationObserver', SpyMutationObserver)

    const { getAllByTestId } = renderChatOutline({
      labelFor: seq => `Prompt ${seq}`,
    })

    disconnects.mockClear()
    observes.mockClear()

    // Expand one episode; existing sibling episode rows must not disconnect and rebuild observers.
    fireEvent.click(getAllByTestId('chat-outline-episode-toggle')[0]!)
    expect(disconnects).not.toHaveBeenCalled()
  })

  it('arms the first mobile sheet slide, slides up on close with inert and detached dismiss, and unmounts on transform transitionend', () => {
    const [open, setOpen] = createSignal(false)
    const onClose = vi.fn(() => setOpen(false))

    const { getByTestId, queryByTestId } = render(() => (
      <div>
        <button type="button" data-testid="outside-btn">Outside</button>
        <ChatOutline
          id="outline-sheet"
          open={open()}
          episodes={makeEpisodes()}
          currentSeq={undefined}
          returnPoint={undefined}
          nowMs={now}
          sheet
          labelFor={() => undefined}
          warmLabels={() => {}}
          warmAllPromptLabels={() => {}}
          onJump={() => {}}
          onClose={onClose}
        />
      </div>
    ))

    expect(queryByTestId('chat-outline')).toBeNull()

    const observer = new MutationObserver(() => {})
    observer.observe(document.body, {
      subtree: true,
      attributes: true,
      attributeOldValue: true,
      attributeFilter: ['data-outline-open'],
    })
    setOpen(true)
    const flips = observer.takeRecords()
      .filter(record => (record.target as HTMLElement).dataset.testid === 'chat-outline')
      .map(record => record.oldValue)
    observer.disconnect()

    expect(flips).toEqual(['false'])
    const sheet = getByTestId('chat-outline')
    const scrim = getByTestId('chat-outline-scrim')
    expect(sheet).toHaveAttribute('data-outline-open', 'true')
    expect(scrim).toHaveAttribute('data-outline-open', 'true')
    expect(sheet).not.toHaveAttribute('aria-hidden')
    expect(sheet.hasAttribute('inert')).toBe(false)

    // Closing keeps the sheet and scrim mounted in their closed slide-up state.
    setOpen(false)
    expect(sheet).toHaveAttribute('data-outline-open', 'false')
    expect(scrim).toHaveAttribute('data-outline-open', 'false')
    expect(sheet).toHaveAttribute('aria-hidden', 'true')
    expect(sheet.hasAttribute('inert')).toBe(true)

    // Light-dismiss listeners are already detached during the slide-up.
    onClose.mockClear()
    fireEvent.pointerDown(getByTestId('outside-btn'))
    fireEvent.click(scrim)
    expect(onClose).not.toHaveBeenCalled()

    // Non-transform transitions do not unmount prematurely.
    const opacityEnd = new Event('transitionend', { bubbles: true })
    Object.defineProperty(opacityEnd, 'propertyName', { value: 'opacity' })
    sheet.dispatchEvent(opacityEnd)
    expect(queryByTestId('chat-outline')).toBe(sheet)

    // Transform transitionend on the sheet unmounts both sheet and scrim.
    const transformEnd = new Event('transitionend', { bubbles: true })
    Object.defineProperty(transformEnd, 'propertyName', { value: 'transform' })
    sheet.dispatchEvent(transformEnd)
    expect(queryByTestId('chat-outline')).toBeNull()
    expect(queryByTestId('chat-outline-scrim')).toBeNull()
  })

  it('reverses smoothly and restores focus when the mobile sheet reopens mid-close', () => {
    vi.useFakeTimers()
    stubPointerMatchMedia(false)
    const [open, setOpen] = createSignal(true)

    const { getByTestId } = render(() => (
      <div>
        <button type="button" data-testid="outside-btn">Outside</button>
        <ChatOutline
          id="outline-reopen"
          open={open()}
          episodes={makeEpisodes()}
          currentSeq={undefined}
          returnPoint={undefined}
          nowMs={now}
          sheet
          labelFor={() => undefined}
          warmLabels={() => {}}
          warmAllPromptLabels={() => {}}
          onJump={() => {}}
          onClose={() => setOpen(false)}
        />
      </div>
    ))

    const sheet = getByTestId('chat-outline')
    setOpen(false)
    getByTestId('outside-btn').focus()
    expect(sheet).toHaveAttribute('data-outline-open', 'false')

    vi.advanceTimersByTime(100)
    setOpen(true)
    expect(sheet).toHaveAttribute('data-outline-open', 'true')
    expect(sheet.hasAttribute('inert')).toBe(false)
    expect(document.activeElement).toBe(getByTestId('chat-outline-filter-input'))

    // Advancing past the original close fallback timer keeps the reopened sheet mounted.
    vi.advanceTimersByTime(500)
    expect(getByTestId('chat-outline')).toBe(sheet)
  })

  it('unmounts immediately on close in desktop panel mode or when reduced motion is preferred', () => {
    const [panelOpen, setPanelOpen] = createSignal(true)
    const panelView = render(() => (
      <ChatOutline
        id="outline-panel"
        open={panelOpen()}
        episodes={makeEpisodes()}
        currentSeq={undefined}
        returnPoint={undefined}
        nowMs={now}
        sheet={false}
        labelFor={() => undefined}
        warmLabels={() => {}}
        warmAllPromptLabels={() => {}}
        onJump={() => {}}
        onClose={() => setPanelOpen(false)}
      />
    ))
    expect(panelView.getByTestId('chat-outline')).toBeInTheDocument()
    setPanelOpen(false)
    expect(panelView.queryByTestId('chat-outline')).toBeNull()
    cleanup()

    reducedMotion.value = true
    const [sheetOpen, setSheetOpen] = createSignal(true)
    const sheetView = render(() => (
      <ChatOutline
        id="outline-sheet-reduced"
        open={sheetOpen()}
        episodes={makeEpisodes()}
        currentSeq={undefined}
        returnPoint={undefined}
        nowMs={now}
        sheet
        labelFor={() => undefined}
        warmLabels={() => {}}
        warmAllPromptLabels={() => {}}
        onJump={() => {}}
        onClose={() => setSheetOpen(false)}
      />
    ))
    expect(sheetView.getByTestId('chat-outline')).toBeInTheDocument()
    setSheetOpen(false)
    expect(sheetView.queryByTestId('chat-outline')).toBeNull()
  })

  it('renders inline Markdown and multi-line Markdown tooltips on episode and entry rows', async () => {
    vi.useFakeTimers()
    _resetMarkdownCache()
    try {
      const labels = new Map<bigint, string>([
        [30n, 'Review **PR** with `vitest`\n\nSecond **line** details\n\n- Check edge case'],
        [35n, 'Subagent **report** for `ChatOutline`\n\n- Verified tooltip'],
        [10n, 'Fix **single-line** `build`'],
      ])
      const view = renderChatOutline({
        labelFor: seq => labels.get(seq),
      })

      const episodeLabels = view.getAllByTestId('chat-outline-episode-label')
      expect(episodeLabels).toHaveLength(2)

      // Multi-line episode row renders first-line inline Markdown and always shows a Markdown tooltip.
      const multiEp = episodeLabels[0]!
      expect(multiEp.textContent).toBe('Review PR with vitest')
      expect(multiEp.querySelector('strong')?.textContent).toBe('PR')
      expect(multiEp.querySelector('code')?.textContent).toBe('vitest')
      stubFitting(multiEp)
      const multiEpTooltip = hoverForTooltip(multiEp)
      expect(multiEpTooltip).not.toBeNull()
      await settleWorkerReplies()
      expect(multiEpTooltip?.querySelector('strong')?.textContent).toBe('PR')
      expect(multiEpTooltip?.querySelector('li')?.textContent).toBe('Check edge case')
      unhoverTooltip(multiEp)

      // Single-line episode row renders inline Markdown and shows its Markdown tooltip only when clipped.
      const singleEp = episodeLabels[1]!
      expect(singleEp.textContent).toBe('Fix single-line build')
      expect(singleEp.querySelector('strong')?.textContent).toBe('single-line')
      expect(singleEp.querySelector('code')?.textContent).toBe('build')
      stubFitting(singleEp)
      expect(hoverForTooltip(singleEp)).toBeNull()
      unhoverTooltip(singleEp)

      stubClipped(singleEp)
      const singleEpTooltip = hoverForTooltip(singleEp)
      expect(singleEpTooltip).not.toBeNull()
      await settleWorkerReplies()
      expect(singleEpTooltip?.querySelector('strong')?.textContent).toBe('single-line')
      expect(singleEpTooltip?.querySelector('code')?.textContent).toBe('build')
      unhoverTooltip(singleEp)

      // Expand the first episode so nested entry rows (report + unresolved turn-end/error) mount.
      fireEvent.click(view.getAllByTestId('chat-outline-episode-toggle')[0]!)
      const entryLabels = view.getAllByTestId('chat-outline-entry-label')
      const reportEntry = entryLabels.find(el => el.textContent === 'Subagent report for ChatOutline')
      expect(reportEntry).toBeDefined()
      expect(reportEntry?.querySelector('strong')?.textContent).toBe('report')
      expect(reportEntry?.querySelector('code')?.textContent).toBe('ChatOutline')
      stubFitting(reportEntry!)
      const reportTooltip = hoverForTooltip(reportEntry!)
      expect(reportTooltip).not.toBeNull()
      await settleWorkerReplies()
      expect(reportTooltip?.querySelector('li')?.textContent).toBe('Verified tooltip')
      unhoverTooltip(reportEntry!)

      // Unresolved entry falls back to its plain landmark label and shows a plain tooltip only when clipped.
      const fallbackEntry = entryLabels.find(el => el.textContent === 'Turn failed')
      expect(fallbackEntry).toBeDefined()
      stubFitting(fallbackEntry!)
      expect(hoverForTooltip(fallbackEntry!)).toBeNull()
      unhoverTooltip(fallbackEntry!)
      stubClipped(fallbackEntry!)
      expect(hoverForTooltip(fallbackEntry!)?.textContent).toBe('Turn failed')
      unhoverTooltip(fallbackEntry!)

      // Startless episode and whitespace-only prompt label fall back to plain text tooltips only when clipped.
      view.unmount()
      const t0 = localMs(2026, 11, 26, 10, 0)
      const edgeEpisodes = buildEpisodes(timelineEntries([
        lm(5, LandmarkKind.TURN_END, t0, MessageCompletion.COMPLETE),
        lm(10, LandmarkKind.USER_MESSAGE, t0 + 60_000),
      ], false), false)
      const edgeView = renderChatOutline({
        episodes: edgeEpisodes,
        labelFor: seq => (seq === 10n
          ? '   \n  '
          : '**should not render**'),
      })
      const edgeLabels = edgeView.getAllByTestId('chat-outline-episode-label')
      expect(edgeLabels.map(el => el.textContent)).toEqual([
        'Your message',
        'Before the first prompt',
      ])
      for (const el of edgeLabels) {
        expect(el.querySelector('strong')).toBeNull()
        stubFitting(el)
        expect(hoverForTooltip(el)).toBeNull()
        unhoverTooltip(el)
        stubClipped(el)
        expect(hoverForTooltip(el)?.textContent).toBe(el.textContent)
        unhoverTooltip(el)
      }
    }
    finally {
      cleanup()
      vi.useRealTimers()
      vi.restoreAllMocks()
    }
  })
})
