import type { SetupMachine } from '~/api/developerTools'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  SetDeveloperToolsResponseSchema,
  SetupCapability,
  SetupCapabilityState,
  SetupNoteKind,
} from '~/generated/proto/leapmux/v1/setup_pb'
import { deferred } from '~/test-support/async'
import { setupHost } from '~/test-support/developerTools'
import { DeveloperToolsControl } from './DeveloperToolsControl'

const mocks = vi.hoisted(() => ({
  inspectMachines: vi.fn(),
  setCall: vi.fn(),
  diffCall: vi.fn(),
  target: null as string | null,
  clearTarget: vi.fn(),
}))

const [trustScope, setTrustScope] = createSignal<{ userId: string, signal: AbortSignal } | null>(null)
const [targetSignal, setTargetSignal] = createSignal<string | null>(null)

vi.mock('~/context/AuthContext', () => ({
  useAuth: () => ({
    workerTrustScope: () => trustScope(),
  }),
}))

vi.mock('~/components/shell/UserMenuState', () => ({
  developerToolsTarget: () => targetSignal(),
  clearDeveloperToolsTarget: () => {
    mocks.clearTarget()
    setTargetSignal(null)
  },
}))

vi.mock('~/api/developerTools', () => ({
  inspectMachines: (...args: unknown[]) => mocks.inspectMachines(...args),
  developerToolsClient: (workerId?: string) => ({
    set: (req: unknown, opts?: unknown) => mocks.setCall(workerId, req, opts),
    diffSkills: (req: unknown, opts?: unknown) => mocks.diffCall(workerId, req, opts),
  }),
}))

function makeMachine(overrides: Partial<SetupMachine> & { route: string, label: string }): SetupMachine {
  return {
    os: 'linux',
    online: true,
    loading: false,
    status: setupHost(overrides.route),
    ...overrides,
  }
}

