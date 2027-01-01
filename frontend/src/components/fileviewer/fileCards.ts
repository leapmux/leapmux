import type { ReviewCommentAnchor, ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { AnchorPlacement, ShownFileView } from '~/lib/anchorPlacement'
import { anchorPlacement, writtenView } from '~/lib/anchorPlacement'

/** A card between the lines of a file: a draft comment, an open side chat, or the editor of a new comment. */
export type FileCard = {
  readonly id: string
  readonly anchor: ReviewCommentAnchor | undefined
  /** Where the card stands in the present view. Undefined when the view does not show each version that the anchor needs. */
  readonly placement: AnchorPlacement | undefined
} & ({ readonly kind: 'comment', readonly comment: ReviewDraftComment } | { readonly kind: 'sideChat' | 'newComment' })

/** A card whose version the present view shows. */
export type PlacedCard = FileCard & { readonly placement: AnchorPlacement }

/** An open side chat about lines of a file. */
export interface FileSideChat {
  readonly id: string
  readonly anchor: ReviewCommentAnchor
  /** The base branch of a merge base. */
  readonly baseRef: string
}

/**
 * What a view did with a card.
 *
 * - `placed`: it stands between the lines.
 * - `missing`: this version has no such line.
 * - `past`: the line is outside of the part that the viewer reads.
 */
export type CardPlace = 'placed' | 'missing' | 'past'

/** A draft comment and a side chat can have the same ID. */
export function cardKey({ kind, id }: Pick<FileCard, 'kind' | 'id'>): string {
  return `${kind}:${id}`
}

/**
 * The cards of a file, each with its place in the present view. Cards at the same line keep this order.
 *
 * `newAnchor` is what the user comments on now. It and a draft comment record no base branch, so they match each one.
 * A quote shows in the rendered file, so it gives no card.
 */
export function fileCards(shown: ShownFileView, { comments = [], sideChats = [], newAnchor }: {
  comments?: readonly ReviewDraftComment[] | undefined
  sideChats?: readonly FileSideChat[] | undefined
  newAnchor?: ReviewCommentAnchor | undefined
}): FileCard[] {
  return [
    ...comments.filter(({ anchor }) => writtenView(anchor)).map(comment => ({
      kind: 'comment' as const,
      id: comment.id,
      anchor: comment.anchor,
      comment,
      placement: anchorPlacement(comment.anchor, undefined, shown),
    })),
    ...sideChats.map(({ id, anchor, baseRef }) => ({
      kind: 'sideChat' as const,
      id,
      anchor,
      placement: anchorPlacement(anchor, baseRef, shown),
    })),
    ...(writtenView(newAnchor)
      ? [{ kind: 'newComment' as const, id: 'editor', anchor: newAnchor, placement: anchorPlacement(newAnchor, undefined, shown) }]
      : []),
  ]
}
