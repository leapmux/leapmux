import type { Theme } from '@pierre/highlights/core'
import type { Element, ElementContent, Root } from 'hast'
import type { Root as MdastRoot } from 'mdast'
import type { Processor } from 'unified'
import rehypeStringify from 'rehype-stringify'
import remarkRehype from 'remark-rehype'
import { visit } from 'unist-util-visit'
import { resolveHighlightsLang, tokenizeLines } from './highlightsEngine'
import { isLocalLinkHref, LOCAL_LINK_ATTRIBUTE } from './localLinks'
import { createMarkdownParser } from './markdownParse'
import { markdownSourceFallbackHtml } from './markdownSourceFallback'
import { rehypeBlockRemoteImages } from './rehypeBlockRemoteImages'
import { recordSyntaxStyle, syntaxStyleDecl } from './syntaxStyleClass'
import { mergeLineTokens } from './tokenCache'
import { UNTRUSTED_LINK_ATTRIBUTE } from './untrustedLinkClicks'

/**
 * The remark+rehype+`@pierre/highlights` markdown pipeline configuration of
 * the off-thread worker (`markdownWorker.ts`). It emits the themed
 * `pre.highlights` structure that the CSS targets (`markdownContent.css.ts`),
 * with shared `hl-*` classes defining `--hls-light` / `--hls-dark` dual-theme
 * variables. The main thread never parses Markdown (see `requestMarkdownHtml`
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

/**
 * Remark plugin: lower-case fenced-code languages so a mixed-case fence
 * (`JSON`, `Py`) emits a lowercase `language-*` class on `<code>` matching the
 * normalized language passed to `@pierre/highlights`.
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
        const rawLines = tokenizeLines(code, lang, themes, { cssVariablePrefix: '--hls-' })
        if (!rawLines)
          return
        const mergedLines = mergeLineTokens(rawLines)
        const children: ElementContent[] = []
        for (let i = 0; i < mergedLines.length; i++) {
          if (i > 0)
            children.push({ type: 'text', value: '\n' })
          const line = mergedLines[i]!
          for (const token of line) {
            const className = token.htmlStyle === undefined
              ? undefined
              : recordSyntaxStyle(syntaxStyleDecl(token.htmlStyle))
            if (className === undefined) {
              children.push({ type: 'text', value: token.content })
            }
            else {
              children.push({
                type: 'element',
                tagName: 'span',
                properties: {
                  className: [className],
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
      if (parent && typeof index === 'number') {
        // Non-http(s), non-local link — unwrap: replace <a> with its children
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

/**
 * Append the shared security-hardening + stringify tail every markdown pipeline
 * ends with: block remote images, harden links, strip native titles, then stringify.
 * Runs rehypeMarkdownLinks AFTER rehypeBlockRemoteImages so the blocked-image
 * placeholder's `<a href>` is owned by the link-hardening pass.
 *
 * Centralizing the tail makes remote-image blocking a PROPERTY of any pipeline built
 * here, not a line each pipeline writer must remember: a remote `<img>` is an
 * outbound request the page makes on its own, and agent-written markdown is
 * prompt-injectable, so a render path that forgot the blocker would exfiltrate
 * conversation content and the user's IP. A future third render path cannot forget
 * it as long as it ends with this helper.
 */
function withHardeningTail<P extends Processor<any, any, Root, any, any>>(pipeline: P) {
  return pipeline
    .use(rehypeBlockRemoteImages)
    .use(rehypeMarkdownLinks)
    .use(rehypeStripNativeTitles)
    .use(rehypeStringify)
}

/**
 * Build the full markdown->HTML processor (remark + GFM + rehype +
 * `@pierre/highlights` + link hardening + remote-image blocking) for one
 * resolved light/dark theme pair.
 *
 * `themes` is closed into the plugin, so a caller that caches a processor must
 * rebuild it when the syntax theme pair changes (see `createPairKeyedCache`).
 */
export function createMarkdownProcessor(themes: { light: Theme, dark: Theme }) {
  const base = createMarkdownParser()
    .use(remarkLowercaseCodeLang)
    .use(remarkHtmlAsText)
    .use(remarkRehype)
    .use(rehypeHighlights, themes)
  return withHardeningTail(base)
}

/**
 * Markdown->HTML processor WITHOUT syntax highlighting: the fallback when the
 * highlighted pipeline throws or `@pierre/highlights` WASM is unavailable.
 * Code blocks render as plain `<pre><code class="language-x">` --
 * container-styled but not theme-colored.
 */
export const plainMarkdownProcessor = withHardeningTail(
  createMarkdownParser()
    .use(remarkHtmlAsText)
    .use(remarkRehype),
)

/**
 * The HTML of one body. `parsed` is false when the parser failed and the HTML
 * shows the escaped source (see markdownSourceFallbackHtml). Every processor
 * shares that parser, so another attempt fails the same way.
 */
export interface MarkdownRenderOutput {
  html: string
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
export function renderPlainOrSource(text: string): MarkdownRenderOutput {
  try {
    return {
      html: String(plainMarkdownProcessor.processSync(text)),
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
    html: markdownSourceFallbackHtml(text),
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
      html: String(processor.processSync(text)),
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
    return renderPlainOrSource(text)
  }
}
