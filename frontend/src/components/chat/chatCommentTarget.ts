import type { SelectionCommentInput, SelectionCommentTargetOf } from '~/components/common/selectionComment'
import { create } from '@bufbuild/protobuf'
import { resolveArtifactCommentTarget } from '~/components/artifacts/artifactQuoteContext'
import { showWarnToast } from '~/components/common/Toast'
import { ReviewCommentAnchorSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { extractQuoteContextFromRanges } from '~/lib/quoteUtils'

function elementOf(node: Node): Element | null {
  return node instanceof Element
    ? node
    : node.parentElement
}

function findChatRowContext(
  ranges: readonly Range[],
  boundary: Element,
): { messageSeq: number, messageId: string, rowEl: Element } | { pending: true } | undefined {
  const first = ranges[0]
  if (!first)
    return undefined
  let current: Element | null = elementOf(first.startContainer)
  while (current && current !== boundary) {
    if (current.hasAttribute('data-seq')) {
      const seq = Number.parseInt(current.getAttribute('data-seq') ?? '', 10)
      if (Number.isSafeInteger(seq) && seq >= 1) {
        return {
          messageSeq: seq,
          messageId: current.getAttribute('data-message-id') ?? '',
          rowEl: current,
        }
      }
      if (current.hasAttribute('data-chat-row-id'))
        return { pending: true }
    }
    else if (current.hasAttribute('data-chat-row-id')) {
      return { pending: true }
    }
    if (current.parentElement) {
      current = current.parentElement
    }
    else {
      const root = current.getRootNode()
      current = root instanceof ShadowRoot ? root.host : null
    }
  }
  return undefined
}

/**
 * Surface-owned comment target resolver for `ChatView`: prefers inline artifact selections
 * (including ShadowRoot HTML previews) and otherwise anchors to the enclosing committed chat row.
 */
export function createChatCommentTargetResolver(opts: {
  agentId: () => string
  agentTitle: () => string
}) {
  return (
    input: SelectionCommentInput,
  ): SelectionCommentTargetOf<'artifact'> | SelectionCommentTargetOf<'chatMessage'> | undefined => {
    const artifactTarget = resolveArtifactCommentTarget(input)
    if (artifactTarget)
      return artifactTarget
    if (input.kind !== 'text')
      return undefined
    const chatCtx = findChatRowContext(input.ranges, input.container)
    if (!chatCtx)
      return undefined
    if (!('messageSeq' in chatCtx)) {
      showWarnToast('Wait for this message to finish before commenting on it.')
      return undefined
    }
    const snippet = extractQuoteContextFromRanges(input.ranges, chatCtx.rowEl)
    const quotedHunk = snippet.exact || input.excerpt.map(p => p.markdown).join('\n\n')
    const anchor = create(ReviewCommentAnchorSchema, {
      target: {
        case: 'chatMessage',
        value: {
          agentId: opts.agentId(),
          agentTitle: opts.agentTitle(),
          messageSeq: BigInt(chatCtx.messageSeq),
          messageId: chatCtx.messageId,
          quoteExact: snippet.exact || quotedHunk,
          quotePrefix: snippet.prefix,
          quoteSuffix: snippet.suffix,
        },
      },
    })
    return {
      anchor: anchor as SelectionCommentTargetOf<'chatMessage'>['anchor'],
      quotedHunk,
    }
  }
}
