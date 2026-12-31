import type { Accessor, Setter } from 'solid-js'
import type { FileAttachment } from '../attachments'
import type { ControlPrompt } from '../model/controlPrompt'
import type { QuestionOption } from '../model/question'
import type { PermissionPresetController } from '../providerSettings'
import type { ControlDecision } from '~/generated/proto/leapmux/v1/agent_control_pb'
import type { CompletionTargetContext } from '~/lib/completion/types'
import type { AutoCompactInfo, ContextUsageInfo } from '~/models/agentSession'
import type { ControlRequest } from '~/stores/control.store'
import { createSignal } from 'solid-js'

/**
 * ONE answer that the composer delivers for a request instance:
 *
 *   - `decision`: what the reader chose. The Worker's provider builds the runtime's own
 *     answer from it (AnswerControl).
 *   - `record`: save a response that the Worker already holds, or check its state,
 *     for a request whose answer is still in flight.
 */
export type ControlAnswer
  = | { kind: 'decision', decision: ControlDecision }
    | { kind: 'record' }

/**
 * How the delivery of an answer ended:
 *
 *   - `answered`: the agent has this answer.
 *   - `answered-before`: the request ended without this answer, because somebody else
 *     answered it or the agent withdrew it. So nothing that depends on the answer may
 *     follow, such as the choice of a permission preset.
 *   - `failed`: the request stays open, so the composer keeps the reader's drafts.
 */
export type ControlAnswerResult = 'answered' | 'answered-before' | 'failed'

/** Delivers ONE answer for a request instance. */
export type ControlAnswerHandler = (request: ControlRequest, answer: ControlAnswer) => Promise<ControlAnswerResult>

/** One request instance and its question decision inside a grouped submission. */
export interface ControlAnswerGroupEntry {
  request: ControlRequest
  decision: ControlDecision
}

/**
 * Delivers answers for a group of pending non-blocking question requests as a
 * single response. The result holds for all of them.
 */
export type ControlAnswerGroupHandler = (entries: readonly ControlAnswerGroupEntry[]) => Promise<ControlAnswerResult>

/** Sends ONE decision for the request that the caller holds. */
export type ControlDecisionSender = (decision: ControlDecision) => Promise<ControlAnswerResult>

export function questionOptionValue(option: QuestionOption): string {
  return option.value ?? option.label
}

/**
 * The user's in-progress answer to ONE control request.
 *
 * It is lifted to the composer, not held inside the control component, so that a
 * rebuild of that component cannot discard it. `controlResponseHandling`
 * persists the whole record per request INSTANCE and restores it, so a remount
 * or a reload brings the answer back.
 *
 * `switches` holds every toggle a control offers, by the switch's own id
 * (`plan-clear-context-checkbox`). One map covers every control rather than a
 * field per switch, so a new switch needs no change here and cannot be the one
 * that a rebuild silently unchecks. `choices` is its one-of-N sibling, holding
 * a pill group's selection by the group's id (`control-permissions-pill`,
 * `control-allow-choice-pill`) — a string, because a pill picks a key, not a
 * boolean.
 */
export interface ControlAnswerState {
  selections: Accessor<Record<number, string[]>>
  setSelections: Setter<Record<number, string[]>>
  customTexts: Accessor<Record<number, string>>
  setCustomTexts: Setter<Record<number, string>>
  currentPage: Accessor<number>
  setCurrentPage: Setter<number>
  switches: Accessor<Record<string, boolean>>
  setSwitches: Setter<Record<string, boolean>>
  choices: Accessor<Record<string, string>>
  setChoices: Setter<Record<string, string>>
  /**
   * The secrets that the reader typed, such as a password, by the id of the field
   * that holds each. They live in memory alone: {@link ControlAnswerSeed} has no
   * such field, so `controlResponseHandling` stores no secret, and a reload
   * forgets it.
   */
  secrets: Accessor<Record<string, string>>
  setSecrets: Setter<Record<string, string>>
  /** Whether the active request's persisted answer is ready to use. */
  ready: Accessor<boolean>
  setReady: Setter<boolean>
  responsePending: Accessor<boolean>
  setResponsePending: Setter<boolean>
  responseError: Accessor<string>
  setResponseError: Setter<string>
  /** Read cached attachments for question `page` (bound by `useControlResponseHandling`). */
  pageAttachments: (page: number) => readonly FileAttachment[]
  /** Whether a file for question `page` is still being read (bound by `useControlResponseHandling`). */
  pageAttachmentsPending: (page: number) => boolean
  /** Clear cached attachments for question `page` (bound by `useControlResponseHandling`). */
  clearPageAttachments: (page: number) => void
}

