import type { Locator, Page } from '@playwright/test'
import type { AgentInfo } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import type { MockModelRequestRecord, MockModelStep } from './mockModelScript'
import type { ModelScript } from './modelScriptFixture'
import type { InterruptTurnOptions, NativeResumeEvidence } from './nativeLifecycle'
import type { NativeResumeIdentity, NativeResumeTexts } from './nativeResume'
import type { ManagedNativeScenarioContext } from './nativeScenario'
import type { NativeStartupWrapper } from './nativeStartupWrapper'
import type { NativeWorker } from './nativeWorker'
import type { ProviderAgent } from './workspace'
import { Buffer } from 'node:buffer'
import { spawn } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { basename, dirname, join, resolve } from 'node:path'
import process from 'node:process'
import { create } from '@bufbuild/protobuf'
import { afterEach, beforeEach, describe, expect, expectTypeOf, it, vi } from 'vitest'
import { INTERRUPTION_MARKER } from '../../../src/components/chat/assembledMessage'
import { AgentInfoSchema, AgentProvider, AgentStatus } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions } from '../agentSettings'
import { textChunks } from './mockModelScript'
import { exerciseAgentStartup, exerciseInterruptedPartialAnswer, exerciseInterruptTurn, exerciseSessionResume, heldToolScript, interruptedToolTotals } from './nativeLifecycle'
import { stopProcess } from './process'
import { gitRepositoryWorkingDir } from './providerWorkingDir'
import { gitTopLevel } from './worktree'

const resume = vi.hoisted(() => ({
  events: [] as string[],
  userRows: [] as string[],
  assistantRows: [] as string[],
  /** The texts of the visible message contents, whatever their role. */
  contentRows: [] as string[],
  /** The screen-reader texts of the counts in the visible thinking indicator, such as "8 tokens". */
  progressCounts: [] as string[],
  priorSessionId: '1df17a24-50da-4090-a7e9-87b38feec450',
  send: vi.fn<(context: ManagedNativeScenarioContext, prompt: string, answer: string) => Promise<MockModelRequestRecord>>(),
  current: vi.fn<(context: ManagedNativeScenarioContext) => Promise<AgentInfo>>(),
  open: vi.fn<typeof import('./api').openAgentViaAPI>(),
  /** The close that waits for the Worker. The scenario must close the original agent through it. */
  close: vi.fn<(context: Pick<ManagedNativeScenarioContext, 'leapmuxServer'>, agentId: string) => Promise<void>>(),
  /** The bare close, which waits for nothing. The scenario must not call it. */
  closeWithoutWait: vi.fn<() => Promise<{ failureMessage: string, failureDetail: string }>>(),
  directory: vi.fn<(prefix: string) => string>(),
  picker: vi.fn<(page: Page, options: { provider: AgentProvider, workingDir: string, sessionId: string }) => Promise<void>>(),
  readRows: vi.fn<(context: Pick<ManagedNativeScenarioContext, 'leapmuxServer'>, agentId: string, texts: Pick<NativeResumeTexts, 'originalPrompt' | 'originalAnswer'>) => Promise<{ answerRows: number, userSequence: bigint }>>(),
  reopen: vi.fn<(context: Pick<ManagedNativeScenarioContext, 'page' | 'leapmuxServer'>, stored: NativeResumeIdentity, earlierAgentIds: readonly string[]) => Promise<AgentInfo>>(),
  conversation: vi.fn<(context: Pick<ManagedNativeScenarioContext, 'page' | 'leapmuxServer'>, agentId: string, texts: Pick<NativeResumeTexts, 'originalPrompt' | 'originalAnswer' | 'resumedAnswer'>, originalAnswerRows: number) => Promise<void>>(),
  startupWorker: vi.fn<typeof import('./nativeStartupWorker').withNativeStartupWorker>(),
}))

vi.mock('./api', async importOriginal => ({
  ...await importOriginal<typeof import('./api')>(),
  openAgentViaAPI: resume.open,
}))
vi.mock('./nativeConversation', async importOriginal => ({
  ...await importOriginal<typeof import('./nativeConversation')>(),
  sendNativeAnswer: resume.send,
}))
vi.mock('./nativeScenario', async importOriginal => ({
  ...await importOriginal<typeof import('./nativeScenario')>(),
  currentNativeAgent: resume.current,
}))
// nativeResume.test.ts proves each proof. This file proves where the resume scenario calls them.
vi.mock('./nativeResume', async importOriginal => ({
  ...await importOriginal<typeof import('./nativeResume')>(),
  readOriginalConversationRows: resume.readRows,
  expectReopenedNativeAgent: resume.reopen,
  expectResumedConversation: resume.conversation,
  reopenFromSessionPicker: resume.picker,
}))
vi.mock('./runDirectory', async importOriginal => ({
  ...await importOriginal<typeof import('./runDirectory')>(),
  createTestDirectory: resume.directory,
}))
// The controlled startup Worker is a real process. This file proves only where the startup scenario opens its agent.
vi.mock('./nativeStartupWorker', async importOriginal => ({
  ...await importOriginal<typeof import('./nativeStartupWorker')>(),
  withNativeStartupWorker: resume.startupWorker,
}))
vi.mock('./workerTabs', async importOriginal => ({
  ...await importOriginal<typeof import('./workerTabs')>(),
  closeAgentViaAPI: resume.closeWithoutWait,
  closeNativeAgentAndWait: resume.close,
}))

function control(label: string): Locator {
  // The fixture supplies only the browser methods that the real helper calls.
  return Object.assign({} as Locator, {
    resumeProbe: 'control',
    label,
    click: async () => { resume.events.push(`click:${label}`) },
    getByTestId: (id: string) => control(id),
    getByRole: (role: string, options?: { name?: string }) => control(options?.name ?? role),
  })
}

type RowKind = 'user' | 'assistant' | 'content'

/** The fake rows of one kind that hold every text of `texts`. Each `filter` adds one text, as a locator filter does. */
function rows(kind: RowKind, texts: readonly string[] = []) {
  const source = { user: resume.userRows, assistant: resume.assistantRows, content: resume.contentRows }[kind]
  const matching = () => source.filter(text => texts.every(part => text.includes(part))).length
  return {
    resumeProbe: 'rows',
    kind,
    readCount: matching,
    // The helper counts the pre-close answer bubbles through the locator's own count.
    count: async () => matching(),
    allTextContents: async () => source.filter(text => texts.every(part => text.includes(part))),
    evaluateAll: async <T>(fn: (elements: Element[]) => T) => fn(
      source
        .filter(text => texts.every(part => text.includes(part)))
        .map(text => ({
          nodeType: 1,
          tagName: 'DIV',
          namespaceURI: 'http://www.w3.org/1999/xhtml',
          shadowRoot: null,
          childNodes: [
            { nodeType: 3, textContent: text },
          ],
        }) as unknown as Element),
    ),
    filter: ({ hasText }: { hasText: string }) => rows(kind, [...texts, hasText]),
  }
}

vi.mock('./chatBubbleCount', () => ({
  countChatBubbles: async (_page: Page, role: string, text: string) => {
    resume.events.push(`count:${role}`)
    return rows(role === 'user'
      ? 'user'
      : 'assistant').filter({ hasText: text }).count()
  },
}))

vi.mock('./ui', async importOriginal => ({
  ...await importOriginal<typeof import('./ui')>(),
  assistantBubbles: () => rows('assistant'),
  userBubbles: () => rows('user'),
  messageContents: () => rows('content'),
  tabById: (_page: Page, id: string) => control(id),
  interruptButton: () => control('interrupt-button'),
  sendMessage: async (_page: Page, text: string) => {
    resume.events.push(`send:${text}`)
  },
  waitForAgentIdle: async () => {
    resume.events.push('idle')
  },
}))

