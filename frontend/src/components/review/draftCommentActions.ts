import type { ReviewDraftAttachment } from '~/generated/proto/leapmux/v1/git_pb'
import type {
  DraftCommentsStore,
  OfflineDraftWorker,
  TargetAgentOption,
  WorkspaceDraftComment,
} from '~/stores/draftComments.store'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { saveBytesFile } from '~/lib/fileDownload'
import { pluralize } from '~/lib/plural'

/** Saves a downloaded draft comment attachment through the platform-aware file download helper. */
export async function downloadDraftAttachment(att: ReviewDraftAttachment): Promise<void> {
  await saveBytesFile(
    att.data,
    att.filename || 'attachment',
    att.mimeType || 'application/octet-stream',
  )
}

/** Fetches and downloads an existing persisted draft comment attachment with user-visible error handling. */
export async function previewDraftAttachment(
  draftComments: Pick<DraftCommentsStore, 'getAttachment'> | undefined,
  workerId: string,
  commentId: string,
  att: ReviewDraftAttachment,
): Promise<void> {
  if (!draftComments)
    return
  try {
    const full = await draftComments.getAttachment(workerId, commentId, att.id)
    if (!full) {
      showWarnToast('Attachment could not be loaded.')
      return
    }
    await downloadDraftAttachment(full)
  }
  catch (err) {
    showWarnToast('Cannot download attachment', err)
  }
}

export interface DraftSendDisabledReasonInput {
  workspaceArchived?: boolean | undefined
  drafts: readonly WorkspaceDraftComment[]
  resolvedTarget?: TargetAgentOption | undefined
  offlineWorkers: readonly OfflineDraftWorker[]
}

/** Returns the single user-facing refusal reason for sending draft comments, or `undefined` when sendable. */
export function getDraftSendDisabledReason(input: DraftSendDisabledReasonInput): string | undefined {
  if (input.workspaceArchived)
    return 'Unarchive this workspace to send comments.'
  if (input.drafts.length === 0)
    return 'No draft comments to send.'
  if (!input.resolvedTarget)
    return 'No writable agent in this workspace.'
  if (input.offlineWorkers.length > 0) {
    const offlineById = new Map(input.offlineWorkers.map(w => [w.workerId, w.workerName || w.workerId]))
    const blockedNames: string[] = []
    const seen = new Set<string>()
    for (const entry of input.drafts) {
      const name = offlineById.get(entry.workerId)
      if (name && !seen.has(entry.workerId)) {
        seen.add(entry.workerId)
        blockedNames.push(name)
      }
    }
    if (blockedNames.length > 0)
      return `${blockedNames.join(', ')} is offline.`
  }
  return undefined
}

/** Sends draft comments to `target` and surfaces confirmation or warning toasts. */
export async function sendDraftsWithToast(
  draftComments: Pick<DraftCommentsStore, 'sendDrafts'>,
  target: Pick<TargetAgentOption, 'agentId' | 'workerId' | 'title'>,
  ids?: readonly string[],
): Promise<number | undefined> {
  try {
    const count = ids !== undefined
      ? await draftComments.sendDrafts(target, ids)
      : await draftComments.sendDrafts(target)
    if (count > 0)
      showInfoToast(`Sent ${pluralize(count, 'draft comment')} to ${target.title}.`)
    return count
  }
  catch (error) {
    showWarnToast('Cannot send draft comments', error)
    return undefined
  }
}
