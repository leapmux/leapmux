import type { Component } from 'solid-js'
import type { ControlQuestion } from '../model/question'
import type { ActionsProps, ControlAnswerState, EditorContentRef } from './types'
import type { ControlRequest } from '~/stores/control.store'
import { createUniqueId, For, Show } from 'solid-js'
import { apiLoadingTimeoutMs } from '~/api/transport'
import { Spinner } from '~/components/common/Spinner'
import { Tooltip } from '~/components/common/Tooltip'
import { createLoadingSignal } from '~/hooks/createLoadingSignal'
import { pluralize } from '~/lib/plural'
import * as styles from '../ControlRequestBanner.css'
import { MarkdownText } from '../MarkdownText'
import { CollapsibleList } from './CollapsibleList'
import { actionButtonClass, ControlActionRow } from './ControlActionRow'
import { selectedOptions, typedWithOptions } from './controlDecision'
import { controlRequestImageScope } from './controlResponseState'
import { QuestionOptionItem } from './QuestionOptionItem'
import { questionOptionValue } from './types'

// ---------------------------------------------------------------------------
// Selection helpers
// ---------------------------------------------------------------------------

function toggleSelection(state: ControlAnswerState, qIdx: number, value: string, multiSelect: boolean, totalQuestions: number) {
  if (!multiSelect) {
    state.setCustomTexts((prev) => {
      if (!(qIdx in prev))
        return prev
      return { ...prev, [qIdx]: '' }
    })
    state.clearPageAttachments(qIdx)
  }
  state.setSelections((prev) => {
    const current = prev[qIdx] ?? []
    if (multiSelect) {
      const newSel = current.includes(value)
        ? current.filter(selected => selected !== value)
        : [...current, value]
      return { ...prev, [qIdx]: newSel }
    }
    return {
      ...prev,
      [qIdx]: [value],
    }
  })
  // Auto-advance to next page on single-select option click (multi-question only)
  if (!multiSelect && totalQuestions > 1) {
    const nextPage = state.currentPage() + 1
    if (nextPage < totalQuestions) {
      state.setCurrentPage(nextPage)
    }
  }
}

/** Save the typed text of `page`. It replaces the chosen option, where one answer cannot hold both. */
function saveCustomText(state: ControlAnswerState, question: ControlQuestion | undefined, page: number, text: string) {
  state.setCustomTexts(prev => ({ ...prev, [page]: text }))
  if (text.trim() && !typedWithOptions(question))
    state.setSelections(prev => ({ ...prev, [page]: [] }))
}

/** Whether `count` chosen options satisfy the question's native selection counts. */
function selectionWithinLimits(question: ControlQuestion | undefined, count: number): boolean {
  const min = question?.minimumSelections
  const max = question?.maximumSelections
  if (min !== undefined && count < min)
    return false
  if (max !== undefined && count > max)
    return false
  return true
}

/**
 * The count sentence for a question that states native selection counts, or
 * null when it states none. `Select 2 options` (an exact count), `Select 2 to 3
 * options` (a range), `Select at least 2 options` / `Select up to 3 options`
 * (one end).
 */
export function selectionCountPhrase(question: ControlQuestion): string | null {
  const min = question.minimumSelections
  const max = question.maximumSelections
  if (min !== undefined && max !== undefined) {
    return min === max
      ? `Select ${min} options`
      : `Select ${min} to ${max} options`
  }
  if (min !== undefined)
    return `Select at least ${min} options`
  if (max !== undefined)
    return `Select up to ${max} options`
  return null
}

/** An answer needs content unless the provider accepts an explicit empty answer. */
function isPageAnsweredWithOption(state: ControlAnswerState, qIdx: number, question?: ControlQuestion): boolean {
  const sel = selectedOptions(state, question, qIdx)
  // A selection outside the native counts is not an answer, whatever text or
  // attachment sits beside it: custom input is a NOTE on the selection, and
  // cannot complete a partial selection. A selection within the counts is
  // complete on its own.
  if (sel.length > 0)
    return selectionWithinLimits(question, sel.length)
  const customText = state.customTexts()[qIdx]?.trim()
  const hasAttachments = state.pageAttachments(qIdx).length > 0
  if ((customText || hasAttachments) && question?.allowCustomText !== false)
    return true
  return question?.allowEmpty === true
}

