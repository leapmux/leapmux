import type { AgentSettingsSnapshot } from './agentSettings'
import type { AgentCommand, AgentCommandOrigin, AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { MentionKind } from '~/lib/mentions/mentionUri'

import type { PickerMode } from '~/lib/shortcuts/commands'

export type CompletionTriggerKind = 'skill' | 'mention' | 'emoji' | 'character'

export type MentionCategoryFilter = 'all' | 'files' | 'tabs' | 'memory' | 'skills' | 'branches'

export interface CompletionTargetContext {
  /** Reads the live settings of the target. Without it, the composer offers no setting commands. */
  getAgentSettings?: (() => AgentSettingsSnapshot | undefined) | undefined
  workerId?: string | undefined
  agentId?: string | undefined
  provider?: AgentProvider | undefined
  workingDir?: string | undefined
  additionalDirs?: readonly string[] | undefined
  workspaceId?: string | undefined
  /** Only composers with a character picker can offer its local slash actions. */
  supportsCharacterPicker?: boolean | undefined
  /** True when the live target agent supports read-only `/btw` side questions. */
  supportsSideQuestion?: boolean | undefined
  /**
   * True on normal message mode of a live agent (false in drafts, queue edits,
   * control requests, and automations). Gates client-synthesized `/btw`.
   */
  allowClientBuiltins?: boolean | undefined
  /** True when targeting a not-yet-launched draft agent. */
  isDraft?: boolean | undefined
  /** False when the target Worker is known offline. */
  workerOnline?: boolean | undefined
  workerName?: string | undefined
  /** Optional open/changed file paths for `FindFiles` ranking boosts. */
  openPaths?: readonly string[] | undefined
  changedPaths?: readonly string[] | undefined
}

export interface CompletionConfig {
  /** Trigger families enabled on this surface. */
  triggers: readonly CompletionTriggerKind[]
  /** Reactive target context (Worker, Agent, working directory, etc.). */
  getTarget: () => CompletionTargetContext
  /** Optional active guard (defaults to `true`); suppresses background RPCs when inactive. */
  active?: (() => boolean) | undefined
  /** Preferred popover placement (`'above'` for bottom composers, `'below'` for dialogs). */
  placement?: 'above' | 'below' | undefined
  /** Prioritize durable entities (memory, roles, files) over ephemeral tabs (e.g., MemoryTextEditor). */
  prioritizeDurableMentions?: boolean | undefined
}

export interface CompletionMatch {
  /** The typed setting command, such as `model`. `query` then holds its argument. */
  settingCommand?: string | undefined
  trigger: CompletionTriggerKind
  /** Leading trigger character (`'/'`, `'$'`, `'@'`, `':'`, `'&'`). */
  prefix: string
  /** Query text after the trigger prefix (and optional `@scope:`). */
  query: string
  /** Start offset of the replaceable token (including trigger char) in the host text/paragraph. */
  from: number
  /** End of the token, including any suffix after the caret. */
  to: number
  /** Optional typed `@scope:` filter (e.g., `'file'`, `'tab'`, `'memory'`, `'skill'`). */
  scope?: string | undefined
  /** In command arguments, insert a plain path or URI. */
  inCommandArgs?: boolean | undefined
}

export interface CompletionMentionPayload {
  id: string
  kind: MentionKind
  href: string
  label: string
}

export interface CompletionItem {
  id: string
  trigger: CompletionTriggerKind
  label: string
  detail?: string | undefined
  badge?: string | undefined
  /** Changes a setting at once. The composer removes the typed token and inserts no text. */
  settingAction?: { apply: () => void, isCurrent?: boolean | undefined } | undefined
  iconKind?: MentionKind | 'setting' | 'skill' | 'emoji' | 'character' | undefined
  /** Visual glyph preview for emoji and Unicode character items. */
  glyph?: string | undefined
  /** Final text to insert into a plain textarea or Markdown source. */
  insertText: string
  /** When set, ProseMirror inserts an atomic `mention` node + trailing space. */
  insertMention?: CompletionMentionPayload | undefined
  /** Optional ghost argument hint displayed after accepting a leading skill. */
  argumentHint?: string | undefined
  disabled?: boolean | undefined
  disabledReason?: string | undefined
  /** True for invisible / zero-width / BiDi characters (never auto-replaced on closing delimiter). */
  invisibleOrBidi?: boolean | undefined
  /** Category bucket for `@` filter pills. */
  category?: Exclude<MentionCategoryFilter, 'all'> | undefined
  /** Local actions consume the typed token without inserting command text. */
  pickerMode?: PickerMode | undefined
  /** Underlying command metadata for `/` and `$` skill items. */
  command?: AgentCommand | undefined
  score?: number | undefined
  matchIndices?: readonly number[] | undefined
}

export interface CompletionSourceResult {
  items: readonly CompletionItem[]
  loading?: boolean | undefined
  statusNote?: string | undefined
  origin?: AgentCommandOrigin | undefined
}
