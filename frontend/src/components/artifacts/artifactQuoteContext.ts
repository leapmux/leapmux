import type {
  ResolvedArtifactQuoteContext,
  SelectionCommentInput,
  SelectionCommentTargetOf,
} from '~/components/common/selectionComment'
import { create } from '@bufbuild/protobuf'
import { ReviewCommentAnchorSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { extractQuoteContextFromRanges, isArtifactOriginKind } from '~/lib/quoteUtils'
import { isShadowRoot } from '~/lib/shadowDomSelection'

function nearestContext(node: Node, attr: 'data-artifact-revision' | 'data-artifact-element'): Element | undefined {
  for (let current: Node | null = node; current !== null;) {
    if (current instanceof Element && current.hasAttribute(attr))
      return current
    if (attr === 'data-artifact-element' && current instanceof HTMLTableRowElement)
      return current
    current = isShadowRoot(current)
      ? current.host
      : current.parentNode
  }
  return undefined
}

function elementLabel(element: Element | undefined): string | undefined {
  const label = element?.getAttribute('data-artifact-element')
  if (label)
    return label
  if (element instanceof HTMLTableRowElement) {
    if (element.parentElement?.tagName === 'THEAD')
      return 'header'
    if (element.sectionRowIndex >= 0)
      return `row ${element.sectionRowIndex + 1}`
  }
  return undefined
}

export function resolveArtifactQuoteContext(ranges: readonly AbstractRange[]): ResolvedArtifactQuoteContext | undefined {
  const first = ranges[0]
  if (first === undefined)
    return undefined
  const scope = nearestContext(first.startContainer, 'data-artifact-revision')
  const identity = scope?.getAttribute('data-artifact-revision')
  const title = scope?.getAttribute('data-artifact-title')
  const revision = scope?.getAttribute('data-artifact-ordinal')
  if (!scope || !identity || !title || revision === undefined || revision === null || !/^[1-9]\d*$/u.test(revision))
    return undefined

  const element = nearestContext(first.startContainer, 'data-artifact-element')
  const sourceNodes = new Set<Node>()
  let exactElement = element
  for (const range of ranges) {
    for (const endpoint of [range.startContainer, range.endContainer]) {
      if (nearestContext(endpoint, 'data-artifact-revision') !== scope)
        return undefined
      sourceNodes.add(endpoint)
      if (nearestContext(endpoint, 'data-artifact-element') !== element)
        exactElement = undefined
    }
  }
  const label = elementLabel(exactElement)
  const elementId = exactElement?.getAttribute('data-artifact-element-id') ?? undefined
  const artifactId = scope.getAttribute('data-artifact-id') ?? undefined
  const rawOriginKind = scope.getAttribute('data-artifact-origin-kind')
  const rawOriginUrl = scope.getAttribute('data-artifact-origin-url')
  const originKind = isArtifactOriginKind(rawOriginKind)
    ? rawOriginKind
    : undefined
  const originUrl = originKind === 'browser' && rawOriginUrl
    ? rawOriginUrl
    : undefined
  return {
    title,
    revision,
    ...(artifactId ? { artifactId } : {}),
    revisionId: identity,
    element: label,
    ...(elementId ? { elementId } : {}),
    ...(originKind
      ? { originKind }
      : {}),
    ...(originUrl
      ? { originUrl }
      : {}),
    scope,
    isCurrent: () => scope.isConnected
      && scope.getAttribute('data-artifact-revision') === identity
      && scope.getAttribute('data-artifact-ordinal') === revision
      && scope.getAttribute('data-artifact-origin-kind') === rawOriginKind
      && scope.getAttribute('data-artifact-origin-url') === rawOriginUrl
      && [...sourceNodes].every(node => node.isConnected && nearestContext(node, 'data-artifact-revision') === scope)
      && (exactElement === undefined || (exactElement.isConnected
        && nearestContext(exactElement, 'data-artifact-revision') === scope
        && (exactElement.getAttribute('data-artifact-element-id') ?? undefined) === elementId
        && elementLabel(exactElement) === label)),
  }
}

/** Surface-owned comment target resolver for artifact preview tabs and inline artifact cards. */
export function resolveArtifactCommentTarget(
  input: SelectionCommentInput,
): SelectionCommentTargetOf<'artifact'> | undefined {
  if (input.kind === 'lines')
    return undefined
  const quoteContext = input.quoteContext
  if (!quoteContext?.artifactId || !quoteContext?.revisionId)
    return undefined
  const artifactOrdinal = BigInt(Number.parseInt(quoteContext.revision, 10) || 1)
  if (input.kind === 'element') {
    const anchor = create(ReviewCommentAnchorSchema, {
      target: {
        case: 'artifact',
        value: {
          artifactId: quoteContext.artifactId,
          artifactRevisionId: quoteContext.revisionId,
          artifactOrdinal,
          artifactTitle: quoteContext.title,
          elementId: quoteContext.elementId ?? '',
          elementLabel: quoteContext.element ?? '',
          quoteExact: input.excerpt,
          quotePrefix: '',
          quoteSuffix: '',
        },
      },
    })
    return {
      anchor: anchor as SelectionCommentTargetOf<'artifact'>['anchor'],
      quotedHunk: input.excerpt,
    }
  }
  // Use the ShadowRoot-traversed `scope` element directly so inline HTML artifacts inside
  // ChatView never fall back to the enclosing chat transcript.
  const artifactContainer = quoteContext.scope ?? input.container
  const snippet = extractQuoteContextFromRanges(input.ranges, artifactContainer)
  const quotedHunk = snippet.exact || input.excerpt.map(p => p.markdown).join('\n\n')
  const anchor = create(ReviewCommentAnchorSchema, {
    target: {
      case: 'artifact',
      value: {
        artifactId: quoteContext.artifactId,
        artifactRevisionId: quoteContext.revisionId,
        artifactOrdinal,
        artifactTitle: quoteContext.title,
        elementId: quoteContext.elementId ?? '',
        elementLabel: quoteContext.element ?? '',
        quoteExact: snippet.exact || quotedHunk,
        quotePrefix: snippet.prefix,
        quoteSuffix: snippet.suffix,
      },
    },
  })
  return {
    anchor: anchor as SelectionCommentTargetOf<'artifact'>['anchor'],
    quotedHunk,
  }
}
