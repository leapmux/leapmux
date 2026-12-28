import { globalStyle, style } from '@vanilla-extract/css'
import {
  FRAGMENT_LINK_ATTRIBUTE,
  MARKDOWN_ANCHOR_TARGET_ATTRIBUTE,
  MARKDOWN_DOCUMENT_ATTRIBUTE,
  MARKDOWN_LINE_SELECTED_ATTRIBUTE,
} from '~/lib/linkFragments'
import {
  LOCAL_IMAGE_CLASS,
  LOCAL_IMAGE_CLICKABLE_ATTRIBUTE,
  LOCAL_IMAGE_ERROR_CLASS,
  LOCAL_IMAGE_FALLBACK_CLASS,
  LOCAL_LINK_ATTRIBUTE,
  LOCAL_LINKS_ACTIVE_ATTRIBUTE,
} from '~/lib/localLinks'
import { MARKDOWN_DETAILS_ATTRIBUTE } from '~/lib/markdownSegments'
import { MARKDOWN_SOURCE_FALLBACK_ATTRIBUTE, MARKDOWN_SOURCE_FALLBACK_CLASS } from '~/lib/markdownSourceFallback'
import {
  BLOCKED_IMAGE_CHIP_CLASS,
  BLOCKED_IMAGE_CLASS,
  BLOCKED_IMAGE_LABEL_CLASS,
} from '~/lib/rehypeBlockRemoteImages'
import { codeBlockCode, codeBlockPre, codeWrap } from '~/styles/codeBlock'
import { overlineProperties } from '~/styles/shared.css'
import { floatingActionSurface, iconSize } from '~/styles/tokens'
import { codeSurface } from '../syntaxTokenColors.css'

export const markdownContent = style({
  wordBreak: 'break-word',
})

export const markdownHtmlSegment = style({})

globalStyle(`:not([data-markdown-document="unwrapped"]) > ${markdownHtmlSegment}:first-child > :first-child, [data-markdown-document="unwrapped"]:first-child > ${markdownHtmlSegment}:first-child > :first-child`, {
  marginTop: 0,
})

globalStyle(`:not([data-markdown-document="unwrapped"]) > ${markdownHtmlSegment}:last-child > :last-child, [data-markdown-document="unwrapped"]:last-child > ${markdownHtmlSegment}:last-child > :last-child`, {
  marginBottom: 0,
})

// Oat underlines a link only inside `p`, `blockquote` and `figcaption`.
// Markdown renders a tight list item, a table cell and a heading with no `<p>`,
// so a link there would show as colored text alone, unlike the same link one
// paragraph away. Every link in rendered markdown keeps its underline.
globalStyle(`${markdownContent} a`, {
  textDecoration: 'underline',
})

// Every `<pre>` of rendered markdown is a code block, except the source
// fallback below, which shows prose. `:where()` adds no specificity, so the
// exclusion changes which elements the code block rules match, and nothing else.
const codeBlock = `${markdownContent} pre:where(:not(.${MARKDOWN_SOURCE_FALLBACK_CLASS}))`

// Code blocks: move scroll to <code> so the copy button stays fixed.
globalStyle(codeBlock, codeBlockPre('hidden'))
globalStyle(`${markdownContent} pre code`, codeBlockCode)
// Rendered (read-only) markdown code blocks WRAP long lines like every other read-only
// code surface (tool output, Read, diff) instead of scrolling horizontally, which is
// awkward inside a chat message; the copy button preserves the exact source regardless.
// Scoped to markdownContent so the Milkdown EDITOR (which shares codeBlockCode) keeps
// horizontal scroll for a stable caret while typing.
globalStyle(`${markdownContent} pre code`, codeWrap)

