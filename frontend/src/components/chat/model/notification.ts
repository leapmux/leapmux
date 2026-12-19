import type { CommandResult } from './commandResult'
import type { RateLimitInfo } from '~/models/agentSession'
import { assignDefined } from '~/lib/jsonPick'

/** The facts that a provider reports about one retry. */
export interface RetryFacts {
  attempt?: number
  maxAttempts?: number
  /** The wait before the next attempt. */
  delayMs?: number
  error?: string
  /** False states that the agent gave up. */
  willRetry?: boolean
  /** True states that the retry succeeded. */
  succeeded?: boolean
}

export type CompactionOutcome = 'completed' | 'failed' | 'aborted' | 'skipped'
export type HookOutcome = 'failed' | 'blocked' | 'timed-out' | 'continued'

/** Keep finite, non-negative token counts. An invalid count stays absent. */
export function tokenCount(n: unknown): number | undefined {
  return typeof n === 'number' && Number.isFinite(n) && n >= 0
    ? n
    : undefined
}

/** Build a retry entry with valid counters and a nonblank error. */
export function retryEntry(scope: 'api' | 'summarization', facts: RetryFacts): Extract<NotificationEntry, { kind: 'retry' }> {
  const entry: Extract<NotificationEntry, { kind: 'retry' }> = { kind: 'retry', scope }
  for (const key of ['attempt', 'maxAttempts'] as const) {
    const value = tokenCount(facts[key])
    if (value !== undefined && Number.isSafeInteger(value))
      entry[key] = value
  }
  assignDefined(entry, 'delayMs', tokenCount(facts.delayMs))
  assignDefined(entry, 'error', facts.error?.trim() || undefined)
  assignDefined(entry, 'willRetry', facts.willRetry)
  assignDefined(entry, 'succeeded', facts.succeeded)
  return entry
}

/** One settings axis that changed, already resolved to display words. */
export interface SettingChange {
  label: string
  /** The prior value, or undefined when the axis had none. */
  old?: string
  new: string
}

/** What a compaction boundary states about the context it rewrote. */
export interface CompactionDetails {
  /** What asked for the compaction: `manual`, `auto`, a provider's own word. */
  trigger?: string
  /** Tokens before the compaction. */
  pre?: number
  /** Tokens after it. */
  post?: number
}

/**
 * One entry of a notification thread, after the provider read one message.
 *
 * The shared renderer draws these; nothing below it knows a provider. `text` is the
 * escape hatch for a statement that needs no structure. Every other variant exists
 * because the FORMATTING was worth sharing: three providers formatted a rate-limit
 * tier separately, and two of them rounded the percentage differently.
 */
export type NotificationEntry
  = | { kind: 'text', text: string }
    | { kind: 'subagent-report', label?: string, text: string, status?: string }
    | CommandOutputNotificationEntry
  /**
   * A statement that COALESCES with its neighbours under one prefix. A run of
   * entries with the same `groupKey` collapses into `Prefix: a, b, c`.
   */
    | { kind: 'group', groupKey: string, prefix: string, entry: string }
    /**
     * A full-width labelled rule, drawn in the same style as a turn-end divider.
     * A loading divider uses a spinner. A completed divider uses the compaction arrow.
     */
    | { kind: 'divider', text: string, loading?: boolean }
    /**
     * One entry per rate-limit window the provider reported.
     *
     * The tiers are the store's own `RateLimitInfo`, not a second shape: Claude's
     * `rate_limit_event` and Codex's `account/rateLimits/updated` already normalize
     * into it for the usage meter, and `formatRateLimitMessage` already writes the
     * sentence from it. A parallel type here would be a second rounding of the same
     * percentage.
     */
    | { kind: 'rate-limit', tiers: RateLimitInfo[] }
    | { kind: 'settings-changed', changes: SettingChange[] }
    /**
     * The agent waits before it tries again. `scope` says WHAT it retries: the model
     * call itself, or the summarization that compaction runs.
     */
    | (RetryFacts & {
      kind: 'retry'
      scope: 'api' | 'summarization'
    })
    /**
     * The agent rewrote its own context.
     *
     * `micro` marks Claude Code's MICROcompaction, which is a different event from a
     * full one: it rewrites a fraction of the context, it carries no metadata at all,
     * and the row must not claim the full compaction happened.
     */
    | { kind: 'compaction', phase: CompactionPhase, micro?: boolean, detail?: CompactionDetails, outcome?: CompactionOutcome, error?: string }
    | { kind: 'hook', outcome: HookOutcome, event?: string, name?: string, exitCode?: number, detail?: string }
    | { kind: 'context-cleared' }
    /** A transient progress notice. */
    | { kind: 'status', text: string }
    | AutoReviewEntry

/**
 * Command output delivered inside a notification, such as a completed background command.
 */
export interface CommandOutputNotificationEntry {
  kind: 'command-output'
  title?: string
  command?: string
  cwd?: string
  result: CommandResult
}

/** Which end of a context rewrite one compaction row states. */
export type CompactionPhase = 'start' | 'end'

/** Report a nonempty row that contains only compaction starts. */
export function isCompactionStartOnly(entries: readonly NotificationEntry[]): boolean {
  return entries.length > 0 && entries.every(entry => entry.kind === 'compaction' && entry.phase === 'start')
}

/** Report a full compaction end of any outcome. A microcompaction ends no full compaction. */
export function hasCompactionEnd(entries: readonly NotificationEntry[]): boolean {
  return entries.some(entry => entry.kind === 'compaction' && entry.phase === 'end' && !entry.micro)
}

