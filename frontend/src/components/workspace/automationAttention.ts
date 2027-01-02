/**
 * What the Automations have in Needs Attention. An entry belongs to its Automation and to no tab, so no mode of a tab hides it:
 * only **Snooze** and **Dismiss** do. Its machine keeps both, so every device sees the same entries.
 */

import type { Timestamp } from '@bufbuild/protobuf/wkt'
import type { AttentionTier, AutomationAttentionItem } from './attentionQueue'
import type { AgentActor } from '~/generated/proto/leapmux/v1/agent_pb'
import type { Automation, AutomationConditionState, AutomationEventState, AutomationRunAlert } from '~/generated/proto/leapmux/v1/automation_pb'
import type { KnownAutomation } from '~/stores/automations.store'
import { timestampMs } from '@bufbuild/protobuf/wkt'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { AUTOMATION } from '~/generated/contracts/automations'
import { AutomationNews, AutomationPauseReason, AutomationRunAlertKind } from '~/generated/proto/leapmux/v1/automation_pb'
import { showHiddenCharacters } from '~/lib/hiddenCharacters'

/** What an entry is about. */
export type AutomationSubject
  /** A run asks something, and no tab shows the question. */
  = | { kind: 'waits', alert: AutomationRunAlert }
    /** A run failed or reached its time limit. `others` is the number of the older ones. A run that failed at its start can have no tab. */
    | { kind: 'ended', alert: AutomationRunAlert, isTimeLimit: boolean, others: number, hasTab: boolean }
    /** A run that the user continued holds other ones back. */
    | { kind: 'blocks', alert: AutomationRunAlert }
    | { kind: 'condition', condition: AutomationConditionState }
    /** A check that cannot look. */
    | { kind: 'check', event: AutomationEventState }
    /** An event whose problem no run solved. */
    | { kind: 'problem', event: AutomationEventState }
    | { kind: 'paused', reason: PauseWithEntry }
    /** An agent created, changed, or deleted it. */
    | { kind: 'news', news: AutomationNews }

type SubjectKind = AutomationSubject['kind']

/** The order of the entries, below the prompts and the questions about the memory. */
export const AUTOMATION_ORDER: readonly SubjectKind[] = ['waits', 'ended', 'blocks', 'condition', 'check', 'problem', 'paused', 'news']

const TIER_OF: Record<SubjectKind, AttentionTier> = {
  waits: 'question',
  ended: 'warning',
  blocks: 'warning',
  condition: 'warning',
  check: 'warning',
  problem: 'warning',
  paused: 'warning',
  news: 'news',
}

/** The reasons of a pause that nobody asked for. A pause by an agent is a change, so `news` shows it. */
type PauseWithEntry = Exclude<AutomationPauseReason, AutomationPauseReason.UNSPECIFIED | AutomationPauseReason.USER | AutomationPauseReason.AGENT | AutomationPauseReason.WORKSPACE_ARCHIVED>

const PAUSES: Record<PauseWithEntry, string> = {
  [AutomationPauseReason.WORKSPACE_DELETED]: 'Its workspace was deleted',
  [AutomationPauseReason.ROLE_DELETED]: 'Its role was deleted',
  [AutomationPauseReason.RUNS_FAILED]: `${AUTOMATION.failedRunsBeforePause} runs failed`,
}

const NEWS: Partial<Record<AutomationNews, string>> = {
  [AutomationNews.CREATED]: 'New Automation',
  [AutomationNews.CHANGED]: 'Changed Automation',
  [AutomationNews.DELETED]: 'Deleted Automation',
}

/** "New Automation", "Changed Automation", or "Deleted Automation". */
export function newsTitle(news: AutomationNews): string {
  return NEWS[news] ?? 'Automation'
}

/** "Paused", with the agent that did it. Its machine knows the name of this agent until the user dismisses the entry. */
export function pauseText({ news, newsBy, pauseReason }: Automation): string {
  return pauseReason === AutomationPauseReason.AGENT
    ? `Paused by ${showHiddenCharacters(actorTitle(news === AutomationNews.CHANGED ? newsBy : undefined))}`
    : 'Paused'
}

/** The name of an agent that can have no title. */
export function actorTitle(actor: AgentActor | undefined): string {
  return actor?.title || (actor ? agentProviderLabel(actor.provider) : 'an agent')
}

const ms = (at: Timestamp | undefined) => at ? timestampMs(at) : 0
const blockedNoticeMs = ({ since }: AutomationRunAlert) => ms(since) + AUTOMATION.blockedNoticeSeconds * 1000

function snoozedUntil({ snoozes }: Automation, entry: string): number {
  return ms(snoozes.find(snooze => snooze.entry === entry)?.until)
}

/** The moments at which the entries of an Automation change without a message of its machine, in epoch milliseconds. */
export function automationDeadlines({ runAlerts, snoozes }: Automation): number[] {
  return [
    ...snoozes.map(({ until }) => ms(until)),
    ...runAlerts.filter(({ kind }) => kind === AutomationRunAlertKind.BLOCKS).map(blockedNoticeMs),
  ]
}

/** What an entry says, before it knows whether it is hidden. */
interface Draft {
  /** Distinguishes the entries of one Automation. It stays the same while another run takes the place. */
  id: string
  /** The name of the entry at the machine, for **Snooze** and **Dismiss**. */
  entry: string
  subject: AutomationSubject
  reason: string
  subtitle: string
  at: number
  dismissable?: boolean
  /** It cannot be hidden for some time. */
  noSnooze?: boolean
}

