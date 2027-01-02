import type { FakeMemoryWorker } from '~/test-support/fakeMemoryWorker'
import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { Code } from '@connectrpc/connect'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { userClient } from '~/api/clients'
import { AgentProvider, DefaultPermission, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { MemoryNoticeKind } from '~/generated/proto/leapmux/v1/memory_pb'
import { ListUserSettingsResponseSchema } from '~/generated/proto/leapmux/v1/user_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { SETTLE_MS } from '~/lib/settling'
import { createAccountStoreStore } from '~/stores/accountStore.store'
import { levels, memoryMachine, memoryMachines, memoryWorkerRpc, refused } from '~/test-support/fakeMemoryWorker'
import { idle, press } from '~/test-support/memoryView'
import { withPreferences } from '~/test-support/preferencesProvider'
import { provideMemoryShell } from './memoryShell'

const toast = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn(), showWarnToastWithLoggedCause: vi.fn() }))
vi.mock('~/components/common/Toast', () => toast)
vi.mock('~/api/workerRpc', () => memoryWorkerRpc())
const { createMemoryStore } = await import('~/stores/memory.store')
const { MemoryNoticeReviewDialog } = await import('./MemoryNoticeReviewDialog')

let machine: FakeMemoryWorker
const claudeActor = { actor: { case: 'agent' as const, value: { agentId: 'ag-1', provider: AgentProvider.CLAUDE_CODE, title: 'Fix' } } }

async function open(noticeId: string, settled = true) {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'], shouldAdvanceTime: true })
  const accounts = createAccountStoreStore()
  const [workers] = createSignal([create(WorkerSchema, { id: 'a', online: true })])
  const onClose = vi.fn()
  vi.spyOn(userClient, 'listUserSettings').mockResolvedValue(create(ListUserSettingsResponseSchema))
  const { unmount } = render(withPreferences(() => {
    const store = createMemoryStore({ workers, workersLoaded: () => true, accounts })
    provideMemoryShell({
      activeWorkspaces: () => [{ id: 'w1', title: 'Token store' }],
      workspaceTitle: id => id === 'w1' ? 'Token store' : undefined,
      workspacesLoaded: () => true,
      repositories: () => [],
      incorporate: () => {},
    })
    return <MemoryNoticeReviewDialog store={store} target={{ noticeId }} onClose={onClose} />
  }))
  const push = async () => {
    accounts.applyLevel('a', machine.level())
    await idle()
  }
  await push()
  if (settled) {
    vi.advanceTimersByTime(SETTLE_MS)
    vi.useRealTimers()
  }
  return { onClose, unmount, push }
}

const dialog = () => within(screen.getByTestId('memory-notice-review'))

beforeEach(() => {
  setStorageAccountForTests('user-1')
  machine = memoryMachine('a')
  vi.clearAllMocks()
})
afterEach(() => {
  memoryMachines.clear()
  vi.useRealTimers()
})

