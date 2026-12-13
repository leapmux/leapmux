/**
 * Serve Amp's native remote endpoints and actor loop.
 *
 * The command line interface (CLI) calls REST endpoints and a JSON-RPC WebSocket for each thread actor.
 * The remote actor controls the loop and leases local tools to the CLI executor.
 * This module selects each inference through the shared model script.
 * Native probes confirmed the following protocol requirements.
 *
 * - The actor sends an unsolicited pong text frame when a socket opens.
 *   The CLI requires that first frame before it sends a request.
 * - Message IDs use M- plus exactly 22 base62 characters.
 *   Tool-use IDs use TU- plus exactly 22 base62 characters.
 *   The CLI silently rejects other IDs, and the turn never ends.
 * - The CLI opens a thread-client socket and an executor socket.
 *   The service sends thread notifications to both sockets.
 *   Only a registered executor socket receives tool leases.
 * - The executor identifier for shell_command is async_shell_command.
 *   Other local tools retain their model identifiers.
 */
import type { Buffer } from 'node:buffer'
import type { IncomingMessage, ServerResponse } from 'node:http'
import type { Duplex } from 'node:stream'
import type { NativeInstructionFile } from './ancestorInstructions'
import type { InstructionFileGuard, MockModelScriptHost, MockSurface, ModelRequestContext, SelectedModelAnswer } from './mockModelRequest'
import type { MockModelCredential, MockModelStep, MockModelToolCall } from './mockModelScript'
import type { WebSocketConnection } from './webSocketServer'
import { createHash, randomBytes, randomUUID } from 'node:crypto'
import { fileURLToPath } from 'node:url'
// RELATIVE imports, not `~/...`. See the note in `../agentSettings.ts`.
import { AMP_TOOL_NAME } from '../../../src/components/chat/providers/amp/toolNames'
import { AMP_SHELL_TOOL, AMP_SUBAGENT_TOOL } from '../../../src/generated/contracts/amp-protocol'
import { isObject } from '../../../src/lib/jsonPick'
import { AMP_CODE_EXEC_TOOL, executeAmpCodeFixture } from './ampCodeExecution'
import { mockCredentialReceipt } from './mockCredentials'
import { readMockBody, waitUnlessDisconnected, writeMockJSON } from './mockHttp'
import { resolveMockModelUsage } from './mockModelScript'
import { bufferModelOutput, createBufferedModelStream } from './modelStream'
import { acceptWebSocket } from './webSocketServer'

/** The path prefix of the actor gateway, which the CLI derives from `RIVET_PUBLIC_ENDPOINT`. */
export const AMP_ACTOR_PATH_PREFIX = '/actors/'

/** The REST prefix of Amp's service. No other provider the mock serves uses it. */
const AMP_API_PREFIX = '/api/'

/** The test-only view of the mock's threads. */
export const AMP_E2E_THREADS_PATH = '/__e2e/amp/threads'

/** The subprotocol the actor gateway answers with. */
const RIVET_PROTOCOL = 'rivet'

/** The tools that Amp runs on its SERVER as a subagent. The mock answers each with a child inference. */
const AMP_SERVER_SUBAGENT_TOOLS: ReadonlySet<string> = new Set(Object.values(AMP_SUBAGENT_TOOL))

/**
 * The executor's name for a tool whose name differs from the model's.
 *
 * Every other local tool runs under the name the model called it by.
 */
const EXECUTOR_TOOL_NAMES: ReadonlyMap<string, string> = new Map([
  [AMP_SHELL_TOOL.ShellCommand, AMP_TOOL_NAME.AsyncShellCommand],
])

/** The mode a thread starts in when its creation states none. Amp's own default. */
const DEFAULT_AGENT_MODE = 'medium'

const BASE62 = '0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz'

/** 22 base62 characters from the given bytes. */
function base62(bytes: Uint8Array): string {
  let out = ''
  for (let index = 0; index < 22; index++)
    out += BASE62[bytes[index % bytes.length]! % 62]
  return out
}

/** A fresh message id, `M-` and 22 base62 characters. */
export function ampMessageID(): string {
  return `M-${base62(randomBytes(22))}`
}

/**
 * The tool-use id of one scripted call, `TU-` and 22 base62 characters.
 *
 * Derived from the thread and the script's own id, so a call reads the same in every
 * log of one run.
 */
export function ampToolUseID(threadID: string, scriptedID: string): string {
  return `TU-${base62(createHash('sha256').update(`${threadID}\0${scriptedID}`).digest())}`
}

