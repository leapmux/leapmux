import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { RefreshButton } from './RefreshButton'
import * as styles from './RefreshButton.css'

describe('RefreshButton', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('does not trigger a spurious extra spin after controlled loading finishes', () => {
    const [loading, setLoading] = createSignal(false)
    render(() => (
      <RefreshButton
        data-testid="refresh-btn"
        loading={loading()}
        onClick={() => setLoading(true)}
      />
    ))
    const btn = screen.getByTestId('refresh-btn')
    fireEvent.click(btn)
    expect(btn.className).toContain(styles.loading)
    expect(btn.className).not.toContain(styles.spinning)

    setLoading(false)
    expect(btn.className).not.toContain(styles.loading)
    expect(btn.className).not.toContain(styles.spinning)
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

  it('skips one-shot spin when prefers-reduced-motion is enabled', () => {
    vi.spyOn(window, 'matchMedia').mockReturnValue({ matches: true } as MediaQueryList)
    const onClick = vi.fn()
    render(() => <RefreshButton data-testid="reduced-btn" onClick={onClick} />)
    const btn = screen.getByTestId('reduced-btn')
    fireEvent.click(btn)
    expect(onClick).toHaveBeenCalledOnce()
    expect(btn.className).not.toContain(styles.spinning)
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
