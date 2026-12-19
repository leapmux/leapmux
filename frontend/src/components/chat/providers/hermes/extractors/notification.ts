import type { CompactionDetails, CompactionOutcome, NotificationEntry, RetryFacts } from '../../../model/notification'
import type { ParsedMessageContent } from '~/lib/messageParser'
import { HERMES_EVENT, HERMES_SESSION_OPERATION, HERMES_STATUS_KIND, HERMES_TURN_CAUSE } from '~/generated/contracts/hermes-protocol'
import { assignDefined, isObject, pickObject, pickString } from '~/lib/jsonPick'
import { retryEntry } from '../../../model/notification'
import { hermesEventPayload } from '../protocol'

/** The counter of each retry notice, such as "(attempt 2/3)" or "(cycle 1/5)". */
const RETRY_COUNT = /\((?:attempt|cycle) (\d+)\/(\d+)\)/
const RETRY_DELAY = /\b(?:in|Waiting) (\d+(?:\.\d+)?)s\b/

/** The symbol that Hermes puts before a notice for its terminal. */
const LEADING_SYMBOL = /^[^\p{L}\p{N}"'([]+/u

function plainText(text: string): string {
  return text.replace(LEADING_SYMBOL, '').trim()
}

/** A retry states its cause first, then the wait and the counter. */
function retryFacts(text: string): RetryFacts | null {
  const count = RETRY_COUNT.exec(text)
  if (!count)
    return null
  const delay = RETRY_DELAY.exec(text)
  const facts: RetryFacts = {
    attempt: Number(count[1]),
    maxAttempts: Number(count[2]),
    error: plainText(text.slice(0, count.index).split(/ — |\. /)[0] ?? ''),
  }
  assignDefined(facts, 'delayMs', delay
    ? Number(delay[1]) * 1000
    : undefined)
  return facts
}

function statusEntries(payload: Record<string, unknown>): NotificationEntry[] {
  const text = pickString(payload, 'text')
  if (payload.kind === HERMES_STATUS_KIND.Compacted) {
    return [
      {
        kind: 'compaction',
        phase: 'end',
        outcome: 'completed',
        detail: { trigger: 'auto' },
      },
    ]
  }
  const retry = payload.kind === HERMES_STATUS_KIND.Lifecycle
    ? retryFacts(text)
    : null
  if (retry) {
    return [
      retryEntry('api', retry),
    ]
  }
  const plain = plainText(text)
  return plain
    ? [
        { kind: 'text', text: plain },
      ]
    : []
}

/** The line of Hermes's spinner. The Worker stores it only when it announces another call of the model. */
function waitEntries(payload: Record<string, unknown>): NotificationEntry[] {
  const retry = retryFacts(pickString(payload, 'text'))
  return retry
    ? [
        retryEntry('api', retry),
      ]
    : []
}

/** The end of a compaction that the user asked for. */
interface ManualCompaction {
  outcome: CompactionOutcome
  detail: CompactionDetails
  error?: string
}

function tokens(text: string | undefined): number | undefined {
  return text === undefined
    ? undefined
    : Number(text.replaceAll(',', ''))
}

function manualCompaction(payload: Record<string, unknown> | undefined): ManualCompaction | null {
  if (payload?.operation !== HERMES_SESSION_OPERATION.Compress)
    return null
  const summary = pickObject(payload, 'summary') ?? undefined
  const detail: CompactionDetails = { trigger: 'manual' }
  const size = /~([\d,]+) → ~([\d,]+) tokens/.exec(pickString(summary, 'token_line'))
  assignDefined(detail, 'pre', tokens(size?.[1]))
  assignDefined(detail, 'post', tokens(size?.[2]))
  if (summary?.aborted === true)
    return { outcome: 'aborted', detail }
  if (summary?.blocked_by_data_policy === true)
    return { outcome: 'failed', detail, error: pickString(summary, 'headline') || 'The data policy of the model blocks the summary' }
  if (summary?.noop === true || summary?.refused_would_grow === true)
    return { outcome: 'skipped', detail }
  return { outcome: 'completed', detail }
}

/** The report of a background command: its id, its exit code, its command and its output. */
const PROCESS_REPORT = /^\[IMPORTANT: Background process \S+ [^\n]*?\(exit code (-?\d+)\)[^\n]*\nCommand: ([\s\S]*?)\nOutput:\n([\s\S]*?)\n?\](?:\n\n\[INTERNAL NOTIFICATION[\s\S]*)?$/

/** Why Hermes started a turn that nobody typed. */
function causeEntries(payload: Record<string, unknown>): NotificationEntry[] {
  const label = pickString(payload, 'display_text')
  const text = pickString(payload, 'text')
  if (payload.display_kind === HERMES_TURN_CAUSE.DelegationComplete) {
    return [
      {
        kind: 'subagent-report',
        ...(label
          ? { label }
          : {}),
        text: text || label,
      },
    ]
  }
  if (payload.display_kind === HERMES_TURN_CAUSE.ProcessComplete) {
    const report = PROCESS_REPORT.exec(text)
    if (report) {
      return [
        {
          kind: 'command-output',
          title: label,
          command: report[2] ?? '',
          result: {
            output: report[3] ?? '',
            exitCode: Number(report[1]),
          },
        },
      ]
    }
  }
  return label || text
    ? [
        { kind: 'text', text: label || text },
      ]
    : []
}

function compactionEntries(payload: Record<string, unknown>): NotificationEntry[] {
  const compaction = manualCompaction(payload)
  return compaction
    ? [
        { kind: 'compaction', phase: 'end', ...compaction },
      ]
    : []
}

function textEntries(...lines: readonly string[]): NotificationEntry[] {
  const text = lines.filter(line => line.trim() !== '').join('\n')
  return text
    ? [
        { kind: 'text', text },
      ]
    : []
}

function reportEntries(label: string, text: string): NotificationEntry[] {
  return text.trim()
    ? [
        {
          kind: 'subagent-report',
          ...(label
            ? { label }
            : {}),
          text,
        },
      ]
    : []
}

/** Hermes found something suspicious in the output of a tool, such as an instruction to the model. */
function outputRiskEntries(payload: Record<string, unknown>): NotificationEntry[] {
  const findings = Array.isArray(payload.findings)
    ? payload.findings.filter((finding): finding is string => typeof finding === 'string')
    : []
  const tool = pickString(payload, 'name') || 'a tool'
  return textEntries([`The output of ${tool} looks risky (${pickString(payload, 'risk') || 'unknown'})`, ...findings].join(': '))
}

/** Hermes asks for an account of a service. Its own clients show a card that LeapMux does not have. */
function connectionEntries(payload: Record<string, unknown>): NotificationEntry[] {
  const names = Array.isArray(payload.targets)
    ? payload.targets.filter(isObject).map(target => pickString(target, 'name')).filter(Boolean)
    : []
  return textEntries(`Hermes asks you to connect ${names.join(', ') || 'a service'}. Answer in the desktop app or the terminal UI of Hermes.`)
}

type NoticeReader = (payload: Record<string, unknown>) => NotificationEntry[]

/** What Hermes states to the user beside the messages of a turn, by the type of its event. */
const NOTICE_READERS: ReadonlyMap<string, NoticeReader> = new Map<string, NoticeReader>([
  [HERMES_EVENT.StatusUpdate, statusEntries],
  [HERMES_EVENT.WaitLine, waitEntries],
  [HERMES_EVENT.MessageStart, causeEntries],
  [HERMES_EVENT.SessionUpdated, compactionEntries],
  [
    HERMES_EVENT.ReviewSummary,
    payload => textEntries(pickString(payload, 'text')),
  ],
  [
    HERMES_EVENT.PluginCard,
    payload => textEntries(pickString(payload, 'text')),
  ],
  [
    HERMES_EVENT.NoticeShown,
    payload => textEntries(pickString(payload, 'text'), pickString(payload, 'detail')),
  ],
  [
    HERMES_EVENT.BackgroundAnswer,
    payload => reportEntries('Background task', pickString(payload, 'text')),
  ],
  [
    HERMES_EVENT.SideAnswer,
    payload => reportEntries(pickString(payload, 'question') || 'Side question', pickString(payload, 'text')),
  ],
  [
    HERMES_EVENT.AdvisorAnswer,
    payload => reportEntries(pickString(payload, 'label'), pickString(payload, 'text')),
  ],
  [HERMES_EVENT.OutputRisk, outputRiskEntries],
  [
    HERMES_EVENT.FreeTierChallenge,
    payload => textEntries(pickString(payload, 'message'), pickString(payload, 'url')),
  ],
  [
    HERMES_EVENT.BillingVerification,
    payload => textEntries(`Confirm the billing change with the code ${pickString(payload, 'user_code')}`, pickString(payload, 'verification_url')),
  ],
  [HERMES_EVENT.ConnectionRequest, connectionEntries],
])

/** Every row type that is a notice. The output of a typed command is a row that the Worker builds. */
export const HERMES_NOTICE_TYPES: ReadonlySet<string> = new Set<string>([
  HERMES_EVENT.CommandOutput,
  ...NOTICE_READERS.keys(),
])

export function hermesNotificationEntry(row: Record<string, unknown>): NotificationEntry[] {
  if (row.type === HERMES_EVENT.CommandOutput)
    return textEntries(pickString(row, 'output'))
  const type = pickString(row, 'type')
  const payload = hermesEventPayload(row, type)
  return payload
    ? NOTICE_READERS.get(type)?.(payload) ?? []
    : []
}

/** The compaction that a stored row proves, or null for a row that proves none. */
export function hermesCompactionBoundary(parsed: ParsedMessageContent): CompactionDetails | null {
  const row = parsed.parentObject
  if (hermesEventPayload(row, HERMES_EVENT.StatusUpdate)?.kind === HERMES_STATUS_KIND.Compacted)
    return { trigger: 'auto' }
  const manual = manualCompaction(hermesEventPayload(row, HERMES_EVENT.SessionUpdated))
  return manual?.outcome === 'completed'
    ? manual.detail
    : null
}
