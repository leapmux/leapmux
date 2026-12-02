import type { StyleRule } from '@vanilla-extract/css'
import { globalStyle } from '@vanilla-extract/css'
import { codeWrap } from '~/styles/codeBlock'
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
  '--diffs-fg-number-override': 'var(--code-muted-foreground)',
} as const

/** Shared plain/premeasure light-DOM row rules for Read and diff fallbacks. */
export const plainCodeLine: StyleRule = {
  ...codeWrap,
  display: 'flex',
  padding: '0 var(--space-2)',
}

export const plainCodeLineNumber: StyleRule = {
  display: 'inline-block',
  flexShrink: 0,
  userSelect: 'none',
  textAlign: 'right',
  whiteSpace: 'nowrap',
  marginRight: 'var(--space-2)',
}

export const plainCodeContent: StyleRule = {
  flex: 1,
  minWidth: 0,
}