/** Whether a request belongs to Amp's service. */
function isAmpPath(pathname: string): boolean {
  return pathname.startsWith(AMP_API_PREFIX) || pathname.startsWith(AMP_ACTOR_PATH_PREFIX) || pathname === AMP_E2E_THREADS_PATH
}

/** One model request the agent loop needs answered. */
export interface AmpInference {
  /** The conversation, in the Anthropic Messages shape the scenario matchers read. */
  body: { model: string, system: string, messages: Record<string, unknown>[] }
  /** The text of the last user turn. */
  userText: string
  mockCredential?: MockModelCredential
}

export interface AmpSurfaceOptions {
  /**
   * Answer one inference, or return undefined when no script supplies an answer.
   * The native service then sends an error that ends the CLI process with its reason.
   */
  answer: (inference: AmpInference, signal: AbortSignal) => Promise<MockModelStep | undefined>
  errorSent?: (inference: AmpInference, error: { code: string, message: string }) => void
  holdGeneration?: (inference: AmpInference, step: MockModelStep, signal: AbortSignal) => Promise<boolean>
  /**
   * Check the guidance files of one `executor_guidance_snapshot` frame, against the conversation of the thread when
   * the frame arrived (./ancestorInstructions.ts). The executor sends the frame after the first user message, while
   * the first inference can already run, so the check cannot join the selection of an inference.
   */
  checkGuidanceFiles: (inference: AmpInference, files: readonly NativeInstructionFile[]) => void
}

/** The model request context of one Amp inference, which the shared script matches. */
function ampRequestContext(inference: AmpInference): ModelRequestContext {
  return {
    protocol: 'anthropic-messages',
    path: AMP_ACTOR_PATH_PREFIX,
    body: inference.body,
    systemText: '',
    userText: inference.userText,
    ...(inference.mockCredential
      ? { mockCredential: inference.mockCredential }
      : {}),
  }
}

/** Project Amp actor inference into the shared script without exposing its accounting state. */
export function ampScriptOptions(host: MockModelScriptHost, instructionFiles: InstructionFileGuard): AmpSurfaceOptions {
  const requests = new WeakMap<AmpInference, Extract<SelectedModelAnswer, { kind: 'step' }>>()
  return {
    // Amp reads no sentinel file of the run root, because its environment ignores each file there (./ampEnvironment.ts).
    checkGuidanceFiles: (inference, files) => instructionFiles.check(ampRequestContext(inference), files, 'refuse'),
    answer: async (inference, signal) => {
      const answer = host.select(ampRequestContext(inference))
      if (answer.kind !== 'step')
        return undefined
      requests.set(inference, answer)
      // The gate only, not `holdStep`: the Amp surface applies a step's delay itself, after it buffers the
      // generation, because it also runs without a script host. A delay held here as well would apply twice.
      if (answer.step.gate && !await answer.holdGate(answer.step.gate, { signal }))
        return undefined
      return answer.step
    },
    errorSent: (inference, error) => requests.get(inference)?.recordServiceError({ kind: 'amp-error-set', ...error }),
    holdGeneration: async (inference, _step, signal) => {
      const answer = requests.get(inference)
      if (!answer)
        throw new Error('The native Amp generation has no selected scenario.')
      return answer.bufferGeneration(signal)
    },
  }
}

/** One thread, as a test reads it back. */
export interface AmpThreadView {
  id: string
  agentMode: string
  features: string[]
  tree: string
  title: string
  messageCount: number
  archived: boolean
}

/** A thread a test seeds, which no process of the run created. */
export interface AmpSeededThread {
  id: string
  title: string
  tree: string
  messages: Array<{ role: 'user' | 'assistant', text: string }>
  archived?: boolean
  /** Milliseconds since the epoch. Defaults to now. */
  updatedAt?: number
}

function isAmpSeededThread(value: unknown): value is AmpSeededThread {
  if (
    !isObject(value)
    || typeof value.id !== 'string'
    || value.id === ''
    || typeof value.title !== 'string'
    || typeof value.tree !== 'string'
  ) {
    return false
  }
  if (value.archived !== undefined && typeof value.archived !== 'boolean')
    return false
  if (value.updatedAt !== undefined && (typeof value.updatedAt !== 'number' || !Number.isFinite(value.updatedAt)))
    return false
  return Array.isArray(value.messages) && value.messages.every(message =>
    isObject(message) && (message.role === 'user' || message.role === 'assistant') && typeof message.text === 'string')
}

