import type { FakeMemoryWorker } from '~/test-support/fakeMemoryWorker'
import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { Code } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import { AgentProvider, DefaultPermission, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { MemoryNoticeKind } from '~/generated/proto/leapmux/v1/memory_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { createAccountStoreStore } from '~/stores/accountStore.store'
import { levels, memoryMachine, memoryMachines, memoryWorkerRpc, refused } from '~/test-support/fakeMemoryWorker'
import { idle } from '~/test-support/memoryView'
import { provideMemoryShell } from './memoryShell'

const toast = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn(), showWarnToastWithLoggedCause: vi.fn() }))
vi.mock('~/components/common/Toast', () => toast)
vi.mock('~/api/workerRpc', () => memoryWorkerRpc())
const { createMemoryStore } = await import('~/stores/memory.store')
const { createMemoryNames } = await import('./memoryNames')
const {
  createdNoticeDeleteOpensDialog,
  createMemoryNotices,
  deleteCreatedTarget,
  dismissMemoryNotice,
  restoreMemoryNotice,
  snoozeMemoryNotice,
} = await import('./memoryNotices')

let machine: FakeMemoryWorker
let dispose: () => void

async function harness() {
  const parts = createRoot((end) => {
    dispose = end
    const accounts = createAccountStoreStore()
    const [workers] = createSignal([create(WorkerSchema, { id: 'a', online: true })])
    const store = createMemoryStore({ workers, workersLoaded: () => true, accounts })
    provideMemoryShell({
      activeWorkspaces: () => [{ id: 'w1', title: 'Token store' }],
      workspaceTitle: id => id === 'w1' ? 'Token store' : undefined,
      workspacesLoaded: () => true,
      repositories: () => [],
      incorporate: () => {},
    })
    return { store, accounts, notices: createMemoryNotices(store, createMemoryNames(store)) }
  })
  const push = async () => {
    parts.accounts.applyLevel('a', machine.level())
    await idle()
  }
  await push()
  return { ...parts, push }
}

const claudeActor = { actor: { case: 'agent' as const, value: { agentId: 'ag-1', provider: AgentProvider.CLAUDE_CODE, title: 'Fix' } } }

beforeEach(() => {
  setStorageAccountForTests('user-1')
  machine = memoryMachine('a')
  vi.clearAllMocks()
})
afterEach(() => {
  dispose()
  memoryMachines.clear()
})

