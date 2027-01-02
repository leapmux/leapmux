/** What an Automation does now, in the words of its row, of Needs Attention, and of the palette. */

import type { Automation, AutomationEventState } from '~/generated/proto/leapmux/v1/automation_pb'
import { PERMISSION_PRESET_SPECS } from '~/components/chat/providerSettings'
import { capitalize, humanizeWireWord } from '~/components/chat/rendererUtils'
import { PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { AutomationPauseReason, AutomationRunAlertKind } from '~/generated/proto/leapmux/v1/automation_pb'
import { scheduleText, shortStartText, startRangeText } from '~/lib/automationSchedule'
import { createSharedTicker } from '~/lib/createSharedTicker'
import { pluralize } from '~/lib/plural'
import { nextDueAt } from '~/stores/automations.store'
import { everyText } from './automationForm'

/** The next look of a check moves on without a message of its machine, so each view of it reads the clock again. */
export const automationClock = createSharedTicker(30_000)

/** A state that the user must see in any case. Its text is never cut. */
export type AutomationNoticeKind = 'offline' | 'waits' | 'blocked' | 'paused'

export type AutomationState
  = | { isNotice: true, kind: AutomationNoticeKind, text: string }
    | { isNotice: false, kind: 'next' | 'events', text: string }

const NOTICES: Record<AutomationNoticeKind, string> = {
  offline: 'Offline',
  waits: 'Waits for you',
  blocked: 'Blocked',
  paused: 'Paused',
}

function noticeOf(automation: Automation | undefined, isOnline: boolean): AutomationNoticeKind | undefined {
  if (!isOnline)
    return 'offline'
  const has = (kind: AutomationRunAlertKind) => automation?.runAlerts.some(alert => alert.kind === kind)
  if (has(AutomationRunAlertKind.WAITS_FOR_USER))
    return 'waits'
  if (has(AutomationRunAlertKind.BLOCKS))
    return 'blocked'
  return automation && isPaused(automation)
    ? 'paused'
    : undefined
}

export function isPaused({ pauseReason }: Automation): boolean {
  return pauseReason !== AutomationPauseReason.UNSPECIFIED
}

/** The first event that is due, with its time. */
export function nextEvent({ events }: Automation, now: Date): { event: AutomationEventState, at: Date } | undefined {
  const due = events.flatMap((event) => {
    const at = nextDueAt(event, now)
    return at ? [{ event, at }] : []
  })
  return due.sort((a, b) => a.at.getTime() - b.at.getTime())[0]
}

/**
 * What the row of an Automation says: a notice, the next start, or the number of the events. `automation` is undefined while its
 * machine did not send it yet. Nobody knows more than "Offline" then.
 */
export function automationState(automation: Automation | undefined, isOnline: boolean, now: Date): AutomationState | undefined {
  const kind = noticeOf(automation, isOnline)
  if (kind)
    return { isNotice: true, kind, text: NOTICES[kind] }
  if (!automation)
    return undefined
  const next = nextEvent(automation, now)
  return next
    ? { isNotice: false, kind: 'next', text: shortStartText(next.at, now) }
    : { isNotice: false, kind: 'events', text: pluralize(automation.events.length, 'event') }
}

/** When the next event is due: "Next time: Monday, December 28, at 09:00", or "Next look: 10:17" for a check. */
export function nextStartLine(automation: Automation, now: Date): string | undefined {
  const next = nextEvent(automation, now)
  if (!next)
    return undefined
  return next.event.kind.case === 'check'
    ? `Next look: ${shortStartText(next.at, now)}`
    : `Next time: ${startRangeText(next.at, next.at, Intl.DateTimeFormat().resolvedOptions().timeZone)}`
}

/** What brings an event up: "Weekdays at 09:00", or "Every 5 minutes" for a check. */
export function eventStartText({ kind }: Pick<AutomationEventState, 'kind'>): string {
  switch (kind.case) {
    case 'time':
      return scheduleText(kind.value.expression)
    case 'webhook':
      return 'Webhook'
    case 'check':
      return capitalize(everyText(kind.value.intervalSeconds))
    default:
      return ''
  }
}

/** How much an agent of the Automation asks. */
export interface PermissionWords {
  text: string
  /** It can do something without a question that Smart asks about. */
  isWarning: boolean
}

/** The permissions of a level. It has only the name of a mode, so another option of the program shows as "Other permissions". */
export function permissionWords({ permissionPreset, permissionMode }: Pick<Automation, 'permissionMode' | 'permissionPreset'>): PermissionWords {
  const preset = PERMISSION_PRESET_SPECS.find(({ protoKind }) => protoKind === permissionPreset)
  if (preset)
    return { text: preset.shortLabel, isWarning: permissionPreset === PermissionPresetKind.BYPASS }
  return permissionMode
    ? { text: modeText(permissionMode), isWarning: /bypass/i.test(permissionMode) }
    : { text: 'Other permissions', isWarning: true }
}

/** The ID of a mode as words: "bypassPermissions" as "Bypass permissions". */
export function modeText(mode: string): string {
  return humanizeWireWord(mode.replace(/(?<=[a-z])(?=[A-Z])/g, '_')).replace(/ [A-Z]/g, start => start.toLowerCase())
}
