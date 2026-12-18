/**
 * Serve the Windsurf API server that the Devin CLI calls, with the codec of ./devinWire.
 *
 * The CLI speaks Connect over HTTP/1.1. A unary call sends and gets one protobuf message (`application/proto`).
 * `GetChatMessage` streams its answer (`application/connect+proto`): one frame for each part, and a last frame that holds
 * `{}` or an error as JSON. Native probes of `devin acp` 3000.17.20 confirmed these requirements:
 *
 * - `GetCliModelConfigs` must state at least one model. Without it, a session has no model option and no turn runs.
 * - A request with the model `session-titler` asks for a session title, in parallel with the first turn.
 * - A request with the model `compactor` asks for the summary of a compaction.
 * - In the Smart mode, `JudgeToolCall` judges each call that Devin does not allow by itself.
 *
 * The script answers each chat request and each judgment. Both reach it as a Chat Completions body. The title is the one
 * answer that this surface gives by itself, because it states nothing that a test reads.
 */
import type { IncomingMessage, ServerResponse } from 'node:http'
import type { DevinChatDelta, DevinJudgment, DevinModelVariant, DevinQuota, DevinStopReason, DevinToolCall, DevinWebPage } from './devinWire'
import type { MockModelScriptHost, MockSurface, ModelRequestContext, SelectedModelAnswer } from './mockModelRequest'
import type { MockModelCredential, MockModelDeliveredError, MockModelError, MockModelStep, MockModelToolCall } from './mockModelScript'
import type { ModelStream } from './modelStream'
import { randomUUID } from 'node:crypto'
import { gunzipSync } from 'node:zlib'
import { connectEndOfStream, connectFrame, takeConnectFrames } from './connectFrames'
import {
  decodeDevinChatRequest,
  decodeDevinJudgmentRequest,
  DEVIN_JUDGMENTS,
  devinChatCompletionsBody,
  devinJudgmentBody,
  devinRequestKey,
  encodeDevinChatDelta,
  encodeDevinJudgment,
  encodeDevinModelConfigs,
  encodeDevinTeamSettings,
  encodeDevinUserStatus,
  encodeDevinWebSearch,
} from './devinWire'
import { MODEL_KEY } from './mockAgentEnvironment'
import { MAX_MOCK_REQUEST_BYTES, readMockBody, writeMockJSON, writeResponseHeaders } from './mockHttp'
import { MOCK_SESSION_TITLE } from './mockModelScenario'
import { lastUserText, resolveMockModelUsage, systemText } from './mockModelScript'

/** The methods of the service, by the path of each one. */
const API_SERVICE = '/exa.api_server_pb.ApiServerService/'
const SEAT_SERVICE = '/exa.seat_management_pb.SeatManagementService/'
export const DEVIN_CHAT_PATH = `${API_SERVICE}GetChatMessage`
export const DEVIN_JUDGE_PATH = `${API_SERVICE}JudgeToolCall`

/** The calls that take an empty message: telemetry, and the plugins of the account. */
const DEVIN_EMPTY_METHODS: ReadonlySet<string> = new Set([
  'GetAccountManagedPlugins',
  'RecordTrajectorySegmentEvents',
  'RecordTrajectorySegmentAnalytics',
  'BatchRecordAnalyticsEvents',
  'Attribution',
])

const ADVERTISED_EFFORTS = [
  'Low',
  'Medium',
  'High',
  'XHigh',
  'Max',
] as const

/** One variant for each effort, and one more for each effort when the family has a fast mode. */
function modelFamily(family: string, familyLabel: string, efforts: readonly string[], fastMode: boolean): DevinModelVariant[] {
  return (fastMode
    ? [false, true]
    : [undefined]).flatMap(fast => efforts.map((effort, index): DevinModelVariant => ({
    uid: `${family}-${effort.toLowerCase()}${fast ? '-fast' : ''}`,
    label: `${familyLabel} ${effort}${fast ? ' Fast' : ''}`,
    family,
    familyLabel,
    effort,
    effortOrder: index + 1,
    ...(fast === undefined
      ? {}
      : { fast }),
    isDefault: effort === 'Medium' && !fast,
  })))
}

