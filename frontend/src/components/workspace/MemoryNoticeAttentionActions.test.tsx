import type { AttentionQueueActions } from './attentionQueue'
import type { FakeMemoryWorker } from '~/test-support/fakeMemoryWorker'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentProvider, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { MemoryNoticeKind } from '~/generated/proto/leapmux/v1/memory_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { SETTLE_MS } from '~/lib/settling'
import { createAccountStoreStore } from '~/stores/accountStore.store'
import { levels, memoryMachine, memoryMachines, memoryWorkerRpc } from '~/test-support/fakeMemoryWorker'
import { idle } from '~/test-support/memoryView'
import { createMemoryNames } from '../memory/memoryNames'
import { createMemoryNotices } from '../memory/memoryNotices'
import { buildAttentionQueue } from './attentionQueue'
import { NeedsAttentionSection } from './NeedsAttentionSection'
import { warningWord } from './needsAttentionSection.css'

const toast = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn(), showWarnToastWithLoggedCause: vi.fn() }))
vi.mock('~/components/common/Toast', () => toast)
vi.mock('~/api/workerRpc', () => memoryWorkerRpc())
const { createMemoryStore, provideMemory } = await import('~/stores/memory.store')
const { createRepoGitStore } = await import('~/stores/repoGit.store')

let machine: FakeMemoryWorker
const claudeActor = { actor: { case: 'agent' as const, value: { agentId: 'ag-1', provider: AgentProvider.CLAUDE_CODE, title: 'Fix' } } }

async function renderNotices() {
  const accounts = createAccountStoreStore()
  const [workers] = createSignal([create(WorkerSchema, { id: 'a', online: true })])
  const actions: AttentionQueueActions = {
    permissionPresets: () => undefined,
    answer: vi.fn(async () => 'answered' as const),
    answerQuestion: vi.fn(async () => {}),
    review: vi.fn(async () => {}),
    snooze: vi.fn(async () => {}),
  }
  const onSelect = vi.fn()
  const onDismiss = vi.fn()
  render(() => {
    const store = createMemoryStore({ workers, workersLoaded: () => true, accounts })
    provideMemory(store)
    const names = createMemoryNames(store)
    const notices = createMemoryNotices(store, names)
    const items = () => buildAttentionQueue({
      workspaces: [],
      titleOf: () => ({ kind: 'ready', text: '' } as never),
      isWorkspaceArchived: () => false,
      getTabsForWorkspace: () => [],
      getControlRequests: () => [],
      memoryNotices: notices(),
      repoGitStore: createRepoGitStore(),
      now: Date.now(),
    })
    return <NeedsAttentionSection items={items()} actions={actions} onSelect={onSelect} onDismiss={onDismiss} />
  })
  accounts.applyLevel('a', machine.level())
  await idle()
  vi.advanceTimersByTime(SETTLE_MS)
  return { actions, onSelect, onDismiss }
}

const row = (noticeId: string) => within(document.querySelector<HTMLElement>(`[data-attention-key="memory-notice:${noticeId}"]`)!)

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'], shouldAdvanceTime: true })
  setStorageAccountForTests('user-1')
  machine = memoryMachine('a')
  vi.clearAllMocks()
})
afterEach(() => {
  memoryMachines.clear()
  vi.useRealTimers()
})

