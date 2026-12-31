import type { Theme } from '@pierre/highlights/core'
import type { Element, ElementContent, Root, RootContent } from 'hast'
import type { Code, Definition, FootnoteDefinition, Root as MdastRoot, RootContent as MdastRootContent, Table } from 'mdast'
import type { Processor } from 'unified'
import type { VFile } from 'vfile'
import type {
  MarkdownArtifactCandidate,
  MarkdownCarouselSlide,
  MarkdownMermaidSegment,
  MarkdownRichSlot,
  MarkdownSegment,
  MarkdownSlideSegment,
  RenderedMarkdown,
} from './markdownSegments'
import rehypeStringify from 'rehype-stringify'
import remarkGfm from 'remark-gfm'
import remarkRehype from 'remark-rehype'
import remarkStringify from 'remark-stringify'
import { unified } from 'unified'
import { SKIP, visit } from 'unist-util-visit'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import { MENTION_SCHEME } from '~/generated/contracts/mentions'
import { resolveHighlightsLang, tokenizeLines } from './highlightsCore'
import {
  createHeadingSlugger,
  FRAGMENT_LINK_ATTRIBUTE,
  isFragmentOnlyHref,
  MARKDOWN_ANCHOR_ATTRIBUTE,
  MARKDOWN_LINE_END_ATTRIBUTE,
  MARKDOWN_LINE_START_ATTRIBUTE,
} from './linkFragments'
import { isLocalLinkHref, LOCAL_IMAGE_ATTRIBUTE, LOCAL_LINK_ATTRIBUTE } from './localLinks'
import { createMarkdownParser } from './markdownParse'
import {
  CAROUSEL_MAX_DEPTH,
  MARKDOWN_DETAILS_ATTRIBUTE,
  plainRenderedMarkdown,
  RICH_SLOT_ATTRIBUTE,
} from './markdownSegments'
import { markdownSourceFallbackHtml } from './markdownSourceFallback'
import {
  formatLeapMuxMentionHref,
  MENTION_CHIP_ATTRIBUTE,
  MENTION_CHIP_CLASS,
  MENTION_HREF_ATTRIBUTE,
  MENTION_UNAVAILABLE_ATTRIBUTE,
  parseLeapMuxMentionHref,
  scanBareMentionUris,
} from './mentions/mentionUri'
import { BLOCKED_IMAGE_LABEL_CLASS, rehypeBlockRemoteImages } from './rehypeBlockRemoteImages'
import { isCodeFenceClosed, splitCarouselSlides } from './remarkCarousel'
import { remarkCjkFormats } from './remarkCjkFormats'
import { remarkDetails } from './remarkDetails'
import { remarkSafeHtml } from './remarkSafeHtml'
import { mergeLineTokens, toCachedTokens } from './tokenLines'
import { UNTRUSTED_LINK_ATTRIBUTE } from './untrustedLinkAttribute'

/**
 * The remark+rehype+`@pierre/highlights` markdown pipeline configuration of
 * the off-thread worker (`markdownWorker.ts`). It emits the themed
 * `pre.highlights` structure that the CSS targets (`markdownContent.css.ts`),
 * with shared `hl-*` classes defining `--hls-light` / `--hls-dark` dual-theme
 * variables. The main thread never parses Markdown (see `requestMarkdownDocument`
 * in `renderMarkdown.ts`).
 */

// Case-sensitive on purpose: only a lowercase `http(s)://` scheme is treated as
// an external link (given target=_blank + a safe rel below). Anything else --
// including a mixed-case scheme like `HttPs://`, which IS a valid http URL under
// RFC 3986 -- falls through to the unwrap branch and becomes plain text. That is
// the conservative outcome for a largely agent-written (and thus
// prompt-injectable) document: a scheme we did not recognize as external is not
// turned INTO an external link. The paired image blocker
// (rehypeBlockRemoteImages) uses a case-insensitive scheme test, so the two end
// up handling mixed-case schemes the same conservative way via different routes.
const HTTP_URL_RE = /^https?:\/\//

/** Internal HAST property verifying a slot element was created by this render pass. */
const RICH_SLOT_TOKEN_PROP = 'dataMdRichSlotToken'
/** Internal HAST property verifying a mention chip span was created by this render pass. */
const MENTION_CHIP_TOKEN_PROP = 'dataMdMentionChipToken'
const BARE_MENTION_SKIP_TAGS = new Set(['code', 'pre', 'a', 'kbd', 'samp', 'var'])

const HEADING_TAGS = new Set(['h1', 'h2', 'h3', 'h4', 'h5', 'h6'])
const SOURCE_LINE_BLOCK_TAGS = new Set([
  'h1',
  'h2',
  'h3',
  'h4',
  'h5',
  'h6',
  'p',
  'li',
  'blockquote',
  'details',
  'dl',
  'figure',
  'pre',
  'table',
  'tr',
  'hr',
])
const SOURCE_LINE_LEAF_BLOCK_TAGS = new Set([
  'h1',
  'h2',
  'h3',
  'h4',
  'h5',
  'h6',
  'p',
  'pre',
  'hr',
])

function isBlockedRemoteImageLabel(node: Element): boolean {
  const className: unknown = node.properties?.className
  if (Array.isArray(className))
    return className.includes(BLOCKED_IMAGE_LABEL_CLASS)
  return typeof className === 'string' && className.split(/\s+/).includes(BLOCKED_IMAGE_LABEL_CLASS)
}

type RichSlotRecord
  = | { kind: 'mermaid', source: string, open: boolean, artifact?: MarkdownArtifactCandidate, lineStart?: number, lineEnd?: number }
    | { kind: 'carousel', slides: MarkdownCarouselSlide[], open: boolean, artifact?: MarkdownArtifactCandidate, lineStart?: number, lineEnd?: number }
    | { kind: 'table', artifact: MarkdownArtifactCandidate, lineStart?: number, lineEnd?: number }

