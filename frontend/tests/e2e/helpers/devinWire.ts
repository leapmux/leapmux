/**
 * The protobuf messages of the Windsurf API server that the Devin CLI calls, as far as the mock needs them.
 *
 * The field numbers come from the message types that Devin Desktop 3.17.20 ships for this service. The requests of
 * `devin acp` 3000.17.20 confirm the fields that the decoders read, and the CLI accepts each encoded reply. Each constant
 * table below states the message that its numbers belong to.
 */
import { isObject } from '../../../src/lib/jsonPick'
import { concatBytes, encodeBoolField, encodeLengthDelimited, encodeStringField, encodeVarintField, protobufBytes, protobufNumber, protobufRepeated, protobufString, readProtobufFields } from './protobufWire'

/** One model of the account. The service states one entry for each combination of a family, an effort, and a speed. */
export interface DevinModelVariant {
  /** The identifier that a chat request states. */
  uid: string
  label: string
  /** The family that the model option of the CLI lists. The variants of one family share it. */
  family: string
  familyLabel: string
  /** The effort of the variant, in the words of the CLI. A family without efforts omits it. */
  effort?: string
  /** The position of the effort in its ladder, from 1. */
  effortOrder?: number
  /** Whether the family has a fast variant, and whether this variant is the fast one. */
  fast?: boolean
  /** The variant that the CLI selects for its family. */
  isDefault?: boolean
  images?: boolean
}

/** The context window that each mock model states. */
export const DEVIN_CONTEXT_WINDOW = 200_000

/** `exa.codeium_common_pb.ClientModelConfig.model_provider` and `.api_provider` of an ordinary hosted model. */
const MODEL_PROVIDER = 3
const MODEL_PRICING = 4

function message(field: number, ...parts: Uint8Array[]): Uint8Array {
  return encodeLengthDelimited(field, concatBytes(parts))
}

/** One control of `ModelFamily.entries`: 1 is a ladder of named values, and 2 is a switch. */
function familyControl(key: string, order: number, control: 1 | 2, name?: string): Uint8Array {
  return message(2, encodeStringField(1, key), message(2, encodeVarintField(1, order), ...(name === undefined
    ? []
    : [
        encodeStringField(2, name),
      ]), encodeVarintField(3, control)))
}

/** One `exa.codeium_common_pb.ClientModelConfig`. */
function encodeModel(model: DevinModelVariant): Uint8Array {
  const images = model.images !== false
  const controls = [
    ...(model.effort === undefined
      ? []
      : [
          familyControl('Effort', model.effortOrder ?? 1, 1, model.effort),
        ]),
    ...(model.fast === undefined
      ? []
      : [
          familyControl('Fast Mode', model.fast ? 1 : 0, 2),
        ]),
  ]
  return concatBytes([
    encodeStringField(1, model.label),
    message(2, encodeStringField(3, model.uid)),
    encodeBoolField(5, images),
    encodeVarintField(10, MODEL_PROVIDER),
    encodeVarintField(13, 1),
    encodeVarintField(14, MODEL_PRICING),
    encodeVarintField(18, DEVIN_CONTEXT_WINDOW),
    encodeStringField(22, model.uid),
    // `model_info`: the limits and the features of the model.
    message(
      23,
      encodeVarintField(3, 2),
      encodeVarintField(4, DEVIN_CONTEXT_WINDOW),
      message(6, encodeVarintField(2, 1), encodeBoolField(11, images), encodeVarintField(12, 1), encodeVarintField(13, 1), encodeVarintField(15, 1), encodeVarintField(21, 1), encodeVarintField(24, 1), encodeVarintField(25, 1), encodeBoolField(29, images)),
      encodeVarintField(7, 4),
      encodeStringField(8, model.uid),
      encodeVarintField(9, 1),
      encodeVarintField(13, 32_000),
      encodeStringField(17, model.uid),
      encodeStringField(23, model.family),
    ),
    message(30, encodeStringField(1, model.familyLabel), ...controls, encodeBoolField(3, model.isDefault === true)),
    encodeBoolField(31, model.isDefault === true),
  ])
}

/** `GetCliModelConfigsResponse`: the catalog, the model of a new session, and the model of a subagent. */
export function encodeDevinModelConfigs(catalog: { models: readonly DevinModelVariant[], defaultModel: string, subagentModel: string }): Uint8Array {
  return concatBytes([
    ...catalog.models.map(model => encodeLengthDelimited(1, encodeModel(model))),
    message(3, encodeStringField(3, catalog.defaultModel)),
    encodeStringField(4, catalog.subagentModel),
  ])
}

