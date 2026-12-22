import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { SecretInput } from './SecretInput'

describe('SecretInput', () => {
  it('masks its value until the reader shows it, and hides it again', () => {
    render(() => <SecretInput ariaLabel="API key" value="sk-123" onInput={() => {}} testId="key" />)
    const input = screen.getByLabelText('API key') as HTMLInputElement
    expect(input.type).toBe('password')
    expect(input.value).toBe('sk-123')
    expect(input.autocomplete).toBe('off')
    expect(input).toHaveAttribute('spellcheck', 'false')
    const reveal = screen.getByTestId('key-reveal')
    expect(reveal).toHaveAccessibleName('Show Value')
    fireEvent.click(reveal)
    expect(input.type).toBe('text')
    expect(reveal).toHaveAccessibleName('Hide Value')
    fireEvent.click(reveal)
    expect(input.type).toBe('password')
  })

  it('reports each edit, and runs onEnter on Enter alone', () => {
    const onInput = vi.fn()
    const onEnter = vi.fn()
    render(() => <SecretInput ariaLabel="Password" value="" onInput={onInput} onEnter={onEnter} />)
    const input = screen.getByLabelText('Password') as HTMLInputElement
    fireEvent.input(input, {
      target: { value: 'hunter2' },
    })
    expect(onInput).toHaveBeenCalledExactlyOnceWith('hunter2')
    fireEvent.keyDown(input, { key: 'a' })
    expect(onEnter).not.toHaveBeenCalled()
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onEnter).toHaveBeenCalledOnce()
  })

  it('leaves Enter to the form when no handler takes it', () => {
    render(() => <SecretInput ariaLabel="Password" value="" onInput={() => {}} />)
    const event = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
    screen.getByLabelText('Password').dispatchEvent(event)
    expect(event.defaultPrevented).toBe(false)
  })

  it('disables the input and the reveal button together', () => {
    render(() => <SecretInput ariaLabel="Password" value="" onInput={() => {}} disabled testId="pw" />)
    expect(screen.getByLabelText('Password')).toBeDisabled()
    expect(screen.getByTestId('pw-reveal')).toBeDisabled()
  })

  // A caller that owns the state can hide the value again, for example for a new
  // prompt, while the same input element stays in place and keeps its focus.
  it('follows a reveal state that the caller owns', () => {
    const [revealed, setRevealed] = createSignal(false)
    const onRevealedChange = vi.fn(setRevealed)
    let element: HTMLInputElement | undefined
    render(() => (
      <SecretInput
        ariaLabel="Passphrase"
        value="hunter2"
        onInput={() => {}}
        revealed={revealed()}
        onRevealedChange={onRevealedChange}
        ref={(input) => { element = input }}
        testId="pass"
      />
    ))
    const input = screen.getByLabelText('Passphrase') as HTMLInputElement
    expect(element).toBe(input)
    fireEvent.click(screen.getByTestId('pass-reveal'))
    expect(onRevealedChange).toHaveBeenCalledExactlyOnceWith(true)
    expect(input.type).toBe('text')
    setRevealed(false)
    expect(input.type).toBe('password')
    expect(screen.getByLabelText('Passphrase')).toBe(element)
  })

  it('reports each toggle of a state that it owns', () => {
    const onRevealedChange = vi.fn()
    render(() => <SecretInput ariaLabel="Password" value="" onInput={() => {}} onRevealedChange={onRevealedChange} testId="pw" />)
    fireEvent.click(screen.getByTestId('pw-reveal'))
    fireEvent.click(screen.getByTestId('pw-reveal'))
    expect(onRevealedChange.mock.calls).toEqual([
      [true],
      [false],
    ])
    expect((screen.getByLabelText('Password') as HTMLInputElement).type).toBe('password')
  })
})
