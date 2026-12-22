import { style } from '@vanilla-extract/css'

// Agent Launcher Headroom Badge
export const launcherBadge = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  fontSize: '10px',
  fontWeight: 'var(--font-semibold)',
  lineHeight: 1.25,
  padding: '1px 6px',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--secondary)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
  whiteSpace: 'nowrap',
})

export const launcherBadgeWarn = style({
  backgroundColor: 'var(--lm-warning-subtle)',
  color: 'var(--warning-text)',
})

export const launcherBadgeDanger = style({
  backgroundColor: 'var(--lm-danger-subtle)',
  color: 'var(--danger-text)',
})

export const launcherBadgeStale = style({
  opacity: 0.72,
})

export const launcherContextChip = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-section-header)',
  fontWeight: 'var(--font-medium)',
  lineHeight: 1.25,
  padding: '2px var(--space-2)',
  borderRadius: 'var(--radius-full)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--faint)',
  color: 'var(--foreground)',
  fontVariantNumeric: 'tabular-nums',
  whiteSpace: 'nowrap',
})

export const launcherContextChipWarn = style({
  backgroundColor: 'var(--lm-warning-subtle)',
  borderColor: 'var(--warning)',
  color: 'var(--warning-text)',
})

export const launcherContextChipDanger = style({
  backgroundColor: 'var(--lm-danger-subtle)',
  borderColor: 'var(--danger)',
  color: 'var(--danger-text)',
})
