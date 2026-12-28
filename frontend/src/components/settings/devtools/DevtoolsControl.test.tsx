import type { SetupMachine } from '~/api/devtools'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  SetDevtoolsResponseSchema,
  SetupCapability,
  SetupCapabilityState,
  SetupNoteKind,
  SetupNoteSeverity,
} from '~/generated/proto/leapmux/v1/setup_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { deferred, settle } from '~/test-support/async'
import { setupHost as buildSetupHost } from '~/test-support/devtools'
import { DevtoolsControl } from './DevtoolsControl'

const mocks = vi.hoisted(() => ({
  inspectMachines: vi.fn(),
  listAllWorkers: vi.fn(),
  desktopGet: vi.fn(),
  workerGet: vi.fn(),
  inspectMachine: vi.fn(),
  setCall: vi.fn(),
  diffCall: vi.fn(),
  target: null as string | null,
  clearTarget: vi.fn(),
}))

const [trustScope, setTrustScope] = createSignal<{ userId: string, signal: AbortSignal } | null>(null)
const [targetSignal, setTargetSignal] = createSignal<string | null>(null)
const [workerMetadata, setWorkerMetadata] = createSignal<Record<string, { name: string, os: string }>>({})

vi.mock('~/stores/workerInfo.store', () => ({
  workerInfoStore: {
    workerInfo: (id: string) => workerMetadata()[id],
    getName: (id: string) => workerMetadata()[id]?.name ?? '',
    getOs: (id: string) => workerMetadata()[id]?.os ?? '',
    getAppearance: () => null,
  },
}))

vi.mock('~/context/AuthContext', () => ({
  useAuth: () => ({
    workerTrustScope: () => trustScope(),
  }),
}))

vi.mock('~/components/shell/UserMenuState', () => ({
  preferencesTarget: (category: string) => (category === 'devtools'
    ? targetSignal()
    : null),
  clearPreferencesTarget: () => {
    mocks.clearTarget()
    setTargetSignal(null)
  },
}))

vi.mock('~/lib/listAllWorkers', () => ({
  listAllWorkers: (...args: unknown[]) => mocks.listAllWorkers(...args),
}))

vi.mock('~/api/platformBridge', async importOriginal => ({
  ...await importOriginal<typeof import('~/api/platformBridge')>(),
  isTauriApp: () => true,
  getCapabilities: () => ({ localSolo: false, localWorkerId: '' }),
  desktopSetup: {
    getDevtools: (...args: unknown[]) => mocks.desktopGet(...args),
  },
}))

vi.mock('~/api/workerRpc', () => ({
  workerSystem: {
    getDevtools: (...args: unknown[]) => mocks.workerGet(...args),
    getWorkerSystemInfo: async () => ({ name: '' }),
  },
}))

vi.mock('~/api/devtools', () => ({
  inspectMachine: (...args: unknown[]) => mocks.inspectMachine(...args),
  inspectMachines: (...args: unknown[]) => mocks.inspectMachines(...args),
  devtoolsClient: (workerId?: string) => ({
    set: (req: unknown, opts?: unknown) => mocks.setCall(workerId, req, opts),
    diffSkills: (req: unknown, opts?: unknown) => mocks.diffCall(workerId, req, opts),
  }),
}))

const setupHost: typeof buildSetupHost = (id, overrides) => buildSetupHost(id, { account: '', hostname: '', ...overrides })

function makeMachine(overrides: Partial<SetupMachine> & { route: string, label: string }): SetupMachine {
  return {
    os: 'linux',
    online: true,
    loading: false,
    status: setupHost(overrides.route),
    ...overrides,
  }
}

