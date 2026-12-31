import type { Nodes, PhrasingContent, RootContent } from 'mdast'
import { createMarkdownParser } from './markdownParse'
import { scanBareMentionUris } from './mentions/mentionUri'

export type InlinePreviewNode
  = | { kind: 'text', value: string }
    | { kind: 'strong', children: readonly InlinePreviewNode[] }
    | { kind: 'em', children: readonly InlinePreviewNode[] }
    | { kind: 'del', children: readonly InlinePreviewNode[] }
    | { kind: 'code', value: string }

export interface InlineMarkdownFirstLine {
  nodes: readonly InlinePreviewNode[]
  /** True when the source holds content beyond the extracted first line. */
  hasMore: boolean
}

const inlinePreviewParser = createMarkdownParser()
const DETAILS_OPEN_PREFIX_RE = /^<details(?:\s[^>]*)?>[ \t\r\n]*<summary(?:\s[^>]*)?>/i
const SUMMARY_CLOSE_RE = /<\/summary[ \t]*>/i
const DETAILS_CLOSE_RE = /<\/details[ \t]*>/i

function stripBareMentionUrisForPreview(text: string): string {
  const matches = scanBareMentionUris(text)
  if (matches.length === 0)
    return text
  let out = ''
  let cursor = 0
  for (const match of matches) {
    out += text.slice(cursor, match.start)
    out += match.parsed.id
    cursor = match.end
  }
  out += text.slice(cursor)
  return out
}

function splitFirstLine(value: string): { line: string, hasTrailingContent: boolean } {
  const idx = value.search(/\r?\n/)
  if (idx === -1)
    return { line: value, hasTrailingContent: false }
  const line = value.slice(0, idx)
  const rest = value.slice(idx).replace(/^\r?\n/, '')
  return {
    line,
    hasTrailingContent: rest.trim().length > 0,
  }
}

function hasAnyVisiblePhrasing(nodes: readonly PhrasingContent[], fromIndex: number): boolean {
  for (let i = fromIndex; i < nodes.length; i++) {
    const node = nodes[i]!
    if (node.type === 'text' || node.type === 'inlineCode' || node.type === 'html') {
      if (node.value.trim() !== '')
        return true
    }
    else if (node.type === 'image' || node.type === 'imageReference') {
      if ((node.alt ?? '').trim() !== '')
        return true
    }
    else if (node.type === 'footnoteReference') {
      return true
    }
    else if ('children' in node && hasAnyVisiblePhrasing(node.children as PhrasingContent[], 0)) {
      return true
    }
  }
  return false
}

interface CollectState {
  stopped: boolean
  hasMore: boolean
}

function collectPhrasingFirstLine(
  nodes: readonly PhrasingContent[],
  state: CollectState,
): InlinePreviewNode[] {
  const out: InlinePreviewNode[] = []
  for (let i = 0; i < nodes.length; i++) {
    if (state.stopped) {
      if (hasAnyVisiblePhrasing(nodes, i))
        state.hasMore = true
      break
    }
    const node = nodes[i]!
    switch (node.type) {
      case 'text':
      case 'html': {
        const { line, hasTrailingContent } = splitFirstLine(node.value)
        const displayLine = node.type === 'text'
          ? stripBareMentionUrisForPreview(line)
          : line
        if (displayLine.length > 0)
          out.push({ kind: 'text', value: displayLine })
        if (line.length < node.value.length) {
          state.stopped = true
          if (hasTrailingContent || hasAnyVisiblePhrasing(nodes, i + 1))
            state.hasMore = true
        }
        break
      }
      case 'break': {
        state.stopped = true
        if (hasAnyVisiblePhrasing(nodes, i + 1))
          state.hasMore = true
        break
      }
      case 'inlineCode': {
        const collapsed = node.value.replace(/\r?\n/g, ' ')
        if (collapsed.length > 0)
          out.push({ kind: 'code', value: collapsed })
        break
      }
      case 'strong': {
        const children = collectPhrasingFirstLine(node.children, state)
        if (children.length > 0)
          out.push({ kind: 'strong', children })
        break
      }
      case 'emphasis': {
        const children = collectPhrasingFirstLine(node.children, state)
        if (children.length > 0)
          out.push({ kind: 'em', children })
        break
      }
      case 'delete': {
        const children = collectPhrasingFirstLine(node.children, state)
        if (children.length > 0)
          out.push({ kind: 'del', children })
        break
      }
      case 'link':
      case 'linkReference': {
        // Keep formatted link text without emitting `<a>` inside a button or draggable row.
        out.push(...collectPhrasingFirstLine(node.children, state))
        break
      }
      case 'image':
      case 'imageReference': {
        const alt = (node.alt ?? '').replace(/\r?\n/g, ' ').trim()
        if (alt.length > 0)
          out.push({ kind: 'text', value: alt })
        break
      }
      case 'footnoteReference': {
        out.push({ kind: 'text', value: `[^${node.identifier}]` })
        break
      }
      default:
        break
    }
  }
  return out
}