/** The members of {@link ControlAnswerState} that read the attachment cache. */
type ControlAnswerAttachments = Pick<ControlAnswerState, 'pageAttachments' | 'pageAttachmentsPending' | 'clearPageAttachments'>

/** The saved shape of a {@link ControlAnswerState}, as it is stored and restored. */
export interface ControlAnswerSeed {
  selections?: Record<number, string[]>
  customTexts?: Record<number, string>
  currentPage?: number
  switches?: Record<string, boolean>
  choices?: Record<string, string>
}

/**
 * Builds a {@link ControlAnswerState}, optionally seeded from a saved record.
 *
 * The one constructor in the repo, so a field added to the interface above
 * cannot be forgotten at a second assembly site.
 */
export function createControlAnswerState(
  seed: ControlAnswerSeed & Partial<ControlAnswerAttachments> = {},
): ControlAnswerState {
  const [selections, setSelections] = createSignal(seed.selections ?? {})
  const [customTexts, setCustomTexts] = createSignal(seed.customTexts ?? {})
  const [currentPage, setCurrentPage] = createSignal(seed.currentPage ?? 0)
  const [switches, setSwitches] = createSignal(seed.switches ?? {})
  const [choices, setChoices] = createSignal(seed.choices ?? {})
  const [secrets, setSecrets] = createSignal<Record<string, string>>({})
  const [ready, setReady] = createSignal(true)
  const [responsePending, setResponsePending] = createSignal(false)
  const [responseError, setResponseError] = createSignal('')
  return {
    selections,
    setSelections,
    customTexts,
    setCustomTexts,
    currentPage,
    setCurrentPage,
    switches,
    setSwitches,
    choices,
    setChoices,
    secrets,
    setSecrets,
    ready,
    setReady,
    responsePending,
    setResponsePending,
    responseError,
    setResponseError,
    pageAttachments: seed.pageAttachments ?? (() => []),
    pageAttachmentsPending: seed.pageAttachmentsPending ?? (() => false),
    clearPageAttachments: seed.clearPageAttachments ?? (() => {}),
  }
}

/**
 * Binds ONE switch of a control to the shared answer state, by the switch's own
 * id.
 *
 * Every switch reads and writes here rather than a local signal. A control
 * component is rebuilt whenever the active request changes identity, and the
 * composer itself is rebuilt whenever the focused agent changes, so a local
 * signal loses a choice the user already made and the response then omits it
 * with nothing telling the user. The shared record survives both, and
 * `controlResponseHandling` persists it per request INSTANCE.
 */
export function createControlSwitch(state: () => ControlAnswerState, id: string) {
  // Captured ONCE, at the creation of the control component that owns the
  // switch. The composer holds one answer record for the whole life of that
  // component, so there is nothing to re-read -- and re-reading would be worse
  // than useless: a caller that builds the record inline in JSX
  // (`answerState={createControlAnswerState()}`) makes the prop a getter, and every
  // read would then mint a fresh empty record and lose the user's choice.
  const answer = state()
  return {
    checked: () => answer.switches()[id] ?? false,
    set: (value: boolean) => answer.setSwitches(prev => ({ ...prev, [id]: value })),
  }
}

/**
 * The one-of-N sibling of {@link createControlSwitch}: binds ONE pill group of a
 * control to the shared answer record, by the group's own id. A caller can
 * supply a fallback when its domain has a meaningful unset key. Without one,
 * the choice stays `undefined` until a selection lands.
 */
export function createControlChoice(state: () => ControlAnswerState, id: string, fallback?: string) {
  const answer = state()
  return {
    choice: () => answer.choices()[id] ?? fallback,
    setChoice: (value: string) => answer.setChoices(prev => ({ ...prev, [id]: value })),
  }
}

/**
 * The secret sibling of {@link createControlChoice}: binds ONE secret field of a
 * control to the answer record, by the field's own id. The record keeps it in
 * memory alone, so a remount keeps what the reader typed, and storage never holds
 * it.
 */
export function createControlSecret(state: () => ControlAnswerState, id: string) {
  const answer = state()
  return {
    secret: () => answer.secrets()[id] ?? '',
    setSecret: (value: string) => {
      answer.setSecrets(prev => ({ ...prev, [id]: value }))
    },
  }
}

/** The saved choice key for a control request's allow behavior. */
export const CONTROL_ALLOW_CHOICE_ID = 'control-allow-choice-pill'

/** Ref object for getting/setting editor content programmatically. */
export interface EditorContentRef {
  get: () => string
  set: (text: string) => boolean | void
}

