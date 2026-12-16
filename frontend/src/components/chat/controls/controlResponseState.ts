import type { ControlPayloadFault } from '~/components/chat/model/controlPrompt'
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
      text: 'Submitting response...',
      testId: 'control-submitting-notice',
    }
  }
  switch (state) {
    case ControlResponseState.DELIVERED:
      return { text: 'The response action is complete. Save its transcript entry without repeating the action.' }
    case ControlResponseState.UNCERTAIN:
      return { text: 'LeapMux cannot confirm response delivery. It will not send another response.' }
    case ControlResponseState.PENDING:
      if (options.originClientId && options.originClientId !== options.ownClientId) {
        return {
          text: 'Another client is answering this request...',
          testId: 'control-peer-answering-notice',
        }
      }
      return { text: 'LeapMux has a saved response but no delivery receipt yet.' }
    case ControlResponseState.UNSPECIFIED:
      return { text: 'Check the response state before sending an answer.' }
    case ControlResponseState.COMPLETED:
      return { text: 'The response is complete.' }
    case ControlResponseState.CANCELED:
      return { text: 'This request is no longer pending.' }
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
