import type { AskSideQuestion } from './SideQuestionPopover'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { expect, it, vi } from 'vitest'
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
