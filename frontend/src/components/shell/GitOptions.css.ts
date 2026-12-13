import { style } from '@vanilla-extract/css'
import { compactControlHeight } from '~/components/common/CompactControl.css'
import { overlineProperties } from '~/styles/shared.css'

export const card = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  padding: 'var(--space-2) var(--space-3)',
  minWidth: 0,
})

export const inline = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const header = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
  minWidth: 0,
})

export const headerIdentity = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
  minWidth: 0,
})

export const title = style({
  ...overlineProperties,
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

export const branchBadge = style({
  display: 'inline-flex',
  alignItems: 'center',
  fontSize: 'var(--text-8)',
  fontFamily: 'var(--font-mono)',
  color: 'var(--foreground)',
  backgroundColor: 'var(--secondary)',
  borderRadius: 'var(--radius-small)',
  padding: '1px var(--space-2)',
  lineHeight: 1.4,
  maxWidth: '100%',
  overflowWrap: 'anywhere',
  selectors: {
    '&[data-detached="true"]': {
      color: 'var(--warning)',
      backgroundColor: 'color-mix(in oklab, var(--warning) 12%, var(--background))',
    },
  },
})

export const modeMenu = style({
  minWidth: '210px',
})

export const modeTrigger = style({
  'display': 'inline-flex',
  'alignItems': 'center',
  'justifyContent': 'space-between',
  'gap': 'var(--space-2)',
  'minHeight': compactControlHeight,
  'padding': 'var(--space-1) var(--space-2)',
  'margin': 0,
  'fontSize': 'var(--text-8)',
  'fontWeight': 'var(--font-medium)',
  'lineHeight': 1.4,
  'color': 'var(--foreground)',
  'backgroundColor': 'var(--background)',
  'border': '1px solid var(--border)',
  'borderRadius': 'var(--radius-medium)',
  'cursor': 'pointer',
  'maxWidth': '100%',
  'transition': 'border-color var(--transition-fast), background-color var(--transition-fast)',
  ':hover': {
    borderColor: 'var(--muted-foreground)',
  },
  ':focus-visible': {
    outline: '2px solid var(--ring)',
    outlineOffset: '2px',
  },
  'selectors': {
    '&[data-customized="true"]': {
      borderColor: 'var(--primary)',
      backgroundColor: 'color-mix(in oklab, var(--primary) 10%, var(--background))',
    },
  },
})

export const modeTriggerLabel = style({
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const subContent = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  paddingTop: 'var(--space-2)',
  borderTop: '1px solid var(--border)',
  minWidth: 0,
})

export const subContentInline = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const branchFieldsGrid = style({
  display: 'grid',
  gridTemplateColumns: 'repeat(auto-fit, minmax(200px, 1fr))',
  gap: 'var(--space-2)',
  alignItems: 'start',
  minWidth: 0,
})

export const loaderCard = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  padding: 'var(--space-2) var(--space-3)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  margin: 0,
})

export const loaderInline = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  margin: 0,
})

export const errorCard = style({
  backgroundColor: 'color-mix(in oklab, var(--danger) 8%, var(--card))',
  border: '1px solid color-mix(in oklab, var(--danger) 30%, var(--border))',
  borderRadius: 'var(--radius-large)',
  padding: 'var(--space-2) var(--space-3)',
  fontSize: 'var(--text-8)',
  color: 'var(--danger)',
  margin: 0,
})

export const errorInline = style({
  fontSize: 'var(--text-8)',
  color: 'var(--danger)',
  margin: 0,
})
