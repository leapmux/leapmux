import { style } from '@vanilla-extract/css'
import { filterTabBarHost } from '~/components/common/FilterTabBar.css'
import { node } from './sharedTree.css'

export const wrapper = style({
  display: 'flex',
  flexDirection: 'column',
  height: '100%',
  overflow: 'hidden',
})

export const toolbar = style({
  display: 'flex',
  alignItems: 'center',
  marginLeft: 'auto',
  gap: '2px',
  flexShrink: 0,
})

// A flex COLUMN, so the tree inside claims the remaining height through its own
// `flex: 1` -- the same way the dialog's `treeContainer` sizes it. Before this,
// the sidebar sized the tree with `height: 100%` and the dialog with `flex: 1`,
// which forced the tree's own class to carry both rules at once.
export const treeContent = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  overflow: 'hidden',
  minHeight: 0,
})

/** The tabs of the filters follow the width of this box. */
export const filterBar = style({
  containerType: 'inline-size',
  containerName: filterTabBarHost,
  flexShrink: 0,
})

export const flatList = style({
  flex: 1,
  overflow: 'auto',
  display: 'flex',
  flexDirection: 'column',
  gap: '1px',
  paddingBlock: 'var(--space-1)',
})

export const flatListItem = style([node, { flexShrink: 0 }])

export const emptyList = style({
  padding: 'var(--space-4)',
  color: 'var(--faint-foreground)',
  fontSize: 'var(--text-7)',
  textAlign: 'center',
})

export const viewedLabel = style({
  color: 'var(--muted-foreground)',
})

/** The base branch and the progress of the review, above the files of a branch. */
export const branchHeader = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'flex-start',
  gap: 'var(--space-1)',
  flexShrink: 0,
  padding: 'var(--space-2) var(--space-3) var(--space-1)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

/** The button of the base branch. A long name ends inside the row, in a sidebar of any width. */
export const baseBranchTrigger = style({
  selectors: {
    // The chip of a menu has a fixed maximum width, which is wider than this row at the default width.
    '&&': {
      maxWidth: '100%',
    },
  },
})

export const branchProgress = style({
  display: 'flex',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  width: '100%',
})

export const baseBranchError = style({
  display: 'block',
  padding: 'var(--space-1) var(--space-2)',
  fontSize: 'var(--text-8)',
})

/**
 * The region the filter tabs control (role=tabpanel).
 *
 * The tree and the flat list own their own sizing, so this only passes the height on. It needs a box
 * nevertheless: an element with `display: contents` cannot take the focus.
 */
export const panel = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minHeight: 0,
  // Oat gives a tab panel a padding.
  padding: 0,
})

export const gitErrorHint = style({
  padding: 'var(--space-2) var(--space-3) var(--space-1)',
  fontSize: 'var(--text-7)',
})
