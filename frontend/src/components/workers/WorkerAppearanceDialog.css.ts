import { globalStyle, style, styleVariants } from '@vanilla-extract/css'
import { pillOption, selectionLabel } from '~/components/common/PillGroup.css'
import { overlineProperties } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'

export const form = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-4)',
})

export const previewCard = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-3)',
  padding: 'var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--secondary)',
  border: '1px solid var(--border)',
  flexWrap: 'wrap',
})

export const previewIdentity = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const previewWorkerName = style({
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
})

export const previewSampleRow = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const section = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const sectionHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const sectionLabel = style(overlineProperties)

export const swatchRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const swatch = style({
  position: 'relative',
  width: '28px',
  height: '28px',
  padding: 0,
  borderRadius: 'var(--radius-full)',
  border: '2px solid transparent',
  cursor: 'pointer',
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  color: 'var(--worker-swatch-check)',
  transition: 'transform var(--transition-fast), box-shadow var(--transition-fast)',
  selectors: {
    '&:hover': {
      transform: 'scale(1.08)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
    },
    '&[aria-checked="true"]': {
      boxShadow: '0 0 0 2px var(--card), 0 0 0 4px var(--foreground)',
    },
  },
})

export const swatchBg = styleVariants({
  red: { backgroundColor: 'var(--worker-color-red)' },
  orange: { backgroundColor: 'var(--worker-color-orange)' },
  amber: { backgroundColor: 'var(--worker-color-amber)' },
  green: { backgroundColor: 'var(--worker-color-green)' },
  teal: { backgroundColor: 'var(--worker-color-teal)' },
  blue: { backgroundColor: 'var(--worker-color-blue)' },
  indigo: { backgroundColor: 'var(--worker-color-indigo)' },
  magenta: { backgroundColor: 'var(--worker-color-magenta)' },
  neutral: { backgroundColor: 'var(--worker-color-neutral)' },
})

export const searchWrap = style({
  position: 'relative',
  display: 'flex',
  alignItems: 'center',
})

export const searchIcon = style({
  position: 'absolute',
  left: 'var(--space-2)',
  color: 'var(--muted-foreground)',
  pointerEvents: 'none',
})

export const searchInput = style({
  width: '100%',
  paddingLeft: 'calc(var(--space-2) + 20px)',
  paddingRight: 'calc(var(--space-2) + 24px)',
  margin: 0,
})

export const clearButton = style({
  position: 'absolute',
  right: 'var(--space-1)',
})

export const iconBrowser = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--card)',
  padding: 'var(--space-2)',
})

// Search covers every category. Keep the space for the tabs so the
// search field stays under the pointer as the user types.
export const categories = style({
  display: 'flex',
  minWidth: 0,
})

// The sliding selection paints a copy of each label. Give both the
// same space and wrap between words on phones.
globalStyle(`${categories} :is(.${pillOption}, .${selectionLabel})`, {
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      paddingInline: 'var(--space-1)',
      minWidth: 'min-content',
      overflowWrap: 'normal',
    },
  },
})

const tileSize = '40px'
const tileGap = 'var(--space-1)'

export const iconGridScroll = style({
  // Four rows, three gaps and half a gap of padding at either end.
  height: `calc(4 * (${tileSize} + ${tileGap}))`,
  overflowY: 'auto',
  scrollbarGutter: 'stable',
  paddingBlock: `calc(${tileGap} / 2)`,
})

export const iconGrid = style({
  display: 'grid',
  gridTemplateColumns: `repeat(auto-fill, ${tileSize})`,
  gridAutoRows: tileSize,
  justifyContent: 'center',
  gap: tileGap,
})

export const iconTile = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  padding: 0,
  border: '1px solid transparent',
  borderRadius: 'var(--radius-small)',
  background: 'transparent',
  cursor: 'pointer',
  transition: 'background var(--transition-fast), border-color var(--transition-fast)',
  selectors: {
    '&:hover': {
      background: 'var(--sidebar-hover)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-1px',
    },
    '&[aria-checked="true"]': {
      background: 'var(--sidebar-selected)',
      borderColor: 'var(--ring)',
    },
  },
})

export const gridHint = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  textAlign: 'center',
  padding: 'var(--space-2) var(--space-1) 0',
})

export const emptyState = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  textAlign: 'center',
  padding: 'var(--space-6) var(--space-2)',
})

export const inlineButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
})

export const errorText = style({
  fontSize: 'var(--text-8)',
  color: 'var(--danger-text)',
  margin: 0,
})