describe('DevtoolsControl', () => {
  beforeEach(() => {
    setTrustScope({ userId: 'u-1', signal: new AbortController().signal })
    setTargetSignal(null)
    setWorkerMetadata({})
    mocks.inspectMachines.mockReset()
    mocks.listAllWorkers.mockReset()
    mocks.desktopGet.mockReset()
    mocks.workerGet.mockReset()
    mocks.inspectMachine.mockReset()
    mocks.setCall.mockReset()
    mocks.diffCall.mockReset()
    mocks.clearTarget.mockReset()
  })

  afterEach(cleanup)

  it('renders the fleet table, toggles switches independently, and handles Turn on for all excluding unavailable machines', async () => {
    const desktop = makeMachine({
      route: 'desktop',
      label: 'This computer · dev@mbp',
      os: 'darwin',
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
        agents: {
          capability: SetupCapability.AGENTS,
          state: SetupCapabilityState.ON,
          totalSkills: 7,
          skillTargets: ['agents'],
          notes: [],
        },
      }),
    })
    const remote = makeMachine({
      route: 'w-remote',
      workerId: 'w-remote',
      label: 'gpu-box',
      status: setupHost('dest-remote', {
        workerId: 'w-remote',
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
        agents: {
          capability: SetupCapability.AGENTS,
          state: SetupCapabilityState.OFF,
          totalSkills: 7,
          skillTargets: ['agents'],
          notes: [],
        },
      }),
    })
    const tempSsh = makeMachine({
      route: 'w-ephemeral',
      workerId: 'w-ephemeral',
      label: 'temp-ssh',
      status: setupHost('dest-ssh', {
        workerId: 'w-ephemeral',
        terminal: {
          capability: SetupCapability.TERMINAL,
          state: SetupCapabilityState.UNAVAILABLE,
          unavailableReason: 'Temporary SSH host',
          notes: [],
        },
        agents: {
          capability: SetupCapability.AGENTS,
          state: SetupCapabilityState.UNAVAILABLE,
          unavailableReason: 'Temporary SSH host',
          notes: [],
        },
      }),
    })
    const offline = makeMachine({
      route: 'w-offline',
      workerId: 'w-offline',
      label: 'sleepy-box',
      online: false,
      status: undefined,
    })

    mocks.inspectMachines.mockResolvedValue({
      machines: [desktop, remote, tempSsh, offline],
    })
    mocks.setCall.mockImplementation(async (workerId: string | undefined, req: { terminal?: boolean, agents?: boolean }) => {
      const base = workerId === 'w-remote'
        ? remote.status!
        : desktop.status!
      return create(SetDevtoolsResponseSchema, {
        status: setupHost(base.destinationId, {
          workerId: base.workerId,
          terminal: {
            capability: SetupCapability.TERMINAL,
            state: req.terminal === true
              ? SetupCapabilityState.ON
              : base.terminal?.state ?? SetupCapabilityState.OFF,
            notes: [],
          },
          agents: {
            capability: SetupCapability.AGENTS,
            state: req.agents === true
              ? SetupCapabilityState.ON
              : base.agents?.state ?? SetupCapabilityState.OFF,
            totalSkills: 7,
            skillTargets: ['agents'],
            notes: [],
          },
        }),
      })
    })

    render(() => <DevtoolsControl />)

    const desktopTerminalSwitch = await screen.findByRole('switch', { name: 'This computer · dev@mbp Terminal' })
    expect(desktopTerminalSwitch).not.toBeChecked()

    // Offline and Unavailable rows show muted labels, not switches.
    expect(screen.getAllByText('Offline')).toHaveLength(1)
    expect(screen.getAllByText('Unavailable').length).toBeGreaterThanOrEqual(2)

    // "Turn on for all" appears for both columns because >=2 toggleable machines exist and at least one is OFF.
    const turnOnButtons = screen.getAllByRole('button', { name: /Turn On .* for All/ })
    expect(turnOnButtons).toHaveLength(2)

    // Click Turn on for all in the Terminal column -> updates desktop + remote, never tempSsh or offline.
    fireEvent.click(turnOnButtons[0]!)
    await waitFor(() => {
      expect(screen.getByRole('switch', { name: 'This computer · dev@mbp Terminal' })).toBeChecked()
      expect(screen.getByRole('switch', { name: 'gpu-box Terminal' })).toBeChecked()
    })
    expect(mocks.setCall).toHaveBeenCalledTimes(2)
    expect(mocks.setCall).not.toHaveBeenCalledWith('w-ephemeral', expect.anything(), expect.anything())
    expect(mocks.setCall).not.toHaveBeenCalledWith('w-offline', expect.anything(), expect.anything())
  })

  it('auto-expands Desktop for a deep link to the current local Worker', async () => {
    setTargetSignal('w-local-daemon')
    const desktop = makeMachine({
      route: 'desktop',
      label: 'This computer · dev@mbp',
      localWorkerAliasIds: ['w-local-daemon'],
      status: setupHost('dest-local'),
    })
    mocks.inspectMachines.mockResolvedValue({
      machines: [desktop],
    })

    render(() => <DevtoolsControl />)

    await screen.findByTestId('devtools-detail')
    expect(screen.getByRole('region', { name: 'Details for This computer · dev@mbp' })).toBeInTheDocument()
    expect(mocks.clearTarget).toHaveBeenCalledOnce()
  })

  it('ignores a stale inspectMachines snapshot after a newer per-machine mutation finishes', async () => {
    const initial = makeMachine({
      route: 'desktop',
      label: 'This computer · dev@mbp',
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    const finalInspect = deferred<{ machines: SetupMachine[] }>()
    mocks.inspectMachines.mockImplementation(async (_signal: AbortSignal, onUpdate?: (s: { machines: SetupMachine[] }) => void) => {
      onUpdate?.({
        machines: [initial],
      })
      return finalInspect.promise
    })
    mocks.setCall.mockResolvedValue(create(SetDevtoolsResponseSchema, {
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
      }),
    }))

    render(() => <DevtoolsControl />)

    const sw = await screen.findByRole('switch', { name: 'This computer · dev@mbp Terminal' })
    fireEvent.click(sw)
    await waitFor(() => expect(sw).toBeChecked())

    // Now the earlier inspectMachines finishes with stale OFF state; must NOT revert switch.
    finalInspect.resolve({
      machines: [initial],
    })
    await Promise.resolve()
    await Promise.resolve()
    expect(screen.getByRole('switch', { name: 'This computer · dev@mbp Terminal' })).toBeChecked()
  })

  it('shows leapmux setup command snippet when browser has zero Workers', async () => {
    mocks.inspectMachines.mockResolvedValue({ machines: [] })
    render(() => <DevtoolsControl />)

    const empty = await screen.findByTestId('devtools-empty')
    expect(empty).toHaveTextContent('leapmux setup')
  })

  it('remounts cleanly when workerTrustScope changes and surfaces note badges', async () => {
    const m1 = makeMachine({
      route: 'desktop',
      label: 'This computer',
      status: setupHost('dest-1', {
        agents: {
          capability: SetupCapability.AGENTS,
          state: SetupCapabilityState.ON,
          totalSkills: 7,
          skillTargets: ['agents'],
          notes: [
            {
              id: 'skill:agents:leapmux',
              capability: SetupCapability.AGENTS,
              kind: SetupNoteKind.SKILL_EDITED,
              severity: SetupNoteSeverity.WARNING,
              canDiff: true,
              path: '/a/SKILL.md',
              title: 'Locally edited skill',
              message: 'leapmux was edited locally.',
              canResolve: true,
            },
          ],
        },
      }),
    })
    mocks.inspectMachines.mockResolvedValue({
      machines: [m1],
    })

    render(() => <DevtoolsControl />)
    await screen.findByText('1 issue')
    expect(mocks.inspectMachines).toHaveBeenCalledTimes(1)

    // Switch account -> keyed Show remounts DevtoolsSession.
    setTrustScope({ userId: 'u-2', signal: new AbortController().signal })
    await waitFor(() => expect(mocks.inspectMachines).toHaveBeenCalledTimes(2))
  })

  it('keeps sibling machine switches interactive during an in-flight toggle and shows an inline error on failure', async () => {
    const machineA = makeMachine({
      route: 'desktop',
      label: 'This computer',
      status: setupHost('dest-a'),
    })
    const machineB = makeMachine({
      route: 'w-b',
      workerId: 'w-b',
      label: 'build-box',
      status: setupHost('dest-b', { workerId: 'w-b' }),
    })
    mocks.inspectMachines.mockResolvedValue({
      machines: [machineA, machineB],
    })
    const pendingA = deferred<never>()
    mocks.setCall.mockImplementationOnce(() => pendingA.promise)

    render(() => <DevtoolsControl />)

    const switchA = await screen.findByRole('switch', { name: 'This computer Terminal' })
    const switchB = screen.getByRole('switch', { name: 'build-box Terminal' })
    fireEvent.click(switchA)

    await waitFor(() => expect(switchA).toBeDisabled())
    expect(switchB).toBeEnabled()

    pendingA.reject(new Error('permission denied'))
    await screen.findByText('This computer: permission denied. Refresh to check again.')
    expect(switchA).not.toBeInTheDocument()
    expect(switchB).toBeEnabled()
  })

  it('retains devtoolsTarget while loading and clears an unmatched target once load completes', async () => {
    setTargetSignal('w-missing')
    const pendingInspect = deferred<{ machines: SetupMachine[] }>()
    mocks.inspectMachines.mockReturnValue(pendingInspect.promise)

    render(() => <DevtoolsControl />)
    await Promise.resolve()
    expect(mocks.clearTarget).not.toHaveBeenCalled()

    pendingInspect.resolve({
      machines: [
        makeMachine({ route: 'desktop', label: 'This computer' }),
      ],
    })
    await waitFor(() => expect(mocks.clearTarget).toHaveBeenCalledOnce())
    expect(screen.queryByTestId('devtools-detail')).not.toBeInTheDocument()
  })

  it('serializes rapid Terminal and Coding agents toggles on the same machine without dropping the first reply', async () => {
    const machine = makeMachine({
      route: 'desktop',
      label: 'This computer',
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    mocks.inspectMachines.mockResolvedValue({
      machines: [machine],
    })

    const firstDone = deferred<ReturnType<typeof create<typeof SetDevtoolsResponseSchema>>>()
    const secondDone = deferred<ReturnType<typeof create<typeof SetDevtoolsResponseSchema>>>()
    let calls = 0
    mocks.setCall.mockImplementation(() => {
      calls++
      return calls === 1
        ? firstDone.promise
        : secondDone.promise
    })

    render(() => <DevtoolsControl />)
    const termSwitch = await screen.findByRole('switch', { name: 'This computer Terminal' })
    const agentsSwitch = screen.getByRole('switch', { name: 'This computer Coding agents' })

    // Rapidly click Terminal then Coding agents on the same row.
    fireEvent.click(termSwitch)
    fireEvent.click(agentsSwitch)

    // Second RPC must wait until the first completes (strict per-machine serialization).
    await Promise.resolve()
    expect(mocks.setCall).toHaveBeenCalledTimes(1)

    firstDone.resolve(create(SetDevtoolsResponseSchema, {
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
    }))

    await waitFor(() => expect(mocks.setCall).toHaveBeenCalledTimes(2))
    secondDone.resolve(create(SetDevtoolsResponseSchema, {
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.ON, notes: [] },
      }),
    }))

    await waitFor(() => {
      expect(screen.getByRole('switch', { name: 'This computer Terminal' })).toBeChecked()
      expect(screen.getByRole('switch', { name: 'This computer Coding agents' })).toBeChecked()
    })
  })

  it('resets MachineDetailPanel diff state when switching between machines and closes via Close button', async () => {
    const sharedNote = {
      id: 'skill:agents:leapmux',
      capability: SetupCapability.AGENTS,
      kind: SetupNoteKind.SKILL_EDITED,
      severity: SetupNoteSeverity.WARNING,
      canDiff: true,
      path: '/a/SKILL.md',
      title: 'Locally edited skill',
      message: 'leapmux was edited.',
      skillName: 'leapmux',
      skillTarget: 'agents',
      canResolve: true,
    }
    const machineA = makeMachine({
      route: 'desktop',
      label: 'Machine A',
      status: setupHost('dest-a', {
        agents: {
          capability: SetupCapability.AGENTS,
          state: SetupCapabilityState.ON,
          notes: [sharedNote],
        },
      }),
    })
    const machineB = makeMachine({
      route: 'w-b',
      workerId: 'w-b',
      label: 'Machine B',
      status: setupHost('dest-b', {
        workerId: 'w-b',
        agents: {
          capability: SetupCapability.AGENTS,
          state: SetupCapabilityState.ON,
          notes: [sharedNote],
        },
      }),
    })
    mocks.inspectMachines.mockResolvedValue({
      machines: [machineA, machineB],
    })
    mocks.diffCall.mockResolvedValue({
      results: [
        {
          target: 'agents',
          name: 'leapmux',
          path: '/a/SKILL.md',
          state: 'modified',
          files: [
            { relativeFile: 'SKILL.md', unifiedDiff: '+machine-a-diff\n', truncated: false },
          ],
        },
      ],
    })

    render(() => <DevtoolsControl />)

    fireEvent.click(await screen.findByRole('button', { name: 'Machine A' }))
    fireEvent.click(await screen.findByRole('button', { name: 'View Diff' }))
    await screen.findByText('+machine-a-diff')

    // Switch to Machine B: Machine A's diff must not leak onto Machine B.
    fireEvent.click(screen.getByRole('button', { name: 'Machine B' }))
    await screen.findByRole('region', { name: 'Details for Machine B' })
    expect(screen.queryByText('+machine-a-diff')).not.toBeInTheDocument()

    // Clicking Close dismisses the inline detail panel.
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(screen.queryByTestId('devtools-detail')).not.toBeInTheDocument()
  })

  it('aborts an outstanding diff RPC on Close and discards a separate late response', async () => {
    const note = {
      id: 'skill:leapmux',
      kind: SetupNoteKind.SKILL_EDITED,
      severity: SetupNoteSeverity.WARNING,
      path: '/skills/leapmux/SKILL.md',
      title: 'Edited skill',
      canDiff: true,
      skillName: 'leapmux',
      skillTarget: 'agents',
    }
    const studio = makeMachine({
      route: 'desktop',
      label: 'Studio',
      status: setupHost('studio', {
        agents: {
          state: SetupCapabilityState.ON,
          notes: [
            note,
            {
              ...note,
              id: 'missing-name',
              title: 'Missing skill name',
              skillName: '',
            },
            {
              ...note,
              id: 'missing-target',
              title: 'Missing skill target',
              skillTarget: '',
            },
          ],
        },
      }),
    })
    mocks.inspectMachines.mockResolvedValue({
      machines: [studio],
    })
    const aborted = vi.fn()
    const late = deferred<{ results: unknown[] }>()
    mocks.diffCall.mockImplementationOnce((_worker, _request, { signal }) => new Promise((_resolve, reject) => {
      signal.addEventListener('abort', () => {
        aborted()
        reject(signal.reason)
      }, { once: true })
    })).mockReturnValueOnce(late.promise)
    render(() => <DevtoolsControl />)

    const machineButton = await screen.findByRole('button', { name: 'Studio' })
    fireEvent.click(machineButton)
    for (const id of ['missing-name', 'missing-target']) {
      const malformed = screen.getByTestId(`setup-note-${id}`)
      expect(within(malformed).queryByRole('button', { name: 'View Diff' })).not.toBeInTheDocument()
    }
    expect(mocks.diffCall).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'View Diff' }))
    expect(mocks.diffCall).toHaveBeenCalledWith(undefined, {
      skillNames: ['leapmux'],
      targets: ['agents'],
      includeMissing: false,
    }, {
      signal: expect.any(AbortSignal),
    })
    expect(aborted).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(aborted).toHaveBeenCalledOnce()

    fireEvent.click(machineButton)
    fireEvent.click(screen.getByRole('button', { name: 'View Diff' }))
    expect(mocks.diffCall).toHaveBeenCalledTimes(2)
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    fireEvent.click(machineButton)
    late.resolve({
      results: [
        {
          name: note.skillName,
          target: note.skillTarget,
          path: note.path,
          state: 'modified',
          files: [
            { relativeFile: 'SKILL.md', unifiedDiff: '+stale reply', truncated: false },
          ],
        },
      ],
    })
    await settle()
    expect(screen.getByRole('button', { name: 'View Diff' })).toBeInTheDocument()
    expect(screen.queryByText('+stale reply')).not.toBeInTheDocument()
  })

  it('surfaces inline errors when Turn on for all or resolveNote fails and matches target by route and workerId', async () => {
    setTargetSignal('w-remote')
    const desktop = makeMachine({
      route: 'desktop',
      label: 'This computer',
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    const remote = makeMachine({
      route: 'w-remote',
      workerId: 'w-remote',
      label: 'gpu-box',
      status: setupHost('dest-remote', {
        agents: { state: SetupCapabilityState.OFF },
        workerId: 'w-remote',
        terminal: {
          capability: SetupCapability.TERMINAL,
          state: SetupCapabilityState.ON,
          notes: [
            {
              id: 'shell:zsh:1',
              capability: SetupCapability.TERMINAL,
              kind: SetupNoteKind.LINE_REMOVED,
              severity: SetupNoteSeverity.WARNING,
              title: 'Shell line removed',
              message: 'Removed from ~/.zshrc.',
              canResolve: true,
            },
          ],
        },
      }),
    })
    mocks.inspectMachines.mockResolvedValue({
      machines: [desktop, remote],
    })
    mocks.setCall.mockRejectedValueOnce(new Error('resolve failed'))
    mocks.setCall.mockResolvedValueOnce(create(SetDevtoolsResponseSchema, {
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
      }),
    }))
    mocks.setCall.mockRejectedValueOnce(new Error('remote busy'))

    render(() => <DevtoolsControl />)

    // Deep link matched route === 'w-remote'.
    await screen.findByRole('region', { name: 'Details for gpu-box' })

    // Trigger resolveNote failure.
    fireEvent.click(screen.getByRole('button', { name: 'Add It Back' }))
    await screen.findByText('gpu-box: resolve failed. Refresh to check again.')
    expect(screen.queryByRole('switch', { name: 'gpu-box Coding agents' })).not.toBeInTheDocument()
    expect(screen.getByRole('switch', { name: 'This computer Coding agents' })).toBeEnabled()

    mocks.inspectMachine.mockResolvedValue(remote)
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Turn On Coding Agents for All' }))
    await screen.findByText('gpu-box: remote busy. Refresh to check again.')
  })

  it('keeps an in-flight toggle committed when Refresh starts mid-flight and resolves later with stale state', async () => {
    const initial = makeMachine({
      route: 'desktop',
      label: 'This computer',
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    const staleRefresh = deferred<{ machines: SetupMachine[] }>()
    mocks.inspectMachines
      .mockResolvedValueOnce({
        machines: [initial],
      })
      .mockImplementationOnce(async (_signal: AbortSignal, onUpdate?: (s: { machines: SetupMachine[] }) => void) => {
        onUpdate?.({
          machines: [
            { ...initial, loading: true, status: undefined },
          ],
        })
        return staleRefresh.promise
      })

    const toggleDone = deferred<ReturnType<typeof create<typeof SetDevtoolsResponseSchema>>>()
    mocks.setCall.mockReturnValueOnce(toggleDone.promise)

    render(() => <DevtoolsControl />)
    const sw = await screen.findByRole('switch', { name: 'This computer Terminal' })
    fireEvent.click(sw)
    await waitFor(() => expect(sw).toBeDisabled())

    // Click Refresh while the toggle is still in flight.
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    await Promise.resolve()
    // The switch must not be replaced by a loading spinner during an in-flight mutation.
    expect(screen.getByRole('switch', { name: 'This computer Terminal' })).toBeInTheDocument()

    // Now the toggle finishes ON, followed by the stale Refresh resolving with OFF.
    toggleDone.resolve(create(SetDevtoolsResponseSchema, {
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
      }),
    }))
    await waitFor(() =>
      expect(screen.getByRole('switch', { name: 'This computer Terminal' })).toBeChecked(),
    )

    staleRefresh.resolve({
      machines: [initial],
    })
    await Promise.resolve()
    await Promise.resolve()
    expect(screen.getByRole('switch', { name: 'This computer Terminal' })).toBeChecked()
  })

  it('shows the matching Set result after a same-route Refresh fails and drops the queued switch', async () => {
    const studio = makeMachine({ route: 'desktop', label: 'Studio' })
    const mutation = deferred<ReturnType<typeof create<typeof SetDevtoolsResponseSchema>>>()
    mocks.inspectMachines.mockResolvedValueOnce({
      machines: [studio],
    }).mockResolvedValueOnce({
      machines: [
        { ...studio, status: undefined, error: 'could not read settings' },
      ],
    })
    mocks.setCall.mockReturnValueOnce(mutation.promise)
    render(() => <DevtoolsControl />)

    fireEvent.click(await screen.findByRole('switch', { name: 'Studio Terminal' }))
    fireEvent.click(screen.getByRole('switch', { name: 'Studio Coding agents' }))
    await waitFor(() => expect(mocks.setCall).toHaveBeenCalledOnce())
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    await screen.findByText('Check failed')

    mutation.resolve(create(SetDevtoolsResponseSchema, {
      status: studio.status,
      applyError: 'Setup failed',
      restoreFailures: [
        { sourcePath: '/backup/zshrc', destinationPath: '/home/dev/.zshrc', instruction: 'Copy the file' },
      ],
    }))
    await settle()

    const restore = screen.getByRole('alert')
    expect(restore).toHaveTextContent('Copy the file')
    expect(restore).toHaveTextContent('/backup/zshrc')
    expect(restore).toHaveTextContent('/home/dev/.zshrc')
    expect(screen.queryByText('Check failed')).not.toBeInTheDocument()
    expect(screen.getByRole('switch', { name: 'Studio Coding agents' })).toBeEnabled()
    expect(mocks.setCall).toHaveBeenCalledOnce()
  })

  it('tracks per-note resolving state across queued note resolutions without re-enabling the first note', async () => {
    const machine = makeMachine({
      route: 'desktop',
      label: 'This computer',
      status: setupHost('dest-local', {
        terminal: {
          capability: SetupCapability.TERMINAL,
          state: SetupCapabilityState.ON,
          notes: [
            {
              id: 'shell:zsh:1',
              capability: SetupCapability.TERMINAL,
              kind: SetupNoteKind.LINE_REMOVED,
              severity: SetupNoteSeverity.WARNING,
              title: 'Removed zsh line',
              message: 'Removed from ~/.zshrc',
              canResolve: true,
            },
            {
              id: 'shell:bash:1',
              capability: SetupCapability.TERMINAL,
              kind: SetupNoteKind.LINE_REMOVED,
              severity: SetupNoteSeverity.WARNING,
              title: 'Removed bash line',
              message: 'Removed from ~/.bashrc',
              canResolve: true,
            },
          ],
        },
      }),
    })
    mocks.inspectMachines.mockResolvedValue({
      machines: [machine],
    })
    const firstResolve = deferred<ReturnType<typeof create<typeof SetDevtoolsResponseSchema>>>()
    const secondResolve = deferred<ReturnType<typeof create<typeof SetDevtoolsResponseSchema>>>()
    mocks.setCall
      .mockReturnValueOnce(firstResolve.promise)
      .mockReturnValueOnce(secondResolve.promise)

    render(() => <DevtoolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'This computer' }))
    const buttons = await screen.findAllByRole('button', { name: 'Add It Back' })
    expect(buttons).toHaveLength(2)

    fireEvent.click(buttons[0]!)
    fireEvent.click(buttons[1]!)

    // Both note buttons must stay disabled while their queued resolutions are pending.
    await waitFor(() => {
      const busy = screen.getAllByRole('button', { name: 'Adding…' })
      expect(busy).toHaveLength(2)
      expect(busy[0]).toHaveAttribute('aria-disabled', 'true')
      expect(busy[1]).toHaveAttribute('aria-disabled', 'true')
    })

    firstResolve.resolve(create(SetDevtoolsResponseSchema, { status: machine.status }))
    secondResolve.resolve(create(SetDevtoolsResponseSchema, { status: machine.status }))
    await waitFor(() => expect(mocks.setCall).toHaveBeenCalledTimes(2))
  })

  it('never turns a capability OFF when Turn on for all runs after a queued mutation already turned it ON', async () => {
    const desktop = makeMachine({
      route: 'desktop',
      label: 'This computer',
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    const remote = makeMachine({
      route: 'w-remote',
      workerId: 'w-remote',
      label: 'gpu-box',
      status: setupHost('dest-remote', {
        workerId: 'w-remote',
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    mocks.inspectMachines.mockResolvedValue({
      machines: [desktop, remote],
    })

    const agentsToggle = deferred<ReturnType<typeof create<typeof SetDevtoolsResponseSchema>>>()
    mocks.setCall.mockImplementation((workerId: string | undefined, req: { terminal?: boolean, agents?: boolean }) => {
      if (workerId === undefined && req.agents === true)
        return agentsToggle.promise
      return Promise.resolve(create(SetDevtoolsResponseSchema, {
        status: setupHost(workerId === 'w-remote'
          ? 'dest-remote'
          : 'dest-local', {
          workerId: workerId ?? '',
          terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
          agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.ON, notes: [] },
        }),
      }))
    })

    render(() => <DevtoolsControl />)
    // Start an Agents toggle on desktop (its server response will also report Terminal already ON).
    fireEvent.click(await screen.findByRole('switch', { name: 'This computer Coding agents' }))
    // While desktop's queue is busy, click Turn on for all in the Terminal column.
    fireEvent.click(screen.getAllByRole('button', { name: /Turn On .* for All/ })[0]!)

    agentsToggle.resolve(create(SetDevtoolsResponseSchema, {
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.ON, notes: [] },
      }),
    }))

    await waitFor(() => {
      expect(screen.getByRole('switch', { name: 'gpu-box Terminal' })).toBeChecked()
      expect(screen.getByRole('switch', { name: 'This computer Terminal' })).toBeChecked()
    })
    // Allow any queued turnOnForAll continuation to settle, then assert it did NOT flip Terminal off.
    await Promise.resolve()
    await Promise.resolve()
    expect(screen.getByRole('switch', { name: 'This computer Terminal' })).toBeChecked()
    expect(mocks.setCall.mock.calls.filter(([id]) => id === undefined)).toHaveLength(1)
  })

  it('does not mount or inspect when signed out and surfaces SetDevtools warnings', async () => {
    setTrustScope({ userId: '', signal: new AbortController().signal })
    render(() => <DevtoolsControl />)
    expect(mocks.inspectMachines).not.toHaveBeenCalled()
    expect(screen.queryByTestId('devtools')).not.toBeInTheDocument()

    cleanup()
    setTrustScope({ userId: 'u-1', signal: new AbortController().signal })
    const desktop = makeMachine({
      route: 'desktop',
      label: 'This computer',
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    mocks.inspectMachines.mockResolvedValue({
      machines: [desktop],
    })
    mocks.setCall.mockResolvedValue(create(SetDevtoolsResponseSchema, {
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
      warnings: ['could not generate zsh completion'],
    }))

    render(() => <DevtoolsControl />)
    fireEvent.click(await screen.findByRole('switch', { name: 'This computer Terminal' }))
    await screen.findByText(/could not generate zsh completion/)
  })

  it.each(['new account', 'removed', 'new account after a failed check'])('discards a queued switch for a changed route (%s)', async (change) => {
    const machine = makeMachine({ route: 'desktop', label: 'Studio' })
    const pending = deferred<ReturnType<typeof create<typeof SetDevtoolsResponseSchema>>>()
    const failedCheck = change === 'new account after a failed check'
    mocks.inspectMachines.mockResolvedValueOnce({
      machines: [machine],
    })
    if (failedCheck) {
      mocks.inspectMachines.mockResolvedValueOnce({
        machines: [
          { ...machine, status: undefined, error: 'unreachable' },
        ],
      })
    }
    mocks.inspectMachines.mockResolvedValueOnce({
      machines: change === 'removed'
        ? []
        : [
            {
              ...machine,
              status: setupHost('new'),
            },
          ],
    })
    mocks.setCall.mockReturnValueOnce(pending.promise)
    render(() => <DevtoolsControl />)
    fireEvent.click(await screen.findByRole('switch', { name: 'Studio Terminal' }))
    fireEvent.click(screen.getByRole('switch', { name: 'Studio Coding agents' }))
    await waitFor(() => expect(mocks.setCall).toHaveBeenCalledOnce())
    const refresh = screen.getByRole('button', { name: 'Refresh' })
    if (failedCheck) {
      fireEvent.click(refresh)
      await screen.findByText('Check failed')
      await waitFor(() => expect(refresh).toBeEnabled())
    }
    fireEvent.click(refresh)
    await waitFor(() => expect(refresh).toBeEnabled())
    expect(mocks.inspectMachines).toHaveBeenCalledTimes(failedCheck ? 3 : 2)
    pending.resolve(create(SetDevtoolsResponseSchema, {
      status: machine.status,
      warnings: ['old account'],
    }))
    await settle()
    expect(screen.queryByText('old account')).toBeNull()
    if (change === 'removed') {
      expect(screen.queryAllByRole('switch')).toHaveLength(0)
      expect(screen.getByTestId('devtools-empty')).toBeInTheDocument()
    }
    else {
      expect(screen.getByRole('switch', { name: 'Studio Terminal' })).toBeEnabled()
      expect(screen.getByRole('switch', { name: 'Studio Coding agents' })).toBeEnabled()
    }
    expect(mocks.setCall).toHaveBeenCalledOnce()
    expect(mocks.setCall.mock.calls[0]?.[1]).toEqual({ terminal: true, expectedDestinationId: 'desktop' })
  })

  it.each(['missing status', 'other Worker', 'other destination'])('rejects a setup reply with %s before showing its result', async (mismatch) => {
    const machine = makeMachine({ route: 'w1', workerId: 'w1', label: 'Studio' })
    mocks.inspectMachines.mockResolvedValue({
      machines: [machine],
    })
    const reply = create(SetDevtoolsResponseSchema, {
      warnings: ['private warning'],
      restoreFailures: [
        { sourcePath: '/private/backup', destinationPath: '/private/copy', instruction: 'Private instruction' },
      ],
    })
    if (mismatch !== 'missing status') {
      reply.status = setupHost(mismatch === 'other destination'
        ? 'different'
        : 'w1', {
        workerId: mismatch === 'other Worker'
          ? 'w2'
          : 'w1',
        terminal: { state: SetupCapabilityState.ON },
      })
    }
    mocks.setCall.mockResolvedValue(reply)
    render(() => <DevtoolsControl />)
    const toggle = await screen.findByRole('switch', { name: 'Studio Terminal' })
    fireEvent.click(toggle)
    await screen.findByText('Couldn’t verify this machine. Refresh to check again.')
    expect(toggle).not.toBeInTheDocument()
    expect(screen.getByTestId('devtools')).not.toHaveTextContent(/private/i)
    expect(mocks.setCall).toHaveBeenCalledOnce()
  })

  it('confirms fourteen copies together and keeps paths collapsed', async () => {
    const notes = Array.from({ length: 14 }, (_, i) => ({
      id: String(i),
      severity: SetupNoteSeverity.WARNING,
      kind: SetupNoteKind.SKILL_EDITED,
      canResolve: true,
    }))
    const row = makeMachine({
      route: 'desktop',
      label: 'Studio',
      status: setupHost('desktop', {
        agents: { state: SetupCapabilityState.ON, notes },
      }),
    })
    mocks.inspectMachines.mockResolvedValue({
      machines: [row],
    })
    mocks.setCall.mockResolvedValue(create(SetDevtoolsResponseSchema, {
      status: setupHost('desktop'),
      changes: [
        {
          paths: ['/skill'],
          backupPath: '/backup',
        },
      ],
    }))
    render(() => <DevtoolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'Fix All' }))
    expect(mocks.setCall).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Confirm Fix (Saves Backups)' }))
    const changes = await screen.findByRole('button', { name: 'Changes (1)' })
    expect(mocks.setCall).toHaveBeenCalledOnce()
    expect(mocks.setCall.mock.calls[0]?.[1]).toEqual({
      resolveNoteIds: notes.map(n => n.id),
      expectedDestinationId: 'desktop',
    })
    expect(screen.queryByText('/backup')).toBeNull()
    fireEvent.click(changes)
    expect(screen.getByText('/backup')).toBeInTheDocument()
  })

  it('retries a check, focuses its issue, then repairs without confirmation', async () => {
    const row = makeMachine({
      route: 'desktop',
      label: 'Studio',
      error: 'unavailable',
      status: undefined,
    })
    const pending = deferred<{ machines: SetupMachine[] }>()
    mocks.inspectMachines.mockReturnValue(pending.promise)
    mocks.inspectMachine.mockResolvedValue({
      ...row,
      error: undefined,
      status: setupHost('here', {
        terminal: {
          state: SetupCapabilityState.ON,
          notes: [
            {
              id: 'safe',
              kind: SetupNoteKind.CLI_MISSING,
              severity: SetupNoteSeverity.WARNING,
              canResolve: true,
            },
          ],
        },
      }),
    })
    mocks.setCall.mockResolvedValue(create(SetDevtoolsResponseSchema, {
      status: setupHost('here'),
    }))
    render(() => <DevtoolsControl />)
    await screen.findByText('Checking machines…')
    pending.resolve({
      machines: [row],
    })
    fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
    fireEvent.click(await screen.findByRole('button', { name: /1 issue for Studio/ }))
    await waitFor(() => expect(document.activeElement).toHaveTextContent('Terminal'))
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(screen.getByRole('button', { name: 'Studio' })).toHaveFocus()
    const fix = screen.getByRole('button', { name: 'Fix' })
    fix.focus()
    fireEvent.click(fix)
    await waitFor(() => expect(mocks.setCall).toHaveBeenCalledWith(undefined, {
      resolveNoteIds: ['safe'],
      expectedDestinationId: 'here',
    }, expect.anything()))
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Fix' })).toBeNull())
    expect(screen.getByRole('button', { name: 'Studio' })).toHaveFocus()
  })

  it('keeps a newer fleet observation when an older row Retry completes', async () => {
    const failed = makeMachine({
      route: 'worker',
      label: 'Studio',
      workerId: 'worker',
      status: undefined,
      error: 'unreachable',
    })
    const earlier = setupHost('account-a', { workerId: 'worker', account: 'Earlier account' })
    const newer = setupHost('account-b', { workerId: 'worker', account: 'Newer account' })
    const retry = deferred<SetupMachine>()
    mocks.inspectMachines.mockResolvedValueOnce({
      machines: [failed],
    }).mockResolvedValueOnce({
      machines: [
        { ...failed, status: newer, error: undefined },
      ],
    })
    mocks.inspectMachine.mockReturnValueOnce(retry.promise)
    mocks.setCall.mockResolvedValue(create(SetDevtoolsResponseSchema, { status: newer }))
    render(() => <DevtoolsControl />)

    fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    await screen.findByRole('switch', { name: 'Newer account Terminal' })
    retry.resolve({ ...failed, status: earlier, error: undefined })
    await settle()

    expect(screen.queryByRole('switch', { name: 'Earlier account Terminal' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('switch', { name: 'Newer account Terminal' }))
    await waitFor(() => expect(mocks.setCall).toHaveBeenCalledExactlyOnceWith(
      'worker',
      { terminal: true, expectedDestinationId: 'account-b' },
      expect.anything(),
    ))
  })

  it('resets confirmation when the same number of different copies need replacement', async () => {
    const machine = (id: string) => makeMachine({
      route: 'desktop',
      label: 'Studio',
      status: setupHost('here', {
        agents: {
          state: SetupCapabilityState.ON,
          notes: [
            {
              id,
              kind: SetupNoteKind.SKILL_EDITED,
              severity: SetupNoteSeverity.WARNING,
              canResolve: true,
            },
          ],
        },
      }),
    })
    mocks.inspectMachines.mockResolvedValueOnce({
      machines: [
        machine('a'),
      ],
    }).mockResolvedValueOnce({
      machines: [
        machine('b'),
      ],
    })
    render(() => <DevtoolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'Fix (1)' }))
    expect(screen.getByRole('button', { name: /Confirm Fix/ })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    await waitFor(() => expect(screen.queryByRole('button', { name: /Confirm Fix/ })).toBeNull())
    fireEvent.click(screen.getByRole('button', { name: 'Fix (1)' }))
    expect(mocks.setCall).not.toHaveBeenCalled()
  })

  it('keeps independent restoration details when one machine cannot read status', async () => {
    mocks.inspectMachines.mockResolvedValue({
      machines: ['one', 'two'].map(route => makeMachine({ route, label: route, workerId: route })),
    })
    mocks.setCall.mockImplementation(async (id: string) => create(SetDevtoolsResponseSchema, {
      status: setupHost(id, id === 'one'
        ? {
            terminal: { state: SetupCapabilityState.UNAVAILABLE },
            agents: { state: SetupCapabilityState.UNAVAILABLE },
          }
        : {}),
      applyError: 'Setup failed',
      restoreFailures: [
        { sourcePath: `/backup/${id}`, destinationPath: `/original/${id}`, instruction: 'Copy the file' },
      ],
    }))
    render(() => <DevtoolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'Turn On Terminal for All' }))
    await screen.findByText('/backup/one')
    await screen.findByText('/backup/two')
    expect(screen.getByText('/original/one')).toBeInTheDocument()
    expect(screen.getByText('/original/two')).toBeInTheDocument()
    expect(screen.queryByRole('switch', { name: 'one Terminal' })).toBeNull()
    expect(screen.getAllByRole('button', { name: 'Copy Backup Path' })).toHaveLength(2)
    setTrustScope(null)
    expect(screen.queryByText('/backup/one')).toBeNull()
  })

  it('cancels a row retry on disposal without an unhandled rejection', async () => {
    mocks.inspectMachines.mockResolvedValue({
      machines: [
        makeMachine({
          route: 'desktop',
          label: 'Studio',
          status: undefined,
          error: 'failed',
        }),
      ],
    })
    let signal: AbortSignal | undefined
    mocks.inspectMachine.mockImplementation((_row, current: AbortSignal) => new Promise((_resolve, reject) => {
      signal = current
      current.addEventListener('abort', () => reject(current.reason), { once: true })
    }))
    const view = render(() => <DevtoolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
    view.unmount()
    expect(signal?.aborted).toBe(true)
  })

  it('updates offline and failed row metadata after inspection finishes', async () => {
    mocks.inspectMachines.mockResolvedValue({
      machines: [
        makeMachine({
          route: 'offline',
          workerId: 'offline',
          label: 'Worker 1',
          os: '',
          status: undefined,
          online: false,
        }),
        makeMachine({
          route: 'failed',
          workerId: 'failed',
          label: 'Worker 2',
          os: '',
          status: undefined,
          error: 'unreachable',
        }),
      ],
    })
    render(() => <DevtoolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'Worker 1' }))
    expect(screen.getByRole('region', { name: 'Details for Worker 1' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Worker 2' })).toBeInTheDocument()

    setWorkerMetadata({
      offline: { name: 'Offline studio', os: 'darwin' },
      failed: { name: 'Build server', os: 'windows' },
    })
    const detail = await screen.findByRole('region', { name: 'Details for Offline studio' })
    expect(within(detail).getByText('macOS')).toBeInTheDocument()
    const failed = screen.getByTestId('devtools-row-failed')
    expect(within(failed).getByRole('button', { name: 'Build server' })).toBeInTheDocument()
    expect(within(failed).getByText('Windows')).toBeInTheDocument()
    expect(within(failed).getByText('Check failed')).toBeInTheDocument()
    expect(mocks.inspectMachines).toHaveBeenCalledOnce()
  })

  it('moves selected details to Desktop when a row Retry verifies its alias', async () => {
    const desktop = makeMachine({
      route: 'desktop',
      label: 'Studio',
      status: setupHost('local'),
    })
    const alias = makeMachine({
      route: 'daemon',
      workerId: 'daemon',
      label: 'Local daemon',
      status: undefined,
      error: 'unreachable',
    })
    mocks.inspectMachines.mockResolvedValue({
      machines: [desktop, alias],
    })
    mocks.inspectMachine.mockResolvedValue({
      ...alias,
      error: undefined,
      status: setupHost('local', { workerId: 'daemon' }),
    })
    render(() => <DevtoolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'Local daemon' }))
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('region', { name: 'Details for Studio' })).toBeInTheDocument()
    expect(screen.queryByTestId('devtools-row-daemon')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Turn On Terminal for All' })).not.toBeInTheDocument()
  })

  it('keeps a known alias hidden until a fresh check verifies a separate destination', async () => {
    const desktop = makeMachine({
      route: 'desktop',
      label: 'Studio',
      status: setupHost('local'),
    })
    const alias = makeMachine({
      route: 'daemon',
      workerId: 'daemon',
      label: 'Local daemon',
      status: undefined,
      error: 'unreachable',
    })
    const fresh = deferred<{ machines: SetupMachine[] }>()
    mocks.inspectMachines.mockResolvedValueOnce({
      machines: [desktop, alias],
    }).mockImplementationOnce((_signal, update) => {
      update({
        machines: [
          desktop,
          { ...alias, loading: true, error: undefined },
        ],
      })
      return fresh.promise
    })
    mocks.inspectMachine.mockResolvedValue({
      ...alias,
      error: undefined,
      status: setupHost('local', { workerId: 'daemon' }),
    })
    render(() => <DevtoolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(screen.queryByTestId('devtools-row-daemon')).not.toBeInTheDocument())
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    expect(screen.queryByTestId('devtools-row-daemon')).not.toBeInTheDocument()

    fresh.resolve({
      machines: [
        desktop,
        {
          ...alias,
          error: undefined,
          status: setupHost('separate', { workerId: 'daemon' }),
        },
      ],
    })
    expect(await screen.findByRole('switch', { name: 'Local daemon Terminal' })).toBeEnabled()
    expect(screen.getByRole('switch', { name: 'Studio Terminal' })).toBeEnabled()
  })

  it('keeps a newer distinct Worker when older progressive discovery sees it as a Desktop alias', async () => {
    const { inspectMachines } = await vi.importActual<typeof import('~/api/devtools')>('~/api/devtools')
    const desktop = makeMachine({
      route: 'desktop',
      label: 'Studio',
      status: setupHost('local'),
    })
    const daemon = makeMachine({
      route: 'daemon',
      workerId: 'daemon',
      label: 'Worker 1',
      status: setupHost('earlier', { workerId: 'daemon' }),
    })
    const fleetDaemon = deferred<{ status: SetupMachine['status'] }>()
    const sibling = deferred<{ status: SetupMachine['status'] }>()
    mocks.listAllWorkers.mockResolvedValue(['daemon', 'sibling'].map(id => create(WorkerSchema, { id, online: true })))
    mocks.desktopGet.mockResolvedValue({ status: desktop.status })
    mocks.workerGet.mockImplementation((id: string) => id === 'daemon'
      ? fleetDaemon.promise
      : sibling.promise)
    mocks.inspectMachines.mockResolvedValueOnce({
      machines: [desktop, daemon],
    }).mockImplementationOnce(inspectMachines)
    mocks.inspectMachine.mockResolvedValue({
      ...daemon,
      status: setupHost('newer', { workerId: 'daemon', account: 'Separate account' }),
    })
    render(() => <DevtoolsControl />)

    fireEvent.click(await screen.findByRole('button', { name: 'Worker 1' }))
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    await waitFor(() => expect(mocks.workerGet).toHaveBeenCalledWith('daemon', {}, expect.anything()))
    fireEvent.click(screen.getByRole('button', { name: 'Refresh Worker 1' }))
    await screen.findByRole('region', { name: 'Details for Separate account' })

    fleetDaemon.resolve({
      status: setupHost('local', { workerId: 'daemon' }),
    })
    await settle()
    expect(screen.getByRole('region', { name: 'Details for Separate account' })).toBeInTheDocument()
    expect(screen.getByTestId('devtools-row-sibling')).toHaveTextContent('Checking')
    sibling.resolve({
      status: setupHost('sibling'),
    })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Refresh' })).toBeEnabled())
    expect(screen.getByRole('switch', { name: 'Separate account Terminal' })).toBeEnabled()
  })

  it('shows a distinct Worker after competing Desktop and progressive fleet checks', async () => {
    const api = await vi.importActual<typeof import('~/api/devtools')>('~/api/devtools')
    const desktop = makeMachine({
      route: 'desktop',
      label: 'This computer',
      status: setupHost('local', { workerId: '' }),
    })
    const alias = makeMachine({
      route: 'daemon',
      workerId: 'daemon',
      label: 'Worker 1',
      status: setupHost('local', { workerId: 'daemon' }),
    })
    const fleetDesktop = deferred<{ status: SetupMachine['status'] }>()
    const fleetDaemon = deferred<{ status: SetupMachine['status'] }>()
    const sibling = deferred<{ status: SetupMachine['status'] }>()
    mocks.listAllWorkers.mockResolvedValue(['daemon', 'sibling'].map(id => create(WorkerSchema, { id, online: true })))
    mocks.desktopGet.mockReturnValueOnce(fleetDesktop.promise).mockResolvedValueOnce({
      status: setupHost('new-desktop', { workerId: '', account: 'New desktop account' }),
    })
    mocks.workerGet.mockImplementation((id: string) => id === 'daemon'
      ? fleetDaemon.promise
      : sibling.promise)
    mocks.inspectMachines.mockResolvedValueOnce({
      machines: [desktop, alias],
    }).mockImplementationOnce(api.inspectMachines)
    mocks.inspectMachine.mockImplementationOnce(api.inspectMachine)
    render(() => <DevtoolsControl />)

    fireEvent.click(await screen.findByRole('button', { name: 'This computer' }))
    expect(screen.queryByTestId('devtools-row-daemon')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    await waitFor(() => expect(mocks.workerGet).toHaveBeenCalledWith('daemon', {}, expect.anything()))
    fireEvent.click(screen.getByRole('button', { name: 'Refresh This computer' }))
    await screen.findByRole('region', { name: 'Details for This computer · New desktop account' })

    fleetDesktop.resolve({ status: desktop.status })
    fleetDaemon.resolve({
      status: setupHost('separate', { workerId: 'daemon', account: 'Separate account' }),
    })
    await settle()

    expect(screen.getByRole('switch', { name: 'Separate account Terminal' })).toBeEnabled()
    expect(screen.getByRole('region', { name: 'Details for This computer · New desktop account' })).toBeInTheDocument()
    expect(screen.getByTestId('devtools-row-sibling')).toHaveTextContent('Checking')
    sibling.resolve({
      status: setupHost('sibling'),
    })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Refresh' })).toBeEnabled())
    expect(screen.getByRole('switch', { name: 'Separate account Terminal' })).toBeEnabled()
  })

  it('removes a verified alias during progressive discovery while a sibling remains pending', async () => {
    const desktop = makeMachine({
      route: 'desktop',
      label: 'Studio',
      status: setupHost('local'),
    })
    const alias = makeMachine({
      route: 'daemon',
      workerId: 'daemon',
      label: 'Local daemon',
      status: setupHost('before', { workerId: 'daemon' }),
    })
    const sibling = makeMachine({
      route: 'sibling',
      workerId: 'sibling',
      label: 'Sibling',
      status: undefined,
      loading: true,
    })
    const inspection = deferred<{ machines: SetupMachine[] }>()
    const mutation = deferred<ReturnType<typeof create<typeof SetDevtoolsResponseSchema>>>()
    mocks.inspectMachines.mockResolvedValueOnce({
      machines: [desktop, alias],
    }).mockImplementationOnce((_signal, update) => {
      update({
        machines: [
          desktop,
          {
            ...alias,
            status: setupHost('local', { workerId: 'daemon' }),
          },
          sibling,
        ],
      })
      return inspection.promise
    })
    mocks.setCall.mockReturnValue(mutation.promise)
    render(() => <DevtoolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'Local daemon' }))
    fireEvent.click(screen.getByRole('switch', { name: 'Local daemon Terminal' }))
    fireEvent.click(screen.getByRole('switch', { name: 'Local daemon Coding agents' }))
    await waitFor(() => expect(mocks.setCall).toHaveBeenCalledOnce())
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))

    expect(await screen.findByRole('region', { name: 'Details for Studio' })).toBeInTheDocument()
    expect(screen.getByTestId('devtools-row-sibling')).toHaveTextContent('Checking')
    expect(screen.queryByTestId('devtools-row-daemon')).not.toBeInTheDocument()
    mutation.resolve(create(SetDevtoolsResponseSchema, { status: alias.status }))
    await settle()
    expect(mocks.setCall).toHaveBeenCalledOnce()
    inspection.resolve({
      machines: [
        desktop,
        {
          ...alias,
          status: setupHost('local', { workerId: 'daemon' }),
        },
        {
          ...sibling,
          loading: false,
          status: setupHost('sibling'),
        },
      ],
    })
  })

  it.each(['identity mismatch', 'transport failure'])('requires a fresh check before any further Set after %s', async (failure) => {
    const studio = makeMachine({ route: 'desktop', label: 'Studio' })
    const request = deferred<ReturnType<typeof create<typeof SetDevtoolsResponseSchema>>>()
    const fresh = deferred<{ machines: SetupMachine[] }>()
    mocks.inspectMachines.mockResolvedValueOnce({
      machines: [studio],
    }).mockResolvedValueOnce({
      machines: [
        { ...studio, status: undefined, error: 'still disconnected' },
      ],
    }).mockReturnValueOnce(fresh.promise)
    mocks.setCall.mockReturnValueOnce(request.promise).mockResolvedValue(create(SetDevtoolsResponseSchema, {
      status: setupHost('desktop', {
        agents: { state: SetupCapabilityState.ON },
      }),
    }))
    render(() => <DevtoolsControl />)
    fireEvent.click(await screen.findByRole('switch', { name: 'Studio Terminal' }))
    fireEvent.click(screen.getByRole('switch', { name: 'Studio Coding agents' }))
    await waitFor(() => expect(mocks.setCall).toHaveBeenCalledOnce())

    if (failure === 'identity mismatch') {
      request.resolve(create(SetDevtoolsResponseSchema, {
        status: setupHost('different'),
      }))
    }
    else {
      request.reject(new Error('disconnected'))
    }
    await screen.findByText(/Refresh to check again/)
    await settle()
    expect(mocks.setCall).toHaveBeenCalledOnce()
    expect(screen.queryByRole('switch', { name: 'Studio Coding agents' })).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Refresh' })).toBeEnabled())
    expect(screen.queryByRole('switch', { name: 'Studio Coding agents' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    expect(mocks.setCall).toHaveBeenCalledOnce()
    fresh.resolve({
      machines: [studio],
    })
    fireEvent.click(await screen.findByRole('switch', { name: 'Studio Coding agents' }))
    await waitFor(() => expect(mocks.setCall).toHaveBeenCalledTimes(2))
    expect(mocks.setCall).toHaveBeenLastCalledWith(undefined, {
      agents: true,
      expectedDestinationId: 'desktop',
    }, expect.anything())
  })

  it('retains accepted restoration paths through an unavailable read and clears them for a different destination', async () => {
    const one = makeMachine({ route: 'one', label: 'One', workerId: 'one' })
    const two = makeMachine({ route: 'two', label: 'Two', workerId: 'two' })
    mocks.inspectMachines.mockResolvedValueOnce({
      machines: [one, two],
    }).mockResolvedValueOnce({
      machines: [
        { ...one, status: undefined, error: 'unreachable' },
        two,
      ],
    }).mockResolvedValueOnce({
      machines: [one, two],
    }).mockResolvedValueOnce({
      machines: [
        {
          ...one,
          status: setupHost('different', { workerId: 'one' }),
        },
        two,
      ],
    })
    mocks.setCall.mockImplementation(async (id: string) => create(SetDevtoolsResponseSchema, {
      status: setupHost(id),
      restoreFailures: [
        { sourcePath: `/backup/${id}`, destinationPath: `/original/${id}`, instruction: 'Copy the file' },
      ],
    }))
    render(() => <DevtoolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'Turn On Terminal for All' }))
    await screen.findByText('/backup/one')
    await screen.findByText('/backup/two')
    const refresh = screen.getByRole('button', { name: 'Refresh' })
    fireEvent.click(refresh)
    await screen.findByText('Check failed')
    expect(screen.getByText('/backup/one')).toBeInTheDocument()
    expect(screen.getByText('/original/one')).toBeInTheDocument()
    expect(screen.getByText('/backup/two')).toBeInTheDocument()
    fireEvent.click(refresh)
    await screen.findByRole('switch', { name: 'One Terminal' })
    expect(screen.getByText('/backup/one')).toBeInTheDocument()
    fireEvent.click(refresh)
    await waitFor(() => expect(screen.queryByText('/backup/one')).not.toBeInTheDocument())
    expect(screen.getByText('/backup/two')).toBeInTheDocument()
  })

  it('announces routine outcomes in a stable polite region and failed restores immediately', async () => {
    const studio = makeMachine({ route: 'desktop', label: 'Studio' })
    mocks.inspectMachines.mockResolvedValue({
      machines: [studio],
    })
    mocks.setCall.mockResolvedValue(create(SetDevtoolsResponseSchema, {
      status: studio.status,
      warnings: ['Completion could not update'],
      applyError: 'Setup failed',
      restoreFailures: [
        { sourcePath: '/backup', destinationPath: '/original', instruction: 'Copy the file' },
      ],
    }))
    render(() => <DevtoolsControl />)
    const toggle = await screen.findByRole('switch', { name: 'Studio Terminal' })
    const liveRegion = screen.getByTestId('devtools-row-desktop').querySelector('[aria-live="polite"]')
    fireEvent.click(toggle)
    const warning = await screen.findByText('Completion could not update')
    expect(warning.closest('[role="alert"]')).toBeNull()
    expect(warning.closest('[aria-live="polite"]')).toBe(liveRegion)
    expect(screen.getByText('Setup failed').closest('[role="alert"]')).toBeNull()
    const restore = screen.getByRole('alert')
    expect(within(restore).getByText('Copy the file')).toBeInTheDocument()
    expect(within(restore).getByRole('button', { name: 'Copy Backup Path' })).toBeInTheDocument()
    expect(within(restore).getByRole('button', { name: 'Copy Path' })).toBeInTheDocument()
  })

  it.each(['partial result', 'focus moved', 'fleet result'])('restores focus only for the initiating Fix that disappeared (%s)', async (scenario) => {
    const notes = ['a', 'b'].map(id => ({
      id,
      kind: SetupNoteKind.CLI_MISSING,
      severity: SetupNoteSeverity.WARNING,
      canResolve: true,
    }))
    const status = (pendingNotes: typeof notes) => setupHost('studio', {
      terminal: { state: SetupCapabilityState.ON, notes: pendingNotes },
    })
    const studio = makeMachine({
      route: 'desktop',
      label: 'Studio',
      status: status(notes),
    })
    const sibling = makeMachine({ route: 'sibling', workerId: 'sibling', label: 'Sibling' })
    const repair = deferred<ReturnType<typeof create<typeof SetDevtoolsResponseSchema>>>()
    mocks.inspectMachines.mockResolvedValue({
      machines: [studio, sibling],
    })
    mocks.setCall.mockReturnValue(repair.promise)
    render(() => <DevtoolsControl />)
    const fix = await screen.findByRole('button', {
      name: scenario === 'fleet result'
        ? 'Fix All'
        : 'Fix',
    })
    const other = screen.getByRole('button', { name: 'Sibling' })
    fix.focus()
    expect(fix).toHaveFocus()
    fireEvent.click(fix)
    await waitFor(() => expect(mocks.setCall).toHaveBeenCalledOnce())
    if (scenario === 'focus moved') {
      other.focus()
      expect(other).toHaveFocus()
    }
    repair.resolve(create(SetDevtoolsResponseSchema, {
      status: status(scenario === 'partial result'
        ? notes.slice(1)
        : []),
    }))
    await waitFor(() => expect(fix).not.toBeInTheDocument())
    expect(scenario === 'focus moved'
      ? other
      : screen.getByRole('button', { name: 'Studio' })).toHaveFocus()
  })

  it('restores fleet focus to the first selected machine when a later machine finishes first', async () => {
    const note = {
      id: 'safe',
      kind: SetupNoteKind.CLI_MISSING,
      severity: SetupNoteSeverity.WARNING,
      canResolve: true,
    }
    const one = makeMachine({
      route: 'one',
      workerId: 'one',
      label: 'One',
      status: setupHost('one', {
        terminal: {
          state: SetupCapabilityState.ON,
          notes: [note],
        },
      }),
    })
    const two = makeMachine({
      route: 'two',
      workerId: 'two',
      label: 'Two',
      status: setupHost('two', {
        terminal: {
          state: SetupCapabilityState.ON,
          notes: [note],
        },
      }),
    })
    const first = deferred<ReturnType<typeof create<typeof SetDevtoolsResponseSchema>>>()
    const second = deferred<ReturnType<typeof create<typeof SetDevtoolsResponseSchema>>>()
    mocks.inspectMachines.mockResolvedValue({
      machines: [one, two],
    })
    mocks.setCall.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    render(() => <DevtoolsControl />)
    const fix = await screen.findByRole('button', { name: 'Fix All' })
    fix.focus()
    fireEvent.click(fix)
    await waitFor(() => expect(mocks.setCall).toHaveBeenCalledTimes(2))
    expect(fix).toHaveFocus()
    second.resolve(create(SetDevtoolsResponseSchema, {
      status: setupHost('two'),
    }))
    await waitFor(() => expect(fix).not.toBeInTheDocument())
    const oneButton = screen.getByRole('button', { name: 'One' })
    expect(oneButton).toHaveFocus()
    first.resolve(create(SetDevtoolsResponseSchema, {
      status: setupHost('one'),
    }))
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Fix All' })).not.toBeInTheDocument())
    expect(oneButton).toHaveFocus()
  })

  it('removes displayed backup paths immediately on scope abort', async () => {
    const controller = new AbortController()
    setTrustScope({ userId: 'u-1', signal: controller.signal })
    const row = makeMachine({ route: 'desktop', label: 'Studio' })
    mocks.inspectMachines.mockResolvedValue({
      machines: [row],
    })
    mocks.setCall.mockResolvedValue(create(SetDevtoolsResponseSchema, {
      status: row.status,
      changes: [
        {
          paths: ['/private/file'],
          backupPath: '/private/backup',
        },
      ],
    }))
    render(() => <DevtoolsControl />)
    fireEvent.click(await screen.findByRole('switch', { name: 'Studio Terminal' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Changes (1)' }))
    expect(screen.getByText('/private/backup')).toBeInTheDocument()
    controller.abort()
    expect(screen.queryByText('/private/backup')).toBeNull()
    expect(screen.queryByRole('switch')).toBeNull()
  })

  it('accepts a desktop SetDevtools reply when the local workerId appears mid-flight', async () => {
    const initial = makeMachine({
      route: 'desktop',
      label: 'This computer',
      status: setupHost('dest-local', {
        workerId: '',
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    mocks.inspectMachines.mockResolvedValue({
      machines: [initial],
    })
    mocks.setCall.mockResolvedValueOnce(create(SetDevtoolsResponseSchema, {
      status: setupHost('dest-local', {
        workerId: 'w-local',
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
      }),
      warnings: ['Local Worker started'],
    }))

    render(() => <DevtoolsControl />)
    fireEvent.click(await screen.findByRole('switch', { name: 'This computer Terminal' }))
    await screen.findByText('Local Worker started')
    expect(screen.getByRole('switch', { name: 'This computer Terminal' })).toBeChecked()
    expect(screen.queryByText(/verify this machine/i)).not.toBeInTheDocument()
  })

  it('preserves explicit ARIA table roles on loading, offline, error, detail, result, and footer rows', async () => {
    const online = makeMachine({
      route: 'desktop',
      label: 'Studio',
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    const offline = makeMachine({
      route: 'w-off',
      workerId: 'w-off',
      label: 'Offline box',
      online: false,
      status: undefined,
    })
    const failed = makeMachine({
      route: 'w-err',
      workerId: 'w-err',
      label: 'Failed box',
      status: undefined,
      error: 'unreachable',
    })
    const secondOnline = makeMachine({
      route: 'w-two',
      workerId: 'w-two',
      label: 'Build box',
      status: setupHost('dest-two', {
        workerId: 'w-two',
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.OFF, notes: [] },
      }),
    })
    mocks.inspectMachines.mockResolvedValue({
      machines: [online, secondOnline, offline, failed],
    })
    mocks.setCall.mockResolvedValueOnce(create(SetDevtoolsResponseSchema, {
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
      }),
      changes: [
        {
          summary: 'Installed CLI',
          paths: ['/bin/lmx'],
        },
      ],
    }))

    render(() => <DevtoolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'Studio' }))
    fireEvent.click(screen.getByRole('switch', { name: 'Studio Terminal' }))
    await screen.findByRole('button', { name: 'Changes (1)' })

    const table = screen.getByRole('table')
    for (const group of Array.from(table.querySelectorAll('thead, tbody, tfoot')))
      expect(group).toHaveAttribute('role', 'rowgroup')
    for (const row of Array.from(table.querySelectorAll('tr')))
      expect(row).toHaveAttribute('role', 'row')
    for (const cell of Array.from(table.querySelectorAll('td')))
      expect(cell).toHaveAttribute('role', 'cell')
  })

  it('recovers focus to the machine button when clicking Retry disconnects the Retry button', async () => {
    const failed = makeMachine({
      route: 'w-err',
      workerId: 'w-err',
      label: 'Failed box',
      status: undefined,
      error: 'unreachable',
    })
    const retryCheck = deferred<SetupMachine>()
    mocks.inspectMachines.mockResolvedValue({
      machines: [failed],
    })
    mocks.inspectMachine.mockReturnValueOnce(retryCheck.promise)

    render(() => <DevtoolsControl />)
    const retry = await screen.findByRole('button', { name: 'Retry' })
    retry.focus()
    expect(retry).toHaveFocus()
    fireEvent.click(retry)
    expect(retry).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Failed box' })).toHaveFocus()
    retryCheck.resolve({
      ...failed,
      loading: false,
      error: undefined,
      status: setupHost('w-err'),
    })
    await settle()
  })

  it('renders WorkerIcon on Worker rows and keeps the laptop icon on the desktop row', async () => {
    const desktop = makeMachine({
      route: 'desktop',
      label: 'This computer',
      os: 'darwin',
      status: setupHost('dest-local'),
    })
    const remote = makeMachine({
      route: 'w-gpu',
      workerId: 'w-gpu',
      label: 'gpu-box',
      os: 'linux',
      status: setupHost('dest-gpu'),
    })
    mocks.inspectMachines.mockResolvedValue({
      machines: [desktop, remote],
    })

    render(() => <DevtoolsControl />)
    const desktopRow = await screen.findByTestId('devtools-row-desktop')
    const remoteRow = await screen.findByTestId('devtools-row-w-gpu')

    expect(desktopRow.querySelector('[data-testid="worker-icon"]')).toBeNull()
    const workerIcon = remoteRow.querySelector('[data-testid="worker-icon"]')
    expect(workerIcon).not.toBeNull()
    expect(workerIcon?.getAttribute('data-worker-icon')).toBe('os:linux')
  })
})
