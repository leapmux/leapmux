import { style } from '@vanilla-extract/css'
import { headerHeightPx } from '~/styles/tokens'

const titlebarCenterOffset = `${headerHeightPx / 2}px`
const opticalCenterOffset = `calc(${titlebarCenterOffset} + 8px)`

export const container = style({
  '--container-gap': '2rem',
  'boxSizing': 'border-box',
  'display': 'flex',
  'flexDirection': 'column',
  'alignItems': 'center',
  'justifyContent': 'center',
  'minHeight': '100%',
  'maxWidth': '720px',
  'margin': '0 auto',
  'paddingBlock': `calc(2rem - ${opticalCenterOffset}) calc(2rem + ${opticalCenterOffset})`,
  'paddingInline': '2rem',
  'gap': 'var(--container-gap)',
  'transition': 'opacity var(--transition)',
} as any)

export const header = style({
  textAlign: 'center',
})

export const title = style({
  fontSize: '1.75rem',
  fontWeight: 'var(--font-bold)',
  marginBottom: '0.25rem',
})

export const subtitle = style({
  color: 'var(--muted-foreground)',
  fontSize: '0.9rem',
})

export const modeCards = style({
  display: 'grid',
  gridTemplateColumns: '1fr 1fr',
  gap: '1rem',
  width: '100%',
  maxWidth: '640px',
})

export const modeCard = style({
  'background': 'var(--card)',
  'border': '1px solid var(--border)',
  'borderRadius': 'var(--radius-large)',
  'padding': '1.5rem',
  'cursor': 'pointer',
  'transition': 'border-color var(--transition-fast), background-color var(--transition-fast), box-shadow var(--transition-fast)',
  'display': 'flex',
  'flexDirection': 'column',
  'gap': '0.75rem',
  'textAlign': 'left',
  'minWidth': 0,
  'whiteSpace': 'normal',
  'color': 'var(--card-foreground)',
  ':hover': {
    borderColor: 'var(--muted-foreground)',
  },
})

export const modeCardSelected = style({
  'borderColor': 'var(--primary)',
  'backgroundColor': 'var(--accent)',
  'boxShadow': '0 0 0 1px var(--primary)',
  ':hover': {
    borderColor: 'var(--primary)',
  },
})

export const modeHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'flex-start',
  gap: '0.5rem',
})

export const modeIcon = style({
  display: 'inline-flex',
  alignItems: 'center',
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const modeTitle = style({
  fontSize: '1rem',
  fontWeight: 'var(--font-bold)',
  margin: 0,
})

export const modeDescription = style({
  fontSize: '0.8rem',
  color: 'var(--muted-foreground)',
  lineHeight: 1.5,
})

// Collapsible section — animated height via grid 0fr → 1fr
export const collapsible = style({
  display: 'grid',
  gridTemplateRows: '0fr',
  transition: 'grid-template-rows 0.3s ease, margin-top 0.3s ease',
  width: '100%',
  maxWidth: '640px',
  marginTop: 'calc(-1 * var(--container-gap))',
})

export const collapsibleVisible = style({
  gridTemplateRows: '1fr',
  marginTop: 0,
})

export const collapsibleInner = style({
  overflow: 'hidden',
  minHeight: 0,
})

export const label = style({
  display: 'block',
  fontSize: '0.85rem',
  fontWeight: 'var(--font-normal)',
  marginBottom: '0.4rem',
})

export const input = style({
  width: '100%',
  marginTop: 0,
  padding: '0.6rem 0.75rem',
  fontSize: '0.9rem',
})

export const connectSection = style({
  width: '100%',
  maxWidth: '640px',
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  gap: '0.75rem',
})

export const connectBtn = style({
  width: '100%',
  padding: '0.7rem 1.5rem',
  fontSize: '0.95rem',
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  gap: 'var(--space-2)',
})

export const errorText = style({
  color: 'var(--danger-text)',
  fontSize: '0.85rem',
  textAlign: 'center',
  wordBreak: 'break-word',
})

export const logFile = style({
  display: 'flex',
  justifyContent: 'center',
  marginTop: 'var(--space-3)',
  fontSize: 'var(--text-7)',
})

export const fdaCard = style({
  background: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  padding: '1.25rem',
  display: 'flex',
  flexDirection: 'column',
  gap: '0.75rem',
})

export const fdaHeader = style({
  display: 'flex',
  alignItems: 'center',
  gap: '0.5rem',
})

export const fdaIcon = style({
  display: 'inline-flex',
  alignItems: 'center',
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const fdaTitle = style({
  fontSize: '0.95rem',
  fontWeight: 'var(--font-bold)',
})

export const fdaBody = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: '0.75rem',
})

export const fdaText = style({
  flex: 1,
  fontSize: '0.8rem',
  color: 'var(--muted-foreground)',
  lineHeight: 1.5,
})

export const fdaButton = style({
  flexShrink: 0,
  padding: '0.5rem 1rem',
  fontSize: '0.85rem',
  whiteSpace: 'nowrap',
})

export const versionText = style({
  color: 'var(--muted-foreground)',
  fontSize: '0.75rem',
})
