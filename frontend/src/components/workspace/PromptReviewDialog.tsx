import type { Component } from 'solid-js'
import type { AttentionQueueActions, TabAttentionItem } from './attentionQueue'
import type { RequestedFile } from './requestedFiles'
import type { ControlRequest } from '~/stores/control.store'
import { createMemo, createSignal, createUniqueId, For, Show } from 'solid-js'
import { approvedText, commandDescription, otherArguments, permissionSubject, subjectIsProse, wholePermission } from '~/components/chat/model/permissionPromptFormat'
import { AgentProviderIcon } from '~/components/common/AgentProviderIcon'
import { shouldShowWorkerIcon } from '~/components/common/EntityRef'
import { NoticeBox } from '~/components/common/NoticeBox'
import { ReviewDialog } from '~/components/common/ReviewDialog'
import { sourcePart } from '~/components/common/sourceLine.css'
import { textLabel } from '~/components/common/textParts.css'
import { showInfoToast } from '~/components/common/Toast'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { showHiddenCharacters, showHiddenInCode, trimBlanks } from '~/lib/hiddenCharacters'
import { prettifyArgsJson } from '~/lib/jsonFormat'
import { CALL_IS_INCOMPLETE } from './AttentionAllow'
import { approvalDuration, permissionOf } from './permissionAnswers'
import { createPromptAnswers } from './promptAnswers'
import * as styles from './PromptReviewDialog.css'
import { requestedFiles } from './requestedFiles'
import { isPending, RequestedFilesView } from './RequestedFilesView'

/** What the user looks at. The entry of the queue changes when the agent asks the next thing, and this one stays. */
export interface PromptReview {
  item: TabAttentionItem
  request: ControlRequest
  /** The same request while it waits for an answer. */
  waiting: () => ControlRequest | undefined
  actions: Pick<AttentionQueueActions, 'answer' | 'permissionPresets'>
  /** Show the chat of the agent, which has everything that the agent did before. */
  openChat: () => void
}

/** One text of a prompt. The label says what it is when there is more than one. */
interface PromptPart {
  label: string
  text: string
}

const OVER = 'This prompt does not wait any more. Somebody answered it, or the agent does not need the answer now.'

/** Why the dialog cannot show the whole change, or `undefined` when it does. */
function missingChange(files: readonly RequestedFile[]): string | undefined {
  if (files.length === 0)
    return 'The agent does not say which files it changes, so LeapMux cannot show the change.'
  const missing = files.filter(({ isKnown }) => !isKnown)
  if (missing.length === 0)
    return undefined
  if (missing.some(({ operation }) => operation === 'unknown'))
    return 'LeapMux does not know what this tool does with the file.'
  return files.length === 1
    ? 'The agent does not send the changed text of the file, so LeapMux cannot show the change.'
    : 'The agent does not send the changed text of some files, so LeapMux cannot show the whole change.'
}

