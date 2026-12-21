import type { WorkerLifecycleController, WorkerLifecycleView } from '~/components/shell/workerLifecycle'
import { create } from '@bufbuild/protobuf'
import { render, screen } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { AgentActivityState } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GetWorkerSystemInfoResponseSchema, WorkerLaunchKind as Kind, ReviewWorkerLifecycleResponseSchema } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { WorkerLifecycleDialog } from './WorkerLifecycleDialog'

function mount(kind: Kind, verb: 'stop' | 'restart', phase: WorkerLifecycleView['phase'] = 'review') {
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
      verb,
      refresh: false,
      focus: () => null,
      sent: false,
      target: {
        id: 'target',
        info: create(GetWorkerSystemInfoResponseSchema, { launchKind: kind, os: 'linux' }),
        scope,
        pin: { pin: null, removalRevision: 0 },
        channel: controller.signal,
        ...(kind === Kind.DESKTOP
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
    inspectLaunchKind: vi.fn(),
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