/**
 * `GetCliTeamSettingsResponse` of an account that may use each feature of the CLI.
 *
 * Field 28, `attribution_enabled`, stays 0. With attribution on, the CLI reverts an edit when its attribution call fails.
 */
export function encodeDevinTeamSettings(nowSeconds: number): Uint8Array {
  return concatBytes([
    encodeVarintField(1, 1),
    encodeVarintField(4, 1),
    message(6, encodeVarintField(1, nowSeconds)),
    encodeVarintField(12, 1),
    encodeVarintField(22, 1),
  ])
}

/** The quota of the mock account. */
export interface DevinQuota {
  dailyRemainingPercent: number
  weeklyRemainingPercent: number
  /** Unix seconds. */
  dailyReset: number
  weeklyReset: number
}

/** `GetUserStatusResponse`: one account on a paid plan, with its quota. */
export function encodeDevinUserStatus(quota: DevinQuota, nowSeconds: number): Uint8Array {
  const plan = concatBytes([
    encodeVarintField(1, 2),
    encodeStringField(2, 'Pro'),
    encodeVarintField(7, DEVIN_CONTEXT_WINDOW),
    encodeVarintField(12, 500),
    encodeVarintField(19, 1),
    encodeVarintField(32, 1),
    encodeVarintField(35, 2),
  ])
  const planStatus = concatBytes([
    encodeLengthDelimited(1, plan),
    message(2, encodeVarintField(1, nowSeconds - 86_400)),
    message(3, encodeVarintField(1, nowSeconds + 20 * 86_400)),
    encodeVarintField(8, 500),
    encodeVarintField(14, quota.dailyRemainingPercent),
    encodeVarintField(15, quota.weeklyRemainingPercent),
    encodeVarintField(17, quota.dailyReset),
    encodeVarintField(18, quota.weeklyReset),
  ])
  return concatBytes([
    message(
      1,
      encodeVarintField(1, 1),
      encodeVarintField(2, 1),
      encodeStringField(3, 'LeapMux E2E'),
      encodeStringField(5, 'leapmux-e2e-team'),
      encodeVarintField(6, 2),
      encodeStringField(7, 'e2e@example.invalid'),
      encodeVarintField(10, 2),
      encodeLengthDelimited(13, planStatus),
      encodeStringField(36, 'leapmux-e2e-user'),
    ),
    encodeLengthDelimited(2, plan),
  ])
}

/** The values of `StopReason` that the mock sends. */
const STOP_REASON = {
  stop: 2,
  max_tokens: 3,
  tool_use: 10,
  refusal: 11,
} as const
export type DevinStopReason = keyof typeof STOP_REASON

/** One call of a tool. `args` is the JSON text of the arguments, or the raw input of a custom tool. */
export interface DevinToolCall {
  id: string
  name: string
  args: string
  custom?: boolean
}

/** The tokens of one answer. Each count leaves out the others: the CLI adds the two cache counts to the input. */
export interface DevinTokenUsage {
  input: number
  output: number
  cacheRead: number
  cacheWrite: number
}

/** One part of an answer. */
export interface DevinChatDelta {
  messageID?: string
  text?: string
  thinking?: string
  toolCalls?: readonly DevinToolCall[]
  stop?: DevinStopReason
  usage?: DevinTokenUsage
}

/** One `GetChatMessageResponse`. */
export function encodeDevinChatDelta(delta: DevinChatDelta, nowSeconds: number): Uint8Array {
  const { messageID, stop, text, thinking, usage } = delta
  return concatBytes([
    ...(messageID === undefined
      ? []
      : [
          encodeStringField(1, messageID),
          encodeStringField(17, messageID),
        ]),
    message(2, encodeVarintField(1, nowSeconds)),
    ...(text === undefined
      ? []
      : [
          encodeStringField(3, text),
        ]),
    ...(stop === undefined
      ? []
      : [
          encodeVarintField(5, STOP_REASON[stop]),
        ]),
    ...(delta.toolCalls ?? []).map(call => message(6, encodeStringField(1, call.id), encodeStringField(2, call.name), encodeStringField(3, call.args), encodeBoolField(6, call.custom === true))),
    ...(usage === undefined
      ? []
      : [
          message(7, encodeVarintField(2, usage.input), encodeVarintField(3, usage.output), encodeVarintField(4, usage.cacheWrite), encodeVarintField(5, usage.cacheRead)),
        ]),
    ...(thinking === undefined
      ? []
      : [
          encodeStringField(9, thinking),
        ]),
  ])
}

