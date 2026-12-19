import type { DevinTestAnswer, DevinTestChat } from './devinTestFrames'
import type { MockModelStep } from './mockModelScript'
import type { MockModelServer } from './mockModelServer'
import { Buffer } from 'node:buffer'
import { gzipSync } from 'node:zlib'
import { afterEach, describe, expect, it } from 'vitest'
import { DEVIN_HOUSEKEEPING_RULES } from '../devin/housekeeping'
import { connectFrame } from './connectFrames'
import { DEVIN_ALT_MODEL_ID, DEVIN_CHAT_PATH, DEVIN_COMPACTION_MODEL, DEVIN_E2E_QUOTA, DEVIN_JUDGE_PATH, DEVIN_MOCK_MODELS, DEVIN_MODEL_ID, DEVIN_PLAIN_MODEL_ID, DEVIN_WEB_PAGE, devinConnectError, devinJudgmentOf } from './devinSurface'
import { encodeTestChat, encodeTestJudgment, readTestAnswer } from './devinTestFrames'
import { MOCK_MODEL_IDS, MODEL_KEY } from './mockAgentEnvironment'
import { MOCK_SESSION_TITLE, mockScenarioPrompt, readScenarioStatus, registerMockModelScenario } from './mockModelScenario'
import { createMockModelServer } from './mockModelServer'
import { descend, protobufNumber, protobufRepeated, protobufString, readProtobufFields } from './protobufWire'

const servers: MockModelServer[] = []
const SCENARIO = 'devin-surface'
const SEAT = '/exa.seat_management_pb.SeatManagementService/'
const API = '/exa.api_server_pb.ApiServerService/'

afterEach(async () => {
  await Promise.all(servers.splice(0).map(server => server.close()))
})

async function startServer(steps: MockModelStep[] = [], rules = [...DEVIN_HOUSEKEEPING_RULES]): Promise<MockModelServer> {
  const server = await createMockModelServer({ models: MOCK_MODEL_IDS })
  servers.push(server)
  await registerMockModelScenario(server.url, SCENARIO, { steps, rules })
  return server
}

function post(server: MockModelServer, path: string, body: Uint8Array, headers: Record<string, string> = {}): Promise<Response> {
  return fetch(new URL(path, server.url), {
    method: 'POST',
    headers: { 'content-type': 'application/proto', 'authorization': `Basic ${MODEL_KEY}-${MODEL_KEY}`, ...headers },
    body: Buffer.from(body),
  })
}

async function chat(server: MockModelServer, request: Partial<DevinTestChat> = {}, options: { gzip?: boolean, headers?: Record<string, string> } = {}): Promise<DevinTestAnswer> {
  const message = encodeTestChat({
    model: DEVIN_MODEL_ID,
    apiKey: MODEL_KEY,
    messages: [
      {
        role: 'user',
        text: mockScenarioPrompt(SCENARIO, 'hello'),
      },
    ],
    ...request,
  })
  const response = await post(server, DEVIN_CHAT_PATH, options.gzip
    ? connectFrame(gzipSync(message), 1)
    : connectFrame(message), { 'content-type': 'application/connect+proto', ...options.headers })
  expect(response.status).toBe(200)
  expect(response.headers.get('content-type')).toBe('application/connect+proto')
  return readTestAnswer(new Uint8Array(await response.arrayBuffer()))
}

async function message(response: Response): Promise<Uint8Array> {
  expect(response.status).toBe(200)
  expect(response.headers.get('content-type')).toBe('application/proto')
  return new Uint8Array(await response.arrayBuffer())
}

