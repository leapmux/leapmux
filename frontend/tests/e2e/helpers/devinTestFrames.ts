/**
 * The client side of the Devin service, for the unit tests of the mock: encoders of the requests that the CLI sends, and one
 * reader of a streamed answer. No spec imports this module.
 */
import type { DevinToolCall } from './devinWire'
import { takeConnectFrames } from './connectFrames'
import { concatBytes, encodeBoolField, encodeLengthDelimited, encodeStringField, encodeVarintField, protobufBytes, protobufNumber, protobufRepeated, protobufString, readProtobufFields } from './protobufWire'

/** `ChatMessagePrompt.source` of each role. */
const SOURCES = {
  user: 1,
  assistant: 2,
  tool: 4,
  system: 5,
} as const

export interface DevinTestMessage {
  role: keyof typeof SOURCES
  text?: string
  thinking?: string
  toolCalls?: DevinToolCall[]
  toolCallID?: string
  images?: { data: string, mimeType: string }[]
}

function encodeCall(call: DevinToolCall): Uint8Array {
  return concatBytes([
    encodeStringField(1, call.id),
    encodeStringField(2, call.name),
    encodeStringField(3, call.args),
    encodeBoolField(6, call.custom === true),
  ])
}

export function encodeTestMessage(message: DevinTestMessage): Uint8Array {
  return concatBytes([
    encodeStringField(1, 'message-id'),
    encodeVarintField(2, SOURCES[message.role]),
    encodeStringField(3, message.text ?? ''),
    ...(message.toolCalls ?? []).map(call => encodeLengthDelimited(6, encodeCall(call))),
    ...(message.toolCallID
      ? [
          encodeStringField(7, message.toolCallID),
        ]
      : []),
    ...(message.images ?? []).map(image => encodeLengthDelimited(10, concatBytes([
      encodeStringField(1, image.data),
      encodeStringField(2, image.mimeType),
    ]))),
    ...(message.thinking
      ? [
          encodeStringField(11, message.thinking),
        ]
      : []),
  ])
}

/** `Metadata` with the API key of the account. */
function metadata(apiKey: string): Uint8Array {
  return encodeLengthDelimited(1, concatBytes([
    encodeStringField(1, 'leapmux'),
    encodeStringField(3, apiKey),
  ]))
}

export interface DevinTestChat {
  model: string
  /** Undefined writes no key, as a client without an account does. */
  apiKey?: string | undefined
  system?: string
  messages: DevinTestMessage[]
  tools?: { name: string, description?: string, schema?: string, custom?: boolean }[]
}

export function encodeTestChat(chat: DevinTestChat): Uint8Array {
  return concatBytes([
    ...(chat.apiKey === undefined
      ? []
      : [
          metadata(chat.apiKey),
        ]),
    encodeStringField(2, chat.system ?? ''),
    ...chat.messages.map(message => encodeLengthDelimited(3, encodeTestMessage(message))),
    ...(chat.tools ?? []).map(tool => encodeLengthDelimited(10, concatBytes([
      encodeStringField(1, tool.name),
      encodeStringField(2, tool.description ?? ''),
      ...(tool.schema === undefined
        ? []
        : [
            encodeStringField(3, tool.schema),
          ]),
      encodeBoolField(9, tool.custom === true),
    ]))),
    encodeStringField(21, chat.model),
  ])
}

export function encodeTestJudgment(toolName: string, args: string, messages: DevinTestMessage[]): Uint8Array {
  return concatBytes([
    encodeLengthDelimited(2, concatBytes([
      encodeStringField(1, toolName),
      encodeStringField(3, args),
    ])),
    ...messages.map(message => encodeLengthDelimited(5, encodeTestMessage(message))),
  ])
}

/** One streamed answer, as the CLI reads it. */
export interface DevinTestAnswer {
  texts: string[]
  thinking: string[]
  toolCalls: DevinToolCall[]
  stop?: number
  usage?: { input?: number, output?: number, cacheWrite?: number, cacheRead?: number }
  /** The JSON of the last frame, or undefined for a stream that ended without one. */
  trailers?: unknown
}

export function readTestAnswer(bytes: Uint8Array): DevinTestAnswer {
  const answer: DevinTestAnswer = { texts: [], thinking: [], toolCalls: [] }
  const { frames, rest } = takeConnectFrames(bytes)
  if (rest.byteLength > 0)
    throw new Error('The answer ends inside a frame.')
  for (const frame of frames) {
    if (frame.flags & 2) {
      answer.trailers = JSON.parse(new TextDecoder().decode(frame.payload)) as unknown
      continue
    }
    const fields = readProtobufFields(frame.payload)
    const text = protobufString(fields, 3)
    if (text !== undefined)
      answer.texts.push(text)
    const thinking = protobufString(fields, 9)
    if (thinking !== undefined)
      answer.thinking.push(thinking)
    for (const call of protobufRepeated(fields, 6)) {
      const callFields = readProtobufFields(call)
      answer.toolCalls.push({
        id: protobufString(callFields, 1) ?? '',
        name: protobufString(callFields, 2) ?? '',
        args: protobufString(callFields, 3) ?? '',
        custom: protobufNumber(callFields, 6) === 1,
      })
    }
    const stop = protobufNumber(fields, 5)
    if (stop !== undefined)
      answer.stop = stop
    const usage = protobufBytes(fields, 7)
    if (usage !== undefined) {
      const counts = readProtobufFields(usage)
      answer.usage = {
        input: protobufNumber(counts, 2) ?? 0,
        output: protobufNumber(counts, 3) ?? 0,
        cacheWrite: protobufNumber(counts, 4) ?? 0,
        cacheRead: protobufNumber(counts, 5) ?? 0,
      }
    }
  }
  return answer
}
