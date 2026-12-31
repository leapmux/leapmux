import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { TabSheet } from './TabSheet'

const reducedMotion = vi.hoisted(() => ({ value: false }))

vi.mock('~/lib/prefersReducedMotion', () => ({
  prefersReducedMotion: () => reducedMotion.value,
}))

afterEach(() => {
  cleanup()
  reducedMotion.value = false
})

describe('TabSheet', () => {
  it('traps keyboard focus across real and draft tabs and restores the invoking control', async () => {
    const [open, set] = createSignal(false)
    render(() => (
      <>
        <button type="button" onClick={() => set(true)}>Tabs</button>
        <TabSheet open={open} onClose={() => set(false)} tabCount={() => 3}>
          <button type="button" role="tab" tabIndex={-1}>A</button>
          <button type="button" role="tab" aria-selected="true">New Tab</button>
          <button type="button" role="tab" tabIndex={-1}>B</button>
          <button type="button">Close</button>
        </TabSheet>
      </>
    ))
    const trigger = screen.getByText('Tabs')
    trigger.focus()
    fireEvent.click(trigger)
    const draft = screen.getByText('New Tab')
    expect(screen.getByTestId('tab-sheet-title')).toHaveTextContent('3 tabs')
    await waitFor(() => expect(draft).toHaveFocus())
    fireEvent.keyDown(draft, { key: 'Tab', shiftKey: true })
    expect(screen.getByText('Close')).toHaveFocus()
    fireEvent.keyDown(screen.getByText('Close'), { key: 'Tab' })
    expect(draft).toHaveFocus()
    fireEvent.keyDown(draft, { key: 'Escape' })
    expect(trigger).toHaveFocus()
  })

  it('sets inert and aria-hidden immediately on close and unmounts the list on transform transitionend', () => {
    const [open, set] = createSignal(false)
    render(() => (
      <TabSheet open={open} onClose={() => set(false)} tabCount={() => 1}>
        <button type="button" role="tab" aria-selected="true">Alpha</button>
      </TabSheet>
    ))

    const panel = screen.getByTestId('tab-sheet')
    expect(panel.hasAttribute('inert')).toBe(true)
    expect(panel).toHaveAttribute('aria-hidden', 'true')
    expect(screen.queryByTestId('tab-sheet-list')).toBeNull()

    set(true)
    expect(panel.hasAttribute('inert')).toBe(false)
    expect(panel).not.toHaveAttribute('aria-hidden')
    expect(screen.getByTestId('tab-sheet-title')).toHaveTextContent('1 tab')
    expect(screen.getByTestId('tab-sheet-list')).toBeInTheDocument()

    set(false)
    expect(panel.hasAttribute('inert')).toBe(true)
    expect(panel).toHaveAttribute('aria-hidden', 'true')
    expect(screen.getByTestId('tab-sheet-list')).toBeInTheDocument()

    const transformEnd = new Event('transitionend', { bubbles: true })
    Object.defineProperty(transformEnd, 'propertyName', { value: 'transform' })
    panel.dispatchEvent(transformEnd)
    expect(screen.queryByTestId('tab-sheet-list')).toBeNull()
  })

  it('unmounts the list immediately on close when reduced motion is preferred', () => {
    reducedMotion.value = true
    const [open, set] = createSignal(false)
    render(() => (
      <TabSheet open={open} onClose={() => set(false)} tabCount={() => 1}>
        <button type="button" role="tab" aria-selected="true">Alpha</button>
      </TabSheet>
    ))

    set(true)
    expect(screen.getByTestId('tab-sheet-list')).toBeInTheDocument()

    set(false)
    expect(screen.queryByTestId('tab-sheet-list')).toBeNull()
  })

  it.each([
    [0, '0 tabs'],
    [1, '1 tab'],
    [2, '2 tabs'],
  ])('pluralizes %i in the sheet title as %s', (count, expected) => {
    render(() => (
      <TabSheet open={() => true} onClose={() => {}} tabCount={() => count}>
        <button type="button" role="tab" aria-selected="true">Alpha</button>
      </TabSheet>
    ))
    expect(screen.getByTestId('tab-sheet-title')).toHaveTextContent(expected)
  })

  it('renders header Back and Forward arrows when navigation is provided and closes sheet before navigating', () => {
    const onClose = vi.fn()
    const onGoBack = vi.fn()
    const onGoForward = vi.fn()

    render(() => (
      <TabSheet
        open={() => true}
        onClose={onClose}
        tabCount={() => 2}
        navigation={{
          canGoBack: () => true,
          canGoForward: () => false,
          onGoBack,
          onGoForward,
        }}
      >
        <button type="button" role="tab" aria-selected="true">Alpha</button>
      </TabSheet>
    ))

    const back = screen.getByTestId('tab-sheet-back') as HTMLButtonElement
    const forward = screen.getByTestId('tab-sheet-forward') as HTMLButtonElement
    expect(back.disabled).toBe(false)
    expect(forward.disabled).toBe(true)

    fireEvent.click(back)
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onGoBack).toHaveBeenCalledTimes(1)
  })
})
