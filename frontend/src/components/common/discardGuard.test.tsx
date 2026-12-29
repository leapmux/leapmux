import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { settle } from '~/test-support/async'
import { Dialog } from './Dialog'
import { DiscardDialog } from './DiscardDialog'
import { createDiscardGuard } from './discardGuard'

/** Longer than the exit animation of a dialog. */
const EXIT_MS = 400
async function exit() {
  await new Promise(resolve => setTimeout(resolve, EXIT_MS))
  await settle()
}

function open(changed: boolean) {
  const [text, setText] = createSignal(changed ? 'typed' : '')
  const onLeave = vi.fn()
  const onClosed = vi.fn()
  let guard!: ReturnType<typeof createDiscardGuard>
  render(() => {
    const [shown, setShown] = createSignal(true)
    guard = createDiscardGuard({ isChanged: () => text() !== '', onLeave })
    const close = () => {
      setShown(false)
      onClosed()
    }
    return (
      <Show when={shown()}>
        <Dialog title="Form" onClose={() => guard.leave(close)}>
          <input aria-label="Field" value={text()} onInput={e => setText(e.currentTarget.value)} />
          <DiscardDialog guard={guard} what="Changes" />
        </Dialog>
      </Show>
    )
  })
  const form = () => screen.queryByRole('dialog', { name: 'Form' })
  const question = () => screen.queryByRole('dialog', { name: 'Discard Your Changes' })
  const press = async (name: string) => {
    fireEvent.click(screen.getByRole('button', { name }))
    await exit()
  }
  const escape = async (dialog: HTMLElement) => {
    fireEvent(dialog, new Event('cancel', { cancelable: true }))
    await exit()
  }
  return { guard, setText, onLeave, onClosed, form, question, press, escape }
}

describe('createDiscardGuard', () => {
  it('closes at once without a change', async () => {
    const { form, question, escape, onLeave, onClosed } = open(false)
    await escape(form()!)
    expect(form()).toBeNull()
    expect(question()).toBeNull()
    expect(onLeave).toHaveBeenCalledOnce()
    expect(onLeave.mock.invocationCallOrder[0]).toBeLessThan(onClosed.mock.invocationCallOrder[0]!)
  })

  it('asks with a change, and Keep Editing keeps everything', async () => {
    const { form, question, press, escape, onLeave, onClosed } = open(true)
    await escape(form()!)
    expect(question()).toHaveTextContent('You did not save your changes yet.')
    await press('Keep Editing')
    expect(question()).toBeNull()
    expect(screen.getByLabelText('Field')).toHaveValue('typed')
    expect(form()).not.toHaveAttribute('data-closing')
    expect(onLeave).not.toHaveBeenCalled()

    await escape(form()!)
    await press('Discard')
    expect(form()).toBeNull()
    expect(onLeave).toHaveBeenCalledOnce()
    expect(onClosed).toHaveBeenCalledOnce()
  })

  it('takes Escape in the question as Keep Editing, and leaves the first dialog open', async () => {
    const { form, question, escape, onClosed } = open(true)
    await escape(form()!)
    await escape(question()!)
    expect(question()).toBeNull()
    expect(form()).toBeVisible()
    expect(screen.getByLabelText('Field')).toHaveValue('typed')
    expect(onClosed).not.toHaveBeenCalled()
  })

  it('waits for the end of a save, and closes after a saved change', async () => {
    const { guard, setText, form, question, escape, onClosed } = open(true)
    guard.setSaving(true)
    await escape(form()!)
    expect(question()).toBeNull()
    expect(form()).toBeVisible()
    setText('')
    guard.setSaving(false)
    expect(onClosed).toHaveBeenCalledOnce()
    expect(form()).toBeNull()
  })

  it('asks after a refused save, and only when the user wanted to leave', async () => {
    const { guard, form, question, press, escape, onClosed } = open(true)
    guard.setSaving(true)
    guard.setSaving(false)
    expect(question(), 'the user did not leave').toBeNull()
    guard.setSaving(true)
    await escape(form()!)
    guard.setSaving(false)
    expect(question()).toBeVisible()
    await press('Keep Editing')
    guard.setSaving(true)
    guard.setSaving(false)
    expect(question(), 'nothing waits any more').toBeNull()
    expect(onClosed).not.toHaveBeenCalled()
  })

  it('does nothing for an answer without a question', () => {
    const { guard, onLeave } = open(true)
    guard.answer(true)
    expect(onLeave).not.toHaveBeenCalled()
  })
})