describe('MemoryNoticeReviewDialog', () => {
  it('renders Changed Role with Bypass warning, Changes since version 1, Earlier versions, and per-version Restore', async () => {
    const ts = timestampFromDate(new Date(Date.UTC(2026, 11, 26, 12)))
    machine.giveNotice('r-rev', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'roleId', value: 'role-1' } },
      targetLabel: 'Reviewer',
      changedBy: claudeActor,
      changedAt: ts,
    }, {
      hasPermissionWarning: true,
      permissionWarning: 'Bypass permissions: Starts with selects Codex with Bypass.',
      presentTarget: {
        case: 'presentRole',
        value: {
          roleId: 'role-1',
          changeId: 'rc-2',
          runningAgents: 1,
          role: {
            name: 'Reviewer',
            whenToUse: 'Review pull requests.',
            instructions: 'Read **every** changed line.',
            agents: [{ provider: AgentProvider.CODEX, model: 'gpt-5.4', effort: 'high', permissions: { case: 'permissionPreset', value: PermissionPresetKind.BYPASS } }],
          },
        },
      },
    }, {
      totalDifferences: [
        { label: 'Starts with', oldValue: 'Claude Code · Smart', newValue: 'Codex · gpt-5.4 · high · Bypass', isWarning: true },
      ],
      earlierVersions: [
        { number: 2, restoreChangeId: 'c2', replacedBy: claudeActor, replacedAt: ts, differences: [{ label: 'Starts with', oldValue: 'Codex · Smart', newValue: 'Codex · gpt-5.4 · high · Bypass', isWarning: true }] },
        { number: 1, restoreChangeId: 'c1', replacedBy: claudeActor, replacedAt: ts, differences: [{ label: 'Starts with', oldValue: 'Claude Code · Smart', newValue: 'Codex · Smart' }] },
      ],
    })

    const { onClose } = await open('r-rev')
    expect(dialog().getByRole('heading', { level: 2 })).toHaveTextContent('Changed Role: Reviewer')
    expect(await dialog().findByText('every', { selector: 'strong' })).toBeVisible()
    await press('Show Source')
    expect(dialog().getByText('Read **every** changed line.')).toBeVisible()
    expect(dialog().getByText(/1 running agent uses this role\./)).toBeVisible()
    expect(screen.getByTestId('memory-notice-permission-warning')).toHaveTextContent('Bypass permissions: Starts with selects Codex with Bypass.')
    expect(dialog().getByText('Changes since version 1')).toBeVisible()
    expect(dialog().getByText('Earlier versions')).toBeVisible()
    expect(dialog().getByRole('button', { name: 'Restore Version 1' })).toBeEnabled()
    expect(dialog().getByRole('button', { name: 'Restore Version 2' })).toBeEnabled()

    await press('Restore Version 1')
    expect(machine.requestsOf('restoreMemoryNoticeTarget')).toEqual([expect.objectContaining({ noticeId: 'r-rev', version: 1 })])
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('renders Deleted Role with deleted-entries recovery notice and footer text', async () => {
    machine.giveNotice('r-del', {
      kind: MemoryNoticeKind.DELETED,
      target: { target: { case: 'roleId', value: 'role-2' } },
      targetLabel: 'On call',
      changedBy: claudeActor,
    }, {
      deletedEntries: 4,
      presentTarget: {
        case: 'presentRole',
        value: { roleId: 'role-2', changeId: 'rc-del', deleted: true, entries: 4, role: { name: 'On call', instructions: 'Check deploy logs.' } },
      },
    }, {
      earlierVersions: [{ number: 1, restoreChangeId: 'c1', replacedBy: claudeActor, differences: [{ label: 'Deleted', oldValue: 'No', newValue: 'Yes' }] }],
    })

    await open('r-del')
    expect(dialog().getByRole('heading', { level: 2 })).toHaveTextContent('Deleted Role: On call')
    expect(screen.getByTestId('memory-notice-deleted-role-info')).toHaveTextContent('4 entries were deleted with this role')
    expect(dialog().getByText(/The role and its 4 entries stay recoverable for 30 days\./)).toBeVisible()
  })

  it('renders Launch Defaults 3-context table, Instructions, Memory Settings, and Entry targets', async () => {
    machine.giveNotice('launch-defaults', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'launchDefaults', value: {} } },
      changedBy: claudeActor,
    }, {
      hasPermissionWarning: true,
      permissionWarning: 'New automations now default to Bypass.',
      presentTarget: {
        case: 'presentLaunchDefaults',
        value: {
          changeId: 'ld-1',
          defaults: {
            newTabs: { provider: AgentProvider.CODEX, model: 'gpt-5.4', effort: 'high', permission: DefaultPermission.SMART },
            openedByAgents: { permission: DefaultPermission.SMART },
            newAutomations: { provider: AgentProvider.CODEX, permission: DefaultPermission.BYPASS },
          },
        },
      },
    })
    const { unmount } = await open('launch-defaults')
    expect(dialog().getByRole('heading')).toHaveTextContent('Changed Launch Defaults')
    const table = screen.getByTestId('memory-notice-launch-defaults-table')
    expect(table).toHaveTextContent('New agent tabs')
    expect(table).toHaveTextContent('Agents that an agent opens')
    expect(table).toHaveTextContent('New automations')
    expect(table).toHaveTextContent('Bypass')
    unmount()

    machine.giveNotice('i-user', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'instructionsLevel', value: levels.user() } },
      changedBy: claudeActor,
    }, {
      presentTarget: { case: 'presentInstructions', value: { changeId: 'ins-1', instructions: { level: levels.user(), text: 'Be brief.' } } },
    })
    const r2 = await open('i-user')
    expect(dialog().getByRole('heading')).toHaveTextContent('Changed Instructions: You')
    expect(await dialog().findByText('Be brief.')).toBeVisible()
    r2.unmount()

    machine.giveNotice('settings', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'settings', value: {} } },
      changedBy: claudeActor,
    }, {
      presentTarget: { case: 'presentSettings', value: { changeId: 'set-1', settings: { enabled: true } } },
    })
    const r3 = await open('settings')
    expect(dialog().getByRole('heading')).toHaveTextContent('Changed Memory Settings')
    expect(dialog().getByText('On')).toBeVisible()
    r3.unmount()

    machine.giveNotice('e-1', {
      kind: MemoryNoticeKind.CREATED,
      target: { target: { case: 'entryId', value: 'e1' } },
      targetLabel: 'Port 5433',
      entryLevel: levels.user(),
      changedBy: claudeActor,
    }, {
      presentTarget: { case: 'presentEntry', value: { entryId: 'e1', changeId: 'e1-1', entry: { title: 'Port 5433', text: 'Use 5433 for tests.', level: levels.user() } } },
    })
    machine.give('e1', { title: 'Port 5433', text: 'Use 5433 for tests.', level: levels.user() })
    const r4 = await open('e-1')
    expect(dialog().getByRole('heading')).toHaveTextContent('New Entry: Port 5433')
    expect(dialog().getByText('Use 5433 for tests.')).toBeVisible()
    // Clicking Delete inside dialog deletes the created entry and closes.
    await press('Delete')
    expect(machine.present('e1')?.deleted).toBe(true)
    expect(r4.onClose).toHaveBeenCalledOnce()
  })

  it('paginates earlier versions, renders 30-day expired banner, shows restore refusal, and handles live over state', async () => {
    const versions = Array.from({ length: 22 }, (_, i) => ({
      number: i + 1,
      restoreChangeId: `c-${i + 1}`,
      replacedBy: claudeActor,
      differences: [{ label: 'Instructions', oldValue: `v${i}`, newValue: `v${i + 1}` }],
    }))
    machine.giveNotice('i-many', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'instructionsLevel', value: levels.user() } },
      changedBy: claudeActor,
    }, {
      baselineExpired: true,
      presentTarget: { case: 'presentInstructions', value: { changeId: 'ins-22', instructions: { level: levels.user(), text: 'v22' } } },
    }, {
      earlierVersions: versions,
    })

    const { push } = await open('i-many')
    expect(screen.getByTestId('memory-notice-expired')).toHaveTextContent('Versions older than 30 days are no longer available to restore.')
    expect(screen.getByTestId('earlier-versions-gap')).toHaveTextContent('2 earlier versions not shown')

    // Load Earlier Versions fills in the gap (versions 3 and 2).
    fireEvent.click(dialog().getByRole('button', { name: 'Load Earlier Versions' }))
    await idle()
    expect(screen.queryByTestId('earlier-versions-gap')).toBeNull()
    expect(dialog().getByRole('button', { name: 'Restore Version 2' })).toBeVisible()

    // Restore refusal displays warning box inside dialog without closing.
    machine.before = method => method === 'restoreMemoryNoticeTarget' ? Promise.reject(refused(Code.AlreadyExists, 'Another role already has this name.')) : undefined
    fireEvent.click(dialog().getByRole('button', { name: 'Restore Version 1' }))
    await idle()
    expect(screen.getByTestId('memory-notice-refusal')).toHaveTextContent('Another role already has this name.')

    // If another device dismisses the notice while open, dialog shows the over banner.
    machine.before = undefined
    machine.notices.delete('i-many')
    machine.position++
    await push()
    expect(dialog().getByText('Somebody dismissed this notice already, or restored an earlier version.')).toBeVisible()
  })

  it('shows warning box, disabled Acknowledge, and Retry on initial load failure and recovers on retry', async () => {
    machine.giveNotice('settings', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'settings', value: {} } },
      changedBy: claudeActor,
    }, {
      presentTarget: { case: 'presentSettings', value: { changeId: 'set-1', settings: { enabled: true } } },
    })

    let failLoad = true
    machine.before = method => method === 'getMemoryNotice' && failLoad
      ? Promise.reject(refused(Code.Unavailable, 'Worker temporarily unreachable.'))
      : undefined

    await open('settings')
    expect(dialog().getByText('Worker temporarily unreachable.')).toBeVisible()
    expect(dialog().getByRole('button', { name: 'Acknowledge' })).toBeDisabled()

    failLoad = false
    fireEvent.click(dialog().getByRole('button', { name: 'Retry' }))
    await idle()
    expect(dialog().getByText('On')).toBeVisible()
    expect(dialog().getByRole('button', { name: 'Acknowledge' })).toBeEnabled()
  })

  it('handles Acknowledge CAS conflict by warning and re-reading, then closes on valid Acknowledge', async () => {
    machine.giveNotice('settings', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'settings', value: {} } },
      changedBy: claudeActor,
    }, {
      presentTarget: { case: 'presentSettings', value: { changeId: 'set-1', settings: { enabled: true } } },
    })

    let conflictOnce = true
    machine.before = (method) => {
      if (method === 'setMemoryNotice' && conflictOnce) {
        conflictOnce = false
        return Promise.reject(refused(Code.Aborted, 'Somebody changed this meanwhile. Look at it again.'))
      }
      return undefined
    }

    const { onClose } = await open('settings')
    const initialReads = machine.requestsOf('getMemoryNotice').length

    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'], shouldAdvanceTime: true })
    await press('Acknowledge')
    expect(toast.showWarnToast).toHaveBeenCalledWith('Somebody changed this meanwhile. Look at it again.', expect.anything())
    expect(onClose).not.toHaveBeenCalled()
    expect(machine.requestsOf('getMemoryNotice').length).toBeGreaterThan(initialReads)

    vi.advanceTimersByTime(SETTLE_MS)
    vi.useRealTimers()
    await press('Acknowledge')
    expect(onClose).toHaveBeenCalledOnce()
    expect(machine.notices.has('settings')).toBe(false)
  })

  it('keeps Code.Aborted restore refusal across versionKey reload, handles NotFound without stalling, and disables Delete on load error', async () => {
    // 1. Code.Aborted restore refusal survives background store reload updating versionKey.
    machine.giveNotice('i-conflict', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'instructionsLevel', value: levels.user() } },
      changedBy: claudeActor,
    }, {
      earlierVersions: 1,
      presentTarget: { case: 'presentInstructions', value: { changeId: 'ins-1', instructions: { level: levels.user(), text: 'V2' } } },
    }, {
      earlierVersions: [{ number: 1, restoreChangeId: 'ins-0', replacedBy: claudeActor, differences: [{ label: 'Instructions', oldValue: 'V1', newValue: 'V2' }] }],
    })
    machine.before = method => method === 'restoreMemoryNoticeTarget'
      ? Promise.reject(refused(Code.Aborted, 'Somebody changed this meanwhile. Look at it again.'))
      : undefined
    const r1 = await open('i-conflict')
    fireEvent.click(dialog().getByRole('button', { name: 'Restore Version 1' }))
    await idle()
    // Simulate a background reload updating the notice's changeId while the dialog is open.
    const live = machine.notices.get('i-conflict')!
    live.changeId = 'i-conflict-2'
    machine.position++
    await r1.push()
    expect(screen.getByTestId('memory-notice-refusal')).toHaveTextContent('Somebody changed this meanwhile. Look at it again.')
    r1.unmount()

    // 2. getMemoryNotice returning Code.NotFound transitions immediately to the gone banner (not stuck loading).
    machine.giveNotice('gone-race', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'settings', value: {} } },
      changedBy: claudeActor,
    })
    machine.before = method => method === 'getMemoryNotice'
      ? Promise.reject(refused(Code.NotFound, 'This notice does not exist.'))
      : undefined
    const r2 = await open('gone-race')
    expect(dialog().getByText('Somebody dismissed this notice already, or restored an earlier version.')).toBeVisible()
    expect(dialog().queryByRole('button', { name: 'Acknowledge' })).toBeNull()
    r2.unmount()

    // 3. CREATED role notice disables destructive Delete button when getMemoryNotice fails.
    const newRole = machine.giveRole('r-fail', { name: 'Failing' })
    machine.giveNotice('r-fail-notice', {
      kind: MemoryNoticeKind.CREATED,
      target: { target: { case: 'roleId', value: 'r-fail' } },
      targetLabel: 'Failing',
      changedBy: claudeActor,
    }, { presentTarget: { case: 'presentRole', value: newRole } })
    machine.before = method => method === 'getMemoryNotice'
      ? Promise.reject(refused(Code.Unavailable, 'Worker unreachable.'))
      : undefined
    const r3 = await open('r-fail-notice')
    expect(dialog().getByRole('button', { name: 'Delete' })).toBeDisabled()
    r3.unmount()
  })

  it('renders singular deleted-entry grammar, runningAgents warning on deleted roles, created-role entries note, and sentence-case table header', async () => {
    machine.giveNotice('r-del-one', {
      kind: MemoryNoticeKind.DELETED,
      target: { target: { case: 'roleId', value: 'r-d1' } },
      targetLabel: 'On call',
      changedBy: claudeActor,
    }, {
      earlierVersions: 1,
      deletedEntries: 1,
      presentTarget: { case: 'presentRole', value: { roleId: 'r-d1', changeId: 'rd-1', deleted: true, runningAgents: 2, role: { name: 'On call' } } },
    })
    const rDel = await open('r-del-one')
    expect(dialog().getByText(/1 entry was deleted with this role and remains recoverable for 30 days\. Restoring this role brings back that entry too/)).toBeVisible()
    expect(dialog().getByText(/2 running agents still use this role/)).toBeVisible()
    rDel.unmount()

    machine.giveNotice('r-created-entries', {
      kind: MemoryNoticeKind.CREATED,
      target: { target: { case: 'roleId', value: 'r-c1' } },
      targetLabel: 'Builder',
      changedBy: claudeActor,
    }, {
      presentTarget: { case: 'presentRole', value: { roleId: 'r-c1', changeId: 'rc-1', entries: 2, role: { name: 'Builder', agents: [{ workers: ['worker-a'], systems: ['linux'] }] } } },
    })
    const rCreated = await open('r-created-entries')
    expect(dialog().getByText(/2 entries belong to this role and will also be deleted if you delete it\./)).toBeVisible()
    expect(dialog().getByText(/Default agent/)).toBeVisible()
    expect(dialog().getByText(/worker-a/)).toBeVisible()
    expect(dialog().getByText(/linux/)).toBeVisible()
    rCreated.unmount()

    machine.giveNotice('ld-hdr', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'launchDefaults', value: {} } },
      changedBy: claudeActor,
    }, {
      presentTarget: { case: 'presentLaunchDefaults', value: { changeId: 'ld-1', defaults: {} } },
    })
    const rLd = await open('ld-hdr')
    expect(dialog().getByRole('columnheader', { name: 'Model / effort' })).toBeVisible()
    rLd.unmount()
  })
})
