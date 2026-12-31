import { style } from '@vanilla-extract/css'

export const panelRoot = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
})

export const introText = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})

export const workerCard = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  padding: 'var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
})

export const workerHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
})

export const workerName = style({
  fontSize: 'var(--text-6)',
  fontWeight: 600,
  color: 'var(--foreground)',
})

export const statusBadge = style({
  display: 'inline-flex',
  alignItems: 'center',
  padding: '2px 8px',
  borderRadius: 'var(--radius-full)',
  fontSize: 'var(--text-8)',
  fontWeight: 500,
  backgroundColor: 'var(--secondary)',
  color: 'var(--muted-foreground)',
})

export const statusBadgeReady = style({
  backgroundColor: 'color-mix(in oklab, var(--success) 16%, transparent)',
  color: 'var(--success)',
})

export const summaryGrid = style({
  display: 'grid',
  gridTemplateColumns: 'repeat(auto-fit, minmax(200px, 1fr))',
  gap: 'var(--space-2)',
})

export const statBox = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '4px',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--background)',
})

export const statLabel = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const statValue = style({
  fontSize: 'var(--text-7)',
  fontWeight: 600,
  color: 'var(--foreground)',
  fontVariantNumeric: 'tabular-nums',
})

export const quotaRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const quotaLabel = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const quotaInput = style({
  width: '84px',
  height: '28px',
  padding: '0 var(--space-2)',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--background)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-7)',
  fontVariantNumeric: 'tabular-nums',
})

export const divider = style({
  height: '1px',
  width: '100%',
  backgroundColor: 'var(--border)',
})

export const rootsSection = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const sectionTitle = style({
  fontSize: 'var(--text-7)',
  fontWeight: 500,
  color: 'var(--foreground)',
})

export const rootRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--background)',
})

export const rootPath = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const actionsRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'flex-end',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const actionError = style({
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'color-mix(in oklab, var(--danger) 14%, transparent)',
  color: 'var(--danger)',
  fontSize: 'var(--text-8)',
})
