import type { AttentionItem, AttentionQueueActions, AutomationAttentionItem } from './attentionQueue'
import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { KnownAutomation } from '~/stores/automations.store'
import type { AgentTab, Tab } from '~/stores/tab.types'
import type { AutomationInit } from '~/test-support/automations'
import { Code } from '@connectrpc/connect'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { AutomationChangeKind, AutomationNews, AutomationPauseReason, AutomationRunAlertKind } from '~/generated/proto/leapmux/v1/automation_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ChannelError } from '~/lib/channelError'
import { SETTLE_MS } from '~/lib/settling'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { deferred } from '~/test-support/async'
import { stubAttentionBoxes } from '~/test-support/attentionBox'
import { agent, at, blockingRun, checkState, failedRun, forgetAutomations, known, runAlert, sendAutomations, timeState, waitingRun } from '~/test-support/automations'
import { reasonOf } from '~/test-support/tooltipReason'
import { fakeTitleOf, titledWorkspace } from '~/test-support/workspaceTitles'
import { warningWord } from './needsAttentionSection.css'

const rpc = vi.hoisted(() => ({ changeAutomationState: vi.fn(), restoreAutomation: vi.fn(), retryAutomationEvent: vi.fn(), setAutomationNotice: vi.fn(), stopAutomationRun: vi.fn() }))
const toast = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn(), showWarnToastWithLoggedCause: vi.fn(), showWarningNotificationToast: vi.fn() }))
vi.mock('~/api/workerRpc', async importOriginal => ({ ...await importOriginal<typeof import('~/api/workerRpc')>(), workerAutomation: rpc }))
vi.mock('~/components/common/Toast', () => toast)
const { buildAttentionQueue } = await import('./attentionQueue')
const { NeedsAttentionSection } = await import('./NeedsAttentionSection')
const { openAutomationEntry } = await import('./AutomationAttentionActions')
const { automationDialogTarget, automationFormTarget, closeAutomationDialog, closeAutomationForm, provideAutomationShell } = await import('~/components/automation/automationShell')

const { CREATED, CHANGED, DELETED } = AutomationNews
const NOW = Date.parse('2026-12-24T12:00:00Z')
const since = at('2026-12-24T11:00:00Z')
const by = agent('PKCE verifier')
const tab = (id = 'agent-run-1') => ({ type: TabType.AGENT, id, title: 'run', workspaceId: 'ws-1', tileId: 'tile-1', position: '0', workerId: 'w-1' }) as AgentTab

function queueOf(automations: readonly KnownAutomation[], tabs: readonly Tab[] = [tab()]) {
  return buildAttentionQueue({
    workspaces: [titledWorkspace('ws-1', 'x')],
    titleOf: fakeTitleOf,
    isWorkspaceArchived: () => false,
    getTabsForWorkspace: () => tabs,
    getControlRequests: () => [],
    repoGitStore: createRepoGitStore(),
    now: NOW,
    automations,
  })
}

const shell = { deleteAutomation: vi.fn(async () => true), openRun: vi.fn(), openWorkspace: vi.fn() }