/** The Amp service: its REST paths, and the WebSocket of each thread actor. */
export interface AmpSurface extends MockSurface {
  handleHttp: (request: IncomingMessage, response: ServerResponse, url: URL) => Promise<boolean>
  handleUpgrade: (request: IncomingMessage, socket: Duplex, head: Buffer, url: URL) => boolean
  close: () => void
}

/** One content block of a thread message, in the actor's own shape. */
type ActorBlock = Record<string, unknown>

interface ActorMessage {
  role: 'user' | 'assistant'
  content: ActorBlock[]
  messageId: string
  meta?: { fromExecutorClient: true, steer?: true }
  state?: { type: 'complete', stopReason?: 'tool_use' | 'end_turn' }
}

interface ThreadSocket {
  connection: WebSocketConnection
  executor: boolean
}

interface RunningTurn {
  cancelled: boolean
  /** Settles every wait of the turn, so a cancel ends the loop at its next step. */
  abort: AbortController
}

interface ActorThread {
  id: string
  agentMode: string
  features: string[]
  seq: number
  messages: Map<string, ActorMessage>
  tree: string
  title: string
  archived: boolean
  updatedAt: number
  sockets: Set<ThreadSocket>
  turn: RunningTurn | undefined
  /** Steering messages that arrived during the turn, for its next interruption point. */
  steers: Map<string, ActorMessage>
  /** The executor's answer to each lease that waits for one. */
  leases: Map<string, (run: unknown) => void>
  mockCredential?: MockModelCredential
}

const MOCK_USER = {
  id: 'user_leapmux_e2e',
  email: 'e2e@leapmux.invalid',
  username: 'leapmux-e2e',
  displayName: 'LeapMux E2E',
  features: [],
  team: null,
}