/**
 * Why the submit refuses to send, or the empty string when nothing blocks it.
 *
 * The control already states what it ASKS. This states what it WAITS for, which a
 * disabled button cannot. A submit greyed out beside four preset options reads as
 * "these options are the only answer", and the composer is the other half of the
 * answer surface: it carries the placeholder "Type a custom answer…" for as long
 * as a question is open. The parity census read the disabled button that way and
 * reported the typed answer as a state no provider could reach.
 *
 * `isAnswered` is the caller's own predicate, because the actions component counts
 * unsaved composer text as an answer and this reason must agree with the `disabled`
 * it explains. A reason that disagrees with the button is worse than no reason.
 */
export function submitBlockedReason(questions: readonly ControlQuestion[], isAnswered: (index: number) => boolean): string {
  // `allAnswered` refuses an empty list, so the submit is disabled with no question
  // on screen to explain it. A payload that parsed to nothing reaches this, and the
  // reader otherwise sees a dead button beside a bare title.
  if (questions.length === 0)
    return 'This request carries no question to answer.'
  const waiting = questions.findIndex((_, index) => !isAnswered(index))
  if (waiting < 0)
    return ''
  // `findIndex` yields a valid index when non-negative; `?.` is the type-level
  // guard alone.
  const waitingQuestion = questions[waiting]
  const counts = waitingQuestion
    ? selectionCountPhrase(waitingQuestion)
    : null
  if (waitingQuestion?.allowCustomText === false) {
    return counts !== null
      ? `${counts}.`
      : 'Choose an option. This agent accepts selected options only.'
  }
  const reason = counts !== null
    ? `${counts}, or type a custom answer below.`
    : waitingQuestion?.options?.length
      ? 'Choose an option, or type a custom answer below.'
      : 'Type a custom answer below.'
  return questions.length > 1
    ? `Every question needs an answer. ${reason}`
    : reason
}

/**
 * Save the current editor text into answerState and submit if all questions are
 * answered.  Returns `true` when the response was sent (caller should clear
 * the editor), `false` otherwise.
 *
 * In multi-question mode, when not all questions are answered yet, navigates
 * to the next unanswered question (wrapping around from the end).
 */
export function trySubmitAskUserQuestion(
  state: ControlAnswerState,
  questions: readonly ControlQuestion[],
  currentContent: string,
  onSubmit: () => void,
  editorContentRef?: EditorContentRef,
): boolean {
  // A payload that parsed to no question has nothing to answer; sending would
  // reply "answered" to a question nobody asked.
  if (questions.length === 0)
    return false

  // Save current editor text to the current page.
  const page = state.currentPage()
  if (questions[page]?.allowCustomText === false && (currentContent.trim() || state.pageAttachments(page).length > 0))
    return false
  saveCustomText(state, questions[page], page, currentContent)

  // Check if every question is now answered.
  let allAnswered = true
  for (let i = 0; i < questions.length; i++) {
    if (!isPageAnsweredWithOption(state, i, questions[i])) {
      allAnswered = false
      break
    }
  }

  if (!allAnswered && questions.length > 1) {
    // Navigate to the next unanswered question with wrap-around.
    for (let offset = 1; offset < questions.length; offset++) {
      const idx = (page + offset) % questions.length
      if (!isPageAnsweredWithOption(state, idx, questions[idx])) {
        state.setCurrentPage(idx)
        editorContentRef?.set(state.customTexts()[idx] ?? '')
        break
      }
    }
    return false
  }

  if (!allAnswered)
    return false

  // Build and send the response.
  onSubmit()
  return true
}

// ---------------------------------------------------------------------------
// Content and Actions components
// ---------------------------------------------------------------------------