describe('memoryNotices view-model', () => {
  it('maps all five target kinds including Bypass warning, Deleted Role entries, and Shared Memory Off visibility', async () => {
    machine.enabled = false
    const ts = timestampFromDate(new Date(Date.UTC(2026, 11, 26, 12)))
    machine.giveNotice('r-role', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'roleId', value: 'role-1' } },
      targetLabel: 'Reviewer',
      changedBy: claudeActor,
      changedAt: ts,
    }, {
      earlierVersions: 2,
      hasPermissionWarning: true,
      presentTarget: {
        case: 'presentRole',
        value: {
          roleId: 'role-1',
          changeId: 'rc-1',
          role: {
            name: 'Reviewer',
            agents: [{ provider: AgentProvider.CODEX, permissions: { case: 'permissionPreset', value: PermissionPresetKind.BYPASS } }],
          },
        },
      },
    })
    machine.giveNotice('r-del', {
      kind: MemoryNoticeKind.DELETED,
      target: { target: { case: 'roleId', value: 'role-2' } },
      targetLabel: 'On call',
      changedBy: claudeActor,
      changedAt: ts,
    }, {
      earlierVersions: 1,
      deletedEntries: 4,
    })
    machine.giveNotice('launch-defaults', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'launchDefaults', value: {} } },
      changedBy: claudeActor,
      changedAt: ts,
    }, {
      earlierVersions: 1,
      hasPermissionWarning: true,
      presentTarget: {
        case: 'presentLaunchDefaults',
        value: {
          changeId: 'ld-1',
          defaults: {
            newAutomations: { permission: DefaultPermission.BYPASS },
          },
        },
      },
    })
    machine.giveNotice('i-user', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'instructionsLevel', value: levels.user() } },
      changedBy: claudeActor,
      changedAt: ts,
    }, {
      earlierVersions: 1,
      presentTarget: {
        case: 'presentInstructions',
        value: { changeId: 'ins-1', instructions: { level: levels.user(), text: 'Be concise.' } },
      },
    })
    machine.giveNotice('settings', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'settings', value: {} } },
      changedBy: claudeActor,
      changedAt: ts,
    }, {
      earlierVersions: 1,
      summary: 'Shared memory: On → Off',
      presentTarget: {
        case: 'presentSettings',
        value: { changeId: 'set-1', settings: { enabled: false } },
      },
    })
    machine.giveNotice('e-you', {
      kind: MemoryNoticeKind.CREATED,
      target: { target: { case: 'entryId', value: 'e1' } },
      targetLabel: 'Token rotation',
      entryLevel: levels.user(),
      changedBy: claudeActor,
      changedAt: ts,
    }, {
      earlierVersions: 0,
      presentTarget: {
        case: 'presentEntry',
        value: { entryId: 'e1', changeId: 'e1-1', entry: { title: 'Token rotation', text: 'Rotate every 30 days.', level: levels.user() } },
      },
    })

    const { notices, push } = await harness()
    expect(notices().map(n => [n.title, n.actor, n.levelLabel, n.summaryStart, n.permissionLabel, n.permissionWarning])).toEqual([
      ['Changed Role: Reviewer', 'Claude Code', '', 'Starts with Codex', 'Bypass', true],
      ['Deleted Role: On call', 'Claude Code', '', 'Had 4 entries', undefined, false],
      ['Changed Launch Defaults', 'Claude Code', '', 'New automations', 'Bypass', true],
      ['Changed Instructions: You', 'Claude Code', '', 'Be concise.', undefined, false],
      ['Changed Memory Settings', 'Claude Code', '', 'Shared memory: On → Off', undefined, false],
      ['New Entry: Token rotation', 'Claude Code', 'You', 'Rotate every 30 days.', undefined, false],
    ])

    // Hides notices while store is blocked.
    machine.status = AccountStoreStatus.WAITS_FOR_FIRST_COPY
    await push()
    expect(notices()).toEqual([])
  })

  it('guards New Role Delete when it has entries or earlierVersions > 0', async () => {
    machine.giveNotice('r-safe', {
      kind: MemoryNoticeKind.CREATED,
      target: { target: { case: 'roleId', value: 'r1' } },
      targetLabel: 'Safe',
    }, {
      earlierVersions: 0,
      presentTarget: { case: 'presentRole', value: { roleId: 'r1', changeId: 'rc1', entries: 0, role: { name: 'Safe' } } },
    })
    machine.giveNotice('r-entries', {
      kind: MemoryNoticeKind.CREATED,
      target: { target: { case: 'roleId', value: 'r2' } },
      targetLabel: 'HasEntries',
    }, {
      earlierVersions: 0,
      presentTarget: { case: 'presentRole', value: { roleId: 'r2', changeId: 'rc2', entries: 2, role: { name: 'HasEntries' } } },
    })
    machine.giveNotice('r-edited', {
      kind: MemoryNoticeKind.CREATED,
      target: { target: { case: 'roleId', value: 'r3' } },
      targetLabel: 'Edited',
    }, {
      earlierVersions: 1,
      presentTarget: { case: 'presentRole', value: { roleId: 'r3', changeId: 'rc3', entries: 0, role: { name: 'Edited' } } },
    })
    machine.giveNotice('e-new', {
      kind: MemoryNoticeKind.CREATED,
      target: { target: { case: 'entryId', value: 'e1' } },
      targetLabel: 'Fact',
    }, { earlierVersions: 2 })

    const { notices } = await harness()
    expect(notices().map(n => [n.noticeId, createdNoticeDeleteOpensDialog(n)])).toEqual([
      ['r-safe', false],
      ['r-entries', true],
      ['r-edited', true],
      ['e-new', false],
    ])
  })
})

