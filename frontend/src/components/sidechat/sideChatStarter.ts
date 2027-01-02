import type { SelectionSource } from '~/components/common/selectionDestination'
import type { SelectionSideChat, SideChatSelection } from '~/components/common/selectionSideChat'
import type { SideChatSource } from '~/generated/proto/leapmux/v1/agent_pb'
import type { ReviewCommentAnchor } from '~/generated/proto/leapmux/v1/git_pb'
import type { SideChatAnchor } from '~/stores/sideChats.store'
import { clone, create } from '@bufbuild/protobuf'
import { createMemo, useContext } from 'solid-js'
import { NO_SIDE_CHAT_AGENT } from '~/components/shell/sideChatTarget'
import { SIDE_CHAT_EXCERPT_MAX_BYTES } from '~/generated/contracts/side-chat'
import { SideChatSourceKind, SideChatSourceSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { ReviewCommentAnchorSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { writtenView } from '~/lib/anchorPlacement'
import { cutToUtf8Bytes } from '~/lib/quoteUtils'
import { SideChatsContext } from '~/stores/sideChats.store'

/** A surface that the user can ask about. */
export interface SideChatSurface {
  /** The Worker of the surface. Without one, nobody can ask. */
  workerId: () => string | undefined
  /** The title of the surface, such as a file path. It describes a selection without an anchor. */
  label: () => string
  /** What a source without an anchor is. The default is a selection. */
  kind?: SideChatSourceKind | undefined
  origin?: (() => SelectionSource) | undefined
  /** The base branch of a file viewer that compares with a merge base. */
  baseRef?: (() => string) | undefined
  /** What a card must leave visible around a selection: the whole quoted content, and the end of the surface. */
  surroundings?: ((anchor: ReviewCommentAnchor | undefined) => Pick<SideChatAnchor, 'content' | 'bottomLimit'>) | undefined
}

/** The Worker refuses a quote that is longer than the excerpt can be. */
function cutQuote(anchor: ReviewCommentAnchor): ReviewCommentAnchor {
  const copy = clone(ReviewCommentAnchorSchema, anchor)
  const { target } = copy
  if (target.case === 'fileQuote' || target.case === 'artifact' || target.case === 'chatMessage')
    target.value.quoteExact = cutToUtf8Bytes(target.value.quoteExact, SIDE_CHAT_EXCERPT_MAX_BYTES).text
  return copy
}

/** Builds the source that the Worker stores. */
export function sideChatSourceOf(surface: SideChatSurface, selection: Pick<SideChatSelection, 'anchor' | 'excerpt'>): SideChatSource {
  const excerpt = cutToUtf8Bytes(selection.excerpt, SIDE_CHAT_EXCERPT_MAX_BYTES)
  return create(SideChatSourceSchema, {
    subject: selection.anchor
      ? { case: 'anchor', value: cutQuote(selection.anchor) }
      : { case: 'unanchored', value: { kind: surface.kind ?? SideChatSourceKind.SELECTION, label: surface.label() } },
    workerId: surface.workerId() ?? '',
    excerpt: excerpt.text,
    excerptTruncated: excerpt.cut,
    baseRef: surface.baseRef?.() ?? '',
  })
}

/** What one surface needs to start side chats. Undefined where the app has no side chats, and without a Worker. */
export function useSideChatStarter(surface: SideChatSurface): () => SelectionSideChat | undefined {
  const store = useContext(SideChatsContext)
  const origin = (): SelectionSource => ({ workerId: surface.workerId(), ...surface.origin?.() })
  // Each resolution gives a new object, and every message row reads this, so the memo holds only the title.
  const agentTitle = createMemo(() => store?.resolveAgent({ source: origin() })?.title)
  const disabledReason = () => store?.workspaceRefusal() ?? (agentTitle() === undefined ? NO_SIDE_CHAT_AGENT : undefined)
  return () => {
    if (!store || !surface.workerId())
      return undefined
    return {
      agentTitle,
      disabledReason,
      start: (selection) => {
        if (disabledReason() !== undefined)
          return false
        const id = store.open({
          source: sideChatSourceOf(surface, selection),
          origin: origin(),
          // Only a file viewer gives an anchor with lines, and it shows the card between them.
          placement: writtenView(selection.anchor)
            ? { kind: 'code' }
            : {
                kind: 'floating',
                anchor: selection.rect && { selection: selection.rect, ...surface.surroundings?.(selection.anchor) },
                dialog: selection.element.closest<HTMLDialogElement>('dialog[open]') ?? undefined,
              },
        })
        if (selection.question)
          store.setQuestion(id, selection.question)
        return true
      },
    }
  }
}
