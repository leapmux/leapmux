import { style } from '@vanilla-extract/css'
import { clippedText } from '~/styles/shared.css'

export const pickCard = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  margin: 'var(--space-2) 0',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  background: 'var(--card)',
  fontSize: 'var(--text-7)',
})

export const pickCardHeader = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
})

export const pickElementBadge = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
  minWidth: 0,
  maxWidth: '100%',
  overflow: 'hidden',
  whiteSpace: 'nowrap',
})

export const pickElementLabel = clippedText

export const pickRefChip = style({
  display: 'inline-flex',
  alignItems: 'center',
  padding: '1px 6px',
  borderRadius: 'var(--radius-small)',
  background: 'var(--muted)',
  color: 'var(--muted-foreground)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  flexShrink: 0,
})

export const pickUrlPill = style([
  clippedText,
  {
    color: 'var(--muted-foreground)',
    fontFamily: 'var(--font-mono)',
    fontSize: 'var(--text-8)',
    flex: '1 1 120px',
  },
])

export const pickActions = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  marginLeft: 'auto',
  flexShrink: 0,
})

export const pickActionButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  background: 'var(--background)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-8)',
  lineHeight: 'var(--leading-normal)',
  cursor: 'pointer',
  selectors: {
    '&:hover:not(:disabled)': {
      background: 'var(--accent)',
    },
    '&:disabled': {
      opacity: 0.6,
      cursor: 'default',
    },
  },
})

export const pickSourceRow = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const pickSourceLink = style({
  appearance: 'none',
  border: 'none',
  background: 'transparent',
  padding: 0,
  margin: 0,
  fontFamily: 'var(--font-mono)',
  fontSize: 'inherit',
  color: 'var(--primary)',
  textDecoration: 'underline',
  textUnderlineOffset: '2px',
  cursor: 'pointer',
  textAlign: 'left',
})

export const pickSourceText = style({
  fontFamily: 'var(--font-mono)',
  color: 'var(--foreground)',
})

export const pickErrorBadge = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  color: 'var(--danger-text)',
})

export const pickDetails = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const pickDetailsSummary = style({
  cursor: 'pointer',
  userSelect: 'none',
  color: 'var(--muted-foreground)',
})

export const pickDetailsBody = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  marginTop: 'var(--space-2)',
})

export const pickMetaList = style({
  display: 'grid',
  gridTemplateColumns: 'auto 1fr',
  gap: '2px var(--space-2)',
  margin: 0,
})

export const pickMetaTerm = style({
  fontWeight: 'var(--font-semibold)',
  color: 'var(--muted-foreground)',
})

export const pickMetaDef = style({
  margin: 0,
  fontFamily: 'var(--font-mono)',
  color: 'var(--foreground)',
  wordBreak: 'break-word',
})

export const pickHtmlPre = style({
  margin: 0,
  padding: 'var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--background)',
  border: '1px solid var(--border)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  overflowX: 'auto',
  whiteSpace: 'pre-wrap',
  wordBreak: 'break-word',
  color: 'var(--foreground)',
})
