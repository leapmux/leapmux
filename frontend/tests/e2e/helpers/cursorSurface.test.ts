import type { AddressInfo } from 'node:net'
import type { NativeInstructionFile, RunRootSentinelPolicy } from './ancestorInstructions'
import type { CursorRunHandlers } from './cursorSurface'
import type { InstructionFileGuard, MockModelScriptHost, ModelRequestContext, SelectedModelAnswer } from './mockModelRequest'
import type { MockModelStep } from './mockModelScript'
import { Buffer } from 'node:buffer'
import { createServer } from 'node:http'
import { gzipSync } from 'node:zlib'
import { afterEach, describe, expect, it } from 'vitest'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { concatBytes, descend, encodeLengthDelimited, encodeStringField, encodeVarint, encodeVarintField, readCursorProtobufFields } from './cursorProtobuf'
import {
  answerCursorStartup,
  createCursorSurface,
  CURSOR_GENERATE_IMAGE_TOOL,
  CURSOR_MCP_TOOL,
  CURSOR_MOCK_MODELS,
  CURSOR_REQUEST_CONTEXT_TOOL,
  CURSOR_RUN_PATH,
  CURSOR_TASK_TOOL,
  CURSOR_TODO_STATUS_WORDS,
  CURSOR_UPDATE_TODOS_TOOL,
  cursorToolCallsFrom,
  isCursorPath,
  serveCursorRun,
} from './cursorSurface'
import { clientMessageWithPrompt, cursorRequestContextReply, cursorSubagentReplyFixture, cursorSubagentSuccessFixture, executionReplyFrame } from './cursorTestFrames'
import { connectFrame, takeConnectFrames } from './cursorWire'
import { waitUnlessDisconnected } from './mockHttp'
import { mockScenarioPrompt } from './mockModelScenario'
import { createModelStream } from './modelStream'
import { bashToolCall, cursorMergeTodosToolCall, cursorRequestContextToolCall, editToolCall, readToolCall, updateTodosToolCall, writeToolCall } from './providerToolCalls'

/** `AgentServerMessage.interaction_update`, and the updates inside it. */
const FIELD_INTERACTION_UPDATE = 1
const FIELD_TEXT_DELTA = 1
const FIELD_TOOL_CALL_STARTED = 2
const FIELD_TOOL_CALL_COMPLETED = 3
const FIELD_THINKING_DELTA = 4
const FIELD_TURN_ENDED = 14
/** `AgentServerMessage.kv_server_message`, which carries the transcript blobs. */
const FIELD_KV_SERVER_MESSAGE = 4

/**
 * Identify each server update in the native stream order.
 * Assertions preserve the order of row events, transcript records, and turn completion.
 */
function updateKinds(body: Buffer): string[] {
  const { frames } = takeConnectFrames(new Uint8Array(body))
  const kinds: string[] = []
  for (const { flags, payload: frame } of frames) {
    if ((flags & 2) !== 0) {
      kinds.push('endOfStream')
      continue
    }
    const fields = readCursorProtobufFields(frame).strings
    if (fields.has(FIELD_KV_SERVER_MESSAGE)) {
      kinds.push('setBlob')
      continue
    }
    if (fields.has(7)) {
      kinds.push('interactionQuery')
      continue
    }
    const update = fields.get(FIELD_INTERACTION_UPDATE)?.[0]
    if (!update) {
      kinds.push(fields.has(2)
        ? 'execRequest'
        : 'unknown')
      continue
    }
    const inner = readCursorProtobufFields(update).strings
    if (inner.has(FIELD_TOOL_CALL_STARTED))
      kinds.push('toolStarted')
    else if (inner.has(FIELD_TOOL_CALL_COMPLETED))
      kinds.push('toolCompleted')
    else if (inner.has(FIELD_THINKING_DELTA))
      kinds.push('thinkingDelta')
    else if (inner.has(FIELD_TEXT_DELTA))
      kinds.push('textDelta')
    else if (inner.has(FIELD_TURN_ENDED))
      kinds.push('turnEnded')
    else
      kinds.push('unknown')
  }
  return kinds
}

const close: Array<() => Promise<void>> = []

afterEach(async () => {
  for (const stop of close.splice(0))
    await stop()
})

/**
 * A server that answers `/agent.v1.AgentService/Run` with one scripted turn.
 * The client sends the opening frame, then each reply frame, in one body.
 */
async function runStreamBody(
  answer: Parameters<typeof serveCursorRun>[2]['answer'],
  receipts?: { prompt: string, text: string }[],
  reply?: Uint8Array | readonly Uint8Array[],
  opening?: { payload: Uint8Array, flags: number, encoding?: string, errors?: string[] },
  extraHandlers?: Pick<CursorRunHandlers, 'contextRules'>,
): Promise<Buffer> {
  const replies = reply === undefined
    ? []
    : reply instanceof Uint8Array
      ? [reply]
      : reply
  const server = createServer((request, response) => {
    const handlers: CursorRunHandlers = {
      ...extraHandlers,
      answer,
      completed: (prompt: string, _frame: Uint8Array, text: string) => receipts?.push({ prompt, text }),
    }
    void serveCursorRun(request, response, handlers).catch((error: unknown) => {
      opening?.errors?.push(error instanceof Error
        ? error.message
        : String(error))
      response.destroy(error instanceof Error
        ? error
        : new Error(String(error)))
    })
  })
  await new Promise<void>(resolve => server.listen(0, '127.0.0.1', () => resolve()))
  close.push(() => new Promise<void>((resolve) => {
    server.closeAllConnections()
    server.close(() => resolve())
  }))
  const { port } = server.address() as AddressInfo
  const response = await fetch(`http://127.0.0.1:${port}${CURSOR_RUN_PATH}`, {
    method: 'POST',
    headers: {
      'content-type': 'application/connect+proto',
      ...(opening?.encoding === undefined
        ? {}
        : { 'connect-content-encoding': opening.encoding }),
    },
    body: Buffer.concat([
      Buffer.from(connectFrame(opening?.payload ?? clientMessageWithPrompt('Say the mock word.'), opening?.flags ?? 0)),
      ...replies.map(frame => Buffer.from(connectFrame(frame))),
    ]),
  })
  return Buffer.from(await response.arrayBuffer())
}

async function runStream(answer: Parameters<typeof serveCursorRun>[2]['answer']): Promise<string> {
  return updateKinds(await runStreamBody(answer)).join(',')
}

describe('isCursorPath', () => {
  it('claims Cursor\'s own services, the Run stream and the trace endpoint', () => {
    expect(isCursorPath('/aiserver.v1.AiService/AvailableModels')).toBe(true)
    expect(isCursorPath(CURSOR_RUN_PATH)).toBe(true)
    expect(isCursorPath('/v1/traces')).toBe(true)
  })

  it('leaves a model API path to the model server', () => {
    // These three are the mock endpoint's own routes. Claiming one would answer
    // a model call with an empty protobuf body, and the agent would read an
    // empty turn rather than the scripted one.
    expect(isCursorPath('/v1/chat/completions')).toBe(false)
    expect(isCursorPath('/v1/responses')).toBe(false)
    expect(isCursorPath('/v1/messages')).toBe(false)
  })

  it('does not claim a path that merely contains a Cursor service name', () => {
    // `startsWith`, not `includes`. A proxy prefix must not turn a model call
    // into a Cursor one.
    expect(isCursorPath('/proxy/aiserver.v1.AiService/AvailableModels')).toBe(false)
  })
})

