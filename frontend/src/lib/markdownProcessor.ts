import type { Theme } from '@pierre/highlights/core'
import type { Element, ElementContent, Root, RootContent } from 'hast'
import type { Code, Content, Root as MdastRoot, Parent } from 'mdast'
import type { Processor } from 'unified'
import type { VFile } from 'vfile'
import type {
  MarkdownCarouselSegment,
  MarkdownCarouselSlide,
  MarkdownMermaidSegment,
  MarkdownSegment,
  RenderedMarkdown,
} from './markdownSegments'
import rehypeStringify from 'rehype-stringify'
import remarkRehype from 'remark-rehype'
import { unified } from 'unified'
import { SKIP, visit } from 'unist-util-visit'
import { resolveHighlightsLang, tokenizeLines } from './highlightsCore'
import { isLocalLinkHref, LOCAL_LINK_ATTRIBUTE } from './localLinks'
import { createMarkdownParser } from './markdownParse'
import { plainRenderedMarkdown, RICH_SLOT_ATTRIBUTE } from './markdownSegments'
import { markdownSourceFallbackHtml } from './markdownSourceFallback'
import { rehypeBlockRemoteImages } from './rehypeBlockRemoteImages'
import { CAROUSEL_MAX_DEPTH, isCodeFenceClosed, splitCarouselSlides } from './remarkCarousel'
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

type RichSlotRecord
  = | { kind: 'mermaid', source: string, open: boolean }
    | { kind: 'carousel', slides: MarkdownCarouselSlide[], open: boolean }

interface RichFileData {
  carouselDepth?: number
  richSlotToken?: string
  richSlotMeta?: Map<string, RichSlotRecord>
  richSegments?: MarkdownSegment[]
}

/** Singleton HAST fragment stringifier reused across rich-segment extraction. */
const hastFragmentStringifier = unified().use(rehypeStringify)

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
 * Remark plugin: lower-case fenced-code languages so a mixed-case fence
 * (`JSON`, `Py`, `MERMAID`, `CAROUSEL`) emits a lowercase `language-*` class
 * matching both `@pierre/highlights` and rich-block detection.
 */
function remarkLowercaseCodeLang() {
  return (tree: MdastRoot) => {
    visit(tree, 'code', (node) => {
      if (node.lang)
        node.lang = node.lang.toLowerCase()
    })
  }
}

/**
 * Extract a `RenderedMarkdown` document from a completed unified `VFile` (or
 * plain string returned by a mock processor in unit tests).
 */
function documentFromFile(file: unknown): RenderedMarkdown {
  if (file !== null && typeof file === 'object' && 'data' in file) {
    const data = (file as VFile).data as RichFileData | undefined
    if (Array.isArray(data?.richSegments))
      return { kind: 'rich', segments: data.richSegments }
  }
  return plainRenderedMarkdown(String(file))
}

/**
 * Remark plugin: wrap `mermaid` and top-depth `carousel` code fences in
 * uniquely tagged slot placeholders so `@pierre/highlights` still highlights
 * Mermaid source in the same single pass while each carousel slide renders
 * recursively in its own isolated reference/footnote scope.
 */