/** Build the Amp service. */
export function createAmpSurface(options: AmpSurfaceOptions): AmpSurface {
  const threads = new Map<string, ActorThread>()

  function threadFor(id: string, agentMode?: string, features: string[] = []): ActorThread {
    let thread = threads.get(id)
    if (!thread) {
      thread = {
        id,
        agentMode: agentMode || DEFAULT_AGENT_MODE,
        features: [...features],
        seq: 0,
        messages: new Map(),
        tree: '',
        title: '',
        archived: false,
        updatedAt: Date.now(),
        sockets: new Set(),
        turn: undefined,
        steers: new Map(),
        leases: new Map(),
      }
      threads.set(id, thread)
    }
    return thread
  }

  async function handleHttp(request: IncomingMessage, response: ServerResponse, url: URL): Promise<boolean> {
    if (!isAmpPath(url.pathname))
      return false
    await answerHttp(request, response, url)
    return true
  }

  /** Answer a request on one of Amp's paths. A path that Amp does not serve gets a 404. */
  async function answerHttp(request: IncomingMessage, response: ServerResponse, url: URL): Promise<void> {
    if (url.pathname === AMP_E2E_THREADS_PATH) {
      if (request.method === 'POST') {
        const seeded = await readAmpJSON(request)
        if (!isAmpSeededThread(seeded)) {
          writeMockJSON(response, 400, { error: 'The seeded Amp thread is invalid.' })
          return
        }
        const thread = threadFor(seeded.id)
        thread.title = seeded.title
        thread.tree = seeded.tree
        thread.messages.clear()
        for (const message of seeded.messages) {
          const messageId = ampMessageID()
          thread.messages.set(messageId, {
            role: message.role,
            content: [
              { type: 'text', text: message.text, blockState: 'complete' },
            ],
            messageId,
          })
        }
        thread.seq = thread.messages.size
        thread.archived = seeded.archived === true
        thread.updatedAt = seeded.updatedAt ?? Date.now()
        writeMockJSON(response, 201, viewOf(thread))
        return
      }
      writeMockJSON(response, 200, [
        ...threads.values(),
      ].map(viewOf))
      return
    }
    if (url.pathname === '/api/thread-actors' && request.method === 'POST') {
      const body = await readAmpJSON(request)
      const features: unknown = isObject(body) && body.features !== undefined
        ? body.features
        : []
      if (!Array.isArray(features) || !features.every((feature): feature is string => typeof feature === 'string')) {
        writeMockJSON(response, 400, { error: 'Amp thread features must be an array of strings.' })
        return
      }
      const requested = isObject(body) && typeof body.threadId === 'string'
        ? body.threadId
        : ''
      const thread = threadFor(requested || `T-${randomUUID()}`, isObject(body) && typeof body.agentMode === 'string'
        ? body.agentMode
        : undefined, features)
      const credential = mockCredentialReceipt(request.headers)
      thread.mockCredential = { kind: 'service', accepted: credential.accepted }
      writeMockJSON(response, 200, {
        threadId: thread.id,
        wsToken: 'leapmux-e2e-ws-token',
        ownerUserId: MOCK_USER.id,
        threadVersion: thread.seq,
        poolName: 'leapmux-e2e',
        usesDtw: true,
        usesThreadActors: true,
        executorType: 'local-client',
        agentMode: thread.agentMode,
      })
      return
    }
    if (url.pathname === '/api/internal') {
      // An internal call answers a body that is not JSON with its default answer. Only
      // the parse failure gets that answer: a body over the size limit still fails.
      const body = request.method === 'GET'
        ? {}
        : await readAmpJSON(request).catch((error: unknown) => {
            if (error instanceof SyntaxError)
              return {}
            throw error
          })
      const method = [
        ...url.searchParams.keys(),
      ][0] ?? ''
      const params = isObject(body) && isObject(body.params)
        ? body.params
        : {}
      writeMockJSON(response, 200, internalCall(method, params))
      return
    }
    if (url.pathname === '/api/telemetry') {
      writeMockJSON(response, 200, { ok: true })
      return
    }
    writeMockJSON(response, 404, { error: `The Amp mock has no route for ${request.method ?? 'UNKNOWN'} ${url.pathname}` })
  }

  function internalCall(method: string, params: Record<string, unknown>): unknown {
    switch (method) {
      case 'getUserInfo':
        return { ok: true, result: MOCK_USER }
      case 'loadPlugins':
        return { ok: true, result: [] }
      case 'loadSkills':
        return {
          ok: true,
          result: { sources: [] },
        }
      case 'mcpListAccountServers':
        return {
          ok: true,
          result: { servers: [] },
        }
      case 'listThreads': {
        // Amp's own list keeps an archived thread out, and so does this one.
        const listed = [
          ...threads.values(),
        ]
          .filter(thread => !thread.archived && messageCount(thread) > 0)
          .sort((a, b) => b.updatedAt - a.updatedAt)
          .map(thread => ({
            id: thread.id,
            title: thread.title || null,
            userLastInteractedAt: thread.updatedAt,
            env: {
              initial: {
                trees: thread.tree
                  ? [
                      { uri: thread.tree, displayName: thread.tree.split('/').at(-1) ?? '' },
                    ]
                  : [],
              },
            },
            messageCount: messageCount(thread),
            meta: { visibility: 'private' },
          }))
        const offset = typeof params.offset === 'number'
          ? params.offset
          : 0
        const limit = typeof params.limit === 'number'
          ? params.limit
          : 200
        return {
          ok: true,
          result: {
            threads: listed.slice(offset, offset + limit),
          },
        }
      }
      case 'getThreadTail': {
        const thread = threadFor(typeof params.thread === 'string'
          ? params.thread
          : `T-${randomUUID()}`)
        return {
          ok: true,
          result: {
            thread: {
              data: {
                id: thread.id,
                v: thread.seq,
                created: thread.updatedAt,
                agentMode: thread.agentMode,
                meta: {
                  agentMode: thread.agentMode,
                  features: thread.features,
                  executorType: 'local-client',
                  usesDtw: true,
                  usesThreadActors: true,
                  visibility: 'private',
                },
              },
            },
            messages: Array.from(thread.messages.values(), ({ messageId, ...message }) => ({ protocolMessageID: messageId, ...message })),
            hasMoreBefore: false,
          },
        }
      }
      case 'archiveThread': {
        const id = typeof params.thread === 'string'
          ? params.thread
          : typeof params.threadID === 'string'
            ? params.threadID
            : ''
        const thread = threads.get(id)
        if (thread)
          thread.archived = true
        return { ok: true, result: {} }
      }
      default:
        return { ok: true, result: {} }
    }
  }

  function handleUpgrade(request: IncomingMessage, socket: Duplex, head: Buffer, url: URL): boolean {
    if (!url.pathname.startsWith(AMP_ACTOR_PATH_PREFIX))
      return false
    const threadID = url.searchParams.get('rvt-key') ?? ''
    if (threadID === '') {
      socket.end('HTTP/1.1 404 Not Found\r\nConnection: close\r\nContent-Length: 0\r\n\r\n')
      return true
    }
    const connection = acceptWebSocket(request, socket, head, {
      protocols: [RIVET_PROTOCOL],
    })
    if (!connection)
      return true
    const thread = threadFor(threadID)
    const credential = mockCredentialReceipt(request.headers)
    if (credential.kind !== 'none')
      thread.mockCredential = { kind: 'service', accepted: credential.accepted }
    const member: ThreadSocket = { connection, executor: false }
    thread.sockets.add(member)
    connection.onClose(() => thread.sockets.delete(member))
    connection.onMessage((text) => {
      void handleFrame(thread, member, text).catch((error: unknown) => {
        console.error('[amp mock] frame failed', error)
      })
    })
    // The readiness signal; see the note at the top.
    connection.send('pong')
    return true
  }

  async function handleFrame(thread: ActorThread, member: ThreadSocket, text: string): Promise<void> {
    if (text === 'ping') {
      member.connection.send('pong')
      return
    }
    let parsed: unknown
    try {
      parsed = JSON.parse(text)
    }
    catch {
      return
    }
    for (const message of Array.isArray(parsed)
      ? parsed
      : [parsed]) {
      if (isObject(message))
        handleRequest(thread, member, message)
    }
  }

  function handleRequest(thread: ActorThread, member: ThreadSocket, message: Record<string, unknown>): void {
    const params = isObject(message.params)
      ? message.params
      : {}
    const reply = (result: unknown) => {
      if (message.id !== undefined)
        member.connection.send(JSON.stringify({ jsonrpc: '2.0', id: message.id, result }))
    }
    const readEnvironment = (environment: unknown) => {
      const trees = isObject(environment) && Array.isArray(environment.trees)
        ? environment.trees
        : []
      const first = trees.find(isObject)
      if (first && typeof first.uri === 'string')
        thread.tree = first.uri
    }
    switch (message.method) {
      case 'executor_bootstrap':
      case 'executor_connect': {
        const bootstrap = message.method === 'executor_bootstrap'
        const connect = bootstrap && isObject(params.connect)
          ? params.connect
          : params
        if (bootstrap) {
          readEnvironment(params.environment)
          if (isObject(params.guidance))
            options.checkGuidanceFiles(inferenceOf(thread), guidanceFilesOf(params.guidance))
        }
        member.executor = true
        reply({ ok: true })
        notify(thread, 'executor_connected', {
          executorId: connect.clientId,
          registeredToolCount: 0,
          guidanceInventory: [],
          resumeBootstrap: false,
          executorSystemInfo: true,
        })
        return
      }
      case 'executor_guidance_snapshot':
        // The executor reads the guidance files of each directory from its working directory up to the root of the
        // file system, and it sends each one that it found.
        reply({ ok: true })
        options.checkGuidanceFiles(inferenceOf(thread), guidanceFilesOf(params))
        return
      case 'executor_environment_snapshot': {
        readEnvironment(params.environment)
        reply({ ok: true })
        return
      }
      case 'client_resume':
        member.connection.send(JSON.stringify([
          {
            type: 'agent_state',
            state: thread.turn ? 'working' : 'idle',
            agentMode: thread.agentMode,
          },
          { type: 'thread_settings', settings: {} },
          { type: 'thread_features', features: thread.features },
          { type: 'queued_messages', messages: [], openConversationBatchId: null },
          { type: 'tool_approval_queue', approvals: [] },
        ]))
        reply({ replayMessageCount: 0, storedEventCount: 0, replayThroughSeq: thread.seq })
        return
      case 'client_append_user_msg': {
        const messageId = typeof params.messageId === 'string'
          ? params.messageId
          : ampMessageID()
        reply({ ok: true })
        if (thread.messages.has(messageId) || thread.steers.has(messageId))
          return
        const content = Array.isArray(params.content)
          ? params.content.filter(isObject)
          : []
        const input: ActorMessage = {
          role: 'user',
          content,
          messageId,
          meta: { fromExecutorClient: true },
        }
        if (thread.turn) {
          // A message during a turn waits for the turn's next interruption point, as
          // Amp's own queue does. LeapMux sends one only as a steering line.
          thread.steers.set(messageId, {
            ...input,
            meta: { fromExecutorClient: true, steer: true },
          })
          return
        }
        if (!thread.title)
          thread.title = firstText(content).slice(0, 80)
        addMessage(thread, input)
        void runTurn(thread)
        return
      }
      case 'executor_tool_result': {
        reply({ ok: true })
        const callID = typeof params.toolCallId === 'string'
          ? params.toolCallId
          : ''
        notify(thread, 'executor_tool_result_ack', { toolCallId: callID })
        const waiter = thread.leases.get(callID)
        if (waiter) {
          thread.leases.delete(callID)
          waiter(params.run)
        }
        return
      }
      case 'client_cancel':
        reply({ ok: true })
        cancelTurn(thread)
        return
      default:
        reply({ ok: true })
    }
  }

  function notify(thread: ActorThread, method: string, params: Record<string, unknown>): void {
    const frame = JSON.stringify({ jsonrpc: '2.0', method, params })
    for (const member of thread.sockets)
      member.connection.send(frame)
  }

  function addMessage(thread: ActorThread, message: ActorMessage & { usage?: Record<string, unknown> }): void {
    thread.seq += 1
    thread.updatedAt = Date.now()
    const { usage: _, ...stored } = message
    thread.messages.set(message.messageId, stored)
    notify(thread, 'message_added', {
      message: {
        threadId: thread.id,
        readAt: null,
        createdAt: new Date().toISOString(),
        ...message,
      },
      seq: thread.seq,
    })
  }

  function cancelTurn(thread: ActorThread): void {
    const turn = thread.turn
    if (!turn)
      return
    turn.cancelled = true
    turn.abort.abort()
    thread.turn = undefined
    thread.steers.clear()
    thread.leases.clear()
    notify(thread, 'agent_state', { state: 'idle', agentMode: thread.agentMode })
  }

  /**
   * Send the native error that ends the CLI process.
   *
   * A failed or cancelled turn discards its steering lines.
   * A retained line would otherwise start an unscripted inference in the next turn.
   */
  function failTurn(thread: ActorThread, message: string, code: string): void {
    thread.seq += 1
    notify(thread, 'error_set', {
      seq: thread.seq,
      error: { message, code },
    })
    thread.turn = undefined
    thread.steers.clear()
    notify(thread, 'agent_state', { state: 'idle', agentMode: thread.agentMode })
  }

  async function runTurn(thread: ActorThread): Promise<void> {
    const turn: RunningTurn = {
      cancelled: false,
      abort: new AbortController(),
    }
    thread.turn = turn
    notify(thread, 'agent_state', { state: 'working', agentMode: thread.agentMode })
    try {
      await runTurnSteps(thread, turn)
    }
    catch (error) {
      if (turn.cancelled || thread.turn !== turn)
        return
      const message = error instanceof Error
        ? error.message
        : String(error)
      failTurn(thread, message, 'leapmux_e2e_mock_failure')
    }
  }

  async function waitForGeneration(inference: AmpInference, step: MockModelStep, turn: RunningTurn): Promise<boolean> {
    if (turn.cancelled)
      return false
    if (step.stream) {
      const completed = options.holdGeneration
        ? await options.holdGeneration(inference, step, turn.abort.signal)
        : await bufferModelOutput(createBufferedModelStream(turn.abort.signal, step.stream), step)
      if (!completed || turn.cancelled)
        return false
    }
    if (step.delayMs && !await waitUnlessDisconnected(step.delayMs, { signal: turn.abort.signal }))
      return false
    return !turn.cancelled
  }

  async function runTurnSteps(thread: ActorThread, turn: RunningTurn): Promise<void> {
    for (;;) {
      const inference = inferenceOf(thread)
      const step = await options.answer(inference, turn.abort.signal)
      if (turn.cancelled)
        return
      if (!step) {
        failTurn(thread, 'The mock model has no scripted answer for this request.', 'leapmux_e2e_unscripted')
        return
      }
      if (!await waitForGeneration(inference, step, turn))
        return
      if (step.error) {
        const code = step.error.code ?? 'leapmux_e2e_error'
        failTurn(thread, step.error.message, code)
        options.errorSent?.(inference, { code, message: step.error.message })
        return
      }
      const calls = (step.toolCalls ?? []).map(call => ({
        call,
        id: ampToolUseID(thread.id, call.id),
      }))
      const content: ActorBlock[] = []
      if (step.reasoning !== undefined) {
        content.push({
          type: 'thinking',
          thinking: step.reasoning,
          signature: 'leapmux-e2e-signature',
          blockState: 'complete',
        })
      }
      if (step.text !== undefined)
        content.push({ type: 'text', text: step.text, blockState: 'complete' })
      for (const { call, id } of calls) {
        content.push({
          type: 'tool_use',
          id,
          name: call.name,
          complete: true,
          input: call.arguments ?? {},
          blockState: 'complete',
        })
      }
      const messageId = ampMessageID()
      const stopReason = calls.length > 0
        ? 'tool_use'
        : (thread.steers.size === 0
            ? 'end_turn'
            : undefined)
      notify(thread, 'inference_tools', { messageId, agentMode: thread.agentMode, tools: [] })
      notify(thread, 'agent_state', { state: 'streaming', messageId, agentMode: thread.agentMode })
      addMessage(thread, {
        role: 'assistant',
        content,
        messageId,
        usage: usage(step, thread.features),
        state: {
          type: 'complete',
          ...(stopReason
            ? { stopReason }
            : {}),
        },
      })

      if (calls.length === 0) {
        // A steering line that arrived after the last tool continues the turn.
        if (flushSteers(thread))
          continue
        thread.turn = undefined
        notify(thread, 'agent_state', { state: 'idle', messageId, agentMode: thread.agentMode })
        return
      }

      notify(thread, 'agent_state', { state: 'running_tools', messageId, agentMode: thread.agentMode })
      const runs = await Promise.all(calls.map(({ call, id }) => runTool(thread, turn, call, id, messageId)))
      if (turn.cancelled)
        return
      addMessage(thread, {
        role: 'user',
        content: calls.map(({ id }, index) => ({ type: 'tool_result', toolUseID: id, run: runs[index] })),
        messageId: ampMessageID(),
      })
      flushSteers(thread)
    }
  }

  /** Put every waiting steering line into the thread. Reports whether it put any. */
  function flushSteers(thread: ActorThread): boolean {
    if (thread.steers.size === 0)
      return false
    for (const input of thread.steers.values())
      addMessage(thread, input)
    thread.steers.clear()
    return true
  }

  /**
   * Run one tool call, and return the executor's `run` record.
   *
   * A subagent tool runs HERE, as Amp runs it on its server: its prompt is one more
   * inference, and the answer's text is its report. The code_exec fixture also runs here.
   * The mock leases local tools to
   * the executor, which runs it -- after its permission rules, which is where the
   * LeapMux helper decides.
   */
  async function runTool(thread: ActorThread, turn: RunningTurn, call: MockModelToolCall, id: string, messageId: string): Promise<unknown> {
    const args = call.arguments ?? {}
    if (call.name === AMP_CODE_EXEC_TOOL)
      return executeAmpCodeFixture(args.code)
    if (AMP_SERVER_SUBAGENT_TOOLS.has(call.name)) {
      const prompt = subagentPrompt(call.name, args)
      const inference: AmpInference = {
        body: {
          model: 'mock-model',
          system: '',
          messages: [
            {
              role: 'user',
              content: [
                { type: 'text', text: prompt },
              ],
            },
          ],
        },
        userText: prompt,
        ...(thread.mockCredential
          ? { mockCredential: thread.mockCredential }
          : {}),
      }
      const step = await options.answer(inference, turn.abort.signal)
      if (!step) {
        return {
          status: 'error',
          error: { message: 'The mock model has no scripted answer for this subagent.' },
        }
      }
      if (!await waitForGeneration(inference, step, turn))
        return { status: 'cancelled', reason: 'User canceled' }
      if (step.error) {
        return {
          status: 'error',
          error: { message: step.error.message },
        }
      }
      return { status: 'done', result: step.text ?? '' }
    }
    const executor = [...thread.sockets].find(member => member.executor)
    if (!executor) {
      return {
        status: 'error',
        error: { message: 'No executor is connected to the thread.' },
      }
    }
    const result = new Promise<unknown>((resolve) => {
      thread.leases.set(id, resolve)
      turn.abort.signal.addEventListener('abort', () => resolve({ status: 'cancelled', reason: 'User canceled' }), { once: true })
    })
    executor.connection.send(JSON.stringify({
      jsonrpc: '2.0',
      method: 'tool_lease',
      params: {
        toolCallId: id,
        toolName: EXECUTOR_TOOL_NAMES.get(call.name) ?? call.name,
        args,
        messageId,
      },
    }))
    return result
  }

  return {
    handleHttp,
    handleUpgrade,
    close: () => {
      for (const thread of threads.values()) {
        if (thread.turn) {
          thread.turn.cancelled = true
          thread.turn.abort.abort()
        }
        for (const member of thread.sockets)
          member.connection.close()
      }
    },
  }
}