describe('CURSOR_MOCK_MODELS', () => {
  it('provides a legal native variant for each independent thinking and fast choice', () => {
    const model = CURSOR_MOCK_MODELS.find(model => model.name === 'mock-sonnet')
    expect(model).toBeDefined()
    for (const context of ['200k', '1m']) {
      for (const effort of ['low', 'high']) {
        for (const thinking of ['false', 'true']) {
          for (const fast of ['false', 'true']) {
            const wanted = [
              { id: 'context', value: context },
              { id: 'effort', value: effort },
              { id: 'thinking', value: thinking },
              { id: 'fast', value: fast },
            ]
            expect(model?.variants.map(variant => variant.parameters)).toContainEqual(wanted)
          }
        }
      }
    }
  })

  it('keeps the native variant identifiers used to choose default parameters', () => {
    for (const model of CURSOR_MOCK_MODELS) {
      expect(model.variants.length, `model ${model.name}`).toBeGreaterThan(0)
      for (const variant of model.variants)
        expect(variant.id, `model ${model.name}`).toMatch(/^[\w.-]+\[[^\]]*\]$/)
    }
  })

  it('offers both native effort IDs and independent boolean controls', () => {
    const definitions = CURSOR_MOCK_MODELS.flatMap(model => model.parameterDefinitions ?? [])
    expect(definitions.map(definition => definition.id)).toEqual(expect.arrayContaining([
      'effort',
      'reasoning_effort',
      'thinking',
      'fast',
    ]))
    for (const id of ['thinking', 'fast']) {
      const definition = definitions.find(definition => definition.id === id)
      expect(definition?.kind).toBe('boolean')
      expect(definition?.values.map(value => value.value)).toEqual(['false', 'true'])
    }
  })

  it('marks exactly one variant as the default', () => {
    const defaults = CURSOR_MOCK_MODELS.flatMap(m => m.variants).filter(v => v.isDefault)
    expect(defaults).toHaveLength(1)
    expect(defaults[0]?.id).toBe('default[]')
  })
})

describe('cursorToolCallsFrom', () => {
  it('keeps actual native child execution separate from Task arguments and simulated child text', () => {
    const call = {
      id: 'native-child',
      name: CURSOR_TASK_TOOL,
      arguments: { description: 'Read a native file.', prompt: 'Read the actual file.' },
      nativeExecution: { modelId: 'default' },
    }
    const [task] = cursorToolCallsFrom([call])
    expect(task).toMatchObject({
      nativeExecution: { modelId: 'default' },
      call: { callID: call.id, prompt: call.arguments.prompt },
    })
    expect(task).toHaveProperty('call', { callID: call.id, description: call.arguments.description, prompt: call.arguments.prompt })
    expect(() => cursorToolCallsFrom([
      { ...call, name: 'read' },
    ])).toThrow('Only a native Cursor task')
    expect(() => cursorToolCallsFrom([
      { ...call, taskProgress: 'Invented child progress.' },
    ])).toThrow('cannot use scripted child progress')
  })
  it('keeps task progress outside Task arguments and refuses it on another tool', () => {
    const tools = cursorToolCallsFrom([
      {
        id: 'task-live',
        name: CURSOR_TASK_TOOL,
        arguments: { prompt: 'Read.' },
        taskProgress: 'Native child text.',
        completionGate: 'native-finish',
      },
    ])
    expect(tools[0]).toMatchObject({
      kind: 'task',
      call: { callID: 'task-live', prompt: 'Read.' },
      taskProgress: 'Native child text.',
      completionGate: 'native-finish',
    })
    expect(tools[0]).toHaveProperty('call', { callID: 'task-live', description: '', prompt: 'Read.' })
    expect(() => cursorToolCallsFrom([
      {
        id: 'shell-live',
        name: 'shell',
        arguments: { command: 'pwd' },
        taskProgress: 'Incorrect native child text.',
      },
    ])).toThrow('Only a native Cursor task')
  })

  it('answers an empty list for an absent or empty tool-call list', () => {
    expect(cursorToolCallsFrom(undefined)).toEqual([])
    expect(cursorToolCallsFrom([])).toEqual([])
  })

  it('keeps a native Task call', () => {
    const calls = cursorToolCallsFrom([
      {
        id: 'b',
        name: CURSOR_TASK_TOOL,
        arguments: { description: 'Probe', prompt: 'Go.', report: 'PONG' },
      },
    ])
    expect(calls).toEqual([
      {
        kind: 'task',
        call: { callID: 'b', description: 'Probe', prompt: 'Go.' },
        report: 'PONG',
      },
    ])
  })

  it('refuses an unknown tool instead of silently dropping a scripted call', () => {
    expect(() => cursorToolCallsFrom([
      {
        id: 'a',
        name: 'Bash',
        arguments: { command: 'echo hi' },
      },
    ]))
      .toThrow('no native encoder for Bash')
  })

  it('substitutes an empty string for each absent argument', () => {
    // The encoder writes every field, so an undefined would reach the wire as
    // the text "undefined" rather than as an absent value.
    expect(cursorToolCallsFrom([
      { id: 'b', name: CURSOR_TASK_TOOL },
    ]))
      .toEqual([
        {
          kind: 'task',
          call: { callID: 'b', description: '', prompt: '' },
          report: '',
        },
      ])
  })

  it('keeps Todo calls in order and gives each row a stable native id', () => {
    expect(cursorToolCallsFrom([
      {
        id: 'todo-1',
        name: 'updateTodos',
        arguments: {
          todos: [
            { content: 'Inspect', status: 'TODO_STATUS_COMPLETED' },
            { content: 'Report', status: 'TODO_STATUS_IN_PROGRESS' },
          ],
        },
      },
      {
        id: 'task-2',
        name: CURSOR_TASK_TOOL,
        arguments: { description: 'Review', prompt: 'Check.' },
      },
    ])).toEqual([
      {
        kind: 'todo',
        call: {
          callID: 'todo-1',
          merge: false,
          todos: [
            { id: '1', content: 'Inspect', status: 'completed' },
            { id: '2', content: 'Report', status: 'in_progress' },
          ],
        },
      },
      {
        kind: 'task',
        call: { callID: 'task-2', description: 'Review', prompt: 'Check.' },
        report: '',
      },
    ])
  })

  it('refuses malformed Todo rows and unknown status words', () => {
    expect(() => cursorToolCallsFrom([
      { id: 'x', name: 'updateTodos', arguments: {} },
    ])).toThrow('todos list')
    expect(() => cursorToolCallsFrom([
      {
        id: 'x',
        name: 'updateTodos',
        arguments: {
          todos: [
            { status: 'TODO_STATUS_PENDING' },
          ],
        },
      },
    ])).toThrow('needs content')
    expect(() => cursorToolCallsFrom([
      {
        id: 'x',
        name: 'updateTodos',
        arguments: {
          todos: [
            { content: 'Inspect', status: 'wrong' },
          ],
        },
      },
    ])).toThrow('unsupported status')
  })

  it('decodes each call that the shared Cursor encoders write', () => {
    expect(cursorToolCallsFrom([
      bashToolCall(AgentProvider.CURSOR, 'shell-1', 'pwd'),
      readToolCall(AgentProvider.CURSOR, 'read-1', '/work/a.txt'),
      writeToolCall(AgentProvider.CURSOR, 'write-1', { path: '/work/b.txt', content: 'B' }),
      editToolCall(AgentProvider.CURSOR, 'edit-1', { path: '/work/b.txt', before: 'B', after: 'C' }),
      updateTodosToolCall(AgentProvider.CURSOR, 'todo-1', [
        { step: 'First', status: 'pending' },
        { step: 'Second', status: 'in_progress' },
        { step: 'Third', status: 'completed' },
      ]),
    ])).toEqual([
      {
        kind: 'execution',
        call: { kind: 'shell', callID: 'shell-1', command: 'pwd' },
      },
      {
        kind: 'execution',
        call: { kind: 'read', callID: 'read-1', path: '/work/a.txt' },
      },
      {
        kind: 'execution',
        call: {
          kind: 'write',
          callID: 'write-1',
          path: '/work/b.txt',
          content: 'B',
        },
      },
      {
        kind: 'execution',
        call: {
          kind: 'edit',
          callID: 'edit-1',
          path: '/work/b.txt',
          before: 'B',
          after: 'C',
        },
      },
      {
        kind: 'todo',
        call: {
          callID: 'todo-1',
          merge: false,
          todos: [
            { id: '1', content: 'First', status: 'pending' },
            { id: '2', content: 'Second', status: 'in_progress' },
            { id: '3', content: 'Third', status: 'completed' },
          ],
        },
      },
    ])
  })

  it('reads the cancelled status word and the merge flag that the shared Cursor merge encoder writes', () => {
    expect(cursorToolCallsFrom([
      cursorMergeTodosToolCall('todo-2', [
        { id: '2', content: 'Second', status: 'cancelled' },
        { id: '4', content: 'Fourth', status: 'pending' },
      ]),
    ])).toEqual([
      {
        kind: 'todo',
        call: {
          callID: 'todo-2',
          merge: true,
          todos: [
            { id: '2', content: 'Second', status: 'cancelled' },
            { id: '4', content: 'Fourth', status: 'pending' },
          ],
        },
      },
    ])
  })

  it('reads the cancelled status word of a replacement list', () => {
    const [call] = cursorToolCallsFrom([
      {
        id: 'todo-1',
        name: CURSOR_UPDATE_TODOS_TOOL,
        arguments: {
          todos: [
            { content: 'Dropped', status: CURSOR_TODO_STATUS_WORDS.cancelled },
          ],
        },
      },
    ])
    expect(call).toEqual({
      kind: 'todo',
      call: {
        callID: 'todo-1',
        merge: false,
        todos: [
          { id: '1', content: 'Dropped', status: 'cancelled' },
        ],
      },
    })
  })

  it('keeps a native GenerateImage call and its image data', () => {
    expect(cursorToolCallsFrom([
      {
        id: 'image-1',
        name: CURSOR_GENERATE_IMAGE_TOOL,
        arguments: { description: 'A square', filePath: '/work/square.png', imageData: 'cG5n' },
      },
    ])).toEqual([
      {
        kind: 'generateImage',
        call: {
          callID: 'image-1',
          description: 'A square',
          filePath: '/work/square.png',
          imageData: 'cG5n',
        },
      },
    ])
  })

  it('refuses an incomplete GenerateImage result', () => {
    expect(() => cursorToolCallsFrom([
      {
        id: 'image-1',
        name: CURSOR_GENERATE_IMAGE_TOOL,
        arguments: { description: 'A square', filePath: '/work/square.png' },
      },
    ])).toThrow('needs a description, file path, and image data')
  })

  it('reads native question, plan, and web-fetch queries', () => {
    expect(cursorToolCallsFrom([
      {
        id: 'q',
        name: 'askQuestion',
        arguments: {
          title: 'Color',
          questions: [
            {
              id: 'question-1',
              prompt: 'Which color?',
              options: [
                { id: 'blue', label: 'Blue' },
              ],
              allowMultiple: false,
            },
          ],
        },
      },
      {
        id: 'p',
        name: 'createPlan',
        arguments: { name: 'Review', overview: 'No edits', plan: '# Plan' },
      },
      {
        id: 'f',
        name: 'webFetch',
        arguments: { url: 'https://example.invalid/probe' },
      },
    ])).toEqual([
      {
        kind: 'question',
        callID: 'q',
        title: 'Color',
        questions: [
          {
            id: 'question-1',
            prompt: 'Which color?',
            options: [
              { id: 'blue', label: 'Blue' },
            ],
            allowMultiple: false,
          },
        ],
      },
      {
        kind: 'plan',
        callID: 'p',
        name: 'Review',
        overview: 'No edits',
        plan: '# Plan',
      },
      { kind: 'webFetch', callID: 'f', url: 'https://example.invalid/probe' },
    ])
  })

  it('refuses malformed native interaction queries', () => {
    expect(() => cursorToolCallsFrom([
      {
        id: 'q',
        name: 'askQuestion',
        arguments: { title: 'Color', questions: [] },
      },
    ]))
      .toThrow('needs a title and questions')
    expect(() => cursorToolCallsFrom([
      {
        id: 'p',
        name: 'createPlan',
        arguments: { name: 'Review' },
      },
    ]))
      .toThrow('needs a name, overview, and plan')
    expect(() => cursorToolCallsFrom([
      {
        id: 'f',
        name: 'webFetch',
        arguments: { url: 'file:///work/secret' },
      },
    ]))
      .toThrow('needs an HTTP URL')
  })

  it('keeps a native local MCP call and its structured input', () => {
    expect(cursorToolCallsFrom([
      {
        id: 'mcp-1',
        name: CURSOR_MCP_TOOL,
        arguments: {
          server: 'form_probe',
          tool: 'echo',
          input: { count: 0, enabled: false },
        },
      },
    ])).toEqual([
      {
        kind: 'mcp',
        call: {
          callID: 'mcp-1',
          server: 'form_probe',
          tool: 'echo',
          input: { count: 0, enabled: false },
        },
      },
    ])
  })

  it('refuses a local MCP call with no server or object input', () => {
    expect(() => cursorToolCallsFrom([
      {
        id: 'mcp-1',
        name: CURSOR_MCP_TOOL,
        arguments: { server: '', tool: 'ask', input: {} },
      },
    ]))
      .toThrow('needs a server, tool, and object input')
    expect(() => cursorToolCallsFrom([
      {
        id: 'mcp-1',
        name: CURSOR_MCP_TOOL,
        arguments: { server: 'form_probe', tool: 'ask', input: [] },
      },
    ]))
      .toThrow('needs a server, tool, and object input')
  })
})