describe('MemoryNoticeAttentionActions in NeedsAttentionSection', () => {
  it('handles direct Delete for 0-entry New Role and New Entry, and opens Review for New Role with entries or edits', async () => {
    const safeRole = machine.giveRole('r-safe', { name: 'Triage' }, { entries: 0 })
    const entryRole = machine.giveRole('r-ent', { name: 'WithEntries' }, { entries: 2 })
    const editedRole = machine.giveRole('r-edit', { name: 'EditedNew' }, { entries: 0 })
    const entry = machine.give('e-new', { title: 'Token rotation', text: 'Rotate every 30d', level: levels.user() })

    machine.giveNotice('r-safe', {
      kind: MemoryNoticeKind.CREATED,
      target: { target: { case: 'roleId', value: 'r-safe' } },
      targetLabel: 'Triage',
      changedBy: claudeActor,
    }, { earlierVersions: 0, presentTarget: { case: 'presentRole', value: safeRole } })
    machine.giveNotice('r-ent', {
      kind: MemoryNoticeKind.CREATED,
      target: { target: { case: 'roleId', value: 'r-ent' } },
      targetLabel: 'WithEntries',
      changedBy: claudeActor,
    }, { earlierVersions: 0, presentTarget: { case: 'presentRole', value: entryRole } })
    machine.giveNotice('r-edit', {
      kind: MemoryNoticeKind.CREATED,
      target: { target: { case: 'roleId', value: 'r-edit' } },
      targetLabel: 'EditedNew',
      changedBy: claudeActor,
    }, { earlierVersions: 1, presentTarget: { case: 'presentRole', value: editedRole } })
    machine.giveNotice('e-new', {
      kind: MemoryNoticeKind.CREATED,
      target: { target: { case: 'entryId', value: 'e-new' } },
      targetLabel: 'Token rotation',
      entryLevel: levels.user(),
      changedBy: claudeActor,
    }, { earlierVersions: 0, presentTarget: { case: 'presentEntry', value: entry } })

    const { actions } = await renderNotices()
    // r-edit has earlierVersions === 1 on CREATED, so subline shows "1 earlier version".
    expect(row('r-edit').getByText('1 earlier version')).toBeVisible()
    // Entry subtitle shows both actor and level.
    expect(row('e-new').getByTestId('needs-attention-subtitle')).toHaveTextContent('Claude Code·You')
    // Role subtitle shows only actor (no trailing dot).
    expect(row('r-safe').getByTestId('needs-attention-subtitle')).toHaveTextContent('Claude Code')
    expect(row('r-safe').getByTestId('needs-attention-subtitle').textContent).not.toContain('·')

    // New Role with entries opens dialog instead of deleting directly.
    fireEvent.click(row('r-ent').getByTestId('needs-attention-delete'))
    expect(actions.review).toHaveBeenCalledTimes(1)
    expect((actions.review as ReturnType<typeof vi.fn>).mock.calls[0]?.[0]).toMatchObject({ key: 'memory-notice:r-ent' })
    expect(machine.roles.has('r-ent')).toBe(true)

    // New Role with earlierVersions > 0 opens dialog instead of deleting directly.
    fireEvent.click(row('r-edit').getByTestId('needs-attention-delete'))
    expect(actions.review).toHaveBeenCalledTimes(2)
    expect(machine.roles.has('r-edit')).toBe(true)

    // 0-entry untouched New Role deletes directly and optimistically drops its notice.
    fireEvent.click(row('r-safe').getByTestId('needs-attention-delete'))
    await idle()
    expect(machine.roles.has('r-safe')).toBe(false)

    // Advance settling after r-safe left the queue, then New Entry deletes directly.
    vi.advanceTimersByTime(SETTLE_MS)
    fireEvent.click(row('e-new').getByTestId('needs-attention-delete'))
    await idle()
    expect(machine.present('e-new')?.deleted).toBe(true)
  })

  it('handles Restore (1 version), Restore… (>1 versions with subline), expired 0-version state, Snooze, and header Dismiss', async () => {
    machine.giveNotice('r-one', {
      kind: MemoryNoticeKind.DELETED,
      target: { target: { case: 'roleId', value: 'r-one' } },
      targetLabel: 'On call',
      changedBy: claudeActor,
    }, { earlierVersions: 1, deletedEntries: 4 })
    machine.giveNotice('r-multi', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'roleId', value: 'r-multi' } },
      targetLabel: 'Reviewer',
      changedBy: claudeActor,
    }, {
      earlierVersions: 2,
      hasPermissionWarning: true,
      presentTarget: {
        case: 'presentRole',
        value: {
          roleId: 'r-multi',
          changeId: 'rc-m',
          role: { name: 'Reviewer', agents: [{ provider: AgentProvider.CODEX, permissions: { case: 'permissionPreset', value: PermissionPresetKind.BYPASS } }] },
        },
      },
    })
    machine.giveNotice('r-exp', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'roleId', value: 'r-exp' } },
      targetLabel: 'OldRole',
      changedBy: claudeActor,
    }, { earlierVersions: 0, baselineExpired: true })

    const { actions, onDismiss } = await renderNotices()
    // Bypass word styled with warningWord.
    expect(row('r-multi').getByText('Bypass')).toHaveClass(warningWord)
    // >1 earlier versions shows subline and Restore… button opening dialog.
    expect(row('r-multi').getByText('2 earlier versions')).toBeVisible()
    expect(row('r-multi').getByTestId('needs-attention-restore')).toHaveTextContent('Restore…')
    fireEvent.click(row('r-multi').getByTestId('needs-attention-restore'))
    expect(actions.review).toHaveBeenCalledWith(expect.objectContaining({ key: 'memory-notice:r-multi' }))

    // 1 earlier version omits subline and has direct Restore.
    expect(row('r-one').queryByText(/earlier version/)).toBeNull()
    expect(row('r-one').getByTestId('needs-attention-restore')).toHaveTextContent('Restore')
    fireEvent.click(row('r-one').getByTestId('needs-attention-restore'))
    await idle()
    expect(machine.requestsOf('restoreMemoryNoticeTarget')).toHaveLength(1)
    expect(machine.notices.has('r-one')).toBe(false)

    // Expired 0-version omits Restore button and shows expiry line.
    expect(row('r-exp').queryByTestId('needs-attention-restore')).toBeNull()
    expect(row('r-exp').getByText('Older than 30 days (cannot restore)')).toBeVisible()

    // Snooze calls actions.snooze (advance settling after r-one left the queue).
    vi.advanceTimersByTime(SETTLE_MS)
    fireEvent.click(row('r-exp').getByTestId('needs-attention-snooze'))
    await idle()
    expect(actions.snooze).toHaveBeenCalledWith(expect.objectContaining({ key: 'memory-notice:r-exp' }), expect.any(Date))

    // Header Dismiss calls setMemoryNotice (not onDismiss).
    vi.advanceTimersByTime(SETTLE_MS)
    fireEvent.click(row('r-exp').getByTestId('needs-attention-dismiss'))
    await idle()
    expect(onDismiss).not.toHaveBeenCalled()
    expect(machine.requestsOf('setMemoryNotice')).toHaveLength(1)
    expect(machine.notices.has('r-exp')).toBe(false)
  })

  it('does not render Delete button for CREATED notices whose target is not role or entry', async () => {
    machine.giveNotice('i-created', {
      kind: MemoryNoticeKind.CREATED,
      target: { target: { case: 'instructionsLevel', value: levels.user() } },
      changedBy: claudeActor,
    }, {
      earlierVersions: 1,
      presentTarget: { case: 'presentInstructions', value: { changeId: 'ins-1', instructions: { level: levels.user(), text: 'Rule.' } } },
    })

    await renderNotices()
    expect(row('i-created').queryByTestId('needs-attention-delete')).toBeNull()
    expect(row('i-created').getByTestId('needs-attention-restore')).toBeVisible()
  })
})
