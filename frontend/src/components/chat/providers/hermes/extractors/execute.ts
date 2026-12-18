import type { CommandResult } from '../../../model/commandResult'
import type { ToolMetadataEntry } from '../../../model/toolMetadata'
import type { ExecuteRequest } from '../../../model/tools/execute'
import type { TaskRequest, TaskResult, TaskStatus } from '../../../model/tools/task'
import type { HermesToolAnswer } from '../toolAnswer'
import { HERMES_TOOL } from '~/generated/contracts/hermes-protocol'
import { isObject, pickNumber, pickString } from '~/lib/jsonPick'

/** The command of `terminal`, or the Python that the two code tools run. */
export function hermesExecuteRequest(name: string, args: Record<string, unknown>): ExecuteRequest {
  if (name !== HERMES_TOOL.Terminal) {
    return {
      command: pickString(args, 'code'),
      language: 'python',
    }
  }
  const cwd = pickString(args, 'workdir')
  return {
    command: pickString(args, 'command'),
    ...(cwd
      ? { cwd }
      : {}),
  }
}

/** The id of the process that a command left running, or ''. */
function backgroundProcess(answer: HermesToolAnswer): string {
  return pickString(answer.value, 'session_id')
}

export function hermesCommandResult(answer: HermesToolAnswer, durationSeconds: number | undefined): CommandResult {
  const value = answer.value
  if (!value) {
    return {
      output: answer.text,
      ...(answer.cut
        ? { truncated: true }
        : {}),
    }
  }
  const background = backgroundProcess(answer) !== ''
  const output = [
    pickString(value, 'output'),
    pickString(value, 'error'),
  ].filter(Boolean).join('\n')
  // The start of a background command answers 0, which is no exit of the command.
  const exitCode = background
    ? undefined
    : pickNumber(value, 'exit_code', undefined)
  return {
    output,
    ...(exitCode !== undefined
      ? { exitCode }
      : {}),
    ...(durationSeconds !== undefined && !background
      ? {
          durationMs: Math.round(durationSeconds * 1000),
        }
      : {}),
    ...(value.output_total_chars !== undefined
      ? { truncated: true }
      : {}),
  }
}

export function hermesCommandMetadata(answer: HermesToolAnswer): ToolMetadataEntry[] {
  const process = backgroundProcess(answer)
  return process
    ? [
        { label: 'Background process', value: process },
      ]
    : []
}

/** What one `process_manage` call does with a background command. */
const PROCESS_ACTIONS: ReadonlyMap<string, TaskRequest['action']> = new Map<string, TaskRequest['action']>([
  ['list', 'list'],
  ['poll', 'output'],
  ['log', 'output'],
  ['wait', 'output'],
  ['kill', 'stop'],
  ['write', 'input'],
  ['submit', 'input'],
  ['close', 'input'],
])

export function hermesProcessRequest(args: Record<string, unknown>): TaskRequest {
  const action = pickString(args, 'action')
  const taskId = pickString(args, 'session_id')
  return {
    action: PROCESS_ACTIONS.get(action) ?? 'other',
    ...(taskId
      ? { taskId }
      : {}),
    ...(action === 'wait'
      ? { block: true }
      : {}),
  }
}

function processOutcome(value: Record<string, unknown>): TaskStatus {
  switch (value.status) {
    case 'running':
      return 'running'
    case 'killed':
    case 'stopped':
      return 'stopped'
    default: {
      const code = pickNumber(value, 'exit_code', undefined)
      return code === undefined || code === 0
        ? 'completed'
        : 'failed'
    }
  }
}

/** The state of one background command, or the list of them. */
export function hermesProcessResult(answer: HermesToolAnswer): TaskResult | null {
  const value = answer.value
  if (!value)
    return null
  if (Array.isArray(value.processes)) {
    const lines = value.processes.filter(isObject).map(process => [
      pickString(process, 'session_id'),
      pickString(process, 'status'),
      pickString(process, 'command'),
    ].filter(Boolean).join('  '))
    return {
      outcome: 'completed',
      output: lines.length > 0
        ? lines.join('\n')
        : 'No background processes',
    }
  }
  const command = pickString(value, 'command')
  return {
    outcome: processOutcome(value),
    ...(command
      ? { command }
      : {}),
    output: pickString(value, 'output') || pickString(value, 'output_preview') || pickString(value, 'message'),
  }
}
