import type { BrowserAgentDirectory } from '~/components/browser/BrowserBindMenu'
import { vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'

/** The agents of a workspace with one idle agent, `agent-1`, that takes no steer. */
export function fakeAgentDirectory(overrides: Partial<BrowserAgentDirectory> = {}): BrowserAgentDirectory {
  return {
    agents: () => [{ type: TabType.AGENT, id: 'agent-1', workspaceId: 'ws-1', title: 'Claude', workingDir: '/repo' }],
    branchOf: () => ({ key: 'main', label: 'main' }),
    isWorking: () => false,
    canSteer: () => false,
    openAgentOnBranch: vi.fn(async () => undefined),
    ...overrides,
  }
}