/**
 * How an automatic review of one permission request ended. `escalated` states that the
 * reviewer handed the request to the reader.
 */
export type AutoReviewOutcome = 'approved' | 'denied' | 'timed-out' | 'aborted' | 'escalated' | 'unknown'

/** The risk that an automatic reviewer assigned to an action. */
export type AutoReviewRisk = 'low' | 'medium' | 'high' | 'critical'

/**
 * An automatic reviewer decided a permission request that would otherwise ask the
 * reader, or handed that request to the reader.
 *
 * `action` is a one-line summary of what the agent asked to do. `approvable` states
 * that the reader can approve the denied action. The provider decides it,
 * because only the provider knows whether its agent accepts that approval.
 *
 * `approved` states that the reader already approved the action. LeapMux records that
 * approval on the row that holds the review, so only {@link withApprovedReviews} sets
 * it, from the row's own metadata. A provider never sets it.
 */
export interface AutoReviewEntry {
  kind: 'auto-review'
  reviewId: string
  outcome: AutoReviewOutcome
  risk?: AutoReviewRisk
  rationale?: string
  action: string
  approvable: boolean
  approved?: boolean
}

/**
 * Mark each review whose retry the reader approved.
 *
 * The approvals come from the metadata of the row that holds the reviews, so the row
 * states them after a reload, whatever part of the transcript is loaded. The entries
 * come back unchanged when no approval matches one of them.
 */
export function withApprovedReviews(entries: NotificationEntry[], approvedReviewIds: ReadonlySet<string>): NotificationEntry[] {
  if (approvedReviewIds.size === 0)
    return entries
  return entries.map(entry => entry.kind === 'auto-review' && approvedReviewIds.has(entry.reviewId)
    ? { ...entry, approved: true }
    : entry)
}

/**
 * Read the review ids of the `auto_review_approvals` metadata member: an array of
 * strings. Any other shape records no approval, because a wrong record must not hide
 * the control that a reader still needs.
 */
export function approvedReviewIdsOf(value: unknown): ReadonlySet<string> {
  if (!Array.isArray(value))
    return new Set()
  return new Set(value.filter((id): id is string => typeof id === 'string' && id !== ''))
}

/** Every entry one notification row draws, in order. */
export interface NotificationThread {
  entries: NotificationEntry[]
}

// The compaction-metadata keys, which every provider spells one of two ways.
// Internal: callers resolve metadata through `compactionMetaFromRecord`.
const COMPACT_META_KEYS = ['compact_metadata', 'compactMetadata'] as const

/**
 * Coerce a raw numeric token count to a usable value: finite and non-negative.
 *
 * A non-finite input (NaN/Infinity -- which JSON cannot carry but a synthesized
 * payload could) degrades to undefined. A negative clamps to 0, so a provider that
 * reports an explicit negative count, or a derived `pre - saved` where saved exceeds
 * pre, yields 0 rather than a negative size.
 */
export function toTokenCount(n: number | undefined): number | undefined {
  if (n === undefined || !Number.isFinite(n))
    return undefined
  return Math.max(0, n)
}

function firstNumber(source: Record<string, unknown> | undefined, keys: readonly string[]): number | undefined {
  for (const key of keys) {
    const value = source?.[key]
    if (typeof value === 'number')
      return value
  }
  return undefined
}

/**
 * Resolve the post-compaction token count from raw metadata.
 *
 * `post_tokens` wins (Claude's `compact_boundary` carries it directly). When only a
 * `tokens_saved` delta is present beside `pre`, post derives as `pre - saved`, which
 * {@link toTokenCount} later clamps to at least 0.
 */
function resolvePostTokens(meta: Record<string, unknown> | undefined, pre: number | undefined): number | undefined {
  const post = firstNumber(meta, ['post_tokens', 'postTokens'])
  if (typeof post === 'number')
    return post
  const saved = firstNumber(meta, ['tokens_saved', 'tokensSaved'])
  if (typeof pre === 'number' && typeof saved === 'number')
    return pre - saved
  return undefined
}

/**
 * Read a raw compaction-metadata object into the neutral boundary shape.
 *
 * The keys, not the boundary: WHICH frame is a boundary is each provider's own
 * question, and its `compactionBoundaryFromMessage` hook answers it. What every
 * provider agrees on is that the metadata arrives under one of two spellings and
 * carries the same three facts, so that reading lives here once.
 */
export function compactionMetaFromRecord(meta: Record<string, unknown> | undefined): CompactionDetails {
  // Each fact rides only when the metadata stated it; an unstated one stays absent
  // rather than arriving as an explicitly undefined key.
  const rawPre = firstNumber(meta, ['pre_tokens', 'preTokens'])
  const pre = toTokenCount(rawPre)
  const post = toTokenCount(resolvePostTokens(meta, rawPre))
  const trigger = typeof meta?.trigger === 'string' && meta.trigger
    ? meta.trigger
    : undefined
  return {
    ...(trigger !== undefined
      ? { trigger }
      : {}),
    ...(pre !== undefined
      ? { pre }
      : {}),
    ...(post !== undefined
      ? { post }
      : {}),
  }
}

/** Read the metadata of a boundary that carries it under one of the two standard keys. */
export function compactionMetaFromBoundary(m: Record<string, unknown>): CompactionDetails {
  for (const key of COMPACT_META_KEYS) {
    const value = m[key]
    if (value !== null && typeof value === 'object')
      return compactionMetaFromRecord(value as Record<string, unknown>)
  }
  return compactionMetaFromRecord(undefined)
}
