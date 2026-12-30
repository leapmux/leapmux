// The provider plugin's capabilities, grouped by the reader that asks for them.
//
// A plugin groups its hooks into three capabilities.
// The transcript reader uses `transcript`. The connection uses `session`.
// Agent settings use `configuration`.
// Each reader uses the capability that owns its work.
// A single interface of optional hooks let each reader access unrelated hooks.
// An unverified optional member could then remain undefined through four layers.
//
// Every registered provider requires `transcript` to read its wire format into rows.
// The other two capabilities remain optional where the provider supplies none.
// Their members remain optional only where the protocol supplies no value.
//
// No capability handles a control request. The Worker reads each request and builds
// each answer (`Provider.ReadControlRequest` and `Provider.AnswerControlRequest` in
// Go): the browser draws the neutral prompt that the Worker sends, and sends back a
// neutral decision. A saved answer reads from the prompt and the decision that the
// Worker records with it (~/components/chat/controlDecisionSummary.ts). The Worker
// also states each provider's permission presets and publishes them with the agent
// (`AgentInfo.permissionPresets`).

import type { MessageCategory } from '../messageClassifier'
import type { CompactionDetails, NotificationEntry } from '../model/notification'
import type { ChatRow } from '../model/row'
import type { ToolCall } from '../model/toolCall'
import type { ResolvedMessageContent, RowExtractionInput } from '../rowExtractionTypes'
import type { TurnEndDetails, TurnOutcome } from '../turnEndLabel'
import type { AgentProvider, AssembledMessageKind, LandmarkKind, MessageCompletion, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import type { ParsedMessageContent } from '~/lib/messageParser'
import type { ToolSpanRole } from '~/lib/messageSpan'
import type { ContextUsageInfo, RateLimitUpdate } from '~/models/agentSession'

export interface AttachmentCapabilities {
  text: boolean
  image: boolean
  pdf: boolean
  audio: boolean | readonly string[]
  binary: boolean | readonly string[]
}

export interface StartupOption {
  readonly value: string
  readonly label: string
  readonly description?: string
}

export interface StartupOptionGroup {
  readonly id: string
  readonly label: string
  readonly defaultValue: string
  readonly readOnlyReason: string
  readonly options: readonly StartupOption[]
}

/**
 * What one provider's classifier reads: a RESOLVED parse plus the envelope
 * fields the shared carve-outs need. An intersection rather than an interface,
 * because an interface extending the branded parse drops the symbol member and
 * with it the compile-time boundary.
 */
export type ClassificationInput = ResolvedMessageContent & {
  agentProvider?: AgentProvider
  /**
   * Who wrote the row. Read ONLY by the provider-neutral carve-outs in
   * `classifyMessage`, never by a plugin: a plugin recognizes its own wire
   * format by shape, and branching on the source instead would let it claim a
   * row LeapMux wrote.
   */
  source?: MessageSource
  /**
   * The stored landmark kind of the row. Read ONLY by the provider-neutral rules
   * of `classifyMessage`, never by a plugin.
   */
  landmarkKind?: LandmarkKind
  assembledKind?: AssembledMessageKind
  completion?: MessageCompletion
  spanId?: string
  spanType?: string
  parentSpanId?: string
  seq?: bigint
  createdAt?: string
}

export interface ClassificationContext {
  /**
   * Whether these messages are a SUBAGENT's own transcript rather than the
   * transcript that spawned it.
   *
   * The same wire shape means different things on the two sides. A provider
   * that forwards a subagent's messages into the child transcript stamps every
   * one of them with the spawning tool_use id, exactly like the prompt the
   * PARENT sent to that subagent -- so the id alone cannot tell "the prompt to
   * a subagent" from "an ordinary message inside one", and only the transcript
   * can. A child transcript has no subagent of its own to prompt.
   */
  isChildTranscript?: boolean
}

/**
 * Reading a provider's own wire format into provider-NEUTRAL rows and frames.
 *
 * Every registered provider supplies this capability: reading the transcript is
 * what makes a provider a provider. The four REQUIRED members are the pipeline
 * (`classify`, `spanRole`, `extractRow`, `extractDivider`); the rest state the
 * linked messages and native notifications only some protocols carry.
 */
export interface ProviderTranscriptCapability {
  /**
   * Combine separate supplemental data with the provider payload for display only.
   *
   * It runs BEFORE classification, not inside {@link extractRow}: the classifier
   * reads the merged payload too -- a ZCode `result` frame whose recovered output
   * arrives in supplemental content classifies differently without it -- and
   * `messageContextResolver` performs the merge once for every reader of the row.
   */
  resolveMessage?: (parsed: ParsedMessageContent) => Record<string, unknown> | undefined

  /** Identify a stored native compaction start for the history filter only. */
  compactionStart?: (message: Record<string, unknown>) => boolean

  /** Classify a parsed message into a rendering category. */
  classify: (input: ClassificationInput, context?: ClassificationContext) => MessageCategory

  /**
   * Identify the message's span role from this provider's wire format.
   * `request` and `result` identify pair sides without depending on arrival order.
   * `none` explicitly supplies neither side. `other` leaves the role unknown for the index's fallback.
   */
  spanRole: (parsed: ResolvedMessageContent) => ToolSpanRole

  /**
   * Whether this row draws from its span's REQUEST, so the browser must hold the request
   * before the row shows and reports a height. A result row that states no tool name or
   * no arguments of its own answers true. Omit it for a provider whose rows are
   * self-contained.
   *
   * A row can need only the EARLIER side of its span. A request never needs its result:
   * the extraction input carries no result (see ToolSpanContext), so a row draws the
   * same content whether or not its result exists yet.
   */
  needsRequest?: (parsed: ResolvedMessageContent) => boolean

  /**
   * Read one message of this provider's wire format into the shared row model.
   *
   * Layer 1 of the render pipeline: the plugin is the only place that knows the
   * provider's format, and what it returns is provider-NEUTRAL, so the renderer below
   * it branches on the row kind alone. It produces no JSX and reads no Solid signal.
   *
   * Return `null` for a frame the provider cannot read at all; the caller then draws
   * the shared unrecognized card. A row the provider recognizes and deliberately
   * suppresses returns `{ kind: 'hidden' }`, which is a different statement.
   */
  extractRow: (input: RowExtractionInput) => ChatRow | null

  /** Read reported file paths for the selected call without reading file contents. */
  outputFilePaths?: (input: RowExtractionInput, call: ToolCall) => readonly string[]

  /**
   * Read one notification message of this provider's wire format into the shared
   * notification model.
   *
   * There is no shared switch below this. `notificationEntriesFor` asks ONE neutral
   * extractor first, so a plugin cannot claim a row LeapMux wrote.
   * `leapmuxNotificationEntry` answers every type LeapMux's own envelope carries, and
   * not the worker-written ones alone. Everything else is this provider's own frame.
   *
   * Return an empty array for a frame the provider recognizes and deliberately
   * suppresses. A frame it cannot read at all also yields nothing visible, which is
   * the safe answer for a notification: the row already reached the transcript.
   */
  notificationEntry?: (msg: Record<string, unknown>) => NotificationEntry[]

  /** Extract a readable cause from provider diagnostics inside a Worker error. */
  formatAgentError?: (error: string, rpcError: unknown) => string

  /**
   * Read a turn-end frame into the details of its divider for the given outcome.
   *
   * Returns null for a frame that the plugin does not recognize as a turn end, and
   * otherwise the details that its frame states for the given outcome. The outcome comes
   * from the completion that the Worker stored, and no plugin decides it. Claude reports
   * an interrupted turn with the same error subtype as a failure, so a plugin needs the
   * outcome to choose its details.
   */
  extractDivider: (parsed: unknown, outcome: TurnOutcome) => TurnEndDetails | null
}

/**
 * The session facts a provider states beside its transcript: what it consumed,
 * what it reserves, and how its sessions are named.
 */
export interface ProviderSessionCapability {
  /** The provider cannot confirm the current goal status. Show its objective without a status label. */
  goalStatusUnconfirmed?: boolean
  /**
   * Extract an explicit rate-limit merge or replacement from a provider frame.
   * Returns null when the frame carries no rate-limit update.
   */
  rateLimitsFromMessage?: (parsed: ParsedMessageContent) => RateLimitUpdate | null

  /**
   * Extract this provider's context usage from a message, reading whatever shape carries it: a
   * Codex `thread/tokenUsage/updated` notification (`params.tokenUsage.last`), or a Claude/Pi
   * assistant message's raw `message.usage` (Claude `input_tokens`/`cache_*`, Pi
   * `input`/`cacheWrite`). Returns null for a message that carries no usage in this provider's
   * shape. The shared `extractContextUsage` wrapper owns the provider-neutral guards (subagent
   * skip, cost, backend-normalized `context_usage` preference) and only falls through to this hook
   * when no normalized usage is present, so the guards never live in a provider.
   */
  contextUsageFromMessage?: (parsed: ParsedMessageContent) => ContextUsageInfo | null

  /**
   * True when the `total_cost_usd` of this provider's results is a constant and not a cost. Qoder bills in credits and
   * always writes 0, which would read as a session that costs nothing.
   */
  resultCostIsConstant?: true

  /**
   * Read a native compaction boundary, or null for another frame.
   * This runs with contextUsageFromMessage before row extraction and rendering.
   * The same provider parser supplies the notification and context meter.
   *
   * A native boundary can lack token counts. It still marks the end of compaction.
   * Without a valid post-compaction count, the context meter retains its last usage until a later usage report updates it.
   */
  compactionBoundaryFromMessage?: (parsed: ParsedMessageContent) => CompactionDetails | null

  /**
   * True when this provider's displayed session handle (`resumeHandle` when
   * present, else `agentSessionId`) is a session FILE PATH rather than an
   * opaque id, so the UI shortens it to a basename for display and labels the
   * copy action "session file path". Pi and Oh My Pi use session files.
   *
   * This is a DISPLAY fact. What the resume field will ACCEPT is
   * {@link validateResumeHandle}, because a provider that reports a path may
   * still take an id as well.
   */
  sessionIdIsFilePath?: boolean

  /**
   * Validate a resume handle the user typed, returning an error message or
   * null. Omit to take the shared TOKEN rule (`validateSessionId`), which is
   * what Claude, Codex, ZCode and the ACP providers issue.
   *
   * A resume handle is NOT one shape across providers, and the SHAPE TEST that
   * picks a rule is a copy of that provider's own resolver — Pi reads a value
   * holding a separator, or ending in `.jsonl`, as a path, and anything else
   * as an id it matches inside the working directory. That is exactly the kind
   * of single-provider knowledge this interface exists to hold: the worker
   * already dispatches it per provider (`Provider.ResolveResumeHandle` in Go),
   * and while the browser hardcoded Pi's rule in `~/lib/validate` the two could
   * disagree in one place and not the other.
   *
   * An implementation composes the generic halves `validateSessionId` and
   * `validateSessionFilePath` rather than restating either.
   */
  validateResumeHandle?: (value: string) => string | null
}

/**
 * How a provider is configured and what its agents accept: attachments,
 * default options, the plan toggle, and child-agent capabilities.
 */
export interface ProviderConfigurationCapability {
  /** Choices that the user selects before a native host starts. */
  startupOptionGroups?: readonly StartupOptionGroup[]
  /** Attachment support for the provider. */
  attachments?: AttachmentCapabilities

  /**
   * Extra per-provider settings to seed into a new agent's OpenAgent request.
   * Omit when the provider needs none. Codex seeds its collaboration mode.
   */
  defaultProviderOptions?: Record<string, string>

  /**
   * Plan mode toggle configuration. Providers define which option group +
   * value represents "plan" mode so the shared toggle logic stays
   * provider-agnostic. Claude maps it to `permissionMode=plan`, Codex to
   * `collaboration_mode=plan`.
   */
  planMode?: {
    /** The option-group id whose value drives plan mode. */
    groupKey: string
    /** Read the current plan-relevant value from the agent's option values. */
    currentMode: (agent: { optionValues?: Record<string, string> }) => string
    /** The value that represents "plan" mode. */
    planValue: string
    /** The default (non-plan) value. */
    defaultValue: string
  }

  /**
   * The option-group id whose current value labels the settings-trigger's third
   * (mode) segment, after model and effort. Each provider identifies its single
   * mode-like axis, so the trigger renders ONE group's value rather than fusing
   * several:
   *
   *   - permissionMode for most providers.
   *   - session_mode for Copilot.
   *   - `collaboration_mode` -- Codex.
   *   - `primaryAgent` -- OpenCode.
   *
   * Pi alone omits it, and renders no third segment.
   *
   * Distinct from `planMode` (the plan toggle): a provider can have a mode axis
   * without a plan toggle (Hermes), so the trigger must not derive its segment from
   * planMode -- that coupling hid OpenCode's primary-agent segment whenever it
   * wasn't at the plan value.
   */
  triggerModeGroupKey?: string

  /**
   * The option-group id of the provider's reasoning-effort axis, which the status
   * bar draws as its effort chip. Omit it for the well-known `effort` id, which
   * the Worker uses for the providers whose effort LeapMux manages.
   *
   * An Agent Client Protocol agent reports its effort axis under an id of its own,
   * and LeapMux keeps that id, because the agent takes a change under it:
   *
   *   - `reasoning_effort` -- Grok Build.
   *   - thought_level for Devin.
   *
   * The plugin reads the id from its protocol contract, the same constant the
   * worker drives the axis through.
   */
  effortGroupKey?: string

  /** True when the program runs each tool without a question, and no setting of it changes this. Omit it for false. */
  neverAsksForPermission?: boolean

  /**
   * True when a running agent of this provider permits direct child input.
   * Drives the composer gate for child tabs together with
   * `AgentInfo.accepts_messages`: the proto field WINS when present on the
   * tab; this is the fallback for optimistic state. Omit it for false.
   */
  supportsSubagentSend?: boolean
}

/**
 * One provider's plugin: its transcript reading, and the capabilities only some
 * protocols carry.
 */
export interface ProviderPlugin {
  transcript: ProviderTranscriptCapability
  session?: ProviderSessionCapability
  configuration?: ProviderConfigurationCapability
}