function hasVisibleBlock(nodes: readonly RootContent[], fromIndex: number): boolean {
  for (let i = fromIndex; i < nodes.length; i++) {
    const node = nodes[i]!
    if (node.type === 'thematicBreak' || node.type === 'definition' || node.type === 'footnoteDefinition')
      continue
    if (node.type === 'code' || node.type === 'html') {
      if (node.value.trim() !== '')
        return true
      continue
    }
    return true
  }
  return false
}

function trimEdgeWhitespace(nodes: InlinePreviewNode[], side: 'start' | 'end'): InlinePreviewNode[] {
  const result = [...nodes]
  while (result.length > 0) {
    const idx = side === 'start'
      ? 0
      : result.length - 1
    const edge = result[idx]!
    if (edge.kind === 'text') {
      const trimmed = side === 'start'
        ? edge.value.trimStart()
        : edge.value.trimEnd()
      if (trimmed.length === 0) {
        result.splice(idx, 1)
        continue
      }
      result[idx] = { kind: 'text', value: trimmed }
      break
    }
    if (edge.kind === 'code')
      break
    const trimmedChildren = trimEdgeWhitespace([...edge.children], side)
    if (trimmedChildren.length === 0) {
      result.splice(idx, 1)
      continue
    }
    result[idx] = { ...edge, children: trimmedChildren }
    break
  }
  return result
}

function trimInlineNodes(nodes: InlinePreviewNode[]): InlinePreviewNode[] {
  return trimEdgeWhitespace(trimEdgeWhitespace(nodes, 'start'), 'end')
}