describe('cursorToolCallsFrom request context', () => {
  it('keeps a request context query and its call identity', () => {
    expect(cursorToolCallsFrom([
      { id: 'context-1', name: CURSOR_REQUEST_CONTEXT_TOOL, arguments: {} },
    ]))
      .toEqual([
        { kind: 'requestContext', callID: 'context-1' },
      ])
  })

  it('refuses a request context call that carries provider-service metadata', () => {
    expect(() => cursorToolCallsFrom([
      {
        id: 'context-1',
        name: CURSOR_REQUEST_CONTEXT_TOOL,
        arguments: {},
        completionGate: 'gate',
      },
    ]))
      .toThrow('Only a native Cursor task supports provider-service tool metadata')
  })
})

describe('answerCursorStartup', () => {
  it('answers the model catalogue with an uncompressed protobuf body', async () => {
    const server = createServer((request, response) => {
      answerCursorStartup(request, response, new URL(request.url!, 'http://mock.invalid').pathname)
    })
    await new Promise<void>(resolve => server.listen(0, '127.0.0.1', () => resolve()))
    close.push(() => new Promise<void>((resolve) => {
      server.closeAllConnections()
      server.close(() => resolve())
    }))
    const { port } = server.address() as AddressInfo

    const models = await fetch(`http://127.0.0.1:${port}/aiserver.v1.AiService/AvailableModels`, { method: 'POST' })
    const body = Buffer.from(await models.arrayBuffer())
    expect(models.headers.get('content-type')).toBe('application/proto')
    // No `content-encoding`, so the body must not be gzip. A recording replayed
    // with gzip bytes and no header made the client read `0x1f` as field 3,
    // wire type 7 -- which is not a wire type -- and substitute an empty list.
    expect(models.headers.get('content-encoding')).toBeNull()
    expect(body[0]).not.toBe(0x1F)
    expect(body.byteLength).toBeGreaterThan(0)
    // The first model's name survives the encoding, which is what the picker reads.
    expect(body.includes(Buffer.from('mock-sonnet'))).toBe(true)

    // A service with no catalogue takes an all-defaults answer, in the encoding
    // the request asked for.
    const json = await fetch(`http://127.0.0.1:${port}/aiserver.v1.DashboardService/GetUserPrivacyMode`, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
    })
    expect(json.headers.get('content-type')).toBe('application/json')
    expect(await json.text()).toBe('{}')

    const proto = await fetch(`http://127.0.0.1:${port}/aiserver.v1.DashboardService/GetUserPrivacyMode`, { method: 'POST' })
    expect(proto.headers.get('content-type')).toBe('application/proto')
    expect((await proto.arrayBuffer()).byteLength).toBe(0)
  })
})

