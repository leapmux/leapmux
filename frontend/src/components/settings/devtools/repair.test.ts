import { describe, expect, it } from 'vitest'
import { SetupCapabilityState, SetupNoteKind, SetupNoteSeverity } from '~/generated/proto/leapmux/v1/setup_pb'
import { setupHost } from '~/test-support/devtools'
import { issueCount, repairPlan } from './repair'

describe('repairPlan', () => {
  it('counts only issues and selects each enabled repair once', () => {
    const safe = {
      id: 'safe',
      severity: SetupNoteSeverity.WARNING,
      kind: SetupNoteKind.CLI_MISSING,
      canResolve: true,
    }
    const notes = Array.from({ length: 14 }, (_, i) => ({
      ...safe,
      id: String(i),
      kind: SetupNoteKind.SKILL_EDITED,
    }))
    const row = {
      route: 'w',
      workerId: 'w',
      label: 'Worker',
      online: true,
      loading: false,
      os: 'linux',
      status: setupHost('w', {
        terminal: {
          state: SetupCapabilityState.ON,
          notes: [
            safe,
            { ...safe, id: 'info', severity: SetupNoteSeverity.INFO },
            {
              ...safe,
              id: 'blocked',
              canResolve: false,
              severity: SetupNoteSeverity.ERROR,
            },
          ],
        },
        agents: {
          state: SetupCapabilityState.ON,
          notes: [...notes, notes[0]!],
        },
      }),
    }
    expect(issueCount()).toBe(0)
    expect(issueCount(row.status.terminal)).toBe(2)
    expect(repairPlan(row).notes).toHaveLength(15)
    expect(repairPlan(row).replacements).toHaveLength(14)
    expect(repairPlan(row, 'terminal').replacements).toHaveLength(0)
    for (const change of [
      { online: false },
      { workerId: 'other' },
      { loading: true },
      {
        status: setupHost('w'),
      },
    ]) {
      expect(repairPlan({
        ...row,
        ...change,
      }).notes).toHaveLength(0)
    }
  })
})