interface RichFileData {
  carouselDepth?: number
  artifactBlocks?: boolean
  sourceLines?: boolean
  anchors?: Record<string, number>
  richSlotToken?: string
  mentionChipToken?: string
  richSlotMeta?: Map<string, RichSlotRecord>
  richSegments?: MarkdownSegment[]
}

/** Singleton HAST fragment stringifier reused across rich-segment extraction. */
const hastFragmentStringifier = unified().use(rehypeStringify)

const artifactMarkdownStringifier = unified()
  .use(remarkGfm, { tableCellPadding: false, tablePipeAlign: false })
  .use(remarkCjkFormats)
  .use(remarkStringify, { fences: true })

function stringifyHastNodes(nodes: readonly RootContent[]): string {
  if (nodes.length === 0)
    return ''
  return hastFragmentStringifier.stringify({
    type: 'root',
    children: nodes as RootContent[],
  })
}

let nextSlotTokenId = 0

/**
 * Extract a `RenderedMarkdown` document from a completed unified `VFile` (or
 * plain string returned by a mock processor in unit tests).
 */
function documentFromFile(file: unknown): RenderedMarkdown {
  if (file !== null && typeof file === 'object' && 'data' in file) {
    const data = (file as VFile).data as RichFileData | undefined
    const anchors = data?.anchors !== undefined && Object.keys(data.anchors).length > 0
      ? data.anchors
      : undefined
    if (Array.isArray(data?.richSegments)) {
      return {
        kind: 'rich',
        segments: data.richSegments,
        ...(anchors === undefined
          ? {}
          : { anchors }),
      }
    }
    if (anchors !== undefined) {
      return {
        kind: 'html',
        html: (file as VFile).toString(),
        anchors,
      }
    }
  }
  return plainRenderedMarkdown(String(file))
}

function toSlideSegments(doc: RenderedMarkdown): readonly MarkdownSlideSegment[] {
  if (doc.kind === 'html') {
    return [
      { kind: 'html', html: doc.html },
    ]
  }
  const out: MarkdownSlideSegment[] = []
  for (const segment of doc.segments) {
    if (segment.kind === 'mermaid') {
      out.push(segment)
    }
    else if (segment.kind === 'html') {
      if (!segment.nestedSlots) {
        out.push({ kind: 'html', html: segment.html })
      }
      else {
        const mermaidSlots: Record<string, MarkdownMermaidSegment> = {}
        let hasSlot = false
        for (const [slotId, nested] of Object.entries(segment.nestedSlots)) {
          if (nested.kind === 'mermaid') {
            mermaidSlots[slotId] = nested
            hasSlot = true
          }
        }
        out.push(hasSlot
          ? { kind: 'html', html: segment.html, nestedSlots: mermaidSlots }
          : { kind: 'html', html: segment.html })
      }
    }
  }
  return out
}

function createRichSlotWrapper(slotId: string, token: string, children: MdastRootContent[]): MdastRootContent {
  return {
    type: 'richBlockSlot',
    data: {
      hName: 'div',
      hProperties: {
        [RICH_SLOT_ATTRIBUTE]: slotId,
        [RICH_SLOT_TOKEN_PROP]: token,
      },
    },
    children,
  } as unknown as MdastRootContent
}

/**
 * Remark plugin: lower-case fenced-code languages (so mixed-case fences such as
 * `JSON`, `Py`, `MERMAID`, `CAROUSEL` emit lowercase `language-*` classes) and
 * wrap `mermaid` and top-depth `carousel` fences in uniquely tagged slot
 * placeholders in a single `code` traversal. `@pierre/highlights` still
 * highlights Mermaid source in the same pass while each carousel slide renders
 * recursively in its own isolated reference/footnote scope.
 */
