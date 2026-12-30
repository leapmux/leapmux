import type { AttentionItem, AutomationAttentionItem, BuildAttentionQueueOptions } from './attentionQueue'
import type { ControlRequest } from '~/stores/control.store'
import type { AgentTab } from '~/stores/tab.types'
import type { AutomationInit } from '~/test-support/automations'
import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { AutomationNews, AutomationPauseReason, AutomationRunAlertKind } from '~/generated/proto/leapmux/v1/automation_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { TabAttentionKind } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { agent, at, blockingRun, checkState, failedRun, known, runAlert, timeState, waitingRun } from '~/test-support/automations'
import { fakeTitleOf, titledWorkspace } from '~/test-support/workspaceTitles'
import { buildAttentionQueue } from './attentionQueue'
import { automationDeadlines, pauseText } from './automationAttention'

const NOON = '2026-12-24T12:00:00Z'
const ms = (iso: string) => Date.parse(iso)
const run = (over: Partial<AgentTab> = {}): AgentTab => ({ type: TabType.AGENT, id: 'agent-run-1', title: 'run', workspaceId: 'ws-1', tileId: 'tile-1', position: '0', workerId: 'w-1', ...over })
const request = (agentId: string, receivedAt = ms('2026-12-24T11:54:00Z')) => ({ requestId: `r-${agentId}`, agentId, receivedAt, prompt: { kind: 'permission', permission: { title: 'Bash', options: [] } }, editorRole: 'none', payload: {} }) as unknown as ControlRequest

function queue({ asking = [], ...options }: Partial<BuildAttentionQueueOptions> & { asking?: string[] }) {
  return buildAttentionQueue({
    workspaces: [titledWorkspace('ws-1', 'Watch payments-api')],
    titleOf: fakeTitleOf,
    isWorkspaceArchived: () => false,
    getTabsForWorkspace: () => [],
    getControlRequests: id => asking.includes(id) ? [request(id)] : [],
    repoGitStore: createRepoGitStore(),
    now: ms(NOON),
    ...options,
  })
}
const own = (items: AttentionItem[]) => items.filter((item): item is AutomationAttentionItem => item.kind === 'automation')
const words = (items: AttentionItem[]) => own(items).map(({ reasonLabel, subtitle }) => `${reasonLabel} · ${subtitle}`)
const entries = (automation: AutomationInit) => words(queue({ automations: [known(automation)] }))

describe('the entries of an Automation', () => {
  it('stand below the prompts and the questions, each kind in its place', () => {
    const everything = known({
      runAlerts: [waitingRun(), blockingRun('2026-12-24T10:00:00Z', { runId: 'run-2' }), failedRun({ runId: 'run-3' })],
      condition: { failingSince: at('2026-12-24T11:00:00Z'), eventTitle: 'Weekdays at 09:00' },
      events: [checkState({ failingSince: at('2026-12-24T11:00:00Z') }), checkState({ eventId: 'e-2', title: 'CI failed on main', pausedSince: at('2026-12-24T11:00:00Z') })],
      pauseReason: AutomationPauseReason.RUNS_FAILED,
      news: AutomationNews.CREATED,
      createdBy: agent('PKCE verifier'),
    })
    const items = queue({
      automations: [everything],
      asking: ['prompt'],
      getTabsForWorkspace: () => [
        run({ id: 'ready', attentionSeq: 1n, attentionKind: TabAttentionKind.COMPLETED, attentionOccurredAtMs: BigInt(ms(NOON)) }),
        run({ id: 'error', attentionSeq: 1n, attentionKind: TabAttentionKind.ERROR, attentionOccurredAtMs: BigInt(ms(NOON)) }),
        run({ id: 'prompt' }),
      ],
      memoryQuestions: [{ view: { requestId: 'q' }, request: {}, title: 'Entry', reason: 'Codex wants to add', place: 'You', askedAt: 1 } as never],
    })
    expect(items.map(item => item.kind === 'automation' ? item.subject.kind : `${item.kind} ${item.tier}`)).toEqual([
      'tab action',
      'memory question',
      'waits',
      'ended',
      'blocks',
      'condition',
      'check',
      'problem',
      'paused',
      'news',
      'tab error',
      'tab ready',
    ])
    expect(new Set(items.map(({ key }) => key)).size, 'each entry has a key of its own').toBe(items.length)
  })

  it('show the oldest question first, and the newest problem first', () => {
    const asked = (id: string, time: string) => known({ automationId: id, name: id, runAlerts: [waitingRun({ since: at(time) })], events: [checkState({ failingSince: at(time) })] })
    const items = own(queue({ automations: [asked('late', '2026-12-24T11:50:00Z'), asked('early', '2026-12-24T11:00:00Z')] }))
    expect(items.map(({ title, subject }) => `${subject.kind} ${title}`)).toEqual(['waits early', 'waits late', 'check late', 'check early'])
  })

  it('have no tab, so an archived workspace hides none, and nothing shows without a reason', () => {
    expect(words(queue({ automations: [known({ news: AutomationNews.CREATED, createdBy: agent('PKCE verifier') })], isWorkspaceArchived: () => true }))).toEqual(['New Automation · by PKCE verifier'])
    expect(entries({ condition: { commandStart: 'x', commandBytes: 1 } })).toEqual([])
  })
})