vi.mock('@playwright/test', async importOriginal => ({
  ...await importOriginal<typeof import('@playwright/test')>(),
  expect: Object.assign((value: unknown, message?: string) => {
    if (typeof value === 'object' && value !== null && 'resumeProbe' in value) {
      if (value.resumeProbe === 'control' && 'label' in value && typeof value.label === 'string') {
        const label = value.label
        return {
          toBeVisible: async () => {
            resume.events.push(`visible:${label}`)
          },
        }
      }
      if (value.resumeProbe === 'rows' && 'kind' in value && typeof value.kind === 'string'
        && 'readCount' in value && typeof value.readCount === 'function') {
        const kind = value.kind
        const readCount = value.readCount
        return {
          toHaveCount: async (expected: number) => {
            resume.events.push(`count:${kind}`)
            expect(readCount(), message).toBe(expected)
          },
        }
      }
      throw new Error('The resume fixture received an unsupported browser assertion.')
    }
    if (value === resume.priorSessionId) {
      return {
        not: {
          toBe: (expected: unknown) => {
            resume.events.push('assert:original-session')
            expect(value).not.toBe(expected)
          },
        },
        toBe: (expected: unknown) => {
          resume.events.push('assert:resumed-session')
          expect(value).toBe(expected)
        },
      }
    }
    return expect(value, message)
  }, {
    // One read, because each fake states its final value at once.
    poll: (read: () => unknown, options?: { message?: string }) => ({
      toBe: async (expected: unknown) => {
        resume.events.push('poll')
        expect(await read(), options?.message).toBe(expected)
      },
    }),
  }),
}))

type ResumePhase = NativeResumeEvidence['phase']

function options(observe?: (evidence: NativeResumeEvidence) => Promise<void>) {
  return {
    prepare: async () => { resume.events.push('prepare') },
    ...(observe
      ? { resumeEvidence: observe }
      : {}),
  }
}

function deferred() {
  let resolve!: () => void
  const promise = new Promise<void>((complete) => {
    resolve = complete
  })
  return { promise, resolve }
}

/** How a Codex agent opens in these tests: in a fresh directory of the run, which `createTestDirectory` creates. */
const CODEX: ProviderAgent = { provider: AgentProvider.CODEX, prefix: 'codex-e2e' }

/** The directory where a test that creates real directories keeps them. Each such test removes its own. */
const SCRATCH_ROOT = resolve(process.cwd(), '../.tmp')

/** Make a private run directory, and register it for removal after the test. */
function scratchRun(directories: string[], prefix: string): string {
  mkdirSync(SCRATCH_ROOT, { recursive: true })
  const directory = mkdtempSync(join(SCRATCH_ROOT, prefix))
  directories.push(directory)
  return directory
}

/** The root of the git work tree around `directory`, as git reports it. */
function scenario(providerAgent: ProviderAgent = CODEX) {
  const prior = create(AgentInfoSchema, {
    id: 'original-worker-agent',
    workerId: 'resume-unit-worker',
    status: AgentStatus.ACTIVE,
    agentProvider: AgentProvider.CODEX,
    agentSessionId: resume.priorSessionId,
    workingDir: '/controlled/native-resume-project',
  })
  const keeper = create(AgentInfoSchema, { ...prior, id: 'keeper-worker-agent', agentSessionId: '91a4ca8d-77a3-4a0f-ab4f-ae770ed92187' })
  const reopened = create(AgentInfoSchema, { ...prior, id: 'reopened-worker-agent' })
  const page = Object.assign({} as Page, {
    getByRole: (role: string) => control(role),
    getByTestId: (id: string) => control(id),
  })
  const context: ManagedNativeScenarioContext = {
    page,
    provider: AgentProvider.CODEX,
    providerAgent,
    workspaceId: 'resume-unit-workspace',
    leapmuxServer: { hubUrl: 'http://unused.invalid', adminToken: 'controlled-token', workerId: prior.workerId },
    get modelScript(): ModelScript { throw new Error('The resume unit fixture must not access a model.') },
  }
  const originalRequest: MockModelRequestRecord = {
    protocol: 'openai-responses',
    path: '/v1/responses',
    body: { turn: 'original' },
  }
  const resumedRequest: MockModelRequestRecord = {
    protocol: 'openai-responses',
    path: '/v1/responses',
    body: { turn: 'resumed', zero: 0, enabled: false },
  }
  resume.send.mockImplementationOnce(async (_context, prompt, answer) => {
    resume.events.push('answer:original')
    resume.userRows.push(prompt)
    resume.assistantRows.push(answer)
    return originalRequest
  }).mockImplementationOnce(async () => {
    resume.events.push('answer:resumed')
    return resumedRequest
  })
  for (const [phase, agent] of [
    ['original', prior],
    ['keeper', keeper],
    ['resumed', reopened],
  ] as const) {
    resume.current.mockImplementationOnce(async () => {
      resume.events.push(`agent:${phase}`)
      return agent
    })
  }
  resume.open.mockImplementation(async () => {
    resume.events.push('keeper:create')
    return keeper.id
  })
  resume.close.mockImplementation(async (closeContext, agentId) => {
    expect(closeContext).toBe(context)
    expect(agentId).toBe(prior.id)
    resume.events.push('original:close')
  })
  resume.closeWithoutWait.mockImplementation(async () => {
    resume.events.push('original:close-without-wait')
    return { failureMessage: '', failureDetail: '' }
  })
  resume.directory.mockImplementation((prefix) => {
    resume.events.push('keeper:directory')
    return `/controlled/${prefix}`
  })
  resume.picker.mockImplementation(async (pickerPage, pickerOptions) => {
    expect(pickerPage).toBe(page)
    expect(pickerOptions).toEqual({ provider: AgentProvider.CODEX, workingDir: prior.workingDir, sessionId: prior.resumeHandle || prior.agentSessionId })
    resume.events.push('picker:reopen')
  })
  resume.readRows.mockImplementation(async (rowContext, agentId, texts) => {
    expect(rowContext).toBe(context)
    expect(agentId).toBe(prior.id)
    expect(resume.assistantRows).toContain(texts.originalAnswer)
    resume.events.push('rows:original-answer')
    return { answerRows: 1, userSequence: 1n }
  })
  resume.reopen.mockImplementation(async (reopenContext, stored, earlierAgentIds) => {
    expect(reopenContext).toBe(context)
    expect(stored).toBe(prior)
    expect(earlierAgentIds).toEqual([prior.id, keeper.id])
    resume.events.push('verdict:reopened')
    return reopened
  })
  resume.conversation.mockImplementation(async (proofContext, agentId, _texts, originalAnswerRows) => {
    expect(proofContext).toBe(context)
    expect(agentId).toBe(reopened.id)
    expect(originalAnswerRows).toBe(1)
    resume.events.push('conversation:resumed')
  })
  return {
    context,
    prior,
    keeper,
    resumedRequest,
    reopened,
  }
}

async function holdEvidence(phase: ResumePhase) {
  const fixture = scenario()
  const entered = deferred()
  const release = deferred()
  const observations: NativeResumeEvidence[] = []
  const pending = exerciseSessionResume(fixture.context, options(async (evidence) => {
    observations.push(evidence)
    if (evidence.phase === phase) {
      resume.events.push(`evidence:${phase}`)
      entered.resolve()
      await release.promise
    }
  }))
  const settled = pending.then(() => 'finished' as const, error => ({ error }))
  try {
    const first = await Promise.race([
      entered.promise.then(() => 'entered' as const),
      settled,
    ])
    expect(first).toBe('entered')
    return {
      fixture,
      observations,
      pending,
      release,
    }
  }
  catch (error) {
    release.resolve()
    await settled
    throw error
  }
}