function remarkRichBlocks(options: { getProcessor: () => { processSync: (input: { value: string, data: Record<string, unknown> }) => VFile } }) {
  return (tree: MdastRoot, file: VFile) => {
    const data = file.data as RichFileData
    const depth = data.carouselDepth ?? 0
    const source = String(file.value ?? '')
    let meta: Map<string, RichSlotRecord> | undefined
    let token: string | undefined
    const encoder = new TextEncoder()
    let lastOffset = 0
    let lastByte = 0
    let definitions: Map<string, Definition | FootnoteDefinition> | undefined

    const definitionsForTable = (table: Table) => {
      const used = new Map<string, Definition | FootnoteDefinition>()
      const collect = (container: Table | FootnoteDefinition) => {
        visit(container, (reference) => {
          if (reference.type !== 'linkReference' && reference.type !== 'imageReference' && reference.type !== 'footnoteReference')
            return
          if (definitions === undefined) {
            const found = new Map<string, Definition | FootnoteDefinition>()
            visit(tree, (definition) => {
              if (definition.type !== 'definition' && definition.type !== 'footnoteDefinition')
                return
              const key = `${definition.type}:${definition.identifier}`
              if (!found.has(key))
                found.set(key, definition)
            })
            definitions = found
          }
          const type = reference.type === 'footnoteReference'
            ? 'footnoteDefinition'
            : 'definition'
          const key = `${type}:${reference.identifier}`
          const definition = definitions.get(key)
          if (definition !== undefined && !used.has(key))
            used.set(key, definition)
        })
      }
      collect(table)
      // Footnotes can refer to definitions themselves. Each definition is visited once.
      for (const definition of used.values()) {
        if (definition.type === 'footnoteDefinition')
          collect(definition)
      }
      return [
        ...used.values(),
      ]
    }

    const candidateFor = (node: Code | Table, kind: MarkdownArtifactCandidate['kind'], delimitedSource?: string) => {
      const start = node.position?.start.offset
      const end = node.position?.end.offset
      if (!data.artifactBlocks || depth > 0
        || start === undefined || end === undefined || start >= end) {
        return undefined
      }
      const body = delimitedSource ?? source.slice(start, end)
      if (body === '' || body.length > MAX_ARTIFACT_MARKUP_BYTES || encoder.encode(body).length > MAX_ARTIFACT_MARKUP_BYTES)
        return undefined
      // The exact slice starts at the block token. Container markers and indentation
      // remain on its later lines, so the preview serializes the already parsed block.
      const usedDefinitions = node.type === 'table'
        ? definitionsForTable(node)
        : []
      const markdownPreview = delimitedSource === undefined && (node.position?.start.column !== 1 || usedDefinitions.length > 0)
        ? artifactMarkdownStringifier.stringify({
            type: 'root',
            children: [node, ...usedDefinitions],
          })
        : undefined
      if (markdownPreview !== undefined && encoder.encode(markdownPreview).length > MAX_ARTIFACT_MARKUP_BYTES)
        return undefined
      // The traversal visits blocks in source order. Reuse the previous byte
      // offset to avoid encoding the entire prefix for every block.
      const startByte = start >= lastOffset
        ? lastByte + encoder.encode(source.slice(lastOffset, start)).length
        : encoder.encode(source.slice(0, start)).length
      const endByte = startByte + encoder.encode(source.slice(start, end)).length
      lastOffset = end
      lastByte = endByte
      return {
        kind,
        startByte,
        endByte,
        source: body,
        ...(markdownPreview === undefined
          ? {}
          : { markdownPreview }),
      }
    }

    const ensureMeta = (): { meta: Map<string, RichSlotRecord>, token: string } => {
      if (!meta || !token) {
        meta = new Map<string, RichSlotRecord>()
        token = `s${++nextSlotTokenId}`
        data.richSlotMeta = meta
        data.richSlotToken = token
      }
      return { meta, token }
    }

    const lineRangeFor = (node: Code | Table): { lineStart?: number, lineEnd?: number } => {
      if (data.sourceLines !== true || depth !== 0)
        return {}
      const startLine = node.position?.start.line
      const endLine = node.position?.end.line
      if (startLine === undefined || endLine === undefined || startLine < 1 || endLine < startLine)
        return {}
      return { lineStart: startLine, lineEnd: endLine }
    }

    visit(tree, (node, index, parent) => {
      if ((node.type !== 'code' && node.type !== 'table') || !parent || index === undefined)
        return undefined

      if (node.type === 'table') {
        const artifact = candidateFor(node, 'table')
        if (artifact === undefined)
          return undefined
        const state = ensureMeta()
        const slotId = String(state.meta.size)
        state.meta.set(slotId, {
          kind: 'table',
          artifact,
          ...lineRangeFor(node),
        })
        parent.children[index] = createRichSlotWrapper(slotId, state.token, [node])
        return [SKIP, index + 1]
      }

      if (node.lang)
        node.lang = node.lang.toLowerCase()

      if (node.lang === 'mermaid') {
        const state = ensureMeta()
        const slotId = String(state.meta.size)
        const open = !isCodeFenceClosed(source, node)
        const artifact = open
          ? undefined
          : candidateFor(node, 'mermaid')
        state.meta.set(slotId, {
          kind: 'mermaid',
          source: node.value,
          open,
          ...(artifact === undefined
            ? {}
            : { artifact }),
          ...lineRangeFor(node),
        })
        parent.children[index] = createRichSlotWrapper(slotId, state.token, [node])
        return [SKIP, index + 1]
      }

      if (node.lang === 'carousel' && depth < CAROUSEL_MAX_DEPTH) {
        const state = ensureMeta()
        const slotId = String(state.meta.size)
        const open = !isCodeFenceClosed(source, node)
        const artifact = open
          ? undefined
          : candidateFor(node, 'carousel')
        const rawSlides = splitCarouselSlides(node.value)
        const processor = options.getProcessor()
        const slides: MarkdownCarouselSlide[] = rawSlides.map((slideText) => {
          const slideFile = processor.processSync({
            value: slideText,
            data: { carouselDepth: depth + 1 },
          })
          return {
            segments: toSlideSegments(documentFromFile(slideFile)),
          }
        })
        state.meta.set(slotId, {
          kind: 'carousel',
          slides,
          open,
          ...(artifact === undefined
            ? {}
            : { artifact }),
          ...(!open && slides.length === 0
            ? {}
            : lineRangeFor(node)),
        })
        parent.children[index] = createRichSlotWrapper(slotId, state.token, [])
        return [SKIP, index + 1]
      }

      if (data.artifactBlocks && (node.lang === 'csv' || node.lang === 'tsv') && isCodeFenceClosed(source, node, true)) {
        const diagnostic = node.value === ''
          ? 'The table requires a header.'
          : encoder.encode(node.value).length > MAX_ARTIFACT_MARKUP_BYTES
            ? `The table exceeds the ${MAX_ARTIFACT_MARKUP_BYTES}-byte limit.`
            : undefined
        if (diagnostic !== undefined) {
          parent.children.splice(index + 1, 0, {
            type: 'paragraph',
            data: {
              hProperties: { role: 'status' },
            },
            children: [
              { type: 'text', value: diagnostic },
            ],
          })
          return [SKIP, index + 2]
        }
        const artifact = candidateFor(node, node.lang, node.value)
        if (artifact === undefined)
          return undefined
        const state = ensureMeta()
        const slotId = String(state.meta.size)
        state.meta.set(slotId, {
          kind: 'table',
          artifact,
          ...lineRangeFor(node),
        })
        parent.children[index] = createRichSlotWrapper(slotId, state.token, [node])
        return [SKIP, index + 1]
      }

      return undefined
    })
  }
}

