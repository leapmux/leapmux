import { globalStyle, style } from '@vanilla-extract/css'
import { clippedText } from '~/styles/shared.css'
import { iconSize, sidebarActionRight, sidebarRowInsetRight, sidebarRowSurface } from '~/styles/tokens'
import { sidebarActions, sidebarActionsSticky } from './sidebarActions.css'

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

// Only the group takes the spare width. Separate auto margins would split
// the space between badges, or between a badge and the row controls.
export const rowBadges = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  marginLeft: 'auto',
  selectors: {
    '&:empty': { display: 'none' },
  },
})

// When the empty badge group disappears, the grip takes its auto margin.
globalStyle(`${rowBadges}:empty + [data-drag-handle]`, { marginLeft: 'auto' })

globalStyle(`${node} > .badge`, { marginLeft: 'auto' })
globalStyle(`${node} > :is(.badge, ${rowBadges}:not(:empty)) + ${sidebarActions}`, { marginLeft: 0 })

// Wraps a row's label + diff-stats badge so a single Tooltip target covers
// both. Clip the label without creating another scroll container. The badge
// and the menu both stick to the right edge of the file tree.
export const labelWithStats = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flex: '0 1 auto',
  minWidth: 0,
  overflow: 'clip',
  selectors: {
    '&:has(> .badge)': { flexGrow: 1 },
  },
})

globalStyle(`${rowBadges} > .badge`, { marginLeft: 0 })
globalStyle(`${labelWithStats} > .badge`, { marginLeft: 'auto' })

// The sticky menu stays in the flex row even when hidden. Overlap its
// button and the gap so the badge and button share the same right edge.
globalStyle(`${node} ${labelWithStats} > .badge`, {
  position: 'sticky',
  right: sidebarActionRight,
})

globalStyle(`${node}:has(${labelWithStats} > .badge) > ${sidebarActionsSticky}`, {
  'marginLeft': 'calc(-1 * var(--space-1))',
  '@media': {
    '(pointer: fine)': { marginLeft: `calc(-1 * (${iconSize.container.md} + var(--space-1)))` },
  },
})

export const labelWithStatsText = style([
  clippedText,
  {
    flex: '0 1 auto',
  },
])
