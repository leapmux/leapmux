import type { CommandResult } from '../../../model/commandResult'
import type { CommandOutputNotificationEntry, NotificationEntry } from '../../../model/notification'
import { ANTIGRAVITY_FRAME, ANTIGRAVITY_STEP_TYPE, ANTIGRAVITY_SYSTEM_MESSAGE_EVENT_TYPE, ANTIGRAVITY_TOOL } from '~/generated/contracts/antigravity-protocol'
import { COMPACTION_FIELD } from '~/generated/contracts/session-info'
import { isObject, pickNumber, pickObject, pickString } from '~/lib/jsonPick'
import { retryEntry } from '../../../model/notification'
import { antigravityCommandOutput } from './execute'
import { preprocessAntigravityPlannerMarkdown } from './plannerMarkdown'
import { antigravityMessageIsChildPrompt, isBlankPlannerText } from './toolCommon'

const TASK_EXIT_CODE = /^Command exited with code (-?\d+)\./m
const TASK_OUTPUT_MARKER = /^Command output:\r?\n/m
const TASK_LOG_FOOTER = /\r?\n\r?\n?Log: file:\/\/[^\r\n]*$/

function commandLineFromToolCall(toolCall: Record<string, unknown> | null): string {
  const rawArgs = pickString(toolCall, 'argumentsJson')
  if (!rawArgs)
    return ''
  try {
    const parsed: unknown = JSON.parse(rawArgs)
    return isObject(parsed)
      ? pickString(parsed, 'CommandLine')
      : ''
  }
  catch {
    return ''
  }
}

function commandOutputFromTaskContent(content: string): CommandResult {
  const exitMatch = TASK_EXIT_CODE.exec(content)
  const parsedExitCode = exitMatch?.[1] !== undefined
    ? Number(exitMatch[1])
    : undefined
  const exitCode = parsedExitCode !== undefined && Number.isSafeInteger(parsedExitCode)
    ? parsedExitCode
    : undefined
  const marker = TASK_OUTPUT_MARKER.exec(content)
  let output: string
  if (marker && marker.index !== undefined)
    output = content.slice(marker.index + marker[0].length).replace(TASK_LOG_FOOTER, '')
  else if (exitCode !== undefined)
    output = ''
  else
    output = antigravityCommandOutput(content).replace(TASK_LOG_FOOTER, '')
  return {
    output,
    ...(exitCode !== undefined
      ? { exitCode }
      : {}),
  }
}

function antigravityCommandNotificationEntries(
  systemMessage: Record<string, unknown> | null,
  message: Record<string, unknown> | null,
): CommandOutputNotificationEntry[] {
  const renderInfo = pickObject(systemMessage, 'renderInfo')
  const title = pickString(renderInfo, 'title').trim()
    || pickString(pickObject(message, 'renderDetails'), 'messageTitle').trim()
    || pickString(message, 'sender').trim()
  const blocks = Array.isArray(renderInfo?.contentBlocks)
    ? renderInfo.contentBlocks
    : []
  const entries: CommandOutputNotificationEntry[] = []
  for (const block of blocks) {
    const terminal = isObject(block)
      ? pickObject(block, 'terminal')
      : null
    if (!terminal)
      continue
    const command = pickString(terminal, 'command')
    const cwd = pickString(terminal, 'cwd')
    const exitCode = pickNumber(terminal, 'exitCode', undefined)
    const result: CommandResult = {
      output: pickString(terminal, 'output'),
      ...(exitCode !== undefined
        ? { exitCode }
        : {}),
    }
    entries.push({
      kind: 'command-output',
      ...(entries.length === 0 && title
        ? { title }
        : {}),
      ...(command
        ? { command }
        : {}),
      ...(cwd
        ? { cwd }
        : {}),
      result,
    })
  }
  if (entries.length > 0)
    return entries
  if (pickString(systemMessage, 'eventType') !== ANTIGRAVITY_SYSTEM_MESSAGE_EVENT_TYPE.TaskNotification)
    return []
  const toolCall = pickObject(pickObject(pickObject(message, 'sourceMetadata'), 'tool'), 'toolCall')
  if (pickString(toolCall, 'name') !== ANTIGRAVITY_TOOL.RunCommand)
    return []
  const content = pickString(message, 'content')
  if (!content)
    return []
  const command = commandLineFromToolCall(toolCall)
  return [
    {
      kind: 'command-output',
      ...(title
        ? { title }
        : {}),
      ...(command
        ? { command }
        : {}),
      result: commandOutputFromTaskContent(content),
    },
  ]
}

export function antigravityNotificationEntry(msg: Record<string, unknown>): NotificationEntry[] {
  if (msg.name === ANTIGRAVITY_FRAME.Interaction && msg.modelRequest) {
    const request = msg.modelRequest as Record<string, unknown>
    return [
      retryEntry('api', {
        attempt: pickNumber(request, 'attempt', 0),
        maxAttempts: pickNumber(request, 'maxAttempts', 0),
      }),
    ]
  }
  if (msg.type === ANTIGRAVITY_STEP_TYPE.SystemMessage) {
    const systemMessage = pickObject(msg, 'systemMessage')
    const message = pickObject(systemMessage, 'agentMessage')
    if (message?.hideFromUser === true || antigravityMessageIsChildPrompt(message))
      return []
    const commandEntries = antigravityCommandNotificationEntries(systemMessage, message)
    if (commandEntries.length > 0)
      return commandEntries
    const rawText = pickString(message, 'content')
    const processed = !isBlankPlannerText(rawText)
      ? preprocessAntigravityPlannerMarkdown(rawText)
      : ''
    const text = !isBlankPlannerText(processed)
      ? processed
      : ''
    return text
      ? [
          {
            kind: 'subagent-report',
            ...(pickString(message, 'sender')
              ? {
                  label: pickString(message, 'sender'),
                }
              : {}),
            text,
          },
        ]
      : []
  }
  if (msg.type === ANTIGRAVITY_STEP_TYPE.Checkpoint) {
    return [
      {
        kind: 'compaction',
        phase: 'end',
        detail: {
          trigger: msg[COMPACTION_FIELD.Trigger] === 'manual'
            ? 'manual'
            : 'auto',
        },
      },
    ]
  }
  if (msg.type === ANTIGRAVITY_STEP_TYPE.ErrorMessage) {
    const error = pickObject(pickObject(msg, 'errorMessage'), 'error')
    const user = pickString(error, 'userErrorMessage').trim()
    const short = pickString(error, 'shortError').trim()
    const text = [
      user,
      short !== user
        ? short
        : '',
    ].filter(Boolean).join('\n\n')
    || pickString(error, 'modelErrorMessage').trim() || pickString(error, 'fullError').trim()
    return [
      {
        kind: 'text',
        text: text
          ? `Antigravity CLI reported an error: ${text}`
          : 'Antigravity CLI reported an error.',
      },
    ]
  }
  return []
}
