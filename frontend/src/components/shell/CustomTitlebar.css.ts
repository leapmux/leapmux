import { style } from '@vanilla-extract/css'
import { clippedText } from '~/styles/shared.css'
import { headerHeight } from '~/styles/tokens'

export const titlebar = style({
  position: 'relative',
  boxSizing: 'border-box',
  display: 'flex',
  alignItems: 'center',
  height: headerHeight,
  minHeight: headerHeight,
  borderBottom: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  paddingInline: 'var(--space-1)',
  gap: '2px',
  flexShrink: 0,
})

export const dragRegion = style({
  flex: 1,
  height: '100%',
  WebkitAppRegion: 'drag',
} as any)

export const titleText = style([
  clippedText,
  {
    position: 'absolute',
    left: '50%',
    transform: 'translateX(-50%)',
    maxWidth: '50%',
    pointerEvents: 'none',
    userSelect: 'none',
    WebkitAppRegion: 'drag',
    fontSize: 'var(--text-7)',
    fontWeight: 'var(--font-bold)',
    letterSpacing: '0.02em',
    color: 'var(--muted-foreground)',
  } as any,
])

export const windowControls = style({
  display: 'flex',
  alignItems: 'center',
  gap: '2px',
})

export const titlebarLayout = style({
  display: 'flex',
  flexDirection: 'column',
  height: '100%',
  width: '100%',
  minHeight: 0,
})

export const titlebarContent = style({
  flex: 1,
  minHeight: 0,
  overflow: 'hidden',
})

export const minimalTitlebarContent = style({
  flex: 1,
  minHeight: 0,
  overflow: 'auto',
})

// Optical-balance nudge: Lucide's Menu glyph (three horizontal lines) renders
// above the visual center that PanelLeft/PanelRight resolve to, so the
// hamburger looks misaligned next to the sidebar toggles without this shift.
export const menuTrigger = style({
  transform: 'translateY(1.5px)',
})
