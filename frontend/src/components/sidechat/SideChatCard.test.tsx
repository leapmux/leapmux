import type { SideChatHost } from './sideChatHost'
import type { AvailableAgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { SideChatsFixture, TestSideChatTurn } from '~/test-support/sideChats'
import { clone, create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { For } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ContextSelectionComposer } from '~/components/common/ContextSelectionActions'
import { PreferencesProvider } from '~/context/PreferencesContext'
import {
  AgentCommandAvailability,
  AgentCommandKind,
  AgentCommandOrigin,
  AgentCommandSchema,
  AgentCommandSource,
  AgentProvider,
  ListAgentCommandsResponseSchema,
  SideChatSourceKind,
  SideChatSourceSchema,
  SideChatTurnState,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { AvailableProvidersContext } from '~/hooks/useAvailableProviders'
import { setCompletionMentionsProviderForTests } from '~/lib/completion/sources/mentionSource'
import { resetSkillSourceCacheForTests } from '~/lib/completion/sources/skillSource'
import { loadEmojiDataset, loadEntityDataset } from '~/lib/completion/unicodeLoader'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { SideChatsContext } from '~/stores/sideChats.store'
import { flush } from '~/test-support/async'
import { hoverForTooltip } from '~/test-support/clipStub'
import { fakeDraftCommentsStore } from '~/test-support/fileReview'
import { openMenu } from '~/test-support/menu'
import { acceptQuestion, codeSource, deletedError, failQuestion, lostError, refusedError, selectionSource, sideChatDelta, sideChatProvider, sideChatProviders, sideChatsFixture, sideChatSnapshot } from '~/test-support/sideChats'
import { SideChatCard, SideChatView } from './SideChatCard'
import { SideChatHostContext } from './sideChatHost'

const btwSource = create(SideChatSourceSchema, {
  subject: { case: 'unanchored', value: { kind: SideChatSourceKind.BTW, label: '/btw in Planner' } },
})

function pasteInto(editor: HTMLElement, text: string) {
  const pm = editor.querySelector<HTMLElement>('.ProseMirror')!
  expect(pm).toBeTruthy()
  pm.focus()
  const event = new Event('paste', { bubbles: true, cancelable: true })
  Object.defineProperty(event, 'clipboardData', {
    value: { getData: (mime: string) => (mime === 'text/plain' ? text : ''), items: [], files: [], types: ['text/plain'] },
  })
  pm.dispatchEvent(event)
  return pm
}

async function readyEditor(testId = 'side-chat-editor', index = 0) {
  await waitFor(() => expect(screen.getAllByTestId(testId)[index]?.querySelector('[contenteditable="true"]')).toBeTruthy())
  return screen.getAllByTestId(testId)[index]!
}

const placeholder = () => screen.getByTestId('side-chat-editor').querySelector('[data-placeholder]')?.getAttribute('data-placeholder')

describe('SideChatCard', () => {
  let f: SideChatsFixture
  const host = { openInTab: vi.fn(), showSource: vi.fn(), workers: () => [], isWorkspaceArchived: vi.fn(() => false), isActiveWorkspaceArchived: () => false } satisfies SideChatHost
  const insert = vi.fn(() => true)
  const addComment = vi.fn(async () => ({} as never))

  /** What the Worker offers. */
  let offered: readonly AvailableAgentProvider[] | undefined

  beforeEach(() => {
    offered = [
      sideChatProvider(AgentProvider.CLAUDE_CODE, { opus: ['low', 'high'], haiku: [] }),
      sideChatProvider(AgentProvider.CODEX, { sol: ['low', 'medium'] }),
      sideChatProvider(AgentProvider.HERMES, { any: [] }, false),
    ]
    f = sideChatsFixture()
    host.openInTab.mockClear()
    host.isWorkspaceArchived.mockReset().mockReturnValue(false)
    insert.mockClear()
    addComment.mockReset().mockResolvedValue({} as never)
  })
  afterEach(() => {
    cleanup()
    f.dispose()
    resetSkillSourceCacheForTests()
    setCompletionMentionsProviderForTests(undefined)
  })

  function mount(ids: string[], variant: 'inline' | 'floating' | 'composer' = 'inline') {
    return render(() => (
      <PreferencesProvider>
        <AvailableProvidersContext.Provider value={sideChatProviders(offered)}>
          <DraftCommentsContext.Provider value={fakeDraftCommentsStore({ addComment })}>
            <ContextSelectionComposer.Provider value={() => ({ title: 'Planner', insert, formatSourcePath: path => path })}>
              <SideChatHostContext.Provider value={host}>
                <SideChatsContext.Provider value={f.store}>
                  <For each={ids}>{id => <SideChatCard chatId={id} variant={variant} />}</For>
                </SideChatsContext.Provider>
              </SideChatHostContext.Provider>
            </ContextSelectionComposer.Provider>
          </DraftCommentsContext.Provider>
        </AvailableProvidersContext.Provider>
      </PreferencesProvider>
    ))
  }

  const openCard = (source = codeSource) => f.store.open({ source, placement: { kind: 'code' } })
  const deliver = (id: string, source: typeof codeSource, ...turns: TestSideChatTurn[]) =>
    f.openWatches().find(watch => watch.chatId === id)!.handlers.onEvent(sideChatSnapshot(id, source, ...turns))

  /** A saved chat with these turns. */
  function savedCard(turns: TestSideChatTurn[], source = codeSource) {
    f.store.openSaved('worker', 'saved', { kind: 'code' })
    deliver('saved', source, ...turns)
    return 'saved'
  }

  it('shows the header, one Read-only badge, the lines, and an empty Markdown editor', async () => {
    mount([openCard()])
    const card = screen.getByRole('group', { name: 'Side Chat' })
    const badge = within(card).getByText('Read-only')
    expect(badge).toHaveClass('badge', 'compact')
    expect(badge).toHaveAttribute('data-variant', 'secondary')
    expect(card).not.toHaveTextContent('Ephemeral')
    for (const attribute of ['data-inline-comment-overlay', 'data-selection-skip', 'data-no-tap-select'])
      expect(card).toHaveAttribute(attribute)
    expect(screen.getByTestId('side-chat-source')).toHaveTextContent('Lines 18–19')
    const editor = await readyEditor()
    // Focus here must not send a chat message.
    expect(editor).not.toHaveAttribute('data-chat-input')
    expect(editor.querySelector('[contenteditable]')!.closest('[data-chat-input]')).toBeNull()
    expect(placeholder()).toBe('Ask about this…')
    expect(screen.getByTestId('side-chat-ask')).toBeDisabled()
    expect(screen.getByTestId('side-chat-open-tab')).toBeDisabled()
    expect(screen.getByTestId('side-chat-cancel')).toBeInTheDocument()
  })

  it('uses a Markdown editor for the first question and for a follow-up in each place', async () => {
    for (const variant of ['inline', 'floating', 'composer'] as const) {
      const first = openCard()
      const view = mount([first], variant)
      await readyEditor()
      view.unmount()
      const saved = savedCard([{ id: 't', answer: 'a' }])
      const followUp = mount([saved], variant)
      await readyEditor()
      expect(placeholder()).toBe('Ask a follow-up…')
      expect(screen.getByTestId('side-chat-card').querySelector('textarea')).toBeNull()
      followUp.unmount()
      f.store.close(saved)
    }
  })

  it('asks once, and renders the sent question as Markdown before a snapshot holds it', async () => {
    const id = openCard()
    mount([id])
    pasteInto(await readyEditor(), 'Does `rand.N` **overflow**?')
    await waitFor(() => expect(screen.getByTestId('side-chat-ask')).toBeEnabled())
    fireEvent.click(screen.getByTestId('side-chat-ask'))
    expect(f.ask).toHaveBeenCalledOnce()
    expect(f.ask.mock.calls[0]![1].question).toBe('Does `rand.N` **overflow**?')
    const sent = screen.getByTestId('side-chat-sent')
    await waitFor(() => expect(sent.querySelector('code')).toHaveTextContent('rand.N'))
    expect(sent.querySelector('strong')).toHaveTextContent('overflow')
    expect(screen.queryByTestId('side-chat-editor')).not.toBeInTheDocument()

    await acceptQuestion(f)
    const { turnId } = f.ask.mock.calls[0]![1]
    deliver(id, codeSource, { id: turnId, question: 'Does `rand.N` **overflow**?', state: SideChatTurnState.RUNNING })
    expect(screen.queryByTestId('side-chat-sent')).not.toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('side-chat-question').querySelector('code')).toHaveTextContent('rand.N'))
    const answer = screen.getByTestId('side-chat-answer')
    expect(answer).toHaveAttribute('aria-live', 'polite')
    expect(answer).toHaveAttribute('aria-busy', 'true')
    f.openWatches()[0]!.handlers.onEvent(sideChatDelta(turnId, 'No. `min()` limits it.'))
    await waitFor(() => expect(answer.querySelector('code')).toHaveTextContent('min()'))

    fireEvent.click(screen.getByTestId('side-chat-stop'))
    expect(f.stop).toHaveBeenCalledWith('worker', { chatId: id, turnId })
    deliver(id, codeSource, { id: turnId, answer: 'No.' })
    expect(screen.getByTestId('side-chat-answer')).toHaveAttribute('aria-busy', 'false')
    await readyEditor()
    expect(screen.queryByTestId('side-chat-cancel')).not.toBeInTheDocument()
  })

  it('shows the location and the excerpt outside a file, and nothing for /btw', () => {
    const cut = clone(SideChatSourceSchema, codeSource)
    cut.excerptTruncated = true
    mount([openCard(cut)], 'floating')
    expect(screen.getByTestId('side-chat-source')).toHaveTextContent('src/backoff.go, lines 18-19')
    expect(screen.getByTestId('side-chat-source')).toHaveTextContent('return ceiling')
    expect(screen.getByText('Only the first 64 KiB are included.')).toBeInTheDocument()
  })

  it('has no source and no agent picker above the composer', async () => {
    f.store.openComposer({ agentId: 'agent', source: btwSource })
    mount([f.store.forComposer('agent')!.id], 'composer')
    await readyEditor()
    expect(screen.queryByTestId('side-chat-source')).not.toBeInTheDocument()
    expect(screen.queryByTestId('side-chat-agent-trigger')).not.toBeInTheDocument()
  })

  it('offers Cancel beside Ask above the composer until the Worker accepted a question', async () => {
    f.store.openComposer({ agentId: 'agent', source: btwSource })
    const empty = f.store.forComposer('agent')!.id
    const view = mount([empty], 'composer')
    await readyEditor()
    const cancel = screen.getByTestId('side-chat-cancel')
    expect(cancel.nextElementSibling).toContainElement(screen.getByTestId('side-chat-ask'))
    fireEvent.click(cancel)
    expect(f.store.get(empty)).toBeUndefined()
    expect(screen.queryByTestId('side-chat-card')).not.toBeInTheDocument()
    view.unmount()

    f.store.openComposer({ agentId: 'agent', source: btwSource, question: 'first' })
    const asked = f.store.forComposer('agent')!.id
    mount([asked], 'composer')
    await acceptQuestion(f)
    deliver(asked, btwSource, { id: f.ask.mock.calls[0]![1].turnId, answer: 'One.' })
    await readyEditor()
    expect(screen.getByTestId('side-chat-ask')).toBeInTheDocument()
    expect(screen.queryByTestId('side-chat-cancel')).not.toBeInTheDocument()
  })

  it.each(['inline', 'composer'] as const)('keeps the buttons and their focus while the text changes in the %s card', async (variant) => {
    const id = openCard()
    mount([id], variant)
    await readyEditor()
    const cancel = screen.getByTestId('side-chat-cancel')
    const ask = screen.getByTestId('side-chat-ask')
    cancel.focus()
    f.store.setQuestion(id, 'typed')
    expect(ask).toBeEnabled()
    expect(screen.getByTestId('side-chat-ask')).toBe(ask)
    expect(cancel).toHaveFocus()
  })

  it('copies an answer without the Clipboard API, and pastes it into the chat', async () => {
    const copied: string[] = []
    const clipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
    const execCommand = Object.getOwnPropertyDescriptor(document, 'execCommand')
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined })
    Object.defineProperty(document, 'execCommand', {
      configurable: true,
      value: () => {
        copied.push((document.activeElement as HTMLTextAreaElement).value)
        return true
      },
    })
    try {
      mount([savedCard([{ id: 't', answer: 'Use `min()`.', question: 'q' }])])
      fireEvent.click(screen.getByTestId('side-chat-copy'))
      expect(copied).toEqual(['Use `min()`.'])
      fireEvent.click(screen.getByTestId('side-chat-paste'))
      expect(insert).toHaveBeenCalledExactlyOnceWith('Use `min()`.')
    }
    finally {
      if (clipboard)
        Object.defineProperty(navigator, 'clipboard', clipboard)
      else
        Reflect.deleteProperty(navigator, 'clipboard')
      if (execCommand)
        Object.defineProperty(document, 'execCommand', execCommand)
      else
        Reflect.deleteProperty(document, 'execCommand')
    }
  })

  it('shows a failed turn with its sentence, and asks its question again', async () => {
    const id = savedCard([{ id: 't', question: 'first', answer: 'partial', state: SideChatTurnState.FAILED, failure: 'The answer took too long and was stopped.' }])
    f.store.setQuestion(id, 'typed')
    mount([id])
    expect(screen.getByTestId('side-chat-failure')).toHaveTextContent('The answer took too long and was stopped.')
    await waitFor(() => expect(screen.getByTestId('side-chat-answer')).toHaveTextContent('partial'))
    fireEvent.click(screen.getByTestId('side-chat-retry-turn'))
    expect(f.ask.mock.calls[0]![1].question).toBe('first')
    expect(f.store.get(id)!.question).toBe('typed')
  })

  it('offers Retry only after a question without an answer, and shows a refusal beside the text', async () => {
    const id = openCard()
    mount([id])
    f.store.setQuestion(id, 'first')
    f.store.ask(id)
    await failQuestion(f, lostError)
    fireEvent.click(screen.getByTestId('side-chat-retry'))
    expect(f.ask).toHaveBeenCalledTimes(2)
    await failQuestion(f, refusedError)
    expect(screen.getByTestId('side-chat-ask-failure')).toHaveTextContent(refusedError.message)
    expect(screen.queryByTestId('side-chat-retry')).not.toBeInTheDocument()
    expect(await readyEditor()).toHaveTextContent('first')
  })

  it('opens the tab only after the Worker holds the chat', async () => {
    const id = openCard()
    mount([id])
    f.store.setQuestion(id, 'first')
    f.store.ask(id)
    expect(screen.getByTestId('side-chat-open-tab')).toBeDisabled()
    await acceptQuestion(f)
    fireEvent.click(screen.getByTestId('side-chat-open-tab'))
    expect(host.openInTab).toHaveBeenCalledExactlyOnceWith('worker', id)
  })

  it('says why nobody can answer', () => {
    f.agents.mockReturnValue([])
    f.resolve.mockReturnValue(undefined)
    const id = openCard()
    f.store.setQuestion(id, 'typed')
    mount([id])
    expect(screen.getByTestId('side-chat-agent-trigger')).toBeDisabled()
    expect(screen.getByTestId('side-chat-agent-trigger')).toHaveTextContent('No agent')
    expect(screen.getByTestId('side-chat-ask')).toBeDisabled()
  })

  it('shows text typed in one copy of the card in the other one', async () => {
    const id = openCard()
    mount([id, id])
    const first = await readyEditor('side-chat-editor', 0)
    const second = await readyEditor('side-chat-editor', 1)
    pasteInto(first, 'Typed once.')
    await waitFor(() => expect(second).toHaveTextContent('Typed once.'))
    expect(first).toHaveTextContent('Typed once.')
    fireEvent.click(screen.getAllByTestId('side-chat-ask')[1]!)
    expect(f.ask).toHaveBeenCalledOnce()
  })

  it('shows comment text typed in one copy of the card in the other one', async () => {
    const id = savedCard([{ id: 't', answer: 'The answer.' }])
    mount([id, id])
    fireEvent.click(screen.getAllByTestId('side-chat-comment')[0]!)
    const first = await readyEditor('draft-comment-editor', 0)
    const second = await readyEditor('draft-comment-editor', 1)
    expect(first).toHaveTextContent('The answer.')
    pasteInto(first, ' And more.')
    await waitFor(() => expect(second.textContent).toBe(first.textContent))
    expect(first).toHaveTextContent('And more.')
  })

  describe('add as comment', () => {
    it('saves the anchor, the excerpt, the workspace of the chat, and the checkout of a relative path', async () => {
      const id = savedCard([{ id: 't1', answer: 'One.' }, { id: 't2', answer: 'Two.' }])
      mount([id])
      fireEvent.click(screen.getAllByTestId('side-chat-comment')[1]!)
      await readyEditor('draft-comment-editor')
      for (const button of screen.getAllByTestId('side-chat-comment'))
        expect(button).toBeDisabled()
      expect(screen.queryByTestId('side-chat-editor')).not.toBeInTheDocument()
      fireEvent.click(screen.getByTestId('draft-comment-submit'))
      await waitFor(() => expect(addComment).toHaveBeenCalledOnce())
      expect(addComment).toHaveBeenCalledWith('worker', {
        path: '/repo',
        comment: {
          workspaceId: 'ws-saved',
          anchor: codeSource.subject.value,
          quotedHunk: 'ceiling := 1\nreturn ceiling',
          body: 'Two.',
          attachments: [],
        },
      })
      await readyEditor()
      expect(f.store.get(id)!.commentDraft).toBeUndefined()
    })

    it('passes no checkout for an absolute path', async () => {
      const source = clone(SideChatSourceSchema, codeSource)
      const target = source.subject.case === 'anchor' ? source.subject.value.target : undefined
      if (target?.case === 'fileLines')
        target.value.filePath = '/tmp/notes.txt'
      mount([savedCard([{ id: 't', answer: 'One.' }], source)])
      fireEvent.click(screen.getByTestId('side-chat-comment'))
      await readyEditor('draft-comment-editor')
      fireEvent.click(screen.getByTestId('draft-comment-submit'))
      await waitFor(() => expect(addComment).toHaveBeenCalledOnce())
      expect(addComment.mock.calls[0]).not.toHaveProperty([1, 'path'])
    })

    it('keeps the text after a failed save, and asks before Escape discards it', async () => {
      addComment.mockRejectedValueOnce(new Error('offline'))
      const id = savedCard([{ id: 't', answer: 'One.' }])
      mount([id])
      fireEvent.click(screen.getByTestId('side-chat-comment'))
      const editor = await readyEditor('draft-comment-editor')
      fireEvent.click(screen.getByTestId('draft-comment-submit'))
      await waitFor(() => expect(addComment).toHaveBeenCalledOnce())
      expect(f.store.get(id)!.commentDraft!.body).toBe('One.')
      await waitFor(() => expect(screen.getByTestId('draft-comment-submit')).toBeEnabled())
      fireEvent.keyDown(editor, { key: 'Escape' })
      expect(screen.getByTestId('draft-comment-discard-confirm')).toBeInTheDocument()
      expect(f.store.get(id)!.card!.collapsed).toBe(false)
    })

    it('is absent without an anchor, and disabled in an archived workspace', () => {
      const plain = mount([savedCard([{ id: 't', answer: 'One.' }], selectionSource)])
      expect(screen.queryByTestId('side-chat-comment')).not.toBeInTheDocument()
      plain.unmount()
      f.store.close('saved')
      host.isWorkspaceArchived.mockReturnValue(true)
      mount([savedCard([{ id: 't', answer: 'One.' }])])
      expect(screen.getByTestId('side-chat-comment')).toBeDisabled()
      expect(host.isWorkspaceArchived).toHaveBeenCalledWith('ws-saved')
    })
  })

  describe('escape', () => {
    const press = () => {
      const event = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
      screen.getByTestId('side-chat-card').dispatchEvent(event)
      return event
    }

    it('closes an empty card, and asks before it loses text', () => {
      const id = openCard()
      mount([id])
      f.store.setQuestion(id, 'typed')
      expect(press().defaultPrevented).toBe(true)
      expect(screen.getByTestId('side-chat-discard-confirm')).toBeInTheDocument()
      press()
      expect(screen.queryByTestId('side-chat-discard-confirm')).not.toBeInTheDocument()
      expect(f.store.get(id)!.question).toBe('typed')
      fireEvent.click(screen.getByTestId('side-chat-close'))
      fireEvent.click(screen.getByTestId('side-chat-discard'))
      expect(screen.queryByTestId('side-chat-card')).not.toBeInTheDocument()
      const empty = openCard()
      mount([empty])
      press()
      expect(f.store.get(empty)).toBeUndefined()
    })

    it('collapses a card with a running answer and never stops it', () => {
      const id = savedCard([{ id: 't', question: 'first', state: SideChatTurnState.RUNNING }])
      mount([id])
      press()
      expect(f.store.get(id)!.card!.collapsed).toBe(true)
      expect(f.stop).not.toHaveBeenCalled()
      expect(screen.queryByTestId('side-chat-turn')).not.toBeInTheDocument()
      expect(screen.getByTestId('side-chat-card')).toHaveTextContent('first')
      fireEvent.click(screen.getByRole('button', { name: 'Expand Side Chat' }))
      expect(screen.getByTestId('side-chat-turn')).toBeInTheDocument()
    })

    it('leaves the key to the open agent picker', async () => {
      const id = openCard()
      mount([id])
      await readyEditor()
      openMenu('side-chat-agent')
      expect(press().defaultPrevented).toBe(false)
      expect(f.store.get(id)).toMatchObject({ card: { collapsed: false }, discard: undefined })

      // The key reaches the menu when the focus is in it, and the card must not act on it also.
      fireEvent.keyDown(screen.getByTestId('side-chat-agent'), { key: 'Escape' })
      expect(screen.getByTestId('side-chat-agent-trigger')).toHaveAttribute('aria-expanded', 'false')
      expect(f.store.get(id)?.card?.collapsed).toBe(false)
      expect(press().defaultPrevented).toBe(true)
      expect(f.store.get(id)).toBeUndefined()
    })

    it('leaves the key to an open completion list, which @, :, and & open and / does not', async () => {
      await Promise.all([loadEmojiDataset(), loadEntityDataset()])
      const listCommandsRpc = vi.fn(async () => create(ListAgentCommandsResponseSchema, {
        commands: [create(AgentCommandSchema, {
          name: 'explain',
          description: 'Explain this module',
          kind: AgentCommandKind.SKILL,
          source: AgentCommandSource.PROJECT,
          leadingText: '/explain ',
          availability: AgentCommandAvailability.AVAILABLE,
          userInvocable: true,
        })],
        origin: AgentCommandOrigin.LIVE,
        triggerPrefixes: ['/'],
        revision: 1n,
      }))
      resetSkillSourceCacheForTests(listCommandsRpc)
      setCompletionMentionsProviderForTests(() => [{ kind: 'memory', id: 'mem', label: 'Architecture Notes' }])
      const id = openCard()
      mount([id])
      const editor = await readyEditor()
      const pm = pasteInto(editor, '/exp')
      await flush()
      expect(screen.queryByRole('option')).toBeNull()
      expect(listCommandsRpc).not.toHaveBeenCalled()

      for (const [text, option] of [
        ['x @Arch', /Architecture Notes/],
        ['x @skill:exp', /\/explain/],
        ['x :sm', /:smile:/],
        ['x &mid', /&middot;/],
      ] as const) {
        pasteInto(editor, text)
        expect(await screen.findByRole('option', { name: option })).toBeInTheDocument()
        pm.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
        await waitFor(() => expect(screen.queryByRole('option')).toBeNull())
        expect(screen.queryByTestId('side-chat-discard-confirm')).not.toBeInTheDocument()
      }
      pm.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
      expect(screen.getByTestId('side-chat-discard-confirm')).toBeInTheDocument()
    })
  })

  // The editor reports its text once more while it unmounts. A callback that reads a stale prop then makes Solid
  // clean the same owner twice, and that throws.
  it('unmounts an editor with typed text without an error, for the question and for the comment', async () => {
    const id = openCard()
    mount([id])
    pasteInto(await readyEditor(), 'Not sent')
    await waitFor(() => expect(f.store.get(id)?.question).toBe('Not sent'))
    fireEvent.click(screen.getByTestId('side-chat-close'))
    fireEvent.click(screen.getByTestId('side-chat-discard'))
    expect(screen.queryByTestId('side-chat-card')).not.toBeInTheDocument()

    f.store.openSaved('worker', 'saved', { kind: 'code' })
    cleanup()
    mount(['saved'])
    deliver('saved', codeSource, { id: 'turn', answer: 'Because.' })
    fireEvent.click(screen.getByTestId('side-chat-comment'))
    pasteInto(await readyEditor('draft-comment-editor'), 'More ')
    f.store.close('saved')
    expect(screen.queryByTestId('side-chat-card')).not.toBeInTheDocument()
  })

  it('keeps a deleted chat with unsent text, and says so', () => {
    const id = savedCard([{ id: 't', answer: 'One.' }])
    f.store.setQuestion(id, 'typed')
    mount([id])
    f.openWatches()[0]!.handlers.onEnd(deletedError)
    expect(screen.getByTestId('side-chat-deleted')).toHaveTextContent('This side chat was deleted.')
    expect(screen.getByTestId('side-chat-ask')).toBeDisabled()
  })

  it('shows one conversation without a header in the tab', async () => {
    f.store.observe('worker', 'saved')
    deliver('saved', codeSource, { id: 't', question: '**Why**?', answer: 'One.' })
    render(() => (
      <PreferencesProvider>
        <SideChatsContext.Provider value={f.store}>
          <SideChatView chatId="saved" variant="tab" askRefusal="Open an agent on Laptop to ask a follow-up." />
        </SideChatsContext.Provider>
      </PreferencesProvider>
    ))
    expect(screen.queryByRole('group', { name: 'Side Chat' })).not.toBeInTheDocument()
    expect(screen.getByTestId('side-chat-source')).toHaveTextContent('src/backoff.go, lines 18-19')
    await waitFor(() => expect(screen.getByTestId('side-chat-question').querySelector('strong')).toHaveTextContent('Why'))
    expect(screen.getByTestId('side-chat-ask-refusal')).toHaveTextContent('Open an agent on Laptop to ask a follow-up.')
    expect(screen.queryByTestId('side-chat-editor')).not.toBeInTheDocument()
  })

  describe('settings', () => {
    const model = () => screen.getByTestId('launcher-model-picker-trigger')
    const effort = () => screen.queryByTestId('side-chat-effort-trigger')
    const choose = (provider: AgentProvider, id: string) => {
      openMenu('launcher-model-picker')
      const toggle = screen.queryByTestId(`launcher-provider-toggle-${provider}`)
      if (toggle?.getAttribute('aria-expanded') === 'false')
        fireEvent.click(toggle)
      fireEvent.click(screen.getByTestId(`launcher-model-option-${provider}-${id}`))
    }

    it('starts with the settings of the agent, and sends the ones that the user chose', async () => {
      const id = openCard()
      f.store.setQuestion(id, 'Why?')
      mount([id])
      expect(screen.getByTestId('side-chat-agent-trigger')).toHaveTextContent('About:')
      expect(model()).toHaveTextContent('Model opus')
      expect(model()).not.toHaveTextContent('Claude Code')
      expect(effort()).toHaveTextContent('High')
      openMenu('launcher-model-picker')
      expect(screen.queryByTestId(`agent-provider-option-${AgentProvider.HERMES}`)).not.toBeInTheDocument()
      choose(AgentProvider.CODEX, 'sol')
      expect(model()).toHaveTextContent('Model sol')
      // The effort of Claude Code never reaches Codex.
      expect(f.store.settings(id)).toEqual({ provider: AgentProvider.CODEX, options: { model: 'sol' } })
      openMenu('side-chat-effort')
      fireEvent.click(screen.getByTestId('side-chat-effort-medium'))
      fireEvent.click(screen.getByTestId('side-chat-ask'))
      expect(f.ask.mock.lastCall![1]).toMatchObject({ provider: AgentProvider.CODEX, options: { model: 'sol', effort: 'medium' } })
    })

    it('has no effort menu for a model without levels, and drops the effort', () => {
      const id = openCard()
      mount([id])
      choose(AgentProvider.CLAUDE_CODE, 'haiku')
      expect(effort()).not.toBeInTheDocument()
      expect(f.store.settings(id)).toEqual({ provider: AgentProvider.CLAUDE_CODE, options: { model: 'haiku' } })
    })

    it('keeps the choice of a provider that went away, and says why nobody can ask', () => {
      offered = [sideChatProvider(AgentProvider.CLAUDE_CODE, { opus: [] })]
      const id = openCard()
      f.store.setQuestion(id, 'Why?')
      f.store.setChoice(id, { provider: AgentProvider.CODEX, options: { model: 'sol' } })
      mount([id])
      expect(model()).toHaveAccessibleName(/^Codex/)
      const ask = screen.getByTestId('side-chat-ask')
      expect(ask).toBeDisabled()
      vi.useFakeTimers()
      try {
        expect(hoverForTooltip(ask)).toHaveTextContent('Codex cannot answer on this Worker.')
      }
      finally {
        vi.useRealTimers()
      }
      choose(AgentProvider.CLAUDE_CODE, 'opus')
      expect(ask).toBeEnabled()
    })

    it('shows both menus without the agent above the composer', () => {
      f.store.openComposer({ agentId: 'agent', source: btwSource })
      mount([f.store.forComposer('agent')!.id], 'composer')
      expect(screen.queryByTestId('side-chat-agent-trigger')).not.toBeInTheDocument()
      expect(model()).toBeInTheDocument()
      expect(effort()).toBeInTheDocument()
    })

    it('shows what answered, and the provider only when it is not the one of the agent', () => {
      mount([savedCard([
        { id: 'own', answer: 'One.', model: 'opus', options: { model: 'opus', effort: 'low' } },
        { id: 'other', answer: 'Two.', model: 'sol', agentProvider: AgentProvider.CODEX, options: { model: 'sol' } },
      ])])
      const [own, other] = screen.getAllByTestId('side-chat-turn')
      expect(within(own!).getByTestId('side-chat-turn-meta')).toHaveTextContent('Model opus · Low · 0ms')
      expect(within(own!).queryByTestId('side-chat-turn-provider')).not.toBeInTheDocument()
      expect(within(other!).getByTestId('side-chat-turn-meta')).toHaveTextContent('Model sol · 0ms')
      expect(within(other!).getByRole('img', { name: 'Codex' })).toBeInTheDocument()
    })
  })
})