/**
 * Remark plugin: show a raw-HTML run as the literal text the writer wrote.
 *
 * `remarkRehype` runs without `allowDangerousHtml`, which DROPS every `html`
 * node. That is correct for safety and wrong for the reader: a goal, a message
 * or a tool result that says `Replace <old-token> with the new one` renders as
 * `Replace  with the new one`, and `Support a<b and c>d` loses the words
 * between the angle brackets too. CommonMark reads `<old-token>` as inline
 * HTML, so the text disappears with no sign that anything was there.
 *
 * Retyping the node to `text` BEFORE remark-rehype keeps the security property
 * exactly as it was -- rehype-stringify escapes the value, so `<` becomes
 * `&#x3C;` and no element is ever created -- while the reader gets the
 * characters back. The alternative, `allowDangerousHtml`, would build real
 * elements and reopen the exfiltration vector that `rehypeBlockRemoteImages`
 * closes for `<img>` alone; see the invariant test in
 * `./markdownProcessor.test.ts`.
 */
function remarkHtmlAsText() {
  return (tree: MdastRoot) => {
    visit(tree, 'html', (node) => {
      // `html` and `text` are both literal nodes, so the value carries over and
      // only the type changes.
      ;(node as unknown as { type: string }).type = 'text'
    })
  }
}

function extractCodeLanguage(className: unknown): string | undefined {
  const classes = Array.isArray(className)
    ? className
    : typeof className === 'string'
      ? className.split(/\s+/)
      : []
  for (const item of classes) {
    if (typeof item === 'string' && item.startsWith('language-'))
      return item.slice('language-'.length)
  }
  return undefined
}

function extractElementText(node: Element): string {
  let text = ''
  for (const child of node.children) {
    if (child.type === 'text')
      text += child.value
    else if (child.type === 'element')
      text += extractElementText(child)
  }
  return text
}

/**
 * Stateless rehype plugin that highlights `<pre><code>` blocks with
 * `@pierre/highlights` using the provided light and dark Zed themes.
 *
 * Preserves `language-*` on `<code>` (required by `quoteUtils.ts`
 * `nodeToMarkdown`) and records shared `hl-*` style classes via
 * `recordSyntaxStyle`. When `tokenizeLines` returns `null` or throws on one
 * block, leaves that block unhighlighted without aborting the document.
 */
function rehypeHighlights(themes: { light: Theme, dark: Theme }) {
  return (tree: Root) => {
    visit(tree, 'element', (node) => {
      if (node.tagName !== 'pre')
        return
      const codeNode = node.children.find(
        (child): child is Element => child.type === 'element' && child.tagName === 'code',
      )
      if (!codeNode)
        return
      const rawLang = extractCodeLanguage(codeNode.properties?.className)
      if (rawLang === undefined)
        return

      const rawText = extractElementText(codeNode)
      // `mdast-util-to-hast` appends a single trailing newline to non-empty
      // fenced blocks; strip it before tokenization to avoid a blank last line.
      const code = rawText.endsWith('\n')
        ? rawText.slice(0, -1)
        : rawText
      const lang = resolveHighlightsLang(rawLang)

      try {
        const rawLines = tokenizeLines(code, lang, themes)
        if (!rawLines)
          return
        const cachedLines = toCachedTokens(mergeLineTokens(rawLines))
        const children: ElementContent[] = []
        for (let i = 0; i < cachedLines.length; i++) {
          if (i > 0)
            children.push({ type: 'text', value: '\n' })
          const line = cachedLines[i]!
          for (const token of line) {
            if (token.className === undefined) {
              children.push({ type: 'text', value: token.content })
            }
            else {
              children.push({
                type: 'element',
                tagName: 'span',
                properties: {
                  className: [token.className],
                },
                children: [
                  { type: 'text', value: token.content },
                ],
              })
            }
          }
        }
        node.properties = {
          ...node.properties,
          className: ['highlights'],
        }
        codeNode.children = children
      }
      catch (error) {
        if (import.meta.env.DEV)
          console.warn('[markdownProcessor] failed to highlight a code block:', error)
      }
    })
  }
}

/**
 * Rehype plugin that assigns document-scoped `data-md-anchor` attributes to
 * headings (`h1`–`h6`) and GFM footnote targets/references, strips raw global
 * `id` attributes (including `footnote-label` and dangling `aria-describedby`),
 * and records an opt-in `anchors` line map when `sourceLines === true`.
 *
 * Must run BEFORE `rehypeMarkdownLinks` so footnote reference `<a>` elements
 * already carry `data-md-anchor` before being converted to fragment `<span>`s.
 */
function rehypeHeadingAnchors() {
  return (tree: Root, file: VFile) => {
    const slugger = createHeadingSlugger()
    const data = file.data as RichFileData
    const recordAnchors = data.sourceLines === true && (data.carouselDepth ?? 0) === 0

    const recordAnchor = (key: string, node: Element) => {
      if (!recordAnchors || key === '__proto__')
        return
      const line = node.position?.start.line
      if (line === undefined || line < 1)
        return
      data.anchors ??= Object.create(null) as Record<string, number>
      if (!Object.hasOwn(data.anchors, key))
        data.anchors[key] = line
    }

    visit(tree, 'element', (node, _index, parent) => {
      if (isHighlightedPre(node))
        return SKIP
      const describedBy = node.properties?.ariaDescribedBy
      if (Array.isArray(describedBy)) {
        const filtered = describedBy.filter(item => item !== 'footnote-label')
        if (filtered.length === 0)
          delete node.properties.ariaDescribedBy
        else if (filtered.length !== describedBy.length)
          node.properties.ariaDescribedBy = filtered
      }
      else if (describedBy === 'footnote-label') {
        delete node.properties.ariaDescribedBy
      }

      if (
        node.tagName === 'h2'
        && node.properties?.id === 'footnote-label'
        && parent?.type === 'element'
        && parent.tagName === 'section'
        && parent.properties?.dataFootnotes !== undefined
      ) {
        delete node.properties.id
        return undefined
      }

      if (HEADING_TAGS.has(node.tagName)) {
        if (node.properties && 'id' in node.properties)
          delete node.properties.id
        const slug = slugger.slug(extractElementText(node))
        if (slug !== '') {
          node.properties ??= {}
          node.properties[MARKDOWN_ANCHOR_ATTRIBUTE] = slug
          recordAnchor(slug, node)
        }
        return undefined
      }

      const id = node.properties?.id
      if (typeof id === 'string' && id.startsWith('user-content-fn')) {
        node.properties[MARKDOWN_ANCHOR_ATTRIBUTE] = id
        delete node.properties.id
        recordAnchor(id, node)
      }
      return undefined
    })
  }
}

