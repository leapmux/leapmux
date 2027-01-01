import type { Accessor } from 'solid-js'
import type { DraftCommentSubmitPayload } from './DraftCommentEditor'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import { createEffect, useContext } from 'solid-js'
import { toReviewDraftAttachments } from '~/components/chat/attachments'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { useUnsavedComment } from '~/stores/unsavedComments'

/**
 * The edit of a saved comment.
 *
 * Each view of the comment shows the same edit: the card in the plain lines, the card in the highlighted lines, and
 * the card in the drawer. Only the view where the user started the edit gives the focus to its editor.
 */
export function useCommentEdit(workerId: Accessor<string>, comment: Accessor<ReviewDraftComment>) {
  const draftComments = useContext(DraftCommentsContext)
  const form = useUnsavedComment<true>(draftComments?.unsavedComments, () => ({ kind: 'edit', workerId: workerId(), commentId: comment().id }))
  const editing = () => form().target() !== undefined
  let startedHere = false
  createEffect(() => {
    if (!editing())
      startedHere = false
  })
  return {
    /** The text and the running request, which can also be a delete. */
    form,
    editing,
    start: () => {
      startedHere = true
      form().open(true, { body: comment().body, keptAttachmentIds: comment().attachments.map(({ id }) => id) })
    },
    takesFocus: () => startedHere,
    save: (payload: DraftCommentSubmitPayload) => draftComments
      ? draftComments.editComment(workerId(), comment(), {
          body: payload.body,
          attachments: toReviewDraftAttachments(payload.newAttachments),
          keepAttachmentIds: payload.keepAttachmentIds,
        })
      : Promise.resolve(false),
    remove: () => form().run(
      () => draftComments ? draftComments.deleteComment(workerId(), comment().id) : Promise.resolve(false),
      'Failed to delete comment.',
    ),
  }
}