/**
 * The models of the mock account. The model option of a session lists one entry for each family, under the identifier of
 * its default variant.
 *
 * - The pinned family reasons at five levels and has a fast mode.
 * - The alternate family reasons at three levels and has no fast mode. It also runs the subagents.
 * - The plain model has one variant, so it offers no effort and no speed.
 */
export const DEVIN_MODEL_ID = 'devin-e2e-medium'
export const DEVIN_ALT_MODEL_ID = 'devin-e2e-alt-medium'
export const DEVIN_PLAIN_MODEL_ID = 'devin-e2e-plain'
export const DEVIN_MOCK_MODELS: readonly DevinModelVariant[] = [
  ...modelFamily('devin-e2e', 'Devin E2E', ADVERTISED_EFFORTS, true),
  ...modelFamily('devin-e2e-alt', 'Devin E2E Alternate', ['Low', 'Medium', 'High'], false),
  {
    uid: DEVIN_PLAIN_MODEL_ID,
    label: 'Devin E2E Plain',
    family: DEVIN_PLAIN_MODEL_ID,
    familyLabel: 'Devin E2E Plain',
  },
]

/** The remaining share of each quota window of the mock account. */
export const DEVIN_E2E_QUOTA = { dailyRemainingPercent: 73, weeklyRemainingPercent: 41 } as const

/** The model of the request for a session title, and of the request for the summary of a compaction. */
const DEVIN_TITLE_MODEL = 'session-titler'
export const DEVIN_COMPACTION_MODEL = 'compactor'

/** The page that each web search of the mock finds. */
export const DEVIN_WEB_PAGE: DevinWebPage = {
  url: 'https://example.invalid/leapmux-e2e',
  title: 'LeapMux E2E page',
  summary: 'DEVINWEBSUMMARY of the mock page.',
}

/** The credential as the CLI states it: the key twice, as the user and the password of a Basic header that it never encodes. */
const DEVIN_AUTHORIZATION = `Basic ${MODEL_KEY}-${MODEL_KEY}`

/** The codes of the Connect protocol that a status of the script equals. */
const CONNECT_CODES: Readonly<Record<number, string>> = {
  400: 'invalid_argument',
  401: 'unauthenticated',
  403: 'permission_denied',
  404: 'not_found',
  408: 'deadline_exceeded',
  409: 'aborted',
  429: 'resource_exhausted',
  500: 'internal',
  503: 'unavailable',
}
const KNOWN_CONNECT_CODES: ReadonlySet<string> = new Set(Object.values(CONNECT_CODES))

/** The error of one step, in the words of the Connect protocol. */
export function devinConnectError(error: MockModelError): MockModelDeliveredError {
  const code = error.code !== undefined && KNOWN_CONNECT_CODES.has(error.code)
    ? error.code
    : CONNECT_CODES[error.status] ?? 'unknown'
  return { code, message: error.message }
}

const nowSeconds = (): number => Math.floor(Date.now() / 1000)

function unzip(bytes: Uint8Array): Uint8Array {
  return gunzipSync(bytes, { maxOutputLength: MAX_MOCK_REQUEST_BYTES })
}

/** The one message of a unary request, or of a request whose answer streams. */
async function requestMessage(request: IncomingMessage): Promise<Uint8Array> {
  const raw = await readMockBody(request)
  const body = request.headers['content-encoding'] === 'gzip'
    ? unzip(raw)
    : raw
  if (!request.headers['content-type']?.startsWith('application/connect+proto'))
    return body
  const { frames, rest } = takeConnectFrames(body)
  const [frame] = frames
  if (frame === undefined || frames.length > 1 || rest.byteLength > 0)
    throw new Error('A streaming Devin request must hold exactly one message.')
  return frame.flags & 1
    ? unzip(frame.payload)
    : frame.payload
}

/** Whether a request holds the credential of the mock account, in its header and in its message. */
function credentialOf(request: IncomingMessage, message: Uint8Array): MockModelCredential {
  const key = devinRequestKey(message)
  if (request.headers.authorization === undefined && key === undefined)
    return { kind: 'none', accepted: false }
  return {
    kind: 'service',
    accepted: key === MODEL_KEY && request.headers.authorization === DEVIN_AUTHORIZATION,
  }
}

