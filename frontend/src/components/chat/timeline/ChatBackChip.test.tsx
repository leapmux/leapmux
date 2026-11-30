import { cleanup, fireEvent, render } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ChatBackChip } from './ChatBackChip'

afterEach(cleanup)

describe('ChatBackChip', () => {
  it('calls onBack and onDismiss when its buttons are clicked', () => {
    const onBack = vi.fn()
    const onDismiss = vi.fn()
    const { getByTestId } = render(() => (
      <ChatBackChip onBack={onBack} onDismiss={onDismiss} />
    ))

    const back = getByTestId('chat-back-chip')
    // Visible label "Back" is the accessible name (WCAG 2.5.3 Label in Name).
    expect(back.getAttribute('aria-label')).toBeNull()
    fireEvent.click(back)
    expect(onBack).toHaveBeenCalledTimes(1)

    fireEvent.click(getByTestId('chat-back-chip-dismiss'))
    expect(onDismiss).toHaveBeenCalledTimes(1)
  })
})