describe('exerciseSessionResume', () => {
  const directories: string[] = []

  beforeEach(() => {
    vi.resetAllMocks()
    resume.events.length = 0
    resume.userRows.length = 0
    resume.assistantRows.length = 0
  })

  afterEach(() => {
    for (const directory of directories.splice(0))
      rmSync(directory, { recursive: true, force: true })
  })

  it('opens the keeper with the pinned settings in a fresh directory of the run for a provider with no rule', async () => {
    const { context } = scenario()
    await exerciseSessionResume(context, options())
    expect(resume.directory).toHaveBeenCalledExactlyOnceWith('native-resume-keeper-')
    expect(resume.open).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ hubUrl: 'http://unused.invalid', adminToken: 'controlled-token', workerId: 'resume-unit-worker' }), 'resume-unit-workspace', '/controlled/native-resume-keeper-', {
      ...agentOpenOptions(AgentProvider.CODEX),
      title: 'Native resume keeper',
    })
  })

  it('selects a mutable native handle and checks the original session ID after reopening', async () => {
    const { context, prior } = scenario()
    prior.resumeHandle = '/controlled/original.jsonl'
    await exerciseSessionResume(context, options())
    expect(resume.picker).toHaveBeenCalledWith(context.page, expect.objectContaining({ sessionId: '/controlled/original.jsonl' }))
    expect(prior.agentSessionId).toBe(resume.priorSessionId)
  })

  it('requires the native checkpoint before it closes the original agent', async () => {
    const { context, prior } = scenario()
    const checkpoint = vi.fn(async () => {
      resume.events.push('checkpoint')
    })
    Object.assign(context, { waitForNativeCheckpoint: checkpoint })
    await exerciseSessionResume(context, options())
    expect(checkpoint).toHaveBeenCalledExactlyOnceWith(prior.agentSessionId)
    expect(resume.events.indexOf('checkpoint')).toBeLessThan(resume.events.indexOf('original:close'))
  })

  it('does not create a keeper or close the original after a checkpoint failure', async () => {
    const { context } = scenario()
    const failure = new Error('The native checkpoint did not reach disk.')
    Object.assign(context, {
      waitForNativeCheckpoint: async () => {
        throw failure
      },
    })
    await expect(exerciseSessionResume(context, options())).rejects.toBe(failure)
    expect(resume.open).not.toHaveBeenCalled()
    expect(resume.close).not.toHaveBeenCalled()
  })

  it('opens the keeper of a provider with a git rule in the root of a git repository of its own', async () => {
    const run = scratchRun(directories, 'native-resume-keeper-rule-')
    const { context } = scenario({ ...CODEX, workingDir: gitRepositoryWorkingDir })
    resume.directory.mockImplementation(prefix => mkdtempSync(join(run, prefix)))
    await exerciseSessionResume(context, options())
    const keeperDir = resume.open.mock.calls[0]?.[2]
    if (keeperDir === undefined)
      throw new Error('The keeper opened in no stated directory.')
    expect(basename(dirname(keeperDir))).toMatch(/^native-resume-keeper-/)
    // The run directory sits inside the LeapMux checkout, so a plain directory there reports the checkout as its top.
    expect(gitTopLevel(keeperDir)).toBe(realpathSync(keeperDir))
  })

  it('keeps the existing operation sequence when evidence is absent', async () => {
    const { context, resumedRequest } = scenario()
    expect((await exerciseSessionResume(context, options())).request).toBe(resumedRequest)
    expect(resume.events).toEqual([
      'prepare',
      'answer:original',
      'agent:original',
      'assert:original-session',
      'rows:original-answer',
      'count:agent',
      'keeper:directory',
      'keeper:create',
      'original:close',
      'click:keeper-worker-agent',
      'agent:keeper',
      'picker:reopen',
      'verdict:reopened',
      'count:user',
      'count:agent',
      'answer:resumed',
      'agent:resumed',
      'assert:resumed-session',
      'conversation:resumed',
    ])
    expect(resume.send).toHaveBeenCalledTimes(2)
    expect(resume.current).toHaveBeenCalledTimes(3)
    expect(resume.open).toHaveBeenCalledTimes(1)
    expect(resume.close).toHaveBeenCalledTimes(1)
    expect(resume.closeWithoutWait).not.toHaveBeenCalled()
    expect(resume.readRows).toHaveBeenCalledTimes(1)
    expect(resume.picker).toHaveBeenCalledTimes(1)
    expect(resume.reopen).toHaveBeenCalledTimes(1)
    expect(resume.conversation).toHaveBeenCalledTimes(1)
  })

  it.each(['', 'relative/native-resume-project'])('refuses the stored directory %j before it opens the keeper or closes the original agent', async (workingDir) => {
    const { context, prior } = scenario()
    prior.workingDir = workingDir
    await expect(exerciseSessionResume(context, options())).rejects.toThrow(`must be an absolute path, not ${JSON.stringify(workingDir)}`)
    expect(resume.open).not.toHaveBeenCalled()
    expect(resume.close).not.toHaveBeenCalled()
    expect(resume.picker).not.toHaveBeenCalled()
  })

  it('fails before the reopen when the Worker refuses the close of the original agent', async () => {
    const { context } = scenario()
    const refused = new Error('The Worker refused to close agent original-worker-agent: no message (database is locked)')
    resume.close.mockRejectedValue(refused)
    // The bare close states the refusal in its detail alone, which a check of the message misses.
    resume.closeWithoutWait.mockResolvedValue({ failureMessage: '', failureDetail: 'database is locked' })
    await expect(exerciseSessionResume(context, options())).rejects.toBe(refused)
    expect(resume.picker).not.toHaveBeenCalled()
    expect(resume.reopen).not.toHaveBeenCalled()
  })

  it('returns the request of the original turn beside the resumed request', async () => {
    const { context, resumedRequest } = scenario()
    const result = await exerciseSessionResume(context, options())
    expect(result.originalRequest).toEqual({
      protocol: 'openai-responses',
      path: '/v1/responses',
      body: { turn: 'original' },
    })
    expect(result.request).toBe(resumedRequest)
  })

  it('returns one set of marked texts with the actual resumed request', async () => {
    const { context, resumedRequest } = scenario()
    const result = await exerciseSessionResume(context, options())
    expect(result.marker).toMatch(/^[a-f0-9]{32}$/)
    expect(result.request).toBe(resumedRequest)
    expect(result.originalPrompt).toContain(`RESUMEPROMPT${result.marker}`)
    expect(result.originalAnswer).toBe(`RESUMEANSWER${result.marker}`)
    expect(result.resumedPrompt).toContain(`RESUMEDPROMPT${result.marker}`)
    expect(result.resumedAnswer).toBe(`RESUMEDNEWANSWER${result.marker}`)
    expect(resume.send.mock.calls.map(([, prompt, answer]) => [prompt, answer])).toEqual([
      [result.originalPrompt, result.originalAnswer],
      [result.resumedPrompt, result.resumedAnswer],
    ])
    const texts: NativeResumeTexts = {
      marker: result.marker,
      originalPrompt: result.originalPrompt,
      originalAnswer: result.originalAnswer,
      resumedPrompt: result.resumedPrompt,
      resumedAnswer: result.resumedAnswer,
    }
    expect(resume.readRows.mock.calls[0]?.[2]).toEqual(texts)
    expect(resume.conversation.mock.calls[0]?.[2]).toEqual(texts)
  })

  it('fails with the Worker startup error and sends no resumed input', async () => {
    const { context } = scenario()
    const observations: ResumePhase[] = []
    const failure = new Error('The Worker failed to start the resumed native session: -32603 No previous sessions found')
    resume.reopen.mockReset().mockImplementation(async () => {
      resume.events.push('verdict:failed')
      throw failure
    })
    await expect(exerciseSessionResume(context, options(async (evidence) => {
      observations.push(evidence.phase)
    }))).rejects.toBe(failure)
    expect(observations).toEqual(['stored', 'opened'])
    expect(resume.events.at(-1)).toBe('verdict:failed')
    expect(resume.events).not.toContain('count:user')
    expect(resume.events.filter(event => event === 'count:agent')).toHaveLength(1)
    expect(resume.send).toHaveBeenCalledTimes(1)
    expect(resume.current).toHaveBeenCalledTimes(2)
    expect(resume.conversation).not.toHaveBeenCalled()
  })

  it('requires the Worker verdict after opened evidence and before the copied-row checks', async () => {
    const { context } = scenario()
    await exerciseSessionResume(context, options(async (evidence) => {
      resume.events.push(`evidence:${evidence.phase}`)
    }))
    expect(resume.events.indexOf('verdict:reopened')).toBeGreaterThan(resume.events.indexOf('evidence:opened'))
    expect(resume.events.indexOf('verdict:reopened')).toBeLessThan(resume.events.indexOf('count:user'))
    expect(resume.events.indexOf('verdict:reopened')).toBeLessThan(resume.events.indexOf('answer:resumed'))
  })

  it('proves the continued conversation after continued evidence', async () => {
    const { context } = scenario()
    await exerciseSessionResume(context, options(async (evidence) => {
      resume.events.push(`evidence:${evidence.phase}`)
    }))
    expect(resume.events.indexOf('conversation:resumed')).toBeGreaterThan(resume.events.indexOf('evidence:continued'))
    expect(resume.events.at(-1)).toBe('conversation:resumed')
  })

  it('counts the original answer rows before the keeper exists', async () => {
    const { context } = scenario()
    const failure = new Error('The original agent stored no Worker row that holds the original answer.')
    resume.readRows.mockReset().mockRejectedValue(failure)
    await expect(exerciseSessionResume(context, options())).rejects.toBe(failure)
    expect(resume.open).not.toHaveBeenCalled()
    expect(resume.close).not.toHaveBeenCalled()
    expect(resume.send).toHaveBeenCalledTimes(1)
  })

  it('refuses a continued turn in an agent other than the Worker verdict', async () => {
    const { context, reopened } = scenario()
    resume.reopen.mockReset().mockResolvedValue(create(AgentInfoSchema, { ...reopened, id: 'other-worker-agent' }))
    await expect(exerciseSessionResume(context, options())).rejects.toMatchObject({ actual: reopened.id, expected: 'other-worker-agent' })
    expect(resume.conversation).not.toHaveBeenCalled()
  })

  it('propagates the conversation proof failure after the continued turn', async () => {
    const { context } = scenario()
    const observations: ResumePhase[] = []
    const failure = new Error('The resumed answer bubble must not hold the original answer.')
    resume.conversation.mockReset().mockRejectedValue(failure)
    await expect(exerciseSessionResume(context, options(async (evidence) => {
      observations.push(evidence.phase)
    }))).rejects.toBe(failure)
    expect(observations).toEqual(['stored', 'opened', 'continued'])
    expect(resume.send).toHaveBeenCalledTimes(2)
  })

  it('captures the stored identity after the original answer and before keeper creation', async () => {
    const { context, prior } = scenario()
    const observations: NativeResumeEvidence[] = []
    await exerciseSessionResume(context, options(async (evidence) => {
      observations.push(evidence)
      resume.events.push(`evidence:${evidence.phase}`)
    }))
    expect(observations.map(evidence => evidence.phase)).toEqual(['stored', 'opened', 'continued'])
    expect(observations[0]).toEqual({ phase: 'stored', prior })
    expect(resume.events.indexOf('evidence:stored')).toBeGreaterThan(resume.events.indexOf('assert:original-session'))
    expect(resume.events.indexOf('evidence:stored')).toBeLessThan(resume.events.indexOf('keeper:create'))
  })

  it('captures opened evidence before either stored-row assertion', async () => {
    const { context, prior } = scenario()
    let opened: NativeResumeEvidence | undefined
    await exerciseSessionResume(context, options(async (evidence) => {
      if (evidence.phase === 'opened') {
        opened = evidence
        resume.events.push('evidence:opened')
      }
    }))
    expect(opened).toEqual({ phase: 'opened', prior })
    expect(resume.events.indexOf('evidence:opened')).toBeGreaterThan(resume.events.indexOf('picker:reopen'))
    expect(resume.events.indexOf('evidence:opened')).toBeLessThan(resume.events.indexOf('count:user'))
    expect(resume.events.indexOf('evidence:opened')).toBeLessThan(resume.events.lastIndexOf('count:agent'))
  })

  it('awaits stored evidence before closing the original agent', async () => {
    const held = await holdEvidence('stored')
    try {
      expect(resume.open).not.toHaveBeenCalled()
      expect(resume.close).not.toHaveBeenCalled()
      expect(resume.send).toHaveBeenCalledTimes(1)
    }
    finally {
      held.release.resolve()
      await held.pending
    }
  })

  it('awaits opened evidence before assertions and the next model turn', async () => {
    const held = await holdEvidence('opened')
    try {
      expect(resume.events).not.toContain('count:user')
      expect(resume.events.filter(event => event === 'count:agent')).toHaveLength(1)
      expect(resume.send).toHaveBeenCalledTimes(1)
    }
    finally {
      held.release.resolve()
      await held.pending
    }
  })

  it('captures continued evidence after the unchanged session identity assertion', async () => {
    const { context, prior, resumedRequest } = scenario()
    let continued: NativeResumeEvidence | undefined
    await exerciseSessionResume(context, options(async (evidence) => {
      if (evidence.phase === 'continued') {
        continued = evidence
        resume.events.push('evidence:continued')
      }
    }))
    expect(continued).toEqual({ phase: 'continued', prior, request: resumedRequest })
    expect(resume.events.indexOf('evidence:continued')).toBeGreaterThan(resume.events.indexOf('assert:resumed-session'))
  })

  it('returns the same actual resumed request after continued evidence completes', async () => {
    const held = await holdEvidence('continued')
    try {
      expect(resume.events).toContain('assert:resumed-session')
      const evidence = held.observations.find(item => item.phase === 'continued')
      expect(evidence?.phase).toBe('continued')
      if (evidence?.phase !== 'continued')
        throw new Error('The resume callback did not receive the continued request.')
      expect(evidence.request).toBe(held.fixture.resumedRequest)
      held.release.resolve()
      expect((await held.pending).request).toBe(held.fixture.resumedRequest)
    }
    finally {
      held.release.resolve()
      await held.pending
    }
  })

  it.each(['stored', 'opened', 'continued'] as const)('propagates the %s evidence failure without starting later operations', async (phase) => {
    const { context } = scenario()
    const failure = new Error('The controlled evidence read failed.')
    const observations: ResumePhase[] = []
    const pending = exerciseSessionResume(context, options(async (evidence) => {
      observations.push(evidence.phase)
      if (evidence.phase === phase)
        throw failure
    }))
    await expect(pending).rejects.toBe(failure)
    expect(observations.at(-1)).toBe(phase)
    if (phase === 'stored') {
      expect(resume.open).not.toHaveBeenCalled()
      expect(resume.close).not.toHaveBeenCalled()
      expect(resume.readRows).not.toHaveBeenCalled()
    }
    if (phase !== 'continued') {
      expect(resume.send).toHaveBeenCalledTimes(1)
      expect(resume.reopen).not.toHaveBeenCalled()
    }
    expect(resume.conversation).not.toHaveBeenCalled()
  })

  it.each(['user', 'assistant'] as const)('keeps the duplicate %s row failure after opened evidence', async (kind) => {
    const { context } = scenario()
    const observations: ResumePhase[] = []
    resume.close.mockImplementation(async () => {
      resume.events.push('original:close')
      const values = kind === 'user'
        ? resume.userRows
        : resume.assistantRows
      const original = values[0]
      if (original === undefined)
        throw new Error('The controlled original row is absent.')
      values.push(original)
    })
    const result = await exerciseSessionResume(context, options(async (evidence) => {
      observations.push(evidence.phase)
    })).then(() => undefined, error => error)
    expect(result).toMatchObject({ actual: 2, expected: 1 })
    expect(observations).toEqual(['stored', 'opened'])
    expect(resume.send).toHaveBeenCalledTimes(1)
    expect(resume.reopen).toHaveBeenCalledTimes(1)
  })

  it('keeps the native continuation failure without a continued event', async () => {
    const { context } = scenario()
    const observations: ResumePhase[] = []
    const failure = new Error('The actual native continuation failed.')
    resume.send.mockReset().mockImplementationOnce(async (_context, prompt, answer) => {
      resume.userRows.push(prompt)
      resume.assistantRows.push(answer)
      return {
        protocol: 'openai-responses',
        path: '/v1/responses',
        body: { prompt },
      }
    }).mockRejectedValueOnce(failure)
    await expect(exerciseSessionResume(context, options(async (evidence) => {
      observations.push(evidence.phase)
    }))).rejects.toBe(failure)
    expect(observations).toEqual(['stored', 'opened'])
    expect(resume.current).toHaveBeenCalledTimes(2)
    expect(resume.conversation).not.toHaveBeenCalled()
  })
})