/**
 * The guidance files of one `executor_guidance_snapshot` frame.
 *
 * Amp 0.0.1791074829 states each file as `{ uri, content, lineCount, hash }`, with a `file://` URI. A URI that is not
 * a local file URL keeps its text as the path. That text is not an absolute path, so the check refuses it rather than
 * skip a file that it cannot place.
 */
export function guidanceFilesOf(params: Record<string, unknown>): NativeInstructionFile[] {
  const files = params.files === undefined
    ? []
    : Array.isArray(params.files)
      ? params.files
      : [params.files]
  return files.map((file) => {
    // An invalid entry has no verifiable path. Keep it so the instruction guard refuses the snapshot.
    if (!isObject(file))
      return { path: '', content: '' }
    const uri = typeof file.uri === 'string'
      ? file.uri
      : ''
    return {
      path: localFilePath(uri),
      content: typeof file.content === 'string'
        ? file.content
        : '',
    }
  })
}

/** The local path of a `file:` URI, or the URI text itself for any other URI. */
function localFilePath(uri: string): string {
  if (!uri.startsWith('file:'))
    return uri
  try {
    const parsed = new URL(uri)
    if (parsed.hostname !== '')
      return uri
    return fileURLToPath(parsed)
  }
  catch {
    // A file URL with a remote host, or a malformed one, identifies no local file.
    return uri
  }
}

