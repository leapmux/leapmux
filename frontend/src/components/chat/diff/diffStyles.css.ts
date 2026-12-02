import { style } from '@vanilla-extract/css'
import { codeTypography } from '~/styles/codeBlock'
import {
  codeSurface,
  pierreHostVars,
  plainCodeContent,
  plainCodeLine,
  plainCodeLineNumber,
} from '../syntaxTokenColors.css'

// Diff container hosting Pierre `<diffs-container>` (or plain/premeasure fallback).
// Publishes Warm Precision typography and opaque `--lm-diffs-bg-*` tokens so
// `PIERRE_DIFF_UNSAFE_CSS` (`~/lib/pierreUnsafeCss.ts`) paints exact
// `--code-diff-tint` surfaces without Pierre's double-mix or two-tone gutter seams.
export const diffContainer = style({
  ...codeTypography,
  position: 'relative',
  overflow: 'auto',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  marginTop: 'var(--space-1)',
  vars: {
    ...pierreHostVars,
    '--diffs-addition-color-override': 'var(--success)',
    '--diffs-deletion-color-override': 'var(--danger)',
    '--diffs-bg-separator-override': 'var(--code-card)',
    '--diffs-bg-buffer-override': 'var(--code-border)',
    '--lm-diffs-bg-addition': 'color-mix(in srgb, var(--success) var(--code-diff-tint), var(--code-background))',
    '--lm-diffs-bg-deletion': 'color-mix(in srgb, var(--danger) var(--code-diff-tint), var(--code-background))',
    '--diffs-bg-addition-emphasis-override': 'color-mix(in srgb, var(--success) var(--code-diff-tint-word), transparent)',
    '--diffs-bg-deletion-emphasis-override': 'color-mix(in srgb, var(--danger) var(--code-diff-tint-word), transparent)',
  },
})

// Shadow DOM host: paints the syntax surface palette; Pierre owns token styles
// inside `<diffs-container>.shadowRoot`.
codeSurface(diffContainer, 'page', [])

// Minimal plain/premeasure fallback row classes rendered before WASM is ready,
// when WASM is unavailable, or in hidden chat premeasureMode.
export const diffPlainLine = style(plainCodeLine)

export const diffPlainSplitRow = style({
  display: 'grid',
  gridTemplateColumns: 'minmax(0, 1fr) minmax(0, 1fr)',
})

export const diffPlainEmpty = style({
  backgroundColor: 'var(--code-border)',
})

export const diffPlainSeparator = style({
  padding: 'var(--space-1) var(--space-2)',
  backgroundColor: 'var(--code-card)',
  color: 'var(--code-muted-foreground)',
  userSelect: 'none',
})

export const diffPlainAdded = style({
  backgroundColor: 'var(--lm-diffs-bg-addition)',
})

export const diffPlainRemoved = style({
  backgroundColor: 'var(--lm-diffs-bg-deletion)',
})

export const diffPlainLineNumber = style({
  ...plainCodeLineNumber,
  color: 'var(--code-muted-foreground)',
})

export const diffPlainContent = style(plainCodeContent)

// Notice above a diff rendered as a whole replacement (`ComputedDiff.wholeReplacement`).
export const diffReplacementNotice = style({
  marginTop: 'var(--space-1)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

// Notice below a diff truncated by `DIFF_DRAWN_LINE_LIMIT` or a file-viewer stop.
export const diffTruncationNotice = style({
  padding: 'var(--space-1) var(--space-2)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  backgroundColor: 'var(--background)',
  borderTop: '1px dashed var(--border)',
})
