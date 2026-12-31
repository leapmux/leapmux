import type { AskSideQuestion } from './SideQuestionPopover'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, expect, it, vi } from 'vitest'
import { PreferencesProvider } from '~/context/PreferencesContext'
import {
  AgentCommandAvailability,
  AgentCommandKind,
  AgentCommandOrigin,
  AgentCommandSchema,
  AgentCommandSource,
  AgentProvider,
  AskSideQuestionChunkSchema,
  AskSideQuestionDoneSchema,
  ListAgentCommandsResponseSchema,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { setCompletionMentionsProviderForTests } from '~/lib/completion/sources/mentionSource'
import { resetSkillSourceCacheForTests } from '~/lib/completion/sources/skillSource'
import { loadEmojiDataset, loadEntityDataset } from '~/lib/completion/unicodeLoader'
import { SideQuestionPopover } from './SideQuestionPopover'

afterEach(() => {
  resetSkillSourceCacheForTests()
  setCompletionMentionsProviderForTests(undefined)
})

function pasteIntoEditor(editor: HTMLElement, text: string): HTMLElement {
  const pm = editor.querySelector<HTMLElement>('.ProseMirror')!
  expect(pm).toBeTruthy()
  pm.focus()
  const event = new Event('paste', { bubbles: true, cancelable: true })
  Object.defineProperty(event, 'clipboardData', {
    value: {
      getData: (mime: string) => (mime === 'text/plain' ? text : ''),
      items: [],
      files: [],
      types: ['text/plain'],
    },
  })
  pm.dispatchEvent(event)
  return pm
}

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

it('supports @, :, and & completion without leading /, and closes an open CompletionPopover on Escape before dismissing SideQuestionPopover', async () => {
  await Promise.all([loadEmojiDataset(), loadEntityDataset()])
  const listCommandsRpc = vi.fn(async () => create(ListAgentCommandsResponseSchema, {
    commands: [
      create(AgentCommandSchema, {
        name: 'explain',
        description: 'Explain this module',
        kind: AgentCommandKind.SKILL,
        source: AgentCommandSource.PROJECT,
        leadingText: '/explain ',
        availability: AgentCommandAvailability.AVAILABLE,
        userInvocable: true,
      }),
    ],
    origin: AgentCommandOrigin.LIVE,
    triggerPrefixes: ['/'],
    revision: 1n,
  }))
  resetSkillSourceCacheForTests(listCommandsRpc)
  setCompletionMentionsProviderForTests(() => [
    { kind: 'memory', id: 'mem_side', label: 'Architecture Notes' },
  ])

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

  const editor = await screen.findByTestId('side-question-editor')
  await waitFor(() => expect(editor.querySelector('.ProseMirror')).not.toBeNull())

  // Leading `/` stays closed and does not fetch skills.
  const pm = pasteIntoEditor(editor, '/exp')
  await Promise.resolve()
  expect(screen.queryByRole('option')).toBeNull()
  expect(listCommandsRpc).not.toHaveBeenCalled()

  // `@` opens mention and `@skill:` completion.
  pasteIntoEditor(editor, 'x @Arch')
  expect(await screen.findByRole('option', { name: /Architecture Notes/ })).toBeInTheDocument()

  // Real Escape while CompletionPopover is open closes CompletionPopover without dismissing SideQuestionPopover.
  const firstEsc = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
  pm.dispatchEvent(firstEsc)
  expect(firstEsc.defaultPrevented).toBe(true)
  expect(dismiss).not.toHaveBeenCalled()
  await waitFor(() => expect(screen.queryByRole('option')).toBeNull())

  // `@skill:`, `:`, and `&` all open options inside surface="side-question".
  pasteIntoEditor(editor, 'x @skill:exp')
  expect(await screen.findByRole('option', { name: /\/explain/ })).toBeInTheDocument()
  pm.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
  await waitFor(() => expect(screen.queryByRole('option')).toBeNull())

  pasteIntoEditor(editor, 'x :sm')
  expect(await screen.findByRole('option', { name: /:smile:/ })).toBeInTheDocument()
  pm.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
  await waitFor(() => expect(screen.queryByRole('option')).toBeNull())

  pasteIntoEditor(editor, 'x &mid')
  expect(await screen.findByRole('option', { name: /&middot;/ })).toBeInTheDocument()
  pm.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
  await waitFor(() => expect(screen.queryByRole('option')).toBeNull())
  expect(dismiss).not.toHaveBeenCalled()

  // Once CompletionPopover is closed, Escape dismisses SideQuestionPopover.
  pm.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
  expect(dismiss).toHaveBeenCalledOnce()
})
