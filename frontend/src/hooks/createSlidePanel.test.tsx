import { cleanup, render, screen } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SLIDE_PANEL_DURATION_MS, SLIDE_PANEL_EXIT_BUFFER_MS } from '~/styles/slidePanel'
import { createSlidePanel } from './createSlidePanel'

const reducedMotion = vi.hoisted(() => ({ value: false }))

vi.mock('~/lib/prefersReducedMotion', () => ({
  prefersReducedMotion: () => reducedMotion.value,
}))

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  reducedMotion.value = false
})

function dispatchTransitionEnd(target: Element, propertyName: string) {
  const event = new Event('transitionend', { bubbles: true })
  Object.defineProperty(event, 'propertyName', { value: propertyName })
  target.dispatchEvent(event)
}

function recordOpenAttrFlips(act: () => void): (string | null)[] {
  const observer = new MutationObserver(() => {})
  observer.observe(document.body, {
    subtree: true,
    attributes: true,
    attributeOldValue: true,
    attributeFilter: ['data-open'],
  })
  act()
  const flips = observer.takeRecords().map(record => record.oldValue)
  observer.disconnect()
  return flips
}

function mountPanel(opts: {
  initialOpen?: boolean
  animateExit?: () => boolean
  durationMs?: () => number
} = {}) {
  const [open, setOpen] = createSignal(opts.initialOpen ?? false)
  const [animateExit, setAnimateExit] = createSignal(opts.animateExit?.() ?? true)

  const rendered = render(() => {
    const slide = createSlidePanel({
      open,
      animateExit: opts.animateExit ?? animateExit,
      ...(opts.durationMs
        ? { durationMs: opts.durationMs }
        : {}),
    })
    return (
      <Show when={slide.present()}>
        <div
          ref={slide.panelRef}
          data-testid="slide-panel"
          data-open={slide.isOpen()
            ? 'true'
            : 'false'}
          onTransitionEnd={slide.onTransitionEnd}
        >
          <span data-testid="slide-child">Content</span>
        </div>
      </Show>
    )
  })

  return {
    ...rendered,
    setOpen,
    setAnimateExit,
  }
}

describe('createSlidePanel', () => {
  it('stays unmounted while closed and arms the first slide from false to true on open', () => {
    const { setOpen } = mountPanel()
    expect(screen.queryByTestId('slide-panel')).toBeNull()

    const flips = recordOpenAttrFlips(() => setOpen(true))
    expect(flips).toEqual(['false'])

    const panel = screen.getByTestId('slide-panel')
    expect(panel).toHaveAttribute('data-open', 'true')
    expect(panel.hasAttribute('inert')).toBe(false)
  })

  it('re-arms the first slide after unmounting and reopening', () => {
    const { setOpen } = mountPanel({ initialOpen: true })
    const firstPanel = screen.getByTestId('slide-panel')
    expect(firstPanel).toHaveAttribute('data-open', 'true')

    setOpen(false)
    dispatchTransitionEnd(firstPanel, 'transform')
    expect(screen.queryByTestId('slide-panel')).toBeNull()

    const flips = recordOpenAttrFlips(() => setOpen(true))
    expect(flips).toEqual(['false'])
    expect(screen.getByTestId('slide-panel')).toHaveAttribute('data-open', 'true')
  })

  it('keeps the panel mounted and inert while closing, ignoring non-transform and child transitionend events', () => {
    const { setOpen } = mountPanel({ initialOpen: true })
    const panel = screen.getByTestId('slide-panel')
    const child = screen.getByTestId('slide-child')

    setOpen(false)
    expect(panel).toHaveAttribute('data-open', 'false')
    expect(panel.hasAttribute('inert')).toBe(true)

    dispatchTransitionEnd(panel, 'opacity')
    expect(screen.getByTestId('slide-panel')).toBeInTheDocument()

    dispatchTransitionEnd(child, 'transform')
    expect(screen.getByTestId('slide-panel')).toBeInTheDocument()

    dispatchTransitionEnd(panel, 'transform')
    expect(screen.queryByTestId('slide-panel')).toBeNull()
  })

  it('unmounts via the fallback timer when transitionend never fires', () => {
    vi.useFakeTimers()
    const { setOpen } = mountPanel({ initialOpen: true })

    setOpen(false)
    expect(screen.getByTestId('slide-panel')).toHaveAttribute('data-open', 'false')

    vi.advanceTimersByTime(SLIDE_PANEL_DURATION_MS + SLIDE_PANEL_EXIT_BUFFER_MS - 1)
    expect(screen.getByTestId('slide-panel')).toBeInTheDocument()

    vi.advanceTimersByTime(1)
    expect(screen.queryByTestId('slide-panel')).toBeNull()
  })

  it('cancels the pending unmount and reverses cleanly when reopened mid-close', () => {
    vi.useFakeTimers()
    const { setOpen } = mountPanel({ initialOpen: true })
    const panel = screen.getByTestId('slide-panel')

    setOpen(false)
    expect(panel).toHaveAttribute('data-open', 'false')
    expect(panel.hasAttribute('inert')).toBe(true)

    vi.advanceTimersByTime(SLIDE_PANEL_DURATION_MS / 2)
    setOpen(true)
    expect(panel).toHaveAttribute('data-open', 'true')
    expect(panel.hasAttribute('inert')).toBe(false)

    // Advancing past the original exit timer must not unmount the reopened panel.
    vi.advanceTimersByTime(SLIDE_PANEL_DURATION_MS + SLIDE_PANEL_EXIT_BUFFER_MS + 100)
    expect(screen.getByTestId('slide-panel')).toBe(panel)
  })

  it('unmounts immediately when reduced motion is preferred or duration is zero', () => {
    reducedMotion.value = true
    const first = mountPanel({ initialOpen: true })
    expect(screen.getByTestId('slide-panel')).toBeInTheDocument()
    first.setOpen(false)
    expect(screen.queryByTestId('slide-panel')).toBeNull()
    cleanup()

    reducedMotion.value = false
    const second = mountPanel({
      initialOpen: true,
      durationMs: () => 0,
    })
    expect(screen.getByTestId('slide-panel')).toBeInTheDocument()
    second.setOpen(false)
    expect(screen.queryByTestId('slide-panel')).toBeNull()
  })

  it('unmounts immediately when animateExit is false or flips false mid-close', () => {
    const { setOpen, setAnimateExit } = mountPanel({ initialOpen: true })
    expect(screen.getByTestId('slide-panel')).toBeInTheDocument()

    setOpen(false)
    expect(screen.getByTestId('slide-panel')).toHaveAttribute('data-open', 'false')

    setAnimateExit(false)
    expect(screen.queryByTestId('slide-panel')).toBeNull()
  })
})