/**
 * Rehype plugin that stamps opt-in `data-md-line-start` / `data-md-line-end`
 * source-line bounds on rendered top-level document block elements when
 * `sourceLines === true` (never inside recursive carousel slides).
 */
function rehypeSourceLines() {
  return (tree: Root, file: VFile) => {
    const data = file.data as RichFileData
    if (data.sourceLines !== true || (data.carouselDepth ?? 0) !== 0)
      return
    visit(tree, 'element', (node) => {
      if (!SOURCE_LINE_BLOCK_TAGS.has(node.tagName))
        return undefined
      const startLine = node.position?.start.line
      const endLine = node.position?.end.line
      if (startLine !== undefined && endLine !== undefined && startLine >= 1 && endLine >= startLine) {
        node.properties ??= {}
        node.properties[MARKDOWN_LINE_START_ATTRIBUTE] = String(startLine)
        node.properties[MARKDOWN_LINE_END_ATTRIBUTE] = String(endLine)
      }
      return SOURCE_LINE_LEAF_BLOCK_TAGS.has(node.tagName)
        ? SKIP
        : undefined
    })
  }
}

/**
 * Rehype plugin that handles Markdown links:
 * 1. Lowercase `http(s)://` links are hardened with `target="_blank"`, safe `rel`, and `data-untrusted-link`.
 * 2. Safe local file/directory links (`isLocalLinkHref`) become context-independent `<span data-local-link="...">` markers.
 * 3. Safe fragment-only links (`isFragmentOnlyHref`) become `<span data-fragment-link="...">` markers while preserving footnote anchors/backref markers.
 * 4. Every other link is unwrapped to its children.
 *
 * Also the single source of the link-hardening rule for the placeholder anchors
 * rehypeBlockRemoteImages emits, which is why it runs AFTER that plugin.
 */
function rehypeMarkdownLinks() {
  return (tree: Root, file: VFile) => {
    const data = file.data as RichFileData
    const ensureMentionToken = (): string => {
      if (!data.mentionChipToken)
        data.mentionChipToken = `m${++nextSlotTokenId}`
      return data.mentionChipToken
    }

    const createMentionSpan = (kind: string, canonical: string, label: string): Element => ({
      type: 'element',
      tagName: 'span',
      properties: {
        className: [MENTION_CHIP_CLASS],
        [MENTION_CHIP_ATTRIBUTE]: kind,
        [MENTION_HREF_ATTRIBUTE]: canonical,
        [MENTION_CHIP_TOKEN_PROP]: ensureMentionToken(),
      },
      children: [{ type: 'text', value: label }],
    })

    visit(tree, 'element', (node, index, parent) => {
      if (isHighlightedPre(node))
        return SKIP
      if (node.tagName !== 'a')
        return undefined
      const href = node.properties?.href
      if (typeof href === 'string' && href.startsWith(MENTION_SCHEME)
        && !node.children.some(child => child.type === 'element' && (child.tagName === 'img' || child.properties[LOCAL_IMAGE_ATTRIBUTE] !== undefined))) {
        const parsed = parseLeapMuxMentionHref(href)
        let canonical: string | null = null
        if (parsed) {
          try {
            canonical = formatLeapMuxMentionHref(parsed.kind, parsed.id, parsed.params)
          }
          catch {
            canonical = null
          }
        }
        if (parsed && canonical) {
          const label = extractElementText(node) || parsed.id
          node.tagName = 'span'
          node.properties = {
            className: [MENTION_CHIP_CLASS],
            [MENTION_CHIP_ATTRIBUTE]: parsed.kind,
            [MENTION_HREF_ATTRIBUTE]: canonical,
            [MENTION_CHIP_TOKEN_PROP]: ensureMentionToken(),
          }
          node.children = [{ type: 'text', value: label }]
          return SKIP
        }
      }
      if (typeof href === 'string' && HTTP_URL_RE.test(href)) {
        // No `properties ??= {}` guard: reaching here means `properties.href`
        // already yielded a string, so `properties` is necessarily present.
        node.properties.target = '_blank'
        // `rel` is a space-separated token list, which hast models as an array;
        // hast-util-to-html joins it back into `rel="noopener noreferrer nofollow"`.
        node.properties.rel = ['noopener', 'noreferrer', 'nofollow']
        // An agent wrote both the text and the address, so the two may
        // disagree on purpose. The mark is what routes the click through the
        // same prompt a terminal hyperlink takes. Set HERE, on the one pass
        // every markdown render path already ends with, so a future path
        // cannot forget it -- the same argument `withHardeningTail` makes.
        node.properties[UNTRUSTED_LINK_ATTRIBUTE] = ''
        return undefined
      }
      if (typeof href === 'string' && isLocalLinkHref(href)) {
        node.tagName = 'span'
        node.properties = {
          [LOCAL_LINK_ATTRIBUTE]: href,
        }
        return undefined
      }
      if (typeof href === 'string' && !isBlockedRemoteImageLabel(node) && isFragmentOnlyHref(href)) {
        const existingAnchor = node.properties?.[MARKDOWN_ANCHOR_ATTRIBUTE]
        const hasFootnoteBackref = node.properties?.dataFootnoteBackref !== undefined
        node.tagName = 'span'
        node.properties = {
          [FRAGMENT_LINK_ATTRIBUTE]: href.trim(),
          ...(typeof existingAnchor === 'string' && existingAnchor.length > 0
            ? { [MARKDOWN_ANCHOR_ATTRIBUTE]: existingAnchor }
            : {}),
          ...(hasFootnoteBackref
            ? { dataFootnoteBackref: '' }
            : {}),
        }
        return undefined
      }
      if (parent && typeof index === 'number') {
        // Non-http(s), non-local, non-fragment link — unwrap: replace <a> with its children
        parent.children.splice(index, 1, ...node.children)
        return index
      }
      return undefined
    })

    // Convert bare `leapmux:` URIs in plain text nodes outside code/link/chip contexts.
    const replaceBareMentions = (children: RootContent[]): void => {
      for (let i = 0; i < children.length; i++) {
        const child = children[i]!
        if (child.type === 'element') {
          if (
            isHighlightedPre(child)
            || BARE_MENTION_SKIP_TAGS.has(child.tagName)
            || child.properties[LOCAL_LINK_ATTRIBUTE] !== undefined
            || child.properties[FRAGMENT_LINK_ATTRIBUTE] !== undefined
            || child.properties?.[MENTION_CHIP_ATTRIBUTE] !== undefined
          ) {
            continue
          }
          replaceBareMentions(child.children)
          continue
        }
        if (child.type !== 'text' || !child.value.includes(MENTION_SCHEME))
          continue
        const matches = scanBareMentionUris(child.value)
        if (matches.length === 0)
          continue
        const replacement: ElementContent[] = []
        let cursor = 0
        for (const match of matches) {
          if (match.start > cursor)
            replacement.push({ type: 'text', value: child.value.slice(cursor, match.start) })
          replacement.push(createMentionSpan(match.parsed.kind, match.canonical, match.parsed.id))
          cursor = match.end
        }
        if (cursor < child.value.length)
          replacement.push({ type: 'text', value: child.value.slice(cursor) })
        children.splice(i, 1, ...replacement)
        i += replacement.length - 1
      }
    }
    replaceBareMentions(tree.children)
  }
}

