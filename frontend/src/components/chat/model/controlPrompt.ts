import type { FileChangeOperation } from './fileEditDiff'
import type { ControlQuestion } from './question'
import { ACP_PERMISSION_KIND } from '~/generated/contracts/acp-protocol'
import { assertNever } from '~/lib/assertNever'

/**
 * Why the Worker could not read a control request's payload as a request of its provider:
 *
 * - `malformed`: the bytes are not JSON.
 * - `not-an-object`: the bytes are JSON, but not an object.
 * - `unrecognized`: the bytes are a JSON object, but the provider does not recognize it
 *   as a request that its agent raises, so the provider can build no answer for it.
 */
export type ControlPayloadFault = 'malformed' | 'not-an-object' | 'unrecognized'

/**
 * Whether the payload of a request with this fault is a JSON object, so the browser can
 * decode it. A request with no fault is one that the Worker read as an object.
 */
export function controlPayloadIsObject(fault: ControlPayloadFault | undefined): boolean {
  switch (fault) {
    case undefined:
    case 'unrecognized':
      return true
    case 'malformed':
    case 'not-an-object':
      return false
    default:
      return assertNever(fault)
  }
}

/**
 * How far a remembered answer reaches: this session, the workspace, the project, or
 * every project of the user.
 */
export type PermissionScope = 'session' | 'workspace' | 'project' | 'user'

export interface PermissionOption {
  optionId: string
  kind: string
  name?: string
  /**
   * The reach of a remembered answer (an always-allow or an always-reject), when the
   * provider knows it. Without it, the scope label reads the agent's option name,
   * which can hold the text of the call.
   */
  scope?: PermissionScope
  /**
   * The label of the scope pill that selects this option, when the runtime names its
   * own scopes, such as Codex's "Host rule". Two options of one scope and different
   * labels keep different rules, so a remembered refusal pairs only with the pill of
   * its own scope and label.
   *
   * At a one-time approval, it says how long the approval lasts when this is longer than
   * the request, such as "this turn". It completes the words "Allow for …".
   */
  scopeLabel?: string
  /**
   * Choosing the option also ends the agent's turn, rather than refusing only
   * this call. The decision button names such a refusal Cancel.
   */
  endsTurn?: boolean
  /**
   * Choosing the option without feedback also ends the agent's turn. With feedback, the
   * agent goes on. The chat offers the feedback, so its button keeps the name Deny.
   */
  endsTurnWithoutFeedback?: boolean
}

export const KIND_ALLOW_ALWAYS = ACP_PERMISSION_KIND.AllowAlways
export const KIND_REJECT_ONCE = ACP_PERMISSION_KIND.RejectOnce
export const KIND_REJECT_ALWAYS = ACP_PERMISSION_KIND.RejectAlways

export const CANONICAL_KINDS: readonly string[] = [
  ACP_PERMISSION_KIND.AllowOnce,
  KIND_ALLOW_ALWAYS,
  KIND_REJECT_ONCE,
  KIND_REJECT_ALWAYS,
]

export function isRejectPermissionKind(kind: string): boolean {
  return kind === KIND_REJECT_ONCE || kind === KIND_REJECT_ALWAYS
}

export function isAllowPermissionKind(kind: string): boolean {
  return kind === ACP_PERMISSION_KIND.AllowOnce || kind === KIND_ALLOW_ALWAYS
}

export interface PlanPermission {
  tool: string
  prompt: string
}

/**
 * What one plan choice does with the plan: the agent implements it (`approve`), keeps
 * planning or leaves plan mode without it (`refuse`), or neither, such as saving the
 * plan for later (`other`).
 */
export type PlanChoiceEffect = 'approve' | 'refuse' | 'other'

/**
 * One answer a plan approval offers beside its plain Approve and Reject.
 *
 * A runtime can offer the reader more than a yes or a no to a plan: the approaches the
 * plan itself lists, a request for revisions, a refusal that also ends plan mode, or an
 * extension's own action. The answer carries the `id` back, and the Worker's provider
 * maps it onto the runtime's own answer. The ids are the provider's own words.
 */