describe('a pause', () => {
  it('has an entry only when nobody asked for it', () => {
    const { AGENT, ROLE_DELETED, RUNS_FAILED, USER, WORKSPACE_ARCHIVED, WORKSPACE_DELETED } = AutomationPauseReason
    const paused = (pauseReason: AutomationPauseReason) => entries({ pauseReason })
    // The news of an agent say that it paused the Automation.
    expect([USER, AGENT, WORKSPACE_ARCHIVED].map(paused)).toEqual([[], [], []])
    expect([WORKSPACE_DELETED, ROLE_DELETED, RUNS_FAILED].map(paused)).toEqual([
      ['Its workspace was deleted · Paused'],
      ['Its role was deleted · Paused'],
      ['3 runs failed · Paused'],
    ])
  })

  it('says which agent made it, until the user dismisses the entry', () => {
    const { AGENT, RUNS_FAILED, USER } = AutomationPauseReason
    const by = { news: AutomationNews.CHANGED, newsBy: agent('PKCE\u202E verifier') }
    const said = (init: AutomationInit) => pauseText(known(init).automation)
    expect(said({ pauseReason: AGENT, ...by })).toBe('Paused by PKCE\\u{202e} verifier')
    expect(said({ pauseReason: AGENT, news: AutomationNews.CHANGED, newsBy: agent('', AgentProvider.CLAUDE_CODE) })).toBe('Paused by Claude Code')
    expect(said({ pauseReason: AGENT })).toBe('Paused by an agent')
    expect([USER, RUNS_FAILED].map(pauseReason => said({ pauseReason, ...by }))).toEqual(['Paused', 'Paused'])
  })
})

describe('the news', () => {
  const by = agent('PKCE verifier')

  it('say what an agent did, and which Automation is behind a new one', () => {
    expect(entries({ news: AutomationNews.CHANGED, newsBy: by })).toEqual(['Changed Automation · by PKCE verifier'])
    expect(entries({ news: AutomationNews.CREATED, createdBy: by, ancestors: [{ automationId: 'x', name: 'Oldest' }, { automationId: 'y', name: 'Weekly CI review' }] })).toEqual(['New Automation · by a run of Weekly CI review'])
    // Its creator does not have to be the agent that changed it.
    expect(entries({ news: AutomationNews.CHANGED, newsBy: by, ancestors: [{ automationId: 'y', name: 'Weekly CI review' }] })).toEqual(['Changed Automation · by PKCE verifier'])
  })

  it('are the only entry of a deleted Automation, and nobody can hide it for some time', () => {
    const items = own(queue({ automations: [known({ news: AutomationNews.DELETED, newsBy: by, pauseReason: AutomationPauseReason.RUNS_FAILED })] }))
    expect(items.map(({ reasonLabel, canSnooze, dismissable }) => [reasonLabel, canSnooze, dismissable])).toEqual([['Deleted Automation', false, true]])
  })
})