function isHighlightedPre(node: Element): boolean {
  if (node.tagName !== 'pre')
    return false
  const className: unknown = node.properties?.className
  if (Array.isArray(className))
    return className.includes('highlights')
  return typeof className === 'string' && className.split(/\s+/).includes('highlights')
}

function asOwnedRichSlot(node: RootContent, token: string): Element | undefined {
  if (
    node.type === 'element'
    && node.properties?.[RICH_SLOT_TOKEN_PROP] === token
    && typeof node.properties?.[RICH_SLOT_ATTRIBUTE] === 'string'
  ) {
    return node
  }
  return undefined
}

function stripForgedSlotAttrs(el: Element): void {
  if (!el.properties)
    return
  if (RICH_SLOT_ATTRIBUTE in el.properties)
    delete el.properties[RICH_SLOT_ATTRIBUTE]
  if ('dataMdRichSlot' in el.properties)
    delete el.properties.dataMdRichSlot
  if (RICH_SLOT_TOKEN_PROP in el.properties)
    delete el.properties[RICH_SLOT_TOKEN_PROP]
}

function stripForgedMentionAttrs(el: Element): void {
  if (!el.properties)
    return
  for (const key of Object.keys(el.properties)) {
    if (
      key === MENTION_CHIP_ATTRIBUTE
      || key === 'dataLeapmuxMention'
      || key === MENTION_HREF_ATTRIBUTE
      || key === 'dataMentionHref'
      || key === MENTION_UNAVAILABLE_ATTRIBUTE
      || key === 'dataMentionUnavailable'
      || key === MENTION_CHIP_TOKEN_PROP
      || key.startsWith('data-mention-')
      || key.startsWith('dataMention')
    ) {
      delete el.properties[key]
    }
  }
  const className: unknown = el.properties.className
  if (Array.isArray(className)) {
    const filtered = className.filter(c => c !== MENTION_CHIP_CLASS)
    if (filtered.length === 0)
      delete el.properties.className
    else if (filtered.length !== className.length)
      el.properties.className = filtered
  }
  else if (typeof className === 'string' && className.includes(MENTION_CHIP_CLASS)) {
    const filtered = className.split(/\s+/).filter((c: string) => c && c !== MENTION_CHIP_CLASS)
    if (filtered.length === 0)
      delete el.properties.className
    else
      el.properties.className = filtered
  }
}

/**
 * Strip native `title` attributes from every surviving element in rendered
 * Markdown so browser-native tooltips never collide with custom tooltips or
 * let untrusted Markdown spoof hover labels (including on inline `data:`/`blob:`
 * images inside links), and strip any forged rich-slot or mention-chip attributes
 * that were not emitted by the current render pass. Skips descending into
 * `<pre class="highlights">` subtrees because `rehypeHighlights` builds every
 * child token span from scratch.
 */
function rehypeStripNativeTitles() {
  return (tree: Root, file: VFile) => {
    const data = file.data as RichFileData
    const token = data.richSlotToken
    const mentionToken = data.mentionChipToken
    visit(tree, 'element', (node) => {
      if (node.properties) {
        if ('title' in node.properties)
          delete node.properties.title
        if (!token || node.properties[RICH_SLOT_TOKEN_PROP] !== token)
          stripForgedSlotAttrs(node)
        if (mentionToken && node.properties[MENTION_CHIP_TOKEN_PROP] === mentionToken)
          delete node.properties[MENTION_CHIP_TOKEN_PROP]
        else
          stripForgedMentionAttrs(node)
      }
      if (isHighlightedPre(node))
        return SKIP
      return undefined
    })
  }
}

