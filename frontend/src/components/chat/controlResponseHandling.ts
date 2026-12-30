import type { Accessor } from 'solid-js'
import type { FileAttachment } from './attachments'
import type { ControlAnswer, ControlAnswerGroupEntry, ControlAnswerGroupHandler, ControlAnswerHandler, ControlAnswerResult, ControlAnswerSeed, ControlAnswerState, ControlDecisionSender, EditorContentRef } from './controls/types'
import type { ControlPrompt } from './model/controlPrompt'
import type { ControlQuestion } from './model/question'
import type { ProviderSettingChangeHandler } from './providerSettings'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { SendChord } from '~/lib/editor/keyboardPlugins'
import type { ControlRequest } from '~/stores/control.store'
import { batch, createEffect, createMemo, on } from 'solid-js'
import { showWarnToast } from '~/components/common/Toast'
import { AgentActivityState } from '~/generated/proto/leapmux/v1/agent_pb'
import { localStorageGet, localStorageRemove, localStorageSet } from '~/lib/browserStorage'
import { clearDraft } from '~/lib/editor/draftPersistence'
import { isObject } from '~/lib/jsonPick'
import { activityInterruptsWork } from '~/stores/agentActivity.store'
import { controlDraftKey, pendingQuestionCount, requestInstanceId, shownControlRequest, shownQuestionGroup } from '~/stores/control.store'
import { ATTACHMENT_READ_PENDING_WARNING } from './attachmentIngestion'
import { clearAttachments, getAttachments as getCachedAttachments, hasPendingAttachmentReads } from './attachments'
import { trySubmitAskUserQuestion } from './controls/AskUserQuestionControl'
import { cancelQuestionDecision, composerDecision, questionDecision, questionDecisionFromSlice, typedWithOptions } from './controls/controlDecision'
import { ReportedControlResponseError } from './controls/controlResponseError'
import { canAnswerControlRequest, canSendControlResponse, controlEditorPurpose, controlStateStorageKey } from './controls/controlResponseState'
import { decidePlanModeToggle } from './planModeToggle'
import { pluginFor } from './providers/registry'
import './providers'

export interface ControlResponseHandlingProps {
  agentId: string
  // The optional props below arrive as reactive getters that resolve through to
  // undefined while the panel loads (no requests fetched yet, no session info);
  // a getter cannot omit a key, so `undefined` is the live "absent for now"
  // state here rather than an invalid construction.
  agent?: { optionValues?: Record<string, string>, agentProvider?: AgentProvider } | undefined
  controlRequests?: ControlRequest[] | undefined
  /** Whether the reader opened this agent's non-blocking questions. */
  questionsOpen?: boolean | undefined
  onQuestionsOpenChange?: ((open: boolean) => void) | undefined
  /** Delivers ONE answer for a request instance. See `ControlAnswerHandler`. */
  onControlAnswer?: ControlAnswerHandler | undefined
  /** Delivers answers for a group of pending non-blocking questions as one response. */
  onControlAnswerGroup?: ControlAnswerGroupHandler | undefined
  onSettingChange?: ProviderSettingChangeHandler | undefined
  onSendMessage: (content: string, attachments?: FileAttachment[]) => void | Promise<void>
  settingsLoading?: boolean | undefined
  /**
   * The activity level the Worker last published for this agent. `showInterrupt`
   * reads it; see there for why the level and not a boolean.
   */
  agentActivity?: AgentActivityState | undefined
  /**
   * Whether Interrupt can target THIS agent alone. False for a subagent tab
   * whose provider cannot interrupt one subagent (the worker would answer
   * FailedPrecondition), so the button is not offered at all. Defaults to true.
   */
  canInterrupt?: boolean | undefined
}

export interface QuestionGroupPage {
  request: ControlRequest
  question: ControlQuestion
  questionIndex: number
}