describe('memoryNotices actions', () => {
  it('dismisses, snoozes, restores Deleted Role with toast, and deletes created targets', async () => {
    const role = machine.giveRole('r1', { name: 'Triage' })
    const entry = machine.give('e1', { title: 'Fact', text: 'Body', level: levels.user() })
    const nRole = machine.giveNotice('r-create', {
      kind: MemoryNoticeKind.CREATED,
      target: { target: { case: 'roleId', value: 'r1' } },
      targetLabel: 'Triage',
    }, { presentTarget: { case: 'presentRole', value: role } })
    const nEntry = machine.giveNotice('e-create', {
      kind: MemoryNoticeKind.CREATED,
      target: { target: { case: 'entryId', value: 'e1' } },
      targetLabel: 'Fact',
    }, { presentTarget: { case: 'presentEntry', value: entry } })
    const nDel = machine.giveNotice('r-del', {
      kind: MemoryNoticeKind.DELETED,
      target: { target: { case: 'roleId', value: 'r2' } },
      targetLabel: 'On call',
    }, { earlierVersions: 1, deletedEntries: 3 })
    const nSet = machine.giveNotice('settings', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'settings', value: {} } },
    }, { earlierVersions: 1 })

    const { store } = await harness()
    await expect(deleteCreatedTarget(store, nRole)).resolves.toBe(true)
    expect(machine.roles.has('r1')).toBe(false)

    await expect(deleteCreatedTarget(store, nEntry)).resolves.toBe(true)
    expect(machine.present('e1')?.deleted).toBe(true)

    const res = await restoreMemoryNotice(store, nDel, { version: 1 })
    expect(res).toEqual({ kind: 'restored', restoredEntries: 3, skippedEntries: 0 })
    expect(toast.showInfoToast).toHaveBeenCalledWith('Restored role “On call” and 3 entries.')

    await snoozeMemoryNotice(store, nSet, new Date(60_000))
    const afterSnooze = store.notices().find(v => v.noticeId === 'settings')!
    await expect(dismissMemoryNotice(store, afterSnooze)).resolves.toBe(true)
    expect(machine.notices.has('settings')).toBe(false)
  })

  it('returns refused on Aborted/FailedPrecondition and reports warnings on failures', async () => {
    const n = machine.giveNotice('settings', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'settings', value: {} } },
    }, { earlierVersions: 1 })
    const { store } = await harness()
    machine.before = () => Promise.reject(refused(Code.Aborted, 'Somebody changed this meanwhile.'))
    await expect(restoreMemoryNotice(store, n, { version: 1 })).resolves.toEqual({ kind: 'refused', reason: 'Somebody changed this meanwhile.' })
    await expect(dismissMemoryNotice(store, n)).resolves.toBe(false)
    expect(toast.showWarnToast).toHaveBeenCalledWith('Somebody changed this meanwhile.', expect.anything())
    await expect(snoozeMemoryNotice(store, n, new Date(60_000))).rejects.toThrow('Somebody changed this meanwhile.')
  })

  it('uses net-zero settings summary without fabricating transitions and formats Pi/Default/custom role agents accurately', async () => {
    machine.giveNotice('settings-net-zero', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'settings', value: {} } },
      changedBy: claudeActor,
    }, {
      earlierVersions: 2,
      summary: 'Shared memory: On',
      presentTarget: { case: 'presentSettings', value: { changeId: 's-1', settings: { enabled: true } } },
    })
    machine.giveNotice('settings-fallback', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'settings', value: {} } },
      changedBy: claudeActor,
    }, {
      earlierVersions: 1,
      presentTarget: { case: 'presentSettings', value: { changeId: 's-2', settings: { enabled: false } } },
    })
    machine.giveNotice('role-pi', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'roleId', value: 'r-pi' } },
      targetLabel: 'Fast',
      changedBy: claudeActor,
    }, {
      earlierVersions: 1,
      hasPermissionWarning: true,
      presentTarget: {
        case: 'presentRole',
        value: {
          roleId: 'r-pi',
          changeId: 'rp-1',
          role: { name: 'Fast', agents: [{ provider: AgentProvider.PI }] },
        },
      },
    })
    machine.giveNotice('role-default', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'roleId', value: 'r-def' } },
      targetLabel: 'Custom',
      changedBy: claudeActor,
    }, {
      earlierVersions: 1,
      hasPermissionWarning: true,
      presentTarget: {
        case: 'presentRole',
        value: {
          roleId: 'r-def',
          changeId: 'rd-1',
          role: { name: 'Custom', agents: [{ permissions: { case: 'permissionMode', value: 'yolo' } }] },
        },
      },
    })

    const { notices } = await harness()
    expect(notices().map(n => [n.noticeId, n.summaryStart, n.permissionLabel, n.permissionWarning])).toEqual([
      ['settings-net-zero', 'Shared memory: On', undefined, false],
      ['settings-fallback', 'Shared memory: Off', undefined, false],
      ['role-pi', 'Starts with Pi', 'Never asks', true],
      ['role-default', 'Starts with Agent', 'yolo', true],
    ])
  })
})
