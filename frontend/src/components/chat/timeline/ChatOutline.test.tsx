import type { Episode } from './episodes'
import type { Landmark } from '~/stores/chatLandmarks'
import { cleanup, fireEvent, render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { LandmarkKind, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { ChatOutline } from './ChatOutline'
import { buildEpisodes } from './episodes'
import { timelineEntries } from './landmark'
import { formatLandmarkDay } from './landmarkTime'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function localMs(year: number, month: number, day: number, hour: number, minute: number): number {
  return new Date(year, month - 1, day, hour, minute, 0, 0).getTime()
}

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

describe('ChatOutline', () => {
  const now = localMs(2026, 11, 26, 14, 0)

  it('lists one row per episode with label and second line, omitting zero counts and writing "2 errors"', () => {
    const episodes = makeEpisodes()
    const labels = new Map<bigint, string>([
      [10n, 'Fix the build'],
      [30n, 'Review PR'],
    ])

    const { getAllByTestId } = render(() => (
      <ChatOutline
        id="outline-1"
        episodes={episodes}
        currentSeq={undefined}
        returnPoint={undefined}
        nowMs={now}
        sheet={false}
        labelFor={seq => labels.get(seq)}
        warmLabels={() => {}}
        warmAllPromptLabels={() => {}}
        onJump={() => {}}
        onClose={() => {}}
      />
    ))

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
    const episodes = makeEpisodes()
    const { getAllByTestId } = render(() => (
      <ChatOutline
        id="outline-1"
        episodes={episodes}
        currentSeq={undefined}
        returnPoint={undefined}
        nowMs={now}
        sheet={false}
        labelFor={() => ''}
        warmLabels={() => {}}
        warmAllPromptLabels={() => {}}
        onJump={() => {}}
        onClose={() => {}}
      />
    ))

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

    const { getByTestId } = render(() => (
      <ChatOutline
        id="outline-1"
        episodes={episodes}
        currentSeq={undefined}
        returnPoint={undefined}
        nowMs={now}
        sheet={false}
        labelFor={() => undefined}
        warmLabels={() => {}}
        warmAllPromptLabels={() => {}}
        onJump={onJump}
        onClose={() => {}}
      />
    ))

    const ep = getByTestId('chat-outline-episode')
    expect(ep.textContent).toContain('Before the first prompt')
    fireEvent.click(ep)
    expect(onJump).toHaveBeenCalledWith(5n)
  })

  it('jumps to the prompt seq on episode click, expands entries on chevron click, and jumps on entry click', () => {
    const episodes = makeEpisodes()
    const onJump = vi.fn()

    const { getAllByTestId, getByText, queryAllByTestId } = render(() => (
      <ChatOutline
        id="outline-1"
        episodes={episodes}
        currentSeq={undefined}
        returnPoint={undefined}
        nowMs={now}
        sheet={false}
        labelFor={() => undefined}
        warmLabels={() => {}}
        warmAllPromptLabels={() => {}}
        onJump={onJump}
        onClose={() => {}}
      />
    ))

    expect(queryAllByTestId('chat-outline-entry')).toHaveLength(0)
    expect(getByText('2 prompts')).toBeTruthy()

    fireEvent.click(getAllByTestId('chat-outline-episode')[1]!)
    expect(onJump).toHaveBeenCalledWith(10n)

    fireEvent.click(getAllByTestId('chat-outline-episode-toggle')[1]!)
    const entries = getAllByTestId('chat-outline-entry')
    expect(entries.length).toBe(3)
    expect(entries.map(el => el.dataset.seq)).toEqual(['20', '14', '12'])
    // Expanding an episode keeps the prompt counter steady instead of counting nested entries.
    expect(getByText('2 prompts')).toBeTruthy()
    fireEvent.click(entries[0]!)
    expect(onJump).toHaveBeenCalledWith(20n)
  })

  it('filters by Needs you (attention lane only) and Errors (no interrupted turn) in descending order', () => {
    const episodes = makeEpisodes()
    const { getByRole, getByText, getAllByTestId } = render(() => (
      <ChatOutline
        id="outline-1"
        episodes={episodes}
        currentSeq={undefined}
        returnPoint={undefined}
        nowMs={now}
        sheet={false}
        labelFor={() => undefined}
        warmLabels={() => {}}
        warmAllPromptLabels={() => {}}
        onJump={() => {}}
        onClose={() => {}}
      />
    ))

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
    const episodes = makeEpisodes()
    const [labels, setLabels] = createSignal(new Map<bigint, string>([
      [10n, 'Deploy backend'],
    ]))
    const warmAllPromptLabels = vi.fn()

    const { getByTestId, queryAllByTestId } = render(() => (
      <ChatOutline
        id="outline-1"
        episodes={episodes}
        currentSeq={undefined}
        returnPoint={undefined}
        nowMs={now}
        sheet={false}
        labelFor={seq => labels().get(seq)}
        warmLabels={() => {}}
        warmAllPromptLabels={warmAllPromptLabels}
        onJump={() => {}}
        onClose={() => {}}
      />
    ))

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
    const episodes = makeEpisodes()
    const { getByTestId, getAllByTestId } = render(() => (
      <ChatOutline
        id="outline-1"
        episodes={episodes}
        currentSeq={35n}
        returnPoint={{
          seq: 25n,
          atMs: localMs(2026, 11, 26, 10, 5),
        }}
        nowMs={now}
        sheet={true}
        labelFor={() => undefined}
        warmLabels={() => {}}
        warmAllPromptLabels={() => {}}
        onJump={() => {}}
        onClose={() => {}}
      />
    ))

    expect(getByTestId('chat-outline').dataset.layout).toBe('sheet')
    const epRows = getAllByTestId('chat-outline-episode')
    expect(epRows[0]!.dataset.current).toBe('true')
    expect(epRows[1]!.dataset.current).toBeUndefined()
    const since = getByTestId('chat-outline-since')
    expect(since.textContent).toContain('New since 10:05')
    expect(since.textContent).toContain('2 turns')
  })

  it('calls onClose on Escape inside the outline and focuses the filter input on mount', () => {
    const episodes = makeEpisodes()
    const onClose = vi.fn()
    const { getByTestId } = render(() => (
      <ChatOutline
        id="outline-1"
        episodes={episodes}
        currentSeq={undefined}
        returnPoint={undefined}
        nowMs={now}
        sheet={false}
        labelFor={() => undefined}
        warmLabels={() => {}}
        warmAllPromptLabels={() => {}}
        onJump={() => {}}
        onClose={onClose}
      />
    ))

    const input = getByTestId('chat-outline-filter-input')
    expect(document.activeElement).toBe(input)
    fireEvent.keyDown(input, { key: 'Escape' })
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('focuses the sheet region without auto-focusing search on touch devices and closes when clicking the scrim', () => {
    vi.stubGlobal('matchMedia', vi.fn((query: string) => ({
      matches: query === '(pointer: coarse)',
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })))

    const episodes = makeEpisodes()
    const onClose = vi.fn()
    const { getByTestId } = render(() => (
      <ChatOutline
        id="outline-1"
        episodes={episodes}
        currentSeq={undefined}
        returnPoint={undefined}
        nowMs={now}
        sheet={true}
        labelFor={() => undefined}
        warmLabels={() => {}}
        warmAllPromptLabels={() => {}}
        onJump={() => {}}
        onClose={onClose}
      />
    ))

    const sheet = getByTestId('chat-outline')
    const input = getByTestId('chat-outline-filter-input')
    expect(document.activeElement).toBe(sheet)
    expect(document.activeElement).not.toBe(input)

    fireEvent.click(getByTestId('chat-outline-scrim'))
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('auto-focuses the filter input in sheet layout on narrow desktop viewports with a fine pointer', () => {
    vi.stubGlobal('matchMedia', vi.fn((query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })))

    const episodes = makeEpisodes()
    const { getByTestId } = render(() => (
      <ChatOutline
        id="outline-1"
        episodes={episodes}
        currentSeq={undefined}
        returnPoint={undefined}
        nowMs={now}
        sheet={true}
        labelFor={() => undefined}
        warmLabels={() => {}}
        warmAllPromptLabels={() => {}}
        onJump={() => {}}
        onClose={() => {}}
      />
    ))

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

    const episodes = makeEpisodes()
    const warmLabels = vi.fn()
    render(() => (
      <ChatOutline
        id="outline-1"
        episodes={episodes}
        currentSeq={undefined}
        returnPoint={undefined}
        nowMs={now}
        sheet={false}
        labelFor={() => undefined}
        warmLabels={warmLabels}
        warmAllPromptLabels={() => {}}
        onJump={() => {}}
        onClose={() => {}}
      />
    ))

    expect(observed).toHaveLength(2)
    callback(
      observed.map(target => ({ target, isIntersecting: true } as IntersectionObserverEntry)),
      {} as IntersectionObserver,
    )
    expect(warmLabels).toHaveBeenCalledTimes(1)
    expect(warmLabels).toHaveBeenCalledWith([30n, 10n])
  })

  it('draws no date line when every row falls on the same local day', () => {
    const episodes = makeEpisodes()
    const { queryAllByTestId } = render(() => (
      <ChatOutline
        id="outline-1"
        episodes={episodes}
        currentSeq={undefined}
        returnPoint={undefined}
        nowMs={now}
        sheet={false}
        labelFor={() => undefined}
        warmLabels={() => {}}
        warmAllPromptLabels={() => {}}
        onJump={() => {}}
        onClose={() => {}}
      />
    ))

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

    const { getByRole, getAllByTestId } = render(() => (
      <ChatOutline
        id="outline-1"
        episodes={episodes}
        currentSeq={undefined}
        returnPoint={undefined}
        nowMs={day3Morning}
        sheet={false}
        labelFor={() => undefined}
        warmLabels={() => {}}
        warmAllPromptLabels={() => {}}
        onJump={() => {}}
        onClose={() => {}}
      />
    ))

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
    const { getAllByTestId } = render(() => (
      <ChatOutline
        id="outline-1"
        episodes={episodes()}
        currentSeq={undefined}
        returnPoint={undefined}
        nowMs={now}
        sheet={false}
        labelFor={() => undefined}
        warmLabels={() => {}}
        warmAllPromptLabels={() => {}}
        onJump={() => {}}
        onClose={() => {}}
      />
    ))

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
    const episodes = makeEpisodes()
    const onClose = vi.fn()
    const { getByTestId, getByText } = render(() => (
      <div>
        <button type="button" data-testid="outside-btn">Outside</button>
        <ChatOutline
          id="outline-1"
          episodes={episodes}
          currentSeq={undefined}
          returnPoint={undefined}
          nowMs={now}
          sheet={false}
          labelFor={() => undefined}
          warmLabels={() => {}}
          warmAllPromptLabels={() => {}}
          onJump={() => {}}
          onClose={onClose}
        />
      </div>
    ))

    // Pressing inside the outline (on non-focusable header text or interactive controls) stays open.
    fireEvent.pointerDown(getByText('Outline'))
    fireEvent.pointerDown(getByTestId('chat-outline-filter-input'))
    expect(onClose).not.toHaveBeenCalled()

    // Pressing outside dismisses without restoring focus to the toggle button.
    fireEvent.pointerDown(getByTestId('outside-btn'))
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenCalledWith({ restoreFocus: false })
  })

  it('dismisses when focus moves outside the outline while staying open for internal focus changes', () => {
    const episodes = makeEpisodes()
    const onClose = vi.fn()
    const { getByTestId, getAllByTestId } = render(() => (
      <div>
        <button type="button" data-testid="outside-btn">Outside</button>
        <ChatOutline
          id="outline-1"
          episodes={episodes}
          currentSeq={undefined}
          returnPoint={undefined}
          nowMs={now}
          sheet={false}
          labelFor={() => undefined}
          warmLabels={() => {}}
          warmAllPromptLabels={() => {}}
          onJump={() => {}}
          onClose={onClose}
        />
      </div>
    ))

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
    const episodes = makeEpisodes()
    const onClose = vi.fn()
    const { getByTestId } = render(() => (
      <ChatOutline
        id="outline-1"
        episodes={episodes}
        currentSeq={undefined}
        returnPoint={undefined}
        nowMs={now}
        sheet={false}
        labelFor={() => undefined}
        warmLabels={() => {}}
        warmAllPromptLabels={() => {}}
        onJump={() => {}}
        onClose={onClose}
      />
    ))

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
    const episodes = makeEpisodes()
    const onClose = vi.fn()
    const { getByTestId } = render(() => (
      <ChatOutline
        id="outline-1"
        episodes={episodes}
        currentSeq={undefined}
        returnPoint={undefined}
        nowMs={now}
        sheet={false}
        labelFor={() => undefined}
        warmLabels={() => {}}
        warmAllPromptLabels={() => {}}
        onJump={() => {}}
        onClose={onClose}
      />
    ))

    const input = getByTestId('chat-outline-filter-input')
    fireEvent.keyDown(input, { key: 'Tab', ctrlKey: true })
    fireEvent.focusOut(input, { relatedTarget: null })
    fireEvent.keyDown(input, { key: 'Tab', altKey: true })
    fireEvent.focusOut(input, { relatedTarget: null })
    fireEvent.keyDown(input, { key: 'Tab', metaKey: true })
    fireEvent.focusOut(input, { relatedTarget: null })
    expect(onClose).not.toHaveBeenCalled()
  })

  it('defers primary pointerdown on triggerEl to its click handler while dismissing drag-off, secondary press, and keyboard focus', async () => {
    const episodes = makeEpisodes()
    const onClose = vi.fn()
    let triggerEl: HTMLButtonElement | undefined
    const { getByTestId } = render(() => (
      <div>
        <button ref={(el) => { triggerEl = el }} type="button" data-testid="trigger-btn">
          <span>Toggle</span>
        </button>
        <div data-testid="outside-area">Outside</div>
        <ChatOutline
          id="outline-1"
          episodes={episodes}
          currentSeq={undefined}
          returnPoint={undefined}
          nowMs={now}
          sheet={false}
          triggerEl={() => triggerEl}
          labelFor={() => undefined}
          warmLabels={() => {}}
          warmAllPromptLabels={() => {}}
          onJump={() => {}}
          onClose={onClose}
        />
      </div>
    ))

    const trigger = getByTestId('trigger-btn')
    const triggerChild = trigger.querySelector('span')!
    const outside = getByTestId('outside-area')

    // Primary press on trigger (including a child span) and the resulting focus do not dismiss before click runs.
    fireEvent.pointerDown(triggerChild, { button: 0, pointerId: 1 })
    trigger.focus()
    // Releasing an unrelated secondary pointer does not end the trigger press.
    fireEvent.pointerUp(outside, { pointerId: 2 })
    expect(onClose).not.toHaveBeenCalled()

    // Dragging off the trigger before releasing dismisses because no click fires on the trigger.
    fireEvent.pointerUp(outside, { pointerId: 1 })
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenLastCalledWith({ restoreFocus: false })

    // Releasing on the trigger without a click clears the suppression on the next task and dismisses outside focus.
    onClose.mockClear()
    getByTestId('chat-outline-filter-input').focus()
    fireEvent.pointerDown(trigger, { button: 0 })
    trigger.focus()
    fireEvent.pointerUp(trigger)
    expect(onClose).not.toHaveBeenCalled()
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenLastCalledWith({ restoreFocus: false })

    // Pointer cancel clears the suppression and dismisses if focus moved onto the trigger.
    onClose.mockClear()
    getByTestId('chat-outline-filter-input').focus()
    fireEvent.pointerDown(trigger, { button: 0 })
    trigger.focus()
    fireEvent.pointerCancel(trigger)
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenLastCalledWith({ restoreFocus: false })

    // Secondary-button or Ctrl-click press on the trigger dismisses immediately because no click runs.
    onClose.mockClear()
    getByTestId('chat-outline-filter-input').focus()
    fireEvent.pointerDown(trigger, { button: 2 })
    expect(onClose).toHaveBeenCalledTimes(1)
    fireEvent.pointerDown(trigger, { button: 0, ctrlKey: true })
    expect(onClose).toHaveBeenCalledTimes(2)

    // Keyboard focus onto the trigger without a pointer press dismisses immediately.
    onClose.mockClear()
    getByTestId('chat-outline-filter-input').focus()
    trigger.focus()
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenLastCalledWith({ restoreFocus: false })
  })

  it('closes once on sheet scrim click and dismisses when clicking or focusing outside the sheet scrim', () => {
    const episodes = makeEpisodes()
    const onClose = vi.fn()
    const { getByTestId } = render(() => (
      <div>
        <button type="button" data-testid="outside-sheet-btn">Composer</button>
        <ChatOutline
          id="outline-1"
          episodes={episodes}
          currentSeq={undefined}
          returnPoint={undefined}
          nowMs={now}
          sheet={true}
          labelFor={() => undefined}
          warmLabels={() => {}}
          warmAllPromptLabels={() => {}}
          onJump={() => {}}
          onClose={onClose}
        />
      </div>
    ))

    // Pressing and clicking the scrim fires onClose once via the scrim click handler.
    const scrim = getByTestId('chat-outline-scrim')
    fireEvent.pointerDown(scrim)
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

  it('dismisses even when an outside pointerdown listener stops propagation and cleans up listeners on unmount', () => {
    const episodes = makeEpisodes()
    const onClose = vi.fn()
    const { getByTestId, unmount } = render(() => (
      <div>
        <button
          type="button"
          data-testid="greedy-outside-btn"
          onPointerDown={e => e.stopPropagation()}
        >
          Greedy
        </button>
        <ChatOutline
          id="outline-1"
          episodes={episodes}
          currentSeq={undefined}
          returnPoint={undefined}
          nowMs={now}
          sheet={false}
          labelFor={() => undefined}
          warmLabels={() => {}}
          warmAllPromptLabels={() => {}}
          onJump={() => {}}
          onClose={onClose}
        />
      </div>
    ))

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
})