/** The whole text of a permission prompt that the sidebar does not show completely, with the same answers. */
export const PromptReviewDialog: Component<{ review: PromptReview, onClose: () => void }> = (props) => {
  // oxlint-disable-next-line solid/reactivity -- The host shows one dialog for one request.
  const { item, request: asked, waiting, actions, openChat } = props.review
  const request = createMemo<ControlRequest>(last => waiting() ?? last, asked)
  const [busy, setBusy] = createSignal<'deny' | 'allow'>()
  const [answered, setAnswered] = createSignal(false)
  const answers = createPromptAnswers(request, () => actions, (_button, id, action) => {
    if (busy() !== undefined)
      return undefined
    setBusy(id === 'deny' ? 'deny' : 'allow')
    return action().then((result) => {
      setAnswered(result !== 'failed')
      return result
    }).finally(() => setBusy(undefined))
  })
  const send = (...answer: Parameters<typeof answers.send>) => {
    // A failure has its message already, and the dialog stays for another try.
    answers.send(...answer)?.then((result) => {
      if (result === 'failed')
        return
      if (result === 'answered-before')
        showInfoToast('Someone already answered this.')
      props.onClose()
    }, () => {})
  }

  const permission = createMemo(() => {
    const asked = permissionOf(request())
    return asked && wholePermission(asked)
  })
  /** The files that the call changes, or `undefined` for a call that changes none. */
  const files = createMemo(() => {
    const requested = permission()?.fileChanges
    return requested && requestedFiles(requested)
  })
  const parts = createMemo((): PromptPart[] => {
    const shown = permission()
    if (!shown)
      return []
    const { fileChanges, workingDirectory = '' } = shown
    const command = trimBlanks(shown.command ?? '')
    const prose = trimBlanks(shown.text ?? '')
    const stated = fileChanges ? '' : permissionSubject(shown)
    const path = !fileChanges && !command && !subjectIsProse(shown) ? stated : ''
    const values = trimBlanks(prettifyArgsJson(fileChanges ? fileChanges.otherArguments : otherArguments(shown)))
    // The title is the whole prompt when nothing else is there, such as the question about the trust in a folder.
    const extraProse = prose && prose !== command && prose !== path ? prose : ''
    const fallbackTitle = !fileChanges && !command && !path && !extraProse && !values
      ? trimBlanks(shown.title ?? '')
      : ''
    return [
      { label: 'Command', text: showHiddenInCode(command) },
      { label: 'Path', text: showHiddenInCode(path) },
      { label: 'Text', text: showHiddenCharacters(extraProse || fallbackTitle) },
      { label: 'Arguments', text: showHiddenInCode(values) },
      { label: 'Directory', text: showHiddenInCode(workingDirectory) },
    ].filter(({ text }) => text !== '')
  })

  /** What the user must know when the dialog does not show everything. */
  const missing = () => {
    const [changed, shown] = [files(), permission()]
    return (changed && missingChange(changed))
      ?? (shown?.call?.isIncomplete || (!changed && shown && approvedText(shown) === '')
        ? CALL_IS_INCOMPLETE
        : undefined)
  }

  return (
    <ReviewDialog
      title={item.reasonLabel}
      source={(
        <span class={sourcePart}>
          <Show when={asked.agentProvider}>
            {provider => <AgentProviderIcon provider={provider()} size={14} />}
          </Show>
          <Show when={shouldShowWorkerIcon(item.tab.workerId)}>
            <WorkerIcon workerId={item.tab.workerId!} size="xs" />
          </Show>
          {`${item.title}, in ${item.workspaceTitle}`}
        </span>
      )}
      askedAt={item.timestamp}
      reason={permission()?.reason}
      // The Worker can learn more about a call while the dialog is open, and another device can change the mode.
      subject={JSON.stringify([permission(), answers.choices()])}
      isLoading={files()?.some(isPending) ?? false}
      buttons={[
        { id: 'deny', label: answers.denyLabel(), refusal: answers.deny().refusal, hint: answers.denyHint(), look: 'danger', onPress: button => send(button, 'deny') },
        {
          id: 'allow',
          label: 'Allow',
          refusal: answers.allow().refusal,
          hint: answers.allowHint(),
          onPress: button => send(button, 'allow'),
          choices: answers.choices().map(({ preset, label }) => ({ label, onChoose: button => send(button, 'allow', preset) })),
        },
      ]}
      busy={busy()}
      over={busy() === undefined && !answered() && waiting() === undefined ? OVER : undefined}
      onClose={() => props.onClose()}
      testId="prompt-review"
    >
      <Show when={permission() && commandDescription(permission()!)}>
        {description => (
          <NoticeBox data-testid="prompt-review-description">
            <div class={styles.agentText}>
              <strong>The agent says:</strong>
              {' '}
              {showHiddenCharacters(description())}
            </div>
            <div class={styles.agentNote}>Allow approves the command below, and not this sentence.</div>
          </NoticeBox>
        )}
      </Show>
      <Show when={missing()}>
        {sentence => (
          <NoticeBox
            warning
            data-testid="prompt-review-unknown"
            actions={(
              <button
                type="button"
                class="outline"
                onClick={() => {
                  props.onClose()
                  openChat()
                }}
              >
                Open Chat
              </button>
            )}
          >
            {sentence()}
          </NoticeBox>
        )}
      </Show>
      <Show when={approvalDuration(request())}>
        {sentence => <NoticeBox data-testid="prompt-review-duration">{sentence()}</NoticeBox>}
      </Show>
      <Show when={files()}>
        {changed => <RequestedFilesView files={changed()} />}
      </Show>
      <For each={parts()}>
        {(part) => {
          const labelId = createUniqueId()
          return (
            <div>
              <div class={textLabel} id={labelId}>{part.label}</div>
              {/* The keyboard can scroll it. */}
              <div class={styles.approved} role="group" aria-labelledby={labelId} tabIndex={0}>{part.text}</div>
            </div>
          )
        }}
      </For>
    </ReviewDialog>
  )
}