/**
 * Rehype plugin attached right before `rehypeStringify`.
 *
 * No-op for plain Markdown (preserving the single-string fast path; forged slot
 * attributes were already stripped in `rehypeStripNativeTitles`). When
 * `remarkRichBlocks` recorded rich blocks on `file.data`, splits top-level
 * slots into `MarkdownSegment[]`, extracts nested slots inside `<li>` /
 * `<blockquote>` into `MarkdownHtmlSegment.nestedSlots` with empty slot
 * element children, stores the result on `file.data.richSegments`, and clears
 * `tree.children` so `rehypeStringify` does not double-serialize the document.
 */
function rehypeCollectRichSegments() {
  return (tree: Root, file: VFile) => {
    const data = file.data as RichFileData
    const meta = data.richSlotMeta
    const token = data.richSlotToken

    if (!meta || meta.size === 0 || !token)
      return

    const buildSegment = (slotEl: Element): MarkdownRichSlot => {
      const slotId = String(slotEl.properties![RICH_SLOT_ATTRIBUTE])
      const record = meta.get(slotId)!
      const lineProps = record.lineStart !== undefined && record.lineEnd !== undefined
        ? { lineStart: record.lineStart, lineEnd: record.lineEnd }
        : {}
      if (record.kind === 'table') {
        return {
          kind: 'table',
          artifact: record.artifact,
          sourceHtml: stringifyHastNodes(slotEl.children),
          ...lineProps,
        }
      }
      if (record.kind === 'mermaid') {
        const sourceHtml = stringifyHastNodes(slotEl.children)
        return {
          kind: 'mermaid',
          source: record.source,
          sourceHtml,
          open: record.open,
          ...(record.artifact === undefined
            ? {}
            : { artifact: record.artifact }),
          ...lineProps,
        }
      }
      return {
        kind: 'carousel',
        slides: record.slides,
        open: record.open,
        ...(record.artifact === undefined
          ? {}
          : { artifact: record.artifact }),
        ...lineProps,
      }
    }

    const segments: MarkdownSegment[] = []
    let pendingNodes: RootContent[] = []
    let pendingNestedSlots: Record<string, MarkdownRichSlot> = {}

    const flushHtml = () => {
      if (pendingNodes.length === 0)
        return
      const html = stringifyHastNodes(pendingNodes)
      const hasNested = Object.keys(pendingNestedSlots).length > 0
      if (html.trim() !== '' || hasNested) {
        segments.push({
          kind: 'html',
          html,
          ...(hasNested
            ? { nestedSlots: pendingNestedSlots }
            : {}),
        })
      }
      pendingNodes = []
      pendingNestedSlots = {}
    }

    for (const child of tree.children) {
      const topSlot = asOwnedRichSlot(child, token)
      if (topSlot) {
        flushHtml()
        segments.push(buildSegment(topSlot))
        continue
      }

      visit(child, 'element', (el) => {
        const nestedSlot = asOwnedRichSlot(el, token)
        if (nestedSlot) {
          const slotId = String(nestedSlot.properties![RICH_SLOT_ATTRIBUTE])
          const record = meta.get(slotId)
          pendingNestedSlots[slotId] = buildSegment(nestedSlot)
          // Clear child nodes and internal ownership token so the serialized
          // HTML holds only an empty `<div data-md-rich-slot="i"></div>` mount
          // target with no duplicate `<pre>` above the portaled component.
          nestedSlot.children = []
          nestedSlot.properties = {
            [RICH_SLOT_ATTRIBUTE]: slotId,
            ...(record?.lineStart !== undefined && record.lineEnd !== undefined
              ? {
                  [MARKDOWN_LINE_START_ATTRIBUTE]: String(record.lineStart),
                  [MARKDOWN_LINE_END_ATTRIBUTE]: String(record.lineEnd),
                }
              : {}),
          }
          return SKIP
        }
        if (isHighlightedPre(el))
          return SKIP
        return undefined
      })

      pendingNodes.push(child)
    }

    flushHtml()
    data.richSegments = segments
    tree.children = []
  }
}

/**
 * Append the shared security-hardening, rich-segment extraction, and stringify
 * tail every markdown pipeline ends with. Runs rehypeMarkdownLinks AFTER
 * rehypeBlockRemoteImages so the blocked-image placeholder's `<a href>` is
 * owned by the link-hardening pass.
 *
 * Centralizing the tail makes remote-image blocking a PROPERTY of any pipeline
 * built here, not a line each pipeline writer must remember: a remote `<img>`
 * is an outbound request the page makes on its own, and agent-written markdown
 * is prompt-injectable, so a render path that forgot the blocker would
 * exfiltrate conversation content and the user's IP. A future third render path
 * cannot forget it as long as it ends with this helper.
 */
/**
 * Stamp a monotonic document-scoped `data-md-details` index on every `<details>`
 * element so the main thread can persist toggle state across remounts, streaming
 * updates, and `html` <-> `rich` segment transitions.
 */
function rehypeDetailsIds() {
  return (tree: Root) => {
    let nextId = 0
    visit(tree, 'element', (node) => {
      if (isHighlightedPre(node))
        return SKIP
      if (node.tagName === 'details') {
        node.properties ??= {}
        node.properties[MARKDOWN_DETAILS_ATTRIBUTE] = String(nextId++)
      }
      return undefined
    })
  }
}

