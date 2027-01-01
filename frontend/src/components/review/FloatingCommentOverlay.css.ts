import { globalStyle, style } from '@vanilla-extract/css'
import { frostedOverlayProperties } from '~/styles/popover.css'
import { controlReset } from '~/styles/shared.css'

globalStyle('::highlight(leapmux-draft-comment)', {
  backgroundColor: 'var(--primary-subtle)',
})

export const overlayLayer = style({
  position: 'absolute',
  inset: 0,
  pointerEvents: 'none',
  zIndex: 2,
  overflow: 'visible',
})

export const highlightRect = style({
  position: 'absolute',
  backgroundColor: 'color-mix(in srgb, var(--primary) 14%, transparent)',
  boxShadow: 'inset 0 0 0 1px color-mix(in srgb, var(--primary) 30%, transparent)',
  borderRadius: '2px',
  pointerEvents: 'none',
})

export const highlightRectActive = style({
  backgroundColor: 'color-mix(in srgb, var(--primary) 22%, transparent)',
  boxShadow: 'inset 0 0 0 1px color-mix(in srgb, var(--primary) 45%, transparent)',
})

export const pinButton = style([
  controlReset,
  {
    'position': 'absolute',
    'pointerEvents': 'auto',
    'display': 'inline-flex',
    'alignItems': 'center',
    'justifyContent': 'center',
    'gap': '3px',
    'minWidth': '20px',
    'height': '20px',
    'padding': '0 6px',
    'borderRadius': 'var(--radius-full)',
    'backgroundColor': 'var(--primary)',
    'color': 'var(--primary-foreground)',
    'fontFamily': 'var(--font-sans)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 600,
    'lineHeight': 1,
    'boxShadow': 'var(--shadow-small)',
    'border': '1px solid var(--background)',
    'cursor': 'pointer',
    'zIndex': 3,
    ':hover': {
      filter: 'brightness(1.06)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
    },
  },
])

export const popoverSurface = style({
  ...frostedOverlayProperties,
  position: 'fixed',
  margin: 0,
  inset: 'auto',
  zIndex: 40,
  width: 'min(420px, calc(100vw - 24px))',
  maxHeight: 'min(460px, calc(100vh - 32px))',
  overflowY: 'auto',
  padding: 'var(--space-3)',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  color: 'var(--foreground)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-7)',
  lineHeight: 1.45,
})

export const popoverHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
})

export const popoverTitle = style({
  fontSize: 'var(--text-8)',
  fontWeight: 600,
  color: 'var(--muted-foreground)',
})

export const popoverQuote = style({
  margin: 0,
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--faint)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  maxHeight: '72px',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
})

export const popoverQuoteCode = style({ fontFamily: 'var(--font-mono)', fontStyle: 'normal' })

export const popoverError = style({
  margin: 0,
  color: 'var(--danger-text)',
  fontSize: 'var(--text-8)',
})