export interface ControlResponseHandlingResult {
  activeControlRequest: Accessor<ControlRequest | null>
  /** Pending non-blocking question requests shown together as one group. */
  activeQuestionGroup: Accessor<ControlRequest[]>
  /** The active page's backing request when showing a non-blocking question group. */
  activeQuestionPage: Accessor<QuestionGroupPage | undefined>
  /** How many non-blocking questions wait behind the composer. */
  pendingQuestionCount: Accessor<number>
  /** Show the waiting question(s) in place of the normal composer. */
  openQuestions: () => void
  /** Restore the normal composer and let the questions wait again. */
  closeQuestions: () => void
  /**
   * The prompt that the Worker read from the active request.
   *
   * Both halves of the banner take it as a prop, so the composer and the banner
   * read one request through one prompt.
   */
  activeControlSurface: Accessor<ControlPrompt | undefined>
  isAskUserQuestion: Accessor<boolean>
  /**
   * The draft key of the active request, or of the shown page of a question. The editor
   * text, the attachments, and the answer that is sent all use this key. Undefined while
   * the composer shows no request.
   */
  activeControlDraftKey: Accessor<string | undefined>
  /** The attachments of the other pages of the question that `draftKey` belongs to. */
  siblingAttachments: (draftKey: string) => readonly FileAttachment[]
  editorPlaceholder: Accessor<string | undefined>
  editorPurpose: Accessor<'answer' | 'feedback' | 'none' | undefined>
  /** Whether typed editor content replaces the control's offered options. */
  editorTextReplacesOptions: Accessor<boolean>
  showInterrupt: Accessor<boolean>
  handleControlSend: (content: string) => boolean | void | Promise<boolean | void>
  /** Sends the composer as a message, for the send chord that the user pressed. */
  handleSend: (content: string, chord?: SendChord) => boolean | void | Promise<boolean | void>
  /** Builds the sender of decisions for ONE request instance. See `decideFor` below. */
  decideFor: (request: ControlRequest) => ControlDecisionSender
  /** Submits the active question or grouped non-blocking questions as one response. */
  submitQuestionGroup: () => Promise<void>
  /** Cancels a blocking question, or skips only the current page in a non-blocking group. */
  rejectQuestion: (message: string) => Promise<void>
  recordResponse: (request: ControlRequest) => Promise<void>
  togglePlanMode: () => void
}

/** Read persisted answer fields without trusting their stored types or page limits. */
function normalizedSavedAnswer(value: unknown, questions: readonly ControlQuestion[] | undefined): ControlAnswerSeed {
  const saved = isObject(value)
    ? value
    : {}
  const entries = (field: string) => isObject(saved[field])
    ? Object.entries(saved[field])
    : []
  const page = saved.currentPage
  return {
    selections: Object.fromEntries(entries('selections').flatMap(([key, selection]) =>
      Array.isArray(selection) && selection.every(item => typeof item === 'string')
        ? [
            [key, selection],
          ]
        : [])),
    customTexts: Object.fromEntries(entries('customTexts').filter((entry): entry is [string, string] =>
      typeof entry[1] === 'string' && questions?.[Number(entry[0])]?.allowCustomText !== false)),
    currentPage: typeof page === 'number' && Number.isInteger(page) && page >= 0 && page < (questions?.length ?? 0)
      ? page
      : 0,
    switches: Object.fromEntries(entries('switches').filter((entry): entry is [string, boolean] => typeof entry[1] === 'boolean')),
    choices: Object.fromEntries(entries('choices').filter((entry): entry is [string, string] => typeof entry[1] === 'string')),
  }
}

/**
 * Return whether the answer matches the empty initial state.
 * Restoration must not overwrite an answer that the user changed during the storage read.
 */
function isBlankAnswer(value: ControlAnswerSeed): boolean {
  return (value.currentPage ?? 0) === 0
    && Object.keys(value.selections ?? {}).length === 0
    && Object.keys(value.customTexts ?? {}).length === 0
    && Object.keys(value.switches ?? {}).length === 0
    && Object.keys(value.choices ?? {}).length === 0
}