describe('the chat of the Devin service', () => {
  it('streams one scripted answer with its thinking, its calls and its tokens', async () => {
    const server = await startServer([
      {
        reasoning: 'hm',
        text: 'abcd',
        stream: { chunkChars: 2, delayMs: 0 },
        toolCalls: [
          {
            id: 'c1',
            name: 'exec',
            arguments: { command: 'ls' },
          },
          { id: 'c2', name: 'apply_patch', input: '*** Begin Patch' },
        ],
        usage: {
          inputTokens: 2100,
          outputTokens: 34,
          cacheReadTokens: 800,
          cacheWriteTokens: 100,
        },
      },
    ])
    expect(await chat(server)).toEqual({
      thinking: ['hm'],
      texts: ['ab', 'cd'],
      toolCalls: [
        {
          id: 'c1',
          name: 'exec',
          args: '{"command":"ls"}',
          custom: false,
        },
        {
          id: 'c2',
          name: 'apply_patch',
          args: '*** Begin Patch',
          custom: true,
        },
      ],
      stop: 10,
      // The CLI adds the cache counts to the input, so the service states the input without them.
      usage: {
        input: 1200,
        output: 34,
        cacheRead: 800,
        cacheWrite: 100,
      },
      trailers: {},
    })
    const [record] = (await readScenarioStatus(server.url, SCENARIO)).requests
    expect(record).toMatchObject({
      protocol: 'openai-chat-completions',
      path: DEVIN_CHAT_PATH,
      mockCredential: { kind: 'service', accepted: true },
      body: { model: DEVIN_MODEL_ID },
    })
    expect(record?.response?.toolCalls).toHaveLength(2)
  })

  it('reads a compressed request, as the CLI sends a long one', async () => {
    const server = await startServer([
      { text: 'ok' },
    ])
    expect((await chat(server, {}, { gzip: true })).texts).toEqual(['ok'])
  })

  it.each([
    [
      'a refusal',
      { text: 'no', stopReason: 'refusal' },
      11,
    ],
    [
      'the token limit',
      { text: 'cut', stopReason: 'max_tokens' },
      3,
    ],
    [
      'an ordinary end',
      { text: 'ok' },
      2,
    ],
  ] as const)('states the reason of %s', async (_name, step, stop) => {
    expect((await chat(await startServer([step]))).stop).toBe(stop)
  })

  it('states an error after a partial answer, or cuts the stream with no last frame', async () => {
    const server = await startServer([
      {
        error: { status: 503, message: 'busy' },
      },
      {
        error: { status: 503, message: 'busy', midStream: true },
      },
      {
        error: { status: 503, message: 'busy', midStream: 'truncate' },
      },
    ])
    const trailers = {
      error: { code: 'unavailable', message: 'busy' },
    }
    expect(await chat(server)).toMatchObject({ texts: [], trailers })
    expect(await chat(server)).toMatchObject({
      texts: ['Partial answer'],
      trailers,
    })
    const cut = await chat(server)
    expect(cut.texts).toEqual(['Partial answer'])
    expect(cut).not.toHaveProperty('trailers')
    const [record] = (await readScenarioStatus(server.url, SCENARIO)).requests
    expect(record?.response?.serviceError).toEqual({ code: 'unavailable', message: 'busy' })
  })

  it('fails a request that no step answers, with a code that the CLI does not repeat', async () => {
    const server = await startServer()
    expect((await chat(server)).trailers).toMatchObject({
      error: { code: 'permission_denied' },
    })
    expect((await readScenarioStatus(server.url, SCENARIO)).unexpectedRequests).toHaveLength(1)
  })

  it('gives the title of a session without a step', async () => {
    const server = await startServer()
    expect((await chat(server, { model: 'session-titler' })).texts).toEqual([MOCK_SESSION_TITLE])
    expect((await readScenarioStatus(server.url, SCENARIO)).requests).toEqual([])
  })

  it('answers a compaction with its housekeeping rule', async () => {
    const server = await startServer([
      { text: 'a step of the test' },
    ])
    expect((await chat(server, { model: DEVIN_COMPACTION_MODEL })).texts.join('')).toMatch(/^<summary>.+<\/summary>$/)
    expect((await readScenarioStatus(server.url, SCENARIO)).nextStep).toBe(0)
  })

  it.each([
    [
      'no key',
      { apiKey: undefined },
      {},
    ],
    [
      'another key',
      { apiKey: 'a-real-key' },
      {},
    ],
    [
      'another header',
      {},
      { authorization: 'Basic a-real-key' },
    ],
  ])('records a request with %s as not accepted', async (_name, request, headers) => {
    const server = await startServer([
      { text: 'ok' },
    ])
    await chat(server, request, { headers })
    expect((await readScenarioStatus(server.url, SCENARIO)).requests[0]?.mockCredential?.accepted).toBe(false)
  })

  it('refuses a body that holds no single message', async () => {
    const server = await startServer()
    const frame = connectFrame(encodeTestChat({ model: 'm', messages: [] }))
    for (const body of [
      new Uint8Array(0),
      Buffer.concat([frame, frame]),
      frame.subarray(0, 8),
    ]) {
      const response = await post(server, DEVIN_CHAT_PATH, body, { 'content-type': 'application/connect+proto' })
      expect(response.status).toBe(400)
      expect(await response.text()).toContain('exactly one message')
    }
  })
})

