import { style } from '@vanilla-extract/css'
import { clippedText } from '~/styles/shared.css'
import { iconSize, sidebarActionRight, sidebarRowInsetRight, sidebarRowSurface } from '~/styles/tokens'

export const node = style({
  'position': 'relative',
  'isolation': 'isolate',
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-1)',
  'minWidth': 0,
  'marginInline': `var(--overlay-inset) ${sidebarRowInsetRight}`,
  'padding': `2px ${sidebarActionRight} 2px var(--space-2)`,
  'borderRadius': 'var(--radius-pill)',
  // Every row reserves the height of a row-action button, whether or not it
  // draws one. The row has no height of its own, so the tallest child sets it,
  // and a 24px kebab is taller than the 21px label line box. Without this, a
  // branch group with no branch name, a repo group on an archived workspace and
  // a tab leaf that cannot close all sit 3px shorter than their neighbours, and
  // the sidebar loses its rhythm wherever an action is conditional.
  'minHeight': `calc(${iconSize.container.md} + 4px)`,
  'cursor': 'pointer',
  'fontSize': 'var(--text-chrome)',
  'letterSpacing': 'var(--tracking-chrome)',
  'color': 'var(--sidebar-text)',
  'userSelect': 'none',
  'whiteSpace': 'nowrap',
  '@media': {
    '(hover: hover)': {
      selectors: {
        '&:hover': sidebarRowSurface('var(--sidebar-hover)'),
      },
    },
  },
})

export const nodeSelected = style({
  ...sidebarRowSurface('var(--sidebar-selected)'),
  '@media': {
    '(hover: hover)': {
      selectors: {
        '&:hover': sidebarRowSurface('var(--sidebar-selected-hover)'),
      },
    },
  },
})

export const chevron = style({
  'flexShrink': 0,
  'color': 'var(--sidebar-meta)',
  'transition': 'transform 150ms cubic-bezier(0.4, 0, 0.2, 1)',
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      transition: 'none',
    },
  },
})

export const chevronExpanded = style({
  transform: 'rotate(90deg)',
})

export const chevronPlaceholder = style({
  flexShrink: 0,
  width: '16px',
})

/**
 * How long a directory's children take to open or close. The directory tree
 * unmounts closed children when their close transition ends, and derives from
 * this how long it waits for a `transitionend` that may never come.
 */
export const CHILDREN_TRANSITION_MS = 150

export const childrenWrapper = style({
  'display': 'grid',
  'gridTemplateColumns': 'minmax(0, 1fr)',
  'gridTemplateRows': '0fr',
  'visibility': 'hidden',
  'transition': `grid-template-rows ${CHILDREN_TRANSITION_MS}ms cubic-bezier(0.4, 0, 0.2, 1), visibility ${CHILDREN_TRANSITION_MS}ms`,
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      transition: 'none',
    },
  },
})

export const childrenWrapperExpanded = style({
  'gridTemplateRows': '1fr',
  'visibility': 'visible',
  // Reveal immediately on open so newly expanded rows are visible from frame 0
  // while `grid-template-rows` animates open. Closing inherits `childrenWrapper`'s
  // visibility transition so rows stay visible until the collapse ends.
  'transition': `grid-template-rows ${CHILDREN_TRANSITION_MS}ms cubic-bezier(0.4, 0, 0.2, 1), visibility 0ms`,
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      transition: 'none',
    },
  },
})

export const childrenInner = style({
  overflow: 'clip',
  minHeight: 0,
  minWidth: 0,
})

// Wraps a row's label + diff-stats badge so a single Tooltip target covers
// both. Inner gap matches `node`'s flex gap. `minWidth: 0` + `overflow: hidden`
// lets the label text shrink and ellipsize while keeping the diff-stats badge
// visible beside it.
export const labelWithStats = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flex: '0 1 auto',
  minWidth: 0,
  overflow: 'hidden',
})

export const labelWithStatsText = style([
  clippedText,
  {
    flex: '0 1 auto',
  },
])