describe('a snooze', () => {
  it('hides only its own entry, and only until its time', () => {
    const automation = {
      events: [checkState({ failingSince: at('2026-12-24T11:00:00Z') }), checkState({ eventId: 'e-2', title: 'CI failed on main', pausedSince: at('2026-12-24T11:00:00Z') })],
      news: AutomationNews.CHANGED,
      newsBy: agent('PKCE verifier'),
      snoozes: [{ entry: 'check/e-check', until: at('2026-12-24T12:30:00Z') }, { entry: 'news', until: at('2026-12-24T11:59:00Z') }],
    }
    expect(entries(automation)).toEqual(['3 runs did not solve it · CI failed on main', 'Changed Automation · by PKCE verifier'])
    expect(words(queue({ automations: [known(automation)], now: ms('2026-12-24T12:30:00Z') }))).toHaveLength(3)
  })

  it('shows another run again', () => {
    const until = at('2026-12-24T18:00:00Z')
    const two = [failedRun({ runId: 'run-9' }), failedRun({ runId: 'run-1' })]
    expect(entries({ runAlerts: two, snoozes: [{ entry: 'run/run-1', until }] })).toHaveLength(1)
    expect(entries({ runAlerts: two, snoozes: [{ entry: 'run/run-9', until }] }), 'one entry stands for all of them').toHaveLength(0)
  })

  it('gives the moments at which an entry comes back without a message of the machine', () => {
    const { automation } = known({ snoozes: [{ entry: 'news', until: at('2026-12-24T12:30:00Z') }], runAlerts: [failedRun(), blockingRun('2026-12-24T11:30:00Z')] })
    expect(automationDeadlines(automation)).toEqual([ms('2026-12-24T12:30:00Z'), ms('2026-12-24T12:30:00Z')])
  })
})

describe('a run that waits', () => {
  const shows = (tab: Partial<AgentTab> | undefined, options: Partial<BuildAttentionQueueOptions> = {}) => {
    const items = queue({
      automations: [known({ runAlerts: [waitingRun()] })],
      asking: ['agent-run-1'],
      getTabsForWorkspace: () => tab ? [run(tab)] : [],
      ...options,
    })
    return { automation: own(items).length === 1, tab: items.some(item => item.kind === 'tab') }
  }
  const until = BigInt(ms('2026-12-24T18:00:00Z'))

  it('has an entry of the Automation only while no tab shows the question', () => {
    expect(shows({}), 'an ordinary tab').toEqual({ automation: false, tab: true })
    expect(shows({ attentionMode: TabAttentionMode.DELEGATED }), 'a parent that works').toEqual({ automation: true, tab: false })
    expect(shows({ attentionMode: TabAttentionMode.DELEGATED }, { isDelegatedFailOpen: () => true }), 'a parent that stopped').toEqual({ automation: false, tab: true })
    expect(shows({ attentionMode: TabAttentionMode.MUTED })).toEqual({ automation: true, tab: false })
    // The user saw the entry of the tab, and gets no second one.
    expect(shows({ attentionSnoozedUntilMs: until }), 'a snooze by the user').toEqual({ automation: false, tab: false })
    expect(shows({ attentionSnoozedUntilMs: until, attentionSnoozedByAgent: true }), 'a snooze by an agent').toEqual({ automation: true, tab: false })
    expect(shows({ attentionSnoozedUntilMs: 1n, attentionSnoozedByAgent: true }), 'a snooze that is over').toEqual({ automation: false, tab: true })
  })

  it('has one for a question without a tab, and for one at the start of a program', () => {
    expect(shows(undefined), 'a subagent without a tab').toEqual({ automation: true, tab: false })
    expect(shows({}, { asking: [] } as never), 'no tab shows the question of a start').toEqual({ automation: true, tab: false })
    expect(shows({}, { isWorkspaceArchived: () => true }), 'the tab stands in the archive').toEqual({ automation: true, tab: false })
  })

  it('finds a subagent with a tab of its own, also below a muted agent', () => {
    const waits = [waitingRun({ agentIds: ['child'] })]
    const of = (child: Partial<AgentTab>) => queue({ automations: [known({ runAlerts: waits })], asking: ['child'], getTabsForWorkspace: () => [run({ attentionMode: TabAttentionMode.MUTED }), run({ id: 'child', parentAgentId: 'agent-run-1', ...child })] })
    expect(own(of({}))).toEqual([])
    expect(own(of({ attentionMode: TabAttentionMode.MUTED }))).toHaveLength(1)
  })

  it('has none when one of two asking agents shows its question', () => {
    expect(own(queue({
      automations: [known({ runAlerts: [waitingRun({ agentIds: ['a', 'b'] })] })],
      asking: ['a', 'b'],
      getTabsForWorkspace: () => [run({ id: 'a', attentionMode: TabAttentionMode.MUTED }), run({ id: 'b' })],
    }))).toEqual([])
  })

  it('has the time of its oldest question when the machine does not give one', () => {
    const [item] = own(queue({ automations: [known({ runAlerts: [waitingRun({ agentIds: ['x', 'agent-run-1'] })] })], asking: ['agent-run-1'] }))
    expect(item).toMatchObject({ reasonLabel: 'Waits for you', subtitle: 'CI failed on main', entry: 'run/run-1', timestamp: ms('2026-12-24T11:54:00Z'), dismissable: false })
    expect(own(queue({ automations: [known({ runAlerts: [waitingRun()] })] }))[0]!.timestamp).toBe(0)
  })
})