export interface ContentProps {
  completionTarget?: CompletionTargetContext | undefined
  request: ControlRequest
  answerState: ControlAnswerState
  optionsDisabled?: boolean
}

export interface ActionsProps {
  completionTarget?: CompletionTargetContext | undefined
  request: ControlRequest
  answerState: ControlAnswerState
  /**
   * Sends ONE decision for {@link request}.
   *
   * It takes no agent id: the composer builds this from the request instance the
   * user is answering, and that request already carries the agent, the request
   * id and the per-instance claim token. An id passed alongside could name a
   * different instance, so the parameter is not offered.
   */
  onDecide: ControlDecisionSender
  hasEditorContent: boolean
  onTriggerSend: () => void
  /**
   * The live editor handle, as an ACCESSOR rather than a value.
   *
   * The handle exists after the editor's `contentRef` callback runs, which
   * is AFTER the owner's JSX is created. A plain-valued prop is therefore unusable
   * here in practice: every caller has it in a `let` that is still `undefined` at
   * creation time, and Solid's JSX transform treats a bare identifier prop as
   * STATIC -- it captures that `undefined` and never re-reads it. `AgentEditorPanel`
   * did exactly that, so this arrived permanently unset and the multi-question
   * save/restore below silently did nothing. An accessor cannot be captured stale,
   * which makes the mistake unrepresentable instead of merely fixed once.
   */
  editorContentRef?: () => EditorContentRef | undefined
  /**
   * The provider's usable permission presets and the ONE handler that applies a
   * settings change. A control request's permission pill group is drawn from this;
   * selecting a preset applies it when the request's positive action is taken.
   */
  presets?: PermissionPresetController
  /** A plan approval states how full the context is beside its Clear Context switch. These three values give it. */
  contextUsage?: ContextUsageInfo
  modelContextWindow?: number
  autoCompact?: AutoCompactInfo
}

/**
 * What both halves of the banner take, beyond the props of a control.
 *
 * The banner classifies nothing: the Worker states the prompt, and the composer
 * hands the same prompt to the content and to the actions.
 */
interface BannerProps {
  /**
   * What the request asks: the prompt that the Worker read from it.
   *
   * `undefined` for an absent request. The caller must pass the prompt of the
   * request in {@link BannerContentProps.request}, and the composer does: both
   * come from the one active request.
   */
  controlSurface: ControlPrompt | undefined
  /**
   * Caller tabInstanceId used to distinguish peer-initiated PENDING responses
   * from this client's own submissions. Defaults to `getTabInstanceId()`.
   */
  ownClientId?: string
}

/**
 * The banner's own prop types, which admit an ABSENT request.
 *
 * A control under the banner takes `ContentProps` / `ActionsProps` and reads
 * `request` without a guard, which is correct: the banner renders a control only
 * inside a `<Show>` that already proved the request. The two exported banner
 * components sit one level above that, and a caller CAN pass a request that a
 * store removal turns null -- a reactive prop does exactly that. These types state
 * it, so the compiler requires the guard instead of a reader trusting that one is
 * present.
 */
export interface BannerContentProps extends Omit<ContentProps, 'request'>, BannerProps {
  request: ControlRequest | null
  /**
   * Request whose raw payload Copy Raw JSON exports when multiple non-blocking
   * questions share one banner. Defaults to {@link request}.
   */
  copyRequest?: ControlRequest | null
  /**
   * Worker hosting the agent. Used to lazily fetch full raw payload bytes via
   * `ListControlRequests` when `request.payloadTruncated` is true and the user
   * clicks Copy Raw JSON.
   */
  workerId?: string
  /**
   * Stops the turn the request belongs to. Absent when this agent cannot be
   * interrupted on its own, which is how a subagent tab gets no such control.
   *
   * It lives with the QUESTION rather than with the answers: a stop is not a decision,
   * and a button next to Allow and Deny would read as one.
   */
  onInterrupt?: () => void
  /**
   * Closes the question and restores the normal composer, leaving the question
   * to wait. Set only for a non-blocking request.
   */
  onAnswerLater?: () => void
}

export interface BannerActionsProps extends Omit<ActionsProps, 'request'>, BannerProps {
  onRecordResponse?: () => Promise<void>
  /** Submits a grouped non-blocking question set as one response. */
  onSubmitQuestionGroup?: () => Promise<void>
  /** Cancels or skips the active question (current page for a non-blocking group). */
  onRejectQuestion?: (message: string) => Promise<void>
  request: ControlRequest | null
}
