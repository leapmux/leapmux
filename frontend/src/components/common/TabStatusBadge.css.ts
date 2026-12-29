import { globalStyle, style } from '@vanilla-extract/css'
import { clippedText } from '~/styles/shared.css'

export const status = style({
  position: 'relative',
  isolation: 'isolate',
  overflow: 'hidden',
  flex: '0 2 auto',
  minWidth: '20px',
  maxWidth: '96px',
  selectors: {
    '&:where([data-tone="neutral"])': { color: 'var(--tab-neutral-text)', backgroundColor: 'var(--muted)' },
    '&:where([data-tone="warning"])': { color: 'var(--tab-warning-text)', backgroundColor: 'var(--lm-warning-subtle)' },
    '&:where([data-tone="success"])': { color: 'var(--tab-success-text)', backgroundColor: 'var(--lm-success-subtle)' },
    '&:where([data-tone="error"])': { color: 'var(--tab-error-text)', backgroundColor: 'var(--lm-danger-subtle)' },
    '&[data-layout="sidebar"]': { marginLeft: 'auto' },
    '&[data-layout="info"]': {
      minWidth: 0,
      maxWidth: '100%',
      borderRadius: 'var(--radius-large)',
      whiteSpace: 'normal',
    },
    '&:where([data-percent])': {
      minWidth: 'calc(3ch + 1em + var(--space-4))',
      maxWidth: '124px',
      paddingInline: '6px',
    },
    '&:where([data-percent]:has(svg))': { minWidth: 'calc(3ch + 1em + var(--space-8))' },
  },
})

export const text = style([clippedText, {
  maxWidth: '80px',
  fontWeight: 'var(--font-normal)',
}])

// The card has room for the full message, even when the tab only fits a percentage.
globalStyle(`${status}[data-layout="info"] ${text}`, {
  maxWidth: 'none',
  whiteSpace: 'normal',
  overflowWrap: 'anywhere',
  textOverflow: 'clip',
})

export const value = style({
  flexShrink: 0,
  fontVariantNumeric: 'tabular-nums',
  fontWeight: 'var(--font-semibold)',
  minWidth: 'calc(3ch + 1em)',
  textAlign: 'center',
})

// The fill sits between the badge background and its content.
// A status with no percentage can have its own tone alongside terminal progress.
export const track = style({
  position: 'absolute',
  inset: 0,
  zIndex: -1,
  pointerEvents: 'none',
  color: 'var(--tab-neutral-fill)',
  selectors: {
    '&[data-tone="success"]': { color: 'var(--tab-success-fill)' },
    '&[data-tone="warning"]': { color: 'var(--tab-warning-fill)' },
    '&[data-tone="error"]': { color: 'var(--tab-error-fill)' },
  },
})

globalStyle(`${track}::before`, {
  'content': '""',
  'display': 'block',
  'height': '100%',
  'width': 'var(--tab-progress-percent, 0%)',
  'backgroundColor': 'currentColor',
  '@media': {
    '(prefers-reduced-motion: no-preference)': {
      transition: 'width 180ms ease',
    },
  },
})

// The tab bar caps a tab at 200px. Leave room for the title and the close button.
globalStyle(`${status}[data-layout="strip"][data-percent] ${text}`, {
  display: 'none',
})

// The sidebar row measures its content after tree indentation. Drop the
// status text before the title or percentage would lose its space.
globalStyle(`${status}[data-layout="sidebar"][data-percent] ${text}`, {
  '@container': {
    '(width < 13rem)': { display: 'none' },
  },
})

// Unlike a custom status, the fixed "In progress" label cannot shrink.
// Let the tab title truncate before the badge clips the centered label.
const activityOnly = `${status}[data-indeterminate]:not(:has(${text}))`
globalStyle(activityOnly, {
  minWidth: 'max-content',
})

// On the strip and chip the working icon already signals activity.
globalStyle(`${activityOnly}:is([data-layout="strip"], [data-layout="chip"])`, {
  position: 'absolute',
  clipPath: 'inset(50%)',
})
globalStyle(`${status}[data-indeterminate] ${value}`, {
  fontWeight: 'var(--font-normal)',
  minWidth: 0,
})
globalStyle(`${status}[data-indeterminate]:has(${text}) ${value}`, {
  display: 'none',
})

const iconTiles = ':is([data-tile-size="compact"], [data-tile-size="minimal"], [data-tile-size="micro"])'
for (const compact of [`${iconTiles} ${status}[data-layout="strip"]`, `${status}[data-layout="chip"]`]) {
  globalStyle(compact, {
    width: '14px',
    height: '14px',
    minHeight: 0,
    minWidth: 0,
    flexShrink: 0,
    padding: 0,
    backgroundColor: 'transparent',
  })
  globalStyle(`${compact} ${text}, ${compact} ${value}, ${compact}[data-percent] svg`, {
    display: 'none',
  })
  globalStyle(`${compact}[data-percent] ${track}`, {
    color: 'inherit',
    background: 'conic-gradient(currentColor var(--tab-progress-percent), color-mix(in oklab, currentColor 24%, transparent) 0)',
    maskImage: 'radial-gradient(closest-side, transparent 60%, black 65%)',
  })
  globalStyle(`${compact} ${track}::before`, {
    display: 'none',
  })
}
