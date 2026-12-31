import type { MemoryView } from './memoryView'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PreferencesProvider } from '~/context/PreferencesContext'
import {
  AgentCommandAvailability,
  AgentCommandKind,
  AgentCommandOrigin,
  AgentCommandSchema,
  AgentCommandSource,
  AgentProvider,
  ListAgentCommandsResponseSchema,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { setCompletionMentionsProviderForTests } from '~/lib/completion/sources/mentionSource'
import { resetSkillSourceCacheForTests } from '~/lib/completion/sources/skillSource'
import { loadEmojiDataset, loadEntityDataset } from '~/lib/completion/unicodeLoader'
import { MemoryEntryForm } from './MemoryEntryForm'
import { memoryLevelCompletionTarget, MemoryTextEditor, resolveMemoryCompletionTarget } from './MemoryTextEditor'
import { MemoryViewContext } from './memoryView'

function pasteTextIntoProseMirror(editorHost: HTMLElement, text: string): void {
  const pm = editorHost.querySelector('.ProseMirror') as HTMLElement
  expect(pm).toBeTruthy()
  pm.focus()
  const clipboardData = {
    getData: (type: string) => (type === 'text/plain' ? text : ''),
    items: [],
    files: [],
    types: ['text/plain'],
  }
  const event = new Event('paste', { bubbles: true, cancelable: true })
  Object.defineProperty(event, 'clipboardData', { value: clipboardData })
  pm.dispatchEvent(event)
}

function fakeView(workerId: string): MemoryView {
  return {
    store: { workerId: () => workerId },
    writer: { start: () => true, finish: () => {} },
  } as unknown as MemoryView
}

describe('MemoryTextEditor and MemoryEntryForm completion context', () => {
  afterEach(() => {
    resetSkillSourceCacheForTests()
    setCompletionMentionsProviderForTests(undefined)
    document.body.innerHTML = ''
  })

  it('derives workspaceId only for workspace levels and merges MemoryViewContext workerId', () => {
    expect(memoryLevelCompletionTarget('workspace:ws-42', 'w-1')).toEqual({
      workerId: 'w-1',
      workspaceId: 'ws-42',
    })
    expect(memoryLevelCompletionTarget('repository:github.com/acme/app', 'w-1')).toEqual({
      workerId: 'w-1',
      workspaceId: undefined,
    })
    expect(memoryLevelCompletionTarget('user:', '')).toEqual({
      workerId: undefined,
      workspaceId: undefined,
    })

    expect(resolveMemoryCompletionTarget(undefined, fakeView('w-ctx'))).toEqual({
      workerId: 'w-ctx',
      provider: AgentProvider.UNSPECIFIED,
    })
    expect(resolveMemoryCompletionTarget({ workspaceId: 'ws-9' }, fakeView('w-ctx'))).toEqual({
      workspaceId: 'ws-9',
      workerId: 'w-ctx',
      provider: AgentProvider.UNSPECIFIED,
    })
    expect(resolveMemoryCompletionTarget({ workerId: 'w-explicit', workspaceId: 'ws-9' }, fakeView('w-ctx'))).toEqual({
      workerId: 'w-explicit',
      workspaceId: 'ws-9',
      provider: AgentProvider.UNSPECIFIED,
    })
  })

  it('inherits workerId from MemoryViewContext so @skill mentions load in MemoryTextEditor and MemoryEntryForm without explicit completionTarget', async () => {
    await Promise.all([loadEmojiDataset(), loadEntityDataset()])
    const listCommandsRpc = vi.fn(async () => create(ListAgentCommandsResponseSchema, {
      commands: [
        create(AgentCommandSchema, {
          name: 'audit-policy',
          description: 'Check release policy',
          kind: AgentCommandKind.SKILL,
          source: AgentCommandSource.USER,
          leadingText: '/audit-policy ',
          availability: AgentCommandAvailability.AVAILABLE,
          userInvocable: true,
        }),
      ],
      origin: AgentCommandOrigin.PREDICTED,
      triggerPrefixes: ['/'],
      revision: 1n,
    }))
    resetSkillSourceCacheForTests(listCommandsRpc)
    setCompletionMentionsProviderForTests(() => [
      { kind: 'tab', id: 'tab-1', label: 'Ephemeral Policy Tab', workerId: 'w-ctx' },
      { kind: 'memory', id: 'mem-1', label: 'Durable Policy Note' },
    ])

    const view = fakeView('w-ctx')
    render(() => (
      <PreferencesProvider>
        <MemoryViewContext.Provider value={view}>
          <MemoryEntryForm
            label="Edit Entry"
            title="Initial"
            text=""
            maxBytes={4096}
            block={undefined}
            what="the entry"
            onSave={vi.fn(async () => 'saved' as const)}
            onSaved={vi.fn()}
            onCancel={vi.fn()}
            onDirty={vi.fn()}
          />
        </MemoryViewContext.Provider>
      </PreferencesProvider>
    ))

    const editorHost = await screen.findByTestId('memory-text-editor')
    await waitFor(() => expect(editorHost.querySelector('.ProseMirror')).toBeTruthy())

    // `@skill:` inherits workerId from MemoryViewContext and loads skills.
    pasteTextIntoProseMirror(editorHost, '@skill:aud')
    const option = await screen.findByRole('option', { name: /\/audit-policy/ })
    expect(option).toBeInTheDocument()
    expect(listCommandsRpc).toHaveBeenCalledWith('w-ctx', expect.anything())

    // Title input supports `:` emoji and `&` character auto-replace without `@` or `/`.
    const titleInput = screen.getByLabelText('Title') as HTMLInputElement
    titleInput.value = ':laugh:'
    titleInput.setSelectionRange(7, 7)
    fireEvent.input(titleInput)
    expect(titleInput.value).toBe('😆')
    titleInput.value = '&middot;'
    titleInput.setSelectionRange(8, 8)
    fireEvent.input(titleInput)
    expect(titleInput.value).toBe('·')
  })

  it('keeps leading / closed in MemoryTextEditor while prioritizing durable mentions over ephemeral tabs', async () => {
    setCompletionMentionsProviderForTests(() => [
      { kind: 'tab', id: 'tab-1', label: 'Policy Tab', workerId: 'w-ctx' },
      { kind: 'memory', id: 'mem-1', label: 'Policy Note' },
    ])

    render(() => (
      <PreferencesProvider>
        <MemoryViewContext.Provider value={fakeView('w-ctx')}>
          <MemoryTextEditor
            label="Text"
            initialText=""
            maxBytes={4096}
            readOnly={false}
            autoFocus={false}
            completionTarget={() => memoryLevelCompletionTarget('workspace:ws-7', 'w-ctx')}
            onChange={vi.fn()}
            onSave={vi.fn()}
          />
        </MemoryViewContext.Provider>
      </PreferencesProvider>
    ))

    const editorHost = await screen.findByTestId('memory-text-editor')
    await waitFor(() => expect(editorHost.querySelector('.ProseMirror')).toBeTruthy())

    pasteTextIntoProseMirror(editorHost, '/audit')
    await Promise.resolve()
    expect(screen.queryByRole('option')).toBeNull()

    pasteTextIntoProseMirror(editorHost, 'x @Policy')
    const options = await screen.findAllByRole('option')
    expect(options[0]).toHaveTextContent('Policy Note')
  })
})
