import { style, styleVariants } from '@vanilla-extract/css'

export const icon = style({
  flexShrink: 0,
  display: 'inline-block',
})

export const colorClass = styleVariants({
  red: { color: 'var(--worker-color-red)' },
  orange: { color: 'var(--worker-color-orange)' },
  amber: { color: 'var(--worker-color-amber)' },
  green: { color: 'var(--worker-color-green)' },
  teal: { color: 'var(--worker-color-teal)' },
  blue: { color: 'var(--worker-color-blue)' },
  indigo: { color: 'var(--worker-color-indigo)' },
  magenta: { color: 'var(--worker-color-magenta)' },
  neutral: { color: 'var(--worker-color-neutral)' },
})
