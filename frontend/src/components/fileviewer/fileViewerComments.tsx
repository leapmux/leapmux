import type { DiffLineAnnotation, LineAnnotation } from '@pierre/diffs'
import type { Accessor, JSX } from 'solid-js'
import type { CardPlace, FileCard, PlacedCard } from './fileCards'
import type { FileCommentAnchorMeta } from './fileCommentTargets'
import type { FileAttachment } from '~/components/chat/attachments'
import type { SelectionCommentTarget } from '~/components/common/selectionComment'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { AnchorPlacement, ShownFileView } from '~/lib/anchorPlacement'
import type { UnsavedComment } from '~/stores/unsavedComments'
import { getLineAnnotationName } from '@pierre/diffs'
import { createComputed, createEffect, createMemo, createUniqueId, For, onCleanup, Show, useContext } from 'solid-js'
import { FloatingCommentOverlay } from '~/components/review/FloatingCommentOverlay'
import { InlineCommentSlotGroup, InlineNewCommentCard } from '~/components/review/InlineCommentAnnotation'
import { SideChatCard } from '~/components/sidechat/SideChatCard'
import { createStableContext } from '~/lib/createStableContext'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { cardKey, isBetweenLines, NEW_COMMENT_CARD } from './fileCards'

/** Reactive draft-comment state provided once by `FileViewer` and consumed by leaf views. */
export interface FileViewerComments {
  readonly workerId: Accessor<string | undefined>
  readonly draftComments: Accessor<readonly ReviewDraftComment[]>
  /** Every card of this file, also in another version. The order is the one at a shared line. */
  readonly cards?: Accessor<readonly FileCard[]>
  /** A mounted view tells what it did with each card, by `cardKey`. An undefined map withdraws the answer. */
  readonly reportCards?: ((view: string, places: ReadonlyMap<string, CardPlace> | undefined) => void) | undefined
  /** Whether the viewer is on the screen. A hidden one does not read its file again. */
  readonly isShown?: Accessor<boolean>
  /** What the viewer shows now. It decides where each card stands. */
  readonly shownView: Accessor<ShownFileView>
  readonly fileAnchorMeta?: Accessor<FileCommentAnchorMeta>
  /** The comment that the user writes now, on lines or on a quote of the rendered file. */
  readonly newComment?: Accessor<UnsavedComment<SelectionCommentTarget>>
  readonly onSaveNewComment?: ((body: string, attachments: readonly FileAttachment[]) => Promise<boolean>) | undefined
  readonly highlightedCommentId?: Accessor<string | undefined>
  readonly onHighlightedCommentHandled?: (() => void) | undefined
  readonly disabled?: Accessor<boolean | undefined>
}

export const FileViewerCommentsContext = createStableContext<FileViewerComments | undefined>('fileviewer/comments')

/**
 * Puts the cards of the file between the lines of one view.
 *
 * `placeOf` says what the view does with a card whose version it shows. Undefined means that the view cannot tell.
 * `annotationOf` builds the Pierre annotation of a card, and `lineKeyOf` the key of a line that an anchor marks.
 */
