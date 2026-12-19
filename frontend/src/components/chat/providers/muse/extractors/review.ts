import type { AutoReviewEntry, AutoReviewOutcome } from '../../../model/notification'
import { MUSE_APPROVAL_DECISION, MUSE_METHOD, MUSE_SUPPLEMENT_FIELD } from '~/generated/contracts/muse-protocol'
import { isObject, pickObject, pickString } from '~/lib/jsonPick'
import { museParams } from '../protocol'

// A map, not an object literal: the decision is a wire word, and a word that spells an
// `Object.prototype` member would read an inherited function from an object. The review
// model refuses an action with abort, the decision of the Reject choice of Muse.
const VERDICT_OUTCOMES: ReadonlyMap<string, AutoReviewOutcome> = new Map([
  [MUSE_APPROVAL_DECISION.Approved, 'approved'],
  [MUSE_APPROVAL_DECISION.ApprovedForSession, 'approved'],
  [MUSE_APPROVAL_DECISION.ApprovedPolicyAmendment, 'approved'],
  [MUSE_APPROVAL_DECISION.Denied, 'denied'],
  [MUSE_APPROVAL_DECISION.DeniedPolicyAmendment, 'denied'],
  [MUSE_APPROVAL_DECISION.Abort, 'denied'],
  [MUSE_APPROVAL_DECISION.TimedOut, 'timed-out'],
])

/**
 * Read a verdict of the review model of the Muse :auto-review profile into the neutral
 * review entry, or null for any other frame.
 *
 * Only a row that the Worker marked with the review holds a verdict. The Worker writes
 * one such row for each verdict:
 *
 * - An approval/resolved frame approves or refuses the action.
 * - An approval/request or approval/requested frame with judgeEscalated asks the reader.
 *
 * Muse writes the same approval/resolved frame for the answer of a person, and the
 * Worker keeps that frame unmarked, so it draws no verdict.
 *
 * The verdict frame of a resolution omits the action. The mark of the Worker carries
 * the subject of the review instead, when the Worker saw the review. Without it, the
 * entry states the outcome alone. Muse reports the reason of the model only for an
 * escalation. No reader can approve a refusal, because Muse offers no such approval.
 */
export function museReviewVerdictEntry(payload: Record<string, unknown>, supplemental: unknown): AutoReviewEntry | null {
  const review = isObject(supplemental)
    ? pickObject(supplemental, MUSE_SUPPLEMENT_FIELD.Review)
    : null
  const params = museParams(payload)
  const reviewId = pickString(params, 'approvalId')
  if (!review || !reviewId.trim())
    return null
  let outcome: AutoReviewOutcome
  let rationale = ''
  switch (payload.method) {
    case MUSE_METHOD.ApprovalResolved:
      outcome = VERDICT_OUTCOMES.get(pickString(params, 'decision')) ?? 'unknown'
      break
    case MUSE_METHOD.ApprovalRequest:
    case MUSE_METHOD.ApprovalRequested:
      if (params?.judgeEscalated !== true)
        return null
      outcome = 'escalated'
      rationale = pickString(params, 'reviewerReason').trim()
      break
    default:
      return null
  }
  return {
    kind: 'auto-review',
    reviewId,
    outcome,
    ...(rationale
      ? { rationale }
      : {}),
    action: museReviewAction(pickObject(params, 'subject') ?? pickObject(review, 'subject')),
    approvable: false,
  }
}

/**
 * A one-line summary of the action that the review model judged: the command of a shell
 * subject, or else the tool and the path, the host, or the process that it asked for.
 */
export function museReviewAction(subject: Record<string, unknown> | null | undefined): string {
  const command = pickString(subject, 'command').trim()
  if (command)
    return command
  const target = [
    pickString(subject, 'path'),
    pickString(subject, 'host'),
    pickString(subject, 'target'),
  ]
    .map(part => part.trim())
    .find(part => part !== '') ?? ''
  return [
    pickString(subject, 'toolName').trim(),
    target,
  ]
    .filter(part => part !== '')
    .join(' ')
}
