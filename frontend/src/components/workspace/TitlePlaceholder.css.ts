import { keyframes, style } from '@vanilla-extract/css'

/** A title that the key opens at once must not flash a placeholder first. */
export const PLACEHOLDER_DELAY_MS = 300

const appear = keyframes({ from: { visibility: 'hidden' }, to: { visibility: 'visible' } })
const shimmer = keyframes({ from: { backgroundPosition: '200% 0' }, to: { backgroundPosition: '-200% 0' } })

const base = 'color-mix(in srgb, var(--sidebar-meta) 20%, transparent)'
const light = 'color-mix(in srgb, var(--sidebar-meta) 8%, transparent)'

/** A bar in the place of a title, like the placeholder of a chat row. Its tint is visible on a selected row also. */
export const placeholder = style({
  'display': 'inline-block',
  'width': '9em',
  'maxWidth': '100%',
  'height': '0.8em',
  'borderRadius': 'var(--radius-small)',
  'backgroundImage': `linear-gradient(90deg, ${base} 0%, ${light} 50%, ${base} 100%)`,
  'backgroundSize': '200% 100%',
  'animation': `${appear} 1ms step-end ${PLACEHOLDER_DELAY_MS}ms both, ${shimmer} 2s linear infinite`,
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      backgroundImage: 'none',
      backgroundColor: base,
      animation: `${appear} 1ms step-end ${PLACEHOLDER_DELAY_MS}ms both`,
    },
  },
})