export function createCardSlots<Annotation extends LineAnnotation | DiffLineAnnotation, LineKey>(opts: {
  placeOf: (card: PlacedCard) => CardPlace | undefined
  annotationOf: (placement: AnchorPlacement) => Annotation
  lineKeyOf: (side: AnchorPlacement['side'], line: number) => LineKey
}) {
  const comments = useContext(FileViewerCommentsContext)
  const draftCommentsStore = useContext(DraftCommentsContext)
  const view = `file-cards:${createUniqueId()}`
  onCleanup(() => {
    comments?.reportCards?.(view, undefined)
    draftCommentsStore?.clearOverlayAnchors(view)
  })

  const versionCards = createMemo(() =>
    (comments?.cards?.() ?? []).filter((card): card is PlacedCard => card.placement !== undefined))
  const places = createMemo(() => new Map(versionCards().flatMap((card): [string, CardPlace][] => {
    const place = opts.placeOf(card)
    return place ? [[cardKey(card), place]] : []
  })))
  // A computation, because the jump of the viewer reads the places in an effect, and the effects of a parent run first.
  createComputed(() => comments?.reportCards?.(view, places()))
  createEffect(() => {
    const moved = new Map<string, boolean>()
    for (const card of versionCards()) {
      const place = places().get(cardKey(card))
      if (card.kind === 'comment' && (place === 'missing' || isBetweenLines(place)))
        moved.set(card.id, place !== 'placed')
    }
    draftCommentsStore?.reportOverlayAnchors(view, moved, comments?.isShown?.())
  })

  /** The cards that stand between the lines of this view. */
  const placed = createMemo(() => versionCards().filter(card => isBetweenLines(places().get(cardKey(card)))))
  /** Whether the lines of a card hold other text now. */
  const isMoved = (card: Pick<FileCard, 'kind' | 'id'>) => places().get(cardKey(card)) === 'moved'
  const slots = createMemo(() => {
    const cardsBySlot = new Map<string, PlacedCard[]>()
    const annotations: Annotation[] = []
    const markedLines = new Set<LineKey>()
    for (const card of placed()) {
      const annotation = opts.annotationOf(card.placement)
      const slotName = getLineAnnotationName(annotation)
      const slotCards = cardsBySlot.get(slotName)
      if (slotCards) {
        slotCards.push(card)
      }
      else {
        cardsBySlot.set(slotName, [card])
        annotations.push(annotation)
      }
      // The mark of a line says that it has a comment or a side chat.
      if (card.kind === 'newComment')
        continue
      for (const { side, start, end } of card.placement.ranges) {
        for (let line = Math.max(start, 1); line <= end; line++)
          markedLines.add(opts.lineKeyOf(side, line))
      }
    }
    return { cardsBySlot, annotations, markedLines }
  })

  const renderSlot = (slotName: string): JSX.Element => {
    const cards = () => slots().cardsBySlot.get(slotName) ?? []
    return (
      <InlineCommentSlotGroup
        workerId={comments?.workerId() ?? ''}
        comments={cards().flatMap(card => card.kind === 'comment' ? [card.comment] : [])}
        highlightedCommentId={comments?.highlightedCommentId?.()}
        isMoved={id => isMoved({ kind: 'comment', id })}
        disabled={comments?.disabled?.()}
      >
        <For each={cards().flatMap(card => card.kind === 'sideChat' ? [card.id] : [])}>
          {id => <SideChatCard chatId={id} variant="inline" anchorMoved={isMoved({ kind: 'sideChat', id })} />}
        </For>
        <Show when={cards().some(card => card.kind === 'newComment') && comments?.newComment?.()} keyed>
          {comment => (
            <Show when={comment.target()}>
              {target => (
                <InlineNewCommentCard
                  workerId={comments?.workerId()}
                  target={target()}
                  anchorMoved={isMoved(NEW_COMMENT_CARD)}
                  comment={comment}
                  onSave={(body, attachments) => comments?.onSaveNewComment?.(body, attachments) ?? Promise.resolve(false)}
                />
              )}
            </Show>
          )}
        </Show>
      </InlineCommentSlotGroup>
    )
  }

  return {
    placed,
    annotations: () => slots().annotations,
    markedLines: () => slots().markedLines,
    renderAnnotationSlot: () => slots().annotations.length > 0 ? renderSlot : undefined,
  }
}

export interface FileQuoteOverlayProps {
  container: Accessor<HTMLElement | undefined>
  contentVersion: Accessor<number>
  contentReady: Accessor<boolean>
}

/** Shared `FloatingCommentOverlay` wrapper for rendered file surfaces (`HtmlFileView`, `MarkdownFileView`). */
export function FileQuoteOverlay(props: FileQuoteOverlayProps): JSX.Element {
  const comments = useContext(FileViewerCommentsContext)
  const quoteDrafts = createMemo(() =>
    (comments?.draftComments() ?? []).filter(c => c.anchor?.target.case === 'fileQuote'),
  )
  const quoteTarget = createMemo(() => {
    const target = comments?.newComment?.().target()
    return target?.anchor.target.case === 'fileQuote' ? target : undefined
  })

  return (
    <Show when={quoteDrafts().length > 0 || quoteTarget() !== undefined}>
      <FloatingCommentOverlay
        container={props.container}
        workerId={() => comments?.workerId() ?? ''}
        comments={quoteDrafts}
        contentVersion={props.contentVersion}
        contentReady={props.contentReady}
        isShown={comments?.isShown}
        pendingTarget={quoteTarget}
        onSavePending={comments?.onSaveNewComment}
        pendingDraft={comments?.newComment?.()}
        focusedCommentId={() => comments?.highlightedCommentId?.()}
        onFocusedCommentHandled={comments?.onHighlightedCommentHandled}
        disabled={comments?.disabled?.()}
      />
    </Show>
  )
}