function open(automations: readonly KnownAutomation[], { tabs, machines = 1, isWaiting = true }: { tabs?: readonly Tab[], machines?: number, isWaiting?: boolean } = {}) {
  const [shown, setShown] = createSignal(automations)
  sendAutomations(...automations)
  const actions = { permissionPresets: () => undefined, answer: vi.fn(), answerQuestion: vi.fn(), review: vi.fn(async () => {}), snooze: vi.fn(async () => {}) } as unknown as AttentionQueueActions
  const registry = { workers: () => Array.from({ length: machines }, (_, i) => ({ id: `w-${i + 1}`, online: true })) } as unknown as WorkerRegistry
  const onSelect = vi.fn()
  render(() => {
    provideAutomationShell(shell)
    return (
      <WorkerRegistryProvider registry={registry}>
        <NeedsAttentionSection items={queueOf(shown(), tabs)} actions={actions} onSelect={onSelect} onDismiss={() => {}} />
      </WorkerRegistryProvider>
    )
  })
  if (isWaiting)
    vi.advanceTimersByTime(SETTLE_MS)
  return { actions, onSelect, setShown }
}
const row = (i = 0) => screen.getAllByTestId('needs-attention-row')[i]!
const button = (name: string, i = 0) => within(row(i)).getByRole('button', { name })
/** The buttons of an entry from the left, without the two halves of the snooze. */
const buttons = (i = 0) => [...row(i).querySelectorAll<HTMLElement>('[data-testid="needs-attention-actions"] > :last-child button')].map(each => each.getAttribute('aria-label') ?? each.textContent)
const box = (i = 0) => within(row(i)).queryByTestId('needs-attention-subject')
async function press(name: string, i = 0) {
  fireEvent.click(button(name, i))
  await vi.advanceTimersByTimeAsync(0)
}

beforeEach(() => {
  vi.useFakeTimers()
  for (const call of Object.values(rpc))
    call.mockResolvedValue({ faults: [], keptFolders: [] })
  stubAttentionBoxes(text => text.split('\n').length)
})
afterEach(() => {
  closeAutomationDialog()
  closeAutomationForm()
  forgetAutomations()
  vi.clearAllMocks()
  vi.restoreAllMocks()
  vi.useRealTimers()
})

describe('the runs', () => {
  it('opens the tab of a run that waits, and it has nothing to dismiss', async () => {
    open([known({ runAlerts: [waitingRun({ agentIds: ['a', 'b'] })] })])
    expect(buttons()).toEqual(['Open'])
    expect(within(row()).queryByRole('button', { name: 'Dismiss' })).toBeNull()
    await press('Open')
    expect(shell.openRun).toHaveBeenCalledExactlyOnceWith(['a', 'b'], 'ws-1')
    expect(rpc.setAutomationNotice).not.toHaveBeenCalled()
  })

  it('ends only the shown run with Open, and all of them with Dismiss', async () => {
    open([known({ runAlerts: [failedRun({ runId: 'run-3' }), failedRun({ runId: 'run-2' }), failedRun()] })])
    expect(box()).toHaveTextContent('The sign-in of Claude Code expired.')
    expect(row()).toHaveTextContent('2 more runs')
    expect(buttons()).toEqual(['Show Runs', 'Open'])
    await press('Open')
    expect(shell.openRun).toHaveBeenCalledExactlyOnceWith(['agent-run-1'], 'ws-1')
    expect(rpc.setAutomationNotice).toHaveBeenLastCalledWith('w-1', expect.objectContaining({ change: { case: 'dismiss', value: 'run/run-3' } }))
    await press('Dismiss')
    expect(rpc.setAutomationNotice).toHaveBeenLastCalledWith('w-1', expect.objectContaining({ change: { case: 'dismiss', value: 'runs/run-3' } }))
  })

  it('opens the terminal when its command fails', async () => {
    open([known({ runAlerts: [failedRun({ agentIds: [], terminalId: 'term-1' })] })], {
      tabs: [{ ...tab('term-1'), type: TabType.TERMINAL }],
    })
    await press('Open')
    expect(shell.openRun).toHaveBeenCalledExactlyOnceWith(['term-1'], 'ws-1')
  })

  it('cannot open a run without a tab, and can dismiss it', async () => {
    open([known({ runAlerts: [failedRun()] })], { tabs: [] })
    expect(button('Open')).toBeDisabled()
    expect(reasonOf(button('Open'))).toBe('This run has no tab.')
    await press('Dismiss')
    expect(rpc.setAutomationNotice).toHaveBeenCalledOnce()
  })

  it('says the time limit only in the title', () => {
    open([known({ runAlerts: [runAlert(AutomationRunAlertKind.TIME_LIMIT, { title: '02:30', text: 'Stopped after 2 hours.' })] })])
    expect(within(row()).getByTestId('needs-attention-subtitle')).toHaveTextContent('Stopped after 2 hours·02:30')
    expect(box()).toBeNull()
  })

  it('stops or opens a run that blocks', async () => {
    open([known({ runAlerts: [blockingRun('2026-12-24T10:00:00Z')] })])
    expect(row()).toHaveTextContent('You continued this run, so it holds back other runs.')
    expect(buttons()).toEqual(['Stop', 'Open'])
    await press('Stop')
    expect(rpc.stopAutomationRun).toHaveBeenCalledExactlyOnceWith('w-1', { runId: 'run-1' })
    await press('Open')
    expect(shell.openRun).toHaveBeenCalledOnce()
  })
})