export function useControlResponseHandling(
  props: ControlResponseHandlingProps,
  answerState: ControlAnswerState,
  editorContentRefAccessor: () => EditorContentRef | undefined,
  resetEditorHeightFn: () => void,
  getAttachments?: () => FileAttachment[],
  onSendMessageOverride?: (content: string, attachments: FileAttachment[] | undefined, chord: SendChord) => boolean | void | Promise<boolean | void>,
): ControlResponseHandlingResult {
  let sendInFlight = false
  const planModeConfig = () => pluginFor(props.agent?.agentProvider)?.configuration?.planMode

  // The non-plan mode each agent was last seen in, keyed by agent id, for the
  // Shift+Tab toggle to return to.
  //
  // Keyed, because the panel serves one agent after another (`agentId` moves on
  // a tab switch), and one agent's mode is not a value of another provider's
  // axis: Claude's `acceptEdits` is not a Grok mode. An agent with no entry --
  // one that loaded already in plan mode -- returns to its OWN provider's
  // default, read when the toggle runs. A default read when the panel mounted
  // was the literal 'default': a reload mounts the panel before the agent
  // hydrates, so no provider was known yet, and Grok then received a mode that
  // it does not have.
  const previousNonPlanModes = new Map<string, string>()
  createEffect(() => {
    const pm = planModeConfig()
    if (!pm)
      return
    const mode = pm.currentMode(props.agent || {})
    if (mode !== pm.planValue)
      previousNonPlanModes.set(props.agentId, mode)
  })
  const togglePlanMode = () => {
    if (props.settingsLoading)
      return
    const pm = planModeConfig()
    const onChange = props.onSettingChange
    if (!pm || !onChange)
      return
    const agentId = props.agentId
    const currentMode = pm.currentMode(props.agent || {})
    const previousNonPlanMode = previousNonPlanModes.get(agentId) ?? pm.defaultValue
    const decision = decidePlanModeToggle({ currentMode, planValue: pm.planValue, previousNonPlanMode })
    if (decision.updatePreviousNonPlanMode !== undefined)
      previousNonPlanModes.set(agentId, decision.updatePreviousNonPlanMode)
    void onChange({
      sets: { [pm.groupKey]: decision.nextMode },
    })
  }

  // The first pending control request (if any).
  //
  // A MEMO, so that this notifies on the active request's IDENTITY. A plain
  // thunk notifies on every write to the list behind it instead. The list is a
  // Solid store array, so each write to it notifies every reader of it. A
  // queued sibling, an answer to a later request, and a reconnect sweep each
  // write that list.
  //
  // A notification that reaches the composer re-runs the keyed owners in
  // `AgentEditorPanel`. They rebuild the control components and discard their
  // local state, which unchecks the plan switches that the user checked. The
  // memo returns the same instance when the head does not change, so it stops
  // the notification there. The shown request follows one rule: the head when
  // it is blocking, or when it is non-blocking and the reader opened the
  // questions.
  const activeControlRequest = createMemo(() => shownControlRequest(props.controlRequests ?? [], props.questionsOpen ?? false))
  const activeQuestionGroup = createMemo(
    () => shownQuestionGroup(props.controlRequests ?? [], props.questionsOpen ?? false),
    undefined,
    {
      equals: (prev, next) => prev.length === next.length && prev.every((item, idx) => item === next[idx]),
    },
  )
  const questionCount = createMemo(() => pendingQuestionCount(props.controlRequests ?? []))
  const openQuestions = () => props.onQuestionsOpenChange?.(true)
  const closeQuestions = () => props.onQuestionsOpenChange?.(false)
  /** The question prompt of ONE request instance, or undefined for another kind. */
  const questionFor = (request: ControlRequest) => request.prompt.kind === 'question'
    ? request.prompt
    : undefined
  const activeQuestionPages = createMemo<QuestionGroupPage[]>(() => {
    const group = activeQuestionGroup()
    if (group.length === 0)
      return []
    const pages: QuestionGroupPage[] = []
    for (const request of group) {
      const prompt = questionFor(request)
      if (!prompt)
        continue
      prompt.questions.forEach((question, questionIndex) => {
        pages.push({ request, question, questionIndex })
      })
    }
    return pages
  })
  const activeQuestionPage = createMemo<QuestionGroupPage | undefined>(() => {
    const pages = activeQuestionPages()
    if (pages.length === 0)
      return undefined
    return pages[answerState.currentPage()] ?? pages[0]
  })
  /**
   * The draft key of question `page`, for a group of non-blocking questions and for the
   * pages of a single question request.
   */
  const questionDraftKey = (page: number): string | undefined => {
    if (!props.agentId)
      return undefined
    const groupPage = activeQuestionPages()[page]
    if (groupPage)
      return controlDraftKey(props.agentId, groupPage.request, groupPage.questionIndex)
    const request = activeControlRequest()
    return request
      ? controlDraftKey(props.agentId, request, page)
      : undefined
  }
  answerState.pageAttachments = (page: number) => getCachedAttachments(questionDraftKey(page) ?? '')
  answerState.pageAttachmentsPending = (page: number) => hasPendingAttachmentReads(questionDraftKey(page) ?? '')
  answerState.clearPageAttachments = (page: number) => {
    const key = questionDraftKey(page)
    if (key)
      clearAttachments(key)
  }
  // The provider of the active request, and the prompt that the Worker read from it.
  // Derived ONCE here, for the composer and for both halves of the banner.
  const activeSurface = createMemo<ControlPrompt | undefined>(() => {
    const group = activeQuestionGroup()
    if (group.length > 1) {
      return {
        kind: 'question',
        questions: activeQuestionPages().map(page => page.question),
      }
    }
    return activeControlRequest()?.prompt
  })

  const isAskUserQuestion = createMemo(() => activeSurface()?.kind === 'question')
  const activeControlDraftKey = createMemo(() => {
    if (!props.agentId)
      return undefined
    // Not `questionDraftKey(currentPage())`: the page can be past the end for a moment,
    // while a group shrinks. `activeQuestionPage` then answers the first page.
    const page = activeQuestionPage()
    if (page)
      return controlDraftKey(props.agentId, page.request, page.questionIndex)
    const request = activeControlRequest()
    return request
      ? controlDraftKey(props.agentId, request, isAskUserQuestion()
          ? answerState.currentPage()
          : undefined)
      : undefined
  })
  /** The draft key of each part of the active answer: every page of a question, or the one draft of another prompt. */
  const answerDraftKeys = (): string[] => {
    const surface = activeSurface()
    const keys = surface?.kind === 'question'
      ? surface.questions.map((_, page) => questionDraftKey(page))
      : [activeControlDraftKey()]
    return keys.filter(key => key !== undefined)
  }
  const siblingAttachments = (draftKey: string): readonly FileAttachment[] => {
    const keys = answerDraftKeys()
    return keys.includes(draftKey)
      ? keys.filter(key => key !== draftKey).flatMap(key => getCachedAttachments(key))
      : []
  }
  const editorPurpose = createMemo(() =>
    controlEditorPurpose(activeControlRequest(), activeQuestionGroup(), answerState.currentPage()),
  )
  const editorTextReplacesOptions = createMemo(() => {
    if (editorPurpose() === 'none')
      return false
    const surface = activeSurface()
    const question = surface?.kind === 'question'
      ? surface
      : undefined
    return !question || !typedWithOptions(question.questions[answerState.currentPage()])
  })
  const editorPlaceholder = createMemo(() => {
    switch (editorPurpose()) {
      case 'answer': return 'Type a custom answer…'
      case 'feedback': return 'Type a rejection reason…'
      default: return undefined
    }
  })

  // Whether the Interrupt button should be shown: the Worker says there is
  // something to stop, and this agent is one the stop can target.
  //
  // The Worker's level is the ONLY input, because the Worker owns every input the
  // answer is made of -- the provider's turn bookkeeping, the background-task
  // registry, the pending prompts, the process state. `activityInterruptsWork` is
  // the same rule the close guard applies, and it covers both halves:
  //
  //   - WORKING. A turn, or a background task, runs.
  //   - WAITING_FOR_USER. The agent is BLOCKED on a prompt, mid-turn. That is
  //     exactly when a reader most wants out, and hiding the button there left one
  //     way out -- answer the question. Denying is a real answer that goes to the
  //     agent and lets it carry on with something else; it is not a stop.
  //
  // A live request on its own is NOT enough, so this reads no request list. A
  // background shell can ask for permission after its agent's turn ended, and the
  // Worker calls that IDLE: there is no turn left, so a button offered on the
  // request alone offers a stop that stops nothing.
  const showInterrupt = () =>
    activityInterruptsWork(props.agentActivity ?? AgentActivityState.IDLE) && (props.canInterrupt ?? true)

  const readSavedControlState = (request: ControlRequest): unknown => {
    try {
      return localStorageGet<unknown>(controlStateStorageKey(request))
    }
    catch {
      return undefined
    }
  }

  // The request whose answer `answerState` holds right now (when not in a
  // non-blocking question group). The restore effect below assigns it; the
  // persist effect reads it.
  let answerOwner: ControlRequest | null = null

  // The non-blocking question requests currently grouped into `answerState`,
  // along with each flat page's `<instanceId>:<questionIndex>` identity so
  // appending or skipping a question remaps surviving pages without losing drafts.
  let groupOwner: ControlRequest[] = []
  let groupPageKeys: string[] = []

  // Instance IDs of grouped requests whose drafts were just cleaned up after
  // answering/skipping, so the deferred persist effect does not re-create their
  // storage keys before the remap effect drops them from `groupOwner`.
  const cleanedGroupIds = new Set<string>()

  const pageKeysForGroup = (group: readonly ControlRequest[]): string[] => {
    const keys: string[] = []
    for (const req of group) {
      const count = questionFor(req)?.questions.length ?? 0
      const inst = requestInstanceId(req)
      for (let q = 0; q < count; q++) {
        keys.push(`${inst}:${q}`)
      }
    }
    return keys
  }

  /** The answer state as one record, which is also what gets persisted. */
  const currentAnswer = (): ControlAnswerSeed => ({
    selections: answerState.selections(),
    customTexts: answerState.customTexts(),
    currentPage: answerState.currentPage(),
    switches: answerState.switches(),
    choices: answerState.choices(),
  })

  // Defaults fill only absent draft fields. An explicit empty selection is an
  // answer and must survive storage restoration and provider metadata updates.
  const applyQuestionDefaults = (request: ControlRequest) => {
    if (answerOwner !== request || !canAnswerControlRequest(request))
      return
    const questions = questionFor(request)?.questions
    if (!questions)
      return
    answerState.setSelections((previous) => {
      let next = previous
      questions.forEach((question, index) => {
        if (question.initialSelections === undefined || Object.hasOwn(previous, index))
          return
        if (next === previous)
          next = { ...previous }
        next[index] = [...question.initialSelections]
      })
      return next
    })
  }

  const applyGroupQuestionDefaults = (group: readonly ControlRequest[]) => {
    let offset = 0
    answerState.setSelections((previous) => {
      let next = previous
      for (const req of group) {
        const questions = questionFor(req)?.questions ?? []
        questions.forEach((question, qIdx) => {
          const flatIdx = offset + qIdx
          if (question.initialSelections === undefined || Object.hasOwn(previous, flatIdx))
            return
          if (next === previous)
            next = { ...previous }
          next[flatIdx] = [...question.initialSelections]
        })
        offset += questions.length
      }
      return next
    })
  }

  // Restore or remap the user's in-progress answer when the active request
  // instance or non-blocking question group changes.
  createEffect(on(
    () => [
      activeControlRequest(),
      activeQuestionGroup(),
    ] as const,
    ([request, group], prev) => {
      const prevGroup = prev?.[1] ?? []
      if (group.length > 0) {
        const nextPageKeys = pageKeysForGroup(group)
        if (prevGroup.length > 0 && groupOwner.length > 0) {
          // Staying inside the non-blocking question group (for example a new
          // question arrived or one question was skipped): preserve every
          // surviving page's in-memory selections and custom text.
          const prevActiveKey = groupPageKeys[answerState.currentPage()]
          const prevSelections = answerState.selections()
          const prevCustomTexts = answerState.customTexts()
          const selectionByKey = new Map<string, string[]>()
          const customTextByKey = new Map<string, string>()
          groupPageKeys.forEach((key, idx) => {
            if (Object.hasOwn(prevSelections, idx))
              selectionByKey.set(key, prevSelections[idx]!)
            if (Object.hasOwn(prevCustomTexts, idx))
              customTextByKey.set(key, prevCustomTexts[idx]!)
          })
          const nextSelections: Record<number, string[]> = {}
          const nextCustomTexts: Record<number, string> = {}
          nextPageKeys.forEach((key, idx) => {
            if (selectionByKey.has(key))
              nextSelections[idx] = selectionByKey.get(key)!
            if (customTextByKey.has(key))
              nextCustomTexts[idx] = customTextByKey.get(key)!
          })
          const nextActiveIdx = prevActiveKey !== undefined
            ? nextPageKeys.indexOf(prevActiveKey)
            : -1
          const nextPage = nextActiveIdx >= 0
            ? nextActiveIdx
            : Math.max(0, Math.min(answerState.currentPage(), nextPageKeys.length - 1))

          const prevIds = new Set(groupOwner.map(requestInstanceId))
          const nextIds = new Set(group.map(requestInstanceId))
          for (const id of cleanedGroupIds) {
            if (!nextIds.has(id))
              cleanedGroupIds.delete(id)
          }
          const addedRequests = group.filter(req => !prevIds.has(requestInstanceId(req)))
          answerOwner = null
          groupOwner = group
          groupPageKeys = nextPageKeys
          if (addedRequests.length > 0 && props.agentId) {
            for (const req of addedRequests) {
              const stored = readSavedControlState(req)
              if (!stored)
                continue
              const reqQuestions = questionFor(req)?.questions
              const saved = normalizedSavedAnswer(stored, reqQuestions)
              const inst = requestInstanceId(req)
              const count = reqQuestions?.length ?? 0
              for (let q = 0; q < count; q++) {
                const flatIdx = groupPageKeys.indexOf(`${inst}:${q}`)
                if (flatIdx < 0)
                  continue
                const hasMemSel = (nextSelections[flatIdx]?.length ?? 0) > 0
                const hasMemText = (nextCustomTexts[flatIdx]?.length ?? 0) > 0
                if (!hasMemSel && !hasMemText) {
                  const savedSel = saved.selections?.[q]
                  if (savedSel)
                    nextSelections[flatIdx] = savedSel
                  const savedText = saved.customTexts?.[q]
                  if (savedText)
                    nextCustomTexts[flatIdx] = savedText
                }
              }
            }
          }
          batch(() => {
            answerState.setResponseError('')
            answerState.setSelections(nextSelections)
            answerState.setCustomTexts(nextCustomTexts)
            answerState.setCurrentPage(nextPage)
            applyGroupQuestionDefaults(group)
            answerState.setReady(true)
          })
          return
        }

        // Entering a non-blocking question group from null or from a blocking request.
        answerOwner = null
        groupOwner = group
        groupPageKeys = nextPageKeys
        cleanedGroupIds.clear()
        batch(() => {
          answerState.setResponsePending(false)
          answerState.setResponseError('')
          if (prev !== undefined) {
            answerState.setSelections({})
            answerState.setCustomTexts({})
            answerState.setCurrentPage(0)
            answerState.setSwitches({})
            answerState.setChoices({})
            answerState.setSecrets({})
          }
          if (props.agentId) {
            if (isBlankAnswer(currentAnswer())) {
              const restoredSelections: Record<number, string[]> = {}
              const restoredCustomTexts: Record<number, string> = {}
              let restoredPage = 0
              let offset = 0
              for (const req of group) {
                const reqQuestions = questionFor(req)?.questions
                const count = reqQuestions?.length ?? 0
                const stored = readSavedControlState(req)
                if (stored) {
                  const saved = normalizedSavedAnswer(stored, reqQuestions)
                  for (let q = 0; q < count; q++) {
                    const savedSel = saved.selections?.[q]
                    if (savedSel)
                      restoredSelections[offset + q] = savedSel
                    const savedText = saved.customTexts?.[q]
                    if (savedText)
                      restoredCustomTexts[offset + q] = savedText
                  }
                  if (group.length === 1 && saved.currentPage !== undefined)
                    restoredPage = saved.currentPage
                }
                offset += count
              }
              answerState.setSelections(restoredSelections)
              answerState.setCustomTexts(restoredCustomTexts)
              answerState.setCurrentPage(restoredPage)
            }
            applyGroupQuestionDefaults(group)
          }
          answerState.setReady(true)
        })
        return
      }

      // Single-request path (blocking control requests, or non-groupable head).
      groupOwner = []
      groupPageKeys = []
      cleanedGroupIds.clear()
      answerOwner = request
      batch(() => {
        answerState.setResponsePending(false)
        answerState.setResponseError('')
        if (prev !== undefined) {
          answerState.setSelections({})
          answerState.setCustomTexts({})
          answerState.setCurrentPage(0)
          answerState.setSwitches({})
          answerState.setChoices({})
          answerState.setSecrets({})
        }
        if (request && props.agentId) {
          const stored = readSavedControlState(request)
          if (stored && isBlankAnswer(currentAnswer())) {
            const saved = normalizedSavedAnswer(stored, questionFor(request)?.questions)
            answerState.setSelections(saved.selections ?? {})
            answerState.setCustomTexts(saved.customTexts ?? {})
            answerState.setCurrentPage(saved.currentPage ?? 0)
            answerState.setSwitches(saved.switches ?? {})
            answerState.setChoices(saved.choices ?? {})
          }
          applyQuestionDefaults(request)
        }
        answerState.setReady(true)
      })
    },
  ))

  // Provider metadata can add defaults after the stored answer was restored.
  createEffect(() => {
    const group = activeQuestionGroup()
    if (group.length > 0) {
      if (!answerState.ready())
        return
      applyGroupQuestionDefaults(group)
      return
    }
    const request = activeControlRequest()
    if (!request || !answerState.ready())
      return
    applyQuestionDefaults(request)
  })

  // Persist the answers under the key of the request(s) they BELONG to.
  createEffect(() => {
    const value = currentAnswer()
    if (!props.agentId)
      return
    if (groupOwner.length > 0) {
      let offset = 0
      for (const req of groupOwner) {
        const count = questionFor(req)?.questions.length ?? 0
        const reqSelections: Record<number, string[]> = {}
        const reqCustomTexts: Record<number, string> = {}
        for (let q = 0; q < count; q++) {
          const sel = value.selections?.[offset + q]
          if (sel !== undefined)
            reqSelections[q] = sel
          const txt = value.customTexts?.[offset + q]
          if (txt !== undefined)
            reqCustomTexts[q] = txt
        }
        const seed: ControlAnswerSeed = {
          selections: reqSelections,
          customTexts: reqCustomTexts,
          currentPage: groupOwner.length === 1
            ? (value.currentPage ?? 0)
            : 0,
          switches: {},
          choices: {},
        }
        offset += count
        const inst = requestInstanceId(req)
        if (cleanedGroupIds.has(inst))
          continue
        const key = controlStateStorageKey(req)
        if (isBlankAnswer(seed) && localStorageGet(key) === undefined)
          continue
        localStorageSet(key, seed)
      }
      return
    }
    const owner = answerOwner
    if (!owner)
      return
    const key = controlStateStorageKey(owner)
    if (isBlankAnswer(value) && localStorageGet(key) === undefined)
      return
    localStorageSet(key, value)
  })

  // Discards the stored drafts of ONE answered request: its editor text on every page, and
  // its saved selection state. The control store forgets its attachments when it removes
  // the request.
  const cleanupControlRequestDrafts = (request: ControlRequest) => {
    if (!request.agentId)
      return
    clearDraft(controlDraftKey(request.agentId, request))
    const pages = questionFor(request)?.questions.length ?? 0
    for (let page = 0; page < pages; page++)
      clearDraft(controlDraftKey(request.agentId, request, page))
    localStorageRemove(controlStateStorageKey(request))
    if (answerOwner === request)
      answerOwner = null
    if (groupOwner.includes(request))
      cleanedGroupIds.add(requestInstanceId(request))
  }

  // Capture the request instance before delivery. Never read a different request from the store to send an answer.
  // Keep its drafts until the server accepts the answer, so a failed delivery permits retry and reload.
  const pendingResponses = new Set<string>()
  const responseIsCurrent = (request: ControlRequest): boolean => {
    if (props.agentId !== request.agentId)
      return false
    const active = activeControlRequest()
    if (active?.agentId === request.agentId && requestInstanceId(active) === requestInstanceId(request))
      return true
    return activeQuestionGroup().some(item => item.agentId === request.agentId && requestInstanceId(item) === requestInstanceId(request))
  }
  /**
   * Delivers ONE answer and reports how that ended.
   *
   * `failed` means the worker took the bytes but left the request open -- it
   * recorded the response, or it could not confirm delivery. Nothing is cleaned
   * up then: the drafts, the saved answers and the editor text all stay, so the
   * user can send again. A caller that clears the composer must read this. An
   * answer that came too late has no request any more, so its draft goes also.
   */
  const submitResponse = async (request: ControlRequest, answer: ControlAnswer): Promise<ControlAnswerResult> => {
    const key = JSON.stringify([request.agentId, request.requestId, request.claimToken ?? ''])
    if (pendingResponses.has(key))
      throw new ReportedControlResponseError(new Error('LeapMux sends an answer to this request already.'))
    pendingResponses.add(key)
    const markedPending = responseIsCurrent(request)
    if (markedPending) {
      answerState.setResponsePending(true)
      answerState.setResponseError('')
    }
    try {
      if (!props.onControlAnswer)
        throw new Error('The response handler is unavailable.')
      if (answer.kind === 'decision' && !canSendControlResponse(request))
        throw new Error('Check the status before you send an answer.')
      const result = await props.onControlAnswer(request, answer)
      if (result === 'failed')
        return result
      cleanupControlRequestDrafts(request)
      const active = activeControlRequest()
      if (props.agentId === request.agentId && (!active || requestInstanceId(active) === requestInstanceId(request)))
        resetEditorHeightFn()
      return result
    }
    catch (cause) {
      const error = new ReportedControlResponseError(cause)
      if (responseIsCurrent(request))
        answerState.setResponseError(error.message)
      else
        showWarnToast('Could not send the answer', cause)
      throw error
    }
    finally {
      pendingResponses.delete(key)
      if ((markedPending || responseIsCurrent(request)) && props.agentId === request.agentId && pendingResponses.size === 0)
        answerState.setResponsePending(false)
    }
  }

  const submitGroupResponse = async (entries: readonly ControlAnswerGroupEntry[]): Promise<ControlAnswerResult> => {
    if (entries.length === 0)
      return 'failed'
    if (entries.length === 1) {
      const only = entries[0]!
      return submitResponse(only.request, { kind: 'decision', decision: only.decision })
    }
    const keys = entries.map(entry => JSON.stringify([entry.request.agentId, entry.request.requestId, entry.request.claimToken ?? '']))
    if (keys.some(key => pendingResponses.has(key)))
      throw new ReportedControlResponseError(new Error('LeapMux sends an answer to one or more of these questions already.'))
    for (const key of keys)
      pendingResponses.add(key)
    const firstRequest = entries[0]!.request
    const markedPending = responseIsCurrent(firstRequest)
    if (markedPending) {
      answerState.setResponsePending(true)
      answerState.setResponseError('')
    }
    try {
      if (!props.onControlAnswerGroup)
        throw new Error('The grouped response handler is unavailable.')
      if (entries.some(entry => !canSendControlResponse(entry.request)))
        throw new Error('Check the status before you send an answer.')
      const result = await props.onControlAnswerGroup(entries)
      if (result === 'failed')
        return result
      for (const entry of entries)
        cleanupControlRequestDrafts(entry.request)
      if (props.agentId === firstRequest.agentId)
        resetEditorHeightFn()
      return result
    }
    catch (cause) {
      const error = new ReportedControlResponseError(cause)
      if (responseIsCurrent(firstRequest))
        answerState.setResponseError(error.message)
      else
        showWarnToast('Could not send the answer', cause)
      throw error
    }
    finally {
      for (const key of keys)
        pendingResponses.delete(key)
      if ((markedPending || responseIsCurrent(firstRequest)) && props.agentId === firstRequest.agentId && pendingResponses.size === 0)
        answerState.setResponsePending(false)
    }
  }

  const buildQuestionGroupEntries = (group: readonly ControlRequest[]): ControlAnswerGroupEntry[] => {
    const entries: ControlAnswerGroupEntry[] = []
    let offset = 0
    for (const req of group) {
      const prompt = questionFor(req)
      if (!prompt)
        continue
      entries.push({
        request: req,
        decision: questionDecisionFromSlice(answerState, prompt.questions, offset),
      })
      offset += prompt.questions.length
    }
    return entries
  }

  /**
   * Refuses a send while a file of this answer is still being read, and tells the user. The
   * answer would leave without the file, and an empty answer to a permission approves it.
   *
   * A send that waits for the read is no alternative: when the read fails, the answer is
   * empty again.
   */
  const refusesPendingReads = (): boolean => {
    if (!answerDraftKeys().some(hasPendingAttachmentReads))
      return false
    showWarnToast(ATTACHMENT_READ_PENDING_WARNING)
    return true
  }

  const submitQuestionGroup = async (): Promise<void> => {
    if (refusesPendingReads())
      return
    const group = activeQuestionGroup()
    if (group.length > 1) {
      await submitGroupResponse(buildQuestionGroupEntries(group))
      return
    }
    const req = activeControlRequest()
    const question = req
      ? questionFor(req)
      : undefined
    if (!req || !question)
      return
    await submitResponse(req, {
      kind: 'decision',
      decision: questionDecision(answerState, question),
    })
  }

  const rejectQuestion = async (message: string): Promise<void> => {
    const page = activeQuestionPage()
    const target = page?.request ?? activeControlRequest()
    if (!target)
      return
    await submitResponse(target, {
      kind: 'decision',
      decision: cancelQuestionDecision(message),
    })
  }

  /** The sender of decisions for ONE request instance. */
  const decideFor = (request: ControlRequest): ControlDecisionSender =>
    decision => submitResponse(request, { kind: 'decision', decision })
  const recordResponse = async (request: ControlRequest): Promise<void> => {
    await submitResponse(request, { kind: 'record' })
  }

  /** Whether the editor can drop its text. Only a request that stays open needs it again. */
  const clearsComposer = async (response: Promise<ControlAnswerResult>): Promise<boolean> => await response !== 'failed'

  const handleControlSend = (content: string): boolean | void | Promise<boolean | void> => {
    if (editorPurpose() === 'none' || answerState.responsePending() || !canSendControlResponse(activeControlRequest()))
      return false
    const req = activeControlRequest()
    if (!req)
      return
    if (!answerState.ready() || refusesPendingReads())
      return false
    const group = activeQuestionGroup()
    if (group.length > 1) {
      const questions = activeQuestionPages().map(page => page.question)
      let sending: Promise<boolean> = Promise.resolve(false)
      const submitted = trySubmitAskUserQuestion(
        answerState,
        questions,
        content,
        () => {
          sending = clearsComposer(submitGroupResponse(buildQuestionGroupEntries(group)))
        },
        editorContentRefAccessor(),
      )
      if (!submitted)
        return false
      return sending
    }
    // Classify the CAPTURED request, not whatever the store holds by now. A question
    // answers through its own form, which saves the editor text into the current
    // page first; any other prompt maps the text to a decision by its kind.
    const question = questionFor(req)
    if (question) {
      // trySubmitAskUserQuestion calls the submit only when every question has an
      // answer, so the default never reaches the editor.
      let sending: Promise<boolean> = Promise.resolve(false)
      const submitted = trySubmitAskUserQuestion(
        answerState,
        question.questions,
        content,
        () => {
          sending = clearsComposer(submitResponse(req, {
            kind: 'decision',
            decision: questionDecision(answerState, question),
          }))
        },
        editorContentRefAccessor(),
      )
      if (!submitted)
        return false
      // The editor clears the composer for a `true` and keeps the draft for anything
      // else, so a response the worker only RECORDED does not discard text the user
      // still has to send.
      return sending
    }
    const decision = composerDecision(req.prompt, content, getCachedAttachments(controlDraftKey(req.agentId, req)))
    if (!decision)
      return false
    return clearsComposer(submitResponse(req, { kind: 'decision', decision }))
  }

  const handleSend = (content: string, chord: SendChord = 'primary'): boolean | void | Promise<boolean | void> => {
    const currentAttachments = getAttachments?.() ?? []
    if (content.trim().length < 1 && currentAttachments.length === 0)
      return false
    if (sendInFlight)
      return false
    const attachmentsToSend = currentAttachments.length > 0
      ? currentAttachments
      : undefined
    sendInFlight = true
    let sent: boolean | void | Promise<boolean | void>
    try {
      // Only the override decides by chord. The plain handler takes a
      // schedule as its third argument, so it gets no chord.
      sent = onSendMessageOverride
        ? onSendMessageOverride(content, attachmentsToSend, chord)
        : props.onSendMessage(content, attachmentsToSend)
    }
    catch (error) {
      sendInFlight = false
      throw error
    }
    // `false` is the composer's REFUSAL: the caller rejected the send (an
    // expired schedule draft) and the editor must keep its text. Propagating
    // it is the whole contract -- swallowing it here would clear a draft the
    // user still holds.
    if (sent === false) {
      sendInFlight = false
      return false
    }
    if (sent instanceof Promise) {
      return sent.then((settled) => {
        if (settled === false)
          return false
        resetEditorHeightFn()
        return undefined
      }).finally(() => {
        sendInFlight = false
      })
    }
    sendInFlight = false
    resetEditorHeightFn()
  }

  return {
    activeControlRequest,
    activeQuestionGroup,
    activeQuestionPage,
    pendingQuestionCount: questionCount,
    openQuestions,
    closeQuestions,
    activeControlSurface: activeSurface,
    handleControlSend,
    handleSend,
    isAskUserQuestion,
    activeControlDraftKey,
    siblingAttachments,
    editorPlaceholder,
    editorPurpose,
    editorTextReplacesOptions,
    decideFor,
    submitQuestionGroup,
    rejectQuestion,
    recordResponse,
    showInterrupt,
    togglePlanMode,
  }
}
