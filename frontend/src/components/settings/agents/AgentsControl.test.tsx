import type { DiagnoseAgentProviderResponse } from '~/generated/proto/leapmux/v1/agent_pb'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { PROVIDER_DISPLAY_ORDER } from '~/generated/contracts/providers'
import {
  AgentExecutableSchema,
  AgentLaunchEnvironmentSchema,
  AgentProvider,
  AgentProviderDiagnosticSchema,
  AgentProviderReadiness,
  AvailableAgentProviderSchema,
  DiagnoseAgentProviderResponseSchema,
  ListAvailableProvidersResponseSchema,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { deferred, settle } from '~/test-support/async'
import * as styles from './Agents.css'
import { AgentsControl } from './AgentsControl'

const mocks = vi.hoisted(() => ({
  listAllWorkers: vi.fn(),
  listAvailableProviders: vi.fn(),
  diagnoseAgentProvider: vi.fn(),
  fetchWorkerInfo: vi.fn(),
  clearTarget: vi.fn(),
}))

const [trustScope, setTrustScope] = createSignal<{ userId: string | null, signal: AbortSignal } | null>(null)
const [targetSignal, setTargetSignal] = createSignal<string | null>(null)
const [workerMetadata, setWorkerMetadata] = createSignal<Record<string, { name: string, os: string, version?: string }>>({})

vi.mock('~/components/shell/UserMenuState', () => ({
  preferencesTarget: (category: string) => (category === 'agents'
    ? targetSignal()
    : null),
  clearPreferencesTarget: () => {
    mocks.clearTarget()
    setTargetSignal(null)
  },
}))

vi.mock('~/context/AuthContext', () => ({
  useAuth: () => ({
    workerTrustScope: () => trustScope(),
  }),
}))

vi.mock('~/stores/workerInfo.store', () => ({
  workerInfoStore: {
    workerInfo: (id: string) => workerMetadata()[id] ?? null,
    getName: (id: string) => workerMetadata()[id]?.name ?? '',
    getOs: (id: string) => workerMetadata()[id]?.os ?? '',
    getAppearance: () => null,
    fetchWorkerInfo: (id: string) => mocks.fetchWorkerInfo(id),
  },
}))

vi.mock('~/lib/listAllWorkers', () => ({
  listAllWorkers: (...args: unknown[]) => mocks.listAllWorkers(...args),
}))

vi.mock('~/api/workerRpc', () => ({
  workerAgent: {
    listAvailableProviders: (...args: unknown[]) => mocks.listAvailableProviders(...args),
    diagnoseAgentProvider: (...args: unknown[]) => mocks.diagnoseAgentProvider(...args),
  },
}))

function diagResponse(
  provider: AgentProvider,
  readiness: AgentProviderReadiness,
  extra?: Partial<{
    executables: { path: string, selected: boolean }[]
    error: string
    hint: string
    version: string
  }>,
): DiagnoseAgentProviderResponse {
  return create(DiagnoseAgentProviderResponseSchema, {
    environment: create(AgentLaunchEnvironmentSchema, {
      shell: '/usr/bin/zsh',
      loginShell: true,
      path: ['/usr/local/bin', '/usr/bin'],
    }),
    diagnostic: create(AgentProviderDiagnosticSchema, {
      provider,
      readiness,
      version: extra?.version ?? '',
      error: extra?.error ?? '',
      hint: extra?.hint ?? '',
      executables: (extra?.executables ?? []).map(e => create(AgentExecutableSchema, e)),
    }),
  })
}

describe('AgentsControl', () => {
  beforeEach(() => {
    mocks.listAllWorkers.mockReset()
    mocks.listAvailableProviders.mockReset()
    mocks.diagnoseAgentProvider.mockReset()
    mocks.fetchWorkerInfo.mockReset()
    mocks.fetchWorkerInfo.mockResolvedValue(null)
    mocks.clearTarget.mockReset()
    setTargetSignal(null)
    setTrustScope({ userId: 'u-1', signal: new AbortController().signal })
    setWorkerMetadata({
      'w-1': { name: 'build-box', os: 'linux', version: '0.9.1' },
      'w-2': { name: 'laptop', os: 'darwin', version: '0.9.1' },
      'w-off': { name: 'lab-win', os: 'windows', version: '0.9.1' },
    })
  })

  afterEach(() => {
    cleanup()
  })

  it('shows loading state and empty state when no Workers exist', async () => {
    const pending = deferred<ReturnType<typeof create<typeof WorkerSchema>>[]>()
    mocks.listAllWorkers.mockReturnValue(pending.promise)

    render(() => <AgentsControl />)
    expect(screen.getByText('Loading Workers…')).toBeTruthy()

    pending.resolve([])
    await waitFor(() => {
      expect(screen.getByText('No Workers are registered yet.')).toBeTruthy()
    })
    expect(mocks.diagnoseAgentProvider).not.toHaveBeenCalled()
  })

  it('shows offline text, installed count with Not checked, and Retry on list error without probing', async () => {
    mocks.listAllWorkers.mockResolvedValue([
      create(WorkerSchema, { id: 'w-1', online: true }),
      create(WorkerSchema, { id: 'w-2', online: true }),
      create(WorkerSchema, { id: 'w-off', online: false }),
    ])
    mocks.listAvailableProviders.mockImplementation((workerId: string) => {
      if (workerId === 'w-1') {
        return Promise.resolve(create(ListAvailableProvidersResponseSchema, {
          providers: [
            create(AvailableAgentProviderSchema, { provider: AgentProvider.CLAUDE_CODE }),
            create(AvailableAgentProviderSchema, { provider: AgentProvider.CODEX }),
          ],
        }))
      }
      return Promise.reject(new Error('worker unreachable'))
    })

    render(() => <AgentsControl />)

    await waitFor(() => {
      expect(screen.getByText('2 agents found')).toBeTruthy()
      expect(screen.getByText('Not checked')).toBeTruthy()
      expect(screen.getByText('Bring this Worker online to check its agents.')).toBeTruthy()
      expect(screen.getByText('Check failed')).toBeTruthy()
    })
    expect(mocks.diagnoseAgentProvider).not.toHaveBeenCalled()

    // Retrying w-2 calls listAvailableProviders again and recovers.
    mocks.listAvailableProviders.mockResolvedValueOnce(create(ListAvailableProvidersResponseSchema, {
      providers: [create(AvailableAgentProviderSchema, { provider: AgentProvider.CODEX })],
    }))
    const w2Row = screen.getByTestId('agents-worker-row-w-2')
    fireEvent.click(within(w2Row).getByRole('button', { name: 'Retry' }))

    await waitFor(() => {
      expect(within(w2Row).getByText('1 agent found')).toBeTruthy()
    })
  })

  it('limits per-Worker diagnostics to 4 concurrent calls and distinguishes NOT_FOUND with and without files and RPC errors', async () => {
    mocks.listAllWorkers.mockResolvedValue([
      create(WorkerSchema, { id: 'w-1', online: true }),
    ])
    mocks.listAvailableProviders.mockResolvedValue(create(ListAvailableProvidersResponseSchema, {
      providers: [create(AvailableAgentProviderSchema, { provider: AgentProvider.CLAUDE_CODE })],
    }))

    let active = 0
    let maxActive = 0
    const gates: Array<() => void> = []

    mocks.diagnoseAgentProvider.mockImplementation(
      (
        _workerId: string,
        req: { provider: AgentProvider, refresh?: boolean },
        opts?: { waitWhileConnected?: boolean, retryUnavailable?: boolean },
      ) => {
        expect(req.refresh).toBe(false)
        expect(opts?.waitWhileConnected).toBe(true)
        expect(opts?.retryUnavailable).toBe(false)
        active++
        maxActive = Math.max(maxActive, active)
        const gate = deferred<DiagnoseAgentProviderResponse>()
        gates.push(() => {
          active--
          if (req.provider === AgentProvider.CLAUDE_CODE) {
            gate.resolve(diagResponse(req.provider, AgentProviderReadiness.READY, {
              version: '2.1.357',
              executables: [{ path: '/usr/local/bin/claude', selected: true }],
            }))
          }
          else if (req.provider === AgentProvider.CODEX) {
            gate.resolve(diagResponse(req.provider, AgentProviderReadiness.NOT_FOUND, {
              executables: [{ path: '/opt/codex', selected: false }],
              hint: 'Check your PATH.',
            }))
          }
          else if (req.provider === AgentProvider.PI) {
            gate.reject(new Error('probe crashed'))
          }
          else {
            gate.resolve(diagResponse(req.provider, AgentProviderReadiness.NOT_FOUND))
          }
        })
        return gate.promise
      },
    )

    render(() => <AgentsControl />)
    await waitFor(() => {
      expect(screen.getByText('1 agent found')).toBeTruthy()
    })

    // Expanding the Worker starts checking.
    fireEvent.click(screen.getByRole('button', { name: /build-box/i }))
    await waitFor(() => {
      expect(gates).toHaveLength(4)
    })
    expect(maxActive).toBe(4)

    // Drain every provider gate wave by wave.
    while (gates.length > 0) {
      const batch = gates.splice(0, gates.length)
      for (const release of batch)
        release()
      await settle()
    }

    await waitFor(() => {
      expect(screen.getByText('1 ready')).toBeTruthy()
      expect(screen.getByText('2 problems')).toBeTruthy()
      expect(screen.getByText('Not found')).toBeTruthy()
      expect(screen.getByText('Check failed')).toBeTruthy()
      expect(screen.getByText('probe crashed')).toBeTruthy()
      expect(screen.getByText('Not installed')).toBeTruthy()
    })
    expect(maxActive).toBeLessThanOrEqual(4)
    expect(mocks.diagnoseAgentProvider).toHaveBeenCalledTimes(PROVIDER_DISPLAY_ORDER.length)

    // Collapsing and expanding again does not re-check in the same session.
    fireEvent.click(screen.getByRole('button', { name: /build-box/i }))
    fireEvent.click(screen.getByRole('button', { name: /build-box/i }))
    await settle()
    expect(mocks.diagnoseAgentProvider).toHaveBeenCalledTimes(PROVIDER_DISPLAY_ORDER.length)
  })

  it('checks online Workers with refresh true at concurrency 2 on Check All', async () => {
    mocks.listAllWorkers.mockResolvedValue([
      create(WorkerSchema, { id: 'w-1', online: true }),
      create(WorkerSchema, { id: 'w-2', online: true }),
      create(WorkerSchema, { id: 'w-3', online: true }),
      create(WorkerSchema, { id: 'w-off', online: false }),
    ])
    setWorkerMetadata({
      'w-1': { name: 'w1', os: 'linux' },
      'w-2': { name: 'w2', os: 'linux' },
      'w-3': { name: 'w3', os: 'linux' },
      'w-off': { name: 'off', os: 'windows' },
    })
    mocks.listAvailableProviders.mockResolvedValue(create(ListAvailableProvidersResponseSchema, { providers: [] }))

    const inFlightByWorker = new Map<string, number>()
    let maxConcurrentWorkers = 0
    const gatesByWorker = new Map<string, Array<() => void>>()

    mocks.diagnoseAgentProvider.mockImplementation((workerId: string, req: { provider: AgentProvider, refresh?: boolean }) => {
      expect(req.refresh).toBe(true)
      inFlightByWorker.set(workerId, (inFlightByWorker.get(workerId) ?? 0) + 1)
      maxConcurrentWorkers = Math.max(maxConcurrentWorkers, inFlightByWorker.size)
      const gate = deferred<DiagnoseAgentProviderResponse>()
      const list = gatesByWorker.get(workerId) ?? []
      list.push(() => {
        const remaining = (inFlightByWorker.get(workerId) ?? 1) - 1
        if (remaining <= 0)
          inFlightByWorker.delete(workerId)
        else
          inFlightByWorker.set(workerId, remaining)
        gate.resolve(diagResponse(req.provider, AgentProviderReadiness.NOT_FOUND))
      })
      gatesByWorker.set(workerId, list)
      return gate.promise
    })

    render(() => <AgentsControl />)
    await waitFor(() => {
      expect(screen.getAllByText('Not checked')).toHaveLength(3)
    })

    fireEvent.click(screen.getByRole('button', { name: 'Check All' }))
    await waitFor(() => {
      expect(gatesByWorker.size).toBe(2)
    })
    expect(maxConcurrentWorkers).toBe(2)

    // Finish w-1 so w-3 can start.
    while ((gatesByWorker.get('w-1')?.length ?? 0) > 0) {
      const batch = gatesByWorker.get('w-1')!.splice(0)
      for (const release of batch)
        release()
      await settle()
    }

    await waitFor(() => {
      expect(gatesByWorker.has('w-3')).toBe(true)
    })

    // Drain w-2 and w-3.
    for (const id of ['w-2', 'w-3']) {
      while ((gatesByWorker.get(id)?.length ?? 0) > 0) {
        const batch = gatesByWorker.get(id)!.splice(0)
        for (const release of batch)
          release()
        await settle()
      }
    }

    await waitFor(() => {
      expect(screen.getAllByText('No agents installed')).toHaveLength(3)
    })
    expect(maxConcurrentWorkers).toBeLessThanOrEqual(2)
  })

  it('ignores stale replies when a newer check supersedes an earlier one', async () => {
    mocks.listAllWorkers.mockResolvedValue([
      create(WorkerSchema, { id: 'w-1', online: true }),
    ])
    mocks.listAvailableProviders.mockResolvedValue(create(ListAvailableProvidersResponseSchema, { providers: [] }))

    const firstClaude = deferred<DiagnoseAgentProviderResponse>()
    let claudeCalls = 0
    mocks.diagnoseAgentProvider.mockImplementation((_workerId: string, req: { provider: AgentProvider }) => {
      if (req.provider === AgentProvider.CLAUDE_CODE) {
        claudeCalls++
        if (claudeCalls === 1)
          return firstClaude.promise
        return Promise.resolve(diagResponse(req.provider, AgentProviderReadiness.READY, { version: '2.2.0' }))
      }
      return Promise.resolve(diagResponse(req.provider, AgentProviderReadiness.NOT_FOUND))
    })

    render(() => <AgentsControl />)
    await waitFor(() => {
      expect(screen.getByText('Not checked')).toBeTruthy()
    })

    fireEvent.click(screen.getByRole('button', { name: /build-box/i }))
    await waitFor(() => {
      expect(claudeCalls).toBe(1)
    })

    // Start a newer Check All while firstClaude is still pending.
    fireEvent.click(screen.getByRole('button', { name: 'Check All' }))
    await waitFor(() => {
      expect(screen.getByText('2.2.0')).toBeTruthy()
    })

    // Now resolve the stale first call with START_FAILED; UI must keep Ready / 2.2.0.
    firstClaude.resolve(diagResponse(AgentProvider.CLAUDE_CODE, AgentProviderReadiness.START_FAILED, { error: 'stale error' }))
    await settle()

    expect(screen.getByText('2.2.0')).toBeTruthy()
    expect(screen.queryByText('stale error')).toBeNull()
  })

  it('aborts in-flight calls on unmount and remounts cleanly on account change', async () => {
    mocks.listAllWorkers.mockResolvedValue([
      create(WorkerSchema, { id: 'w-1', online: true }),
    ])
    mocks.listAvailableProviders.mockResolvedValue(create(ListAvailableProvidersResponseSchema, { providers: [] }))

    const capturedSignals: AbortSignal[] = []
    mocks.diagnoseAgentProvider.mockImplementation((_workerId: string, _req: unknown, opts?: { signal?: AbortSignal }) => {
      if (opts?.signal)
        capturedSignals.push(opts.signal)
      return new Promise(() => {})
    })

    const firstController = new AbortController()
    setTrustScope({ userId: 'u-1', signal: firstController.signal })

    const { unmount } = render(() => <AgentsControl />)
    await waitFor(() => {
      expect(screen.getByText('Not checked')).toBeTruthy()
    })

    fireEvent.click(screen.getByRole('button', { name: /build-box/i }))
    await waitFor(() => {
      expect(capturedSignals.length).toBeGreaterThan(0)
    })
    expect(capturedSignals.every(s => !s.aborted)).toBe(true)

    // Account change aborts prior scope and reloads for the new account.
    firstController.abort()
    const secondController = new AbortController()
    mocks.listAllWorkers.mockResolvedValueOnce([])
    setTrustScope({ userId: 'u-2', signal: secondController.signal })

    expect(capturedSignals.every(s => s.aborted)).toBe(true)
    await waitFor(() => {
      expect(screen.getByText('No Workers are registered yet.')).toBeTruthy()
    })

    // Unmount aborts any new in-flight call.
    const thirdController = new AbortController()
    mocks.listAllWorkers.mockResolvedValueOnce([
      create(WorkerSchema, { id: 'w-1', online: true }),
    ])
    const unmountSignals: AbortSignal[] = []
    mocks.diagnoseAgentProvider.mockImplementation((_workerId: string, _req: unknown, opts?: { signal?: AbortSignal }) => {
      if (opts?.signal)
        unmountSignals.push(opts.signal)
      return new Promise(() => {})
    })
    setTrustScope({ userId: 'u-3', signal: thirdController.signal })

    await waitFor(() => {
      expect(screen.getByText('Not checked')).toBeTruthy()
    })
    fireEvent.click(screen.getByRole('button', { name: /build-box/i }))
    await waitFor(() => {
      expect(unmountSignals.length).toBeGreaterThan(0)
    })
    unmount()
    expect(unmountSignals.every(s => s.aborted)).toBe(true)
  })

  it('expands a targeted online Worker, starts its check, and clears the target', async () => {
    mocks.listAllWorkers.mockResolvedValue([
      create(WorkerSchema, { id: 'w-1', online: true }),
      create(WorkerSchema, { id: 'w-2', online: true }),
    ])
    mocks.listAvailableProviders.mockResolvedValue(create(ListAvailableProvidersResponseSchema, { providers: [] }))
    mocks.diagnoseAgentProvider.mockImplementation((_workerId: string, req: { provider: AgentProvider }) =>
      Promise.resolve(diagResponse(req.provider, AgentProviderReadiness.NOT_FOUND)),
    )

    setTargetSignal('w-2')
    render(() => <AgentsControl />)

    await waitFor(() => {
      expect(mocks.clearTarget).toHaveBeenCalledTimes(1)
      expect(screen.getByTestId('agent-diagnostic-panel')).toBeTruthy()
    })
    expect(mocks.diagnoseAgentProvider).toHaveBeenCalledWith(
      'w-2',
      expect.objectContaining({ refresh: false }),
      expect.objectContaining({ waitWhileConnected: true, retryUnavailable: false }),
    )
  })

  it('expands a targeted offline Worker with offline text and clears unmatched targets', async () => {
    mocks.listAllWorkers.mockResolvedValue([
      create(WorkerSchema, { id: 'w-off', online: false }),
    ])

    setTargetSignal('w-off')
    const { unmount } = render(() => <AgentsControl />)
    await waitFor(() => {
      expect(mocks.clearTarget).toHaveBeenCalledTimes(1)
      expect(screen.getAllByText('Bring this Worker online to check its agents.')).toHaveLength(2)
    })
    expect(mocks.diagnoseAgentProvider).not.toHaveBeenCalled()
    unmount()

    mocks.clearTarget.mockReset()
    setTargetSignal('missing-worker')
    render(() => <AgentsControl />)
    await waitFor(() => {
      expect(mocks.clearTarget).toHaveBeenCalledTimes(1)
    })
  })

  it('preserves a deep-link target across a listing failure and applies it after Retry succeeds', async () => {
    mocks.listAllWorkers
      .mockRejectedValueOnce(new Error('hub unavailable'))
      .mockResolvedValueOnce([
        create(WorkerSchema, { id: 'w-1', online: true }),
        create(WorkerSchema, { id: 'w-2', online: true }),
      ])
    mocks.listAvailableProviders.mockResolvedValue(create(ListAvailableProvidersResponseSchema, { providers: [] }))
    mocks.diagnoseAgentProvider.mockImplementation((_workerId: string, req: { provider: AgentProvider }) =>
      Promise.resolve(diagResponse(req.provider, AgentProviderReadiness.NOT_FOUND)),
    )

    setTargetSignal('w-2')
    render(() => <AgentsControl />)

    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('hub unavailable')
    expect(mocks.clearTarget).not.toHaveBeenCalled()
    expect(alert.classList.contains(styles.alertBlock)).toBe(true)

    fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }))

    await waitFor(() => {
      expect(mocks.clearTarget).toHaveBeenCalledTimes(1)
      expect(screen.getByTestId('agent-diagnostic-panel')).toBeTruthy()
    })
    expect(mocks.diagnoseAgentProvider).toHaveBeenCalledWith(
      'w-2',
      expect.objectContaining({ refresh: false }),
      expect.anything(),
    )
  })

  it('does not mount or list Workers when workerTrustScope has no userId or is aborted', async () => {
    const active = new AbortController()
    setTrustScope({ userId: null, signal: active.signal })
    const { unmount } = render(() => <AgentsControl />)
    await settle()
    expect(mocks.listAllWorkers).not.toHaveBeenCalled()
    expect(screen.queryByTestId('agents-diagnostics')).toBeNull()
    unmount()

    const aborted = new AbortController()
    aborted.abort()
    setTrustScope({ userId: 'u-1', signal: aborted.signal })
    render(() => <AgentsControl />)
    await settle()
    expect(mocks.listAllWorkers).not.toHaveBeenCalled()
    expect(screen.queryByTestId('agents-diagnostics')).toBeNull()
  })

  it('keeps an error-free launch environment when a concurrent provider reply carries a transient environment error', async () => {
    mocks.listAllWorkers.mockResolvedValue([
      create(WorkerSchema, { id: 'w-1', online: true }),
    ])
    mocks.listAvailableProviders.mockResolvedValue(create(ListAvailableProvidersResponseSchema, { providers: [] }))

    const slowCodex = deferred<DiagnoseAgentProviderResponse>()
    mocks.diagnoseAgentProvider.mockImplementation((_workerId: string, req: { provider: AgentProvider }) => {
      if (req.provider === AgentProvider.CODEX)
        return slowCodex.promise
      return Promise.resolve(diagResponse(req.provider, AgentProviderReadiness.NOT_FOUND))
    })

    render(() => <AgentsControl />)
    await waitFor(() => {
      expect(screen.getByText('Not checked')).toBeTruthy()
    })

    fireEvent.click(screen.getByRole('button', { name: /build-box/i }))
    await waitFor(() => {
      expect(mocks.diagnoseAgentProvider).toHaveBeenCalledTimes(PROVIDER_DISPLAY_ORDER.length)
      expect(screen.getByText('/usr/local/bin:/usr/bin')).toBeTruthy()
    })

    // Resolve the slower concurrent provider last with a transient shell-environment error; the panel must keep the error-free PATH.
    slowCodex.resolve(create(DiagnoseAgentProviderResponseSchema, {
      environment: create(AgentLaunchEnvironmentSchema, {
        shell: '/usr/bin/zsh',
        loginShell: true,
        error: 'transient shell timeout',
      }),
      diagnostic: create(AgentProviderDiagnosticSchema, {
        provider: AgentProvider.CODEX,
        readiness: AgentProviderReadiness.READY,
      }),
    }))

    await waitFor(() => {
      expect(screen.getByText('Ready')).toBeTruthy()
    })

    expect(screen.getByText('/usr/local/bin:/usr/bin')).toBeTruthy()
    expect(screen.queryByText('transient shell timeout')).toBeNull()
  })

  it('replaces an earlier sweep error when a sibling succeeds, lets single-agent refresh update environment, and reports empty diagnostics', async () => {
    mocks.listAllWorkers.mockResolvedValue([
      create(WorkerSchema, { id: 'w-1', online: true }),
    ])
    mocks.listAvailableProviders.mockResolvedValue(create(ListAvailableProvidersResponseSchema, { providers: [] }))

    let sweepNumber = 0
    const slowClaude = deferred<DiagnoseAgentProviderResponse>()
    mocks.diagnoseAgentProvider.mockImplementation((_workerId: string, req: { provider: AgentProvider, refresh?: boolean }) => {
      if (sweepNumber === 0 && req.refresh && req.provider === AgentProvider.CODEX) {
        return Promise.resolve(create(DiagnoseAgentProviderResponseSchema, {
          environment: create(AgentLaunchEnvironmentSchema, {
            shell: '/bin/bash',
            loginShell: false,
            path: ['/custom/bin'],
          }),
          diagnostic: create(AgentProviderDiagnosticSchema, {
            provider: AgentProvider.CODEX,
            readiness: AgentProviderReadiness.READY,
            version: '0.200.0',
          }),
        }))
      }
      if (sweepNumber === 0) {
        if (req.provider === AgentProvider.CLAUDE_CODE)
          return slowClaude.promise
        if (req.provider === AgentProvider.PI) {
          return Promise.resolve(create(DiagnoseAgentProviderResponseSchema, {
            environment: create(AgentLaunchEnvironmentSchema, {
              shell: '/usr/bin/zsh',
              error: 'initial shell timeout',
            }),
          }))
        }
        return Promise.resolve(create(DiagnoseAgentProviderResponseSchema, {
          environment: create(AgentLaunchEnvironmentSchema, {
            shell: '/usr/bin/zsh',
            error: 'initial shell timeout',
          }),
          diagnostic: create(AgentProviderDiagnosticSchema, {
            provider: req.provider,
            readiness: req.provider === AgentProvider.CODEX
              ? AgentProviderReadiness.READY
              : AgentProviderReadiness.NOT_FOUND,
          }),
        }))
      }
      return Promise.resolve(create(DiagnoseAgentProviderResponseSchema, {
        environment: create(AgentLaunchEnvironmentSchema, {
          shell: '/usr/bin/zsh',
          error: 'shell broke on recheck',
        }),
        diagnostic: create(AgentProviderDiagnosticSchema, {
          provider: req.provider,
          readiness: AgentProviderReadiness.NOT_FOUND,
        }),
      }))
    })

    render(() => <AgentsControl />)
    await waitFor(() => {
      expect(screen.getByText('Not checked')).toBeTruthy()
    })

    fireEvent.click(screen.getByRole('button', { name: /build-box/i }))
    await waitFor(() => {
      expect(screen.getByText('initial shell timeout')).toBeTruthy()
      expect(screen.getByText('Empty diagnostic response.')).toBeTruthy()
    })

    // Sibling error-free reply replaces the earlier transient error in the same sweep.
    slowClaude.resolve(diagResponse(AgentProvider.CLAUDE_CODE, AgentProviderReadiness.READY))
    await waitFor(() => {
      expect(screen.getByText('/usr/local/bin:/usr/bin')).toBeTruthy()
      expect(screen.queryByText('initial shell timeout')).toBeNull()
    })

    // Single-agent refresh overwrites the environment directly.
    const codexRow = screen.getByTestId(`agent-diagnostic-row-${AgentProvider.CODEX}`)
    fireEvent.click(within(codexRow).getByRole('button', { name: 'Check Again' }))
    await waitFor(() => {
      expect(screen.getByText('/custom/bin')).toBeTruthy()
      expect(screen.getByText('0.200.0')).toBeTruthy()
    })

    // A new full worker Check Again replaces the previous sweep's error-free environment if the shell now fails.
    sweepNumber = 1
    const panel = screen.getByTestId('agent-diagnostic-panel')
    const [workerCheckAgain] = within(panel).getAllByRole('button', { name: 'Check Again' })
    await waitFor(() => {
      expect((workerCheckAgain as HTMLButtonElement).disabled).toBe(false)
    })
    fireEvent.click(workerCheckAgain!)
    await waitFor(() => {
      expect(screen.getByText('shell broke on recheck')).toBeTruthy()
    })
  })
})
