import { createVar, globalStyle, keyframes, style } from '@vanilla-extract/css'

const washFill = createVar()
const washIndeterminate = createVar()
const washReduced = createVar()

const sweep = keyframes({
  '0%': { transform: 'translateX(-100%)' },
  '100%': { transform: 'translateX(260%)' },
})

/**
 * Full-row translucent progress wash shared by the tab bar and the workspaces
 * sidebar. Sits at `z-index: -1` inside an `isolation: isolate` tab/row so it
 * paints above the row's background surface and behind its icon, title, and
 * action buttons, clipped to the row's own border radius.
 */
export const track = style({
  vars: {
    [washFill]: 'color-mix(in oklab, var(--primary) 14%, transparent)',
    [washIndeterminate]: 'color-mix(in oklab, var(--primary) 20%, transparent)',
    [washReduced]: 'color-mix(in oklab, var(--primary) 11%, transparent)',
  },
  position: 'absolute',
  inset: 0,
  borderRadius: 'inherit',
  overflow: 'hidden',
  pointerEvents: 'none',
  zIndex: -1,
  selectors: {
    '&[data-tone="success"]': {
      vars: {
        [washFill]: 'color-mix(in oklab, var(--success) 16%, transparent)',
        [washIndeterminate]: 'color-mix(in oklab, var(--success) 22%, transparent)',
        [washReduced]: 'color-mix(in oklab, var(--success) 12%, transparent)',
      },
    },
    '&[data-tone="warning"]': {
      vars: {
        [washFill]: 'color-mix(in oklab, var(--warning) 18%, transparent)',
        [washIndeterminate]: 'color-mix(in oklab, var(--warning) 24%, transparent)',
        [washReduced]: 'color-mix(in oklab, var(--warning) 13%, transparent)',
      },
    },
    '&[data-tone="error"]': {
      vars: {
        [washFill]: 'color-mix(in oklab, var(--danger) 16%, transparent)',
        [washIndeterminate]: 'color-mix(in oklab, var(--danger) 22%, transparent)',
        [washReduced]: 'color-mix(in oklab, var(--danger) 12%, transparent)',
      },
    },
  },
})

// Raise the tint slightly on selected/active rows so the progress edge stays
// clear against opaque `--sidebar-selected` and selected tab surfaces.
globalStyle(`[data-selected="true"] > ${track}, [data-active="true"] > ${track}`, {
  vars: {
    [washFill]: 'color-mix(in oklab, var(--primary) 20%, transparent)',
    [washIndeterminate]: 'color-mix(in oklab, var(--primary) 26%, transparent)',
  },
})

globalStyle(`[data-selected="true"] > ${track}[data-tone="success"], [data-active="true"] > ${track}[data-tone="success"]`, {
  vars: {
    [washFill]: 'color-mix(in oklab, var(--success) 22%, transparent)',
    [washIndeterminate]: 'color-mix(in oklab, var(--success) 28%, transparent)',
  },
})

globalStyle(`[data-selected="true"] > ${track}[data-tone="warning"], [data-active="true"] > ${track}[data-tone="warning"]`, {
  vars: {
    [washFill]: 'color-mix(in oklab, var(--warning) 24%, transparent)',
    [washIndeterminate]: 'color-mix(in oklab, var(--warning) 30%, transparent)',
  },
})

globalStyle(`[data-selected="true"] > ${track}[data-tone="error"], [data-active="true"] > ${track}[data-tone="error"]`, {
  vars: {
    [washFill]: 'color-mix(in oklab, var(--danger) 22%, transparent)',
    [washIndeterminate]: 'color-mix(in oklab, var(--danger) 28%, transparent)',
  },
})

export const fill = style({
  'display': 'block',
  'height': '100%',
  'width': 'var(--tab-progress-percent, 0%)',
  'backgroundColor': washFill,
  'transition': 'width 180ms ease',
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      transition: 'none',
    },
  },
})

export const indeterminate = style({
  'display': 'block',
  'height': '100%',
  'width': '100%',
  'background': washReduced,
  '@media': {
    '(prefers-reduced-motion: no-preference)': {
      width: '45%',
      background: `linear-gradient(90deg, transparent, ${washIndeterminate}, transparent)`,
      animation: `${sweep} 2s ease-in-out infinite`,
    },
  },
})
