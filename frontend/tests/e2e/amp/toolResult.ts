import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import type { ManagedNativeScenarioContext, NativeToolOutcome, NativeToolResultReader } from '../helpers/nativeScenario'
import { isObject } from '../../../src/lib/jsonPick'
import { ampToolUseID } from '../helpers/ampSurface'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { nativeToolResultContent } from '../helpers/nativeToolResult'
import { pdfToolResultContent } from '../helpers/pdfPathProof'

function ampExecutorRun(
  request: MockModelRequestRecord,
  nativeCallId: string,
  readContent: (request: MockModelRequestRecord, callId: string) => unknown = nativeToolResultContent,
): Record<string, unknown> {
  let content: unknown
  try {
    content = readContent(request, nativeCallId)
  }
  catch (cause) {
    throw new Error(`Amp returned no unique executor run for ${nativeCallId}.`, { cause })
  }
  if (typeof content !== 'string')
    throw new TypeError(`Amp returned no unique executor run for ${nativeCallId}.`)
  let run: unknown
  try {
    run = JSON.parse(content)
  }
  catch {
    throw new Error(`Amp executor run ${nativeCallId} contains invalid JSON.`)
  }
  if (!isObject(run))
    throw new Error(`Amp executor run ${nativeCallId} contains no result.`)
  return run
}

/** Read one actual executor run from the recorded Amp model request. */
export function ampToolResult(request: MockModelRequestRecord, nativeCallId: string): NativeToolOutcome {
  const run = ampExecutorRun(request, nativeCallId)
  const raw = run.result ?? run.error ?? run.reason
  if (raw === undefined || raw === null)
    throw new Error(`Amp executor run ${nativeCallId} contains no result.`)
  const text = typeof raw === 'string'
    ? raw
    : JSON.stringify(raw)
  let value: unknown = raw
  if (typeof raw === 'string') {
    try {
      value = JSON.parse(raw)
    }
    catch {
      value = undefined
    }
  }
  const code = isObject(value)
    ? value.exitCode
    : undefined
  if (code !== undefined && (typeof code !== 'number' || !Number.isSafeInteger(code)))
    throw new Error('Amp returned an invalid native exit code.')
  return {
    text,
    ...(run.status === 'error'
      ? { failed: true }
      : {}),
    ...(typeof code === 'number'
      ? { exitCode: code }
      : {}),
  }
}

/** Require the successful shell executor result. Amp returns its status separately from command output. */
export function readAmpPDFToolResult(request: MockModelRequestRecord, nativeCallId: string): NativeToolOutcome {
  const run = ampExecutorRun(request, nativeCallId, pdfToolResultContent)
  const result = run.result
  if (run.status !== 'done' || Object.hasOwn(run, 'error') || !isObject(result) || result.exitCode !== 0 || typeof result.output !== 'string')
    throw new Error('The Amp PDF tool must finish with exit code zero and text output.')
  return { text: result.output, exitCode: 0 }
}

/** Resolve scripted IDs through the real Amp thread that accepted their calls. */
export function ampToolResultReader(context: ManagedNativeScenarioContext, readResult = ampToolResult): NativeToolResultReader {
  return async (request, callId) => {
    const agent = await currentNativeAgent(context)
    if (!agent.agentSessionId)
      throw new Error('Amp has no native thread for the tool result.')
    return readResult(request, ampToolUseID(agent.agentSessionId, callId))
  }
}
