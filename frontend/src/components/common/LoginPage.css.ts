import { style } from '@vanilla-extract/css'

export const container = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  height: '100%',
  backgroundColor: 'var(--background)',
})

export const authFooter = style({
  marginTop: 'var(--space-4)',
  fontSize: 'var(--text-8)',
})

export const resetRecovery = style({
  marginBottom: 'var(--space-4)',
})

export const verificationMessage = style({
  padding: 'var(--space-4) 0',
})

export const inlineLink = style({
  marginTop: 'var(--space-2)',
  display: 'inline-block',
})

export const oauthButton = style({
  'display': 'flex',
  'alignItems': 'center',
  'justifyContent': 'center',
  'padding': 'var(--space-3) var(--space-4)',
  'borderRadius': 'var(--radius-medium)',
  'border': '1px solid var(--border)',
  'backgroundColor': 'var(--card)',
  'color': 'var(--foreground)',
  'textDecoration': 'none',
  'fontSize': 'var(--text-7)',
  'fontWeight': 'var(--font-normal)',
  'cursor': 'pointer',
  'transition': 'background-color 0.15s',
  ':hover': {
    backgroundColor: 'var(--accent)',
  },
})

export const loadingCenter = style({
  display: 'flex',
  justifyContent: 'center',
  padding: 'var(--space-6) 0',
})

export const providerHint = style({
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
  margin: '0 0 var(--space-4)',
})

export const passkeyHint = style({
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
  margin: 0,
})

export const divider = style({
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-3)',
  'margin': 'var(--space-4) 0',
  'color': 'var(--muted-foreground)',
  'fontSize': 'var(--text-8)',
  '::before': {
    content: '""',
    flex: 1,
    borderTop: '1px solid var(--border)',
  },
  '::after': {
    content: '""',
    flex: 1,
    borderTop: '1px solid var(--border)',
  },
})
