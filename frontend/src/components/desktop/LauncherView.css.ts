import { style } from '@vanilla-extract/css'

export const container = style({
  '@media': { '(prefers-reduced-motion: reduce)': { transition: 'none' } },
  'boxSizing': 'border-box',
  'display': 'flex',
  'flexDirection': 'column',
  'alignItems': 'center',
  'justifyContent': 'flex-start',
  'minHeight': '100%',
  'maxWidth': '720px',
  'margin': '0 auto',
  'paddingBlock': 'max(var(--space-3), calc(32vh - 152px)) var(--space-3)',
  'paddingInline': '2rem',
  'gap': 'var(--space-4)',
  'transition': 'opacity var(--transition)',
})

export const panel = style({
  width: '100%',
  maxWidth: '640px',
})

export const back = style({
  position: 'absolute',
  insetInlineStart: 0,
  top: 0,
  display: 'inline-flex',
  alignItems: 'center',
  borderColor: 'transparent',
  color: 'var(--muted-foreground)',
})

export const header = style({
  position: 'relative',
  width: '100%',
  maxWidth: '640px',
  textAlign: 'center',
})

export const title = style({
  fontSize: '1.5rem',
  margin: 0,
  fontWeight: 'var(--font-bold)',
  marginBottom: '0.25rem',
})

export const subtitle = style({
  margin: 0,
  color: 'var(--muted-foreground)',
  fontSize: '0.9rem',
})

export const modeCards = style({
  display: 'grid',
  gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 17rem), 1fr))',
  gap: '1rem',
  width: '100%',
  maxWidth: '640px',
})

export const modeCard = style({
  'background': 'var(--card)',
  'border': '1px solid var(--border)',
  'borderRadius': 'var(--radius-large)',
  'padding': 'var(--space-5)',
  'cursor': 'pointer',
  '@media': { '(prefers-reduced-motion: no-preference)': { transition: 'border-color var(--transition-fast)' } },
  'display': 'flex',
  'flexDirection': 'column',
  'justifyContent': 'flex-start',
  'gap': '0.75rem',
  'textAlign': 'left',
  'minWidth': 0,
  'whiteSpace': 'normal',
  'color': 'var(--card-foreground)',
  ':hover': {
    borderColor: 'var(--muted-foreground)',
  },
})

export const modeHeader = style({
  width: '100%',
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'flex-start',
  gap: '0.5rem',
})

export const modeTitle = style({
  flex: 1,
  fontSize: '1rem',
  fontWeight: 'var(--font-bold)',
  margin: 0,
})

export const modeDescription = style({
  fontSize: '0.8rem',
  color: 'var(--muted-foreground)',
  lineHeight: 1.5,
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
  gap: 'var(--space-2)',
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
  width: '100%',
  maxWidth: '640px',
  boxSizing: 'border-box',
  color: 'var(--danger-text)',
  fontSize: '0.85rem',
  textAlign: 'center',
  wordBreak: 'break-word',
})

export const alreadyRunningAlert = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'stretch',
  gap: 'var(--space-3)',
  textAlign: 'left',
})

export const alreadyRunningMessage = style({
  margin: 0,
  lineHeight: 1.5,
})

export const logFile = style({
  width: '100%',
  maxWidth: '640px',
  boxSizing: 'border-box',
  fontSize: 'var(--text-7)',
})

export const fdaCard = style({
  background: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  padding: 'var(--space-4) var(--space-5)',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const fdaHeader = style({
  minHeight: 'var(--space-8)',
  flexWrap: 'wrap',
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
  margin: 0,
  fontSize: '0.95rem',
  fontWeight: 'var(--font-bold)',
})

export const permission = style({
  display: 'grid',
  gap: 'var(--space-2)',
  borderTop: '1px solid var(--border)',
  paddingTop: 'var(--space-3)',
  fontSize: 'var(--text-chrome)',
})

export const toggle = style({ display: 'flex', alignItems: 'center', marginInlineStart: 'auto' })

export const granted = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  color: 'var(--success-text)',
  marginInlineStart: 'auto',
  fontSize: 'var(--text-chrome)',
})

export const hint = style({ margin: 'var(--space-3) 0 0', color: 'var(--muted-foreground)', fontSize: 'var(--text-chrome)' })

export const fdaText = style({
  margin: 0,
  fontSize: '0.8rem',
  color: 'var(--muted-foreground)',
  lineHeight: 1.5,
})

export const fdaSteps = style({
  display: 'grid',
  gap: 'var(--space-2)',
  margin: 0,
  padding: 0,
  color: 'var(--card-foreground)',
  fontSize: '0.8125rem',
  lineHeight: 1.5,
})

export const fdaStep = style({
  position: 'relative',
  paddingInlineStart: 'calc(var(--space-5) + var(--space-2))',
  selectors: {
    '&::marker': { content: '""' },
    '&::before': {
      content: 'counter(list-item)',
      position: 'absolute',
      insetInlineStart: 0,
      top: 0,
      display: 'grid',
      placeItems: 'center',
      width: 'var(--space-5)',
      height: 'var(--space-5)',
      borderRadius: 'var(--radius-full)',
      border: '1px solid var(--border)',
      color: 'var(--muted-foreground)',
      fontSize: '0.6875rem',
    },
  },
})

export const fdaButton = style({
  marginInlineStart: 'auto',
  flexShrink: 0,
  padding: 'var(--space-1) var(--space-3)',
  fontSize: '0.85rem',
  whiteSpace: 'nowrap',
})

export const versionText = style({
  color: 'var(--muted-foreground)',
  fontSize: '0.75rem',
})