// The escaped source of a body that the parser could not render (see
// ~/lib/markdownSourceFallback): wrapped like prose, in the surrounding font and
// colour, with no field and no padding, on every surface that shows markdown.
//
// The selector requires the data attribute beside the class, which the fallback
// always carries. The attribute adds specificity, so this rule outranks the
// `pre` rule of a host, such as the monospace font of a chat message. Oat's own
// `pre` field sits in a cascade layer, so any rule here outranks it.
globalStyle(`pre.${MARKDOWN_SOURCE_FALLBACK_CLASS}[${MARKDOWN_SOURCE_FALLBACK_ATTRIBUTE}]`, {
  ...codeWrap,
  margin: 0,
  padding: 0,
  borderRadius: 0,
  overflow: 'visible',
  backgroundColor: 'transparent',
  color: 'inherit',
  fontFamily: 'inherit',
  fontSize: 'inherit',
  fontVariantLigatures: 'inherit',
  lineHeight: 'inherit',
})

// Dual-theme support via CSS variables (color only -- the wrapper owns the bg).
//
// The surface covers every code block, plain or highlighted. Only `.highlights
// span` reads `--hls-*` because `<pre class="highlights">` keeps
// `color: var(--code-foreground)` from `codeSurfaceTheme` without unset
// `--hls-*` custom properties.
codeSurface(codeBlock, 'block', [
  { suffix: '.highlights span' },
])

// Task list checkboxes
globalStyle(`${markdownContent} li > input[type="checkbox"]`, {
  marginRight: 'var(--space-1)',
  verticalAlign: 'middle',
  pointerEvents: 'none',
})

// Copy button for code blocks (injected via DOM by MessageBubble.injectCopyButtons).
//
// Keyed to the `code-copy-host` marker class the injector adds to every <pre> it
// augments -- NOT to `.markdownContent`. The button is injected into code blocks in any
// context (markdown bodies AND non-markdown <pre> such as a result-divider error
// detail), but the positioning used to be scoped to `${markdownContent} pre ...`, so a
// <pre> outside the markdown wrapper got an UNpositioned button that fell inline at the
// end of the text. Anchoring on the marker class instead positions it top-right
// everywhere, and the marker carries `position: relative` so the absolute button anchors
// to its own <pre> regardless of the surrounding layout.
export const codeCopyHostClass = 'code-copy-host'

globalStyle(`.${codeCopyHostClass}`, {
  position: 'relative',
})

globalStyle(`.${codeCopyHostClass} .copy-code-button`, {
  all: 'unset',
  boxSizing: 'border-box',
  position: 'absolute',
  top: 'var(--space-1)',
  right: 'var(--space-1)',
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  width: iconSize.container.md,
  height: iconSize.container.md,
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  ...floatingActionSurface('var(--card)'),
  color: 'var(--muted-foreground)',
  cursor: 'pointer',
  opacity: '0',
  transition: 'opacity var(--transition)',
})

globalStyle(`.${codeCopyHostClass}:hover .copy-code-button`, {
  opacity: '1',
})

globalStyle(`.${codeCopyHostClass} .copy-code-button:hover`, {
  backgroundImage: 'linear-gradient(var(--hover-veil), var(--hover-veil))',
  color: 'var(--foreground)',
})

// Placeholder for a remote image the markdown pipeline refused to fetch (see
// rehypeBlockRemoteImages: remote URLs are blocked because fetching them would
// exfiltrate conversation content and the user's IP with no click, whereas
// `data:`/`blob:` images render inline and local filesystem images hydrate over
// the worker RPC via the `LOCAL_IMAGE_CLASS` rules below).
//
// Keyed to the marker classes the rehype plugin emits -- NOT scoped under
// `.markdownContent` -- for the same reason `code-copy-host` is: the rendered HTML is
// injected in several contexts and the placeholder must look intentional in all of them.
// The class names live in the plugin module rather than here because that module is
// bundled into the markdown Worker, which must not import a `.css.ts`.
const dashedCardPill = {
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-small)',
  border: '1px dashed var(--border)',
  backgroundColor: 'var(--card)',
  verticalAlign: 'baseline',
} as const

globalStyle(`.${BLOCKED_IMAGE_CLASS}`, {
  display: 'inline-flex',
  alignItems: 'baseline',
  gap: 'var(--space-2)',
  maxWidth: '100%',
  ...dashedCardPill,
})

globalStyle(`.${BLOCKED_IMAGE_CHIP_CLASS}`, {
  flexShrink: 0,
  ...overlineProperties,
  whiteSpace: 'nowrap',
})

