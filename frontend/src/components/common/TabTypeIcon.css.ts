import { globalStyle, keyframes, style } from '@vanilla-extract/css'

// Continuous rotation for the comet frame that wraps actively working agent and
// terminal icons. Only `transform` animates so browsers keep it compositor-only.
const workingCometSpin = keyframes({
  from: { transform: 'rotate(0deg)' },
  to: { transform: 'rotate(360deg)' },
})

// wrapper hosts the provider icon + the optional subagent corner overlay, as
// well as the terminal icon so both share the same working comet target. The
// overlay is absolutely positioned bottom-right with a background halo so it
// reads against any provider icon color.
export const wrapper = style({
  position: 'relative',
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  flexShrink: 0,
})

// Marks the working state on `wrapper` so the inner icon glyph scales to fit
// inside `workingFrame` without shifting row geometry or scaling `subagentOverlay`.
export const working = style({})

globalStyle(`${working} > svg`, {
  transform: 'scale(0.8)',
})

// Rounded-square perimeter frame around an actively working icon, echoing
// LeapMux's inset pill radius (`--radius-pill`) and staying distinct from
// circular close-button spinners. The mask cuts out the content box so the
// center stays transparent over row fills and `TabProgressWash`, while
// `::before` paints a conic comet head and tail that stays frozen as a static
// working cue when reduced motion is enabled. `--sidebar-icon` guarantees >=3:1
// contrast across all 31 theme variants, including warm light accents like Ayu.
export const workingFrame = style({
  position: 'absolute',
  inset: '-2px',
  padding: '2px',
  borderRadius: 'var(--radius-pill)',
  overflow: 'hidden',
  pointerEvents: 'none',
  backgroundColor: 'color-mix(in oklab, var(--sidebar-icon) 24%, transparent)',
  WebkitMask: 'linear-gradient(#000 0 0) content-box, linear-gradient(#000 0 0)',
  WebkitMaskComposite: 'xor',
  mask: 'linear-gradient(#000 0 0) content-box, linear-gradient(#000 0 0)',
  maskComposite: 'exclude',
})

globalStyle(`${workingFrame}::before`, {
  'content': '""',
  'position': 'absolute',
  'inset': '-6px',
  'background': 'conic-gradient(transparent 0% 45%, var(--sidebar-icon) 88% 100%)',
  '@media': {
    '(prefers-reduced-motion: no-preference)': {
      animation: `${workingCometSpin} 1.6s linear infinite`,
    },
  },
})

export const subagentOverlay = style({
  position: 'absolute',
  bottom: '-2px',
  right: '-2px',
  zIndex: 1,
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  color: 'var(--foreground)',
  backgroundColor: 'var(--background)',
  borderRadius: '50%',
  padding: '1px',
  lineHeight: 0,
})