export interface PlanChoice {
  /** What the answer carries back, which the provider maps onto its own answer. */
  id: string
  label: string
  description?: string
  effect: PlanChoiceEffect
}

/**
 * One picture of a form field, which the form carries itself (`ELICITATION_PICTURE_TYPES`), so the image costs no
 * network request:
 *
 * - A raster image, as a `data:` URL of its bytes, with its size in pixels.
 * - An SVG document, as its markup. The form draws its figure tokens in the colours of the theme
 *   (`../controls/svgFigureTokens`), then draws it from a `data:` URL, in a box of its own: an SVG states no size.
 */
export type ElicitationPicture = ElicitationRasterPicture | ElicitationVectorPicture

export interface ElicitationRasterPicture {
  kind: 'raster'
  src: string
  alt: string
  width: number
  height: number
}

export interface ElicitationVectorPicture {
  kind: 'vector'
  markup: string
  alt: string
}

/** Conditions use typed earlier answers; an absent answer never matches. */
export interface ElicitationFieldRule {
  key: string
  hidden?: boolean
  /**
   * The value is a secret, such as a password. The form masks it, keeps it in memory
   * alone, and the Worker stores a placeholder in its place.
   */
  secret?: boolean
  /** The text can hold line breaks, as the text of a textarea does. */
  multiline?: boolean
  /** The hint that the field shows while it is empty. */
  placeholder?: string
  /** The pictures that the field shows beside its question, so that the reader can judge them. */
  pictures?: ElicitationPicture[]
  conditions?: {
    field: string
    comparison: 'equal' | 'not-equal'
    value: string | number | boolean
  }[]
}

export interface ElicitationRequest {
  purpose?: 'permission'
  mode: string
  title?: string
  description?: string
  message: string
  server?: string
  schema?: unknown
  fieldRules?: ElicitationFieldRule[]
  url?: string
  arguments?: unknown
  argumentNotice?: string
  acceptChoices?: { key: string, label: string }[]
}

/**
 * What one operation of a call does with the text of a file, as the agent sent it:
 *
 * - `replacement`: one text in place of another. `everywhere` means each place with the text, and not one only.
 *   `wholeFile` means that the two texts are the whole file, and not a passage of it.
 * - `whole`: the whole text of a written, a new, or a deleted file.
 * - `hunks`: the hunks of a unified diff.
 * - `part`: the new text of a part, such as a cell of a notebook. The agent does not send the old one.
 */
export type RequestedFileText
  = | { kind: 'replacement', before: string, after: string, everywhere: boolean, wholeFile?: boolean }
    | { kind: 'whole', text: string }
    | { kind: 'hunks', hunks: string }
    | { kind: 'part', text: string }

/** One operation on one file that a call asks for. */
export interface RequestedFileChange {
  path: string
  /** Where the file is before a move. */
  previousPath?: string
  /** `write` creates the file or replaces all of its text. `unknown` is a tool that LeapMux does not know. */
  operation: FileChangeOperation | 'write' | 'unknown'
  /** Absent when the agent does not say it. */
  text?: RequestedFileText
}

/** The files that a call asks to change. The files on the disk can differ from it by now. */
export interface RequestedFileChanges {
  /** Empty when the agent does not say which files change, and beside a patch. */
  changes: RequestedFileChange[]
  /** A patch that states its files itself. */
  patch?: string
  /** The arguments of the call that neither the changes nor the patch show. */
  otherArguments?: unknown
}

/** The call of a permission request that does not state all of it. */
export interface PermissionCall {
  /** In place of the command of the prompt. */
  command?: string
  /** Every argument, in place of the input of the prompt. */
  input?: unknown
  /** The Worker does not know every argument. */
  isIncomplete: boolean
  /** The argument in which the runtime says why it asks. It changes nothing about what an approval does. */
  reasonArgument?: string
  /** This reason says nothing about the call, only that the settings of the runtime ask about such calls. */
  isStandardReason?: true
}

