import { globalStyle, style } from '@vanilla-extract/css'
import { codeTypography, codeWrap } from '~/styles/codeBlock'
import { codeSurface } from '../shikiTokenColors.css'

// Diff container
export const diffContainer = style({
  ...codeTypography,
  position: 'relative',
  overflow: 'auto',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  marginTop: 'var(--space-1)',
})

// The tint strengths come from the CODE surface, per polarity -- see
// ~/styles/diffTint.ts for why one number cannot serve both. `--danger` and
// `--success` are the syntax theme's here, not the app's: `codeSurfaceTheme`
// repoints them on this subtree.
export const diffRemoved = style({
  backgroundColor: 'color-mix(in srgb, var(--danger) var(--code-diff-tint), transparent)',
})

export const diffAdded = style({
  backgroundColor: 'color-mix(in srgb, var(--success) var(--code-diff-tint), transparent)',
})

// Inline character-level highlight within a removed line. It composites ON the
// row above rather than on the surface, so its strength is what it adds, not
// its total.
export const diffRemovedInline = style({
  backgroundColor: 'color-mix(in srgb, var(--danger) var(--code-diff-tint-word), transparent)',
  borderRadius: '2px',
})

// Inline character-level highlight within an added line
export const diffAddedInline = style({
  backgroundColor: 'color-mix(in srgb, var(--success) var(--code-diff-tint-word), transparent)',
  borderRadius: '2px',
})

export const diffLine = style({
  ...codeWrap,
  display: 'flex',
  padding: '0 var(--space-2)',
})

export const diffLineNumber = style({
  display: 'inline-block',
  flexShrink: 0,
  userSelect: 'none',
  width: '4ch',
  textAlign: 'right',
  color: 'var(--faint-foreground)',
  whiteSpace: 'nowrap',
})

// Second line number column in unified diff — separated from the first
export const diffLineNumberNew = style({
  display: 'inline-block',
  flexShrink: 0,
  userSelect: 'none',
  width: '4ch',
  textAlign: 'right',
  color: 'var(--faint-foreground)',
  whiteSpace: 'nowrap',
  marginLeft: 'var(--space-1)',
  marginRight: 'var(--space-1)',
})

export const diffPrefix = style({
  flexShrink: 0,
  userSelect: 'none',
  width: '1.5ch',
  color: 'var(--muted-foreground)',
})

export const diffContent = style({
  flex: 1,
  minWidth: 0,
})

// Shiki dual-theme support for diff token spans (the renderers stamp
// `data-shiki-token` on every syntax fragment; the `--shiki-*` variables come
// from the shared style classes -- see shikiStyleClass).
// Only color is set here (no `bg`); backgroundColor is intentionally omitted so that
// word-diff inline classes (diffRemovedInline, diffAddedInline) are not
// overridden by a higher-specificity global rule.
codeSurface(diffContainer, 'page', [
  { suffix: ' span[data-shiki-token]' },
])

// Split diff container (two columns side by side)
export const diffSplitContainer = style({
  ...codeTypography,
  position: 'relative',
  display: 'grid',
  gridTemplateColumns: '1fr 1fr',
  overflow: 'auto',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  marginTop: 'var(--space-1)',
})

codeSurface(diffSplitContainer, 'page', [
  { suffix: ' span[data-shiki-token]' },
])

// Gap separator row between hunks (shows hidden line count + expand buttons)
export const diffGapSeparator = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  gap: 'var(--space-4)',
  padding: 'var(--space-1) var(--space-2)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  // The syntax theme's own background, not a wash over it: `codeSurfaceTheme`
  // repoints `--background` at the field this surface paints. So the row stays
  // flush with the code it interrupts, and the dashed rules above and below are
  // what mark the break.
  backgroundColor: 'var(--background)',
  userSelect: 'none',
  borderTop: '1px dashed var(--border)',
  borderBottom: '1px dashed var(--border)',
})

// The notice above a diff that removes the whole old text and adds the whole new
// one in place of the changed lines (see ComputedDiff.wholeReplacement)
export const diffReplacementNotice = style({
  marginTop: 'var(--space-1)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

// The notice under a diff that stops early: a chat row draws no line past
// DIFF_DRAWN_LINE_LIMIT, and the file viewer's diff stops where the viewer stops
// reading one of the versions (see VersionDiffView)
export const diffTruncationNotice = style({
  padding: 'var(--space-1) var(--space-2)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  backgroundColor: 'var(--background)',
  borderTop: '1px dashed var(--border)',
})

// Clickable expand button inside the gap separator
export const diffGapExpandButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'calc(var(--space-1) / 2)',
  cursor: 'pointer',
  color: 'var(--muted-foreground)',
  selectors: {
    '&:hover': {
      color: 'var(--foreground)',
    },
  },
})

// Clickable variant of gap separator (small gaps that expand all at once)
export const diffGapSeparatorClickable = style({
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      color: 'var(--foreground)',
    },
  },
})

// Remove top border when gap separator is the first element in the container
export const diffGapSeparatorFirst = style({
  borderTop: 'none',
})

// Remove bottom border when gap separator is the last element in the container
export const diffGapSeparatorLast = style({
  borderBottom: 'none',
})

// Gap separator spanning full width in split view grid
export const diffGapSeparatorSplit = style({
  gridColumn: '1 / -1',
})

// The element that holds the lines of one hunk, or the lines that one side of
// a gap reveals. A diff view mounts its lines into it in slices, so that a
// slice inserts its own lines and leaves the children of the container alone.
// It draws no box: its lines lay out as children of the container, which makes
// them rows of the unified view and cells of the grid of the split view.
export const diffLineGroup = style({
  display: 'contents',
})

// The layout (unified or split) that a diff view shows. It draws no box, so the
// diff lays out as if the view drew its container alone.
export const diffLayoutShown = style({
  display: 'contents',
})

// The layout that a diff view mounts behind the one that it shows, after a
// switch between unified and split: invisible and without height, but laid
// out. Each slice then lays out its own lines, and the swap lays out nothing
// new. `display: none` would leave the layout of every line to the swap, in one
// long task.
export const diffLayoutIncoming = style({
  visibility: 'hidden',
  height: 0,
  overflow: 'hidden',
})

// Collapses the line-number columns where they duplicate information already
// shown in the surrounding tool header.
export const diffHideLineNumbers = style({})

globalStyle(`${diffHideLineNumbers} ${diffLineNumber}, ${diffHideLineNumbers} ${diffLineNumberNew}`, {
  display: 'none',
})
