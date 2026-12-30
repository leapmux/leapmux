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

/** Two-button segmented Tree View / Flat List toggle in the Files section header. */
export const segmentedToggle = style({
  display: 'inline-flex',
  alignItems: 'center',
  backgroundColor: 'var(--muted)',
  padding: '2px',
  borderRadius: 'var(--radius-medium)',
  gap: '1px',
  flexShrink: 0,
})

export const segmentedButton = style({
  all: 'unset',
  boxSizing: 'border-box',
  width: '22px',
  height: '20px',
  borderRadius: 'var(--radius-small)',
  color: 'var(--muted-foreground)',
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  cursor: 'pointer',
  transition: 'color 0.1s, background-color 0.1s',
  selectors: {
    '&:hover': {
      color: 'var(--foreground)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-1px',
    },
  },
})

export const segmentedButtonActive = style({
  backgroundColor: 'var(--background)',
  color: 'var(--foreground)',
  boxShadow: 'var(--shadow-small)',
})

/** Inline search field directly below the filter tabs. */
export const searchWrap = style({
  padding: 'var(--space-1) var(--space-2)',
  borderBottom: '1px solid var(--border)',
  flexShrink: 0,
})

export const searchBox = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  height: '26px',
  paddingInline: 'var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--input)',
  backgroundColor: 'var(--background)',
  fontSize: 'var(--text-8)',
  selectors: {
    '&:focus-within': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-1px',
    },
  },
})

export const searchIcon = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const searchInput = style({
  all: 'unset',
  flex: 1,
  minWidth: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  selectors: {
    '&::placeholder': {
      color: 'var(--muted-foreground)',
    },
  },
})

export const searchCount = style({
  fontSize: 'var(--text-section-header)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
  whiteSpace: 'nowrap',
  flexShrink: 0,
})

export const searchClear = style({
  all: 'unset',
  boxSizing: 'border-box',
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  width: '16px',
  height: '16px',
  borderRadius: 'var(--radius-small)',
  color: 'var(--muted-foreground)',
  cursor: 'pointer',
  flexShrink: 0,
  selectors: {
    '&:hover': {
      color: 'var(--foreground)',
      backgroundColor: 'var(--hover-veil)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '0px',
    },
  },
})

/** Compact inline All · Staged · Unstaged sub-filter inside Changes. */
export const subFilterBar = style({
  padding: 'var(--space-1) var(--space-2) 0',
  flexShrink: 0,
})

/** Highlighted search match span inside tree and flat-list labels. */
export const searchMatch = style({
  backgroundColor: 'var(--primary-subtle)',
  color: 'var(--primary)',
  fontWeight: 'var(--font-semibold)',
  borderRadius: 'var(--radius-small)',
})

/** Notice shown below truncated search results on the All tab. */
export const searchNotice = style({
  padding: 'var(--space-1) var(--space-3)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})
