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
    expect(desktopTerminalSwitch).toHaveAttribute('aria-checked', 'false')

    // Offline and Unavailable rows show muted labels, not switches.
    expect(screen.getAllByText('Offline').length).toBeGreaterThanOrEqual(2)
    expect(screen.getAllByText('Unavailable').length).toBeGreaterThanOrEqual(2)

    // "Turn on for all" appears for both columns because >=2 toggleable machines exist and at least one is OFF.
    const turnOnButtons = screen.getAllByRole('button', { name: 'Turn on for all' })
    expect(turnOnButtons).toHaveLength(2)

    // Click Turn on for all in the Terminal column -> updates desktop + remote, never tempSsh or offline.
    fireEvent.click(turnOnButtons[0]!)
    await waitFor(() => {
      expect(screen.getByRole('switch', { name: 'This computer · dev@mbp Terminal' })).toHaveAttribute('aria-checked', 'true')
      expect(screen.getByRole('switch', { name: 'gpu-box Terminal' })).toHaveAttribute('aria-checked', 'true')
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
    await waitFor(() => expect(sw).toHaveAttribute('aria-checked', 'true'))

    // Now the earlier inspectMachines finishes with stale OFF state; must NOT revert switch.
    finalInspect.resolve({
      machines: [initial],
    })
    await Promise.resolve()
    await Promise.resolve()
    expect(screen.getByRole('switch', { name: 'This computer · dev@mbp Terminal' })).toHaveAttribute('aria-checked', 'true')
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
    expect(switchA).toHaveAttribute('aria-checked', 'false')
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
})
