import type { MemoryView } from './memoryView'
import { create } from '@bufbuild/protobuf'
import { fireEvent, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  AgentCommandAvailability,
  AgentCommandKind,
  AgentCommandOrigin,
  AgentCommandSchema,
  AgentCommandSource,
  ListAgentCommandsResponseSchema,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { setCompletionMentionsProviderForTests } from '~/lib/completion/sources/mentionSource'
import { resetSkillSourceCacheForTests } from '~/lib/completion/sources/skillSource'
import { loadEmojiDataset } from '~/lib/completion/unicodeLoader'
import { renderWithPreferences } from '~/test-support/preferencesProvider'
import { MemoryConflict } from './MemoryConflict'
import { MemoryViewContext } from './memoryView'

const fakeMemoryView = {
  writer: {
    start: () => true,
    finish: () => {},
  },
} as unknown as MemoryView

describe('MemoryConflict', () => {
  afterEach(() => {
    resetSkillSourceCacheForTests()
    setCompletionMentionsProviderForTests(undefined)
    document.body.innerHTML = ''
  })

  it('dismisses an open completion popover on Escape before calling onCancel, and supports mention acceptance and auto-replace', async () => {
    await loadEmojiDataset()
    setCompletionMentionsProviderForTests(() => [
      { kind: 'memory', id: 'mem_policy', label: 'Release Policy' },
    ])

    const onCancel = vi.fn()
    renderWithPreferences(() => (
      <MemoryViewContext.Provider value={fakeMemoryView}>
        <MemoryConflict
          text="Another device changed this entry."
          now={{ title: 'Policy', text: 'Their text' }}
          mine={{ title: 'Policy', text: '' }}
          hasTitle
          maxBytes={4096}
          block={undefined}
          what="the entry"
          onKeepTheirs={vi.fn()}
          onCancel={onCancel}
          onSaveMine={vi.fn(async () => 'saved' as const)}
          onSaved={vi.fn()}
          onConflict={vi.fn()}
        />
      </MemoryViewContext.Provider>
    ))

    const textarea = screen.getByLabelText('Yours') as HTMLTextAreaElement
    textarea.value = 'See @Rel'
    textarea.setSelectionRange(8, 8)
    fireEvent.input(textarea)
    await screen.findByRole('option')

    // First Escape closes the completion popover without cancelling the conflict editor.
    const esc = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
    textarea.dispatchEvent(esc)
    expect(esc.defaultPrevented).toBe(true)
    expect(onCancel).not.toHaveBeenCalled()

    // Second Escape (with popup closed) cancels MemoryConflict.
    const esc2 = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
    textarea.dispatchEvent(esc2)
    expect(onCancel).toHaveBeenCalledOnce()

    // Move off the dismissed token, then open `@` again and accept the mention.
    textarea.value = 'See '
    textarea.setSelectionRange(4, 4)
    fireEvent.input(textarea)
    textarea.value = 'See @Rel'
    textarea.setSelectionRange(8, 8)
    fireEvent.input(textarea)
    await screen.findByRole('option')
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    expect(textarea.value).toBe('See [Release Policy](leapmux:memory/mem_policy) ')

    // Closing-delimiter emoji auto-replace + 1-Backspace revert.
    textarea.value = ':laugh:'
    textarea.setSelectionRange(7, 7)
    fireEvent.input(textarea)
    expect(textarea.value).toBe('😆')
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Backspace', bubbles: true, cancelable: true }))
    expect(textarea.value).toBe(':laugh:')
  })

  it('inherits workerId from MemoryViewContext so @skill mentions load inside MemoryConflict', async () => {
    const listCommandsRpc = vi.fn(async () => create(ListAgentCommandsResponseSchema, {
      commands: [
        create(AgentCommandSchema, {
          name: 'release-check',
          description: 'Verify release checklist',
          kind: AgentCommandKind.SKILL,
          source: AgentCommandSource.USER,
          leadingText: '/release-check ',
          availability: AgentCommandAvailability.AVAILABLE,
          userInvocable: true,
        }),
      ],
      origin: AgentCommandOrigin.PREDICTED,
      triggerPrefixes: ['/'],
      revision: 1n,
    }))
    resetSkillSourceCacheForTests(listCommandsRpc)

    const viewWithWorker = {
      store: { workerId: () => 'w-mem' },
      writer: {
        start: () => true,
        finish: () => {},
      },
    } as unknown as MemoryView

    renderWithPreferences(() => (
      <MemoryViewContext.Provider value={viewWithWorker}>
        <MemoryConflict
          text="Another device changed this entry."
          now={{ title: 'Policy', text: 'Their text' }}
          mine={{ title: 'Policy', text: '' }}
          hasTitle
          maxBytes={4096}
          block={undefined}
          what="the entry"
          onKeepTheirs={vi.fn()}
          onCancel={vi.fn()}
          onSaveMine={vi.fn(async () => 'saved' as const)}
          onSaved={vi.fn()}
          onConflict={vi.fn()}
        />
      </MemoryViewContext.Provider>
    ))

    const textarea = screen.getByLabelText('Yours') as HTMLTextAreaElement
    textarea.value = 'Use @skill:rel'
    textarea.setSelectionRange(14, 14)
    fireEvent.input(textarea)

    const option = await screen.findByRole('option', { name: /\/release-check/ })
    expect(option).toBeInTheDocument()
    expect(listCommandsRpc).toHaveBeenCalledWith('w-mem', expect.anything())
  })
})
