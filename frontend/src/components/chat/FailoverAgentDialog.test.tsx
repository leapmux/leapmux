import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { expect, it, vi } from 'vitest'
import { AgentProvider, AvailableAgentProviderSchema, FailoverAgentResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { FailoverAgentDialog } from './FailoverAgentDialog'

vi.mock('~/hooks/useAvailableProviders', () => ({
  useAvailableProviders: () => ({
    providers: () => [AgentProvider.CLAUDE_CODE, AgentProvider.CODEX],
    records: () => [AgentProvider.CLAUDE_CODE, AgentProvider.CODEX].map(provider => create(AvailableAgentProviderSchema, { provider })),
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
      queuedCount={1}
      onClose={() => {}}
      onFailover={failover}
      onReplaced={replaced}
    />
  ))
  const submit = screen.getByRole('button', { name: 'Fail Over' })
  await waitFor(() => expect(submit).toBeEnabled())
  fireEvent.click(submit)
  await waitFor(() => expect(replaced).toHaveBeenCalledOnce())
  expect(failover).toHaveBeenCalledOnce()
  expect(failover.mock.calls[0]?.[0]).toMatchObject({ agentId: 'source', targetProvider: AgentProvider.CODEX, handoffNote: 'The turn failed.' })
})
