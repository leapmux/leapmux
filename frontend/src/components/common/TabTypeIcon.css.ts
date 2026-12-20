import { keyframes, style } from '@vanilla-extract/css'

// Subtle repeating 1.5px vertical float for actively working agent and terminal
// tabs. Gated on `prefers-reduced-motion: no-preference` so reduced-motion
// users see a steady glyph.
const workingFloat = keyframes({
  '0%, 100%': { transform: 'translateY(0)' },
  '50%': { transform: 'translateY(-1.5px)' },
})

// wrapper hosts the provider icon + the optional subagent corner overlay, as
// well as the terminal icon so both share the same working float target. The
// overlay is absolutely positioned bottom-right with a background halo so it
// reads against any provider icon color.
export const wrapper = style({
  position: 'relative',
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  flexShrink: 0,
})

export const working = style({
  '@media': {
    '(prefers-reduced-motion: no-preference)': {
      animation: `${workingFloat} 1.9s ease-in-out infinite`,
    },
  },
})

export const subagentOverlay = style({
  position: 'absolute',
  bottom: '-2px',
  right: '-2px',
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  color: 'var(--foreground)',
  backgroundColor: 'var(--background)',
  borderRadius: '50%',
  padding: '1px',
  lineHeight: 0,
})