describe('serveCursorRun', () => {
  it.each([true, false])('streams a web fetch around its native approval reply when approved is %s', async (approved) => {
    const receipts: { prompt: string, text: string }[] = []
    const result = encodeLengthDelimited(approved ? 1 : 2, approved
      ? new Uint8Array(0)
      : encodeStringField(1, 'User rejected'))
    const reply = encodeLengthDelimited(6, Buffer.concat([
      Uint8Array.from([
        0x08,
        ...encodeVarint(300),
      ]),
      encodeLengthDelimited(9, result),
    ]))
    const body = await runStreamBody(async () => ({
      toolCalls: [
        { kind: 'webFetch', callID: 'fetch-1', url: 'https://example.invalid/probe' },
      ],
    }), receipts, reply)
    expect(updateKinds(body)).toEqual([
      'setBlob',
      'toolStarted',
      'interactionQuery',
      'toolCompleted',
      'setBlob',
      'textDelta',
      'turnEnded',
      'endOfStream',
    ])
    const updates = takeConnectFrames(new Uint8Array(body)).frames.flatMap(({ payload }) => {
      const tool = descend(payload, [1, 3, 2, 37])
      return tool
        ? [tool]
        : []
    })
    expect(updates).toHaveLength(1)
    expect(new TextDecoder().decode(descend(updates[0]!, [1, 1])!)).toBe('https://example.invalid/probe')
    if (approved)
      expect(descend(updates[0]!, [2, 1])).toBeDefined()
    else
      expect(new TextDecoder().decode(descend(updates[0]!, [2, 3, 1])!)).toBe('User rejected')
    expect(receipts).toEqual([
      {
        prompt: 'Say the mock word.',
        text: approved ? 'Cursor web fetch approved' : 'Cursor web fetch rejected: User rejected',
      },
    ])
  })

  it('keeps a web fetch open when its native permission query has no reply', async () => {
    const receipts: { prompt: string, text: string }[] = []
    const body = await runStreamBody(async () => ({
      toolCalls: [
        { kind: 'webFetch', callID: 'fetch-open', url: 'https://example.invalid/open' },
      ],
    }), receipts)
    expect(updateKinds(body)).toEqual([
      'setBlob',
      'toolStarted',
      'interactionQuery',
      'endOfStream',
    ])
    expect(receipts).toEqual([])
  })

  it('completes actual native child execution from its client-supplied identity and report', async () => {
    const receipts: { prompt: string, text: string }[] = []
    const run = readCursorProtobufFields(clientMessageWithPrompt('Say the mock word.')).strings.get(1)![0]!
    const parent = encodeLengthDelimited(1, Buffer.concat([
      run,
      encodeStringField(5, 'actual-native-parent'),
    ]))
    const reply = cursorSubagentReplyFixture(301, cursorSubagentSuccessFixture({ agentID: 'actual-native-child', finalMessage: 'ACTUAL_NATIVE_CHILD_REPORT', toolCallCount: 1 }), 'native-child-call')
    const body = await runStreamBody(async () => ({
      text: 'The native parent finished.',
      toolCalls: [
        {
          kind: 'task',
          call: { callID: 'native-child-call', description: 'Read the actual file.', prompt: 'Execute the native child.' },
          report: 'THIS_SCRIPTED_REPORT_MUST_NOT_APPEAR',
          nativeExecution: { modelId: 'default' },
        },
      ],
    }), receipts, reply, { payload: parent, flags: 0 })
    expect(body.includes(Buffer.from('actual-native-child'))).toBe(true)
    expect(body.includes(Buffer.from('ACTUAL_NATIVE_CHILD_REPORT'))).toBe(true)
    expect(body.includes(Buffer.from('THIS_SCRIPTED_REPORT_MUST_NOT_APPEAR'))).toBe(false)
    expect(updateKinds(body).filter(kind => kind === 'toolCompleted')).toHaveLength(1)
    expect(receipts).toEqual([
      { prompt: 'Say the mock word.', text: 'The native parent finished.\nACTUAL_NATIVE_CHILD_REPORT' },
    ])
  })

  it('does not complete a native child when no actual client reply arrives', async () => {
    const receipts: { prompt: string, text: string }[] = []
    const run = readCursorProtobufFields(clientMessageWithPrompt('Say the mock word.')).strings.get(1)![0]!
    const parent = encodeLengthDelimited(1, Buffer.concat([
      run,
      encodeStringField(5, 'actual-native-parent'),
    ]))
    const body = await runStreamBody(async () => ({
      toolCalls: [
        {
          kind: 'task',
          call: { callID: 'native-child-call', description: 'Read.', prompt: 'Execute the child.' },
          report: 'No fake report.',
          nativeExecution: { modelId: 'default' },
        },
      ],
    }), receipts, undefined, { payload: parent, flags: 0 })
    expect(updateKinds(body)).not.toContain('toolCompleted')
    expect(updateKinds(body)).toContain('execRequest')
    expect(receipts).toEqual([])
  })

  for (const text of ['completed answer', '']) {
    it(`reports the completed native turn once with text length ${text.length}`, async () => {
      const receipts: { prompt: string, text: string }[] = []
      await runStreamBody(async () => ({ text }), receipts)
      expect(receipts).toEqual([
        { prompt: 'Say the mock word.', text },
      ])
    })
  }

  it('does not report an unanswered native turn as completed', async () => {
    const receipts: { prompt: string, text: string }[] = []
    await runStreamBody(async () => undefined, receipts)
    expect(receipts).toEqual([])
  })

  it('reports the actual text from a matching native MCP result', async () => {
    const receipts: { prompt: string, text: string }[] = []
    const text = encodeLengthDelimited(1, encodeStringField(1, 'REAL_MCP_REPLY'))
    const success = encodeLengthDelimited(1, encodeLengthDelimited(1, text))
    const reply = encodeLengthDelimited(2, Buffer.concat([
      Uint8Array.from([
        0x08,
        ...encodeVarint(301),
      ]),
      encodeLengthDelimited(11, success),
    ]))
    await runStreamBody(async () => ({
      text: 'ROOT_ANSWER',
      toolCalls: [
        {
          kind: 'mcp',
          call: {
            callID: 'mcp-1',
            server: 'form_probe',
            tool: 'echo',
            input: {},
          },
        },
      ],
    }), receipts, reply)
    expect(receipts).toEqual([
      { prompt: 'Say the mock word.', text: 'ROOT_ANSWER\nREAL_MCP_REPLY' },
    ])
  })

  it('asks for the request context and hands the stated rules to the turn before its text', async () => {
    const receipts: { prompt: string, text: string }[] = []
    const stated: { path: string, content: string }[][] = []
    const reply = cursorRequestContextReply(301, [
      { path: '/project/AGENTS.md', content: 'NATIVE_PROJECT_CONFIG' },
    ])
    const body = await runStreamBody(async () => ({
      text: 'ROOT_ANSWER',
      toolCalls: [
        { kind: 'requestContext', callID: 'context-1' },
      ],
      requestContextRules: rules => stated.push(rules.map(rule => ({ ...rule }))),
    }), receipts, reply)
    expect(stated).toEqual([
      [
        { path: '/project/AGENTS.md', content: 'NATIVE_PROJECT_CONFIG' },
      ],
    ])
    const kinds = updateKinds(body)
    expect(kinds.indexOf('execRequest')).toBeGreaterThanOrEqual(0)
    expect(kinds.indexOf('execRequest')).toBeLessThan(kinds.indexOf('textDelta'))
    // The query is no tool call of the transcript, and its rules are no part of the reply text.
    expect(kinds).not.toContain('toolStarted')
    expect(receipts).toEqual([
      { prompt: 'Say the mock word.', text: 'ROOT_ANSWER' },
    ])
  })

  it('states an empty rule list for a project with no rules', async () => {
    const stated: unknown[][] = []
    await runStreamBody(async () => ({
      text: 'ROOT_ANSWER',
      toolCalls: [
        { kind: 'requestContext', callID: 'context-1' },
      ],
      requestContextRules: rules => stated.push([...rules]),
    }), undefined, cursorRequestContextReply(301, []))
    expect(stated).toEqual([[]])
  })

  it('does not finish the turn while the CLI leaves its request context unanswered', async () => {
    const receipts: { prompt: string, text: string }[] = []
    const body = await runStreamBody(async () => ({
      text: 'ROOT_ANSWER',
      toolCalls: [
        { kind: 'requestContext', callID: 'context-1' },
      ],
      requestContextRules: () => {},
    }), receipts)
    expect(updateKinds(body)).toContain('execRequest')
    expect(updateKinds(body)).not.toContain('textDelta')
    expect(receipts).toEqual([])
  })

  it('refuses a request context answer with another id, and one that no handler can take', async () => {
    const errors: string[] = []
    await expect(runStreamBody(async () => ({
      toolCalls: [
        { kind: 'requestContext', callID: 'context-1' },
      ],
      requestContextRules: () => {},
    }), undefined, cursorRequestContextReply(999, []), {
      payload: clientMessageWithPrompt('Say the mock word.'),
      flags: 0,
      errors,
    })).rejects.toThrow('fetch failed')
    expect(errors).toEqual(['Cursor replied to request context query 301 with id 999'])

    const unhandled: string[] = []
    await expect(runStreamBody(async () => ({
      toolCalls: [
        { kind: 'requestContext', callID: 'context-1' },
      ],
    }), undefined, cursorRequestContextReply(301, []), {
      payload: clientMessageWithPrompt('Say the mock word.'),
      flags: 0,
      errors: unhandled,
    })).rejects.toThrow('fetch failed')
    expect(unhandled).toEqual(['A native Cursor request context query requires a scenario handler'])
  })

  describe('with a handler for the rules of each turn', () => {
    const rules = [
      { path: '/run-root/work/AGENTS.md', content: 'PROJECT_RULE' },
    ]

    it('asks for the request context after the user record and before the first tool call, and states the rules once', async () => {
      const receipts: { prompt: string, text: string }[] = []
      const stated: { path: string, content: string }[][] = []
      const body = await runStreamBody(async () => ({
        text: 'ROOT_ANSWER',
        toolCalls: [
          {
            kind: 'todo',
            call: {
              callID: 'todo-1',
              todos: [
                { id: '1', content: 'One', status: 'pending' },
              ],
              merge: false,
            },
          },
        ],
      }), receipts, cursorRequestContextReply(301, rules), undefined, {
        contextRules: given => stated.push(given.map(rule => ({ ...rule }))),
      })
      expect(stated).toEqual([rules])
      expect(updateKinds(body)).toEqual([
        'setBlob',
        'execRequest',
        'toolStarted',
        'toolCompleted',
        'setBlob',
        'textDelta',
        'turnEnded',
        'endOfStream',
      ])
      // The rules belong to the request, not to the answer text.
      expect(receipts).toEqual([
        { prompt: 'Say the mock word.', text: 'ROOT_ANSWER' },
      ])
    })

    it('asks also for a turn that no scripted step answers, and then ends it with no text', async () => {
      const stated: unknown[][] = []
      const body = await runStreamBody(async () => undefined, undefined, cursorRequestContextReply(301, rules), undefined, {
        contextRules: given => stated.push([...given]),
      })
      expect(stated).toEqual([rules])
      expect(updateKinds(body)).toEqual([
        'setBlob',
        'execRequest',
        'turnEnded',
        'endOfStream',
      ])
    })

    it('holds the turn while the CLI leaves the query unanswered', async () => {
      const receipts: { prompt: string, text: string }[] = []
      const body = await runStreamBody(async () => ({ text: 'ROOT_ANSWER' }), receipts, undefined, undefined, {
        contextRules: () => {},
      })
      expect(updateKinds(body)).toEqual(['setBlob', 'execRequest', 'endOfStream'])
      expect(receipts).toEqual([])
    })

    it('refuses an answer to the turn query with another id', async () => {
      const errors: string[] = []
      await expect(runStreamBody(async () => ({ text: 'ROOT_ANSWER' }), undefined, cursorRequestContextReply(999, rules), {
        payload: clientMessageWithPrompt('Say the mock word.'),
        flags: 0,
        errors,
      }, {
        contextRules: () => {},
      })).rejects.toThrow('fetch failed')
      expect(errors).toEqual(['Cursor replied to request context query 301 with id 999'])
    })

    it('hands a later scripted query to the scenario handler, apart from the turn query', async () => {
      const turn: unknown[][] = []
      const scripted: unknown[][] = []
      const later = [
        { path: '/run-root/work/CLAUDE.md', content: 'LATER_RULE' },
      ]
      await runStreamBody(async () => ({
        text: 'ROOT_ANSWER',
        toolCalls: [
          { kind: 'requestContext', callID: 'context-1' },
        ],
        requestContextRules: given => scripted.push([...given]),
      }), undefined, [
        cursorRequestContextReply(301, rules),
        cursorRequestContextReply(302, later),
      ], undefined, {
        contextRules: given => turn.push([...given]),
      })
      expect(turn).toEqual([rules])
      expect(scripted).toEqual([later])
    })

    it('asks nothing for an answer that ends in a native error', async () => {
      const body = await runStreamBody(async () => ({
        error: { message: 'The model failed.', status: 500 },
      }), undefined, undefined, undefined, {
        contextRules: () => {},
      })
      expect(updateKinds(body)).not.toContain('execRequest')
    })
  })

  it('asks for no request context without a handler for the rules of each turn', async () => {
    expect(await runStream(async () => ({ text: 'ROOT_ANSWER' }))).toBe('setBlob,setBlob,textDelta,turnEnded,endOfStream')
  })

  it('states the typed text of each answer beside the selected options', async () => {
    const receipts: { prompt: string, text: string }[] = []
    const answers = [
      Buffer.concat([
        encodeStringField(1, 'question-1'),
        encodeStringField(2, 'option-red'),
        encodeStringField(3, 'and a little purple'),
      ]),
      Buffer.concat([
        encodeStringField(1, 'question-2'),
        encodeStringField(3, 'neither "size"'),
      ]),
    ]
    const reply = encodeLengthDelimited(6, Buffer.concat([
      Uint8Array.from([
        0x08,
        ...encodeVarint(300),
      ]),
      encodeLengthDelimited(3, encodeLengthDelimited(1, encodeLengthDelimited(1, Buffer.concat(answers.map(answer => encodeLengthDelimited(1, answer)))))),
    ]))
    await runStreamBody(async () => ({
      toolCalls: [
        {
          kind: 'question',
          callID: 'q-1',
          title: 'Color',
          questions: [
            {
              id: 'question-1',
              prompt: 'Which color?',
              allowMultiple: false,
              options: [
                { id: 'option-red', label: 'Red' },
              ],
            },
            {
              id: 'question-2',
              prompt: 'Which size?',
              allowMultiple: false,
              options: [
                { id: 'option-small', label: 'Small' },
              ],
            },
          ],
        },
      ],
    }), receipts, reply)
    expect(receipts).toEqual([
      { prompt: 'Say the mock word.', text: 'Cursor question selected: option-red; typed: question-1: "and a little purple", question-2: "neither \\"size\\""' },
    ])
  })

  it('reports the actual selected option from a native interaction reply', async () => {
    const receipts: { prompt: string, text: string }[] = []
    const answer = Buffer.concat([
      encodeStringField(1, 'question-1'),
      encodeStringField(2, 'option-red'),
    ])
    const reply = encodeLengthDelimited(6, Buffer.concat([
      Uint8Array.from([
        0x08,
        ...encodeVarint(300),
      ]),
      encodeLengthDelimited(3, encodeLengthDelimited(1, encodeLengthDelimited(1, encodeLengthDelimited(1, answer)))),
    ]))
    await runStreamBody(async () => ({
      toolCalls: [
        {
          kind: 'question',
          callID: 'q-1',
          title: 'Color',
          questions: [
            {
              id: 'question-1',
              prompt: 'Which color?',
              allowMultiple: false,
              options: [
                { id: 'option-red', label: 'Red' },
              ],
            },
          ],
        },
      ],
    }), receipts, reply)
    expect(receipts).toEqual([
      { prompt: 'Say the mock word.', text: 'Cursor question selected: option-red' },
    ])
  })

  for (const [id, reason] of [
    [undefined, 'Cursor MCP result has no valid execution id'],
    [999, 'Cursor replied to MCP execution 301 with id 999'],
  ] as const) {
    it(`adds no completion receipt for a native MCP reply with id ${id}`, async () => {
      const receipts: { prompt: string, text: string }[] = []
      const errors: string[] = []
      const reply = encodeLengthDelimited(2, Buffer.concat([
        ...(id === undefined
          ? []
          : [
              Uint8Array.from([
                0x08,
                ...encodeVarint(id),
              ]),
            ]),
        encodeLengthDelimited(11, encodeLengthDelimited(2, encodeStringField(1, 'failure'))),
      ]))
      await expect(runStreamBody(async () => ({
        toolCalls: [
          {
            kind: 'mcp',
            call: {
              callID: 'mcp-1',
              server: 'form_probe',
              tool: 'echo',
              input: {},
            },
          },
        ],
      }), receipts, reply, {
        payload: clientMessageWithPrompt('Say the mock word.'),
        flags: 0,
        errors,
      })).rejects.toThrow('fetch failed')
      expect(errors).toEqual([reason])
      expect(receipts).toEqual([])
    })
  }

  it('adds no completion receipt when the client leaves a native request unanswered', async () => {
    const receipts: { prompt: string, text: string }[] = []
    await runStreamBody(async () => ({
      toolCalls: [
        {
          kind: 'mcp',
          call: {
            callID: 'mcp-1',
            server: 'form_probe',
            tool: 'echo',
            input: {},
          },
        },
      ],
    }), receipts)
    expect(receipts).toEqual([])
  })

  it('writes a native transcript blob for a plain text turn so session/load can reopen it', async () => {
    const body = await runStreamBody(async () => ({ text: 'Plain answer survives the native session.' }))
    const records = takeConnectFrames(new Uint8Array(body)).frames.flatMap(({ payload: frame }) => {
      const data = descend(frame, [FIELD_KV_SERVER_MESSAGE, 3, 2])
      return data === undefined
        ? []
        : [
            JSON.parse(new TextDecoder().decode(data)),
          ]
    })
    expect(records).toEqual(expect.arrayContaining([
      expect.objectContaining({
        role: 'user',
        content: [
          { type: 'text', text: 'Say the mock word.' },
        ],
      }),
      expect.objectContaining({
        role: 'assistant',
        content: [
          { type: 'text', text: 'Plain answer survives the native session.' },
        ],
      }),
    ]))
  })

  it('sends the text and ends the turn when the answer holds no task', async () => {
    expect(await runStream(async () => ({ text: 'Delegated and done.' })))
      .toBe('setBlob,setBlob,textDelta,turnEnded,endOfStream')
  })

  it('opens the row, closes it, writes the transcript, then speaks', async () => {
    // The order is what a real turn uses. The two blobs are the only place the
    // child's report survives -- the agent reads them out of Cursor's own store.
    expect(await runStream(async () => ({
      text: 'Delegated and done.',
      toolCalls: [
        {
          kind: 'task',
          call: { callID: 'task-1', description: 'Probe', prompt: 'Go.' },
          report: 'PONG',
        },
      ],
    }))).toBe('setBlob,toolStarted,toolCompleted,setBlob,setBlob,setBlob,textDelta,turnEnded,endOfStream')
  })

  it('writes a Todo snapshot before its answer', async () => {
    expect(await runStream(async () => ({
      text: 'The list is ready.',
      toolCalls: [
        {
          kind: 'todo',
          call: {
            callID: 'todo-1',
            merge: false,
            todos: [
              { id: '1', content: 'Inspect', status: 'pending' },
            ],
          },
        },
      ],
    }))).toBe('setBlob,toolStarted,toolCompleted,setBlob,textDelta,turnEnded,endOfStream')
  })

  it('ends the turn without a delta when the answer holds no text', async () => {
    // An empty string is not a delta either: a zero-length text update reaches
    // the transcript as an empty assistant message rather than as no message.
    expect(await runStream(async () => ({ text: '' }))).toBe('setBlob,turnEnded,endOfStream')
    expect(await runStream(async () => undefined)).toBe('setBlob,turnEnded,endOfStream')
  })

  it('reads the prompt out of the frame that opens the turn', async () => {
    let seen: string | undefined
    await runStream(async (prompt) => {
      seen = prompt
      return { text: 'ok' }
    })
    expect(seen).toBe('Say the mock word.')
  })

  it('answers the turn once, however many frames follow', async () => {
    // A heartbeat and a tool result travel on the same stream. Only the frame
    // that yields a prompt opens a turn, and a second answer would write a
    // second turn into one stream.
    const calls: string[] = []
    const server = createServer((request, response) => {
      void serveCursorRun(request, response, {
        answer: async (prompt) => {
          calls.push(prompt)
          return { text: 'ok' }
        },
      })
    })
    await new Promise<void>(resolve => server.listen(0, '127.0.0.1', () => resolve()))
    close.push(() => new Promise<void>((resolve) => {
      server.closeAllConnections()
      server.close(() => resolve())
    }))
    const { port } = server.address() as AddressInfo
    const body = Buffer.concat([
      Buffer.from(connectFrame(clientMessageWithPrompt('First.'))),
      Buffer.from(connectFrame(clientMessageWithPrompt('Second.'))),
    ])
    const response = await fetch(`http://127.0.0.1:${port}${CURSOR_RUN_PATH}`, {
      method: 'POST',
      headers: { 'content-type': 'application/connect+proto' },
      body,
    })
    expect(updateKinds(Buffer.from(await response.arrayBuffer())).join(','))
      .toBe('setBlob,setBlob,textDelta,turnEnded,endOfStream')
    expect(calls).toEqual(['First.'])
  })

  it('passes the complete Run frame to the answer handler', async () => {
    let captured: Uint8Array | undefined
    await runStream(async (_prompt, requestFrame) => {
      captured = requestFrame
      return { text: 'ok' }
    })
    expect(captured).toEqual(clientMessageWithPrompt('Say the mock word.'))
  })

  it('streams native thinking before the answer', async () => {
    const kinds = await runStream(async () => ({ reasoning: 'I checked.', text: 'Done.' }))
    expect(kinds).toBe('setBlob,setBlob,thinkingDelta,textDelta,turnEnded,endOfStream')
  })

  it('closes the stream cleanly when the client opens no turn', async () => {
    // A transport fault here reads in the agent as a broken endpoint; an empty
    // answer reads as a turn that said nothing, which is what happened.
    const server = createServer((request, response) => {
      void serveCursorRun(request, response, {
        answer: async () => ({ text: 'never' }),
      })
    })
    await new Promise<void>(resolve => server.listen(0, '127.0.0.1', () => resolve()))
    close.push(() => new Promise<void>((resolve) => {
      server.closeAllConnections()
      server.close(() => resolve())
    }))
    const { port } = server.address() as AddressInfo
    const response = await fetch(`http://127.0.0.1:${port}${CURSOR_RUN_PATH}`, {
      method: 'POST',
      headers: { 'content-type': 'application/connect+proto' },
      body: Buffer.from(connectFrame(encodeLengthDelimited(7, new Uint8Array(0)))),
    })
    expect(response.ok).toBe(true)
    expect(updateKinds(Buffer.from(await response.arrayBuffer())).join(',')).toBe('endOfStream')
  })

  it('writes the report into the completed update, where the row reads it', async () => {
    const server = createServer((request, response) => {
      void serveCursorRun(request, response, {
        answer: async () => ({
          toolCalls: [
            {
              kind: 'task',
              call: { callID: 'task-1', description: 'Probe', prompt: 'Go.' },
              report: 'PONG_FROM_CHILD',
            },
          ],
        }),
      })
    })
    await new Promise<void>(resolve => server.listen(0, '127.0.0.1', () => resolve()))
    close.push(() => new Promise<void>((resolve) => {
      server.closeAllConnections()
      server.close(() => resolve())
    }))
    const { port } = server.address() as AddressInfo
    const response = await fetch(`http://127.0.0.1:${port}${CURSOR_RUN_PATH}`, {
      method: 'POST',
      headers: { 'content-type': 'application/connect+proto' },
      body: Buffer.from(connectFrame(clientMessageWithPrompt('Say the mock word.'))),
    })
    const raw = Buffer.from(await response.arrayBuffer())
    const { frames } = takeConnectFrames(new Uint8Array(raw))
    const completed = frames.find(frame =>
      descend(frame.payload, [FIELD_INTERACTION_UPDATE, FIELD_TOOL_CALL_COMPLETED]) !== undefined)
    expect(completed, 'a completed update reached the stream').toBeDefined()
    expect(Buffer.from(completed!.payload).includes(Buffer.from('PONG_FROM_CHILD'))).toBe(true)
    // The blobs carry it too, and they are the half that survives the turn.
    expect(raw.includes(Buffer.from('PONG_FROM_CHILD'))).toBe(true)
  })
})

