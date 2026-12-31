import type { AskSideQuestion } from './SideQuestionPopover'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { expect, it, vi } from 'vitest'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { AgentProvider, AskSideQuestionChunkSchema, AskSideQuestionDoneSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { SideQuestionPopover } from './SideQuestionPopover'

it('shows a streamed answer and lets the reader insert it into the draft', async () => {
  const insert = vi.fn()
  const dismiss = vi.fn()
  const ask: AskSideQuestion = async (_, chunk) => {
    await Promise.resolve()
    chunk(create(AskSideQuestionChunkSchema, { payload: { case: 'textDelta', value: 'One change.' } }))
    chunk(create(AskSideQuestionChunkSchema, { payload: {
      case: 'done',
      value: create(AskSideQuestionDoneSchema, { fullText: 'One change.', provider: AgentProvider.CLAUDE_CODE, durationMs: 14n }),
    } }))
  }
  render(() => <SideQuestionPopover initialQuestion="What changed?" onInsert={insert} onDismiss={dismiss} ask={ask} />)
  expect(await screen.findByText('One change.')).toBeInTheDocument()
  expect(screen.getByTestId('side-question-popover').querySelector('[data-chat-input]')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Insert into Draft' }))
  expect(insert).toHaveBeenCalledWith('One change.')
  expect(dismiss).toHaveBeenCalledOnce()
})

it('copies raw Markdown through the fallback when the Clipboard API is unavailable', async () => {
  const answer = 'Inspect `retryInvoice()`.\n\nThe invoice ID stays the same.'
  const copied: string[] = []
  const previousClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
  const previousExecCommand = Object.getOwnPropertyDescriptor(document, 'execCommand')
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined })
  Object.defineProperty(document, 'execCommand', {
    configurable: true,
    value: (command: string) => {
      expect(command).toBe('copy')
      copied.push((document.activeElement as HTMLTextAreaElement).value)
      return true
    },
  })
  const ask: AskSideQuestion = async (_, chunk) => {
    chunk(create(AskSideQuestionChunkSchema, { payload: { case: 'done', value: { fullText: answer } } }))
  }
  try {
    render(() => <SideQuestionPopover initialQuestion="What changed?" onInsert={() => {}} onDismiss={() => {}} ask={ask} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Copy' }))
    expect(copied).toEqual([answer])
  }
  finally {
    if (previousClipboard)
      Object.defineProperty(navigator, 'clipboard', previousClipboard)
    else
      Reflect.deleteProperty(navigator, 'clipboard')
    if (previousExecCommand)
      Object.defineProperty(document, 'execCommand', previousExecCommand)
    else
      Reflect.deleteProperty(document, 'execCommand')
  }
})

it('renders Markdown while inserting the complete source into the draft', async () => {
  const answer = 'Inspect `retryInvoice()`.\n\nThe invoice ID stays the same.'
  const insert = vi.fn()
  const ask: AskSideQuestion = async (_, chunk) => {
    chunk(create(AskSideQuestionChunkSchema, { payload: { case: 'done', value: { fullText: answer } } }))
  }
  render(() => <SideQuestionPopover initialQuestion="What changed?" onInsert={insert} onDismiss={() => {}} ask={ask} />)
  const body = screen.getByTestId('side-question-answer')
  await waitFor(() => expect(body.querySelector('code')).toHaveTextContent('retryInvoice()'))
  expect(body.querySelectorAll('p')).toHaveLength(2)
  fireEvent.click(screen.getByRole('button', { name: 'Insert into Draft' }))
  expect(insert).toHaveBeenCalledExactlyOnceWith(answer)
})

it('aborts the isolated request when the reader presses Escape', () => {
  const dismiss = vi.fn()
  let signal: AbortSignal | undefined
  const ask: AskSideQuestion = (_, __, controller) => {
    signal = controller
    return new Promise<void>(() => {})
  }
  render(() => <SideQuestionPopover initialQuestion="What changed?" onInsert={() => {}} onDismiss={dismiss} ask={ask} />)
  fireEvent.keyDown(screen.getByTestId('side-question-popover'), { key: 'Escape' })
  expect(signal?.aborted).toBe(true)
  expect(dismiss).toHaveBeenCalledOnce()
})

it('mounts an active editor without the chat input marker', async () => {
  render(() => (
    <PreferencesProvider>
      <SideQuestionPopover onInsert={() => {}} onDismiss={() => {}} ask={vi.fn()} />
    </PreferencesProvider>
  ))
  const editor = await screen.findByTestId('side-question-editor')
  expect(editor).toBeVisible()
  await waitFor(() => expect(editor.querySelector('[contenteditable="true"]')).not.toBeNull())
  expect(editor).not.toHaveAttribute('data-chat-input')
  expect(editor.querySelector('[contenteditable="true"]')?.closest('[data-chat-input]')).toBeNull()
})

it('mounts completion popover as a DOM descendant and ignores defaultPrevented Escape', async () => {
  const dismiss = vi.fn()
  render(() => (
    <PreferencesProvider>
      <SideQuestionPopover
        completion={{
          triggers: ['mention', 'emoji', 'character'],
          getTarget: () => ({ workerId: 'w1', agentId: 'a1' }),
        }}
        onInsert={() => {}}
        onDismiss={dismiss}
        ask={vi.fn()}
      />
    </PreferencesProvider>
  ))
  const popover = screen.getByTestId('side-question-popover')
  expect(popover.contains(screen.getByTestId('completion-popover'))).toBe(true)

  const preventedEsc = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
  preventedEsc.preventDefault()
  popover.dispatchEvent(preventedEsc)
  expect(dismiss).not.toHaveBeenCalled()
})
