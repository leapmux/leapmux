import type { StyleRule } from '@vanilla-extract/css'
import { style } from '@vanilla-extract/css'
import { CODE_BLOCK_TINT_PERCENT, opaqueCodeTint } from '~/styles/codePalette'
import {
  pierreHostContainerBase,
  pierreHostVars,
  plainCodeContentBaseRule,
  plainCodeContentCellRule,
  plainCodeGridRule,
  plainCodeGutterBaseRule,
  plainCodeGutterCellRule,
} from '../pierrePlainStyles.css'
import { codeSurface } from '../syntaxTokenColors.css'

// Diff container hosting Pierre `<diffs-container>` (or plain/premeasure fallback).
// Publishes Warm Precision typography and opaque `--lm-diffs-bg-*` tokens so
// `PIERRE_DIFF_UNSAFE_CSS` (`~/lib/pierreUnsafeCss.ts`) paints exact
// `--code-diff-tint` surfaces without Pierre's double-mix or two-tone gutter seams.
export const diffContainer = style({
  ...pierreHostContainerBase,
  'vars': {
    ...pierreHostVars,
    '--diffs-addition-color-override': 'var(--success)',
    '--diffs-deletion-color-override': 'var(--danger)',
    // Pierre paints the fill on both the separator row and its controls.
    '--diffs-bg-separator-override': opaqueCodeTint(CODE_BLOCK_TINT_PERCENT),
    '--diffs-bg-buffer-override': 'var(--code-border)',
    '--lm-diffs-separator-control-width': '32px',
    '--lm-diffs-bg-addition': 'color-mix(in srgb, var(--success) var(--code-diff-tint), var(--code-background))',
    '--lm-diffs-bg-deletion': 'color-mix(in srgb, var(--danger) var(--code-diff-tint), var(--code-background))',
    '--diffs-bg-addition-emphasis-override': 'color-mix(in srgb, var(--success) var(--code-diff-tint-word), transparent)',
    '--diffs-bg-deletion-emphasis-override': 'color-mix(in srgb, var(--danger) var(--code-diff-tint-word), transparent)',
  },
  '@media': {
    '(pointer: fine)': {
      vars: { '--lm-diffs-separator-control-width': '34px' },
    },
  },
})

// Shadow DOM host: paints the syntax surface palette; Pierre owns token styles
// inside `<diffs-container>.shadowRoot`.
codeSurface(diffContainer, 'page', [])

// Plain/premeasure fallback grid classes matching Pierre `FileDiff`
// (`overflow: 'wrap'`, `diffIndicators: 'bars'`, `hunkSeparators: 'line-info'`)
// so dimensions and text positions never drift when upgrading to Pierre.
export const diffPlainSplitGrid = style({
  ...plainCodeGridRule,
  gridTemplateColumns: 'repeat(2, minmax(min-content, max-content) 1fr)',
})

export const diffPlainGutter = style(plainCodeGutterCellRule)

// Shared hidden-number bar-slot base (line numbers disabled). Real code rows use
// `content-box` (4px bar + 2px right border = 6px, matching Pierre `[data-column-number]`),
// while buffer rows use `border-box` (4px total, matching Pierre `[data-gutter-buffer]`).
const hiddenGutterBase: StyleRule = {
  ...plainCodeGutterBaseRule,
  minWidth: '4px',
  minHeight: '1lh',
  paddingLeft: 0,
  paddingRight: 0,
}

export const diffPlainGutterHidden = style(hiddenGutterBase)

export const diffPlainGutterBufferHidden = style({
  ...hiddenGutterBase,
  boxSizing: 'border-box',
})

// Mirrors Pierre `[data-gutter-buffer]` for empty split sides and `noEOFCR` rows.
export const diffPlainGutterBuffer = style({
  ...plainCodeGutterBaseRule,
  paddingLeft: '2ch',
  paddingRight: '1ch',
  minHeight: '1lh',
  selectors: {
    '&::before': {
      content: '""',
      display: 'block',
      minWidth: 'var(--diffs-min-number-column-width, 3ch)',
    },
  },
})

