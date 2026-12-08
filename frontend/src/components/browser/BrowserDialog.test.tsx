import type { MessageInitShape } from '@bufbuild/protobuf'
import type { BrowserDialog as BrowserDialogState } from '~/generated/proto/leapmux/v1/browser_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { BrowserDialogKind, BrowserDialogSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import { motion } from '~/styles/tokens'
import { BrowserDialog } from './BrowserDialog'

afterEach(() => {
  vi.useRealTimers()
})

function renderDialog(dialog: MessageInitShape<typeof BrowserDialogSchema>, answeredBy: 'user' | 'agent' = 'user', origin = 'localhost:5173') {
  const onAnswer = vi.fn<(accept: boolean, promptText: string) => Promise<unknown>>(() => Promise.resolve())
  render(() => <BrowserDialog dialog={create(BrowserDialogSchema, dialog)} answeredBy={answeredBy} origin={origin} onAnswer={onAnswer} />)
  return onAnswer
}

describe('BrowserDialog', () => {
  it('shows an alert with the page\'s host and its message, and acknowledges it with OK', () => {
    const onAnswer = renderDialog({ kind: BrowserDialogKind.ALERT, message: 'Saved.' })
    expect(screen.getByText('localhost:5173 says')).toBeInTheDocument()
    expect(screen.getByTestId('browser-dialog-message')).toHaveTextContent('Saved.')
    expect(screen.queryByTestId('browser-dialog-cancel')).toBeNull()
    fireEvent.click(screen.getByTestId('browser-dialog-ok'))
    expect(onAnswer).toHaveBeenCalledWith(true, '')
  })

  it('accepts a confirm with OK', () => {
    const onAnswer = renderDialog({ kind: BrowserDialogKind.CONFIRM, message: 'Discard the unsaved changes?' })
    fireEvent.click(screen.getByTestId('browser-dialog-ok'))
    expect(onAnswer).toHaveBeenCalledWith(true, '')
  })

  it('declines a confirm with Cancel', () => {
    const onAnswer = renderDialog({ kind: BrowserDialogKind.CONFIRM, message: 'Discard the unsaved changes?' })
    fireEvent.click(screen.getByTestId('browser-dialog-cancel'))
    expect(onAnswer).toHaveBeenCalledWith(false, '')
  })

  it('fills a prompt with its default and sends what the user typed', () => {
    const onAnswer = renderDialog({ kind: BrowserDialogKind.PROMPT, message: 'Your name?', defaultPrompt: 'Ada' })
    const field = screen.getByTestId('browser-dialog-prompt')
    expect(field).toHaveValue('Ada')
    fireEvent.input(field, {
      target: { value: 'Grace' },
    })
    fireEvent.click(screen.getByTestId('browser-dialog-ok'))
    expect(onAnswer).toHaveBeenCalledWith(true, 'Grace')
  })

  it('sends no text with a declined prompt', () => {
    const onAnswer = renderDialog({ kind: BrowserDialogKind.PROMPT, message: 'Your name?', defaultPrompt: 'Ada' })
    fireEvent.click(screen.getByTestId('browser-dialog-cancel'))
    expect(onAnswer).toHaveBeenCalledWith(false, '')
  })

  // A beforeunload dialog states no text of the page's own, in any browser.
  it('asks to leave a page that has a beforeunload handler', () => {
    const onAnswer = renderDialog({ kind: BrowserDialogKind.BEFORE_UNLOAD, message: 'ignored' })
    expect(screen.getByText('Leave this page?')).toBeInTheDocument()
    expect(screen.getByTestId('browser-dialog-message')).toHaveTextContent('Changes that you made may not be saved.')
    expect(screen.getByTestId('browser-dialog-cancel')).toHaveTextContent('Stay')
    expect(screen.queryByText('localhost:5173 says')).toBeNull()
    fireEvent.click(screen.getByTestId('browser-dialog-ok'))
    expect(screen.queryByText('ignored')).toBeNull()
    expect(onAnswer).toHaveBeenCalledWith(true, '')
  })

  it('keeps the page with Stay', () => {
    const onAnswer = renderDialog({ kind: BrowserDialogKind.BEFORE_UNLOAD, message: 'ignored' })
    expect(screen.getByTestId('browser-dialog-ok')).toHaveTextContent('Leave')
    fireEvent.click(screen.getByTestId('browser-dialog-cancel'))
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith(false, '')
  })

  it('accepts a prompt with Enter in its field', () => {
    const onAnswer = renderDialog({ kind: BrowserDialogKind.PROMPT, message: 'Your name?', defaultPrompt: 'Ada' })
    const field = screen.getByTestId('browser-dialog-prompt')
    fireEvent.input(field, {
      target: { value: 'Grace' },
    })
    fireEvent.submit(field.closest('form')!)
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith(true, 'Grace')
  })

  it('starts a prompt with no default empty, and sends an empty answer', () => {
    const onAnswer = renderDialog({ kind: BrowserDialogKind.PROMPT, message: 'Your name?' })
    expect(screen.getByTestId('browser-dialog-prompt')).toHaveValue('')
    fireEvent.click(screen.getByTestId('browser-dialog-ok'))
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith(true, '')
  })

  it('sends an empty answer to a prompt whose default the user cleared', () => {
    const onAnswer = renderDialog({ kind: BrowserDialogKind.PROMPT, message: 'Your name?', defaultPrompt: 'Ada' })
    fireEvent.input(screen.getByTestId('browser-dialog-prompt'), {
      target: { value: '' },
    })
    fireEvent.click(screen.getByTestId('browser-dialog-ok'))
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith(true, '')
  })

  it('shows no prompt field for a confirm', () => {
    renderDialog({ kind: BrowserDialogKind.CONFIRM, message: 'Sure?', defaultPrompt: 'ignored' })
    expect(screen.queryByTestId('browser-dialog-prompt')).toBeNull()
    expect(screen.getByTestId('browser-dialog-cancel')).toHaveTextContent('Cancel')
    expect(screen.getByTestId('browser-dialog-ok')).toHaveTextContent('OK')
  })

  // The text is the user's from the mount on: a state event that carries the
  // same dialog again must not reset what the user typed.
  it('keeps the text that the user typed when the dialog comes again', () => {
    const onAnswer = vi.fn<(accept: boolean, promptText: string) => Promise<unknown>>(() => Promise.resolve())
    const [dialog, setDialog] = createSignal<BrowserDialogState>(create(BrowserDialogSchema, { kind: BrowserDialogKind.PROMPT, message: 'Your name?', defaultPrompt: 'Ada' }))
    render(() => <BrowserDialog dialog={dialog()} answeredBy="user" origin="localhost:5173" onAnswer={onAnswer} />)
    fireEvent.input(screen.getByTestId('browser-dialog-prompt'), {
      target: { value: 'Grace' },
    })
    setDialog(create(BrowserDialogSchema, { kind: BrowserDialogKind.PROMPT, message: 'Your name?', defaultPrompt: 'Linus' }))
    expect(screen.getByTestId('browser-dialog-prompt')).toHaveValue('Grace')
    fireEvent.click(screen.getByTestId('browser-dialog-ok'))
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith(true, 'Grace')
  })

  // The pane keeps the dialog mounted while the state still lists it, so the
  // dialog itself must come back when its answer did not reach the page.
  it('offers itself again when its answer fails, and sends the next answer', async () => {
    const onAnswer = vi.fn<(accept: boolean, promptText: string) => Promise<unknown>>()
      .mockRejectedValueOnce(new Error('the Worker did not answer'))
      .mockResolvedValue(undefined)
    render(() => <BrowserDialog dialog={create(BrowserDialogSchema, { kind: BrowserDialogKind.CONFIRM, message: 'Discard?' })} answeredBy="user" origin="localhost:5173" onAnswer={onAnswer} />)
    fireEvent.click(screen.getByTestId('browser-dialog-ok'))
    expect(screen.queryByTestId('browser-dialog'), 'the modal closes at the answer').toBeNull()
    expect(await screen.findByTestId('browser-dialog'), 'the failed answer opens it again').toBeInTheDocument()
    fireEvent.click(screen.getByTestId('browser-dialog-cancel'))
    expect(onAnswer.mock.calls).toEqual([
      [true, ''],
      [false, ''],
    ])
    expect(screen.queryByTestId('browser-dialog')).toBeNull()
  })

  // Escape arrives as the dialog's close request; the dialog answers after its
  // exit animation.
  it('dismisses an alert with Escape', () => {
    vi.useFakeTimers()
    const onAnswer = renderDialog({ kind: BrowserDialogKind.ALERT, message: 'Saved.' })
    screen.getByTestId('browser-dialog').dispatchEvent(new Event('cancel', { bubbles: false, cancelable: true }))
    expect(onAnswer).not.toHaveBeenCalled()
    vi.advanceTimersByTime(motion.fast)
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith(false, '')
    expect(screen.queryByTestId('browser-dialog')).toBeNull()
  })

  it('cancels a prompt with the close button, and sends no text', () => {
    vi.useFakeTimers()
    const onAnswer = renderDialog({ kind: BrowserDialogKind.PROMPT, message: 'Your name?', defaultPrompt: 'Ada' })
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    vi.advanceTimersByTime(motion.fast)
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith(false, '')
    expect(screen.queryByTestId('browser-dialog')).toBeNull()
  })

  it('names the page itself when its host is unknown', () => {
    renderDialog({ kind: BrowserDialogKind.ALERT, message: 'Hi' }, 'user', '')
    expect(screen.getByText('The page says')).toBeInTheDocument()
  })

  it('answers once, and closes at the answer', () => {
    const onAnswer = renderDialog({ kind: BrowserDialogKind.CONFIRM, message: 'Sure?' })
    fireEvent.click(screen.getByTestId('browser-dialog-ok'))
    expect(screen.queryByTestId('browser-dialog')).toBeNull()
    expect(onAnswer).toHaveBeenCalledOnce()
  })

  // While an agent controls, the agent answers the dialog; the pane states it.
  it('states the dialog in one line while an agent controls, and answers nothing', () => {
    const onAnswer = renderDialog({ kind: BrowserDialogKind.CONFIRM, message: 'Discard the unsaved changes?' }, 'agent')
    expect(screen.getByTestId('browser-dialog-line')).toHaveTextContent('A dialog waits for the agent: "Discard the unsaved changes?"')
    expect(screen.queryByTestId('browser-dialog')).toBeNull()
    expect(onAnswer).not.toHaveBeenCalled()
  })

  it('states a beforeunload dialog for the agent with the browser\'s own message', () => {
    renderDialog({ kind: BrowserDialogKind.BEFORE_UNLOAD, message: 'ignored' }, 'agent')
    expect(screen.getByTestId('browser-dialog-line')).toHaveTextContent('A dialog waits for the agent: "Changes that you made may not be saved."')
  })

  it('states an archived dialog without claiming it waits for an agent', () => {
    const onAnswer = vi.fn<(accept: boolean, promptText: string) => Promise<unknown>>(() => Promise.resolve())
    render(() => (
      <BrowserDialog
        dialog={create(BrowserDialogSchema, { kind: BrowserDialogKind.CONFIRM, message: 'Discard?' })}
        answeredBy="archived"
        origin="localhost:5173"
        onAnswer={onAnswer}
      />
    ))
    expect(screen.getByTestId('browser-dialog-line')).toHaveTextContent('A dialog is open (workspace archived): "Discard?"')
    expect(screen.getByTestId('browser-dialog-line')).not.toHaveTextContent('agent')
    expect(screen.queryByTestId('browser-dialog')).toBeNull()
    expect(onAnswer).not.toHaveBeenCalled()
  })
})
