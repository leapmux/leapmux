import type { StyleRule } from '@vanilla-extract/css'
import { globalStyle } from '@vanilla-extract/css'
import { PIERRE_TAB_SIZE } from '~/lib/pierreConstants'
import { blendedTint, CODE_BORDER_TINT_PERCENT } from '~/styles/codePalette'

/**
 * Which field a code surface paints:
 * - `page`: `--code-background` (delimited panels such as diffs, Read views,
 *   raw JSON envelopes, and ANSI tool output)
 * - `block`: `--code-block-background` (fenced Markdown and editor code blocks)
 * - `transparent`: no field (inline command summaries)
 */
export type CodeSurfaceKind = 'block' | 'page' | 'transparent'

const surfaceBackground = {
  block: 'var(--code-block-background)',
  page: 'var(--code-background)',
  transparent: 'transparent',
} as const satisfies Record<CodeSurfaceKind, string>

function codeSurfaceTheme(selector: string, kind: CodeSurfaceKind): void {
  const block = kind === 'block'
  const transparent = kind === 'transparent'
  globalStyle(selector, {
    backgroundColor: surfaceBackground[kind],
    color: 'var(--code-foreground)',
    colorScheme: 'var(--code-color-scheme)',
    vars: {
      '--background': block || transparent
        ? 'transparent'
        : 'var(--code-background)',
      '--foreground': 'var(--code-foreground)',
      '--card': 'var(--code-card)',
      '--border': block
        ? blendedTint(CODE_BORDER_TINT_PERCENT)
        : 'var(--code-border)',
      '--muted-foreground': 'var(--code-muted-foreground)',
      '--faint-foreground': 'var(--code-faint-foreground)',
      '--accent': 'var(--code-accent)',
      '--danger': 'var(--code-danger)',
      '--success': 'var(--code-success)',
    },
  })
}

/**
 * Emit the `@pierre/highlights` dual-theme token contract for `selector`:
 * light-theme variables in the base rule and dark-theme variables under
 * `html[data-theme="dark"]`, including font style, weight, and text decoration.
 */
function syntaxDualThemeColors(selector: string, opts?: { bg?: boolean }): void {
  globalStyle(selector, {
    color: 'var(--hls-light)',
    fontStyle: 'var(--hls-light-font-style, inherit)',
    fontWeight: 'var(--hls-light-font-weight, inherit)',
    textDecoration: 'var(--hls-light-text-decoration, inherit)',
    ...(opts?.bg
      ? { backgroundColor: 'var(--hls-light-bg, transparent)' }
      : {}),
  })
  globalStyle(`html[data-theme="dark"] ${selector}`, {
    color: 'var(--hls-dark)',
    fontStyle: 'var(--hls-dark-font-style, inherit)',
    fontWeight: 'var(--hls-dark-font-weight, inherit)',
    textDecoration: 'var(--hls-dark-text-decoration, inherit)',
    ...(opts?.bg
      ? { backgroundColor: 'var(--hls-dark-bg, transparent)' }
      : {}),
  })
}

/**
 * Declare a highlighted code surface: its `--code-*` palette and any light-DOM
 * token rules derived from `surface`. Shadow DOM hosts (`DiffView` and
 * `ReadResultView`) pass an empty `tokens` array (`[]`).
 */
export function codeSurface(surface: string, kind: CodeSurfaceKind, tokens: { suffix: string, bg?: boolean }[]): void {
  codeSurfaceTheme(surface, kind)
  for (const token of tokens) {
    syntaxDualThemeColors(`${surface}${token.suffix}`, ...(token.bg !== undefined
      ? [
          { bg: token.bg },
        ]
      : [{}]))
  }
}

/** Shared inherited Pierre Shadow DOM custom properties for code and diff hosts. */
export const pierreHostVars = {
  '--diffs-font-family': 'var(--font-mono)',
  '--diffs-header-font-family': 'var(--font-sans)',
  '--diffs-font-size': 'var(--text-8)',
  '--diffs-line-height': '1.5',
  '--diffs-tab-size': String(PIERRE_TAB_SIZE),
  '--diffs-fg-number-override': 'var(--code-muted-foreground)',
} as const

/**
 * Shared plain/premeasure light-DOM grid rules mirroring `@pierre/diffs`
 * (`overflow: 'wrap'`) pixel-for-pixel so dimensions and text positions stay
 * identical when upgrading from plain fallback rows to Shadow DOM Pierre.
 */
export const plainCodeGrid: StyleRule = {
  display: 'grid',
  gridTemplateColumns: 'minmax(min-content, max-content) 1fr',
  paddingBlock: 'var(--space-1)',
  tabSize: 'var(--diffs-tab-size, 2)',
}

export const plainCodeRow: StyleRule = {
  display: 'contents',
}

export const plainCodeGutterCell: StyleRule = {
  boxSizing: 'content-box',
  position: 'relative',
  textAlign: 'right',
  userSelect: 'none',
  color: 'var(--code-muted-foreground)',
  paddingLeft: '2ch',
  paddingRight: '1ch',
  borderRight: '2px solid var(--code-background)',
  backgroundColor: 'var(--code-background)',
}

export const plainCodeGutterNumber: StyleRule = {
  display: 'inline-block',
  position: 'relative',
  zIndex: 1,
  minWidth: 'var(--diffs-min-number-column-width, 3ch)',
  whiteSpace: 'nowrap',
}

export const plainCodeContentCell: StyleRule = {
  position: 'relative',
  minWidth: 0,
  paddingInline: '1ch',
  whiteSpace: 'pre-wrap',
  wordBreak: 'break-word',
  overflowWrap: 'anywhere',
  backgroundColor: 'var(--code-background)',
}

/** Inline marker matching Pierre's `[data-expand-line]` button box on lines cut at `PIERRE_TOKENIZE_MAX_LINE_LENGTH`. */
export const plainCodeExpandLine: StyleRule = {
  display: 'inline-block',
  verticalAlign: '-0.1lh',
  width: '1.1lh',
  height: '0.6lh',
  marginInline: '0.5ch',
  borderRadius: '6px',
  backgroundColor: 'var(--code-foreground)',
  opacity: 0.75,
  userSelect: 'none',
}

/**
 * Off-flow host styling while a newly mounted `<diffs-container>` awaits its
 * first `onPostRender` paint (for example during cold `WorkerPoolManager`
 * initialization). Keeps the host connected and full-width without taking
 * vertical space so the plain fallback holds the exact box height until swap.
 */
export const pierrePrePaintHost: StyleRule = {
  position: 'absolute',
  top: 0,
  left: 0,
  right: 0,
  height: 0,
  visibility: 'hidden',
  pointerEvents: 'none',
  overflow: 'hidden',
}
