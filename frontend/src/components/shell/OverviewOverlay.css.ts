import { style } from '@vanilla-extract/css'
import { frostedOverlayProperties } from '~/styles/popover.css'
import { overlineProperties } from '~/styles/shared.css'
import { slidePanelTransition } from '~/styles/slidePanel'

export const panel = style({
  ...frostedOverlayProperties,
  position: 'absolute',
  zIndex: 12,
  inset: 'var(--space-3)',
  marginInline: 'auto',
  maxWidth: '960px',
  height: 'fit-content',
  maxHeight: 'calc(100% - var(--space-3) - var(--space-3))',
  minWidth: 0,
  display: 'flex',
  flexDirection: 'column',
  overflow: 'hidden',
  borderRadius: 'var(--radius-large)',
  boxShadow: 'var(--shadow-large)',
  transform: 'translateY(-105%)',
  transition: slidePanelTransition(),
  selectors: {
    '&[data-open="true"]': { transform: 'translateY(0)' },
  },
})

export const header = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-3) var(--space-4)',
  background: 'var(--card)',
})

export const title = style({ margin: 0, fontSize: 'var(--text-5)' })
export const controls = style({ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: 'var(--space-2)' })
export const body = style({ overflowY: 'auto', minHeight: 0, padding: 'var(--space-4)', display: 'grid', alignContent: 'start', gap: 'var(--space-4)' })
export const section = style({ display: 'grid', gap: 'var(--space-2)' })
export const sectionTitle = style({ ...overlineProperties, margin: 0 })
export const subtext = style({ fontSize: 'var(--text-8)', color: 'var(--muted-foreground)', margin: 0, overflowWrap: 'anywhere' })
export const sectionHeader = style({ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 'var(--space-2)' })
export const row = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  minWidth: 0,
  overflowWrap: 'anywhere',
  padding: 'var(--space-2) var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
})

export const rowMain = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  flex: '1 1 16rem',
  minWidth: 0,
})

export const rowHeader = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const rowTitle = style({
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
  lineHeight: 'var(--leading-normal)',
  color: 'var(--foreground)',
  minWidth: 0,
})

export const badge = style({
  display: 'inline-flex',
  alignItems: 'center',
  padding: '1px var(--space-2)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
  lineHeight: 1.4,
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--muted)',
  color: 'var(--muted-foreground)',
  whiteSpace: 'nowrap',
})

export const stats = style({ display: 'grid', gap: 'var(--space-2)', gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 9rem), 1fr))' })
export const stat = style({
  display: 'grid',
  gap: 'var(--space-1)',
  padding: 'var(--space-2) var(--space-3)',
  background: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
})

export const statValue = style({
  fontSize: 'var(--text-6)',
  fontWeight: 'var(--font-semibold)',
  lineHeight: 1.3,
  fontVariantNumeric: 'tabular-nums',
  color: 'var(--foreground)',
})
