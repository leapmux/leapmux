import { style } from '@vanilla-extract/css'

export const sectionMeta = style({
  display: 'inline-flex',
  alignItems: 'center',
  alignSelf: 'flex-start',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--muted-foreground)',
  backgroundColor: 'var(--secondary)',
  borderRadius: 'var(--radius-small)',
  padding: '2px var(--space-2)',
  lineHeight: 1.4,
})

/** Borderless fieldset used strictly for native `disabled` inheritance. */
export const fieldset = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  border: 0,
  padding: 0,
  margin: 0,
  minWidth: 0,
})

export const helperText = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  lineHeight: 1.4,
})

export const repoSection = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  paddingTop: 'var(--space-3)',
  borderTop: '1px solid var(--border)',
  minWidth: 0,
})

export const repoPath = style({
  display: 'flex',
  alignItems: 'baseline',
  gap: 'var(--space-1)',
  minWidth: 0,
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  lineHeight: 1.4,
})

export const repoWorker = style({
  flexShrink: 0,
  whiteSpace: 'nowrap',
  color: 'var(--muted-foreground)',
})

export const pinToggle = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  margin: 0,
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
  cursor: 'pointer',
})

export const pinCheckbox = style({
  margin: 0,
  flexShrink: 0,
})

export const abandonNotice = style({
  margin: 0,
  padding: 'var(--space-2) var(--space-3)',
  fontSize: 'var(--text-7)',
  lineHeight: 1.45,
  color: 'var(--warning-text)',
  backgroundColor: 'color-mix(in oklab, var(--warning) 8%, var(--card))',
  border: '1px solid var(--border)',
  borderInlineStart: '3px solid var(--warning)',
  borderRadius: 'var(--radius-medium)',
})
