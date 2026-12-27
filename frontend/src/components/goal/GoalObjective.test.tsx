import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerFile } from '~/api/workerRpc'
import { MARKDOWN_LINK_ICON_ATTRIBUTE } from '~/components/chat/markdownLinkIcons'
import { MarkdownLocalLinkProvider } from '~/components/chat/markdownLocalLinks'
import { dismissActiveTooltip, SHOW_DELAY_MS } from '~/components/common/Tooltip'
import { FileInfoSchema, ReadFileResponseSchema, StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { LOCAL_LINK_ATTRIBUTE, LOCAL_LINKS_ACTIVE_ATTRIBUTE } from '~/lib/localLinks'
import { _resetLocalMarkdownImageCacheForTest } from '~/lib/localMarkdownImages'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { pngBase64 } from '~/test-support/pngFixture'
import { installControllableResizeObserver, triggerResizeObserversSync } from '~/test-support/resizeObserverStub'
import { GoalObjective } from './GoalObjective'
import * as styles from './GoalObjective.css'

/**
 * jsdom lays nothing out, so `scrollHeight` and `clientHeight` are both zero and
 * the box can never report that it hides anything. This states the layout the
 * component reads, which is the only input its decision has.
 */
function statesLayout(box: HTMLElement, contentPx: number, boxPx: number) {
  Object.defineProperty(box, 'scrollHeight', { value: contentPx, configurable: true })
  Object.defineProperty(box, 'clientHeight', { value: boxPx, configurable: true })
}

const HOVER_DELAY_MS = 700

describe('GoalObjective', () => {
  beforeEach(() => {
    installControllableResizeObserver()
  })

  // The whole point of the change: a goal is markdown, so the card shows what
  // the markup MEANS rather than its asterisks.
  it('renders the objective as markdown', async () => {
    const { getByTestId } = render(() => <GoalObjective objective="ship the **auth refactor**" />)
    await settleWorkerReplies()
    const box = getByTestId('goal-objective')
    expect(box.querySelector('strong')?.textContent).toBe('auth refactor')
    expect(box.textContent).not.toContain('**')
  })

  it('clamps the objective until the reader opens it', () => {
    const { getByTestId } = render(() => <GoalObjective objective="a goal" />)
    expect(getByTestId('goal-objective').classList.contains(styles.bodyClamped)).toBe(true)
  })

  /**
   * A goal that fits gets no disclosure and no fade. The clamp is still on --
   * it is what caps a later, longer goal -- but nothing is hidden,
   * so a fade there would dim a line the reader can see in full.
   */
  it('offers no disclosure and no fade while the objective fits', () => {
    const { getByTestId, queryByTestId } = render(() => <GoalObjective objective="a short goal" />)
    const box = getByTestId('goal-objective')
    statesLayout(box, 40, 40)
    triggerResizeObserversSync()
    expect(queryByTestId('goal-objective-toggle')).toBeNull()
    expect(box.classList.contains(styles.bodyFaded)).toBe(false)
  })

  it('offers the disclosure and fades the last line once the box hides something', () => {
    const { getByTestId } = render(() => <GoalObjective objective="a long goal" />)
    const box = getByTestId('goal-objective')
    statesLayout(box, 200, 84)
    triggerResizeObserversSync()
    expect(getByTestId('goal-objective-toggle').textContent).toBe('Show More')
    expect(box.classList.contains(styles.bodyFaded)).toBe(true)
  })

  /**
   * A disclosure states whether it is open, and what it opens.
   *
   * Without them a screen reader announces "Show more, button" with no state,
   * and activating it announces nothing at all -- the changed label is the only
   * signal, and a virtual-cursor reader who moved on never receives it.
   */
  it('states its open state and the block it controls', () => {
    const { getByTestId } = render(() => <GoalObjective objective="a long goal" />)
    const box = getByTestId('goal-objective')
    statesLayout(box, 200, 84)
    triggerResizeObserversSync()

    const toggle = getByTestId('goal-objective-toggle')
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(toggle.getAttribute('aria-controls')).toBe(box.id)
    expect(box.id).not.toBe('')

    fireEvent.click(toggle)

    expect(toggle.getAttribute('aria-expanded')).toBe('true')
  })

  /**
   * The measurement runs only while the box is clamped, and its answer has to
   * survive the expansion. An expanded box hides nothing, so a live measurement
   * would answer "no" and take away the only control that clamps it again.
   */
  it('keeps the disclosure after expanding, so the box can be clamped again', () => {
    const { getByTestId } = render(() => <GoalObjective objective="a long goal" />)
    const box = getByTestId('goal-objective')
    statesLayout(box, 200, 84)
    triggerResizeObserversSync()

    fireEvent.click(getByTestId('goal-objective-toggle'))
    // The expanded box now reports its full height, as a real one would.
    statesLayout(box, 200, 200)
    triggerResizeObserversSync()

    expect(box.classList.contains(styles.bodyClamped)).toBe(false)
    expect(box.classList.contains(styles.bodyFaded)).toBe(false)
    const toggle = getByTestId('goal-objective-toggle')
    expect(toggle.textContent).toBe('Show Less')

    fireEvent.click(toggle)
    expect(box.classList.contains(styles.bodyClamped)).toBe(true)
  })

  // An expansion belongs to the text the reader opened, not to the one that
  // replaced it.
  it('collapses again when the objective changes', () => {
    const [objective, setObjective] = createSignal('a long goal')
    const { getByTestId } = render(() => <GoalObjective objective={objective()} />)
    const box = getByTestId('goal-objective')
    statesLayout(box, 200, 84)
    triggerResizeObserversSync()
    fireEvent.click(getByTestId('goal-objective-toggle'))
    expect(box.classList.contains(styles.bodyClamped)).toBe(false)

    setObjective('a different long goal')
    expect(box.classList.contains(styles.bodyClamped)).toBe(true)
  })

  describe('the hover tooltip', () => {
    beforeEach(() => {
      vi.useFakeTimers()
      // A SPY, not an assignment. `~/vitest.setup.ts` installs a working
      // `showPopover` that sets `data-popover-open`, and a bare assignment
      // replaces it with a no-op that `vi.restoreAllMocks()` cannot undo -- so
      // every later case in this file would find `:popover-open` false forever.
      vi.spyOn(HTMLElement.prototype, 'showPopover').mockImplementation(() => {})
    })
    afterEach(() => {
      dismissActiveTooltip()
      vi.useRealTimers()
      vi.restoreAllMocks()
    })

    it('shows the whole objective as markdown once the box hides something', async () => {
      const { getByTestId } = render(() => <GoalObjective objective="a long **goal**" />)
      await settleWorkerReplies()
      const box = getByTestId('goal-objective')
      statesLayout(box, 200, 84)
      triggerResizeObserversSync()

      fireEvent.mouseEnter(box)
      vi.advanceTimersByTime(HOVER_DELAY_MS)

      const tip = screen.getByRole('tooltip', { hidden: true })
      expect(tip.querySelector('strong')?.textContent).toBe('goal')
    })

    /**
     * `Tooltip` resolves `content` eagerly, in a memo, so the objective's
     * markdown must not be built for a card that hides nothing -- and two cards
     * can be on screen at once.
     */
    it('stays silent while the objective fits', () => {
      const { getByTestId } = render(() => <GoalObjective objective="a short goal" />)
      const box = getByTestId('goal-objective')
      statesLayout(box, 40, 40)
      triggerResizeObserversSync()

      fireEvent.mouseEnter(box)
      vi.advanceTimersByTime(HOVER_DELAY_MS)

      expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    })

    // Expanded, the card already shows every line. A tooltip repeating them
    // would cover the text the reader just opened.
    it('stays silent once the reader expands the objective', () => {
      const { getByTestId } = render(() => <GoalObjective objective="a long goal" />)
      const box = getByTestId('goal-objective')
      statesLayout(box, 200, 84)
      triggerResizeObserversSync()
      fireEvent.click(getByTestId('goal-objective-toggle'))

      fireEvent.mouseEnter(box)
      vi.advanceTimersByTime(HOVER_DELAY_MS)

      expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    })

    it('keeps local links interactive in the main objective while opting the overflow hover tooltip out', async () => {
      const onActivate = vi.fn()
      const { getByTestId } = render(() => (
        <MarkdownLocalLinkProvider
          value={{
            workerId: 'w-1',
            baseDir: '/repo',
            workingDir: '/repo',
            homeDir: '/home/alice',
            flavor: 'posix',
            onActivate,
          }}
        >
          <GoalObjective objective="review [design doc](./docs/design.md) thoroughly" />
        </MarkdownLocalLinkProvider>
      ))
      await settleWorkerReplies()

      const box = getByTestId('goal-objective')
      const mainLink = box.querySelector(`[${LOCAL_LINK_ATTRIBUTE}="./docs/design.md"]`) as HTMLElement
      expect(box.querySelector(`[${LOCAL_LINKS_ACTIVE_ATTRIBUTE}]`)).not.toBeNull()
      expect(mainLink.getAttribute('role')).toBe('button')
      expect(mainLink.getAttribute('tabindex')).toBe('0')
      expect(mainLink.querySelector(`[${MARKDOWN_LINK_ICON_ATTRIBUTE}="file"]`)).not.toBeNull()

      statesLayout(box, 200, 84)
      triggerResizeObserversSync()

      fireEvent.mouseEnter(box)
      vi.advanceTimersByTime(HOVER_DELAY_MS)
      await settleWorkerReplies()

      const tip = screen.getByRole('tooltip', { hidden: true })
      expect(tip.querySelector(`[${LOCAL_LINKS_ACTIVE_ATTRIBUTE}]`)).toBeNull()
      const tipLink = tip.querySelector(`[${LOCAL_LINK_ATTRIBUTE}="./docs/design.md"]`) as HTMLElement
      expect(tipLink).not.toBeNull()
      expect(tipLink.getAttribute('role')).toBeNull()
      expect(tipLink.getAttribute('tabindex')).toBeNull()
      expect(tipLink.querySelector(`[${MARKDOWN_LINK_ICON_ATTRIBUTE}]`)).toBeNull()
    })

    it('suppresses inner remote link tooltips while clamped or inside the overflow tooltip, and restores them when expanded', async () => {
      const { getByTestId } = render(() => (
        <GoalObjective objective="review [spec](https://example.com/spec) thoroughly" />
      ))
      await settleWorkerReplies()

      const box = getByTestId('goal-objective')
      const mainAnchor = box.querySelector('a[href="https://example.com/spec"]') as HTMLAnchorElement
      expect(mainAnchor).not.toBeNull()
      expect(mainAnchor.querySelector(`[${MARKDOWN_LINK_ICON_ATTRIBUTE}="remote"]`)).not.toBeNull()

      statesLayout(box, 200, 84)
      triggerResizeObserversSync()

      // Hovering the remote link inside the clamped objective must not open a competing URL tooltip.
      mainAnchor.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: box }))
      vi.advanceTimersByTime(SHOW_DELAY_MS + 100)
      expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

      // Opening the overflow tooltip and focusing the remote link inside it must not dismiss the tooltip.
      fireEvent.mouseEnter(box)
      vi.advanceTimersByTime(HOVER_DELAY_MS)
      await settleWorkerReplies()
      const tip = screen.getByRole('tooltip', { hidden: true })
      const tipAnchor = tip.querySelector('a[href="https://example.com/spec"]') as HTMLAnchorElement
      expect(tipAnchor).not.toBeNull()
      fireEvent.focusIn(tipAnchor)
      vi.advanceTimersByTime(SHOW_DELAY_MS + 100)
      expect(screen.getByRole('tooltip', { hidden: true })).toBe(tip)

      // Expanding removes the outer overflow tooltip and re-enables remote link tooltips on the objective.
      fireEvent.click(getByTestId('goal-objective-toggle'))
      expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
      mainAnchor.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: box }))
      vi.advanceTimersByTime(SHOW_DELAY_MS)
      expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/spec')
    })

    it('renders Mermaid and Carousel objectives nonInteractive without toolbars inside the hover tooltip', async () => {
      const objective = [
        '```mermaid',
        'flowchart LR',
        '  GoalA --> GoalB',
        '```',
        '',
        '````carousel',
        'Slide 1',
        '<!-- slide -->',
        'Slide 2',
        '````',
      ].join('\n')
      const { getByTestId } = render(() => <GoalObjective objective={objective} />)
      await settleWorkerReplies()

      const box = getByTestId('goal-objective')
      statesLayout(box, 200, 84)
      triggerResizeObserversSync()

      fireEvent.mouseEnter(box)
      vi.advanceTimersByTime(HOVER_DELAY_MS)
      await settleWorkerReplies()

      const tip = screen.getByRole('tooltip', { hidden: true })
      expect(tip.querySelector('[data-mermaid-card]')).not.toBeNull()
      expect(tip.querySelector('[data-carousel-block]')).not.toBeNull()
      expect(tip.querySelectorAll('button')).toHaveLength(0)
      expect(tip.querySelector('[role="radiogroup"]')).toBeNull()
    })
  })

  it('revalidates overwritten local Markdown images when the objective changes', async () => {
    _resetLocalMarkdownImageCacheForTest()
    const bytesV1 = Uint8Array.from(atob(pngBase64(16, 16)), ch => ch.charCodeAt(0))
    const bytesV2 = Uint8Array.from(atob(pngBase64(40, 20)), ch => ch.charCodeAt(0))
    let current = {
      bytes: bytesV1,
      modTime: '2026-12-27T13:00:00.000000000Z',
    }
    let nextUrl = 0
    vi.spyOn(URL, 'createObjectURL').mockImplementation(() => `blob:goal-img-${++nextUrl}`)
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const readFileSpy = vi.spyOn(workerFile, 'readFile').mockImplementation(async (_workerId, req) =>
      create(ReadFileResponseSchema, {
        path: req.path ?? '/repo/chart.png',
        content: current.bytes,
        totalSize: BigInt(current.bytes.length),
        modTime: current.modTime,
      }),
    )
    const statFileSpy = vi.spyOn(workerFile, 'statFile').mockImplementation(async (_workerId, req) =>
      create(StatFileResponseSchema, {
        info: create(FileInfoSchema, {
          name: 'chart.png',
          path: req.path ?? '/repo/chart.png',
          size: BigInt(current.bytes.length),
          modTime: current.modTime,
        }),
        canonicalPath: req.path ?? '/repo/chart.png',
      }),
    )

    const [objective, setObjective] = createSignal('Goal v1 ![Chart](./chart.png)')
    try {
      const { container } = render(() => (
        <MarkdownLocalLinkProvider
          value={{
            workerId: 'w-1',
            baseDir: '/repo',
            workingDir: '/repo',
            homeDir: '/home/alice',
            flavor: 'posix',
            onActivate: () => {},
          }}
        >
          <GoalObjective objective={objective()} />
        </MarkdownLocalLinkProvider>
      ))
      await settleWorkerReplies()

      await waitFor(() => expect(container.querySelector('img')?.getAttribute('src')).toBe('blob:goal-img-1'))
      expect(readFileSpy).toHaveBeenCalledTimes(1)
      expect(statFileSpy).toHaveBeenCalledTimes(0)

      current = {
        bytes: bytesV2,
        modTime: '2026-12-27T13:01:00.000000000Z',
      }
      setObjective('Goal v2 ![Chart](./chart.png)')
      await settleWorkerReplies()

      await waitFor(() => expect(container.querySelector('img')?.getAttribute('src')).toBe('blob:goal-img-2'))
      expect(statFileSpy).toHaveBeenCalledTimes(1)
      expect(readFileSpy).toHaveBeenCalledTimes(2)
    }
    finally {
      _resetLocalMarkdownImageCacheForTest()
      vi.restoreAllMocks()
    }
  })
})