function writeProto(response: ServerResponse, payload: Uint8Array): void {
  writeResponseHeaders(response, 200, { 'content-type': 'application/proto' })
  response.end(payload)
}

/** Answer a unary call with an error, as the Connect protocol states one. */
function writeUnaryError(response: ServerResponse, status: number, error: MockModelDeliveredError): void {
  writeMockJSON(response, status, { ...error })
}

function contextOf(path: string, body: Record<string, unknown>, credential: MockModelCredential): ModelRequestContext {
  const protocol = 'openai-chat-completions'
  return {
    protocol,
    path,
    body,
    systemText: systemText(protocol, body),
    userText: lastUserText(protocol, body),
    mockCredential: credential,
  }
}

function devinToolCall(tool: MockModelToolCall): DevinToolCall {
  if (tool.namespace !== undefined)
    throw new Error(`The service of Devin has no tool namespace, so the tool call ${tool.name} cannot state one.`)
  return tool.input === undefined
    ? {
        id: tool.id,
        name: tool.name,
        args: JSON.stringify(tool.arguments ?? {}),
      }
    : {
        id: tool.id,
        name: tool.name,
        args: tool.input,
        custom: true,
      }
}

function stopReasonOf(step: MockModelStep): DevinStopReason {
  return step.stopReason ?? (step.toolCalls?.length
    ? 'tool_use'
    : 'stop')
}

/** Write the parts of one answer. False when the client left, and nothing more may follow. */
async function writeParts(response: ServerResponse, step: MockModelStep, stream: ModelStream): Promise<boolean> {
  const toolCalls = (step.toolCalls ?? []).map(devinToolCall)
  let opened = false
  const write = (delta: DevinChatDelta): void => {
    response.write(connectFrame(encodeDevinChatDelta(opened
      ? delta
      : {
          messageID: randomUUID(),
          ...delta,
        }, nowSeconds())))
    opened = true
  }
  for await (const thinking of stream.chunks(step.reasoning))
    write({ thinking })
  for await (const text of stream.chunks(step.text))
    write({ text })
  if (!stream.active)
    return false
  for (const toolCall of toolCalls) {
    write({
      toolCalls: [toolCall],
    })
  }
  const usage = resolveMockModelUsage(step.usage)
  write({
    stop: stopReasonOf(step),
    usage: {
      input: usage.inputTokens - usage.cacheReadTokens - usage.cacheWriteTokens,
      output: usage.outputTokens,
      cacheRead: usage.cacheReadTokens,
      cacheWrite: usage.cacheWriteTokens,
    },
  })
  return true
}

type SelectedStep = Extract<SelectedModelAnswer, { kind: 'step' }>

/** Stream the scripted answer of one chat request. */
async function answerChat(request: IncomingMessage, response: ServerResponse, answer: SelectedStep): Promise<void> {
  const { step } = answer
  const transport = { request, response }
  const error = step.error === undefined
    ? undefined
    : devinConnectError(step.error)
  answer.recordHttpResponse(response, () => error)
  if (!await answer.holdStep(transport))
    return
  writeResponseHeaders(response, 200, { 'content-type': 'application/connect+proto' })
  if (step.error !== undefined && error !== undefined) {
    if (step.error.midStream) {
      response.write(connectFrame(encodeDevinChatDelta({
        messageID: randomUUID(),
        text: 'Partial answer',
      }, nowSeconds())))
    }
    if (step.error.midStream === 'truncate')
      response.end()
    else
      response.end(connectEndOfStream({ error }))
    return
  }
  if (await writeParts(response, step, answer.stream(response, request)))
    response.end(connectEndOfStream())
}

