/**
 * A machine for the form of an Automation: some programs, a repository in each folder below `/src`, and some shells. A test
 * mocks `~/api/workerRpc` with `automationWorkerRpc`.
 */

import type { MessageInitShape } from '@bufbuild/protobuf'
import type { GetAutomationResponse, ListAutomationVersionsRequestSchema, ListAutomationVersionsResponse, PreviewAutomationTimeRequestSchema, PreviewAutomationTimeResponse, SaveAutomationRequestSchema, SaveAutomationResponse, TestAutomationCommandRequestSchema, TestAutomationCommandResponse } from '~/generated/proto/leapmux/v1/automation_pb'
import type { GetMemoryTidyStatusResponse } from '~/generated/proto/leapmux/v1/memory_pb'
import { create } from '@bufbuild/protobuf'
import { vi } from 'vitest'
import { AgentProvider, ListAvailableProvidersResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { GetMemoryTidyStatusResponseSchema } from '~/generated/proto/leapmux/v1/memory_pb'
import { catalogWith } from './roles'

export const REPOSITORY = '/src/payments-api'

const branches = [
  { name: 'main', isRemote: false },
  { name: 'release/1.4', isRemote: false },
  { name: 'origin/main', isRemote: true, checkoutBranch: 'main' },
]

/** The calls that the form makes by itself. */
export const automationWorkerRpc = {
  workerAgent: {
    listAvailableProviders: vi.fn(async () => create(ListAvailableProvidersResponseSchema, {
      providers: [
        catalogWith(AgentProvider.CLAUDE_CODE, { model: ['opus', 'haiku'], effort: ['medium', 'high'], permissionMode: ['default', 'auto', 'bypass', 'plan'] }),
        catalogWith(AgentProvider.CODEX, { model: ['gpt-6'] }),
        catalogWith(AgentProvider.PI, { model: ['glm'] }),
        catalogWith(AgentProvider.MUSE_CODE, { model: ['muse'] }),
      ],
    })),
    listAgentSessions: vi.fn(async () => ({ sessions: [] })),
    refreshProviderOptionCatalog: vi.fn(async () => ({})),
  },
  workerGit: {
    getGitInfo: vi.fn(async (_workerId: string, { path }: { path: string }) => {
      const isGitRepo = path.startsWith('/src/')
      return { isGitRepo, isRepoRoot: isGitRepo, isWorktreeRoot: false, repoRoot: path, repoDirName: path.split('/').at(-1), currentBranch: 'main', attachedBranch: 'main', errorHint: '' }
    }),
    listGitBranches: vi.fn(async () => ({ branches, currentBranch: 'main', attachedBranch: 'main' })),
    listGitWorktrees: vi.fn(async () => ({ worktrees: [{ path: REPOSITORY, branch: 'main', isMain: true }, { path: '/src/fix', branch: 'fix', isMain: false }] })),
    getGitWorkingTreeState: vi.fn(async () => ({ isDirty: true })),
  },
  workerTerminal: { listAvailableShells: vi.fn(async () => ({ shells: ['/bin/zsh', '/bin/bash', '/bin/tcsh', '/opt/nu', 'C:\\Windows\\cmd.exe'], defaultShell: '/bin/zsh' })) },
  workerSystem: { getWorkerSystemInfo: vi.fn(async (id: string) => ({ name: id, homeDir: '/home/kim' })) },
  workerFile: { statFile: vi.fn(async () => ({})), listDirectory: vi.fn(async () => ({ listings: [{ path: '', entries: [], truncated: false, totalEntries: 0 }] })) },
  workerPrivate: { listScratchFolders: vi.fn(async () => ({ folders: [], nextAfterId: '' })) },
  workerMemory: {
    getMemoryTidyStatus: vi.fn<(workerId: string, request: object) => Promise<GetMemoryTidyStatusResponse>>(async () => create(GetMemoryTidyStatusResponseSchema, {
      changedEntries: 23,
      changedLevels: 6,
      runs: 1,
      repositories: 7,
      repositoriesWithFolder: 5,
      minChanges: 10,
    })),
  },
  /** What the host of the form calls. A test gives the answers. */
  workerAutomation: {
    getAutomation: vi.fn<(workerId: string, request: { automationId: string }, options?: { signal: AbortSignal }) => Promise<GetAutomationResponse>>(),
    listAutomationVersions: vi.fn<(workerId: string, request: MessageInitShape<typeof ListAutomationVersionsRequestSchema>, options?: { signal: AbortSignal }) => Promise<ListAutomationVersionsResponse>>(),
    saveAutomation: vi.fn<(workerId: string, request: MessageInitShape<typeof SaveAutomationRequestSchema>) => Promise<SaveAutomationResponse>>(),
    testAutomationCommand: vi.fn<(workerId: string, request: MessageInitShape<typeof TestAutomationCommandRequestSchema>, options: { signal: AbortSignal }) => Promise<TestAutomationCommandResponse>>(),
    previewAutomationTime: vi.fn<(workerId: string, request: MessageInitShape<typeof PreviewAutomationTimeRequestSchema>, options: { signal: AbortSignal }) => Promise<PreviewAutomationTimeResponse>>(),
  },
}