// The author's alt text (or the URL when there is no alt). Clickable only when the
// sibling link-hardening pass kept it an <a> (http(s) srcs); otherwise it is plain text.
//
// The clipping is spelled out rather than composed from `clippedText` in
// `~/styles/shared.css.ts`. A composition applies to a `style()`, and this is a
// `globalStyle` keyed on a FIXED class name that the rehype plugin writes into
// the rendered HTML. Reaching the shared rule would mean the plugin emitting the
// hashed class too, which couples a markdown transform to a stylesheet.
globalStyle(`.${BLOCKED_IMAGE_LABEL_CLASS}, .${LOCAL_IMAGE_FALLBACK_CLASS}`, {
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  color: 'var(--muted-foreground)',
})

// Interactive local filesystem links when rendered inside a tab-associated
// MarkdownLocalLinkProvider (`data-local-links-active` on the body wrapper).
// Outside any provider the attribute is absent and `[data-local-link]` stays
// visually indistinguishable from ordinary text.
globalStyle(`[${LOCAL_LINKS_ACTIVE_ATTRIBUTE}] [${LOCAL_LINK_ATTRIBUTE}], [${FRAGMENT_LINK_ATTRIBUTE}][role="button"]`, {
  color: 'var(--primary)',
  textDecoration: 'underline',
  cursor: 'pointer',
  borderRadius: 'var(--radius-small)',
})

globalStyle(`[${LOCAL_LINKS_ACTIVE_ATTRIBUTE}] [${LOCAL_LINK_ATTRIBUTE}]:hover, [${FRAGMENT_LINK_ATTRIBUTE}][role="button"]:hover`, {
  backgroundColor: 'color-mix(in srgb, var(--primary) 12%, transparent)',
})

globalStyle(
  `[${LOCAL_LINKS_ACTIVE_ATTRIBUTE}] [${LOCAL_LINK_ATTRIBUTE}]:focus-visible, [${LOCAL_LINKS_ACTIVE_ATTRIBUTE}] .${LOCAL_IMAGE_CLASS}[${LOCAL_IMAGE_CLICKABLE_ATTRIBUTE}]:focus-visible, [${FRAGMENT_LINK_ATTRIBUTE}][role="button"]:focus-visible, [${MARKDOWN_DOCUMENT_ATTRIBUTE}] img[role="button"]:focus-visible`,
  {
    outline: '2px solid var(--ring)',
    outlineOffset: '2px',
  },
)

const markdownHighlightTarget = `:is([${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}], [${MARKDOWN_LINE_SELECTED_ATTRIBUTE}])`
const markdownTopLevelHost = `:is([${MARKDOWN_DOCUMENT_ATTRIBUTE}], ${markdownHtmlSegment})`
const markdownHighlightTint = 'color-mix(in srgb, var(--primary) 14%, transparent)'
const markdownHighlightBar = 'inset 3px 0 0 var(--primary)'
const markdownHighlightBleedStart = 'var(--md-highlight-bleed-start, calc(var(--space-2) + 3px))'
const markdownHighlightBleedEnd = 'var(--md-highlight-bleed-end, var(--space-2))'
const markdownHighlightRadius = 'var(--md-highlight-radius, var(--radius-small))'

globalStyle(`[${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}], [${MARKDOWN_LINE_SELECTED_ATTRIBUTE}]`, {
  backgroundColor: markdownHighlightTint,
  boxShadow: markdownHighlightBar,
  borderRadius: markdownHighlightRadius,
})

// Top-level prose and block elements bleed into the host container's inline
// padding (edge-to-edge in FileViewer Preview/Split) with matching inline
// padding so the 3px left accent bar sits flush with the container edge without
// shifting text horizontally or disturbing vertical margins.
globalStyle(
  `${markdownTopLevelHost} > :is(h1, h2, h3, h4, h5, h6, p, pre, hr, div, details, dl, figure)${markdownHighlightTarget}`,
  {
    marginInlineStart: `calc(${markdownHighlightBleedStart} * -1)`,
    paddingInlineStart: markdownHighlightBleedStart,
    marginInlineEnd: `calc(${markdownHighlightBleedEnd} * -1)`,
    paddingInlineEnd: markdownHighlightBleedEnd,
    backgroundColor: markdownHighlightTint,
    borderRadius: markdownHighlightRadius,
  },
)

