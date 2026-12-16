import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { RefreshButton } from './RefreshButton'
import * as styles from './RefreshButton.css'

describe('RefreshButton', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('completes the full loading rotation after a fast controlled refresh finishes without a spurious extra spin', () => {
    const [loading, setLoading] = createSignal(false)
    render(() => (
      <RefreshButton
        data-testid="refresh-btn"
        loading={loading()}
        onClick={() => setLoading(true)}
      />
    ))
    const btn = screen.getByTestId('refresh-btn') as HTMLButtonElement
    fireEvent.click(btn)
    expect(btn.disabled).toBe(true)
    expect(btn.getAttribute('data-refreshing')).toBe('true')
    expect(btn.className).toContain(styles.loading)
    expect(btn.className).not.toContain(styles.spinning)

    // Refresh settles mid-rotation: button re-enables immediately, while the
    // loading spin stays until animationiteration completes the 360deg turn.
    setLoading(false)
    expect(btn.disabled).toBe(false)
    expect(btn.getAttribute('data-refreshing')).toBeNull()
    expect(btn.className).toContain(styles.loading)
    expect(btn.className).not.toContain(styles.spinning)

    fireEvent.animationIteration(btn)
    expect(btn.className).not.toContain(styles.loading)
    expect(btn.className).not.toContain(styles.spinning)
  })

  it('keeps spinning across animation iterations while loading stays true and stops on the next iteration after loading ends', () => {
    const [loading, setLoading] = createSignal(false)
    render(() => (
      <RefreshButton
        data-testid="long-refresh-btn"
        loading={loading()}
        onClick={() => setLoading(true)}
      />
    ))
    const btn = screen.getByTestId('long-refresh-btn')
    fireEvent.click(btn)
    expect(btn.className).toContain(styles.loading)

    fireEvent.animationIteration(btn)
    expect(btn.className).toContain(styles.loading)

    setLoading(false)
    expect(btn.className).toContain(styles.loading)

    fireEvent.animationIteration(btn)
    expect(btn.className).not.toContain(styles.loading)
  })

  it('finishes a one-shot click spin and hands off smoothly if loading becomes true asynchronously', () => {
    const [loading, setLoading] = createSignal(false)
    render(() => (
      <RefreshButton
        data-testid="async-refresh-btn"
        loading={loading()}
        onClick={() => {}}
      />
    ))
    const btn = screen.getByTestId('async-refresh-btn')
    fireEvent.click(btn)
    expect(btn.className).toContain(styles.spinning)

    // Loading starts asynchronously mid-spin: keep the active one-shot turn
    // uninterrupted until animationend, then transition seamlessly to loading.
    setLoading(true)
    expect(btn.className).toContain(styles.spinning)
    expect(btn.className).not.toContain(styles.loading)

    fireEvent.animationEnd(btn)
    expect(btn.className).not.toContain(styles.spinning)
    expect(btn.className).toContain(styles.loading)

    setLoading(false)
    expect(btn.className).toContain(styles.loading)

    fireEvent.animationIteration(btn)
    expect(btn.className).not.toContain(styles.loading)
  })

  it('does not start a second loading spin if deferred loading already ended before animationend', () => {
    const [loading, setLoading] = createSignal(false)
    render(() => (
      <RefreshButton
        data-testid="brief-deferred-btn"
        loading={loading()}
        onClick={() => {}}
      />
    ))
    const btn = screen.getByTestId('brief-deferred-btn')
    fireEvent.click(btn)
    expect(btn.className).toContain(styles.spinning)

    setLoading(true)
    setLoading(false)
    expect(btn.className).toContain(styles.spinning)
    expect(btn.className).not.toContain(styles.loading)

    fireEvent.animationEnd(btn)
    expect(btn.className).not.toContain(styles.spinning)
    expect(btn.className).not.toContain(styles.loading)
  })

  it('re-enters controlled loading smoothly when clicked again while finishing a prior turn', () => {
    const [loading, setLoading] = createSignal(false)
    const onClick = vi.fn(() => setLoading(true))
    render(() => (
      <RefreshButton
        data-testid="reclick-refresh-btn"
        loading={loading()}
        onClick={onClick}
      />
    ))
    const btn = screen.getByTestId('reclick-refresh-btn') as HTMLButtonElement
    fireEvent.click(btn)
    setLoading(false)
    expect(btn.disabled).toBe(false)
    expect(btn.className).toContain(styles.loading)

    // Second click while finishing the previous turn keeps styles.loading continuous.
    fireEvent.click(btn)
    expect(onClick).toHaveBeenCalledTimes(2)
    expect(btn.disabled).toBe(true)
    expect(btn.className).toContain(styles.loading)
    expect(btn.className).not.toContain(styles.spinning)

    fireEvent.animationIteration(btn)
    expect(btn.className).toContain(styles.loading)

    setLoading(false)
    fireEvent.animationIteration(btn)
    expect(btn.className).not.toContain(styles.loading)
  })

  it('completes a visible non-click loading spin on animationiteration once animationstart has fired', () => {
    const [loading, setLoading] = createSignal(true)
    render(() => (
      <RefreshButton
        data-testid="auto-loading-btn"
        loading={loading()}
        onClick={vi.fn()}
      />
    ))
    const btn = screen.getByTestId('auto-loading-btn')
    expect(btn.className).toContain(styles.loading)

    fireEvent.animationStart(btn)
    setLoading(false)
    expect(btn.className).toContain(styles.loading)

    fireEvent.animationIteration(btn)
    expect(btn.className).not.toContain(styles.loading)
  })

  it('clears spinning state on animationcancel so hidden controls never get stuck', () => {
    const [loading, setLoading] = createSignal(false)
    render(() => (
      <RefreshButton
        data-testid="cancel-btn"
        loading={loading()}
        onClick={() => setLoading(true)}
      />
    ))
    const btn = screen.getByTestId('cancel-btn')
    fireEvent.click(btn)
    setLoading(false)
    expect(btn.className).toContain(styles.loading)

    btn.dispatchEvent(new Event('animationcancel', { bubbles: true }))
    expect(btn.className).not.toContain(styles.loading)
    expect(btn.className).not.toContain(styles.spinning)

    const uncontrolled = render(() => <RefreshButton data-testid="cancel-uncontrolled-btn" onClick={vi.fn()} />)
    const uncontrolledBtn = uncontrolled.getByTestId('cancel-uncontrolled-btn')
    fireEvent.click(uncontrolledBtn)
    expect(uncontrolledBtn.className).toContain(styles.spinning)
    uncontrolledBtn.dispatchEvent(new Event('animationcancel', { bubbles: true }))
    expect(uncontrolledBtn.className).not.toContain(styles.spinning)
  })

  it('plays one-shot spin on controlled click when loading stays false', () => {
    const onClick = vi.fn()
    render(() => (
      <RefreshButton
        data-testid="fast-controlled-btn"
        loading={false}
        onClick={onClick}
      />
    ))
    const btn = screen.getByTestId('fast-controlled-btn')
    fireEvent.click(btn)
    expect(onClick).toHaveBeenCalledOnce()
    expect(btn.className).toContain(styles.spinning)

    fireEvent.animationEnd(btn)
    expect(btn.className).not.toContain(styles.spinning)
  })

  it('plays one-shot spin on uncontrolled click and clears on animationend', () => {
    const onClick = vi.fn()
    render(() => <RefreshButton data-testid="uncontrolled-btn" onClick={onClick} />)
    const btn = screen.getByTestId('uncontrolled-btn')
    fireEvent.click(btn)
    expect(onClick).toHaveBeenCalledOnce()
    expect(btn.className).toContain(styles.spinning)

    fireEvent.animationEnd(btn)
    expect(btn.className).not.toContain(styles.spinning)
  })

  it('skips rotation under prefers-reduced-motion for both uncontrolled and controlled clicks', () => {
    vi.spyOn(window, 'matchMedia').mockReturnValue({ matches: true } as MediaQueryList)
    const onClick = vi.fn()
    render(() => <RefreshButton data-testid="reduced-btn" onClick={onClick} />)
    const btn = screen.getByTestId('reduced-btn')
    fireEvent.click(btn)
    expect(onClick).toHaveBeenCalledOnce()
    expect(btn.className).not.toContain(styles.spinning)

    const [loading, setLoading] = createSignal(false)
    render(() => (
      <RefreshButton
        data-testid="reduced-controlled-btn"
        loading={loading()}
        onClick={() => setLoading(true)}
      />
    ))
    const controlledBtn = screen.getByTestId('reduced-controlled-btn')
    fireEvent.click(controlledBtn)
    setLoading(false)
    expect(controlledBtn.className).not.toContain(styles.loading)
    expect(controlledBtn.className).not.toContain(styles.spinning)
  })

  it('sets data-refreshing and disables the button while loading', () => {
    const onClick = vi.fn()
    const [loading, setLoading] = createSignal(true)
    render(() => (
      <RefreshButton
        data-testid="loading-btn"
        loading={loading()}
        class="custom-refresh"
        onClick={onClick}
      />
    ))
    const btn = screen.getByTestId('loading-btn') as HTMLButtonElement
    expect(btn.disabled).toBe(true)
    expect(btn.getAttribute('data-refreshing')).toBe('true')
    expect(btn.className).toContain('custom-refresh')
    expect(btn.className).toContain(styles.loading)

    fireEvent.click(btn)
    expect(onClick).not.toHaveBeenCalled()

    setLoading(false)
    expect(btn.disabled).toBe(false)
    expect(btn.getAttribute('data-refreshing')).toBeNull()
    expect(btn.className).toContain('custom-refresh')
    expect(btn.className).not.toContain(styles.loading)
  })

  it('disables the button without spinning when disabled is true', () => {
    const onClick = vi.fn()
    render(() => (
      <RefreshButton
        data-testid="disabled-btn"
        disabled
        onClick={onClick}
      />
    ))
    const btn = screen.getByTestId('disabled-btn') as HTMLButtonElement
    expect(btn.disabled).toBe(true)
    expect(btn.getAttribute('data-refreshing')).toBeNull()
    expect(btn.className).not.toContain(styles.loading)
    expect(btn.className).not.toContain(styles.spinning)

    fireEvent.click(btn)
    expect(onClick).not.toHaveBeenCalled()
  })
})
