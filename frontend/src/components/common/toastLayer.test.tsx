import { render, screen } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Dialog } from './Dialog'
import { showInfoToast } from './Toast'
import '@knadh/oat/oat.min.js'

/** The box that Oat makes for the messages. It keeps the first one, and the cleanup of a test empties the document. */
let box: HTMLElement | undefined
function toasts(): HTMLElement {
  return box ??= document.querySelector<HTMLElement>('.toast-container')!
}

describe('messages and modal dialogs', () => {
  const [outer, setOuter] = createSignal(false)
  const [inner, setInner] = createSignal(false)
  const mount = () => render(() => (
    <>
      <Show when={outer()}><Dialog title="Outer" onClose={() => setOuter(false)}>Outer text</Dialog></Show>
      <Show when={inner()}><Dialog title="Inner" onClose={() => setInner(false)}>Inner text</Dialog></Show>
    </>
  ))
  beforeEach(() => {
    if (box)
      document.body.append(box)
  })
  afterEach(() => {
    setInner(false)
    setOuter(false)
    ;(window as unknown as { ot: { toast: { clear: () => void } } }).ot.toast.clear()
  })

  it('stands inside of the innermost open dialog, because the browser makes everything outside of it inert', () => {
    mount()
    showInfoToast('Before')
    expect(toasts().parentElement).toBe(document.body)

    setOuter(true)
    expect(toasts().parentElement).toBe(screen.getByRole('dialog', { name: 'Outer' }))
    expect(toasts().matches(':popover-open')).toBe(true)
    setInner(true)
    const run = vi.fn()
    showInfoToast('Moved', { label: 'Undo', run })
    expect(toasts().parentElement).toBe(screen.getByRole('dialog', { name: 'Inner' }))
    screen.getByRole('button', { name: 'Undo' }).click()
    expect(run).toHaveBeenCalledOnce()
  })

  it('stays on the screen after the dialog closed', () => {
    mount()
    setOuter(true)
    setInner(true)
    showInfoToast('Saved')
    setInner(false)
    expect(toasts().parentElement).toBe(screen.getByRole('dialog', { name: 'Outer' }))
    setOuter(false)
    expect(toasts().parentElement).toBe(document.body)
    expect(toasts().isConnected).toBe(true)
    expect(screen.getByText('Saved')).toBeInTheDocument()
    // Oat keeps the box, so the next message needs a connected one.
    expect(() => showInfoToast('Again')).not.toThrow()
  })
})