/** The request of one subagent call, which its tool states under a key of its own. */
function subagentPrompt(name: string, args: Record<string, unknown>): string {
  const pick = (key: string) => (typeof args[key] === 'string'
    ? args[key] as string
    : '')
  switch (name) {
    case AMP_SUBAGENT_TOOL.Task:
      return pick('prompt')
    case AMP_SUBAGENT_TOOL.Oracle:
      return [
        pick('task'),
        pick('context'),
      ].filter(Boolean).join('\n\n')
    default:
      return [
        pick('query'),
        pick('context'),
      ].filter(Boolean).join('\n\n')
  }
}

/**
 * The conversation so far, as one Anthropic Messages request body.
 *
 * The scenario machinery reads its marker and its matchers from a model request, and
 * this is the request the loop would send. A tool result carries its run record as
 * text, which is what a matcher on the result reads.
 */
export function ampInferenceOf(messages: Iterable<{ role: string, content: readonly Record<string, unknown>[] }>): AmpInference {
  const converted = Array.from(messages, message => ({
    role: message.role,
    content: message.content.map((block) => {
      if (block.type === 'tool_result') {
        return {
          type: 'tool_result',
          tool_use_id: block.toolUseID,
          content: JSON.stringify(block.run ?? null),
        }
      }
      if (block.type === 'tool_use') {
        return {
          type: 'tool_use',
          id: block.id,
          name: block.name,
          input: block.input,
        }
      }
      if (block.type === 'thinking')
        return { type: 'thinking', thinking: block.thinking }
      return block
    }),
  }))
  const lastUser = [...converted].reverse().find(message => message.role === 'user')
  return {
    body: { model: 'mock-model', system: '', messages: converted },
    userText: lastUser
      ? lastUser.content.map(blockText).join('\n')
      : '',
  }
}

