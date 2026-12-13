import { keyframes, style } from '@vanilla-extract/css'

const spinOnce = keyframes({
  '0%': { transform: 'rotate(0deg)' },
  '100%': { transform: 'rotate(360deg)' },
})

export const spinning = style({
  'animation': `${spinOnce} 0.4s ease-in-out`,
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      animation: 'none',
    },
  },
})

export const loading = style({
  'animation': `${spinOnce} 0.8s linear infinite`,
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      animation: 'none',
    },
  },
})
