import type { WorkerLifecycleController, WorkerLifecycleView } from '~/components/shell/workerLifecycle'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { AgentActivityState } from '~/generated/proto/leapmux/v1/agent_pb'
import { BuildInfoSchema } from '~/generated/proto/leapmux/v1/build_info_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { SshHostSchema } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { WorkerLifecycleAction as Action, GetWorkerSystemInfoResponseSchema, WorkerLaunchKind as Kind, ReviewWorkerLifecycleResponseSchema, SshWorkerLifecycleTargetSchema } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { WorkerLifecycleDialog } from './WorkerLifecycleDialog'

function mount(kind: Kind, verb: 'stop' | 'restart', phase: WorkerLifecycleView['phase'] = 'review', candidate?: string) {
  const controller = new AbortController()
  const scope = {
    userId: 'owner',
    generation: 1,
    signal: controller.signal,
    storageAccount: null,
  }
  const view: WorkerLifecycleView = {
    selection: {
      controller,
      id: 'target',
      name: 'A'.repeat(100),
      scope,
      action: verb === 'stop'
        ? Action.STOP
        : candidate ? Action.REFRESH_AND_RESTART : Action.RESTART,
      ...(candidate
        ? {
            stage: {
              id: 'stage',
              sent: true,
              handedOff: false,
              build: create(BuildInfoSchema, { version: candidate }),
            },
          }
        : {}),
      focus: () => null,
      sent: false,
      target: {
        id: 'target',
        info: create(GetWorkerSystemInfoResponseSchema, {
          launchKind: kind,
          reviewableLifecycleActions: [Action.STOP, Action.RESTART, Action.REFRESH_AND_RESTART],
          os: 'linux',
          build: { version: '2.0.0' },
        }),
        scope,
        pin: { pin: null, removalRevision: 0 },
        channel: controller.signal,
        ...(kind === Kind.SSH
          ? {
              ssh: {
                gateway: {
                  id: 'gateway',
                  info: create(GetWorkerSystemInfoResponseSchema),
                  pin: { pin: null, removalRevision: 0 },
                  channel: controller.signal,
                },
                entry: {
                  gatewayWorkerId: 'gateway',
                  host: create(SshHostSchema, {
                    id: 'host',
                    config: { target: 'example' },
                  }),
                },
                target: create(SshWorkerLifecycleTargetSchema, {
                  hostId: 'host',
                  config: { target: 'example' },
                }),
              },
            }
          : kind === Kind.DESKTOP
            ? {
                desktop: {
                  workerId: 'target',
                  enabled: true,
                  resetEpoch: 1,
                  instanceId: 'local',
                  state: 'connected' as const,
                  errorMessage: '',
                },
              }
            : {}),
      },
      review: {
        expires: 60000,
        receipt: create(ReviewWorkerLifecycleResponseSchema, { bridgeCount: 2 }),
        tabs: [
          {
            activity: AgentActivityState.WORKING,
            type: TabType.AGENT,
            live: true,
            workspaceId: 'ws',
            workspace: 'Atlas',
            key: '1:a',
            label: 'Release notes',
            tasks: 2,
            processes: 0,
            placement: '',
          },
        ],
      },
    },
    message: '',
    phase,
  }
  const actions: WorkerLifecycleController = {
    result: () => view,
    checkAgain: vi.fn(),
    reset: vi.fn(),
    open: vi.fn(),
    availability: vi.fn(),
    row: vi.fn(),
    confirm: vi.fn(),
    dismiss: vi.fn(),
    checkStatus: vi.fn(),
    separate: vi.fn(),
    inspectLaunch: vi.fn(),
  }
  render(() => <WorkerLifecycleDialog controller={actions} />)
  return actions
}

describe('WorkerLifecycleDialog', () => {
  it('discloses active work and restores focus to Cancel without tab exclusions', async () => {
    const actions = mount(Kind.FOREGROUND, 'restart')
    expect(screen.getByText('Stop Work and Restart')).toBeInTheDocument()
    expect(screen.getByText('1 tab across 1 workspace')).toBeInTheDocument()
    screen.getByText('View Affected Tabs').click()
    expect(screen.getByText('Release notes')).toBeInTheDocument()
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(screen.getByText(/Rerun the original command/)).toBeInTheDocument()
    const cancel = screen.getByText('Cancel')
    await vi.waitFor(() => expect(cancel).toHaveFocus())
    cancel.click()
    expect(actions.dismiss).toHaveBeenCalledOnce()
    expect(actions.confirm).not.toHaveBeenCalled()
  })

  it.each([
    ['3.0.0', 'Stop Work, Update and Restart'],
    ['1.0.0', 'Stop Work, Downgrade and Restart'],
    ['dev', 'Stop Work, Refresh and Restart'],
  ])('keeps stop-work language for staged build %s', (candidate, label) => {
    mount(Kind.SSH, 'restart', 'review', candidate)
    expect(screen.getByRole('button', { name: label })).toBeInTheDocument()
  })

  it.each([
    ['waiting', 'Restart Worker'],
    ['unconfirmed', 'Restart Unconfirmed'],
    ['auth', 'SSH Authentication Required'],
    ['key', 'SSH Host Key Verification Required'],
  ] as const)('uses a result heading during %s', (phase, title) => {
    mount(Kind.SSH, 'restart', phase)
    expect(screen.getByRole('heading', { name: title })).toBeInTheDocument()
    expect(screen.queryByTestId('worker-lifecycle-confirm')).toBeNull()
  })

  it('keeps the long Worker name inside the scrollable, wrapping body and handles Escape', async () => {
    const actions = mount(Kind.FOREGROUND, 'restart')
    const modal = screen.getByRole('dialog')
    const name = screen.getByText('A'.repeat(100))
    expect(modal).toContainElement(name)
    const cancel = new Event('cancel', { cancelable: true })
    await vi.waitFor(() => expect(screen.getByRole('button', { name: 'Cancel' })).toHaveFocus())
    fireEvent(modal, cancel)
    await vi.waitFor(() => expect(actions.dismiss).toHaveBeenCalledOnce())
    expect(actions.confirm).not.toHaveBeenCalled()
  })

  it.each([
    [Kind.BOOT, /sudo/],
    [Kind.LOGIN, /eligible login/],
    [Kind.DESKTOP, /Preferences → Desktop/],
  ] as const)('shows recovery for launch kind %s before Stop', (kind, match) => {
    mount(kind, 'stop')
    expect(screen.getByText(match)).toBeInTheDocument()
    expect(screen.getByText(/2 SSH bridges/)).toBeInTheDocument()
    if (kind === Kind.DESKTOP)
      expect(screen.getByText(/locks saved SSH credentials/)).toBeInTheDocument()
  })

  it.each(['stale', 'waiting', 'unconfirmed'] as const)('removes confirmation in the %s state', (phase) => {
    const actions = mount(Kind.BOOT, 'restart', phase)
    expect(screen.queryByTestId('worker-lifecycle-confirm')).toBeNull()
    screen.getByTestId('worker-lifecycle-cancel').click()
    expect(actions.confirm).not.toHaveBeenCalled()
  })
})