/** The verdicts of `JudgeToolCall`, which judges each call in the Smart mode. */
export const DEVIN_JUDGMENTS = { approve: 1, ask: 2, deny: 3 } as const
export type DevinJudgment = keyof typeof DEVIN_JUDGMENTS

/** One `JudgeToolCallResponse`. */
export function encodeDevinJudgment(judgment: DevinJudgment, reason: string): Uint8Array {
  return concatBytes([
    message(1, encodeVarintField(1, DEVIN_JUDGMENTS[judgment]), encodeStringField(2, reason)),
    encodeStringField(2, 'leapmux-e2e-judgment'),
  ])
}

/** One page of a web search. */
export interface DevinWebPage {
  url: string
  title: string
  summary: string
}

/** One `GetWebSearchResultsResponse`. */
export function encodeDevinWebSearch(pages: readonly DevinWebPage[]): Uint8Array {
  return concatBytes(pages.map(page => message(1, encodeStringField(1, page.url), encodeStringField(2, page.summary), encodeStringField(3, page.url), encodeStringField(4, page.title), encodeStringField(7, page.summary))))
}

/** The values of `ChatMessagePrompt.source`. */
const SOURCE_ROLES: Readonly<Record<number, DevinChatMessage['role']>> = {
  1: 'user',
  2: 'assistant',
  4: 'tool',
  5: 'system',
}

/** One message of the conversation that a request holds. */
export interface DevinChatMessage {
  role: 'user' | 'assistant' | 'tool' | 'system'
  text: string
  thinking?: string
  toolCalls: DevinToolCall[]
  toolCallID?: string
  images: { data: string, mimeType: string }[]
}

/** One tool that a request offers. `schema` is the JSON schema of the arguments, or undefined for a custom tool. */
export interface DevinToolDefinition {
  name: string
  description: string
  schema?: unknown
  custom: boolean
}

/** The part of one `GetChatMessageRequest` that a script reads. */
export interface DevinChatRequest {
  model: string
  system: string
  messages: DevinChatMessage[]
  tools: DevinToolDefinition[]
}

function decodeToolCall(bytes: Uint8Array): DevinToolCall {
  const fields = readProtobufFields(bytes)
  return {
    id: protobufString(fields, 1) ?? '',
    name: protobufString(fields, 2) ?? '',
    args: protobufString(fields, 3) ?? '',
    custom: protobufNumber(fields, 6) === 1,
  }
}

/** One `exa.chat_pb.ChatMessagePrompt`. */
function decodeMessage(bytes: Uint8Array): DevinChatMessage {
  const fields = readProtobufFields(bytes)
  const source = protobufNumber(fields, 2)
  const role = source === undefined
    ? undefined
    : SOURCE_ROLES[source]
  if (role === undefined)
    throw new Error(`The Devin chat message has an unknown source: ${source}.`)
  const thinking = protobufString(fields, 11)
  const toolCallID = protobufString(fields, 7)
  return {
    role,
    text: protobufString(fields, 3) ?? '',
    ...(thinking
      ? { thinking }
      : {}),
    toolCalls: protobufRepeated(fields, 6).map(decodeToolCall),
    ...(toolCallID
      ? { toolCallID }
      : {}),
    images: protobufRepeated(fields, 10).map((image) => {
      const imageFields = readProtobufFields(image)
      return { data: protobufString(imageFields, 1) ?? '', mimeType: protobufString(imageFields, 2) ?? '' }
    }),
  }
}

/** One `ChatToolDefinition`. The schema arrives as JSON text. */
function decodeTool(bytes: Uint8Array): DevinToolDefinition {
  const fields = readProtobufFields(bytes)
  const custom = protobufNumber(fields, 9) === 1
  const schema = protobufString(fields, 3)
  return {
    name: protobufString(fields, 1) ?? '',
    description: protobufString(fields, 2) ?? '',
    ...(custom || !schema
      ? {}
      : {
          schema: JSON.parse(schema) as unknown,
        }),
    custom,
  }
}

/** Read one `GetChatMessageRequest`. */
export function decodeDevinChatRequest(bytes: Uint8Array): DevinChatRequest {
  const fields = readProtobufFields(bytes)
  const model = protobufString(fields, 21)
  if (!model)
    throw new Error('The Devin chat request states no model.')
  return {
    model,
    system: protobufString(fields, 2) ?? '',
    messages: protobufRepeated(fields, 3).map(decodeMessage),
    tools: protobufRepeated(fields, 10).map(decodeTool),
  }
}

