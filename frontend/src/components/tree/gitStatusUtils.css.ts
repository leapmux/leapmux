import { style } from '@vanilla-extract/css'
import { flatListItem } from './FilesSection.css'
import { node } from './sharedTree.css'

export const diffStats = style({
  fontSize: 'var(--text-8)',
  marginTop: '1px',
  color: 'var(--muted-foreground)',
  marginLeft: 'var(--space-1)',
  paddingRight: 'var(--space-1)',
  flexShrink: 0,
  whiteSpace: 'nowrap',
})

export const diffStatsAdded = style({
  color: 'var(--success)',
  selectors: {
    [`:is(${node}, ${flatListItem}) &`]: { color: 'var(--sidebar-added)' },
  },
})

export const diffStatsDeleted = style({
  color: 'var(--danger)',
  selectors: {
    [`:is(${node}, ${flatListItem}) &`]: { color: 'var(--sidebar-deleted)' },
  },
})

export const diffStatsUntracked = style({
  color: 'var(--warning)',
  selectors: {
    [`:is(${node}, ${flatListItem}) &`]: { color: 'var(--sidebar-untracked)' },
  },
})