describe('exerciseAgentStartup', () => {
  const directories: string[] = []
  const launch = { binaryName: 'native-agent', executable: '/private/native-agent' }
  /** The rest of the scenario drives a browser, so the open of the agent ends it in these tests. */
  const opened = new Error('The unit test ends the controlled startup at the agent open.')

  beforeEach(() => {
    vi.resetAllMocks()
    resume.open.mockRejectedValue(opened)
    resume.startupWorker.mockImplementation(async (_context, _launch, _options, use) => {
      await use('private-startup-worker', {} as NativeStartupWrapper, {} as NativeWorker<ManagedNativeScenarioContext['leapmuxServer']>)
    })
  })

  afterEach(() => {
    for (const directory of directories.splice(0))
      rmSync(directory, { recursive: true, force: true })
  })

  /**
   * A context of `providerAgent`. A failed startup queues no answer, so the scenario must not read the model.
   * The model script is a proxy, not a getter, because the scenario copies the context with a spread, which reads
   * each getter.
   */
  function startupContext(providerAgent: ProviderAgent): ManagedNativeScenarioContext {
    const modelScript = new Proxy({}, {
      get: () => { throw new Error('A failed startup must not access a model.') },
    }) as ModelScript
    return {
      page: {} as Page,
      provider: providerAgent.provider,
      providerAgent,
      workspaceId: 'startup-unit-workspace',
      leapmuxServer: { hubUrl: 'http://unused.invalid', adminToken: 'controlled-token', workerId: 'suite-worker' },
      modelScript,
    }
  }

  it('opens the startup agent of a provider with a git rule in the root of a git repository of its own', async () => {
    const run = scratchRun(directories, 'native-startup-rule-')
    resume.directory.mockImplementation(prefix => mkdtempSync(join(run, prefix)))
    const qoder: ProviderAgent = { provider: AgentProvider.QODER, prefix: 'qoder-e2e', workingDir: gitRepositoryWorkingDir }
    await expect(exerciseAgentStartup(startupContext(qoder), { launch, failed: true })).rejects.toBe(opened)
    expect(resume.open).toHaveBeenCalledOnce()
    const [server, workspaceId, workingDir, request] = resume.open.mock.calls[0] ?? []
    expect([
      server?.hubUrl,
      server?.adminToken,
      server?.workerId,
      workspaceId,
    ]).toEqual([
      'http://unused.invalid',
      'controlled-token',
      'private-startup-worker',
      'startup-unit-workspace',
    ])
    expect(request).toEqual({
      ...agentOpenOptions(AgentProvider.QODER),
      title: 'Controlled native startup',
    })
    if (workingDir === undefined)
      throw new Error('The startup agent opened in no stated directory.')
    expect(basename(dirname(workingDir))).toMatch(/^native-startup-workspace-/)
    // The run directory sits inside the LeapMux checkout, so a plain directory there reports the checkout as its top.
    expect(gitTopLevel(workingDir)).toBe(realpathSync(workingDir))
  })

  it('opens the startup agent of a provider with no rule in a fresh directory of the run', async () => {
    resume.directory.mockImplementation(prefix => `/controlled/${prefix}`)
    await expect(exerciseAgentStartup(startupContext(CODEX), { launch, failed: true })).rejects.toBe(opened)
    expect(resume.directory).toHaveBeenCalledExactlyOnceWith('native-startup-workspace-')
    expect(resume.open.mock.calls[0]?.[2]).toBe('/controlled/native-startup-workspace-')
  })
})

