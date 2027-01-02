import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AutomationRun } from '~/generated/proto/leapmux/v1/automation_pb'
import type { CheckoutPinsStore } from '~/stores/checkoutPins.store'
import type { AgentTab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import {
  AutomationConditionStateSchema,
  AutomationPauseReason,
  AutomationRunSchema,
  AutomationRunStatus,
} from '~/generated/proto/leapmux/v1/automation_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { automationsStore } from '~/stores/automations.store'
import { CheckoutPinsContext } from '~/stores/checkoutPins.store'
import { deferred } from '~/test-support/async'
import { at, automation, checkState, forgetAutomations, known, sendAutomations } from '~/test-support/automations'
import {
  automationDialogTarget,
  automationRunsSettingTarget,
  closeAutomationDialog,
  closeAutomationRunsSetting,
  provideAutomationShell,
  provideAutomationWorkspaceActions,
} from './automationShell'

const rpc = vi.hoisted(() => ({
  listAutomationRuns: vi.fn(),
  getAutomationSettings: vi.fn(),
  retryAutomationEvent: vi.fn(),
  runAutomation: vi.fn(),
  pauseAutomation: vi.fn(),
  resumeAutomation: vi.fn(),
  getAutomation: vi.fn(),
}))
vi.mock('~/api/workerRpc', () => ({ workerAutomation: rpc }))
const { AutomationRunsDialog } = await import('./AutomationRunsDialog')

const REF = { automationId: 'a-1', name: 'Watch payments-api', workerId: 'w-1', workspaceId: 'ws-1' }

type RunInit = Exclude<MessageInitShape<typeof AutomationRunSchema>, { $typeName: string }>

function runOf(id: string, overrides: RunInit = {}): AutomationRun {
  return create(AutomationRunSchema, {
    runId: id,
    automationId: 'a-1',
    eventId: 'ev-1',
    status: AutomationRunStatus.FINISHED,
    agentId: `ag-${id}`,
    title: `Run ${id}`,
    startedAt: timestampFromDate(new Date('2026-12-28T09:50:00Z')),
    endedAt: timestampFromDate(new Date('2026-12-28T09:55:00Z')),
    ...overrides,
  })
}

function makeAgentTab(overrides: Partial<AgentTab> = {}): AgentTab {
  return {
    id: 'ag-r-1',
    type: TabType.AGENT,
    title: 'Run agent',
    workspaceId: 'ws-1',
    workerId: 'w-1',
    pinned: false,
    agentStatus: AgentStatus.ACTIVE,
    ...overrides,
  } as AgentTab
}

beforeEach(() => {
  rpc.listAutomationRuns.mockResolvedValue({ runs: [], hasMore: false })
  rpc.getAutomationSettings.mockResolvedValue({ settings: { keepRuns: 10 } })
  rpc.retryAutomationEvent.mockResolvedValue({})
  rpc.resumeAutomation.mockResolvedValue({})
  rpc.pauseAutomation.mockResolvedValue({})
  rpc.runAutomation.mockResolvedValue({})
  rpc.getAutomation.mockResolvedValue({ automation: automation() })
})

afterEach(() => {
  cleanup()
  closeAutomationDialog()
  closeAutomationRunsSetting()
  forgetAutomations()
  vi.clearAllMocks()
})

describe('AutomationRunsDialog', () => {
  it('shows empty state and retention footer, and opens the retention setting dialog on Change…', async () => {
    sendAutomations(known())
    render(() => <AutomationRunsDialog automation={REF} onClose={vi.fn()} />)

    await vi.waitFor(() => expect(screen.getByTestId('automation-runs-empty')).toBeInTheDocument())
    expect(screen.getByTestId('automation-runs-footer')).toHaveTextContent('Keeps the last 10 finished runs')

    fireEvent.click(screen.getByRole('button', { name: 'Change…' }))
    expect(automationRunsSettingTarget()).toBe('w-1')
  })

  it('paginates via Show More and reloads when AutomationRunsChanged bumps runsVersion', async () => {
    sendAutomations(known())
    rpc.listAutomationRuns
      .mockResolvedValueOnce({ runs: [runOf('r-2')], hasMore: true })
      .mockResolvedValueOnce({ runs: [runOf('r-1')], hasMore: false }) // Show More
      .mockResolvedValueOnce({ runs: [runOf('r-3'), runOf('r-2')], hasMore: false }) // reload

    render(() => <AutomationRunsDialog automation={REF} onClose={vi.fn()} />)
    await vi.waitFor(() => expect(screen.getByTestId('automation-run-row-r-2')).toBeInTheDocument())

    fireEvent.click(screen.getByRole('button', { name: 'Show More' }))
    await vi.waitFor(() => expect(screen.getByTestId('automation-run-row-r-1')).toBeInTheDocument())
    expect(rpc.listAutomationRuns).toHaveBeenCalledWith('w-1', { automationId: 'a-1', beforeRunId: 'r-2', pageSize: 50 })

    automationsStore.runsChanged('w-1', 'a-1')
    await vi.waitFor(() => expect(screen.getByTestId('automation-run-row-r-3')).toBeInTheDocument())
  })

  it('refreshes the loaded range across the Worker page limit and keeps expanded rows', async () => {
    sendAutomations(known())
    const runs = Array.from({ length: 251 }, (_, i) => runOf(String(i), { text: 'a\nb\nc\nd' }))
    rpc.listAutomationRuns.mockImplementation(async (_, { beforeRunId, pageSize }) => {
      const start = beforeRunId ? Number(beforeRunId) + 1 : 0
      return { runs: runs.slice(start, start + pageSize), hasMore: start + pageSize < runs.length }
    })
    render(() => <AutomationRunsDialog automation={REF} onClose={vi.fn()} />)
    for (let page = 1; page <= 4; page++) {
      await screen.findByTestId(`automation-run-row-${page * 50 - 1}`)
      fireEvent.click(screen.getByText('Show More'))
    }
    const last = await screen.findByTestId('automation-run-row-249')
    fireEvent.click(within(last).getByText('Show All'))
    runs[249] = runOf('249', { text: 'one\ntwo\nthree\nfour' })
    automationsStore.runsChanged('w-1', 'a-1')
    await vi.waitFor(() => expect(last).toHaveTextContent('four'))
    expect(last).toHaveTextContent('Show Less')
    expect(rpc.listAutomationRuns).toHaveBeenLastCalledWith('w-1', { automationId: 'a-1', beforeRunId: '199', pageSize: 50 })
  })

  it('ignores an older page that arrives after a new list and lets the user retry a failed page', async () => {
    sendAutomations(known())
    const old = deferred<{ runs: AutomationRun[], hasMore: boolean }>()
    rpc.listAutomationRuns.mockImplementation((_, { beforeRunId }) => {
      if (beforeRunId === 'old')
        return old.promise
      if (beforeRunId === 'new')
        return Promise.reject(new Error('Worker disconnected'))
      return Promise.resolve({ runs: [runOf('old')], hasMore: true })
    })
    render(() => <AutomationRunsDialog automation={REF} onClose={vi.fn()} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Show More' }))
    rpc.listAutomationRuns.mockResolvedValueOnce({ runs: [runOf('new')], hasMore: true })
    automationsStore.runsChanged('w-1', 'a-1')
    await screen.findByTestId('automation-run-row-new')
    old.resolve({ runs: [runOf('stale')], hasMore: false })
    await old.promise
    expect(screen.queryByTestId('automation-run-row-stale')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Show More' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Worker disconnected')
    expect(screen.getByTestId('automation-run-row-new')).toBeVisible()
    rpc.listAutomationRuns.mockResolvedValueOnce({ runs: [runOf('previous')], hasMore: false })
    fireEvent.click(screen.getByRole('button', { name: 'Show More' }))
    await screen.findByTestId('automation-run-row-previous')
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('shows offline banner without fetching runs when the Worker is offline', async () => {
    sendAutomations(known())
    automationsStore.markOffline('w-1')
    render(() => <AutomationRunsDialog automation={REF} onClose={vi.fn()} />)

    expect(screen.getByTestId('automation-runs-offline')).toHaveTextContent('is offline, so this Automation does not run')
    expect(rpc.listAutomationRuns).not.toHaveBeenCalled()
  })

  it('renders condition failure, three-failures pause banner, and family list with Show', async () => {
    const parent = known({
      pauseReason: AutomationPauseReason.RUNS_FAILED,
      condition: create(AutomationConditionStateSchema, {
        commandStart: 'test -f .ready',
        commandBytes: 14,
        failure: 'exit status 1',
        stoppedEvents: 2,
      }),
    })
    const child = known({
      automationId: 'a-child',
      name: 'Child Watcher',
      workspaceId: 'ws-child',
      ancestors: [{ automationId: 'a-1', name: 'Watch payments-api' }],
    })
    sendAutomations(parent, child)
    rpc.listAutomationRuns.mockResolvedValue({ runs: [runOf('r-1', { userWrote: true })], hasMore: false })
    rpc.getAutomationSettings.mockResolvedValue({ settings: { keepRuns: 5 } })

    render(() => {
      provideAutomationShell({ deleteAutomation: vi.fn(), openRun: vi.fn(), openWorkspace: vi.fn() })
      return <AutomationRunsDialog automation={REF} onClose={vi.fn()} />
    })

    await vi.waitFor(() => expect(screen.getByTestId('automation-runs-list')).toBeInTheDocument())
    expect(screen.getByTestId('automation-runs-condition-banner')).toHaveTextContent('The condition fails, so no run starts')
    expect(screen.getByTestId('automation-runs-condition-banner')).toHaveTextContent('It stopped 2 runs.')
    expect(screen.getByTestId('automation-runs-three-failures')).toHaveTextContent('Paused, because 3 runs in a row failed.')
    expect(screen.getByTestId('automation-runs-family')).toHaveTextContent('Child Watcher')
    expect(screen.getByTestId('automation-runs-footer')).toHaveTextContent('1 more stays here')

    fireEvent.click(screen.getByRole('button', { name: 'Show' }))
    expect(automationDialogTarget()).toEqual({
      kind: 'runs',
      automation: { automationId: 'a-child', name: 'Child Watcher', workerId: 'w-1', workspaceId: 'ws-child' },
    })
  })

  it('shows an error banner with Retry when loading runs fails', async () => {
    sendAutomations(known())
    rpc.listAutomationRuns.mockRejectedValueOnce(new Error('network down')).mockResolvedValue({ runs: [], hasMore: false })
    render(() => <AutomationRunsDialog automation={REF} onClose={vi.fn()} />)

    await vi.waitFor(() => expect(screen.getByTestId('automation-runs-error')).toBeInTheDocument())
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await vi.waitFor(() => expect(screen.getByTestId('automation-runs-empty')).toBeInTheDocument())
  })

  it('renders Rename between Export… and Pin Workspace in the header menu, invokes rename online, and disables it offline', async () => {
    const onClose = vi.fn()
    const renameWorkspace = vi.fn()
    const setWorkspacePinned = vi.fn()
    sendAutomations(known())

    render(() => {
      provideAutomationShell({ deleteAutomation: vi.fn(), openRun: vi.fn(), openWorkspace: vi.fn() })
      provideAutomationWorkspaceActions({
        setWorkspacePinned,
        archiveWorkspace: vi.fn(),
        renameWorkspace,
      })
      return <AutomationRunsDialog automation={REF} onClose={onClose} />
    })

    await vi.waitFor(() => expect(screen.getByTestId('automation-runs-empty')).toBeInTheDocument())
    fireEvent.click(screen.getByTestId('automation-runs-header-menu'))
    const items = screen.getAllByRole('menuitem').map(el => el.textContent?.trim())
    expect(items.indexOf('Export…')).toBeGreaterThan(-1)
    expect(items.indexOf('Rename')).toBe(items.indexOf('Export…') + 1)
    expect(items.indexOf('Pin Workspace')).toBe(items.indexOf('Rename') + 1)

    const renameBtn = screen.getByRole('menuitem', { name: 'Rename' })
    expect(renameBtn).toBeEnabled()
    fireEvent.click(renameBtn)
    expect(onClose).toHaveBeenCalledOnce()
    expect(renameWorkspace).toHaveBeenCalledExactlyOnceWith('ws-1')

    cleanup()
    sendAutomations(known())
    automationsStore.markOffline('w-1')
    const offlineRename = vi.fn()
    render(() => {
      provideAutomationShell({ deleteAutomation: vi.fn(), openRun: vi.fn(), openWorkspace: vi.fn(), renameWorkspace: offlineRename })
      return <AutomationRunsDialog automation={REF} onClose={vi.fn()} />
    })

    fireEvent.click(screen.getByTestId('automation-runs-header-menu'))
    const disabledRename = screen.getByRole('menuitem', { name: 'Rename' })
    expect(disabledRename).toBeDisabled()
    expect(document.getElementById(disabledRename.getAttribute('aria-describedby')!)).toHaveTextContent('is offline.')
  })

  it('counts pinned tabs, pinned folders, opened child tabs, and userWrote runs accurately in the footer', async () => {
    sendAutomations(known())
    const runs = [
      runOf('r-pinned-child'), // kept by pinned opened child tab
      runOf('r-moved-child'), // kept by opened child tab in another workspace
      runOf('r-pinned-folder'), // kept by pinned folder via CheckoutPinsContext
      runOf('r-both', { userWrote: true }), // matches both userWrote and pinned tab: counted once
      runOf('r-plain'), // not kept
    ]
    const tabs: AgentTab[] = [
      makeAgentTab({ id: 'ag-r-pinned-child', pinned: false }),
      makeAgentTab({ id: 'ag-child-pin', pinned: true }),
      makeAgentTab({ id: 'ag-r-moved-child', workspaceId: 'ws-1' }),
      makeAgentTab({ id: 'ag-child-moved', workspaceId: 'ws-other' }),
      makeAgentTab({ id: 'ag-r-pinned-folder', workingDir: '/tmp/wt-pinned', gitToplevel: '/tmp/wt-pinned' }),
      makeAgentTab({ id: 'ag-r-both', pinned: true }),
      makeAgentTab({ id: 'ag-r-plain', workingDir: '/tmp/wt-plain' }),
    ]
    const parentOf: Record<string, string> = {
      'ag-child-pin': 'ag-r-pinned-child',
      'ag-child-moved': 'ag-r-moved-child',
    }
    const resolveWorkerPins = vi.fn()
    const fakePins = {
      pinnedPathsForWorker: (wId: string) => (wId === 'w-1' ? ['/tmp/wt-pinned/subdir'] : []),
      resolveWorkerPins,
    } as unknown as CheckoutPinsStore

    rpc.listAutomationRuns.mockResolvedValue({ runs, hasMore: false })
    rpc.getAutomationSettings.mockResolvedValue({ settings: { keepRuns: 10 } })

    render(() => {
      provideAutomationShell({
        deleteAutomation: vi.fn(),
        openRun: vi.fn(),
        openWorkspace: vi.fn(),
        listTabs: () => tabs,
        spawnedByAgentId: id => parentOf[id],
      })
      return (
        <CheckoutPinsContext.Provider value={fakePins}>
          <AutomationRunsDialog automation={REF} onClose={vi.fn()} />
        </CheckoutPinsContext.Provider>
      )
    })

    await vi.waitFor(() => expect(screen.getByTestId('automation-runs-list')).toBeInTheDocument())
    expect(resolveWorkerPins).toHaveBeenCalledWith('w-1')
    expect(screen.getByTestId('automation-runs-footer')).toHaveTextContent(
      '4 more stay here, because you pinned a tab or wrote to the agent.',
    )
    expect(screen.getByTestId('automation-run-row-r-pinned-folder')).toHaveTextContent('Stays: its folder is pinned.')
    expect(screen.getByTestId('automation-run-row-r-pinned-child')).toHaveTextContent('Stays: its tab is pinned.')
    expect(screen.getByTestId('automation-run-row-r-moved-child')).toHaveTextContent('Stays: its tab is in another workspace.')
  })

  it('shows the next check time for a check event (including within 30 minutes after a run) and a paused-event banner with Resume', async () => {
    vi.useFakeTimers()
    try {
      vi.setSystemTime(new Date('2026-12-28T10:12:00Z'))
      const diskCheck = checkState({
        eventId: 'ev-disk',
        title: 'The disk is full',
        // A past nextDueAt (e.g. during the 30 minutes after a run) advances to the next whole 5-minute interval (10:15).
        nextDueAt: at('2026-12-28T10:05:00Z'),
        pausedSince: at('2026-12-28T09:40:00Z'),
      }, 'df -Pk /', 300)
      sendAutomations(known({ events: [diskCheck] }))

      render(() => <AutomationRunsDialog automation={REF} onClose={vi.fn()} />)
      await vi.waitFor(() => expect(screen.getByTestId('automation-runs-empty')).toBeInTheDocument())

      expect(screen.getByText('Next check').nextElementSibling).toHaveTextContent(/\d{2}:\d{2}/)
      const pausedBanner = screen.getByTestId('automation-runs-paused-check-ev-disk')
      expect(pausedBanner).toHaveTextContent('3 runs did not solve “The disk is full”.')
      expect(pausedBanner).toHaveTextContent('LeapMux starts no new run for it until you resume it, or until the check finds no problem.')

      fireEvent.click(pausedBanner.querySelector('button')!)
      expect(rpc.retryAutomationEvent).toHaveBeenCalledWith(
        'w-1',
        { automationId: 'a-1', eventId: 'ev-disk' },
        expect.any(Object),
      )
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('renders tidying run numbers and a TOO_FEW_CHANGES Skipped row with its reason', async () => {
    sendAutomations(known({ name: 'Tidy up the memory', tidiesMemory: true }))
    rpc.listAutomationRuns.mockResolvedValue({
      runs: [
        runOf('r-tidy-ok', {
          title: 'Mondays at 09:00',
          lastReply: 'Merged or deleted: 3 entries.',
          notice: '23 changed entries in 6 levels',
        }),
        runOf('r-tidy-skip', {
          status: AutomationRunStatus.TOO_FEW_CHANGES,
          agentId: '',
          title: 'Mondays at 09:00',
          notice: 'Skipped. Only 4 entries changed since the last tidying. A run starts with 10.',
        }),
      ],
      hasMore: false,
    })

    render(() => <AutomationRunsDialog automation={{ ...REF, name: 'Tidy up the memory' }} onClose={vi.fn()} />)
    await vi.waitFor(() => expect(screen.getByTestId('automation-runs-list')).toBeInTheDocument())

    const tidyRow = screen.getByTestId('automation-run-row-r-tidy-ok')
    expect(tidyRow).toHaveTextContent('23 changed entries in 6 levels')
    // The row can appear before the Markdown worker finishes rendering the reply.
    await vi.waitFor(() => expect(tidyRow).toHaveTextContent('Merged or deleted: 3 entries.'))

    const skippedRow = screen.getByTestId('automation-run-row-r-tidy-skip')
    expect(skippedRow).toHaveTextContent('Skipped')
    expect(skippedRow).toHaveTextContent('Skipped. Only 4 entries changed since the last tidying. A run starts with 10.')
    expect(skippedRow.querySelector('button')).toBeNull()
  })
})
