import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SHOW_DELAY_MS } from '~/components/common/Tooltip'
import { formatLocalDateTime, WIDEST_COMPACT_AGE } from '~/lib/dateFormat'
import { RelativeTime, RelativeTimeAgo } from './RelativeTime'

describe('RelativeTime', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-05-01T12:00:00Z'))
  })

  afterEach(() => {
    cleanup()
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  function iso(secondsAgo: number): string {
    return new Date(Date.now() - secondsAgo * 1000).toISOString()
  }

  it('renders the compact elapsed time', () => {
    render(() => <RelativeTime timestamp={iso(90)} />)
    expect(screen.getByText(/1m/)).toBeTruthy()
  })

  it('renders nothing for an empty or unparseable timestamp', () => {
    const { container } = render(() => <RelativeTime timestamp="" />)
    expect(container.textContent?.trim()).toBe('')
    const bad = render(() => <RelativeTime timestamp="not a date" />)
    expect(bad.container.textContent?.trim()).toBe('')
  })

  it.each([
    '',
    'bad date',
    Number.NaN,
    Number.POSITIVE_INFINITY,
    Number.MAX_VALUE,
  ])('renders only the fallback for invalid input "%s"', (timestamp) => {
    const { container } = render(() => <RelativeTime timestamp={timestamp} steadyWidth suffix=" ago" fallback="—" />)
    expect(container.textContent).toBe('—')
    expect(container.children).toHaveLength(0)
  })

  it('shows the tooltip of the caller in place of the date', () => {
    render(() => <RelativeTime timestamp={iso(90)} tooltip="Written on May 1, 2026." />)
    fireEvent.mouseEnter(screen.getByText(/1m/))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true }).textContent).toBe('Written on May 1, 2026.')
  })

  it('updates the clock face and local tooltip when the hour changes', () => {
    const nine = new Date(2026, 4, 1, 9).toISOString()
    const ten = new Date(2026, 4, 1, 10).toISOString()
    const [timestamp, setTimestamp] = createSignal(nine)
    const { container } = render(() => <RelativeTime timestamp={timestamp()} fallback="—" />)
    const face = () => container.querySelector('svg')!
    const first = face().innerHTML
    setTimestamp(ten)
    const fresh = render(() => <RelativeTime timestamp={ten} />)
    expect(face().innerHTML).not.toBe(first)
    expect(face().innerHTML).toBe(fresh.container.querySelector('svg')!.innerHTML)
    fireEvent.mouseEnter(face().parentElement!)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true }).textContent).toBe(formatLocalDateTime(new Date(ten)))
    setTimestamp('')
    expect(container.textContent).toBe('—')
    setTimestamp(nine)
    expect(face().innerHTML).toBe(first)
  })

  it('appends " ago" in the RelativeTimeAgo form', () => {
    const { container } = render(() => <RelativeTimeAgo timestamp={iso(120)} />)
    expect(container.textContent).toContain('2m')
    expect(container.textContent).toContain('ago')
  })

  /**
   * The refresh runs on ONE shared interval rather than one per instance, so
   * this pins that every mounted instance still updates from it.
   */
  it('refreshes ISO and millisecond timestamps from the same tick', () => {
    // Hoisted, NOT inlined into the JSX: Solid compiles a call expression in a
    // prop into a getter, so `timestamp={iso(10)}` would re-read Date.now() on
    // every tick and the elapsed time would never appear to move.
    const tenSecondsAgo = iso(10)
    const twentySecondsAgo = Date.now() - 20_000
    const { container } = render(() => (
      <>
        <RelativeTime timestamp={tenSecondsAgo} />
        <RelativeTime timestamp={twentySecondsAgo} />
      </>
    ))
    expect(container.textContent).toContain('10s')
    expect(container.textContent).toContain('20s')

    vi.advanceTimersByTime(15_000)

    expect(container.textContent).toContain('25s')
    expect(container.textContent).toContain('35s')
  })

  /**
   * `onCleanup` runs whenever the owner is disposed — including before the
   * effect queue ever flushes `onMount`. An unpaired decrement would drive the
   * module-level subscriber count negative, after which the "first subscriber"
   * check never matches again and NO later instance gets a timer for the rest
   * of the session.
   */
  it('survives an owner disposed before its mount effect ever ran', () => {
    const tenSecondsAgo = iso(10)

    createRoot((dispose) => {
      // Calling the component runs its body — registering both hooks — while
      // the immediate dispose runs cleanup with the mount effect still queued.
      RelativeTime({ timestamp: tenSecondsAgo })
      dispose()
    })

    const { container } = render(() => <RelativeTime timestamp={tenSecondsAgo} />)
    expect(container.textContent).toContain('10s')

    vi.advanceTimersByTime(15_000)

    expect(container.textContent, 'the shared timer must still start').toContain('25s')
  })

  it('stops the shared interval once the last instance unmounts', () => {
    const clearSpy = vi.spyOn(globalThis, 'clearInterval')
    const first = render(() => <RelativeTime timestamp={iso(5)} />)
    const second = render(() => <RelativeTime timestamp={iso(5)} />)

    first.unmount()
    expect(clearSpy).not.toHaveBeenCalled()

    second.unmount()
    expect(clearSpy).toHaveBeenCalled()
    clearSpy.mockRestore()
  })

  // The toolbar of a user row sits beside the bubble, so an age that grew narrowed the bubble
  // on a phone. With steadyWidth, the age text sits in a cell as wide as the widest age.
  it('puts the age text in a cell that holds the widest age with steadyWidth, and adds no text', () => {
    // Hoisted, for the reason of the shared tick test above.
    const tenSecondsAgo = iso(10)
    const { container } = render(() => <RelativeTime timestamp={tenSecondsAgo} steadyWidth />)
    const cell = container.querySelector('[data-widest-age]')
    const clock = container.querySelector('svg')
    expect(cell?.getAttribute('data-widest-age')).toBe(WIDEST_COMPACT_AGE)
    expect(cell?.contains(clock)).toBe(true)
    expect(clock?.nextElementSibling).toBe(screen.getByText('10s'))
    expect(cell?.textContent?.trim()).toBe('10s')
    expect(container.textContent?.trim()).toBe('10s')

    vi.advanceTimersByTime(15_000)

    expect(cell?.textContent?.trim()).toBe('25s')
    expect(clock?.nextElementSibling).toBe(screen.getByText('25s'))
  })

  it('draws no cell of the widest age without steadyWidth', () => {
    const { container } = render(() => <RelativeTime timestamp={iso(10)} />)
    expect(container.querySelector('[data-widest-age]')).toBeNull()
    expect(container.textContent?.trim()).toBe('10s')
  })
})
