import { describe, expect, it } from 'vitest'
import { PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { AutomationPauseReason } from '~/generated/proto/leapmux/v1/automation_pb'
import { at, automation, blockingRun, checkState, failedRun, timeState, waitingRun } from '~/test-support/automations'
import { automationState, eventStartText, modeText, nextStartLine, permissionWords } from './automationState'

const now = new Date(2026, 11, 24, 10, 12)
const local = (...parts: [number, number, number, number, number]) => at(new Date(...parts).toISOString())
const soon = checkState({ nextDueAt: local(2026, 11, 24, 10, 17) })
const monday = timeState({ nextDueAt: local(2026, 11, 28, 9, 0) })

describe('automationState', () => {
  const since = '2026-12-24T01:00:00Z'
  const paused = AutomationPauseReason.USER

  it('says the first notice that holds: offline, a question, a run that blocks, and a pause', () => {
    const all = automation({ runAlerts: [blockingRun(since), waitingRun({ runId: 'run-2' })], pauseReason: paused, events: [monday] })
    expect(automationState(all, false, now)).toEqual({ isNotice: true, kind: 'offline', text: 'Offline' })
    expect(automationState(all, true, now)).toEqual({ isNotice: true, kind: 'waits', text: 'Waits for you' })
    expect(automationState(automation({ runAlerts: [blockingRun(since)], pauseReason: paused }), true, now)).toEqual({ isNotice: true, kind: 'blocked', text: 'Blocked' })
    expect(automationState(automation({ pauseReason: paused, events: [monday] }), true, now)).toEqual({ isNotice: true, kind: 'paused', text: 'Paused' })
  })

  it('says "Blocked" at once, although the entry of Needs Attention comes after an hour', () => {
    expect(automationState(automation({ runAlerts: [blockingRun(now.toISOString())] }), true, now)?.text).toBe('Blocked')
  })

  it('says nothing about a run that failed, because Needs Attention has it', () => {
    expect(automationState(automation({ runAlerts: [failedRun()], events: [monday] }), true, now)).toEqual({ isNotice: false, kind: 'next', text: 'Mon, 09:00' })
  })

  it('says the first event that is due, and otherwise the number of the events', () => {
    expect(automationState(automation({ events: [monday, soon] }), true, now)?.text).toBe('10:17')
    expect(automationState(automation({ events: [timeState(), checkState()] }), true, now)).toEqual({ isNotice: false, kind: 'events', text: '2 events' })
    expect(automationState(automation({ events: [checkState()] }), true, now)?.text).toBe('1 event')
  })

  it('moves the next look of a check on when its time is over', () => {
    expect(automationState(automation({ events: [soon] }), true, new Date(2026, 11, 24, 10, 18))?.text).toBe('10:22')
  })

  it('says nothing before its machine sent it, except that the machine is offline', () => {
    expect(automationState(undefined, true, now)).toBeUndefined()
    expect(automationState(undefined, false, now)?.text).toBe('Offline')
  })
})

describe('nextStartLine', () => {
  it('gives the whole day of a time, and the hour of the next look', () => {
    expect(nextStartLine(automation({ events: [monday] }), now)).toBe('Next time: Monday, December 28, at 09:00')
    expect(nextStartLine(automation({ events: [monday, soon] }), now)).toBe('Next look: 10:17')
    expect(nextStartLine(automation({ events: [timeState()] }), now)).toBeUndefined()
  })
})

describe('eventStartText', () => {
  it('says what brings an event up', () => {
    expect(eventStartText(timeState({}, 'daily 02:30') as never)).toBe('Daily at 02:30')
    expect(eventStartText(checkState() as never)).toBe('Every 5 minutes')
    expect(eventStartText(checkState({}, 'x', 60) as never)).toBe('Every minute')
    expect(eventStartText({ kind: { case: undefined } })).toBe('')
  })
})

describe('permissionWords', () => {
  const words = (permissionPreset: PermissionPresetKind, permissionMode = '') => permissionWords({ permissionPreset, permissionMode })

  it('warns about Bypass, also when an agent wrote it as a mode', () => {
    expect(words(PermissionPresetKind.SMART)).toEqual({ text: 'Smart', isWarning: false })
    expect(words(PermissionPresetKind.BYPASS)).toEqual({ text: 'Bypass', isWarning: true })
    expect(words(PermissionPresetKind.UNSPECIFIED, 'bypassPermissions')).toEqual({ text: 'Bypass permissions', isWarning: true })
    expect(words(PermissionPresetKind.UNSPECIFIED, 'plan')).toEqual({ text: 'Plan', isWarning: false })
  })

  it('does not look like the default when only another option decides', () => {
    expect(words(PermissionPresetKind.UNSPECIFIED)).toEqual({ text: 'Other permissions', isWarning: true })
  })

  it('writes the ID of a mode as words', () => {
    expect(['acceptEdits', 'auto', 'read_only', 'dontAsk'].map(modeText)).toEqual(['Accept edits', 'Auto', 'Read only', 'Dont ask'])
  })
})
