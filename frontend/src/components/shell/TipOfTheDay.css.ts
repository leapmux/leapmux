import { style } from '@vanilla-extract/css'
import { narrowLauncher } from './TabLauncher.css'

/** Quiet Tip of the Day strip rendered directly above the launcher footer. */
export const tipBar = style({
  'display': 'flex',
  'justifyContent': 'center',
  'minWidth': 0,
  'paddingInline': 'var(--space-1)',
  'color': 'var(--muted-foreground)',
  'fontSize': 'var(--text-8)',
  'lineHeight': 1.5,
  '@container': {
    [narrowLauncher]: {
      justifyContent: 'flex-start',
    },
  },
})

/**
 * Wraps the leading icon and hanging text column so multi-line tips keep every
 * wrapped line aligned with the first line's text rather than under the icon.
 */
export const tipContent = style({
  display: 'inline-flex',
  alignItems: 'flex-start',
  gap: '6px',
  maxWidth: '100%',
  minWidth: 0,
  textAlign: 'left',
})

export const tipIcon = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
  // Center the 12px xs icon against the 18px (12px * 1.5) first text line.
  marginTop: '3px',
})

export const tipBody = style({
  margin: 0,
  minWidth: 0,
  overflowWrap: 'anywhere',
})

export const tipCode = style({
  fontFamily: 'var(--font-mono)',
  fontSize: '0.92em',
  color: 'var(--foreground)',
  backgroundColor: 'var(--faint)',
  borderRadius: 'var(--radius-small)',
  padding: '0 4px',
})

export const tipLink = style({
  'display': 'inline-flex',
  'alignItems': 'center',
  'gap': '2px',
  'color': 'var(--primary)',
  'fontWeight': 'var(--font-medium)',
  'textDecoration': 'none',
  'whiteSpace': 'nowrap',
  'verticalAlign': 'baseline',
  ':hover': {
    textDecoration: 'underline',
    textUnderlineOffset: '2px',
  },
  ':focus-visible': {
    outline: '2px solid var(--ring)',
    outlineOffset: '2px',
    borderRadius: 'var(--radius-small)',
  },
})

export const tipLinkIcon = style({
  flexShrink: 0,
  opacity: 0.85,
})
