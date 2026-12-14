import { globalStyle, keyframes, style } from '@vanilla-extract/css'

const spinOnce = keyframes({
  '0%': { transform: 'rotate(0deg)' },
  '100%': { transform: 'rotate(360deg)' },
})

const reducedMotion = {
  '(prefers-reduced-motion: reduce)': {
    animation: 'none',
  },
} as const

export const spinning = style({})

export const loading = style({})

globalStyle(`${spinning} svg`, {
  'animation': `${spinOnce} 0.4s ease-in-out`,
  '@media': reducedMotion,
})

globalStyle(`${loading} svg`, {
  'animation': `${spinOnce} 0.8s linear infinite`,
  '@media': reducedMotion,
})