export interface AutomationAttentionInput {
  automations: readonly KnownAutomation[]
  /** Epoch milliseconds. */
  now: number
  /** Whether a tab shows the question of an agent, so that the Automation need not. */
  showsQuestion: (agentId: string) => boolean
  /** Whether an agent has a tab that the user can open. */
  hasTab: (tabId: string) => boolean
  /** When an agent asked its oldest question, in epoch milliseconds, or 0. */
  askedAt: (agentId: string) => number
}

function runDrafts({ runAlerts }: Automation, { now, showsQuestion, hasTab, askedAt }: AutomationAttentionInput): Draft[] {
  const drafts: Draft[] = []
  const ended = runAlerts.filter(({ kind }) => kind === AutomationRunAlertKind.FAILED || kind === AutomationRunAlertKind.TIME_LIMIT)
  for (const alert of runAlerts) {
    if (alert.kind === AutomationRunAlertKind.WAITS_FOR_USER && !alert.agentIds.some(showsQuestion)) {
      const asked = alert.agentIds.map(askedAt).filter(at => at > 0)
      drafts.push({
        id: `run:${alert.runId}`,
        entry: `run/${alert.runId}`,
        subject: { kind: 'waits', alert },
        reason: 'Waits for you',
        subtitle: alert.title,
        at: ms(alert.since) || (asked.length > 0 ? Math.min(...asked) : 0),
      })
    }
    if (alert.kind === AutomationRunAlertKind.BLOCKS && blockedNoticeMs(alert) <= now) {
      drafts.push({
        id: `run:${alert.runId}`,
        entry: `run/${alert.runId}`,
        subject: { kind: 'blocks', alert },
        reason: 'Blocked',
        subtitle: alert.title,
        at: ms(alert.since),
      })
    }
  }
  // One entry stands for all of them, and it shows the newest one.
  const [newest] = ended
  if (newest) {
    const isTimeLimit = newest.kind === AutomationRunAlertKind.TIME_LIMIT
    drafts.push({
      id: 'ended',
      entry: `run/${newest.runId}`,
      subject: { kind: 'ended', alert: newest, isTimeLimit, others: ended.length - 1, hasTab: newest.terminalId ? hasTab(newest.terminalId) : newest.agentIds.some(hasTab) },
      // The machine says how long it was: "Stopped after 2 hours."
      reason: isTimeLimit
        ? newest.text.replace(/\.$/, '') || 'Stopped at its time limit'
        : 'A run failed',
      subtitle: newest.title,
      at: ms(newest.since),
      dismissable: true,
    })
  }
  return drafts
}

function pauseWithEntry(reason: AutomationPauseReason): PauseWithEntry | undefined {
  return reason in PAUSES
    ? reason as PauseWithEntry
    : undefined
}

function newsDraft({ ancestors, createdAt, createdBy, news, newsBy, updatedAt }: Automation): Draft {
  // The runs of another Automation created it. The nearest one stands last.
  const creator = news === AutomationNews.CREATED ? ancestors.at(-1) : undefined
  return {
    id: 'news',
    entry: 'news',
    subject: { kind: 'news', news },
    reason: newsTitle(news),
    subtitle: `by ${creator ? `a run of ${creator.name}` : actorTitle(newsBy ?? createdBy)}`,
    at: ms(news === AutomationNews.CREATED ? createdAt : updatedAt),
    dismissable: true,
    noSnooze: news === AutomationNews.DELETED,
  }
}

function draftsOf(automation: Automation, input: AutomationAttentionInput): Draft[] {
  const { condition, events, news, pauseReason, updatedAt } = automation
  // Nothing else of a deleted Automation is left.
  if (news === AutomationNews.DELETED)
    return [newsDraft(automation)]
  const drafts = runDrafts(automation, input)
  if (condition?.failingSince) {
    drafts.push({
      id: 'condition',
      entry: 'condition',
      subject: { kind: 'condition', condition },
      reason: 'The condition fails',
      subtitle: condition.eventTitle,
      at: ms(condition.failingSince),
      dismissable: true,
    })
  }
  for (const event of events) {
    if (event.failingSince)
      drafts.push({ id: `check:${event.eventId}`, entry: `check/${event.eventId}`, subject: { kind: 'check', event }, reason: 'A check fails', subtitle: event.title, at: ms(event.failingSince) })
    if (event.pausedSince)
      drafts.push({ id: `problem:${event.eventId}`, entry: `problem/${event.eventId}`, subject: { kind: 'problem', event }, reason: `${AUTOMATION.unsolvedRunsBeforePause} runs did not solve it`, subtitle: event.title, at: ms(event.pausedSince) })
  }
  const paused = pauseWithEntry(pauseReason)
  if (paused !== undefined)
    drafts.push({ id: 'paused', entry: 'paused', subject: { kind: 'paused', reason: paused }, reason: PAUSES[paused], subtitle: 'Paused', at: ms(updatedAt) })
  if (news !== AutomationNews.UNSPECIFIED)
    drafts.push(newsDraft(automation))
  return drafts
}

export function automationAttention(input: AutomationAttentionInput): AutomationAttentionItem[] {
  return input.automations.flatMap(known => draftsOf(known.automation, input)
    .filter(({ entry }) => snoozedUntil(known.automation, entry) <= input.now)
    .map(({ id, entry, subject, reason, subtitle, at, dismissable = false, noSnooze = false }): AutomationAttentionItem => ({
      kind: 'automation',
      key: `automation:${known.automation.automationId}:${id}`,
      title: showHiddenCharacters(known.automation.name),
      tier: TIER_OF[subject.kind],
      reasonLabel: showHiddenCharacters(reason),
      subtitle: showHiddenCharacters(subtitle),
      timestamp: at,
      dismissable,
      known,
      entry,
      canSnooze: !noSnooze,
      subject,
    })))
}