function remarkRichBlocks(options: { getProcessor: () => { processSync: (input: { value: string, data: Record<string, unknown> }) => VFile } }) {
  return (tree: MdastRoot, file: VFile) => {
    const data = file.data as RichFileData
    const depth = data.carouselDepth ?? 0
    const source = String(file.value ?? '')
    let meta: Map<string, RichSlotRecord> | undefined
    let token: string | undefined

    const ensureMeta = (): { meta: Map<string, RichSlotRecord>, token: string } => {
      if (!meta || !token) {
        meta = new Map<string, RichSlotRecord>()
        token = `s${++nextSlotTokenId}`
        data.richSlotMeta = meta
        data.richSlotToken = token
      }
      return { meta, token }
    }

    visit(tree, 'code', (node: Code, index: number | undefined, parent: Parent | undefined) => {
      if (!parent || index === undefined)
        return undefined

      if (node.lang === 'mermaid') {
        const state = ensureMeta()
        const slotId = String(state.meta.size)
        state.meta.set(slotId, {
          kind: 'mermaid',
          source: node.value,
          open: !isCodeFenceClosed(source, node),
        })
        const wrapper = {
          type: 'richBlockSlot',
          data: {
            hName: 'div',
            hProperties: {
              [RICH_SLOT_ATTRIBUTE]: slotId,
              [RICH_SLOT_TOKEN_PROP]: state.token,
            },
          },
          children: [node],
        } as unknown as Content
        parent.children[index] = wrapper
        return [SKIP, index + 1]
      }

      if (node.lang === 'carousel' && depth < CAROUSEL_MAX_DEPTH) {
        const state = ensureMeta()
        const slotId = String(state.meta.size)
        const open = !isCodeFenceClosed(source, node)
        const rawSlides = splitCarouselSlides(node.value)
        const processor = options.getProcessor()
        const slides: MarkdownCarouselSlide[] = rawSlides.map((slideText) => {
          const slideFile = processor.processSync({
            value: slideText,
            data: { carouselDepth: depth + 1 },
          })
          const slideDoc = documentFromFile(slideFile)
          return {
            segments: slideDoc.kind === 'rich'
              ? slideDoc.segments
              : [
                  { kind: 'html', html: slideDoc.html },
                ],
          }
        })
        state.meta.set(slotId, {
          kind: 'carousel',
          slides,
          open,
        })
        const wrapper = {
          type: 'richBlockSlot',
          data: {
            hName: 'div',
            hProperties: {
              [RICH_SLOT_ATTRIBUTE]: slotId,
              [RICH_SLOT_TOKEN_PROP]: state.token,
            },
          },
          children: [],
        } as unknown as Content
        parent.children[index] = wrapper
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
 * node. Retyping the node to `text` BEFORE remark-rehype keeps the security
 * property (rehype-stringify escapes `<`) while preserving literal characters.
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
 * Rehype plugin that handles Markdown links:
 * 1. Lowercase `http(s)://` links are hardened with `target="_blank"`, safe `rel`, and `data-untrusted-link`.
 * 2. Safe local file/directory links (`isLocalLinkHref`) become context-independent `<span data-local-link="...">` markers.
 * 3. Every other link is unwrapped to its children.
 *
 * Also the single source of the link-hardening rule for the placeholder anchors
 * rehypeBlockRemoteImages emits, which is why it runs AFTER that plugin.
 */
function rehypeMarkdownLinks() {
  return (tree: Root) => {
    visit(tree, 'element', (node, index, parent) => {
      if (node.tagName !== 'a')
        return undefined
      const href = node.properties?.href
      if (typeof href === 'string' && HTTP_URL_RE.test(href)) {
        node.properties.target = '_blank'
        node.properties.rel = ['noopener', 'noreferrer', 'nofollow']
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
      if (parent && typeof index === 'number') {
        parent.children.splice(index, 1, ...node.children)
        return index
      }
      return undefined
    })
  }
}

/**
 * Strip native `title` attributes from every surviving element in rendered
 * Markdown so browser-native tooltips never collide with custom tooltips or
 * let untrusted Markdown spoof hover labels (including on inline `data:`/`blob:`
 * images inside links).
 */
function rehypeStripNativeTitles() {
  return (tree: Root) => {
    visit(tree, 'element', (node) => {
      if (node.properties && 'title' in node.properties)
        delete node.properties.title
    })
  }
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

/**
 * Rehype plugin attached right before `rehypeStringify`.
 *
 * No-op for plain Markdown (preserving the single-string fast path). When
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

    if (!meta || meta.size === 0 || !token) {
      visit(tree, 'element', stripForgedSlotAttrs)
      return
    }

    const buildSegment = (slotEl: Element): MarkdownMermaidSegment | MarkdownCarouselSegment => {
      const slotId = String(slotEl.properties![RICH_SLOT_ATTRIBUTE])
      const record = meta.get(slotId)!
      if (record.kind === 'mermaid') {
        const sourceHtml = stringifyHastNodes(slotEl.children)
        return {
          kind: 'mermaid',
          source: record.source,
          sourceHtml,
          open: record.open,
        }
      }
      return {
        kind: 'carousel',
        slides: record.slides,
        open: record.open,
      }
    }

    const segments: MarkdownSegment[] = []
    let pendingNodes: RootContent[] = []
    let pendingNestedSlots: Record<string, MarkdownMermaidSegment | MarkdownCarouselSegment> = {}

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
          pendingNestedSlots[slotId] = buildSegment(nestedSlot)
          // Clear child nodes and internal ownership token so the serialized
          // HTML holds only an empty `<div data-md-rich-slot="i"></div>` mount
          // target with no duplicate `<pre>` above the portaled component.
          nestedSlot.children = []
          nestedSlot.properties = { [RICH_SLOT_ATTRIBUTE]: slotId }
          return SKIP
        }
        stripForgedSlotAttrs(el)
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
function withHardeningTail<P extends Processor<any, any, Root, any, any>>(pipeline: P) {
  return pipeline
    .use(rehypeBlockRemoteImages)
    .use(rehypeMarkdownLinks)
    .use(rehypeStripNativeTitles)
    .use(rehypeCollectRichSegments)
    .use(rehypeStringify)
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
  let processor!: ReturnType<typeof withHardeningTail>
  const base = createMarkdownParser()
    .use(remarkLowercaseCodeLang)
    .use(remarkRichBlocks, {
      getProcessor: () => processor,
    })
    .use(remarkHtmlAsText)
    .use(remarkRehype)
    .use(rehypeHighlights, themes)
  processor = withHardeningTail(base)
  return processor
}

function createPlainMarkdownProcessor() {
  let processor!: ReturnType<typeof withHardeningTail>
  const base = createMarkdownParser()
    .use(remarkLowercaseCodeLang)
    .use(remarkRichBlocks, {
      getProcessor: () => processor,
    })
    .use(remarkHtmlAsText)
    .use(remarkRehype)
  processor = withHardeningTail(base)
  return processor
}

/**
 * Markdown->RenderedMarkdown processor WITHOUT syntax highlighting: the fallback
 * when the highlighted pipeline throws or `@pierre/highlights` WASM is
 * unavailable. Code blocks render as plain `<pre><code class="language-x">` --
 * container-styled but not theme-colored.
 */
export const plainMarkdownProcessor = createPlainMarkdownProcessor()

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
 */
export function renderPlainOrSource(text: string): MarkdownRenderOutput {
  try {
    return {
      document: documentFromFile(plainMarkdownProcessor.processSync(text)),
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
): MarkdownRenderOutput {
  try {
    return {
      document: documentFromFile(processor.processSync(text)),
      parsed: true,
    }
  }
  catch (error) {
    if (isStackOverflow(error))
      return sourceAfterParseFailure(text, error)
    if (import.meta.env.DEV)
      console.warn('[markdownProcessor] highlighted render failed; falling back to plain:', error)
    return renderPlainOrSource(text)
  }
}