describe('DeveloperToolsControl', () => {
  beforeEach(() => {
    setTrustScope({ userId: 'u-1', signal: new AbortController().signal })
    setTargetSignal(null)
    mocks.inspectMachines.mockReset()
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
          installedSkills: 7,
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
          installedSkills: 0,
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
      return create(SetDeveloperToolsResponseSchema, {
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
            installedSkills: req.agents ? 7 : 0,
            totalSkills: 7,
            skillTargets: ['agents'],
            notes: [],
          },
        }),
      })
    })

    render(() => <DeveloperToolsControl />)

    const desktopTerminalSwitch = await screen.findByRole('switch', { name: 'This computer · dev@mbp Terminal' })
    expect(desktopTerminalSwitch).not.toBeChecked()

    // Offline and Unavailable rows show muted labels, not switches.
    expect(screen.getAllByText('Offline').length).toBeGreaterThanOrEqual(2)
    expect(screen.getAllByText('Unavailable').length).toBeGreaterThanOrEqual(2)

    // "Turn on for all" appears for both columns because >=2 toggleable machines exist and at least one is OFF.
    const turnOnButtons = screen.getAllByRole('button', { name: 'Turn on for all' })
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

  it('auto-expands a deep-linked machine via aliasWorkerIds and clears the target', async () => {
    setTargetSignal('w-local-daemon')
    const desktop = makeMachine({
      route: 'desktop',
      label: 'This computer · dev@mbp',
      aliasWorkerIds: ['w-local-daemon'],
      status: setupHost('dest-local'),
    })
    mocks.inspectMachines.mockResolvedValue({
      machines: [desktop],
    })

    render(() => <DeveloperToolsControl />)

    await screen.findByTestId('developer-tools-detail')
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
    mocks.setCall.mockResolvedValue(create(SetDeveloperToolsResponseSchema, {
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
      }),
    }))

    render(() => <DeveloperToolsControl />)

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
    render(() => <DeveloperToolsControl />)

    const empty = await screen.findByTestId('developer-tools-empty')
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
          installedSkills: 6,
          totalSkills: 7,
          skillTargets: ['agents'],
          notes: [
            {
              id: 'skill:agents:leapmux',
              capability: SetupCapability.AGENTS,
              kind: SetupNoteKind.SKILL_EDITED,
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

    render(() => <DeveloperToolsControl />)
    await screen.findByText('1 note')
    expect(mocks.inspectMachines).toHaveBeenCalledTimes(1)

    // Switch account -> keyed Show remounts DeveloperToolsSession.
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

    render(() => <DeveloperToolsControl />)

    const switchA = await screen.findByRole('switch', { name: 'This computer Terminal' })
    const switchB = screen.getByRole('switch', { name: 'build-box Terminal' })
    fireEvent.click(switchA)

    await waitFor(() => expect(switchA).toBeDisabled())
    expect(switchB).toBeEnabled()

    pendingA.reject(new Error('permission denied'))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('This computer: permission denied')
    expect(switchA).toBeEnabled()
    expect(switchA).not.toBeChecked()
  })

  it('retains developerToolsTarget while loading and clears an unmatched target once load completes', async () => {
    setTargetSignal('w-missing')
    const pendingInspect = deferred<{ machines: SetupMachine[] }>()
    mocks.inspectMachines.mockReturnValue(pendingInspect.promise)

    render(() => <DeveloperToolsControl />)
    await Promise.resolve()
    expect(mocks.clearTarget).not.toHaveBeenCalled()

    pendingInspect.resolve({
      machines: [
        makeMachine({ route: 'desktop', label: 'This computer' }),
      ],
    })
    await waitFor(() => expect(mocks.clearTarget).toHaveBeenCalledOnce())
    expect(screen.queryByTestId('developer-tools-detail')).not.toBeInTheDocument()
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

    const firstDone = deferred<ReturnType<typeof create<typeof SetDeveloperToolsResponseSchema>>>()
    const secondDone = deferred<ReturnType<typeof create<typeof SetDeveloperToolsResponseSchema>>>()
    let calls = 0
    mocks.setCall.mockImplementation(() => {
      calls++
      return calls === 1
        ? firstDone.promise
        : secondDone.promise
    })

    render(() => <DeveloperToolsControl />)
    const termSwitch = await screen.findByRole('switch', { name: 'This computer Terminal' })
    const agentsSwitch = screen.getByRole('switch', { name: 'This computer Coding agents' })

    // Rapidly click Terminal then Coding agents on the same row.
    fireEvent.click(termSwitch)
    fireEvent.click(agentsSwitch)

    // Second RPC must wait until the first completes (strict per-machine serialization).
    await Promise.resolve()
    expect(mocks.setCall).toHaveBeenCalledTimes(1)

    firstDone.resolve(create(SetDeveloperToolsResponseSchema, {
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
    }))

    await waitFor(() => expect(mocks.setCall).toHaveBeenCalledTimes(2))
    secondDone.resolve(create(SetDeveloperToolsResponseSchema, {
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

    render(() => <DeveloperToolsControl />)

    fireEvent.click(await screen.findByRole('button', { name: 'Machine A' }))
    fireEvent.click(await screen.findByRole('button', { name: 'View diff' }))
    await screen.findByText('+machine-a-diff')

    // Switch to Machine B: Machine A's diff must not leak onto Machine B.
    fireEvent.click(screen.getByRole('button', { name: 'Machine B' }))
    await screen.findByRole('region', { name: 'Details for Machine B' })
    expect(screen.queryByText('+machine-a-diff')).not.toBeInTheDocument()

    // Clicking Close dismisses the inline detail panel.
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(screen.queryByTestId('developer-tools-detail')).not.toBeInTheDocument()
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
        workerId: 'w-remote',
        terminal: {
          capability: SetupCapability.TERMINAL,
          state: SetupCapabilityState.OFF,
          notes: [
            {
              id: 'shell:zsh:1',
              capability: SetupCapability.TERMINAL,
              kind: SetupNoteKind.LINE_REMOVED,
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
    mocks.setCall.mockResolvedValueOnce(create(SetDeveloperToolsResponseSchema, {
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
      }),
    }))
    mocks.setCall.mockRejectedValueOnce(new Error('remote busy'))

    render(() => <DeveloperToolsControl />)

    // Deep link matched route === 'w-remote'.
    await screen.findByRole('region', { name: 'Details for gpu-box' })

    // Trigger resolveNote failure.
    fireEvent.click(screen.getByRole('button', { name: 'Add it back' }))
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('gpu-box: resolve failed'))

    // Trigger Turn on for all where desktop succeeds and remote fails.
    fireEvent.click(screen.getAllByRole('button', { name: 'Turn on for all' })[0]!)
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('gpu-box: remote busy'))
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

    const toggleDone = deferred<ReturnType<typeof create<typeof SetDeveloperToolsResponseSchema>>>()
    mocks.setCall.mockReturnValueOnce(toggleDone.promise)

    render(() => <DeveloperToolsControl />)
    const sw = await screen.findByRole('switch', { name: 'This computer Terminal' })
    fireEvent.click(sw)
    await waitFor(() => expect(sw).toBeDisabled())

    // Click Refresh while the toggle is still in flight.
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    await Promise.resolve()
    // The switch must not be replaced by a loading spinner during an in-flight mutation.
    expect(screen.getByRole('switch', { name: 'This computer Terminal' })).toBeInTheDocument()

    // Now the toggle finishes ON, followed by the stale Refresh resolving with OFF.
    toggleDone.resolve(create(SetDeveloperToolsResponseSchema, {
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
              title: 'Removed zsh line',
              message: 'Removed from ~/.zshrc',
              canResolve: true,
            },
            {
              id: 'shell:bash:1',
              capability: SetupCapability.TERMINAL,
              kind: SetupNoteKind.LINE_REMOVED,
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
    const firstResolve = deferred<ReturnType<typeof create<typeof SetDeveloperToolsResponseSchema>>>()
    const secondResolve = deferred<ReturnType<typeof create<typeof SetDeveloperToolsResponseSchema>>>()
    mocks.setCall
      .mockReturnValueOnce(firstResolve.promise)
      .mockReturnValueOnce(secondResolve.promise)

    render(() => <DeveloperToolsControl />)
    fireEvent.click(await screen.findByRole('button', { name: 'This computer' }))
    const buttons = await screen.findAllByRole('button', { name: 'Add it back' })
    expect(buttons).toHaveLength(2)

    fireEvent.click(buttons[0]!)
    fireEvent.click(buttons[1]!)

    // Both note buttons must stay disabled while their queued resolutions are pending.
    await waitFor(() => {
      const busy = screen.getAllByRole('button', { name: 'Adding…' })
      expect(busy).toHaveLength(2)
      expect(busy[0]).toBeDisabled()
      expect(busy[1]).toBeDisabled()
    })

    firstResolve.resolve(create(SetDeveloperToolsResponseSchema, { status: machine.status }))
    secondResolve.resolve(create(SetDeveloperToolsResponseSchema, { status: machine.status }))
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

    const agentsToggle = deferred<ReturnType<typeof create<typeof SetDeveloperToolsResponseSchema>>>()
    mocks.setCall.mockImplementation((workerId: string | undefined, req: { terminal?: boolean, agents?: boolean }) => {
      if (workerId === undefined && req.agents === true)
        return agentsToggle.promise
      return Promise.resolve(create(SetDeveloperToolsResponseSchema, {
        status: setupHost(workerId === 'w-remote'
          ? 'dest-remote'
          : 'dest-local', {
          workerId: workerId ?? '',
          terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
          agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.ON, notes: [] },
        }),
      }))
    })

    render(() => <DeveloperToolsControl />)
    // Start an Agents toggle on desktop (its server response will also report Terminal already ON).
    fireEvent.click(await screen.findByRole('switch', { name: 'This computer Coding agents' }))
    // While desktop's queue is busy, click Turn on for all in the Terminal column.
    fireEvent.click(screen.getAllByRole('button', { name: 'Turn on for all' })[0]!)

    agentsToggle.resolve(create(SetDeveloperToolsResponseSchema, {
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
    expect(mocks.setCall).not.toHaveBeenCalledWith(undefined, { terminal: false }, expect.anything())
  })

  it('does not mount or inspect when signed out and surfaces SetDeveloperTools warnings', async () => {
    setTrustScope({ userId: '', signal: new AbortController().signal })
    render(() => <DeveloperToolsControl />)
    expect(mocks.inspectMachines).not.toHaveBeenCalled()
    expect(screen.queryByTestId('developer-tools')).not.toBeInTheDocument()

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
    mocks.setCall.mockResolvedValue(create(SetDeveloperToolsResponseSchema, {
      status: setupHost('dest-local', {
        terminal: { capability: SetupCapability.TERMINAL, state: SetupCapabilityState.ON, notes: [] },
        agents: { capability: SetupCapability.AGENTS, state: SetupCapabilityState.OFF, notes: [] },
      }),
      warnings: ['could not generate zsh completion'],
    }))

    render(() => <DeveloperToolsControl />)
    fireEvent.click(await screen.findByRole('switch', { name: 'This computer Terminal' }))
    await screen.findByText(/could not generate zsh completion/)
  })
})
