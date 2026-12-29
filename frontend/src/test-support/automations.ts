/** Automations as their machines send them, for a test that shows one. */

import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AutomationEventStateSchema, AutomationRunAlertSchema } from '~/generated/proto/leapmux/v1/automation_pb'
import type { KnownAutomation } from '~/stores/automations.store'
import { create } from '@bufbuild/protobuf'
import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { AgentProvider, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { AutomationRunAlertKind, AutomationSchema } from '~/generated/proto/leapmux/v1/automation_pb'
import { automationsStore } from '~/stores/automations.store'

type EventState = MessageInitShape<typeof AutomationEventStateSchema>
type RunAlert = MessageInitShape<typeof AutomationRunAlertSchema>

/** A moment of the tests, as the machine writes it. */
export const at = (iso: string) => timestampFromMs(Date.parse(iso))

export const agent = (title: string, provider = AgentProvider.CODEX) => ({ agentId: `agent-${title}`, provider, title, workspaceId: 'ws-agent' })

export const timeState = (init: EventState = {}, expression = 'weekdays 09:00'): EventState => ({ eventId: 'e-time', title: 'Weekdays at 09:00', kind: { case: 'time', value: { expression, timeZone: 'Asia/Seoul' } }, ...init })

export function checkState(init: EventState = {}, command = 'df -Pk /', intervalSeconds = 300): EventState {
  return { eventId: 'e-check', title: 'The disk is full', kind: { case: 'check', value: { commandStart: command, commandBytes: command.length, intervalSeconds } }, ...init }
}

export const runAlert = (kind: AutomationRunAlertKind, init: RunAlert = {}): RunAlert => ({ kind, runId: 'run-1', title: 'CI failed on main', agentIds: ['agent-run-1'], ...init })
export const failedRun = (init: RunAlert = {}): RunAlert => runAlert(AutomationRunAlertKind.FAILED, { text: 'The sign-in of Claude Code expired.', ...init })
export const waitingRun = (init: RunAlert = {}): RunAlert => runAlert(AutomationRunAlertKind.WAITS_FOR_USER, init)
export const blockingRun = (since: string, init: RunAlert = {}): RunAlert => runAlert(AutomationRunAlertKind.BLOCKS, { since: at(since), title: 'Weekdays at 09:00', ...init })

/** The values of an Automation that a test gives. A complete message is none, so that a test can add values to them. */
export type AutomationInit = Exclude<MessageInitShape<typeof AutomationSchema>, { $typeName: string }>

/** An active Automation of the user with one time. */
export function automation(init: AutomationInit = {}) {
  return create(AutomationSchema, {
    automationId: 'a-1',
    workspaceId: 'ws-1',
    revision: 3n,
    name: 'Watch payments-api',
    agentProvider: AgentProvider.CLAUDE_CODE,
    permissionPreset: PermissionPresetKind.SMART,
    events: [timeState()],
    ...init,
  })
}

export const known = (init: AutomationInit = {}, workerId = 'w-1'): KnownAutomation => ({ workerId, online: true, automation: automation(init) })

/** Let machines send their lists to the store of the app. A later call for the same machine replaces its list. */
export function sendAutomations(...automations: readonly KnownAutomation[]): void {
  for (const workerId of new Set(automations.map(each => each.workerId)))
    sendList(workerId, automations.filter(each => each.workerId === workerId))
}

/** Let one machine send its list, which can be empty. */
export function sendList(workerId: string, automations: readonly KnownAutomation[]): void {
  automationsStore.beginList(workerId)
  for (const each of automations)
    automationsStore.applyLevel(workerId, each.automation)
  automationsStore.completeList(workerId)
}

/** Forget every machine. The store is the one of the app, so a test calls this at its end. */
export function forgetAutomations(): void {
  automationsStore.keepWorkers(new Set())
}
