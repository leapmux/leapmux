/// <reference types="vitest/globals" />
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { beforeAll, describe, expect, it, vi } from 'vitest'
import * as listStyles from '~/components/workspace/workspaceList.css'
import { classSelector } from '~/test-support/composedClass'
import { TunnelRow } from './TunnelRow'

// The menu is a popover, and jsdom has no Popover API.
beforeAll(() => {
  HTMLElement.prototype.showPopover = vi.fn()
  HTMLElement.prototype.hidePopover = vi.fn()
  HTMLElement.prototype.togglePopover = vi.fn()
})

function renderRow(testId?: string) {
  const onSelect = vi.fn()
  const { container } = render(() => (
    <TunnelRow
      icon={<span data-testid="tunnel-row-icon" />}
      label="127.0.0.1:3000 → [::1]:8080"
      menuLabel="Stop..."
      onSelect={onSelect}
      {...(testId !== undefined
        ? { testId }
        : {})}
    />
  ))
  return { onSelect, row: container.firstElementChild as HTMLElement }
}

describe('TunnelRow', () => {
  it('renders the icon before the label', () => {
    const { row } = renderRow()

    const icon = screen.getByTestId('tunnel-row-icon')
    const label = screen.getByText('127.0.0.1:3000 → [::1]:8080')
    expect(row).toContainElement(icon)
    expect(row).toContainElement(label)
    expect(label).toBe(row.querySelector(classSelector(listStyles.itemTitle)))
    expect(icon.compareDocumentPosition(label) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('gives the row element its test id', () => {
    const { row } = renderRow('tab-tunnel-row')

    expect(screen.getByTestId('tab-tunnel-row')).toBe(row)
  })

  it('renders no test id when none is given', () => {
    const { row } = renderRow()

    expect(row).not.toHaveAttribute('data-testid')
  })

  it('calls its select function from the menu item', () => {
    const { onSelect, row } = renderRow()

    row.querySelector<HTMLElement>('button')!.click()
    fireEvent.click(screen.getByText('Stop...'))

    expect(onSelect).toHaveBeenCalledOnce()
  })

  // The menu item stays in the DOM while the menu is closed, so the popover's
  // open call is what proves that the right-click reached the menu.
  it('opens the menu on a right-click of the row', () => {
    // The gesture opens the menu a tick after the `contextmenu` event.
    vi.useFakeTimers()
    try {
      const { row } = renderRow()
      const show = vi.mocked(HTMLElement.prototype.showPopover)
      show.mockClear()
      const event = new MouseEvent('contextmenu', {
        clientX: 10,
        clientY: 10,
        bubbles: true,
        cancelable: true,
      })

      row.dispatchEvent(event)
      vi.runAllTimers()

      expect(event.defaultPrevented).toBe(true)
      expect(show).toHaveBeenCalled()
    }
    finally {
      vi.useRealTimers()
    }
  })
})