describe('a run that failed or reached its limit', () => {
  it.each<[string, Partial<AgentTab> | undefined]>([
    ['an ordinary tab', {}],
    ['a muted tab', { attentionMode: TabAttentionMode.MUTED }],
    ['a delegated tab', { attentionMode: TabAttentionMode.DELEGATED }],
    ['no tab', undefined],
  ])('has one entry at the Automation, and none at the tab, with %s', (_, tab) => {
    const items = queue({ automations: [known({ runAlerts: [failedRun()] })], getTabsForWorkspace: () => tab ? [run(tab)] : [] })
    expect(items).toHaveLength(1)
    expect(own(items)[0]!.subject).toMatchObject({ kind: 'ended', hasTab: tab !== undefined })
  })

  it('shows the newest one with the number of the others', () => {
    const [item, ...others] = own(queue({ automations: [known({ runAlerts: [failedRun({ runId: 'run-3', title: 'Third' }), runAlert(AutomationRunAlertKind.TIME_LIMIT, { runId: 'run-2' }), failedRun({ runId: 'run-1' })] })] }))
    expect(others).toEqual([])
    expect(item).toMatchObject({ reasonLabel: 'A run failed', subtitle: 'Third', entry: 'run/run-3', dismissable: true, subject: { others: 2, isTimeLimit: false } })
  })

  it('says how long the limit was', () => {
    expect(entries({ runAlerts: [runAlert(AutomationRunAlertKind.TIME_LIMIT, { title: '02:30', text: 'Stopped after 2 hours.' })] })).toEqual(['Stopped after 2 hours · 02:30'])
    expect(entries({ runAlerts: [runAlert(AutomationRunAlertKind.TIME_LIMIT, { title: '02:30' })] })).toEqual(['Stopped at its time limit · 02:30'])
  })
})

describe('a run that blocks', () => {
  it('has an entry only after an hour', () => {
    const since = (iso: string) => entries({ runAlerts: [blockingRun(iso)] })
    expect(since('2026-12-24T11:01:00Z')).toEqual([])
    expect(since('2026-12-24T11:00:00Z')).toEqual(['Blocked · Weekdays at 09:00'])
    expect(since('2026-12-24T10:59:00Z')).toEqual(['Blocked · Weekdays at 09:00'])
  })
})

describe('the texts', () => {
  it('show each hidden character of a name and a title', () => {
    const [item] = own(queue({ automations: [known({ name: 'Disk\u202Espace', events: [timeState(), checkState({ title: 'a\u200Bb', failingSince: at('2026-12-24T11:00:00Z') })] })] }))
    expect([item!.title, item!.subtitle]).toEqual(['Disk\\u{202e}space', 'a\\u{200b}b'])
  })
})
