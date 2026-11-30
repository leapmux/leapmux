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

    fireEvent.click(getByTestId('chat-back-chip'))
    expect(onBack).toHaveBeenCalledTimes(1)

    fireEvent.click(getByTestId('chat-back-chip-dismiss'))
    expect(onDismiss).toHaveBeenCalledTimes(1)
  })
})