// Top-level list items draw a full-bleed band via `::before` so their
// `::marker` stays in place while the highlight and 3px accent bar reach both
// container edges.
globalStyle(`${markdownTopLevelHost} > :is(ul, ol) > li${markdownHighlightTarget}`, {
  position: 'relative',
  backgroundColor: 'transparent',
  boxShadow: 'none',
})

globalStyle(`${markdownTopLevelHost} > :is(ul, ol) > li${markdownHighlightTarget}::before`, {
  content: '""',
  position: 'absolute',
  insetBlock: 0,
  insetInlineStart: `calc((${markdownHighlightBleedStart} + var(--space-6)) * -1)`,
  insetInlineEnd: `calc(${markdownHighlightBleedEnd} * -1)`,
  backgroundColor: markdownHighlightTint,
  boxShadow: markdownHighlightBar,
  borderRadius: markdownHighlightRadius,
  pointerEvents: 'none',
})

// Nested prose blocks (such as paragraphs inside blockquotes or nested lists)
// bleed locally so the 3px accent bar clears the first glyph without pulling
// out past their parent container's border or list marker.
globalStyle(`:is(blockquote, li) :is(h1, h2, h3, h4, h5, h6, p, li)${markdownHighlightTarget}`, {
  marginInlineStart: 'calc((var(--space-2) + 3px) * -1)',
  paddingInlineStart: 'calc(var(--space-2) + 3px)',
  marginInlineEnd: 'calc(var(--space-2) * -1)',
  paddingInlineEnd: 'var(--space-2)',
})

// Inline anchor targets (such as GFM footnote references) use a soft pill
// halo instead of a left accent bar.
globalStyle(`span${markdownHighlightTarget}`, {
  boxShadow: `0 0 0 2px ${markdownHighlightTint}`,
  borderRadius: 'var(--radius-small)',
})

// Prepended Lucide icons on rendered Markdown links (injected on the main thread
// by ~/components/chat/markdownLinkIcons). Unscoped so callers that override
// MarkdownText's class (such as toolResultContent) receive the same styling, and
// inline-block with em sizing so multi-word links keep `display: inline` wrapping.
export const markdownLinkIconClass = 'markdown-link-icon'

globalStyle(`.${markdownLinkIconClass}`, {
  display: 'inline-block',
  width: '0.9em',
  height: '0.9em',
  verticalAlign: '-0.125em',
  marginInlineEnd: 'var(--space-1)',
  flexShrink: 0,
  userSelect: 'none',
  pointerEvents: 'none',
})

// Local filesystem images: render as a subtle inline fallback pill before
// hydration (or outside a worker context / on refusal), and swap to a
// constrained inline `<img>` once hydrated from the worker RPC.
globalStyle(`.${LOCAL_IMAGE_CLASS}`, {
  display: 'inline-flex',
  alignItems: 'baseline',
  maxWidth: '100%',
  verticalAlign: 'middle',
})

globalStyle(`.${LOCAL_IMAGE_CLASS}:has(> .${LOCAL_IMAGE_FALLBACK_CLASS})`, {
  gap: 'var(--space-1)',
  ...dashedCardPill,
})

globalStyle(`.${LOCAL_IMAGE_ERROR_CLASS}`, {
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})

globalStyle(`.${LOCAL_IMAGE_CLASS} > img`, {
  display: 'block',
  maxWidth: '100%',
  maxHeight: '480px',
  width: 'auto',
  height: 'auto',
  objectFit: 'contain',
  borderRadius: 'var(--radius-small)',
})

globalStyle(`[${LOCAL_LINKS_ACTIVE_ATTRIBUTE}] .${LOCAL_IMAGE_CLASS}[${LOCAL_IMAGE_CLICKABLE_ATTRIBUTE}], [${MARKDOWN_DOCUMENT_ATTRIBUTE}] img[role="button"]`, {
  cursor: 'pointer',
  borderRadius: 'var(--radius-small)',
})