/** The questions of one request, as the Worker read them, with the reader's choices. */
export const AskUserQuestionContent: Component<{
  request: ControlRequest
  answerState: ControlAnswerState
  optionsDisabled?: boolean
  questions: readonly ControlQuestion[]
  /** Text that the request states for all of its questions together. */
  message?: string | undefined
}> = (props) => {
  const questions = () => props.questions
  const currentPage = () => props.answerState.currentPage()
  const currentQuestion = () => questions()[currentPage()]
  const fallbackScopeId = createUniqueId()
  const imageScope = () => controlRequestImageScope(props.request, fallbackScopeId)
  const markdownContext = {
    get imageScope() {
      return imageScope()
    },
  }

  return (
    <>
      <div class={styles.controlBannerTitle}>Agent question</div>
      <Show when={props.message}>
        {message => (
          <div data-testid="control-question-message">
            <MarkdownText text={message()} context={markdownContext} />
          </div>
        )}
      </Show>
      <Show when={questions().length > 1}>
        <div class={styles.questionPageHeader}>
          Question
          {' '}
          {currentPage() + 1}
          {' '}
          of
          {' '}
          {questions().length}
        </div>
      </Show>
      <Show when={currentQuestion()}>
        {(q) => {
          const qIdx = currentPage
          const selected = () => selectedOptions(props.answerState, q(), qIdx())
          // An unchecked option locks once the selection reaches the maximum;
          // a checked one stays live so the reader can release a slot.
          const maxed = () => {
            const max = q().maximumSelections
            return max !== undefined && selected().length >= max
          }
          const counts = () => selectionCountPhrase(q())
          return (
            <div class={styles.questionGroup} data-testid="control-question-group">
              <Show when={q().context}>
                {context => (
                  <div class={styles.questionContext} data-testid="control-question-context">
                    <MarkdownText text={context()} context={markdownContext} />
                  </div>
                )}
              </Show>
              <div class={styles.questionLabel}>{q().question}</div>
              <Show when={counts()}>
                {phrase => (
                  <div class={styles.questionCountHint} data-testid="control-selection-hint">
                    {phrase()}
                    {' '}
                    if you use options.
                  </div>
                )}
              </Show>
              <div
                class={styles.optionList}
                style={props.optionsDisabled
                  ? { 'opacity': '0.5', 'pointer-events': 'none' }
                  : undefined}
              >
                <Show
                  when={q().multiSelect}
                  fallback={(() => {
                    const radioName = createUniqueId()
                    return (
                      <fieldset>
                        <CollapsibleList
                          items={q().options}
                          maxVisible={4}
                          moreLabel={n => `Show ${pluralize(n, 'More Option')}\u2026`}
                          renderItem={opt => (
                            <QuestionOptionItem
                              option={opt}
                              type="radio"
                              name={radioName}
                              checked={selected()[0] === questionOptionValue(opt)}
                              onChange={() => toggleSelection(props.answerState, qIdx(), questionOptionValue(opt), false, questions().length)}
                              imageScope={imageScope()}
                              {...(props.optionsDisabled === undefined
                                ? {}
                                : { disabled: props.optionsDisabled })}
                            />
                          )}
                        />
                      </fieldset>
                    )
                  })()}
                >
                  <CollapsibleList
                    items={q().options}
                    maxVisible={4}
                    moreLabel={n => `Show ${pluralize(n, 'More Option')}\u2026`}
                    renderItem={opt => (
                      <QuestionOptionItem
                        option={opt}
                        type="checkbox"
                        checked={selected().includes(questionOptionValue(opt))}
                        onChange={() => toggleSelection(props.answerState, qIdx(), questionOptionValue(opt), true, questions().length)}
                        imageScope={imageScope()}
                        disabled={props.optionsDisabled === true || (maxed() && !selected().includes(questionOptionValue(opt)))}
                      />
                    )}
                  />
                </Show>
              </div>
              <Show when={q().allowCustomText === false}>
                <p class={styles.bannerHint}>This agent accepts selected options only.</p>
              </Show>
            </div>
          )
        }}
      </Show>
    </>
  )
}