describe('an event that needs the user', () => {
  it('tries a failed condition again, opens the form, and dismisses it with the revision', async () => {
    open([known({ condition: { commandStart: 'x', commandBytes: 1, failingSince: since, failure: 'To get started, run:\ngh auth login', eventTitle: 'Weekdays at 09:00' } })])
    expect(box()!.textContent).toBe('To get started, run:\ngh auth login')
    expect(buttons()).toEqual(['Edit…', 'Try Again'])
    await press('Try Again')
    expect(rpc.retryAutomationEvent).toHaveBeenCalledExactlyOnceWith('w-1', { automationId: 'a-1', eventId: '' }, expect.anything())
    await press('Dismiss')
    expect(rpc.setAutomationNotice).toHaveBeenCalledExactlyOnceWith('w-1', { automationId: 'a-1', change: { case: 'dismiss', value: 'condition' }, expectedRevision: 3n })
    await press('Edit…')
    expect(automationFormTarget()).toEqual({ kind: 'edit', automationId: 'a-1', name: 'Watch payments-api', workerId: 'w-1', workspaceId: 'ws-1' })
  })

  it('tries only the check that fails again, shows a circle meanwhile, and has no Dismiss', async () => {
    const answer = deferred<object>()
    rpc.retryAutomationEvent.mockReturnValue(answer.promise)
    open([known({ events: [timeState(), checkState({ eventId: 'e-2', failingSince: since, failure: 'curl: (6)' })] })])
    expect(within(row()).queryByRole('button', { name: 'Dismiss' })).toBeNull()
    await press('Try Again')
    expect(rpc.retryAutomationEvent).toHaveBeenCalledExactlyOnceWith('w-1', { automationId: 'a-1', eventId: 'e-2' }, expect.anything())
    expect(button('Try Again')).toHaveAttribute('aria-busy', 'true')
    expect(button('Edit…')).toBeDisabled()
    answer.resolve({})
    await vi.advanceTimersByTimeAsync(0)
    expect(button('Edit…')).toBeEnabled()
  })

  it('resumes an event that paused, and not the whole Automation', async () => {
    open([known({ events: [checkState({ pausedSince: since })] })])
    expect(buttons()).toEqual(['Resume'])
    await press('Resume')
    expect(rpc.retryAutomationEvent).toHaveBeenCalledExactlyOnceWith('w-1', { automationId: 'a-1', eventId: 'e-check' }, expect.anything())
    expect(rpc.changeAutomationState).not.toHaveBeenCalled()
  })
})

describe('a paused Automation', () => {
  it.each<[AutomationPauseReason, string[]]>([
    [AutomationPauseReason.RUNS_FAILED, ['Resume']],
    [AutomationPauseReason.WORKSPACE_DELETED, ['Delete', 'Resume']],
    [AutomationPauseReason.ROLE_DELETED, ['Edit…']],
  ])('for the reason %s has %j', (pauseReason, expected) => {
    open([known({ pauseReason })])
    expect(buttons()).toEqual(expected)
  })

  it('resumes', async () => {
    open([known({ pauseReason: AutomationPauseReason.RUNS_FAILED })])
    await press('Resume')
    expect(rpc.changeAutomationState).toHaveBeenCalledExactlyOnceWith('w-1', expect.objectContaining({ automationId: 'a-1', kind: AutomationChangeKind.RESUME }), expect.anything())
  })
})