// Rendered Markdown `<details>` / `<summary>` disclosure cards (Warm Precision:
// flat 1px bordered card surface, no shadow, clean summary header and body spacing).
const markdownDetails = `details[${MARKDOWN_DETAILS_ATTRIBUTE}]`

globalStyle(markdownDetails, {
  marginBlock: 'var(--space-2)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  overflow: 'hidden',
})

globalStyle(`${markdownDetails} > summary`, {
  display: 'block',
  position: 'relative',
  paddingBlock: 'var(--space-2)',
  paddingInlineStart: 'var(--space-3)',
  paddingInlineEnd: 'calc(var(--space-3) + 1.5em)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--foreground)',
  cursor: 'pointer',
})

globalStyle(`${markdownDetails} > summary::after`, {
  position: 'absolute',
  insetInlineEnd: 'var(--space-3)',
  top: '50%',
  transform: 'translateY(-50%)',
})

globalStyle(`${markdownDetails}[open] > summary::after`, {
  transform: 'translateY(-50%) rotate(180deg)',
})

globalStyle(`${markdownDetails} > summary:hover`, {
  backgroundColor: 'var(--muted)',
})

globalStyle(`${markdownDetails} > summary:focus-visible`, {
  outline: '2px solid var(--ring)',
  outlineOffset: '-2px',
})

globalStyle(`${markdownDetails}[open] > summary`, {
  borderBottom: '1px solid var(--border)',
})

globalStyle(`${markdownDetails} > :not(summary)`, {
  marginInline: 'var(--space-3)',
})

globalStyle(`${markdownDetails} > :not(summary):first-of-type, ${markdownDetails} > summary + *`, {
  marginTop: 'var(--space-2)',
})

globalStyle(`${markdownDetails} > :not(summary):last-child`, {
  marginBottom: 'var(--space-3)',
})

// Allowlisted HTML presentation rules (Warm Precision): alignment attributes,
// keycaps, sub/sup typography, definition lists, figures, table captions, and
// aspect-ratio preservation for single-dimension HTML `<img>` elements.
globalStyle(`${markdownContent} [align="left"]`, {
  textAlign: 'left',
})

globalStyle(`${markdownContent} [align="center"]`, {
  textAlign: 'center',
})

globalStyle(`${markdownContent} [align="right"]`, {
  textAlign: 'right',
})

globalStyle(`${markdownContent} kbd`, {
  display: 'inline-block',
  padding: '0 var(--space-1)',
  fontFamily: 'var(--font-mono)',
  fontSize: '0.85em',
  lineHeight: 1.4,
  color: 'var(--foreground)',
  backgroundColor: 'var(--muted)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-small)',
  verticalAlign: 'baseline',
})

globalStyle(`${markdownContent} sub, ${markdownContent} sup`, {
  fontSize: '0.75em',
  lineHeight: 0,
  position: 'relative',
  verticalAlign: 'baseline',
})

globalStyle(`${markdownContent} sup`, {
  top: '-0.5em',
})

globalStyle(`${markdownContent} sub`, {
  bottom: '-0.25em',
})

globalStyle(`${markdownContent} ins`, {
  textDecoration: 'underline',
})

globalStyle(`${markdownContent} dl`, {
  marginBlock: 'var(--space-2)',
})

globalStyle(`${markdownContent} dt`, {
  fontWeight: 'var(--font-semibold)',
  marginTop: 'var(--space-2)',
})

globalStyle(`${markdownContent} dt:first-child`, {
  marginTop: 0,
})

globalStyle(`${markdownContent} dd`, {
  marginInlineStart: 'var(--space-4)',
  marginTop: 'var(--space-1)',
})

globalStyle(`${markdownContent} figure`, {
  marginBlock: 'var(--space-3)',
})

globalStyle(`${markdownContent} figcaption`, {
  marginTop: 'var(--space-1)',
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})

globalStyle(`${markdownContent} table caption`, {
  captionSide: 'top',
  paddingBottom: 'var(--space-2)',
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
  textAlign: 'start',
})

globalStyle(`${markdownContent} img[width]:not([height])`, {
  height: 'auto',
})

globalStyle(`${markdownContent} img[height]:not([width])`, {
  width: 'auto',
})
