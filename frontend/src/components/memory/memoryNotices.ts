/**
 * Post-change review notices for shared memory, roles, instructions, memory settings, and launch defaults.
 *
 * Agent changes apply immediately and post a MemoryNotice card in Tabs That Need You so the user can review
 * cumulative diffs, inspect earlier versions, restore any earlier version, snooze, or dismiss.
 */

import type { MemoryNames } from './memoryNames'
import type { ChangeActor, LaunchDefaults, RoleAgent } from '~/generated/proto/leapmux/v1/agent_pb'
import type {
  MemoryNotice,
  MemoryNoticeView,
  MemoryRoleView,
} from '~/generated/proto/leapmux/v1/memory_pb'
import type { MemoryStore } from '~/stores/memory.store'
import { timestampMs } from '@bufbuild/protobuf/wkt'
import { Code } from '@connectrpc/connect'
import { createMemo } from 'solid-js'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { showInfoToast, showWarnToast, showWarnToastWithLoggedCause } from '~/components/common/Toast'
import { PROVIDER_NEVER_ASKS_FOR_PERMISSION } from '~/generated/contracts/providers'
import { AgentProvider, DefaultPermission, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { MemoryNoticeKind } from '~/generated/proto/leapmux/v1/memory_pb'
import { refusalCode } from '~/lib/channelError'
import { formatErrorMessage } from '~/lib/errors'
import { showHiddenCharacters } from '~/lib/hiddenCharacters'
import { LAUNCH_DEFAULT_CONTEXTS, LAUNCH_DEFAULT_ROW_TITLES } from '~/lib/launchDefaults'
import { pluralize } from '~/lib/plural'
import { normalizeLaunchDefault } from '~/stores/accountStore.store'
import { isUnconfirmed } from '~/stores/memory.store'
import { keyOfLevel } from './levelKeys'
import { blockOf } from './memoryNotice'
import { noAnswerText } from './useMemoryWriter'

export type MemoryNoticeTargetKind = 'entry' | 'role' | 'instructions' | 'settings' | 'launchDefaults'

export interface MemoryNoticeItem {
  view: MemoryNoticeView
  notice: MemoryNotice
  noticeId: string
  kind: MemoryNoticeKind
  targetKind: MemoryNoticeTargetKind
  /** Card title, e.g. "Changed Role: Reviewer" or "Changed Launch Defaults". */
  title: string
  /** Actor name for the subtitle, e.g. "Claude Code" or "Codex". */
  actor: string
  /** Secondary subtitle label for entry notices (the entry's level name); empty for other targets. */
  levelLabel: string
  /** Single-line summary before any optional permission suffix. */
  summaryStart: string
  /** Optional permission suffix shown after " · " (never truncated). */
  permissionLabel: string | undefined
  /** True when `permissionLabel` should render in warning amber. */
  permissionWarning: boolean
  earlierVersions: number
  baselineExpired: boolean
  deletedEntries: number
  changedAt: number
  snoozedUntil: number
}

export function isNeverAsksProvider(provider: AgentProvider): boolean {
  return provider !== AgentProvider.UNSPECIFIED && Boolean(PROVIDER_NEVER_ASKS_FOR_PERMISSION[provider])
}

export function noticeActorLabel(actor: ChangeActor | undefined): string {
  switch (actor?.actor.case) {
    case 'agent': {
      const { provider, title } = actor.actor.value
      return provider !== AgentProvider.UNSPECIFIED
        ? agentProviderLabel(provider)
        : (title || 'An agent')
    }
    case 'user':
      return 'You'
    default:
      return 'An agent'
  }
}

function firstNonEmptyLine(text: string): string {
  for (const line of text.split('\n')) {
    const trimmed = line.trim()
    if (trimmed)
      return trimmed
  }
  return ''
}

/** Classify one RoleAgent's permission label and warning flag (canonical across cards and dialogs). */
export function roleAgentPermissionSummary(agent: RoleAgent): { label?: string, warning: boolean } {
  if (agent.permissions.case === 'permissionPreset' && agent.permissions.value === PermissionPresetKind.BYPASS)
    return { label: 'Bypass', warning: true }
  if (isNeverAsksProvider(agent.provider))
    return { label: 'Never asks', warning: true }
  if (agent.permissions.case === 'permissionMode' && agent.permissions.value !== '')
    return { label: showHiddenCharacters(agent.permissions.value), warning: true }
  if (Object.keys(agent.options).length > 0)
    return { label: 'Custom options', warning: true }
  if (agent.permissions.case === 'permissionPreset' && agent.permissions.value !== PermissionPresetKind.UNSPECIFIED)
    return { label: 'Smart', warning: false }
  return { warning: false }
}

/** Whether a RoleAgent requires an amber permission warning highlight. */
export function isRoleAgentWarning(agent: RoleAgent): boolean {
  return roleAgentPermissionSummary(agent).warning
}

/** Format one RoleAgent line matching backend `memory.FormatRoleAgent` (including workers, systems, and default agent). */
export function formatRoleAgentLine(agent: RoleAgent): string {
  const parts: string[] = [
    agent.provider !== AgentProvider.UNSPECIFIED ? agentProviderLabel(agent.provider) : 'Default agent',
  ]
  if (agent.model)
    parts.push(agent.model)
  if (agent.effort)
    parts.push(agent.effort)
  if (agent.permissions.case === 'permissionPreset' && agent.permissions.value !== PermissionPresetKind.UNSPECIFIED)
    parts.push(agent.permissions.value === PermissionPresetKind.BYPASS ? 'Bypass' : 'Smart')
  else if (agent.permissions.case === 'permissionMode' && agent.permissions.value)
    parts.push(agent.permissions.value)
  const opts = Object.keys(agent.options).sort()
  for (const key of opts)
    parts.push(`${key}=${agent.options[key]}`)
  if (agent.workers.length > 0)
    parts.push(`workers: ${agent.workers.join(', ')}`)
  if (agent.systems.length > 0)
    parts.push(`systems: ${agent.systems.join(', ')}`)
  return parts.join(' · ')
}

function roleAgentSummary(agents: readonly RoleAgent[]): { summaryStart: string, permissionLabel?: string, permissionWarning: boolean } | undefined {
  if (agents.length === 0)
    return undefined
  const first = agents[0]!
  const provider = first.provider !== AgentProvider.UNSPECIFIED ? agentProviderLabel(first.provider) : 'Agent'
  const extra = agents.length > 1 ? ` (+${agents.length - 1})` : ''
  const summaryStart = `Starts with ${provider}${extra}`

  const firstPerm = roleAgentPermissionSummary(first)
  let permissionLabel = firstPerm.label
  let permissionWarning = firstPerm.warning

  // Check if any subsequent agent elevates permissions even if the first doesn't.
  if (!permissionWarning) {
    for (const agent of agents.slice(1)) {
      const nextPerm = roleAgentPermissionSummary(agent)
      if (nextPerm.warning) {
        permissionLabel = nextPerm.label
        permissionWarning = true
        break
      }
    }
  }
  return { summaryStart, ...(permissionLabel && { permissionLabel }), permissionWarning }
}

function launchDefaultsSummary(defaults: LaunchDefaults | undefined, fallback: string): { summaryStart: string, permissionLabel?: string, permissionWarning: boolean } {
  const warningContexts: { title: string, label: string }[] = []
  for (const ctx of LAUNCH_DEFAULT_CONTEXTS) {
    const raw = defaults?.[ctx]
    if (!raw)
      continue
    const norm = normalizeLaunchDefault(raw)
    if (norm.permission === DefaultPermission.BYPASS)
      warningContexts.push({ title: LAUNCH_DEFAULT_ROW_TITLES[ctx], label: 'Bypass' })
    else if (isNeverAsksProvider(norm.provider))
      warningContexts.push({ title: LAUNCH_DEFAULT_ROW_TITLES[ctx], label: 'Never asks' })
  }
  if (warningContexts.length > 0) {
    const first = warningContexts[0]!
    const extra = warningContexts.length > 1 ? ` (+${warningContexts.length - 1})` : ''
    return {
      summaryStart: `${first.title}${extra}`,
      permissionLabel: first.label,
      permissionWarning: true,
    }
  }
  return { summaryStart: showHiddenCharacters(fallback || 'Updated launch defaults'), permissionWarning: false }
}

function roleNameOf(view: MemoryNoticeView, fallbackId: string): string {
  const presentName = view.presentTarget.case === 'presentRole' ? view.presentTarget.value.role?.name : ''
  return showHiddenCharacters(presentName || view.notice?.targetLabel || fallbackId)
}

function entryTitleOf(view: MemoryNoticeView, fallbackId: string): string {
  const presentTitle = view.presentTarget.case === 'presentEntry' ? view.presentTarget.value.entry?.title : ''
  return showHiddenCharacters(presentTitle || view.notice?.targetLabel || fallbackId)
}

function levelDisplayName(level: Parameters<typeof keyOfLevel>[0], names: MemoryNames, fallback: string): string {
  const key = keyOfLevel(level)
  return showHiddenCharacters(key ? names.nameOf(key) : fallback)
}

/** Present role view on a notice, if any. */
function noticePresentRole(view: MemoryNoticeView): MemoryRoleView | undefined {
  return view.presentTarget.case === 'presentRole' ? view.presentTarget.value : undefined
}

/** Whether clicking Delete on a CREATED notice card must open the review dialog instead of deleting directly. */
export function createdNoticeDeleteOpensDialog(item: Pick<MemoryNoticeItem, 'kind' | 'targetKind' | 'earlierVersions' | 'view'>): boolean {
  if (item.kind !== MemoryNoticeKind.CREATED || item.targetKind !== 'role')
    return false
  const entries = noticePresentRole(item.view)?.entries ?? 0
  return entries > 0 || item.earlierVersions > 0
}

/** Convert a `MemoryNoticeView` into a view-model item for Needs Attention and the Review dialog. */
export function memoryNoticeItem(view: MemoryNoticeView, names: MemoryNames): MemoryNoticeItem | undefined {
  const { notice } = view
  if (!notice?.target)
    return undefined
  const target = notice.target.target
  const kind = notice.kind
  const actor = showHiddenCharacters(noticeActorLabel(notice.changedBy))
  const changedAt = notice.changedAt ? timestampMs(notice.changedAt) : 0
  const snoozedUntil = notice.snoozedUntil ? timestampMs(notice.snoozedUntil) : 0
  const base = {
    view,
    notice,
    noticeId: view.noticeId,
    kind,
    actor,
    earlierVersions: view.earlierVersions,
    baselineExpired: view.baselineExpired,
    deletedEntries: view.deletedEntries,
    changedAt,
    snoozedUntil,
  }

  switch (target.case) {
    case 'roleId': {
      const name = roleNameOf(view, target.value)
      const prefix = kind === MemoryNoticeKind.CREATED
        ? 'New Role'
        : kind === MemoryNoticeKind.DELETED
          ? 'Deleted Role'
          : 'Changed Role'
      if (kind === MemoryNoticeKind.DELETED) {
        return {
          ...base,
          targetKind: 'role',
          title: `${prefix}: ${name}`,
          levelLabel: '',
          summaryStart: view.deletedEntries > 0 ? `Had ${pluralize(view.deletedEntries, 'entry', 'entries')}` : 'Had no entries',
          permissionLabel: undefined,
          permissionWarning: false,
        }
      }
      const presentRole = noticePresentRole(view)
      const agentSummary = roleAgentSummary(presentRole?.role?.agents ?? [])
      return {
        ...base,
        targetKind: 'role',
        title: `${prefix}: ${name}`,
        levelLabel: '',
        summaryStart: agentSummary?.summaryStart ?? showHiddenCharacters(view.summary || 'No default agent'),
        permissionLabel: agentSummary?.permissionLabel,
        permissionWarning: Boolean(agentSummary?.permissionWarning || view.hasPermissionWarning),
      }
    }
    case 'entryId': {
      const title = entryTitleOf(view, target.value)
      const prefix = kind === MemoryNoticeKind.CREATED
        ? 'New Entry'
        : kind === MemoryNoticeKind.DELETED
          ? 'Deleted Entry'
          : 'Changed Entry'
      const presentEntry = view.presentTarget.case === 'presentEntry' ? view.presentTarget.value : undefined
      const level = presentEntry?.entry?.level ?? notice.entryLevel
      const levelLabel = levelDisplayName(level, names, '')
      const textLine = kind !== MemoryNoticeKind.DELETED ? firstNonEmptyLine(presentEntry?.entry?.text ?? '') : ''
      return {
        ...base,
        targetKind: 'entry',
        title: `${prefix}: ${title}`,
        levelLabel,
        summaryStart: showHiddenCharacters(textLine || view.summary || title),
        permissionLabel: undefined,
        permissionWarning: false,
      }
    }
    case 'instructionsLevel': {
      const levelLabel = levelDisplayName(target.value, names, notice.targetLabel || 'Account')
      const presentText = view.presentTarget.case === 'presentInstructions'
        ? (view.presentTarget.value.instructions?.text ?? '')
        : ''
      const line = firstNonEmptyLine(presentText)
      return {
        ...base,
        targetKind: 'instructions',
        title: `Changed Instructions: ${levelLabel}`,
        levelLabel: '',
        summaryStart: showHiddenCharacters(line || view.summary || 'Cleared instructions'),
        permissionLabel: undefined,
        permissionWarning: false,
      }
    }
    case 'settings': {
      const enabled = view.presentTarget.case === 'presentSettings'
        ? Boolean(view.presentTarget.value.settings?.enabled)
        : undefined
      const fallback = enabled === undefined
        ? 'Updated memory settings'
        : enabled
          ? 'Shared memory: On'
          : 'Shared memory: Off'
      const summaryStart = showHiddenCharacters(view.summary || fallback)
      return {
        ...base,
        targetKind: 'settings',
        title: 'Changed Memory Settings',
        levelLabel: '',
        summaryStart,
        permissionLabel: undefined,
        permissionWarning: false,
      }
    }
    case 'launchDefaults': {
      const defaults = view.presentTarget.case === 'presentLaunchDefaults'
        ? view.presentTarget.value.defaults
        : undefined
      const summary = launchDefaultsSummary(defaults, view.summary)
      return {
        ...base,
        targetKind: 'launchDefaults',
        title: 'Changed Launch Defaults',
        levelLabel: '',
        summaryStart: summary.summaryStart,
        permissionLabel: summary.permissionLabel,
        permissionWarning: Boolean(summary.permissionWarning || view.hasPermissionWarning),
      }
    }
    default:
      return undefined
  }
}

/** Reactive list of all active memory notices, including snoozed ones and even while Shared Memory is Off. */
export function createMemoryNotices(store: MemoryStore, names: MemoryNames) {
  return createMemo((): readonly MemoryNoticeItem[] => {
    if (blockOf(store.status()))
      return []
    return store.notices().flatMap(view => memoryNoticeItem(view, names) ?? [])
  })
}

export function noticeErrorText(err: unknown, action: string): string {
  return isUnconfirmed(err)
    ? `${noAnswerText(err, action)} Try again.`
    : formatErrorMessage(err)
}

export function showMemoryErrorToast(err: unknown, action: string): void {
  if (isUnconfirmed(err))
    showWarnToastWithLoggedCause(`${noAnswerText(err, action)} Try again.`, err)
  else
    showWarnToast(formatErrorMessage(err), err)
}

/** Dismiss a MemoryNotice (keeps the current state). Returns true if dismissed or already gone. */
export async function dismissMemoryNotice(store: MemoryStore, view: MemoryNoticeView): Promise<boolean> {
  try {
    await store.dismissNotice(view.noticeId, view.changeId)
    return true
  }
  catch (err) {
    if (refusalCode(err) === Code.NotFound)
      return true
    showMemoryErrorToast(err, 'your dismissal')
    return false
  }
}

/** Snooze a MemoryNotice until a deadline. Throws on failure so AttentionSnooze reports the toast. */
export async function snoozeMemoryNotice(store: MemoryStore, view: MemoryNoticeView, until: Date): Promise<void> {
  try {
    await store.snoozeNotice(view.noticeId, until, view.changeId)
  }
  catch (err) {
    throw new Error(noticeErrorText(err, 'the snooze'), { cause: err })
  }
}

export type MemoryNoticeRestoreResult
  = | { kind: 'restored', restoredEntries: number, skippedEntries: number }
    | { kind: 'refused', reason: string }
    | { kind: 'failed' }

/** Restore a MemoryNotice target to an earlier version (default Version 1). */
export async function restoreMemoryNotice(
  store: MemoryStore,
  view: MemoryNoticeView,
  opts: { version?: number, restoreChangeId?: string } = { version: 1 },
): Promise<MemoryNoticeRestoreResult> {
  try {
    const resp = await store.restoreNoticeTarget(view.noticeId, {
      expectedChangeId: view.changeId,
      ...opts,
    })
    const { restoredEntries, skippedEntries } = resp
    if (view.notice?.target?.target.case === 'roleId' && view.notice.kind === MemoryNoticeKind.DELETED) {
      const name = roleNameOf(view, view.notice.target.target.value)
      if (restoredEntries > 0 && skippedEntries > 0)
        showInfoToast(`Restored role “${name}” and ${pluralize(restoredEntries, 'entry', 'entries')} (${pluralize(skippedEntries, 'entry', 'entries')} already restored elsewhere).`)
      else if (restoredEntries > 0)
        showInfoToast(`Restored role “${name}” and ${pluralize(restoredEntries, 'entry', 'entries')}.`)
      else if (skippedEntries > 0)
        showInfoToast(`Restored role “${name}” (${pluralize(skippedEntries, 'entry', 'entries')} already restored elsewhere).`)
    }
    return { kind: 'restored', restoredEntries, skippedEntries }
  }
  catch (err) {
    const code = refusalCode(err)
    if (code === Code.Aborted || code === Code.AlreadyExists || code === Code.FailedPrecondition || code === Code.NotFound) {
      const reason = formatErrorMessage(err)
      return { kind: 'refused', reason }
    }
    showMemoryErrorToast(err, 'the restore')
    return { kind: 'failed' }
  }
}

/** Delete a newly created Role or Entry from a CREATED MemoryNotice. */
export async function deleteCreatedTarget(store: MemoryStore, view: MemoryNoticeView): Promise<boolean> {
  const target = view.notice?.target?.target
  if (!target)
    return false
  try {
    if (target.case === 'roleId') {
      const expected = view.presentTarget.case === 'presentRole' ? view.presentTarget.value.changeId : ''
      await store.deleteRole(target.value, expected)
      return true
    }
    if (target.case === 'entryId') {
      const expected = view.presentTarget.case === 'presentEntry' ? view.presentTarget.value.changeId : ''
      const result = await store.changeEntries([{
        entryId: target.value,
        expectedChangeId: expected,
        change: { case: 'delete', value: {} },
      }])
      if (result.conflict) {
        showWarnToast('Somebody changed this entry meanwhile. Review it before deleting.')
        return false
      }
      if (result.refusal) {
        showWarnToast(formatErrorMessage(result.refusal), result.refusal)
        return false
      }
      return true
    }
    return false
  }
  catch (err) {
    if (refusalCode(err) === Code.NotFound)
      return true
    showMemoryErrorToast(err, 'the deletion')
    return false
  }
}