describe('native Cursor request compression', () => {
  it('reads the actual prompt from a native gzip request before choosing its answer', async () => {
    const prompts: string[] = []
    const receipts: { prompt: string, text: string }[] = []
    const body = await runStreamBody(async (prompt) => {
      prompts.push(prompt)
      return { text: 'The compressed native child answered.' }
    }, receipts, undefined, {
      payload: gzipSync(clientMessageWithPrompt('Say the mock word.')),
      flags: 1,
      encoding: 'gzip',
    })
    expect(prompts).toEqual(['Say the mock word.'])
    expect(receipts).toEqual([
      { prompt: 'Say the mock word.', text: 'The compressed native child answered.' },
    ])
    expect(updateKinds(body)).toContain('textDelta')
    expect(updateKinds(body).at(-1)).toBe('endOfStream')
  })

  it.each([
    {
      encoding: undefined,
      payload: gzipSync(clientMessageWithPrompt('Say the mock word.')),
      reason: /encoding|gzip/,
    },
    {
      encoding: 'br',
      payload: gzipSync(clientMessageWithPrompt('Say the mock word.')),
      reason: /encoding|br/,
    },
    {
      encoding: 'gzip',
      payload: Buffer.from('This is not gzip.'),
      reason: /gzip|header|compressed/,
    },
  ])('refuses an invalid native compressed request with $encoding', async ({ encoding, payload, reason }) => {
    const errors: string[] = []
    const prompts: string[] = []
    const pending = runStreamBody(async (prompt) => {
      prompts.push(prompt)
      return { text: 'An invalid compressed frame must not reach this answer.' }
    }, undefined, undefined, {
      payload,
      flags: 1,
      errors,
      ...(encoding === undefined
        ? {}
        : { encoding }),
    })
    await expect(pending).rejects.toThrow('fetch failed')
    expect(prompts).toEqual([])
    expect(errors).toHaveLength(1)
    expect(errors[0]).toMatch(reason)
  })
})