describe('heldToolScript', () => {
  /** A deep working directory, longer than the ones the E2E run creates. */
  const deepWorkingDir = `/${'deep-directory-segment/'.repeat(6)}native-e2e-wd-AbCdEf`
  const marker = '0123456789abcdef0123456789abcdef'

  it('keeps each whitespace-separated word that holds a slash within 255 bytes', () => {
    const script = heldToolScript({
      startedFile: join(deepWorkingDir, `interrupt-started-${marker}`),
      releaseFile: join(deepWorkingDir, `interrupt-release-${marker}`),
    })
    const words = script.split(/\s+/).filter(word => word.includes('/') || word.includes('\\'))
    expect(words.length).toBeGreaterThan(0)
    for (const word of words)
      expect(Buffer.byteLength(word), word).toBeLessThanOrEqual(255)
  })

  // Codex runs a command in a sandbox on macOS, and there `fs.watch` fails with EMFILE. A held tool
  // that watched its directory exited with 1 at once, before the reader could interrupt it.
  it('holds and exits with 0 after the release file appears when the sandbox refuses a file watch', async () => {
    mkdirSync(SCRATCH_ROOT, { recursive: true })
    const workingDir = mkdtempSync(join(SCRATCH_ROOT, 'held-tool-script-'))
    const startedFile = join(workingDir, `interrupt-started-${marker}`)
    const releaseFile = join(workingDir, `interrupt-release-${marker}`)
    const sandbox = join(workingDir, 'refuse-watch.cjs')
    writeFileSync(sandbox, `require('node:fs').watch = () => { throw Object.assign(new Error('too many open files, watch'), { code: 'EMFILE' }) }\n`)
    const child = spawn(process.execPath, [
      '--require',
      sandbox,
      '-e',
      heldToolScript({ startedFile, releaseFile }),
    ], { stdio: 'ignore' })
    try {
      const exited = new Promise<number | null>(resolveExit => child.once('exit', code => resolveExit(code)))
      await expect.poll(() => existsSync(startedFile)).toBe(true)
      expect(child.exitCode).toBeNull()
      writeFileSync(releaseFile, '')
      await expect(exited).resolves.toBe(0)
    }
    finally {
      await stopProcess(child)
      rmSync(workingDir, { recursive: true, force: true })
    }
  })

  it('writes its start signal, holds, and exits with 0 after the release file appears', async () => {
    mkdirSync(SCRATCH_ROOT, { recursive: true })
    const workingDir = mkdtempSync(join(SCRATCH_ROOT, 'held-tool-script-'))
    const startedFile = join(workingDir, `interrupt-started-${marker}`)
    const releaseFile = join(workingDir, `interrupt-release-${marker}`)
    const child = spawn(process.execPath, [
      '-e',
      heldToolScript({ startedFile, releaseFile }),
    ], { stdio: 'ignore' })
    try {
      const exited = new Promise<number | null>(resolveExit => child.once('exit', code => resolveExit(code)))
      await expect.poll(() => existsSync(startedFile)).toBe(true)
      expect(readFileSync(startedFile, 'utf8'), 'the receipt identifies the actual running command').toBe(String(child.pid))
      expect(child.exitCode).toBeNull()
      writeFileSync(releaseFile, '')
      await expect(exited).resolves.toBe(0)
    }
    finally {
      await stopProcess(child)
      rmSync(workingDir, { recursive: true, force: true })
    }
  })

  it('exits with 0 at once when the release file exists before it starts', async () => {
    mkdirSync(SCRATCH_ROOT, { recursive: true })
    const workingDir = mkdtempSync(join(SCRATCH_ROOT, 'held-tool-script-'))
    const startedFile = join(workingDir, 'interrupt-started')
    const releaseFile = join(workingDir, 'interrupt-release')
    writeFileSync(releaseFile, '')
    const child = spawn(process.execPath, [
      '-e',
      heldToolScript({ startedFile, releaseFile }),
    ], { stdio: 'ignore' })
    try {
      await expect(new Promise<number | null>(resolveExit => child.once('exit', code => resolveExit(code)))).resolves.toBe(0)
      expect(existsSync(startedFile)).toBe(true)
    }
    finally {
      await stopProcess(child)
      rmSync(workingDir, { recursive: true, force: true })
    }
  })
})

