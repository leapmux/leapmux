import { style } from '@vanilla-extract/css'

export const dockedContainer = style({
  display: 'flex',
  flexDirection: 'row',
  height: '100%',
  minHeight: 0,
  flexShrink: 0,
  backgroundColor: 'var(--card)',
})

export const resizeHandle = style({
  width: '4px',
  cursor: 'col-resize',
  backgroundColor: 'var(--border)',
  flexShrink: 0,
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--primary)',
    },
  },
})

export const dockedInner = style({
  display: 'flex',
  flexDirection: 'column',
  flex: '1 1 auto',
  minWidth: 0,
  minHeight: 0,
})

export const dockedHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  backgroundColor: 'var(--card)',
  flexShrink: 0,
})

export const dockedTitleGroup = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontWeight: 600,
  fontSize: 'var(--text-7)',
})

export const windowLocalBadge = style({
  padding: '1px 6px',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--secondary)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  fontWeight: 500,
})

export const dockedHeaderActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
})

export const dockedDivider = style({
  height: '1px',
  width: '100%',
  backgroundColor: 'var(--border)',
  flexShrink: 0,
})
