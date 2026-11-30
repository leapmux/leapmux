import { cleanup, fireEvent, render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import * as styles from './chatOverlays.css'
import { ChatStepButtons } from './ChatStepButtons'

afterEach(cleanup)

describe('ChatStepButtons', () => {
  it('calls onStep(-1) and onStep(1) when clicked and toggles the idle class with active', () => {
    const [active, setActive] = createSignal(true)
    const onStep = vi.fn()
    const { getByTestId } = render(() => (
      <ChatStepButtons active={active()} onStep={onStep} />
    ))

    const group = getByTestId('chat-step-buttons')
    expect(group.classList.contains(styles.stepButtonsIdle)).toBe(false)

    fireEvent.click(getByTestId('chat-step-previous-prompt'))
    fireEvent.click(getByTestId('chat-step-next-prompt'))
    expect(onStep).toHaveBeenNthCalledWith(1, -1)
    expect(onStep).toHaveBeenNthCalledWith(2, 1)

    setActive(false)
    expect(group.classList.contains(styles.stepButtonsIdle)).toBe(true)
  })
})
