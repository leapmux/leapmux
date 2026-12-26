import type { MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { ANTIGRAVITY_STEP_STATUS, ANTIGRAVITY_STEP_TYPE, ANTIGRAVITY_TOOL } from '~/generated/contracts/antigravity-protocol'
import { isObject, pickNumber, pickObject, pickString } from '~/lib/jsonPick'
import { memoizeByObject } from '~/lib/memoizeByObject'
import { retainedRowIsFinal } from '../../registry'
import { preprocessAntigravityPlannerMarkdown } from './plannerMarkdown'

export interface AntigravityStep {
  type: string
  status: string
  metadata: Record<string, unknown>
  toolCall: Record<string, unknown>
  args: Record<string, unknown>
  raw: Record<string, unknown>
}

const STEP_TYPES = new Set<string>(Object.values(ANTIGRAVITY_STEP_TYPE))

export function antigravityStepHeader(raw: Record<string, unknown> | undefined): Pick<AntigravityStep, 'type' | 'status'> | null {
  if (!raw || !isObject(raw))
    return null
  const type = pickString(raw, 'type')
  return type
    ? {
        type,
        status: pickString(raw, 'status'),
      }
    : null
}

// Match the Worker's Unicode whitespace and byte order mark handling.
const blankPlannerText = /^[\p{White_Space}\uFEFF]*$/u

export function isBlankPlannerText(text: string): boolean {
  return blankPlannerText.test(text)
}

const memoizedAntigravityPlannerThinking = memoizeByObject((raw: Record<string, unknown>) => {
  const rawThinking = pickString(pickObject(raw, 'plannerResponse'), 'thinking')
  if (isBlankPlannerText(rawThinking))
    return ''
  const processed = preprocessAntigravityPlannerMarkdown(rawThinking)
  return isBlankPlannerText(processed)
    ? ''
    : processed
})

export function antigravityPlannerThinking(raw: Record<string, unknown> | undefined): string {
  return raw
    ? memoizedAntigravityPlannerThinking(raw)
    : ''
}

const memoizedAntigravityPlannerContent = memoizeByObject((raw: Record<string, unknown>) => {
  const planner = pickObject(raw, 'plannerResponse')
  const modified = pickString(planner, 'modifiedResponse')
  const response = pickString(planner, 'response')
  const rawText = !isBlankPlannerText(modified)
    ? modified
    : !isBlankPlannerText(response)
        ? response
        : ''
  const processed = rawText
    ? preprocessAntigravityPlannerMarkdown(rawText)
    : ''
  return {
    text: !isBlankPlannerText(processed)
      ? processed
      : '',
    thinking: antigravityPlannerThinking(raw),
  }
})

export function antigravityPlannerContent(raw: Record<string, unknown> | undefined): { text: string, thinking: string } {
  return raw
    ? memoizedAntigravityPlannerContent(raw)
    : { text: '', thinking: '' }
}

export function antigravityStepDisposition(type: string): 'planner' | 'user' | 'system' | 'notification' | 'tool' {
  switch (type) {
    case ANTIGRAVITY_STEP_TYPE.PlannerResponse:
      return 'planner'
    case ANTIGRAVITY_STEP_TYPE.UserInput:
      return 'user'
    case ANTIGRAVITY_STEP_TYPE.SystemMessage:
      return 'system'
    case ANTIGRAVITY_STEP_TYPE.ErrorMessage:
    case ANTIGRAVITY_STEP_TYPE.Checkpoint:
      return 'notification'
    default:
      return 'tool'
  }
}

export function antigravityStep(raw: Record<string, unknown> | undefined): AntigravityStep | null {
  const header = antigravityStepHeader(raw)
  if (!raw || !header || !STEP_TYPES.has(header.type))
    return null
  const metadata = pickObject(raw, 'metadata') ?? {}
  const toolCall = pickObject(metadata, 'toolCall') ?? {}
  let args: Record<string, unknown> = {}
  const argumentsJson = pickString(toolCall, 'argumentsJson')
  if (argumentsJson) {
    try {
      const parsed: unknown = JSON.parse(argumentsJson)
      if (!isObject(parsed))
        return null
      args = parsed
    }
    catch {
      return null
    }
  }
  return {
    ...header,
    metadata,
    toolCall,
    args,
    raw,
  }
}

const OPEN_STATUSES = new Set<string>([
  ANTIGRAVITY_STEP_STATUS.Generating,
  ANTIGRAVITY_STEP_STATUS.Queued,
  ANTIGRAVITY_STEP_STATUS.Pending,
  ANTIGRAVITY_STEP_STATUS.Running,
  ANTIGRAVITY_STEP_STATUS.Waiting,
])

export function antigravityStepOpen(step: Pick<AntigravityStep, 'status'>): boolean {
  return OPEN_STATUSES.has(step.status)
}

/**
 * Whether one stored step is an OPEN row of its call: the step is open, and LeapMux
 * stored it with no completion. When a turn ends while a step runs, the Worker stores the
 * open step again with a completion, as the closing row, and that copy is final.
 */
export function antigravityRowOpen(step: Pick<AntigravityStep, 'status'>, completion: MessageCompletion | undefined): boolean {
  return antigravityStepOpen(step) && !retainedRowIsFinal(completion)
}

export function antigravityStepFailed(step: AntigravityStep): boolean {
  const exitCode = pickNumber(pickObject(step.raw, 'runCommand'), 'exitCode', undefined)
  return step.status === ANTIGRAVITY_STEP_STATUS.Error || step.status === ANTIGRAVITY_STEP_STATUS.Canceled || (exitCode !== undefined && exitCode !== 0)
}

export function antigravityStepDeclined(step: AntigravityStep): boolean {
  return antigravityStepFailed(step) && antigravityGenericResult(step).includes('user denied permission')
}

export function antigravityToolName(step: AntigravityStep): string {
  return pickString(step.toolCall, 'name')
}

/** The render info that the language server writes for display in a finished generic step, or null for none. */
export function antigravityRenderInfo(step: AntigravityStep): Record<string, unknown> | null {
  return pickObject(pickObject(pickObject(step.raw, 'generic'), 'result'), 'stepRenderInfo')
}

export function antigravityGenericResult(step: AntigravityStep): string {
  const generic = pickObject(step.raw, 'generic')
  const result = pickObject(generic, 'result')
  const error = pickObject(step.raw, 'error')
  return pickString(result, 'result') || pickString(generic, 'resultString') || pickString(generic, 'error')
    || pickString(error, 'userErrorMessage') || pickString(error, 'modelErrorMessage') || pickString(error, 'shortError')
    || pickString(error, 'fullError') || pickString(error, 'details')
}

export function antigravityMessageIsChildPrompt(message: Record<string, unknown> | null | undefined): boolean {
  const tool = pickObject(pickObject(pickObject(message, 'sourceMetadata'), 'tool'), 'toolCall')
  return pickString(tool, 'name') === ANTIGRAVITY_TOOL.InvokeSubagent
}