describe('exerciseInterruptTurn', () => {
  // Each refused call below carries `@ts-expect-error`, so the type check fails if the option type accepts it again.
  // The run-time check stays for a caller that builds its options as a wider type.
  it('refuses a held model turn end for an interrupted tool', async () => {
    // The check runs before the helper touches the context.
    const context = {} as ManagedNativeScenarioContext
    // @ts-expect-error A tool turn holds the tool, so it takes no held model turn end.
    await expect(exerciseInterruptTurn(context, { kind: 'tool', heldModelTurnEnd: 'after-answer' }))
      .rejects
      .toThrow('A held model turn end applies to an interrupted model request, not to an interrupted tool.')
    // @ts-expect-error A tool turn holds the tool, so it takes no held model turn end.
    await expect(exerciseInterruptTurn(context, { kind: 'tool', heldModelTurnEnd: 'while-held' }))
      .rejects
      .toThrow('A held model turn end applies to an interrupted model request, not to an interrupted tool.')
  })

  it.each(['before-response', 'after-first-chunk'] as const)('refuses the held model turn position %s for an interrupted tool', async (holdModelTurn) => {
    // The check runs before the helper touches the context. Without it, the tool branch ignores the position.
    const context = {} as ManagedNativeScenarioContext
    // @ts-expect-error A tool turn holds the tool, so it takes no held model turn position.
    await expect(exerciseInterruptTurn(context, { kind: 'tool', holdModelTurn }))
      .rejects
      .toThrow('A held model turn position applies to an interrupted model request, not to an interrupted tool.')
  })

  it('refuses tool reasoning on a held model turn before it accesses the context', async () => {
    // @ts-expect-error Only the tool turn accepts completed reasoning.
    await expect(exerciseInterruptTurn({} as ManagedNativeScenarioContext, { kind: 'model', reasoning: 'The tool reasoning.' }))
      .rejects
      .toThrow('Completed reasoning before a held tool requires a tool turn.')
  })

  it('awaits the inspection after the actual hold and before the interrupt', async () => {
    vi.resetAllMocks()
    resume.events.length = 0
    const held = deferred()
    const release = deferred()
    const directory = '/controlled/native-inspection-project'
    resume.send.mockResolvedValue({ protocol: 'openai-responses', path: '/v1/responses', body: {} })
    resume.current.mockResolvedValue(create(AgentInfoSchema, {
      id: 'inspection-agent',
      agentProvider: AgentProvider.CODEX,
      workingDir: directory,
      agentSessionId: resume.priorSessionId,
    }))
    const context: ManagedNativeScenarioContext = {
      page: {} as Page,
      provider: AgentProvider.CODEX,
      providerAgent: CODEX,
      workspaceId: 'inspection-workspace',
      leapmuxServer: { hubUrl: 'http://unused.invalid', adminToken: 'controlled-token', workerId: 'inspection-worker' },
      modelScript: {
        prompt: (text: string) => text,
        queue: async () => 0,
        allowUnconsumed: () => undefined,
        waitForGate: async () => { resume.events.push('actual-hold') },
        releaseGateIfHeld: async () => {
          resume.events.push('release-hold')
          return true
        },
      } as unknown as ModelScript,
    }
    const result = exerciseInterruptTurn(context, {
      kind: 'model',
      beforeInterrupt: async () => {
        resume.events.push('inspect-held-operation')
        held.resolve()
        await release.promise
        throw new Error('The controlled inspection ended.')
      },
    })
    const rejected = expect(result).rejects.toThrow('The controlled inspection ended.')
    await held.promise
    expect(resume.events).toEqual(['send:Run the held native interruption probe.', 'actual-hold', 'inspect-held-operation'])
    expect(resume.events).not.toContain('click:interrupt-button')
    release.resolve()
    await rejected
    expect(resume.events).toEqual([
      'send:Run the held native interruption probe.',
      'actual-hold',
      'inspect-held-operation',
      'release-hold',
    ])
  })

  it.each([undefined, 'The completed native thought.'])('keeps the tool script and optional reasoning together: %j', async (reasoning) => {
    vi.resetAllMocks()
    const directories: string[] = []
    const directory = scratchRun(directories, 'native-tool-reasoning-')
    const queued: MockModelStep[] = []
    const failure = new Error('The controlled queue stops before the native tool runs.')
    resume.send.mockResolvedValue({ protocol: 'openai-responses', path: '/v1/responses', body: {} })
    resume.current.mockResolvedValue(create(AgentInfoSchema, { workingDir: directory, agentSessionId: resume.priorSessionId }))
    const context = {
      page: {} as Page,
      provider: AgentProvider.CODEX,
      modelScript: {
        queue: async (step: MockModelStep) => {
          queued.push(step)
          throw failure
        },
      },
    } as unknown as ManagedNativeScenarioContext
    try {
      await expect(exerciseInterruptTurn(context, {
        kind: 'tool',
        ...(reasoning === undefined
          ? {}
          : { reasoning }),
      })).rejects.toBe(failure)
      expect(queued).toHaveLength(1)
      expect(queued[0]?.toolCalls).toHaveLength(1)
      if (reasoning === undefined)
        expect(queued[0]).not.toHaveProperty('reasoning')
      else
        expect(queued[0]?.reasoning).toBe(reasoning)
    }
    finally {
      for (const path of directories)
        rmSync(path, { recursive: true, force: true })
    }
  })

  it('types the model options for a model turn only', () => {
    // The type checker reads these checks. They do nothing at run time.
    expectTypeOf<{ kind: 'model', holdModelTurn: 'after-first-chunk', heldModelTurnEnd: 'after-answer' }>().toExtend<InterruptTurnOptions>()
    expectTypeOf<{ holdModelTurn: 'before-response' }>().toExtend<InterruptTurnOptions>()
    expectTypeOf<{ kind: 'tool', prompt: string, divider: RegExp }>().toExtend<InterruptTurnOptions>()
    expectTypeOf<{ kind: 'tool', holdModelTurn: 'after-first-chunk' }>().not.toExtend<InterruptTurnOptions>()
    expectTypeOf<{ kind: 'tool', heldModelTurnEnd: 'while-held' }>().not.toExtend<InterruptTurnOptions>()
    expectTypeOf<{ kind: 'tool', reasoning: string }>().toExtend<InterruptTurnOptions>()
    expectTypeOf<{ kind: 'model', reasoning: string }>().not.toExtend<InterruptTurnOptions>()
  })

  it('types a kind that holds either value, as a spec that loops over both kinds passes it', () => {
    expectTypeOf<{ kind: 'model' | 'tool' }>().toExtend<InterruptTurnOptions>()
  })
})