// oxlint-disable-next-line typescript/no-explicit-any -- only the hast tree matters here, and `Processor` is invariant in its other trees
function withHardeningTail<P extends Processor<any, any, Root, any, any>>(pipeline: P) {
  return pipeline
    .use(rehypeBlockRemoteImages)
    .use(rehypeHeadingAnchors)
    .use(rehypeMarkdownLinks)
    .use(rehypeSourceLines)
    .use(rehypeStripNativeTitles)
    .use(rehypeDetailsIds)
    .use(rehypeCollectRichSegments)
    .use(rehypeStringify)
}

function buildMarkdownProcessor(themes?: { light: Theme, dark: Theme }) {
  let processor!: ReturnType<typeof withHardeningTail>
  const base = createMarkdownParser()
    .use(remarkDetails)
    .use(remarkSafeHtml)
    .use(remarkRichBlocks, {
      getProcessor: () => processor,
    })
    .use(remarkHtmlAsText)
    .use(remarkRehype)
  const highlighted = themes
    ? base.use(rehypeHighlights, themes)
    : base
  processor = withHardeningTail(highlighted)
  return processor
}

/**
 * Build the full markdown->RenderedMarkdown processor (remark + GFM + rich
 * blocks + rehype + `@pierre/highlights` + link hardening + remote-image
 * blocking) for one resolved light/dark theme pair.
 *
 * `themes` is closed into the plugin, so a caller that caches a processor must
 * rebuild it when the syntax theme pair changes (see `createPairKeyedCache`).
 */
export function createMarkdownProcessor(themes: { light: Theme, dark: Theme }) {
  return buildMarkdownProcessor(themes)
}

/**
 * Markdown->RenderedMarkdown processor WITHOUT syntax highlighting: the fallback
 * when the highlighted pipeline throws or `@pierre/highlights` WASM is
 * unavailable. Code blocks render as plain `<pre><code class="language-x">` --
 * container-styled but not theme-colored.
 */
export const plainMarkdownProcessor = buildMarkdownProcessor()

/** Optional feature flags controlling Markdown rendering. */
export interface MarkdownRenderOptions {
  artifactBlocks?: boolean | undefined
  sourceLines?: boolean | undefined
}

/**
 * The rendered document of one body. `parsed` is false when the parser failed
 * and the document shows the escaped source (see markdownSourceFallbackHtml).
 */
export interface MarkdownRenderOutput {
  document: RenderedMarkdown
  parsed: boolean
}

/**
 * Render `text` with the plain processor, or show its escaped source when the
 * parser itself fails. Never throws.
 *
 * A failure here is not a highlighter problem: remark-parse and the GFM plugins
 * recurse once per nesting level, so deeply nested input (about 2,400 `>` markers
 * on one line in V8) overflows the stack in every processor alike. Retrying with
 * another processor cannot help, so the body shows as its source instead.
 */
function processorInput(text: string, options?: MarkdownRenderOptions): string | { value: string, data: Record<string, unknown> } {
  const artifactBlocks = options?.artifactBlocks === true
  const sourceLines = options?.sourceLines === true
  if (!artifactBlocks && !sourceLines)
    return text
  return {
    value: text,
    data: {
      ...(artifactBlocks
        ? { artifactBlocks }
        : {}),
      ...(sourceLines
        ? { sourceLines }
        : {}),
    },
  }
}

export function renderPlainOrSource(text: string, options?: MarkdownRenderOptions): MarkdownRenderOutput {
  try {
    return {
      document: documentFromFile(plainMarkdownProcessor.processSync(processorInput(text, options))),
      parsed: true,
    }
  }
  catch (error) {
    return sourceAfterParseFailure(text, error)
  }
}

/** Show `text` as its escaped source, because the parser failed on it with `error`. */
function sourceAfterParseFailure(text: string, error: unknown): MarkdownRenderOutput {
  if (import.meta.env.DEV)
    console.warn('[markdownProcessor] Markdown parsing failed; showing the source as plain text:', error)
  return {
    document: plainRenderedMarkdown(markdownSourceFallbackHtml(text)),
    parsed: false,
  }
}

/**
 * Whether `error` is a stack overflow. The engines report one differently:
 * - V8 and JavaScriptCore throw a RangeError, "Maximum call stack size exceeded".
 * - SpiderMonkey throws an InternalError, "too much recursion".
 * Another RangeError, such as "Invalid string length", is not an overflow.
 */
function isStackOverflow(error: unknown): boolean {
  return error instanceof Error
    && (error.name === 'RangeError' || error.name === 'InternalError')
    && /call stack size exceeded|too much recursion/i.test(error.message)
}

/**
 * Render `text` through `processor` (highlighted), degrading to the plain
 * (un-highlighted) processor when the highlighted pipeline throws, and to the
 * escaped source when the parser overflows its stack or the plain processor throws
 * too. Never throws. Single-sources the fallback rule used by the Markdown worker.
 *
 * Per-block tokenization errors are caught inside `rehypeHighlights`, leaving
 * the rest of the document highlighted. What reaches here is a processor-wide
 * failure that takes the whole document down to plain, so it warns in
 * development as loudly as the per-block case.
 */
export function renderWithPlainFallback(
  processor: ReturnType<typeof createMarkdownProcessor>,
  text: string,
  options?: MarkdownRenderOptions,
): MarkdownRenderOutput {
  try {
    return {
      document: documentFromFile(processor.processSync(processorInput(text, options))),
      parsed: true,
    }
  }
  catch (error) {
    // A stack overflow is the parser running out of stack on deep nesting. The
    // plain processor shares that parser, so it would fail the same way after the
    // same work, and that work is quadratic: 100,000 nested `>` markers hold a
    // worker for about 26 seconds per attempt. Show the source at once.
    if (isStackOverflow(error))
      return sourceAfterParseFailure(text, error)
    if (import.meta.env.DEV)
      console.warn('[markdownProcessor] highlighted render failed; falling back to plain:', error)
    return renderPlainOrSource(text, options)
  }
}
