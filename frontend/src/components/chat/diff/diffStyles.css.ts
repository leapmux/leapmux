import { style } from '@vanilla-extract/css'
import { codeTypography } from '~/styles/codeBlock'
import {
  codeSurface,
  pierreHostVars,
  pierrePrePaintHost,
  plainCodeContentCell,
  plainCodeExpandLine,
  plainCodeGrid,
  plainCodeGutterCell,
  plainCodeGutterNumber,
  plainCodeRow,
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

// Plain/premeasure fallback grid classes matching Pierre `FileDiff`
// (`overflow: 'wrap'`, `diffIndicators: 'bars'`, `hunkSeparators: 'line-info'`)
// so dimensions and text positions never drift when upgrading to Pierre.
export const diffPlainUnifiedGrid = style(plainCodeGrid)

export const diffPlainSplitGrid = style({
  display: 'grid',
  gridTemplateColumns: 'repeat(2, minmax(min-content, max-content) 1fr)',
  paddingBlock: 'var(--space-1)',
  tabSize: 'var(--diffs-tab-size, 2)',
})

export const diffPlainRow = style(plainCodeRow)

export const diffPlainGutter = style(plainCodeGutterCell)

// Mirrors Pierre `[data-disable-line-numbers] [data-column-number]`: retains the
// 4px change-bar slot and 2px right gap so code text starts at the exact same x.
export const diffPlainGutterHidden = style({
  boxSizing: 'content-box',
  position: 'relative',
  minWidth: '4px',
  minHeight: '1lh',
  padding: 0,
  borderRight: '2px solid var(--code-background)',
  backgroundColor: 'var(--code-background)',
  userSelect: 'none',
})

export const diffPlainGutterNumber = style(plainCodeGutterNumber)

// Mirrors Pierre `[data-additions] [data-gutter]` 1px left center-divider border.
export const diffPlainGutterRightSide = style({
  borderLeft: '1px solid var(--code-background)',
})

// Mirrors Pierre `[data-gutter-buffer]` for empty split sides and `noEOFCR` rows.
export const diffPlainGutterBuffer = style({
  boxSizing: 'content-box',
  position: 'relative',
  paddingLeft: '2ch',
  paddingRight: '1ch',
  borderRight: '2px solid var(--code-background)',
  minHeight: '1lh',
  userSelect: 'none',
  backgroundColor: 'var(--code-background)',
  selectors: {
    '&::before': {
      content: '""',
      display: 'block',
      minWidth: 'var(--diffs-min-number-column-width, 3ch)',
    },
  },
})

export const diffPlainGutterAdded = style({
  backgroundColor: 'var(--lm-diffs-bg-addition)',
  color: 'var(--success)',
  selectors: {
    '&::before': {
      content: '""',
      position: 'absolute',
      top: 0,
      left: 0,
      width: '4px',
      height: '100%',
      display: 'block',
      backgroundColor: 'var(--success)',
      userSelect: 'none',
    },
  },
})

export const diffPlainGutterRemoved = style({
  backgroundColor: 'var(--lm-diffs-bg-deletion)',
  color: 'var(--danger)',
  selectors: {
    '&::before': {
      content: '""',
      position: 'absolute',
      top: 0,
      left: 0,
      width: '4px',
      height: '100%',
      display: 'block',
      backgroundImage: 'linear-gradient(0deg, var(--lm-diffs-bg-deletion) 50%, var(--danger) 50%)',
      backgroundRepeat: 'repeat',
      backgroundSize: '2px 2px',
      userSelect: 'none',
    },
  },
})

export const diffPlainContent = style(plainCodeContentCell)

// Mirrors Pierre `[data-deletions] [data-content]` 1px right center-divider border.
export const diffPlainContentLeftSide = style({
  borderRight: '1px solid var(--code-background)',
})

export const diffPlainAdded = style({
  backgroundColor: 'var(--lm-diffs-bg-addition)',
})

export const diffPlainRemoved = style({
  backgroundColor: 'var(--lm-diffs-bg-deletion)',
})

// Mirrors Pierre `[data-content-buffer]` hatched empty half in split diffs.
export const diffPlainContentBuffer = style({
  minHeight: '1lh',
  minWidth: 0,
  userSelect: 'none',
  backgroundColor: 'var(--code-background)',
  backgroundPosition: '5px 0',
  backgroundSize: '8px 8px',
  backgroundOrigin: 'border-box',
  backgroundImage: 'repeating-linear-gradient(-45deg, transparent, transparent calc(3px * 1.414), var(--code-border) calc(3px * 1.414), var(--code-border) calc(4px * 1.414))',
})

// Mirrors Pierre `[data-no-newline]` row geometry and muted label.
export const diffPlainNoNewline = style({
  position: 'relative',
  minWidth: 0,
  paddingInline: '1ch',
  userSelect: 'none',
  backgroundColor: 'var(--code-background)',
})

export const diffPlainNoNewlineText = style({
  opacity: 0.6,
})

// Mirrors Pierre `[data-separator="line-info"]` height (32px content-box) and
// block margins (var(--space-1), zeroed at first/last edges).
export const diffPlainSeparator = style({
  gridColumn: '1 / -1',
  boxSizing: 'content-box',
  height: '32px',
  marginBlock: 'var(--space-1)',
  paddingInline: 'var(--space-2)',
  fontFamily: 'var(--font-sans)',
  userSelect: 'none',
  display: 'flex',
  alignItems: 'center',
  overflow: 'hidden',
  selectors: {
    '&[data-separator-first]': {
      marginTop: 0,
    },
    '&[data-separator-last]': {
      marginBottom: 0,
    },
  },
})

export const diffPlainSeparatorPill = style({
  flex: '1 1 auto',
  minWidth: 0,
  height: '100%',
  display: 'flex',
  alignItems: 'center',
  padding: '0 1ch',
  borderRadius: '6px',
  backgroundColor: 'var(--code-card)',
  color: 'var(--code-muted-foreground)',
  whiteSpace: 'nowrap',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
})

export const diffPlainExpandLine = style(plainCodeExpandLine)

export const diffPrePaintHost = style(pierrePrePaintHost)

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