describe('interruptedToolTotals', () => {
  it.each(['1 tool', '1 tool · $0.0042'])('accepts the totals %j of one stopped tool', (totals) => {
    expect(totals).toMatch(interruptedToolTotals(1))
  })

  it.each([
    ['', 'no tool'],
    ['2 tools', 'two tools'],
    ['11 tools', 'a count that holds "1 tool"'],
    ['1 tools', 'a wrong plural'],
    ['1 tool · ', 'an empty cost'],
    ['1 tool · $0.042', 'a cost with three decimals'],
    ['$0.0042', 'a cost alone'],
  ])('refuses the totals %j: %s', (totals) => {
    expect(totals).not.toMatch(interruptedToolTotals(1))
  })

  it.each(['2 tools', '2 tools · $0.0042'])('accepts exactly two native calls in %j', (totals) => {
    expect(totals).toMatch(interruptedToolTotals(2))
  })

  it.each([
    '1 tool',
    '2 tool',
    '12 tools',
    '2 tools · $0.042',
  ])('refuses incorrect two-call totals %j', (totals) => {
    expect(totals).not.toMatch(interruptedToolTotals(2))
  })

  it.each([
    0,
    -1,
    0.5,
    Number.NaN,
    Infinity,
    Number.MAX_SAFE_INTEGER + 1,
  ])('refuses an invalid count %j', (count) => {
    expect(() => interruptedToolTotals(count)).toThrow('positive safe integer')
  })

  it('keeps the exact count for a very large safe integer', () => {
    expect(`${Number.MAX_SAFE_INTEGER} tools`).toMatch(interruptedToolTotals(Number.MAX_SAFE_INTEGER))
    expect('1 tool').not.toMatch(interruptedToolTotals(Number.MAX_SAFE_INTEGER))
  })
})

