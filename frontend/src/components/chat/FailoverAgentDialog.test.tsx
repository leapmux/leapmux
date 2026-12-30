import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { expect, it, vi } from 'vitest'
import { AgentProvider, AvailableAgentProviderSchema, FailoverAgentResponseSchema, RoleAgentSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { FailoverAgentDialog } from './FailoverAgentDialog'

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
  render(() => (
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
  expect(details.getByRole('status')).toHaveTextContent('Inputs that depend on the previous provider session stay with that attempt.')
  const submit = screen.getByRole('button', { name: 'Fail Over' })
  await waitFor(() => expect(submit).toBeEnabled())
  fireEvent.click(submit)
  await waitFor(() => expect(replaced).toHaveBeenCalledOnce())
  expect(failover).toHaveBeenCalledOnce()
  expect(failover.mock.calls[0]?.[0]).toMatchObject({ agentId: 'source', targetProvider: AgentProvider.CODEX, handoffNote: 'The turn failed.' })
})

it('preselects and submits a saved extra option from the replacement role', async () => {
  const failover = vi.fn().mockResolvedValue(create(FailoverAgentResponseSchema, { replacedAgentId: 'source' }))
  render(() => (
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
