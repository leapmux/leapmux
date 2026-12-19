import type { IncomingMessage, ServerResponse } from 'node:http'
import type { MockModelScriptHost } from './mockModelRequest'
import type { MockModelStep } from './mockModelScript'
import type { ModelStream } from './modelStream'
import { Buffer } from 'node:buffer'
import { isObject } from '../../../src/lib/jsonPick'
import { mockCredentialReceipt } from './mockCredentials'
import { readJSONBody, writeMockJSON, writeResponseHeaders } from './mockHttp'
import { lastUserText, resolveMockModelUsage, stopReasonToken, systemText } from './mockModelScript'
import { rateLimitHeaders } from './mockRateLimitHeaders'
import { bufferModelOutput } from './modelStream'

const MODEL_ROUTE = /^\/v1(?:beta)?\/models\/([\w.-]+):(streamGenerateContent|generateContent|countTokens)$/

function writeGoogleError(response: ServerResponse, code: number, status: string, message: string): void {
  writeMockJSON(response, code, {
    error: { code, status, message },
  })
}

/** Handle the native Google API through the shared scenario and accounting host. */
export async function handleGoogleModelHttp(request: IncomingMessage, response: ServerResponse, url: URL, host: MockModelScriptHost): Promise<boolean> {
  const route = MODEL_ROUTE.exec(url.pathname)
  if (!route)
    return false
  try {
    await handleGoogleRequest(request, response, url, route[1]!, route[2]!, host)
  }
  catch (error) {
    if (response.headersSent) {
      response.destroy(error instanceof Error
        ? error
        : new Error(String(error)))
    }
    else {
      writeGoogleError(response, 400, 'INVALID_ARGUMENT', error instanceof Error
        ? error.message
        : String(error))
    }
  }
  return true
}

async function handleGoogleRequest(request: IncomingMessage, response: ServerResponse, url: URL, model: string, operation: string, host: MockModelScriptHost): Promise<void> {
  if (request.method !== 'POST') {
    writeGoogleError(response, 405, 'INVALID_ARGUMENT', 'The Google model route requires POST.')
    return
  }
  const credential = mockCredentialReceipt(request.headers, url.searchParams.getAll('key'))
  if (!credential.accepted) {
    writeGoogleError(response, 401, 'UNAUTHENTICATED', 'The Google model route requires a mock credential.')
    return
  }
  const body = await readJSONBody(request)
  if (!isObject(body) || !Array.isArray(body.contents))
    throw new Error('The Google model request requires a contents array.')
  if (operation === 'countTokens') {
    // This estimate supplies metadata. It never consumes a scripted content turn.
    const totalTokens = body.contents.length === 0
      ? 0
      : Math.ceil(Buffer.byteLength(JSON.stringify(body.contents), 'utf8') / 4)
    writeMockJSON(response, 200, { totalTokens })
    return
  }
  const answer = host.select({
    protocol: 'google-generative-language',
    path: url.pathname,
    body,
    systemText: systemText('google-generative-language', body),
    userText: lastUserText('google-generative-language', body),
    mockCredential: credential,
  })
  if (answer.kind === 'missing') {
    writeGoogleError(response, 409, 'FAILED_PRECONDITION', answer.message)
    return
  }
  const { step } = answer
  answer.recordHttpResponse(response, () => step.error
    ? { code: step.error.code ?? 'UNKNOWN', message: step.error.message }
    : undefined)
  if (step.stopReason !== undefined)
    stopReasonToken('google-generative-language', step.stopReason)
  if (!await answer.holdStep({ request, response }))
    return
  if (step.error) {
    if (step.error.quotaResetAt) {
      const reset = new Date(step.error.quotaResetAt * 1000)
      const delay = `${Math.max(1, Math.ceil((reset.getTime() - Date.now()) / 1000))}s`
      writeMockJSON(response, 429, {
        error: {
          code: 429,
          status: 'RESOURCE_EXHAUSTED',
          message: step.error.message,
          details: [
            {
              '@type': 'type.googleapis.com/google.rpc.ErrorInfo',
              'reason': 'QUOTA_EXHAUSTED',
              'domain': 'cloudcode-pa.googleapis.com',
              'metadata': {
                model,
                quotaResetTimeStamp: reset.toISOString(),
                quotaResetDelay: delay,
              },
            },
            { '@type': 'type.googleapis.com/google.rpc.RetryInfo', 'retryDelay': delay },
          ],
        },
      })
      return
    }
    writeGoogleError(response, step.error.status, step.error.code ?? 'UNKNOWN', step.error.message)
    return
  }
  if (step.toolCalls?.some(tool => tool.input !== undefined || tool.namespace !== undefined))
    throw new Error('The Google model route accepts JSON function calls only.')
  await writeGoogleResponse(response, operation === 'streamGenerateContent', model, step, answer.stream(response, request))
}

function googleUsage(step: MockModelStep) {
  const { inputTokens: input, outputTokens: output, cacheReadTokens } = resolveMockModelUsage(step.usage)
  return {
    promptTokenCount: input,
    candidatesTokenCount: output,
    totalTokenCount: input + output,
    cachedContentTokenCount: cacheReadTokens,
  }
}

function googleResponse(model: string, parts: Record<string, unknown>[], step?: MockModelStep) {
  return {
    candidates: [
      {
        index: 0,
        content: { role: 'model', parts },
        ...(step
          ? { finishReason: 'STOP' }
          : {}),
      },
    ],
    modelVersion: model,
    ...(step
      ? {
          usageMetadata: googleUsage(step),
        }
      : {}),
  }
}

async function writeGoogleResponse(response: ServerResponse, streaming: boolean, model: string, step: MockModelStep, stream: ModelStream): Promise<void> {
  const tools = step.toolCalls?.map(tool => ({
    functionCall: { id: tool.id, name: tool.name, args: tool.arguments ?? {} },
  })) ?? []
  if (!streaming) {
    if (!await bufferModelOutput(stream, step))
      return
    const parts = [
      ...(step.reasoning === undefined
        ? []
        : [
            { text: step.reasoning, thought: true },
          ]),
      ...(step.text === undefined
        ? []
        : [
            { text: step.text },
          ]),
      ...tools,
    ]
    writeMockJSON(response, 200, googleResponse(model, parts, step), rateLimitHeaders(step))
    return
  }
  writeResponseHeaders(response, 200, {
    'content-type': 'text/event-stream; charset=utf-8',
    'cache-control': 'no-cache',
    ...rateLimitHeaders(step),
  })
  const emit = (parts: Record<string, unknown>[], final?: MockModelStep) => response.write(`data: ${JSON.stringify(googleResponse(model, parts, final))}\n\n`)
  for await (const text of stream.chunks(step.reasoning)) {
    emit([
      { text, thought: true },
    ])
  }
  for await (const text of stream.chunks(step.text)) {
    emit([
      { text },
    ])
  }
  if (!stream.active)
    return
  emit(tools, step)
  response.end()
}
