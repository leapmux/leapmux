import { style } from '@vanilla-extract/css'
import { hideNativeScrollbar } from '~/styles/scrollbar'
import { controlReset } from '~/styles/shared.css'
import { iconButtonHover } from '~/styles/tokens'

export const bar = style({
  display: 'flex',
  alignItems: 'center',
  flexShrink: 0,
  height: '38px',
  paddingLeft: 'env(safe-area-inset-left, 0px)',
  paddingRight: 'env(safe-area-inset-right, 0px)',
  backgroundColor: 'var(--card)',
  borderTop: '1px solid var(--border)',
  userSelect: 'none',
  WebkitUserSelect: 'none',
  // Clears FloatingWindowLayer (50) and QuakeTerminalPanel (10) while staying
  // below shell drag/overlay layers (100).
  zIndex: 60,
})

export const keyStrip = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: '0 var(--space-2)',
  flex: 1,
  minWidth: 0,
  height: '100%',
  overflowX: 'auto',
  overflowY: 'hidden',
  scrollbarWidth: 'none',
  overscrollBehaviorX: 'contain',
  touchAction: 'pan-x',
})

hideNativeScrollbar(keyStrip)

export const keyButton = style([
  controlReset,
  {
    boxSizing: 'border-box',
    flexShrink: 0,
    height: '28px',
    minWidth: '32px',
    padding: '0 var(--space-1)',
    border: '1px solid var(--border)',
    borderRadius: 'var(--radius-medium)',
    backgroundColor: 'var(--background)',
    color: 'var(--foreground)',
    fontFamily: 'var(--font-sans)',
    fontSize: 'var(--text-8)',
    fontWeight: 'var(--font-medium)',
    letterSpacing: 'var(--tracking-chrome)',
    lineHeight: 1,
    display: 'inline-flex',
    alignItems: 'center',
    justifyContent: 'center',
    whiteSpace: 'nowrap',
    cursor: 'pointer',
    WebkitTapHighlightColor: 'transparent',
    transition: 'background-color var(--transition-fast), border-color var(--transition-fast), color var(--transition-fast)',
    selectors: {
      '&:hover': iconButtonHover,
      '&:active': {
        backgroundColor: 'var(--secondary)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '-2px',
      },
    },
  },
])

export const keyButtonMono = style({
  fontFamily: 'var(--font-mono)',
  letterSpacing: 0,
})

export const keyButtonActive = style({
  backgroundColor: 'var(--primary)',
  borderColor: 'var(--primary)',
  color: 'var(--primary-foreground)',
  fontWeight: 'var(--font-semibold)',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--primary-hover)',
      color: 'var(--primary-foreground)',
    },
    '&:active': {
      backgroundColor: 'var(--primary-hover)',
      color: 'var(--primary-foreground)',
    },
  },
})

export const trailing = style({
  flexShrink: 0,
  display: 'flex',
  alignItems: 'center',
  height: '100%',
  padding: '0 var(--space-2) 0 var(--space-1)',
  borderLeft: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
})
