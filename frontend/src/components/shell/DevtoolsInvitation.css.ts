import { style } from '@vanilla-extract/css'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { breakpoints } from '~/styles/tokens'

export const banner = style({
  'display': 'grid',
  'gridTemplateColumns': '1fr auto 1fr',
  'alignItems': 'center',
  'gap': 'var(--space-2)',
  'minHeight': '32px',
  'flexShrink': 0,
  'padding': 'var(--space-1) var(--space-3)',
  'color': 'var(--foreground)',
  'background': 'var(--primary-subtle)',
  'borderBlockEnd': '1px solid var(--primary-border)',
  'fontSize': 'var(--text-8)',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      gridTemplateColumns: 'minmax(0, 1fr) auto',
    },
  },
})

export const content = style({
  'gridColumn': 2,
  'display': 'flex',
  'alignItems': 'center',
  'flexWrap': 'wrap',
  'justifyContent': 'center',
  'gap': 'var(--space-2)',
  'minWidth': 0,
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      gridColumn: 1,
      justifyContent: 'flex-start',
    },
  },
})

// Let the prompt wrap beside its action. A separate button row can cover the launcher above the keyboard.
export const prompt = style([content, {
  flexWrap: 'nowrap',
  lineHeight: 1.25,
}])

export const promptLabel = style({
  display: 'flex',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const promptIcon = style({
  display: 'inline-flex',
  alignItems: 'center',
  height: '1lh',
})

export const icon = style({
  color: 'var(--primary)',
  flexShrink: 0,
})

export const copy = style({
  minWidth: 0,
  overflowWrap: 'anywhere',
})

export const errorCopy = style({
  minWidth: 0,
  color: 'var(--danger-text)',
})

export const actionButton = style({
  height: '24px',
  padding: '0 var(--space-2)',
  fontSize: 'var(--text-8)',
  lineHeight: 1,
  flexShrink: 0,
})

export const secondaryButton = style({
  'height': '24px',
  'padding': '0 var(--space-2)',
  'fontSize': 'var(--text-8)',
  'lineHeight': 1,
  'flexShrink': 0,
  'background': 'transparent',
  'border': '1px solid var(--border)',
  'color': 'var(--foreground)',
  'borderRadius': 'var(--radius-small)',
  'cursor': 'pointer',
  ':hover': {
    background: 'var(--muted)',
  },
})

export const dismissButton = style({
  'gridColumn': 3,
  'justifySelf': 'end',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      gridColumn: 2,
    },
  },
})

export const dismissDialog = style({
  '@media': {
    [`(min-width: ${breakpoints.md}px)`]: { width: '736px' },
  },
})

export const dismissActions = style([
  actionsFooter,
  {
    '@media': {
      [`(max-width: ${breakpoints.md - 1}px)`]: {
        display: 'grid',
        gridTemplateColumns: 'repeat(2, minmax(0, 1fr))',
      },
      '(max-width: 479px)': { gridTemplateColumns: 'minmax(0, 1fr)' },
    },
  },
])
