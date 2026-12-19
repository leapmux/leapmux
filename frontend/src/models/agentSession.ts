// ---------------------------------------------------------------------------
// The two readings a session reports about itself: how much of the context
// window it holds, and where it stands against the provider's rate limits.
//
// Domain models, not store state. Ten provider extractors produce them. The chat model carries
// them inside a notification, `lib/rateLimitUtils` derives words from them, and
// `ContextUsageGrid` draws them -- so the store is one consumer among many. They
// lived in `stores/agentSession.store.ts`, which made a provider extractor and
// a chat-model module import from the store layer for a type neither layer owns.
// ---------------------------------------------------------------------------

export interface ContextUsageInfo {
  inputTokens: number
  cacheCreationInputTokens: number
  cacheReadInputTokens: number
  outputTokens?: number
  /** Authoritative provider-reported current context size, when available. */
  contextTokens?: number
  contextWindow?: number
  /**
   * The fill of the context window in percent, for a provider that reports the fill
   * and no token count. A reading that states tokens wins over it.
   */
  usagePercent?: number
}

export interface RateLimitInfo {
  label?: string // Native plan or resource label.
  status?: string // "allowed" | "allowed_warning" | "exceeded" etc.
  resetsAt?: number // Unix timestamp (seconds)
  resetsOn?: string // YYYY-MM-DD calendar date, without a timezone or reset instant.
  rateLimitType?: string // "five_hour" | "seven_day" etc.
  utilization?: number // 0.0–1.0, current usage fraction
  surpassedThreshold?: number // threshold that triggered warning (e.g. 0.75)
  overageStatus?: string // "allowed" etc.
  overageResetsAt?: number // Unix timestamp (seconds)
  isUsingOverage?: boolean
  /**
   * A spend limit in money, such as a monthly budget: what the window spent, what it may spend, and the ISO 4217
   * currency of both. The card shows the amounts only when all three are present.
   */
  amountUsed?: number
  amountLimit?: number
  amountCurrency?: string
}

export interface RateLimitUpdate {
  mode: 'merge' | 'replace'
  values: Record<string, RateLimitInfo>
}