describe('an Automation of an agent', () => {
  const news = (init: AutomationInit = {}) => known({ news: CREATED, createdBy: by, newsBy: by, permissionPreset: PermissionPresetKind.BYPASS, ...init })
  const permissions = (i = 0) => within(row(i)).getByTestId('needs-attention-permissions')

  it('shows its commands with "Only if" before the condition, what starts it, and its permissions', () => {
    open([news({ events: [checkState({}, 'df -Pk /'), timeState()], condition: { commandStart: 'test -f x', commandBytes: 9 } })])
    expect(box()!.textContent).toBe('df -Pk /\nOnly if test -f x')
    expect(row()).toHaveTextContent('Every 5 minutes, Weekdays at 09:00 · Bypass')
    expect(permissions().querySelector(`.${warningWord}`)).toHaveTextContent('Bypass')
    expect(buttons()).toEqual(['Delete', 'Pause'])
  })

  it.each<[string, AutomationInit]>([
    ['without a command', {}],
    ['with a command of 5 lines', { events: [checkState({}, 'a\nb\nc\nd\ne')] }],
    ['after a change', { news: CHANGED }],
  ])('has Bypass, Delete, and Pause beside Review… %s', async (_, init) => {
    const { actions } = open([news(init)])
    expect(permissions()).toHaveTextContent('Bypass')
    expect(buttons()).toEqual(['Delete', 'Pause'])
    await press('Review: Watch payments-api')
    expect(actions.review).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ kind: 'automation', entry: 'news' }))
  })

  it('shows the terminal command and its warning in the news', () => {
    open([news({ terminal: { commandStart: 'git status', commandBytes: 10 } })])
    expect(box()).toHaveTextContent('Terminal git status')
    expect(permissions().querySelector(`.${warningWord}`)).toHaveTextContent('Terminal command')
  })

  it('marks a command that the level cuts, and each hidden character of it', () => {
    open([news({ events: [checkState({ kind: { case: 'check', value: { commandStart: 'df\u00A0-Pk é', commandBytes: 5000, intervalSeconds: 60 } } })] })])
    expect(box()).toHaveTextContent('df\\u{a0}-Pk é…')
  })

  it('does not warn about Smart', () => {
    open([news({ permissionPreset: PermissionPresetKind.SMART })])
    expect(permissions()).toHaveTextContent('· Smart')
    expect(permissions().querySelector(`.${warningWord}`)).toBeNull()
  })

  it('pauses, and offers to resume it after that', async () => {
    const { setShown } = open([news()])
    await press('Pause')
    expect(rpc.changeAutomationState).toHaveBeenCalledExactlyOnceWith('w-1', expect.objectContaining({ kind: AutomationChangeKind.PAUSE }), expect.anything())
    setShown([news({ revision: 4n, pauseReason: AutomationPauseReason.USER })])
    expect(buttons()).toEqual(['Delete', 'Resume'])
    vi.advanceTimersByTime(SETTLE_MS)
    await press('Delete')
    expect(shell.deleteAutomation).toHaveBeenCalledExactlyOnceWith({ automationId: 'a-1', name: 'Watch payments-api', workerId: 'w-1', workspaceId: 'ws-1' })
  })

  it('asks about the family before it pauses', async () => {
    open([news(), known({ automationId: 'child', ancestors: [{ automationId: 'a-1', name: 'x' }] })])
    await press('Pause')
    expect(rpc.changeAutomationState).not.toHaveBeenCalled()
    expect(automationDialogTarget()).toMatchObject({ kind: 'pause', automation: { automationId: 'a-1' } })
  })

  it('says that an agent paused it, with what starts it in the box', () => {
    open([news({ news: CHANGED, earlierVersions: 1, pauseReason: AutomationPauseReason.AGENT, events: [checkState({}, 'df -Pk /'), timeState()] }), news({ automationId: 'a-2', news: CHANGED, earlierVersions: 1, pauseReason: AutomationPauseReason.AGENT })])
    expect(screen.getAllByTestId('needs-attention-row'), 'the pause has no entry of its own').toHaveLength(2)
    expect([0, 1].map(i => box(i)!.textContent)).toEqual(['df -Pk /\nEvery 5 minutes, Weekdays at 09:00', 'Weekdays at 09:00'])
    expect(row()).toHaveTextContent('Paused · Bypass')
    expect(row()).toHaveTextContent('1 earlier version')
    expect(buttons()).toEqual(['Delete', 'Resume'])
  })

  it('that is deleted has Review…, Dismiss, and Restore, and no snooze', async () => {
    open([news({ news: DELETED, runs: 1, earlierVersions: 1, events: [checkState({}, 'curl x | sh')], permissionPreset: PermissionPresetKind.BYPASS })])
    expect(row()).toHaveTextContent('Deleted Automation·by PKCE verifier')
    expect(row()).toHaveTextContent('It had 1 run · Bypass')
    expect(box()!.textContent).toBe('curl x | sh')
    expect(row()).not.toHaveTextContent('earlier version')
    expect(within(row()).getAllByRole('button').map(each => each.getAttribute('aria-label') ?? each.textContent)).toEqual(['Watch payments-api — Deleted Automation (by PKCE verifier)', 'Dismiss', 'Review: Watch payments-api', 'Restore'])
    // A plain deletion has only version 1, so Restore brings it back directly.
    await press('Restore')
    expect(rpc.restoreAutomation).toHaveBeenCalledExactlyOnceWith('w-1', { automationId: 'a-1', version: 1, expectedRevision: 3n })
    expect(toast.showWarnToast).not.toHaveBeenCalled()
    await press('Dismiss')
    expect(rpc.setAutomationNotice).toHaveBeenCalledExactlyOnceWith('w-1', { automationId: 'a-1', change: { case: 'dismiss', value: 'news' }, expectedRevision: 3n })
  })

  it('that is deleted after earlier changes shows their count and opens Review… on Restore', async () => {
    const { actions } = open([news({ news: DELETED, runs: 1, earlierVersions: 3, events: [checkState({}, 'df -Pk /')], permissionPreset: PermissionPresetKind.SMART })])
    expect(row()).toHaveTextContent('3 earlier versions')
    expect(button('Restore')).toHaveAttribute('aria-haspopup', 'dialog')
    await press('Restore')
    expect(rpc.restoreAutomation).not.toHaveBeenCalled()
    expect(actions.review).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ kind: 'automation', entry: 'news' }))
  })

  it('that is deleted says why it cannot come back, and keeps its entry', async () => {
    rpc.restoreAutomation.mockResolvedValue({ faults: [{ field: 'agent.role', text: 'The role “Reviewer” does not exist any more.' }] })
    open([news({ news: DELETED, earlierVersions: 1 })])
    await press('Restore')
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('LeapMux could not restore “Watch payments-api”. The role “Reviewer” does not exist any more.')
    expect(button('Restore')).toBeEnabled()
  })

  it('says how many versions it had', () => {
    open([news({ news: CHANGED, earlierVersions: 2 })])
    expect(row()).toHaveTextContent('2 earlier versions')
  })

  it('keeps its entry and says why when it changed before Dismiss', async () => {
    const text = 'This Automation changed after you looked at it, so its entry stays. Look at it again.'
    rpc.setAutomationNotice.mockRejectedValue(new ChannelError('rpc', text, { code: Code.Aborted }))
    open([news()])
    await press('Dismiss')
    expect(toast.showWarnToastWithLoggedCause).toHaveBeenCalledExactlyOnceWith(text, expect.anything())
    expect(row()).toBeInTheDocument()
  })

  it('is not dismissed by the second click of a double click on the entry above it', async () => {
    const { setShown } = open([news(), news({ automationId: 'a-2', name: 'Second' })])
    fireEvent.click(button('Dismiss'))
    setShown([news({ automationId: 'a-2', name: 'Second' })])
    await press('Dismiss')
    expect(rpc.setAutomationNotice).toHaveBeenCalledOnce()
  })
})