/** The verdict that the text of a step states: the word, and the reason behind a colon. */
export function devinJudgmentOf(text: string): { judgment: DevinJudgment, reason: string } {
  const [word = '', ...reason] = text.split(':')
  const judgment = word.trim()
  if (!Object.hasOwn(DEVIN_JUDGMENTS, judgment))
    throw new Error(`The scripted judgment must start with ${Object.keys(DEVIN_JUDGMENTS).join(', ')}, not ${JSON.stringify(word)}.`)
  return {
    judgment: judgment as DevinJudgment,
    reason: reason.join(':').trim(),
  }
}

/** The service of Devin. `quota` states the reset times of the account, which default to one hour and three days from now. */
export function createDevinSurface(host: MockModelScriptHost, options: { quota?: DevinQuota } = {}): MockSurface {
  const quota = (): DevinQuota => options.quota ?? { ...DEVIN_E2E_QUOTA, dailyReset: nowSeconds() + 3_600, weeklyReset: nowSeconds() + 3 * 86_400 }

  const chat = async (request: IncomingMessage, response: ServerResponse, path: string): Promise<void> => {
    const message = await requestMessage(request)
    const chatRequest = decodeDevinChatRequest(message)
    if (chatRequest.model === DEVIN_TITLE_MODEL) {
      writeResponseHeaders(response, 200, { 'content-type': 'application/connect+proto' })
      response.write(connectFrame(encodeDevinChatDelta({
        messageID: randomUUID(),
        text: MOCK_SESSION_TITLE,
        stop: 'stop',
      }, nowSeconds())))
      response.end(connectEndOfStream())
      return
    }
    const answer = host.select(contextOf(path, devinChatCompletionsBody(chatRequest), credentialOf(request, message)))
    if (answer.kind === 'missing') {
      writeResponseHeaders(response, 200, { 'content-type': 'application/connect+proto' })
      // The CLI sends no second request after this code, so one unscripted request stays one record.
      response.end(connectEndOfStream({
        error: { code: 'permission_denied', message: answer.message },
      }))
      return
    }
    await answerChat(request, response, answer)
  }

  const judge = async (request: IncomingMessage, response: ServerResponse, path: string): Promise<void> => {
    const message = await requestMessage(request)
    const answer = host.select(contextOf(path, devinJudgmentBody(decodeDevinJudgmentRequest(message)), credentialOf(request, message)))
    if (answer.kind === 'missing') {
      writeUnaryError(response, 409, { code: 'aborted', message: answer.message })
      return
    }
    const { step } = answer
    const error = step.error === undefined
      ? undefined
      : devinConnectError(step.error)
    answer.recordHttpResponse(response, () => error)
    if (!await answer.holdStep({ request, response }))
      return
    if (step.error !== undefined && error !== undefined) {
      writeUnaryError(response, step.error.status, error)
      return
    }
    const { judgment, reason } = devinJudgmentOf(step.text ?? '')
    writeProto(response, encodeDevinJudgment(judgment, reason))
  }

  return {
    async handleHttp(request, response, url) {
      const { pathname } = url
      const service = [API_SERVICE, SEAT_SERVICE].find(prefix => pathname.startsWith(prefix))
      if (service === undefined)
        return false
      const method = pathname.slice(service.length)
      switch (method) {
        case 'GetChatMessage':
          await chat(request, response, pathname)
          return true
        case 'JudgeToolCall':
          await judge(request, response, pathname)
          return true
        case 'GetCliModelConfigs':
          writeProto(response, encodeDevinModelConfigs({ models: DEVIN_MOCK_MODELS, defaultModel: DEVIN_MODEL_ID, subagentModel: DEVIN_ALT_MODEL_ID }))
          return true
        case 'GetCliTeamSettings':
          writeProto(response, encodeDevinTeamSettings(nowSeconds()))
          return true
        case 'GetUserStatus':
          writeProto(response, encodeDevinUserStatus(quota(), nowSeconds()))
          return true
        case 'GetWebSearchResults':
          writeProto(response, encodeDevinWebSearch([DEVIN_WEB_PAGE]))
          return true
      }
      if (DEVIN_EMPTY_METHODS.has(method)) {
        writeProto(response, new Uint8Array(0))
        return true
      }
      writeUnaryError(response, 404, { code: 'unimplemented', message: `The mock serves no Devin call ${method}.` })
      return true
    },
  }
}