describe('the judgment of a tool call', () => {
  const judge = (server: MockModelServer) => post(server, DEVIN_JUDGE_PATH, encodeTestJudgment('exec', '{"command":"ls"}', [
    {
      role: 'user',
      text: mockScenarioPrompt(SCENARIO, 'list'),
    },
  ]))

  it('approves by default and takes the verdict of a newer rule', async () => {
    const verdict = async (server: MockModelServer) => protobufNumber(readProtobufFields(descend(await message(await judge(server)), [1])!), 1)
    expect(await verdict(await startServer())).toBe(1)
    const [, judgment] = DEVIN_HOUSEKEEPING_RULES
    expect(await verdict(await startServer([], [
      {
        ...judgment!,
        respond: { text: 'deny: no' },
      },
    ]))).toBe(3)
  })

  it('states a scripted failure, and a judgment that nothing answers', async () => {
    const [, judgment] = DEVIN_HOUSEKEEPING_RULES
    const failed = await judge(await startServer([], [
      {
        ...judgment!,
        respond: {
          error: { status: 503, message: 'down' },
        },
      },
    ]))
    expect(failed.status).toBe(503)
    expect(await failed.json()).toEqual({ code: 'unavailable', message: 'down' })
    expect((await judge(await startServer([], []))).status).toBe(409)
  })

  it('reads the verdict and the reason of a step', () => {
    expect(devinJudgmentOf('ask: Look: twice')).toEqual({ judgment: 'ask', reason: 'Look: twice' })
    expect(devinJudgmentOf('approve')).toEqual({ judgment: 'approve', reason: '' })
    for (const text of ['', 'maybe', 'toString: x'])
      expect(() => devinJudgmentOf(text)).toThrow('must start with approve, ask, deny')
  })
})

describe('the account of the Devin service', () => {
  const read = async (server: MockModelServer, path: string) => message(await post(server, path, new Uint8Array(0)))

  it('lists the models that the specs select', async () => {
    const catalog = readProtobufFields(await read(await startServer(), `${API}GetCliModelConfigs`))
    const uids = protobufRepeated(catalog, 1).map(model => protobufString(readProtobufFields(model), 22))
    expect(uids).toEqual(DEVIN_MOCK_MODELS.map(model => model.uid))
    expect(uids).toEqual(expect.arrayContaining([
      DEVIN_MODEL_ID,
      DEVIN_ALT_MODEL_ID,
      DEVIN_PLAIN_MODEL_ID,
      'devin-e2e-high-fast',
    ]))
    expect(new Set(uids).size).toBe(uids.length)
    // The model option of a session lists a family under its default variant, so each family has at most one.
    for (const family of new Set(DEVIN_MOCK_MODELS.map(model => model.family)))
      expect(DEVIN_MOCK_MODELS.filter(model => model.family === family && model.isDefault).length).toBeLessThanOrEqual(1)
  })

  it('states the quota of the account', async () => {
    const status = readProtobufFields(descend(await read(await startServer(), `${SEAT}GetUserStatus`), [1, 13])!)
    expect(protobufNumber(status, 14)).toBe(DEVIN_E2E_QUOTA.dailyRemainingPercent)
    expect(protobufNumber(status, 15)).toBe(DEVIN_E2E_QUOTA.weeklyRemainingPercent)
    expect(protobufNumber(status, 17)).toBeGreaterThan(Date.now() / 1000)
  })

  it('finds one page in each web search', async () => {
    const [page] = protobufRepeated(readProtobufFields(await read(await startServer(), `${API}GetWebSearchResults`)), 1)
    expect(protobufString(readProtobufFields(page!), 1)).toBe(DEVIN_WEB_PAGE.url)
  })

  it('takes telemetry with an empty answer and refuses an unknown call', async () => {
    const server = await startServer()
    expect(await read(server, `${API}RecordTrajectorySegmentEvents`)).toHaveLength(0)
    const unknown = await post(server, `${API}DeleteAccount`, new Uint8Array(0))
    expect(unknown.status).toBe(404)
    expect(await unknown.json()).toMatchObject({ code: 'unimplemented' })
  })

  it('leaves the calls of every other service alone', async () => {
    const response = await post(await startServer(), '/exa.other_pb.OtherService/Run', new Uint8Array(0))
    expect(response.status).toBe(404)
    expect(await response.text()).toContain('has no route')
  })
})

describe('devinConnectError', () => {
  it.each([
    [
      { status: 429, message: 'm' },
      'resource_exhausted',
    ],
    [
      { status: 500, message: 'm' },
      'internal',
    ],
    [
      { status: 418, message: 'm' },
      'unknown',
    ],
    [
      { status: 500, code: 'invalid_argument', message: 'm' },
      'invalid_argument',
    ],
    [
      { status: 500, code: 'rate_limit_error', message: 'm' },
      'internal',
    ],
  ])('reads %j as %s', (error, code) => {
    expect(devinConnectError(error)).toEqual({ code, message: 'm' })
  })
})