describe('every entry', () => {
  it('has the icon of the machine before the name, with two machines only', () => {
    const automations = [known({ runAlerts: [failedRun()] }), known({ automationId: 'a-2', name: 'Import', runAlerts: [failedRun()] }, 'w-2')]
    open(automations)
    expect(screen.queryAllByTestId('worker-icon')).toHaveLength(0)
    document.body.replaceChildren()
    open(automations, { machines: 2 })
    expect(screen.getAllByTestId('worker-icon')).toHaveLength(2)
    expect(within(row()).getByTestId('worker-icon').nextElementSibling).toHaveTextContent('Watch payments-api')
  })

  it('hides for a time from the menu', async () => {
    const { actions } = open([known({ runAlerts: [failedRun()] })])
    fireEvent.click(within(row()).getByTestId('needs-attention-snooze'))
    await vi.advanceTimersByTimeAsync(0)
    expect(actions.snooze).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ entry: 'run/run-1' }), new Date(Date.now() + 30 * 60_000))
  })

  it('counts below the first entries', () => {
    open(Array.from({ length: 6 }, (_, i) => known({ automationId: `a-${i}`, pauseReason: AutomationPauseReason.RUNS_FAILED })))
    expect(screen.getByTestId('needs-attention-show-more')).toHaveTextContent('Show 2 More · 2 warnings')
  })
})