function inferenceOf(thread: ActorThread): AmpInference {
  return {
    ...ampInferenceOf(thread.messages.values()),
    ...(thread.mockCredential
      ? { mockCredential: thread.mockCredential }
      : {}),
  }
}

function blockText(block: Record<string, unknown>): string {
  if (typeof block.text === 'string')
    return block.text
  if (typeof block.content === 'string')
    return block.content
  return ''
}

function firstText(content: readonly Record<string, unknown>[]): string {
  return content.map(blockText).find(text => text.trim() !== '')?.trim() ?? ''
}

function messageCount(thread: ActorThread): number {
  return thread.messages.size
}

function viewOf(thread: ActorThread): AmpThreadView {
  return {
    id: thread.id,
    agentMode: thread.agentMode,
    features: [...thread.features],
    tree: thread.tree,
    title: thread.title,
    messageCount: messageCount(thread),
    archived: thread.archived,
  }
}

function usage(step: MockModelStep, features: readonly string[]): Record<string, unknown> {
  const { inputTokens: total, outputTokens, cacheReadTokens, cacheWriteTokens } = resolveMockModelUsage(step.usage)
  const inputTokens = Math.max(0, total - cacheReadTokens - cacheWriteTokens)
  return {
    model: 'mock-model',
    maxInputTokens: step.usage?.contextWindow ?? 200_000,
    inputTokens,
    outputTokens,
    cacheCreationInputTokens: cacheWriteTokens,
    cacheReadInputTokens: cacheReadTokens,
    totalInputTokens: inputTokens + cacheReadTokens + cacheWriteTokens,
    timestamp: new Date().toISOString(),
    features,
  }
}

/**
 * Read an Amp request body as JSON, under the shared size limit.
 *
 * An empty body reads as `{}`, because an Amp route without a body takes no
 * parameters. `readJSONBody` fails on an empty body, so the Amp routes keep this
 * rule. A body that is not JSON fails with the parser's SyntaxError.
 */
async function readAmpJSON(request: IncomingMessage): Promise<unknown> {
  const body = await readMockBody(request)
  return body.byteLength === 0
    ? {}
    : JSON.parse(body.toString('utf8'))
}