/** One check of the instruction files that a surface asked its guard for. */
interface InstructionFileCheck {
  context: ModelRequestContext
  files: NativeInstructionFile[]
  policy: RunRootSentinelPolicy
}

/** A guard that records each check and refuses nothing. */
function recordingGuard(checks: InstructionFileCheck[] = []): InstructionFileGuard {
  return {
    check: (context, files, policy) => checks.push({
      context,
      files: files.map(file => ({ ...file })),
      policy,
    }),
  }
}

/**
 * A Cursor surface on a server of its own. Each run sends the opening frame and the CLI's answer to the request context
 * query that the surface sends at the start of each turn, with `rules`.
 */
async function startOwnedCursor(host: MockModelScriptHost, guard: InstructionFileGuard = recordingGuard()) {
  const surface = createCursorSurface(host, guard)
  /** One entry for each request whose handling ended: true when the surface owned it. */
  const settled: boolean[] = []
  const server = createServer((request, response) => {
    void surface.handleHttp(request, response, new URL(request.url ?? '/', 'http://mock.invalid')).then((owned) => {
      settled.push(owned)
      if (!owned)
        response.writeHead(404).end()
    }).catch((error: unknown) => response.destroy(error instanceof Error
      ? error
      : new Error(String(error))))
  })
  await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve))
  close.push(() => new Promise<void>((resolve) => {
    surface.close()
    server.closeAllConnections()
    server.close(() => resolve())
  }))
  const { port } = server.address() as AddressInfo
  const url = `http://127.0.0.1:${port}`
  return {
    surface,
    url,
    settled,
    run: async (conversationID: string, prompt: string, signal?: AbortSignal, rules: readonly { path: string, content: string }[] = [], laterRules: readonly (readonly NativeInstructionFile[])[] = [], executions: readonly Uint8Array[] = []) => {
      const opening = clientMessageWithPrompt(prompt)
      const runRequest = descend(opening, [1])
      if (!runRequest)
        throw new Error('The test opening frame has no Run request.')
      const nativeRun = encodeLengthDelimited(1, Buffer.concat([
        Buffer.from(runRequest),
        Buffer.from(encodeStringField(5, conversationID)),
      ]))
      const response = await fetch(`${url}${CURSOR_RUN_PATH}`, {
        method: 'POST',
        headers: { 'content-type': 'application/connect+proto' },
        // The surface numbers its first query of the turn 301.
        body: Buffer.concat([
          Buffer.from(connectFrame(nativeRun)),
          Buffer.from(connectFrame(cursorRequestContextReply(301, rules))),
          ...laterRules.map((given, index) => Buffer.from(connectFrame(cursorRequestContextReply(302 + index, given)))),
          ...executions.map(frame => Buffer.from(connectFrame(frame))),
        ]),
        ...(signal
          ? { signal }
          : {}),
      })
      return Buffer.from(await response.arrayBuffer())
    },
  }
}