/** The part of one `JudgeToolCallRequest` that a script reads. */
export interface DevinJudgmentRequest {
  toolName: string
  args: string
  messages: DevinChatMessage[]
}

/** Read one `JudgeToolCallRequest`. */
export function decodeDevinJudgmentRequest(bytes: Uint8Array): DevinJudgmentRequest {
  const fields = readProtobufFields(bytes)
  const call = protobufBytes(fields, 2)
  if (call === undefined)
    throw new Error('The Devin judgment request states no tool call.')
  const callFields = readProtobufFields(call)
  return {
    toolName: protobufString(callFields, 1) ?? '',
    args: protobufString(callFields, 3) ?? '',
    messages: protobufRepeated(fields, 5).map(decodeMessage),
  }
}

/** The API key that a request states in its `Metadata`, its first field. */
export function devinRequestKey(bytes: Uint8Array): string | undefined {
  const metadata = protobufBytes(readProtobufFields(bytes, { lenient: true }), 1)
  return metadata === undefined
    ? undefined
    : protobufString(readProtobufFields(metadata, { lenient: true }), 3)
}

function messageContent(text: string, images: DevinChatMessage['images']): unknown {
  return images.length === 0
    ? text
    : [
        ...(text
          ? [
              { type: 'text', text },
            ]
          : []),
        ...images.map(({ data, mimeType }) => ({
          type: 'image_url',
          image_url: { url: `data:${mimeType};base64,${data}` },
        })),
      ]
}

/**
 * The messages of the user source that the CLI writes by itself: its description of the system, its skills, its rules, and a
 * change of the mode. The service marks them with no field, so their first words identify them.
 */
const CONTEXT_MESSAGE = /^\s*(?:<(?:system_info|available_skills|rules|planning_guidance)\b|The session mode has changed: )/

function chatRow(row: DevinChatMessage): Record<string, unknown> {
  return {
    // The CLI puts its own context after the prompt of the user. The developer role keeps it apart, so a reader of the user
    // turns finds only what a user wrote.
    role: row.role === 'user' && CONTEXT_MESSAGE.test(row.text)
      ? 'developer'
      : row.role,
    content: messageContent(row.text, row.images),
    ...(row.thinking === undefined
      ? {}
      : { reasoning_content: row.thinking }),
    ...(row.toolCallID === undefined
      ? {}
      : { tool_call_id: row.toolCallID }),
    ...(row.toolCalls.length === 0
      ? {}
      : {
          tool_calls: row.toolCalls.map(call => call.custom
            ? {
                id: call.id,
                type: 'custom',
                custom: { name: call.name, input: call.args },
              }
            : {
                id: call.id,
                type: 'function',
                function: { name: call.name, arguments: call.args },
              }),
        }),
  }
}

/**
 * The request as an OpenAI Chat Completions body.
 *
 * The script, its matchers and the assertions of the specs read that shape, so Devin needs no reader of its own.
 */
export function devinChatCompletionsBody(request: DevinChatRequest): Record<string, unknown> {
  return {
    model: request.model,
    stream: true,
    messages: [
      ...(request.system
        ? [
            { role: 'system', content: request.system },
          ]
        : []),
      ...request.messages.map(chatRow),
    ],
    tools: request.tools.map(tool => tool.custom
      ? {
          type: 'custom',
          custom: { name: tool.name, description: tool.description },
        }
      : {
          type: 'function',
          function: {
            name: tool.name,
            description: tool.description,
            parameters: isObject(tool.schema)
              ? tool.schema
              : {},
          },
        }),
  }
}

/** The model that the body of a judgment states, so a rule can select it. */
export const DEVIN_JUDGE_MODEL = 'devin-judge'

/** A judgment as a Chat Completions body: the conversation, and the judged call as its last assistant message. */
export function devinJudgmentBody(request: DevinJudgmentRequest): Record<string, unknown> {
  return devinChatCompletionsBody({
    model: DEVIN_JUDGE_MODEL,
    system: '',
    messages: [
      ...request.messages,
      {
        role: 'assistant',
        text: '',
        toolCalls: [
          { id: 'devin-judged-call', name: request.toolName, args: request.args },
        ],
        images: [],
      },
    ],
    tools: [],
  })
}
