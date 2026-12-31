import { style } from '@vanilla-extract/css'
import { frostedOverlayProperties } from '~/styles/popover.css'
import { controlReset } from '~/styles/shared.css'

export const drawerDesktop = style({
  ...frostedOverlayProperties,
  position: 'fixed',
  top: '44px',
  right: '12px',
  bottom: '12px',
  width: '470px',
  maxWidth: 'calc(100vw - 24px)',
  zIndex: 35,
  display: 'flex',
  flexDirection: 'column',
  overflow: 'hidden',
  color: 'var(--foreground)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-7)',
})

export const drawerMobile = style({
  position: 'absolute',
  inset: 0,
  zIndex: 25,
  display: 'flex',
  flexDirection: 'column',
  overflow: 'hidden',
  backgroundColor: 'var(--background)',
  color: 'var(--foreground)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-7)',
})

export const drawerHeader = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-3)',
  borderBottom: '1px solid var(--border)',
  flexShrink: 0,
})

export const headerTopRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
})

export const headerTitle = style({
  margin: 0,
  fontSize: 'var(--text-6)',
  fontWeight: 600,
  color: 'var(--foreground)',
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const headerActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
})

export const drawerBody = style({
  flex: 1,
  minHeight: 0,
  overflowY: 'auto',
  padding: 'var(--space-3)',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
})

export const emptyState = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  justifyContent: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-6) var(--space-3)',
  color: 'var(--muted-foreground)',
  textAlign: 'center',
})

export const groupSection = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const groupHeading = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  fontWeight: 600,
  color: 'var(--muted-foreground)',
  minWidth: 0,
})

export const card = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  minWidth: 0,
})

export const cardHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const cardLocationButton = style([
  controlReset,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'gap': 'var(--space-1)',
    'minWidth': 0,
    'flex': '1 1 auto',
    'color': 'var(--primary)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 500,
    'cursor': 'pointer',
    'textAlign': 'left',
    ':hover': {
      textDecoration: 'underline',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
      borderRadius: 'var(--radius-small)',
    },
  },
])

export const cardBadges = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: '4px',
  flexShrink: 0,
})

export const cardActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: '2px',
  flexShrink: 0,
})

export const quoteExcerpt = style({
  margin: 0,
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--faint)',
  color: 'var(--muted-foreground)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  maxHeight: '64px',
  overflow: 'hidden',
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
})

export const cardBody = style({
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
  minWidth: 0,
  overflowWrap: 'anywhere',
})

export const drawerFooter = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-3)',
  borderTop: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  flexShrink: 0,
})

export const warningBanner = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  padding: 'var(--space-2)',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--lm-warning-subtle)',
  color: 'var(--warning-text)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.4,
})

export const footerControls = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const errorText = style({
  margin: 0,
  color: 'var(--danger-text)',
  fontSize: 'var(--text-8)',
})