export interface PermissionPrompt {
  /** The operation the reader approves: a tool name, or the runtime's own title. */
  title?: string
  /** Why the call needs approval, in the runtime's own words. */
  reason?: string
  /**
   * What the runtime asks the reader to approve, in prose, drawn as markdown: a
   * subagent's plan, for example. A plugin that states it leaves it out of `input`,
   * so the reader sees it once.
   */
  text?: string
  /**
   * The command the call runs, drawn as code above the arguments.
   *
   * Separate from `input` because the row draws it differently, and because
   * `PermissionRequestContent` drops a `command` key from the arguments when the two
   * agree -- one command, shown once.
   */
  command?: string
  workingDirectory?: string
  /** The call's arguments, drawn as JSON. A number that JavaScript would change is a `JsonNumber`. */
  input?: unknown
  /** Absent for a call that changes no file. */
  fileChanges?: RequestedFileChanges
  /**
   * What the request leaves to the row of its call. The chat shows that row, so it draws nothing of this. A view
   * without the chat needs it. Absent when the other fields state the whole call.
   */
  call?: PermissionCall
  /**
   * The answers the runtime offers, in the order it sent them.
   *
   * Every answer is an option. A provider whose runtime states no options offers
   * LeapMux's own Allow and Deny (`agent.AllowDenyOptions` in Go). Other providers word their own options from the request, as
   * Claude does for its session grant and Copilot does for its approval kinds, and
   * the Agent Client Protocol family sends its own. `layoutPermissionOptions` lays
   * them out.
   */
  options: PermissionOption[]
  /** Each option makes a distinct decision. No permission scope combines these options. */
  independentOptions?: boolean
}

/**
 * One dialog an extension raised through the runtime, rather than a decision about a
 * tool call.
 *
 * Pi is the one provider that sends these: `pi-mono` lets an extension open a
 * confirm, an input or an editor over RPC, and the runtime blocks until the reader
 * answers. They are neither a permission nor a question -- there is nothing to
 * approve and no option list -- so they take a variant of their own.
 */
export interface DialogPrompt {
  /** The dialog's own heading. */
  title: string
  /** The sentence a confirm or a secret dialog states above its buttons. */
  message?: string
  /** The hint an input dialog shows inside its field. */
  placeholder?: string
  /** What the editor starts from, when the runtime supplied a draft. */
  prefill?: string
  /**
   * Which control the reader answers with. `confirm` is two buttons, `input` is one
   * line beside them, and `editor` is a text area above them. `secret` is one masked
   * line beside them: the browser keeps no copy of its value, and the Worker stores
   * a placeholder in its place.
   */
  variant: 'confirm' | 'input' | 'editor' | 'secret'
  /**
   * How long the runtime waits before it answers for the reader, in milliseconds.
   *
   * The banner states it, because a dialog that resolves itself is one the reader
   * must be able to see a deadline on.
   */
  timeoutMs?: number
}

/**
 * What ONE control request asks, apart from how it is drawn.
 *
 * A CLOSED union, and the reason is the one every closed set in this model has: the
 * shared banner switches exhaustively over it, so a shape that no component knew
 * would be a compile error rather than a blank banner. The Worker's provider package
 * reads its own payload into one variant (`Provider.ReadControlRequest` in Go), and
 * `controlPromptFromWire` brings it here, so the browser holds no provider's wire
 * format and no `switch` on provider.
 *
 * A `plan` carries the two optional lists the approval draws beside the plan, the
 * plan TEXT when its own request carries one, and the extra answers the runtime offers
 * beside Approve and Reject. Most providers put the plan in the
 * transcript and send an approval that identifies it -- Copilot is the one that
 * sends the whole plan in the request, so the banner draws it there rather than
 * pointing at a row the reader would have to find.
 */
export type ControlPrompt
  = | {
    kind: 'question'
    questions: ControlQuestion[]
    /** Text that the request states for all of its questions together, such as the instruction of the agent's tool. */
    message?: string
  }
  | { kind: 'elicitation', elicitation: ElicitationRequest }
  | { kind: 'plan', text?: string, permissions?: readonly PlanPermission[], details?: readonly string[], choices?: readonly PlanChoice[] }
  | { kind: 'permission', permission: PermissionPrompt }
  | { kind: 'dialog', dialog: DialogPrompt }