describe('exerciseInterruptedPartialAnswer', () => {
  it('checks additional transcript assertions before and after reload', async () => {
    const { script } = partialScript((marker) => {
      resume.assistantRows.push(`PARTIALHEAD${marker}\n\n${INTERRUPTION_MARKER}`)
      resume.contentRows.push(`PARTIALHEAD${marker}\n\n${INTERRUPTION_MARKER}`)
    })
    const options = {
      cut: async () => {},
      checkTranscript: async () => { resume.events.push('provider check') },
    }
    await exerciseInterruptedPartialAnswer(partialContext(script), options)
    expect(resume.events.filter(event => event === 'provider check' || event === 'reload'))
      .toEqual(['provider check', 'reload', 'provider check'])
  })

  it('propagates an additional transcript failure and releases the stream', async () => {
    const { script } = partialScript((marker) => {
      resume.assistantRows.push(`PARTIALHEAD${marker}\n\n${INTERRUPTION_MARKER}`)
      resume.contentRows.push(`PARTIALHEAD${marker}\n\n${INTERRUPTION_MARKER}`)
    })
    const failure = new Error('The provider notice remains visible.')
    const options = {
      cut: async () => {},
      checkTranscript: async () => { throw failure },
    }
    await expect(exerciseInterruptedPartialAnswer(partialContext(script), options)).rejects.toBe(failure)
    expect(script.releaseGateIfHeld).toHaveBeenCalledTimes(1)
  })

  it.each(['', ' \t\n'])('refuses an empty follow-up answer: %j', async (answer) => {
    const { script } = partialScript(() => {})
    await expect(exerciseInterruptedPartialAnswer(partialContext(script), {
      followUp: { answer },
    })).rejects.toThrow('nonempty answer')
    expect(script.queue).not.toHaveBeenCalled()
  })

  it('uses the supplied cut instead of the interrupt button', async () => {
    const { script } = partialScript((marker) => {
      resume.assistantRows.push(`PARTIALHEAD${marker}\n\n${INTERRUPTION_MARKER}`)
      resume.contentRows.push(`PARTIALHEAD${marker}\n\n${INTERRUPTION_MARKER}`)
    })
    const context = partialContext(script)
    const cut = vi.fn(async () => {})
    await exerciseInterruptedPartialAnswer(context, { cut })
    expect(cut).toHaveBeenCalledExactlyOnceWith(context)
    expect(resume.events).not.toContain('click:interrupt-button')
  })

  it.each([false, true])('checks the follow-up order, reversed=%s', async (reversed) => {
    const reply = 'FOLLOWUPANSWER'
    const { script, queued } = partialScript((marker) => {
      const partial = `PARTIALHEAD${marker}\n\n${INTERRUPTION_MARKER}`
      const texts = reversed
        ? [reply, partial]
        : [partial, reply]
      resume.assistantRows.push(...texts)
      resume.contentRows.push(...texts)
    })
    const waitForSteps = vi.fn(async () => {})
    const outcome = exerciseInterruptedPartialAnswer(partialContext({ ...script, waitForSteps }), {
      cut: async () => {},
      followUp: { answer: reply },
    })
    if (reversed)
      await expect(outcome).rejects.toThrow('comes before')
    else
      await expect(outcome).resolves.toBeUndefined()
    expect(queued[1]?.text).toBe(reply)
    expect(waitForSteps).toHaveBeenCalledExactlyOnceWith(5)
  })

  beforeEach(() => {
    vi.resetAllMocks()
    resume.events.length = 0
    resume.assistantRows.length = 0
    resume.contentRows.length = 0
    resume.progressCounts = ['8 tokens']
  })

  /**
   * A model script that records each call, and the steps that the scenario queues. At the gate, `arrive` puts the
   * interrupted answer on the page, so the rows are there when the scenario reads them after the interrupt.
   */
  function partialScript(arrive: (marker: string) => void) {
    const queued: MockModelStep[] = []
    const script = {
      prompt: (text: string) => `MARKED:${text}`,
      queue: vi.fn(async (...steps: MockModelStep[]) => {
        queued.push(...steps)
        return 3
      }),
      allowUnconsumed: vi.fn((reason: string) => {
        resume.events.push(`allow-unconsumed:${reason}`)
      }),
      waitForSteps: vi.fn(async () => {}),
      waitForGate: vi.fn(async (gate: string) => {
        resume.events.push(`gate:${gate}`)
        arrive(gate.replace('native-partial-answer-', ''))
      }),
      releaseGateIfHeld: vi.fn(async (gate: string) => {
        resume.events.push(`release:${gate}`)
        return true
      }),
    }
    return { script, queued }
  }

  /** A context whose page reads the fake counts and records a reload. */
  function partialContext(script: ReturnType<typeof partialScript>['script']): ManagedNativeScenarioContext {
    const page = Object.assign({} as Page, {
      locator: (selector: string) => {
        if (selector !== '[data-testid="thinking-indicator"]:visible [data-animated-count] > :first-child')
          throw new Error(`The scenario read the unexpected locator ${selector}.`)
        return {
          allTextContents: async () => [...resume.progressCounts],
        }
      },
      reload: async () => {
        resume.events.push('reload')
        return null
      },
    })
    return {
      page,
      provider: AgentProvider.CODEX,
      providerAgent: CODEX,
      workspaceId: 'partial-unit-workspace',
      leapmuxServer: { hubUrl: 'http://unused.invalid', adminToken: 'controlled-token', workerId: 'partial-unit-worker' },
      modelScript: script as unknown as ModelScript,
    }
  }

  /** The release event of the gate of the scenario, whatever its marker. */
  const RELEASE = /^release:native-partial-answer-\w+$/

  it('streams the head as one chunk, interrupts after the counter shows it, and proves the marker live and after a reload', async () => {
    const { script, queued } = partialScript((marker) => {
      resume.assistantRows.push(`PARTIALHEAD${marker}\n\n${INTERRUPTION_MARKER}`)
      resume.contentRows.push(`PARTIALHEAD${marker}\n\n${INTERRUPTION_MARKER}`)
    })
    const prepare = vi.fn(async () => {
      resume.events.push('prepare')
    })
    await exerciseInterruptedPartialAnswer(partialContext(script), { prepare })
    const step = queued[0]
    const marker = step?.text?.match(/^PARTIALHEAD(\w+) /)?.[1]
    if (queued.length !== 1 || !step || !marker)
      throw new Error('The scenario queued no single streamed answer with a marked head.')
    const gate = `native-partial-answer-${marker}`
    expect(step).toEqual({
      text: `PARTIALHEAD${marker} NEVERSTREAMED${marker} ends the answer.`,
      stream: {
        chunkChars: `PARTIALHEAD${marker}`.length,
        delayMs: 0,
        gates: [
          { afterChunk: 1, name: gate },
        ],
      },
    })
    // The gate holds after the first chunk, which is the head and nothing else.
    expect(textChunks(step)[0]).toBe(`PARTIALHEAD${marker}`)
    expect(resume.events).toEqual([
      'prepare',
      'allow-unconsumed:The interrupt ends the streamed answer after its first chunk.',
      'send:MARKED:Stream the scripted answer.',
      `gate:${gate}`,
      'poll',
      'click:interrupt-button',
      'idle',
      'count:assistant',
      'count:content',
      'count:content',
      'reload',
      'count:assistant',
      'count:content',
      'count:content',
      `release:${gate}`,
    ])
  })

  it('fails when the divider of the turn draws the marker too, as a text the stop never cut', async () => {
    const { script } = partialScript((marker) => {
      resume.assistantRows.push(`PARTIALHEAD${marker}\n\n${INTERRUPTION_MARKER}`, `Turn interrupted (1.2s)\n${INTERRUPTION_MARKER}`)
      resume.contentRows.push(`PARTIALHEAD${marker}\n\n${INTERRUPTION_MARKER}`, `Turn interrupted (1.2s)\n${INTERRUPTION_MARKER}`)
    })
    await expect(exerciseInterruptedPartialAnswer(partialContext(script))).rejects.toThrow('the chat draws the marker once, on the cut text')
    expect(resume.events).not.toContain('reload')
    expect(resume.events.at(-1)).toMatch(RELEASE)
  })

  it('releases the gate and interrupts nothing while the counter shows no token', async () => {
    const { script } = partialScript(() => {})
    resume.progressCounts = ['512 B']
    await expect(exerciseInterruptedPartialAnswer(partialContext(script))).rejects.toThrow('the live token counter shows that the Worker received the first chunk')
    expect(resume.events).not.toContain('click:interrupt-button')
    expect(resume.events.at(-1)).toMatch(RELEASE)
  })

  it('uses the provider receipt for the exact partial text before interrupting', async () => {
    const { script } = partialScript((marker) => {
      resume.assistantRows.push(`PARTIALHEAD${marker}\n\n${INTERRUPTION_MARKER}`)
      resume.contentRows.push(`PARTIALHEAD${marker}\n\n${INTERRUPTION_MARKER}`)
    })
    resume.progressCounts = []
    const receipt = vi.fn(async (text: string) => {
      expect(text).toMatch(/^PARTIALHEAD\w+$/)
      resume.events.push('native-receipt')
    })
    await exerciseInterruptedPartialAnswer(partialContext(script), { waitForPartialReceipt: receipt })
    expect(receipt).toHaveBeenCalledOnce()
    expect(resume.events.indexOf('native-receipt')).toBeLessThan(resume.events.indexOf('click:interrupt-button'))
    expect(resume.events).not.toContain('poll')
  })

  it('releases the stream without an interrupt when the native receipt fails', async () => {
    const { script } = partialScript(() => {})
    const failure = new Error('The native client received no partial text.')
    await expect(exerciseInterruptedPartialAnswer(partialContext(script), {
      waitForPartialReceipt: async () => {
        throw failure
      },
    })).rejects.toBe(failure)
    expect(resume.events).not.toContain('click:interrupt-button')
    expect(resume.events.at(-1)).toMatch(RELEASE)
  })

  it('fails and releases the gate when the partial answer keeps no marker', async () => {
    const { script } = partialScript((marker) => {
      resume.assistantRows.push(`PARTIALHEAD${marker}`)
    })
    await expect(exerciseInterruptedPartialAnswer(partialContext(script))).rejects.toThrow('the partial answer keeps its interruption marker')
    expect(resume.events).not.toContain('reload')
    expect(resume.events.at(-1)).toMatch(RELEASE)
  })

  it('fails when a row draws the text after the gate, which never streamed', async () => {
    const { script } = partialScript((marker) => {
      resume.assistantRows.push(`PARTIALHEAD${marker}\n\n${INTERRUPTION_MARKER}`)
      resume.contentRows.push(`PARTIALHEAD${marker} NEVERSTREAMED${marker} ends the answer.`)
    })
    await expect(exerciseInterruptedPartialAnswer(partialContext(script))).rejects.toThrow('no row draws the text that never streamed')
    expect(resume.events).not.toContain('reload')
  })

  it('fails after the reload when the stored answer lost its marker', async () => {
    const { script } = partialScript((marker) => {
      resume.assistantRows.push(`PARTIALHEAD${marker}\n\n${INTERRUPTION_MARKER}`)
      resume.contentRows.push(`PARTIALHEAD${marker}\n\n${INTERRUPTION_MARKER}`)
    })
    const context = partialContext(script)
    // The stored row states the partial text as complete, so the reloaded page draws no marker.
    context.page.reload = async () => {
      resume.events.push('reload')
      for (const rows of [resume.assistantRows, resume.contentRows])
        rows.splice(0, rows.length, ...rows.map(row => row.replace(INTERRUPTION_MARKER, '')))
      return null
    }
    await expect(exerciseInterruptedPartialAnswer(context)).rejects.toThrow('the partial answer keeps its interruption marker')
    expect(resume.events.filter(event => event === 'count:assistant')).toHaveLength(2)
    expect(resume.events.at(-1)).toMatch(RELEASE)
  })
})