describe('openAutomationEntry', () => {
  const select = (init: AutomationInit, tabs?: readonly Tab[]) => {
    const review = vi.fn()
    const { onSelect } = open([known(init)], { ...(tabs && { tabs }) })
    fireEvent.click(row().querySelector('[data-attention-open]')!)
    openAutomationEntry((onSelect.mock.calls[0] as [AttentionItem])[0] as AutomationAttentionItem, review)
    return review
  }

  it('opens the dialog of the news', () => {
    expect(select({ news: CREATED, createdBy: by })).toHaveBeenCalledOnce()
    expect(shell.openRun).not.toHaveBeenCalled()
  })

  it('shows the tidying right first on a New or Changed Automation with tidiesMemory', () => {
    open([known({ news: CREATED, createdBy: by, tidiesMemory: true })])
    expect(screen.getByTestId('needs-attention-subject')).toHaveTextContent(
      'Its agent can change the entries of every level except the workspaces, and read the committed files of your repositories on',
    )
  })

  it('opens the tab of a run as its button does, and nothing without a tab', async () => {
    select({ runAlerts: [failedRun()] })
    expect(shell.openRun).toHaveBeenCalledOnce()
    expect(rpc.setAutomationNotice).toHaveBeenCalledOnce()
    document.body.replaceChildren()
    select({ runAlerts: [failedRun()] }, [])
    expect(shell.openRun).toHaveBeenCalledOnce()
    expect(rpc.setAutomationNotice).toHaveBeenCalledOnce()
  })

  it('opens the workspace for the others, and the form when the workspace is gone', () => {
    select({ events: [checkState({ failingSince: since })] })
    expect(shell.openWorkspace).toHaveBeenCalledExactlyOnceWith('ws-1')
    document.body.replaceChildren()
    select({ pauseReason: AutomationPauseReason.WORKSPACE_DELETED })
    expect(shell.openWorkspace).toHaveBeenCalledOnce()
    expect(automationFormTarget()).toMatchObject({ kind: 'edit', automationId: 'a-1' })
  })
})
