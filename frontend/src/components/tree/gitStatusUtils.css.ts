import { style } from '@vanilla-extract/css'
import { flatListItem } from './FilesSection.css'
import { node } from './sharedTree.css'

export const diffStats = style({
  fontSize: 'var(--text-8)',
  marginTop: '1px',
  color: 'var(--muted-foreground)',
  marginLeft: 'var(--space-1)',
  fontVariantNumeric: 'tabular-nums',
  flexShrink: 0,
  whiteSpace: 'nowrap',
})

export const diffStatsAdded = style({
  color: 'var(--success-text)',
  selectors: {
    [`:is(${node}, ${flatListItem}) &`]: { color: 'var(--sidebar-added)' },
  },
})

export const diffStatsDeleted = style({
  color: 'var(--danger-text)',
  selectors: {
    [`:is(${node}, ${flatListItem}) &`]: { color: 'var(--sidebar-deleted)' },
  },
})

export const diffStatsUntracked = style({
  color: 'var(--warning-text)',
  selectors: {
    [`:is(${node}, ${flatListItem}) &`]: { color: 'var(--sidebar-untracked)' },
  },
})

export const viewedIcon = style({
  color: 'var(--success-text)',
  flexShrink: 0,
})
