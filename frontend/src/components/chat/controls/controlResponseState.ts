import type { ControlPayloadFault, ControlPrompt } from '~/components/chat/model/controlPrompt'
import type { ControlRequest } from '~/stores/control.store'
import { ControlResponseState } from '~/generated/proto/leapmux/v1/agent_pb'

export function canAnswerControlRequest(request: ControlRequest | null | undefined): boolean {
  return request?.responseState === undefined || request.responseState === ControlResponseState.READY
}

/**
 * Whether LeapMux may send an answer for this request at all.
 *
 * The delivery state is one half. The other half is the payload: a request whose
 * bytes LeapMux could not read carries no option list and no decision
 * vocabulary, so nothing can compose an answer for it. Three presentation
 * surfaces already refuse to OFFER a decision for such a request -- the banner's
 * content, the banner's actions and the composer's editor purpose -- but the one
 * place that sends checked the delivery state alone, so a faulted request in the
 * READY state passed it.
 *
 * Presentation asks the two questions separately, because each draws a different
 * notice. The send asks this one.
 */
export function canSendControlResponse(request: ControlRequest | null | undefined): boolean {
  return canAnswerControlRequest(request) && !request?.payloadFault
}

/**
 * Resolve the effective prompt surface for the shown control request or grouped
 * non-blocking questions.
 */
export function controlPromptSurface(
  request: ControlRequest | null,
  questionGroup: readonly ControlRequest[] = [],
): ControlPrompt | undefined {
  if (questionGroup.length > 1) {
    return {
      kind: 'question',
      questions: questionGroup.flatMap(entry => entry.prompt.kind === 'question'
        ? entry.prompt.questions
        : []),
    }
  }
  return request?.prompt
}

/**
 * Derive the composer's editor purpose for the shown control request (or
 * grouped non-blocking questions).
 *
 * When `currentPage` is supplied (mounted composer), a choices-only page hides
 * the editor (`'none'`). When `currentPage` is omitted (destination routing for
 * a potentially unmounted tab), a multi-page question returns `'none'` only if
 * every page forbids custom text.
 */
export function controlEditorPurpose(
  request: ControlRequest | null,
  questionGroup: readonly ControlRequest[] = [],
  currentPage?: number,
): ControlRequest['editorRole'] | undefined {
  if (!request)
    return undefined
  if (!canSendControlResponse(request))
    return 'none'
  if (request.editorRole === 'none')
    return 'none'
  const surface = controlPromptSurface(request, questionGroup)
  if (surface?.kind === 'question') {
    if (currentPage !== undefined) {
      if (surface.questions[currentPage]?.allowCustomText === false)
        return 'none'
    }
    else if (surface.questions.length > 0 && surface.questions.every(question => question.allowCustomText === false)) {
      return 'none'
    }
  }
  return request.editorRole
}

/**
 * Whether the composer can accept text for the active control request (or
 * grouped non-blocking questions). Returns true when no request is shown,
 * because the ordinary chat composer is active.
 *
 * A multi-page question returns true when at least one page allows custom text;
 * `AgentEditorPanel` decides per page once it restores the saved page.
 */
export function controlAcceptsComposerText(
  request: ControlRequest | null,
  questionGroup: readonly ControlRequest[] = [],
): boolean {
  return controlEditorPurpose(request, questionGroup) !== 'none'
}

/**
 * What the banner says about a request whose bytes LeapMux could not read as a request
 * of its provider.
 *
 * The Worker reads no prompt from such bytes (`agent.UnreadableControlPrompt` and
 * `agent.UnrecognizedControlPrompt` in Go), so nobody knows what the agent asked for. The
 * banner states the fault instead, and offers no decision, because the Worker refuses
 * every answer to the request. See RL-002.
 */
export function controlPayloadFaultNotice(fault: ControlPayloadFault | undefined): string {
  switch (fault) {
    case 'malformed':
      return 'LeapMux cannot read this request. The agent sent bytes that are not JSON.'
    case 'not-an-object':
      return 'LeapMux cannot read this request. The agent sent JSON that is not an object.'
    case 'unrecognized':
      return 'LeapMux cannot read this request. The agent sent a kind of request that LeapMux does not recognize.'
    default:
      return ''
  }
}

export interface ControlResponseNoticeOptions {
  originClientId?: string | undefined
  ownClientId?: string | undefined
  submitting?: boolean | undefined
}

export interface ControlResponseNotice {
  text: string
  testId?: 'control-submitting-notice' | 'control-peer-answering-notice'
}

/**
 * Whether another connected client (including CLI) currently holds the in-flight
 * `PENDING` delivery for this request while this client is not submitting locally.
 */
export function isPeerAnsweringControlRequest(
  request: Pick<ControlRequest, 'responseState' | 'originClientId'> | null | undefined,
  ownClientId?: string,
  submitting = false,
): boolean {
  if (submitting || request?.responseState !== ControlResponseState.PENDING)
    return false
  const origin = request.originClientId
  return Boolean(origin) && origin !== ownClientId
}

export function controlResponseNotice(
  state: ControlResponseState | undefined,
  options: ControlResponseNoticeOptions = {},
): ControlResponseNotice | null {
  if (options.submitting) {
    return {
      text: 'Sending your answer…',
      testId: 'control-submitting-notice',
    }
  }
  switch (state) {
    case ControlResponseState.DELIVERED:
      return { text: 'The agent has your answer, but this chat does not show it yet. Click Save Answer to add it to the chat. LeapMux does not send the answer again.' }
    case ControlResponseState.UNCERTAIN:
      return { text: 'LeapMux cannot confirm that the agent got your answer. It will not send another answer.' }
    case ControlResponseState.PENDING:
      if (options.originClientId && options.originClientId !== options.ownClientId) {
        return {
          text: 'Another window or device is answering this request…',
          testId: 'control-peer-answering-notice',
        }
      }
      return { text: 'LeapMux saved your answer, but the agent has not confirmed it yet.' }
    case ControlResponseState.UNSPECIFIED:
      return { text: 'Check the status before you send an answer.' }
    case ControlResponseState.COMPLETED:
      return { text: 'The agent has your answer.' }
    case ControlResponseState.CANCELED:
      return { text: 'The agent no longer waits for this answer.' }
    default:
      return null
  }
}

export function controlResponseStateNotice(
  state: ControlResponseState | undefined,
  options?: ControlResponseNoticeOptions,
): string {
  return controlResponseNotice(state, options)?.text ?? ''
}
