import type { SetupMachine } from '~/api/devtools'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  SetDevtoolsResponseSchema,
  SetupCapability,
  SetupCapabilityState,
  SetupNoteKind,
  SetupNoteSeverity,
} from '~/generated/proto/leapmux/v1/setup_pb'
import { deferred, settle } from '~/test-support/async'
import { setupHost } from '~/test-support/devtools'
import { DevtoolsControl } from './DevtoolsControl'

const mocks = vi.hoisted(() => ({
  inspectMachines: vi.fn(),
  inspectMachine: vi.fn(),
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
  devtoolsTarget: () => targetSignal(),
  clearDevtoolsTarget: () => {
    mocks.clearTarget()
    setTargetSignal(null)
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
            installedSkills: req.agents ? 7 : 0,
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
    const turnOnButtons = screen.getAllByRole('button', { name: /Turn on .* for all/ })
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
          installedSkills: 6,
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
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('This computer: permission denied')
    await waitFor(() => expect(switchA).toBeEnabled())
    expect(switchA).not.toBeChecked()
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
    fireEvent.click(await screen.findByRole('button', { name: 'View diff' }))
    await screen.findByText('+machine-a-diff')

    // Switch to Machine B: Machine A's diff must not leak onto Machine B.
    fireEvent.click(screen.getByRole('button', { name: 'Machine B' }))
    await screen.findByRole('region', { name: 'Details for Machine B' })
    expect(screen.queryByText('+machine-a-diff')).not.toBeInTheDocument()

    // Clicking Close dismisses the inline detail panel.
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(screen.queryByTestId('devtools-detail')).not.toBeInTheDocument()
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
    fireEvent.click(screen.getByRole('button', { name: 'Add it back' }))
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('gpu-box: resolve failed'))

    // The agents switch stays independent of the failed Terminal repair.
    fireEvent.click(screen.getByRole('button', { name: 'Turn on Coding agents for all' }))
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
    fireEvent.click(screen.getAllByRole('button', { name: /Turn on .* for all/ })[0]!)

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

  it.each(['new account', 'removed'])('discards a queued switch for a changed route (%s)', async (change) => {
    const machine = makeMachine({ route: 'desktop', label: 'Studio' })
    const pending = deferred<ReturnType<typeof create<typeof SetDevtoolsResponseSchema>>>()
    mocks.inspectMachines.mockResolvedValueOnce({
      machines: [machine],
    }).mockResolvedValueOnce({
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
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Refresh' })).toBeEnabled())
    expect(mocks.inspectMachines).toHaveBeenCalledTimes(2)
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
    expect(await screen.findByRole('alert')).toHaveTextContent('Couldn’t verify this machine. Refresh to check again.')
    expect(toggle).not.toBeChecked()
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
    fireEvent.click(await screen.findByRole('button', { name: 'Fix all' }))
    expect(mocks.setCall).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Confirm fix (saves backups)' }))
    const changes = await screen.findByRole('button', { name: 'Changes (1)' })
    expect(mocks.setCall).toHaveBeenCalledOnce()
    expect(mocks.setCall.mock.calls[0]?.[1]).toEqual({
      resolveNoteIds: notes.map(n => n.id),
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
    fireEvent.click(screen.getByRole('button', { name: 'Fix' }))
    await waitFor(() => expect(mocks.setCall).toHaveBeenCalledWith(undefined, {
      resolveNoteIds: ['safe'],
    }, expect.anything()))
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Fix' })).toBeNull())
    expect(screen.getByRole('button', { name: 'Studio' })).toHaveFocus()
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
    expect(screen.getByRole('button', { name: /Confirm fix/ })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    await waitFor(() => expect(screen.queryByRole('button', { name: /Confirm fix/ })).toBeNull())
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
    fireEvent.click(await screen.findByRole('button', { name: 'Turn on Terminal for all' }))
    await screen.findByText('/backup/one')
    await screen.findByText('/backup/two')
    expect(screen.getByText('/original/one')).toBeInTheDocument()
    expect(screen.getByText('/original/two')).toBeInTheDocument()
    expect(screen.queryByRole('switch', { name: 'one Terminal' })).toBeNull()
    expect(screen.getAllByRole('button', { name: 'Copy backup path' })).toHaveLength(2)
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
})