export const diffPlainContent = style(plainCodeContentCellRule)

// Mirrors Pierre `[data-no-newline]` row geometry and muted label. Declared
// before `diffPlainAdded`/`diffPlainRemoved` so tint modifiers win in the cascade,
// and sets `whiteSpace: 'pre'` + `overflow: 'hidden'` to match Pierre's `<pre>` box.
export const diffPlainNoNewline = style({
  ...plainCodeContentBaseRule,
  whiteSpace: 'pre',
  overflow: 'hidden',
  userSelect: 'none',
})

export const diffPlainNoNewlineText = style({
  opacity: 0.6,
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

// Shared `::before` bar geometry for addition and deletion indicator gutters.
const gutterChangeBarBase: StyleRule = {
  content: '""',
  position: 'absolute',
  top: 0,
  left: 0,
  width: '4px',
  height: '100%',
  display: 'block',
  userSelect: 'none',
}

export const diffPlainGutterAdded = style({
  backgroundColor: 'var(--lm-diffs-bg-addition)',
  color: 'var(--success)',
  selectors: {
    '&::before': {
      ...gutterChangeBarBase,
      backgroundColor: 'var(--success)',
    },
  },
})

export const diffPlainGutterRemoved = style({
  backgroundColor: 'var(--lm-diffs-bg-deletion)',
  color: 'var(--danger)',
  selectors: {
    '&::before': {
      ...gutterChangeBarBase,
      backgroundImage: 'linear-gradient(0deg, var(--lm-diffs-bg-deletion) 50%, var(--danger) 50%)',
      backgroundRepeat: 'repeat',
      backgroundSize: '2px 2px',
    },
  },
})

export const diffPlainAdded = style({
  backgroundColor: 'var(--lm-diffs-bg-addition)',
})

export const diffPlainRemoved = style({
  backgroundColor: 'var(--lm-diffs-bg-deletion)',
})

// Mirrors Pierre `[data-additions] [data-gutter]` 1px left center-divider border.
export const diffPlainGutterRightSide = style({
  borderLeft: '1px solid var(--code-background)',
})

// Mirrors Pierre `[data-deletions] [data-content]` 1px right center-divider border.
export const diffPlainContentLeftSide = style({
  borderRight: '1px solid var(--code-background)',
})

// Mirrors Pierre `[data-separator="line-info"]` height (32px content-box) and
// block margins (var(--diffs-gap-block), zeroed at first/last edges).
export const diffPlainSeparator = style({
  gridColumn: '1 / -1',
  boxSizing: 'content-box',
  height: '32px',
  marginBlock: 'var(--diffs-gap-block)',
  paddingInline: 'var(--diffs-gap-inline)',
  fontFamily: 'var(--font-sans)',
  userSelect: 'none',
  display: 'flex',
  alignItems: 'center',
  overflow: 'hidden',
  selectors: {
    '&::before': {
      content: '""',
      boxSizing: 'border-box',
      flex: '0 0 var(--lm-diffs-separator-control-width)',
      alignSelf: 'stretch',
      backgroundColor: 'var(--diffs-bg-separator-override)',
      borderInlineEnd: '2px solid var(--code-background)',
      borderStartStartRadius: 'var(--radius-small)',
      borderEndStartRadius: 'var(--radius-small)',
    },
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
  borderStartEndRadius: 'var(--radius-small)',
  borderEndEndRadius: 'var(--radius-small)',
  backgroundColor: 'var(--diffs-bg-separator-override)',
  color: 'var(--code-muted-foreground)',
  whiteSpace: 'nowrap',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
})

export const diffPlainHeader = style({
  padding: 'var(--space-2) var(--space-3)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-8)',
  fontWeight: 500,
  color: 'var(--code-foreground)',
  borderBottom: '1px solid var(--code-border)',
  overflowWrap: 'anywhere',
})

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