function cursorScriptHost(registered: Set<string>, contexts: ModelRequestContext[], answerFor: (context: ModelRequestContext) => MockModelStep | undefined = context => ({ text: context.userText })) {
  const host: MockModelScriptHost = {
    hasScenario: id => registered.has(id),
    select: (context, capabilities) => {
      contexts.push(context)
      expect(capabilities).toEqual({ allowServiceToolMetadata: true })
      const step = answerFor(context)
      if (!registered.has(context.scenarioID ?? '') || !step)
        return { kind: 'missing', message: 'No actual scripted answer.' }
      return {
        kind: 'step',
        step,
        isClosed: () => !registered.has(context.scenarioID ?? ''),
        holdGate: async () => true,
        // The step's delay, which ends early, with false, when the client disconnects.
        holdStep: transport => waitUnlessDisconnected(step.delayMs ?? 0, transport),
        stream: (response, request) => {
          expect(request).toBeDefined()
          return createModelStream(response, step.stream)
        },
        bufferGeneration: async () => true,
        recordHttpResponse: () => {},
        recordServiceError: () => {},
      } satisfies SelectedModelAnswer
    },
  }
  return host
}

describe('createCursorSurface', () => {
  it('retains only the last completed executions in their own conversation and scenario', async () => {
    const contexts: ModelRequestContext[] = []
    const scenario = 'surface-receipts'
    const owned = await startOwnedCursor(cursorScriptHost(new Set([scenario]), contexts, (context) => {
      const calls = context.userText.startsWith('Run A')
        ? ['first', 'failed']
        : context.userText.startsWith('Run B')
          ? ['incomplete', 'pending']
          : []
      return {
        text: 'Exit code: 0\nassistant copy',
        toolCalls: calls.map(id => bashToolCall(AgentProvider.CURSOR, id, 'pwd')),
      }
    }))
    const reply = (id: number, callId: string, stdout: string, code = 0) => executionReplyFrame(id, 2, code ? 2 : 1, concatBytes([
      encodeVarintField(3, code),
      encodeStringField(5, stdout),
    ]), callId)
    const first = mockScenarioPrompt(scenario, 'Run A')
    const completed = [
      {
        callId: 'first',
        kind: 'shell',
        success: true,
        text: 'Exit code: 0\nfirst stdout',
        exitCode: 0,
      },
      {
        callId: 'failed',
        kind: 'shell',
        success: false,
        text: 'Exit code: 7\nfailed stdout',
        exitCode: 7,
      },
    ]
    await owned.run('one', first, undefined, [], [], [
      reply(302, 'first', 'first stdout'),
      reply(303, 'failed', 'failed stdout', 7),
    ])
    await owned.run('one', 'Run B', undefined, [], [], [
      reply(302, 'incomplete', 'partial stdout'),
    ])
    await owned.run('two', mockScenarioPrompt(scenario, 'Another conversation.'))
    await owned.run('one', 'Run C')
    await owned.run('one', first, undefined, [], [], [
      reply(302, 'first', 'new stdout'),
      reply(303, 'failed', 'second stdout'),
    ])
    owned.surface.clearScenario(scenario)
    await owned.run('one', mockScenarioPrompt(scenario, 'After reset.'))
    expect(contexts[1]?.serverContext).toHaveProperty('previousExecutions', completed)
    expect(contexts[2]?.serverContext).not.toHaveProperty('previousExecutions')
    expect(contexts[3]?.serverContext).toHaveProperty('previousExecutions', completed)
    expect(contexts[3]?.serverContext?.messages).toHaveLength(2)
    expect(contexts[4]?.serverContext).not.toHaveProperty('previousExecutions')
    expect(contexts[5]?.serverContext).toEqual({ conversationId: 'one', messages: [] })
  })

  it('preserves actual native body fields and keeps request metadata outside the body', async () => {
    const contexts: ModelRequestContext[] = []
    const owned = await startOwnedCursor(cursorScriptHost(new Set(['surface-native']), contexts))
    const prompt = mockScenarioPrompt('surface-native', 'Actual native prompt.')
    const bytes = await owned.run('actual-conversation', prompt)
    expect(updateKinds(bytes)).toContain('textDelta')
    expect(contexts).toHaveLength(1)
    expect(contexts[0]).toMatchObject({
      protocol: 'openai-responses',
      path: CURSOR_RUN_PATH,
      systemText: '',
      userText: prompt,
      scenarioID: 'surface-native',
    })
    expect(contexts[0]?.body).toEqual({ prompt, attachments: [], conversationId: 'actual-conversation' })
    expect(contexts[0]?.nativeRequest).toBeDefined()
    expect(contexts[0]?.serverContext).toEqual({ conversationId: 'actual-conversation', messages: [] })
  })

  it('retains registered exhausted context and does not route an unregistered conversation', async () => {
    const contexts: ModelRequestContext[] = []
    const registered = new Set(['registered-exhausted'])
    let supply = false
    const owned = await startOwnedCursor(cursorScriptHost(registered, contexts, context => supply
      ? { text: context.userText }
      : undefined))
    await owned.run('exhausted-id', mockScenarioPrompt('registered-exhausted', 'No step remains.'))
    await owned.run('unregistered-id', mockScenarioPrompt('unregistered-now', 'This scenario does not exist.'))
    registered.add('unregistered-now')
    supply = true
    await owned.run('exhausted-id', 'Bare registered continuation.')
    await owned.run('unregistered-id', 'Bare unknown continuation.')
    expect(contexts[2]).toHaveProperty('scenarioID', 'registered-exhausted')
    expect(contexts[2]?.serverContext).toEqual({ conversationId: 'exhausted-id', messages: [] })
    expect(contexts[3]).toHaveProperty('scenarioID', 'ambient')
    expect(contexts[3]).not.toHaveProperty('serverContext')
  })

  it('separates native IDs and clears both completed history and scenario routing', async () => {
    const contexts: ModelRequestContext[] = []
    const registered = new Set(['surface-history'])
    const owned = await startOwnedCursor(cursorScriptHost(registered, contexts))
    const first = mockScenarioPrompt('surface-history', 'First native turn.')
    await owned.run('one', first)
    await owned.run('two', mockScenarioPrompt('surface-history', 'Other native turn.'))
    await owned.run('one', 'Bare next turn.')
    expect(contexts[1]?.serverContext?.messages).toEqual([])
    expect(contexts[2]?.serverContext?.messages).toEqual([
      { role: 'user', content: first },
      { role: 'assistant', content: first },
    ])
    registered.delete('surface-history')
    owned.surface.clearScenario('surface-history')
    await owned.run('one', 'After scenario deletion.')
    expect(contexts[3]).toHaveProperty('scenarioID', 'ambient')
    expect(contexts[3]).not.toHaveProperty('serverContext')
    registered.add('surface-history')
    await owned.run('one', mockScenarioPrompt('surface-history', 'Fresh registered turn.'))
    expect(contexts[4]?.serverContext?.messages).toEqual([])
    owned.surface.close()
    await owned.run('one', 'After Surface close.')
    expect(contexts[5]).toHaveProperty('scenarioID', 'ambient')
    expect(contexts[5]).not.toHaveProperty('serverContext')
  })

  // An interrupt closes the Run exchange. Every other surface then stops its delay at once.
  it('stops a delayed step when the client disconnects, rather than holding the exchange for the whole delay', async () => {
    const contexts: ModelRequestContext[] = []
    const owned = await startOwnedCursor(cursorScriptHost(new Set(['surface-delayed']), contexts, () => ({ text: 'Never sent', delayMs: 60_000 })))
    const controller = new AbortController()
    const run = owned.run('delayed-conversation', mockScenarioPrompt('surface-delayed', 'Cancel me.'), controller.signal)
    await expect.poll(() => contexts.length).toBe(1)
    controller.abort()
    await expect(run).rejects.toMatchObject({ name: 'AbortError' })
    await expect.poll(() => owned.settled.length).toBe(1)
    expect(owned.settled[0]).toBe(true)
  })

  it('checks the rules of each turn as a known escape, and records them on the witness of the turn', async () => {
    const contexts: ModelRequestContext[] = []
    const checks: InstructionFileCheck[] = []
    const owned = await startOwnedCursor(cursorScriptHost(new Set(['surface-rules']), contexts), recordingGuard(checks))
    const rules = [
      { path: '/run-root/AGENTS.md', content: 'LEAPMUXE2EANCESTORINSTRUCTIONS' },
      { path: '/run-root/1/work/AGENTS.md', content: 'PROJECT_RULE' },
    ]
    const prompt = mockScenarioPrompt('surface-rules', 'Read the project rules.')
    expect(updateKinds(await owned.run('rules-conversation', prompt, undefined, rules))).toContain('textDelta')
    expect(checks).toEqual([
      { context: contexts[0], files: rules, policy: 'known-escape' },
    ])
    expect(checks[0]?.context).toMatchObject({ scenarioID: 'surface-rules', userText: prompt })
    expect(contexts[0]?.nativeRequest?.contextRules).toEqual(rules)
  })

  it('checks the rules also of a turn that no scenario answers', async () => {
    const contexts: ModelRequestContext[] = []
    const checks: InstructionFileCheck[] = []
    const owned = await startOwnedCursor(cursorScriptHost(new Set(), contexts), recordingGuard(checks))
    const rules = [
      { path: '/elsewhere/AGENTS.md', content: 'OUTSIDE' },
    ]
    const bytes = await owned.run('unmatched-conversation', 'A bare prompt with no marker.', undefined, rules)
    expect(updateKinds(bytes)).not.toContain('textDelta')
    expect(checks.map(check => ({ files: check.files, scenarioID: check.context.scenarioID }))).toEqual([
      { files: rules, scenarioID: 'ambient' },
    ])
  })

  it('checks every scripted context reply and keeps the latest rules on the original turn witness', async () => {
    const contexts: ModelRequestContext[] = []
    const checks: InstructionFileCheck[] = []
    const owned = await startOwnedCursor(cursorScriptHost(new Set(['surface-later-rules']), contexts, () => ({
      text: 'Rules answer',
      toolCalls: [
        cursorRequestContextToolCall('context-first'),
        cursorRequestContextToolCall('context-second'),
      ],
    })), recordingGuard(checks))
    const initial = [
      { path: '/run-root/work/AGENTS.md', content: 'Initial rules.' },
    ]
    const later = [
      { path: '/outside/CLAUDE.md', content: 'Outside rules.' },
    ]

    await owned.run('later-rules-conversation', mockScenarioPrompt('surface-later-rules', 'Read every context reply.'), undefined, initial, [later, []])

    expect(checks.map(check => check.files)).toEqual([initial, later, []])
    expect(checks.every(check => check.context === contexts[0] && check.policy === 'known-escape')).toBe(true)
    expect(contexts[0]?.nativeRequest?.contextRules).toEqual([])
  })

  it('leaves unrelated paths unanswered and never selects a script for startup calls', async () => {
    const contexts: ModelRequestContext[] = []
    const owned = await startOwnedCursor(cursorScriptHost(new Set(), contexts))
    expect((await fetch(`${owned.url}/v1/chat/completions`)).status).toBe(404)
    const startup = await fetch(`${owned.url}/aiserver.v1.AiService/GetUserSettings`, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: '{}',
    })
    expect(startup.status).toBe(200)
    expect(await startup.json()).toEqual({})
    expect(contexts).toEqual([])
  })
})
