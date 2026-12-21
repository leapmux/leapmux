import { style } from '@vanilla-extract/css'

// Usage Settings custom editors layout helpers
export const settingsEditorStack = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  width: '100%',
  minWidth: 0,
})

export const settingsCard = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-3)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
})

export const settingsRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
})

export const settingsInlineControls = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
})

export const settingsNumberInput = style({
  width: '96px',
  fontVariantNumeric: 'tabular-nums',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  backgroundColor: 'var(--background)',
  border: '1px solid var(--input)',
  borderRadius: 'var(--radius-medium)',
  padding: 'var(--space-1) var(--space-2)',
})

export const settingsConsentGrid = style({
  display: 'grid',
  gridTemplateColumns: 'repeat(auto-fill, minmax(170px, 1fr))',
  gap: 'var(--space-1) var(--space-3)',
  paddingTop: 'var(--space-1)',
})

export const settingsConsentLabel = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  cursor: 'pointer',
  userSelect: 'none',
})

export const settingsOverrideRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  padding: 'var(--space-2)',
  borderRadius: 'var(--radius-pill)',
  backgroundColor: 'var(--background)',
  border: '1px solid var(--border)',
  fontSize: 'var(--text-8)',
})

export const settingsOverrideMeta = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  minWidth: 0,
  flex: 1,
})

export const settingsOverridePattern = style({
  fontFamily: 'var(--font-mono)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
})

export const settingsOverrideRates = style({
  fontSize: 'var(--text-section-header)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
})

export const settingsNote = style({
  fontSize: 'var(--text-section-header)',
  color: 'var(--muted-foreground)',
  margin: 0,
})