function extractFromBlocks(blocks: readonly RootContent[], depth: number): InlineMarkdownFirstLine | null {
  for (let i = 0; i < blocks.length; i++) {
    const node = blocks[i]!
    const hasTrailingBlocks = hasVisibleBlock(blocks, i + 1)

    if (node.type === 'thematicBreak' || node.type === 'definition' || node.type === 'footnoteDefinition')
      continue

    if (node.type === 'paragraph' || node.type === 'heading') {
      const state: CollectState = { stopped: false, hasMore: false }
      const nodes = trimInlineNodes(collectPhrasingFirstLine(node.children, state))
      if (nodes.length > 0)
        return { nodes, hasMore: state.hasMore || hasTrailingBlocks }
      continue
    }

    if (node.type === 'blockquote') {
      const inner = extractFromBlocks(node.children, depth)
      if (inner)
        return { nodes: inner.nodes, hasMore: inner.hasMore || hasTrailingBlocks }
      continue
    }

    if (node.type === 'list') {
      for (let itemIdx = 0; itemIdx < node.children.length; itemIdx++) {
        const item = node.children[itemIdx]!
        const inner = extractFromBlocks(item.children, depth)
        if (inner) {
          const hasMoreItems = itemIdx + 1 < node.children.length
          return {
            nodes: inner.nodes,
            hasMore: inner.hasMore || hasMoreItems || hasTrailingBlocks,
          }
        }
      }
      continue
    }

    if (node.type === 'code') {
      const lines = node.value.split(/\r?\n/)
      let firstNonEmpty = -1
      for (let l = 0; l < lines.length; l++) {
        if (lines[l]!.trim() !== '') {
          firstNonEmpty = l
          break
        }
      }
      if (firstNonEmpty !== -1) {
        const hasMoreCodeLines = lines.slice(firstNonEmpty + 1).some(line => line.trim() !== '')
        return {
          nodes: [
            {
              kind: 'code',
              value: lines[firstNonEmpty]!.trim(),
            },
          ],
          hasMore: hasMoreCodeLines || hasTrailingBlocks,
        }
      }
      continue
    }

    if (node.type === 'table') {
      const firstRow = node.children[0]
      if (firstRow) {
        const nodes: InlinePreviewNode[] = []
        let rowHasMore = false
        for (const cell of firstRow.children) {
          const state: CollectState = { stopped: false, hasMore: false }
          const cellNodes = trimInlineNodes(collectPhrasingFirstLine(cell.children, state))
          if (state.hasMore)
            rowHasMore = true
          if (cellNodes.length > 0) {
            if (nodes.length > 0)
              nodes.push({ kind: 'text', value: ' · ' })
            nodes.push(...cellNodes)
          }
        }
        if (nodes.length > 0) {
          return {
            nodes,
            hasMore: rowHasMore || node.children.length > 1 || hasTrailingBlocks,
          }
        }
      }
      continue
    }

    if (node.type === 'html') {
      // If a matched `<details>` starts with `<summary>...</summary>`, preview
      // the summary's inline Markdown rather than raw HTML wrapper tags.
      const hasDetailsClose = DETAILS_CLOSE_RE.test(node.value)
        || blocks.slice(i + 1).some(sibling => sibling.type === 'html' && DETAILS_CLOSE_RE.test(sibling.value))
      if (hasDetailsClose && depth < 2) {
        const trimmedStart = node.value.trimStart()
        const openMatch = DETAILS_OPEN_PREFIX_RE.exec(trimmedStart)
        if (openMatch) {
          const afterOpen = trimmedStart.slice(openMatch[0].length)
          const closeMatch = SUMMARY_CLOSE_RE.exec(afterOpen)
          if (closeMatch) {
            const summaryText = afterOpen.slice(0, closeMatch.index).trim()
            if (summaryText !== '') {
              const parsedSummary = extractFirstLineInlineMarkdownInternal(summaryText, depth + 1)
              if (parsedSummary)
                return { nodes: parsedSummary.nodes, hasMore: true }
            }
          }
        }
      }
      const lines = node.value.split(/\r?\n/)
      let firstNonEmpty = -1
      for (let l = 0; l < lines.length; l++) {
        if (lines[l]!.trim() !== '') {
          firstNonEmpty = l
          break
        }
      }
      if (firstNonEmpty !== -1) {
        const hasMoreHtmlLines = lines.slice(firstNonEmpty + 1).some(line => line.trim() !== '')
        return {
          nodes: [
            {
              kind: 'text',
              value: lines[firstNonEmpty]!.trim(),
            },
          ],
          hasMore: hasMoreHtmlLines || hasTrailingBlocks,
        }
      }
    }
  }
  return null
}

function extractFirstLineInlineMarkdownInternal(markdown: string | undefined, depth: number): InlineMarkdownFirstLine | null {
  if (!markdown || markdown.trim() === '')
    return null
  try {
    const root = inlinePreviewParser.parse(markdown) as Nodes
    if (root.type !== 'root')
      return null
    return extractFromBlocks(root.children, depth)
  }
  catch {
    const lines = markdown.split(/\r?\n/)
    let firstNonEmpty = -1
    for (let i = 0; i < lines.length; i++) {
      if (lines[i]!.trim() !== '') {
        firstNonEmpty = i
        break
      }
    }
    if (firstNonEmpty === -1)
      return null
    return {
      nodes: [
        {
          kind: 'text',
          value: lines[firstNonEmpty]!.trim(),
        },
      ],
      hasMore: lines.slice(firstNonEmpty + 1).some(line => line.trim() !== ''),
    }
  }
}

/**
 * Parse the first non-empty line of a Markdown snippet into safe inline-only
 * phrasing nodes (`strong`, `em`, `del`, `code`, and plain text), suitable for
 * rendering inside a single-line `<button>` or clipped row without block tags,
 * interactive links, images, or async worker latency.
 */
export function extractFirstLineInlineMarkdown(markdown: string | undefined): InlineMarkdownFirstLine | null {
  return extractFirstLineInlineMarkdownInternal(markdown, 0)
}