export const AskUserQuestionActions: Component<ActionsProps & {
  questions: readonly ControlQuestion[]
  onSubmitAnswers: () => Promise<void>
  onReject: (message: string) => Promise<void>
}> = (props) => {
  const questions = () => props.questions

  /** Check if question at index is answered, accounting for unsaved editor content on the current page. */
  const isPageAnswered = (qIdx: number) => {
    if (isPageAnsweredWithOption(props.answerState, qIdx, questions()[qIdx]))
      return true
    // The current page's editor text hasn't been saved to customTexts yet. It
    // completes the page only while the page holds no selection: text beside a
    // selection is a NOTE on it, and a selection outside the native counts
    // stays incomplete whatever the note says.
    return qIdx === props.answerState.currentPage() && props.hasEditorContent
      && questions()[qIdx]?.allowCustomText !== false
      && selectedOptions(props.answerState, questions()[qIdx], qIdx).length === 0
  }

  const allAnswered = () => {
    const qs = questions()
    for (let i = 0; i < qs.length; i++) {
      if (!isPageAnswered(i))
        return false
    }
    return qs.length > 0
  }

  const anyUnanswered = () => {
    const qs = questions()
    for (let i = 0; i < qs.length; i++) {
      if (!isPageAnswered(i))
        return true
    }
    return false
  }

  /**
   * Save the editor text into customTexts for the current page.
   * An EMPTY editor saves too, so an answer that the user deleted stays deleted.
   */
  const saveEditorToCurrentPage = () => {
    const editor = props.editorContentRef?.()
    if (!editor)
      return
    const text = editor.get()
    const page = props.answerState.currentPage()
    if (questions()[page]?.allowCustomText === false)
      return
    saveCustomText(props.answerState, questions()[page], page, text)
  }

  /** Restore editor content from customTexts for a given page. */
  const restoreEditorForPage = (page: number) => {
    const editor = props.editorContentRef?.()
    if (!editor)
      return
    const savedText = props.answerState.customTexts()[page] ?? ''
    editor.set(savedText)
  }

  const navigateToPage = (newPage: number) => {
    if (newPage === props.answerState.currentPage())
      return
    saveEditorToCurrentPage()
    props.answerState.setCurrentPage(newPage)
    restoreEditorForPage(newPage)
  }

  const { loading: submitting, start: startSubmitting, stop: stopSubmitting } = createLoadingSignal(apiLoadingTimeoutMs())
  const { loading: stopping, start: startStopping, stop: stopStopping } = createLoadingSignal(apiLoadingTimeoutMs())
  const isSubmitting = () => submitting() || (props.answerState.responsePending() && !stopping())

  // The reset goes in `finally`, not in `catch`. A send that RESOLVES can still
  // leave the request open: the worker records a response it cannot confirm, the
  // store keeps the request, and this component stays mounted. With the reset in
  // the catch alone, the button then read "Submitting…" and refused every further
  // answer until the loading timeout fired, on a card that still needs one. A
  // COMPLETED answer unmounts this component, where the reset costs nothing.
  //
  // The `catch` stays. A bare `finally` would let the rejection escape, and
  // handleYolo calls this with `void`, which makes it an unhandled rejection.
  //
  // This sends answerState as it is. A caller that holds editor text saves it
  // first: see handleSubmit and handleYolo.
  const submitAnswers = async () => {
    startSubmitting()
    try {
      await props.onSubmitAnswers()
    }
    catch {
      // submitResponse already reported the failure on answerState.
    }
    finally {
      stopSubmitting()
    }
  }

  const handleSubmit = async () => {
    saveEditorToCurrentPage()
    await submitAnswers()
  }

  const handleStop = async () => {
    startStopping()
    try {
      // A skip of a non-blocking question is a decision to answer none of it,
      // and Codex keeps no pending question state: the empty reason sends
      // nothing on. A blocking request still stops with the user's words.
      await props.onReject(props.request.nonBlocking ? '' : 'User stopped')
    }
    catch {
      // As above: the failure already reached answerState.
    }
    finally {
      stopStopping()
    }
  }

  const canAutoFill = () => questions().every((question, index) => {
    if (isPageAnswered(index) || question.allowCustomText !== false)
      return true
    const count = Math.max(1, question.minimumSelections ?? 1)
    return question.options.length >= count && selectionWithinLimits(question, count)
  })

  /**
   * Fill every unanswered page with the recommended-option answer, then submit.
   *
   * The editor is saved FIRST. Unsaved editor text is the current page's answer,
   * so the fill must see it and keep it. A save after the fill writes the editor
   * into the current page again, and an empty editor then erases the answer that
   * the fill just wrote. That is why this submits through submitAnswers and not
   * through handleSubmit, which saves the editor again.
   */
  const handleYolo = () => {
    if (!canAutoFill())
      return
    saveEditorToCurrentPage()
    const qs = questions()
    // The fill clears the files of each page that it fills, and a clear ends the read of a
    // file that the user just attached there. The submit refuses while a file is being
    // read, and tells the user.
    if (qs.some((_, page) => props.answerState.pageAttachmentsPending(page))) {
      void submitAnswers()
      return
    }
    for (let i = 0; i < qs.length; i++) {
      if (!isPageAnsweredWithOption(props.answerState, i, qs[i])) {
        const question = qs[i]!
        props.answerState.clearPageAttachments(i)
        if (question.allowCustomText === false) {
          const count = Math.max(1, question.minimumSelections ?? 1)
          props.answerState.setCustomTexts(prev => ({ ...prev, [i]: '' }))
          props.answerState.setSelections(prev => ({
            ...prev,
            [i]: question.options.slice(0, count).map(questionOptionValue),
          }))
          continue
        }
        // A page left unanswered can hold a selection outside its native
        // counts; the fill replaces that partial answer, not just fills a blank.
        props.answerState.setCustomTexts(prev => ({ ...prev, [i]: 'Go with the recommended option.' }))
        props.answerState.setSelections(prev => ({ ...prev, [i]: [] }))
      }
    }
    void submitAnswers()
  }

  return (
    <ControlActionRow
      secondary={(
        <>
          <button
            type="button"
            class={actionButtonClass(true)}
            onClick={handleStop}
            disabled={stopping()}
            data-testid={props.request.nonBlocking ? 'control-skip-btn' : 'control-stop-btn'}
          >
            <Show when={stopping()}><Spinner /></Show>
            {stopping()
              ? (props.request.nonBlocking ? 'Skipping…' : 'Stopping…')
              : (props.request.nonBlocking ? 'Skip' : 'Stop')}
          </button>
          <Tooltip text="Auto-fill unanswered questions and submit">
            <button
              type="button"
              class={actionButtonClass(true)}
              onClick={handleYolo}
              disabled={!anyUnanswered() || !canAutoFill()}
              data-testid="control-yolo-btn"
            >
              YOLO
            </button>
          </Tooltip>
        </>
      )}
      navigation={(
        <Show when={questions().length > 1}>
          <div class={styles.paginationContainer} data-testid="control-pagination">
            <For each={questions()}>
              {(_, idx) => {
                const isCurrent = () => props.answerState.currentPage() === idx()
                const answered = () => isPageAnswered(idx())
                return (
                  <button
                    type="button"
                    class={`${styles.paginationItem} ${isCurrent()
                      ? styles.paginationItemCurrent
                      : ''} ${answered()
                      ? styles.paginationItemAnswered
                      : ''}`}
                    onClick={() => navigateToPage(idx())}
                  >
                    {idx() + 1}
                  </button>
                )
              }}
            </For>
          </div>
        </Show>
      )}
      primary={(
        <Tooltip text={submitBlockedReason(questions(), isPageAnswered)}>
          <button
            type="button"
            class={actionButtonClass()}
            onClick={handleSubmit}
            disabled={!allAnswered() || isSubmitting()}
            data-testid="control-submit-btn"
          >
            <Show when={isSubmitting()}><Spinner /></Show>
            {isSubmitting()
              ? 'Submitting…'
              : 'Submit'}
          </button>
        </Tooltip>
      )}
    />
  )
}
