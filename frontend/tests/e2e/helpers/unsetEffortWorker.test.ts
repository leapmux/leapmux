import type { Page } from '@playwright/test'
import type { ManagedNativeScenarioContext } from './nativeScenario'
import type { PrivateWorkerNativeContext } from './unsetEffortWorker'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { withNativeWorker } from './nativeWorker'
import { createServerOutput } from './serverOutput'
import { withUnsetEffortWorker } from './unsetEffortWorker'

vi.mock('./nativeWorker', () => ({
  withNativeWorker: vi.fn(),
}))

const native = {
  page: {} as Page,
  modelScript: {} as never,
  provider: AgentProvider.CODEX,
  providerAgent: { provider: AgentProvider.CODEX, prefix: 'codex-e2e' },
  leapmuxServer: {
    hubUrl: 'http://hub.test',
    adminToken: 'suite-token',
    workerId: 'suite-worker',
    agentEnv: { HOME: '/suite/home', LEAPMUX_CODEX_DEFAULT_EFFORT: 'medium' },
  },
  workspaceId: 'suite-workspace',
} satisfies ManagedNativeScenarioContext

/** Start the private Worker as the real one does: hand `use` the server with the private Worker ID and environment. */
function startWorker(): void {
  vi.mocked(withNativeWorker).mockImplementation(async (server, options, use) => {
    await use({
      server: {
        ...server,
        workerId: 'private-worker',
        agentEnv: {
          ...server.agentEnv,
          ...options.env,
        } as Record<string, string>,
      },
      workerId: 'private-worker',
      dataDir: '/private/data',
      output: createServerOutput(),
    }, vi.fn(async () => {}))
  })
}

beforeEach(() => {
  vi.mocked(withNativeWorker).mockReset()
})

describe('withUnsetEffortWorker', () => {
  it('starts a private Worker whose operator default effort is empty, named after the provider prefix', async () => {
    startWorker()
    await withUnsetEffortWorker(native, 'LEAPMUX_CODEX_DEFAULT_EFFORT', async () => {})
    expect(withNativeWorker).toHaveBeenCalledExactlyOnceWith(native.leapmuxServer, {
      dataDirPrefix: 'codex-e2e-unset-effort-worker',
      workerName: 'codex-e2e unset effort Worker',
      env: { LEAPMUX_CODEX_DEFAULT_EFFORT: '' },
    }, expect.any(Function))
  })

  it('hands `use` the scenario on the private Worker, with the agent environment of that Worker', async () => {
    startWorker()
    const contexts: PrivateWorkerNativeContext[] = []
    await withUnsetEffortWorker(native, 'LEAPMUX_CODEX_DEFAULT_EFFORT', async (context) => {
      contexts.push(context)
    })
    expect(contexts).toEqual([
      {
        ...native,
        leapmuxServer: {
          ...native.leapmuxServer,
          workerId: 'private-worker',
          agentEnv: { HOME: '/suite/home', LEAPMUX_CODEX_DEFAULT_EFFORT: '' },
        },
      },
    ])
    // The suite context stays as it was, so a later step of the test still reaches the suite Worker.
    expect(native.leapmuxServer.workerId).toBe('suite-worker')
  })

  it('passes a failure of `use` to the caller', async () => {
    startWorker()
    const failure = new Error('the scenario failed')
    await expect(withUnsetEffortWorker(native, 'LEAPMUX_CODEX_DEFAULT_EFFORT', async () => {
      throw failure
    })).rejects.toBe(failure)
  })

  it('runs no scenario when the private Worker fails to start', async () => {
    vi.mocked(withNativeWorker).mockRejectedValue(new Error('The private Worker failed.'))
    const use = vi.fn(async () => {})
    await expect(withUnsetEffortWorker(native, 'LEAPMUX_CODEX_DEFAULT_EFFORT', use)).rejects.toThrow('The private Worker failed.')
    expect(use).not.toHaveBeenCalled()
  })
})
