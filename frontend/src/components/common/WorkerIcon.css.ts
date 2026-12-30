import type { WorkerColorSlug } from '~/generated/contracts/worker-appearance'
import { style, styleVariants } from '@vanilla-extract/css'

export const icon = style({
  flexShrink: 0,
  display: 'inline-block',
})

/** The picker and the icon must use the same theme token for each color. */
export const workerColorVars = {
  red: 'var(--worker-color-red)',
  orange: 'var(--worker-color-orange)',
  amber: 'var(--worker-color-amber)',
  lime: 'var(--worker-color-lime)',
  green: 'var(--worker-color-green)',
  mint: 'var(--worker-color-mint)',
  teal: 'var(--worker-color-teal)',
  sky: 'var(--worker-color-sky)',
  blue: 'var(--worker-color-blue)',
  indigo: 'var(--worker-color-indigo)',
  magenta: 'var(--worker-color-magenta)',
  rose: 'var(--worker-color-rose)',
  neutral: 'var(--worker-color-neutral)',
} satisfies { [K in WorkerColorSlug]: `var(--worker-color-${K})` }

export const colorClass = styleVariants(workerColorVars, color => ({ color }))
