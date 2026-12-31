import { create } from '@bufbuild/protobuf'
import { fireEvent, screen, waitFor, within } from '@solidjs/testing-library'
import { afterEach, expect, it, vi } from 'vitest'
import { AgentInputKind, AgentProvider, AvailableAgentProviderSchema, FailoverAgentResponseSchema, QueuedAgentInputSchema, RoleAgentSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { setCompletionMentionsProviderForTests } from '~/lib/completion/sources/mentionSource'
import { renderWithPreferences } from '~/test-support/preferencesProvider'
import { countFailoverPendingInputs, FailoverAgentDialog } from './FailoverAgentDialog'

vi.mock('~/hooks/useAvailableProviders', () => ({
  useAvailableProviders: () => ({
    providers: () => [AgentProvider.CLAUDE_CODE, AgentProvider.CODEX],
    records: () => [AgentProvider.CLAUDE_CODE, AgentProvider.CODEX].map(provider => create(AvailableAgentProviderSchema, { provider, optionGroups: provider === AgentProvider.CODEX
      ? [{ id: 'permission_profile', label: 'Sandbox', options: [{ id: ':workspace', name: 'Workspace' }, { id: ':read-only', name: 'Read Only' }] }]
      : [] })),
    loading: () => false,
    refresh: vi.fn(),
    refreshWithCatalogs: vi.fn(),
    refreshingProvider: () => false,
    refreshProviderCatalog: vi.fn(),
  }),
}))

it('preselects another provider and sends the handoff once', async () => {
  const failover = vi.fn().mockResolvedValue(create(FailoverAgentResponseSchema, { replacedAgentId: 'source' }))
  const replaced = vi.fn()
  renderWithPreferences(() => (
    <FailoverAgentDialog
      tab={{ type: TabType.AGENT, id: 'source', workspaceId: 'workspace', tileId: 'tile', workerId: 'worker', agentProvider: AgentProvider.CLAUDE_CODE, failedTurnSummary: 'The turn failed.' }}
      childCount={2}
      pendingInputCount={1}
      onClose={() => {}}
      onFailover={failover}
      onReplaced={replaced}
    />
  ))
  const details = within(screen.getByRole('dialog'))
  const pending = details.getByText('Pending on this attempt')
  expect(pending.nextElementSibling).toHaveTextContent('1 message')
  expect(details.getByText('Carried over').nextElementSibling).toHaveTextContent(/^2 child tabs$/)
  expect(details.getByRole('status')).toHaveTextContent('Inputs that depend on the previous agent session stay with that attempt.')
  const submit = screen.getByRole('button', { name: 'Fail Over' })
  await waitFor(() => expect(submit).toBeEnabled())
  fireEvent.click(submit)
  await waitFor(() => expect(replaced).toHaveBeenCalledOnce())
  expect(failover).toHaveBeenCalledOnce()
  expect(failover.mock.calls[0]?.[0]).toMatchObject({ agentId: 'source', targetProvider: AgentProvider.CODEX, handoffNote: 'The turn failed.' })
})

it('preselects and submits a saved extra option from the replacement role', async () => {
  const failover = vi.fn().mockResolvedValue(create(FailoverAgentResponseSchema, { replacedAgentId: 'source' }))
  renderWithPreferences(() => (
    <FailoverAgentDialog
      tab={{ type: TabType.AGENT, id: 'source', workspaceId: 'workspace', tileId: 'tile', workerId: 'worker', agentProvider: AgentProvider.CLAUDE_CODE }}
      roleChoices={[
        create(RoleAgentSchema, { provider: AgentProvider.CLAUDE_CODE }),
        create(RoleAgentSchema, { provider: AgentProvider.CODEX, options: { permission_profile: ':workspace' } }),
      ]}
      childCount={0}
      pendingInputCount={0}
      onClose={() => {}}
      onFailover={failover}
      onReplaced={() => {}}
    />
  ))
  await waitFor(() => expect(screen.getByRole('button', { name: 'Fail Over' })).toBeEnabled())
  fireEvent.click(screen.getByRole('button', { name: 'Fail Over' }))
  await waitFor(() => expect(failover).toHaveBeenCalledWith(expect.objectContaining({
    options: { permission_profile: ':workspace' },
  }), expect.any(AbortSignal)))
})

it('excludes queued auto-retry items from pendingInputCount', () => {
  const items = [
    create(QueuedAgentInputSchema, { id: 'user-1', kind: AgentInputKind.USER_MESSAGE }),
    create(QueuedAgentInputSchema, { id: 'retry-usage', kind: AgentInputKind.AUTO_RETRY_USAGE_LIMIT }),
    create(QueuedAgentInputSchema, { id: 'retry-server', kind: AgentInputKind.AUTO_RETRY_SERVER_ERROR }),
    create(QueuedAgentInputSchema, { id: 'agent-1', kind: AgentInputKind.AGENT_MESSAGE }),
  ]
  expect(countFailoverPendingInputs(undefined)).toBe(0)
  expect(countFailoverPendingInputs([])).toBe(0)
  expect(countFailoverPendingInputs(items)).toBe(2)

  renderWithPreferences(() => (
    <FailoverAgentDialog
      tab={{ type: TabType.AGENT, id: 'source', workspaceId: 'workspace', tileId: 'tile', workerId: 'worker', agentProvider: AgentProvider.CLAUDE_CODE }}
      childCount={0}
      pendingInputCount={countFailoverPendingInputs(items)}
      onClose={() => {}}
      onFailover={vi.fn()}
      onReplaced={() => {}}
    />
  ))
  const details = within(screen.getByRole('dialog'))
  expect(details.getByText('Pending on this attempt').nextElementSibling).toHaveTextContent('2 messages')
})

afterEach(() => {
  setCompletionMentionsProviderForTests(undefined)
})

it('wires @ completion into the handoff note, updates requestId via edit, blocks /, and consumes Escape before closing the dialog', async () => {
  setCompletionMentionsProviderForTests(() => [
    { kind: 'memory', id: 'mem_failover', label: 'Handoff Guide' },
  ])
  const onClose = vi.fn()
  const failover = vi.fn()
    .mockRejectedValueOnce(new Error('temporary error'))
    .mockResolvedValueOnce(create(FailoverAgentResponseSchema, { replacedAgentId: 'source' }))

  renderWithPreferences(() => (
    <FailoverAgentDialog
      tab={{ type: TabType.AGENT, id: 'source', workspaceId: 'workspace', tileId: 'tile', workerId: 'worker', agentProvider: AgentProvider.CLAUDE_CODE }}
      childCount={0}
      pendingInputCount={0}
      onClose={onClose}
      onFailover={failover}
      onReplaced={() => {}}
    />
  ))

  const submit = screen.getByRole('button', { name: 'Fail Over' })
  await waitFor(() => expect(submit).toBeEnabled())
  fireEvent.click(submit)
  await waitFor(() => expect(failover).toHaveBeenCalledTimes(1))
  const firstRequestId = failover.mock.calls[0]?.[0]?.requestId

  const note = screen.getByLabelText('Handoff note (optional)') as HTMLTextAreaElement
  // Leading `/` does not open skill completion in handoff notes.
  note.value = '/compact'
  note.setSelectionRange(8, 8)
  fireEvent.input(note)
  expect(screen.queryByRole('option')).toBeNull()

  // `@` opens mention completion, and Escape dismisses the popup without closing the dialog.
  note.value = 'See @Hand'
  note.setSelectionRange(9, 9)
  fireEvent.input(note)
  await screen.findByRole('option')
  const esc = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
  note.dispatchEvent(esc)
  expect(esc.defaultPrevented).toBe(true)
  expect(onClose).not.toHaveBeenCalled()

  // Accepting `@Hand` routes through `edit(...)`, updating both handoffNote and requestId.
  note.value = 'Check @Hand'
  note.setSelectionRange(11, 11)
  fireEvent.input(note)
  await screen.findByRole('option')
  note.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
  expect(note.value).toBe('Check [Handoff Guide](leapmux:memory/mem_failover) ')

  fireEvent.click(submit)
  await waitFor(() => expect(failover).toHaveBeenCalledTimes(2))
  expect(failover.mock.calls[1]?.[0]).toMatchObject({
    handoffNote: 'Check [Handoff Guide](leapmux:memory/mem_failover) ',
  })
  expect(failover.mock.calls[1]?.[0]?.requestId).not.toBe(firstRequestId)
})
