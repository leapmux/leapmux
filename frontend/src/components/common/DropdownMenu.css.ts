import { style } from '@vanilla-extract/css'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { touchScrollContain } from '~/styles/popover.css'
import { clippedText, menuItemDetail, overlineProperties } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'

export const checkIcon = style({
  color: 'var(--primary)',
  flexShrink: 0,
})

export const checkboxInput = style({
  width: '14px',
  height: '14px',
  margin: 0,
  flexShrink: 0,
})

export const itemTag = style({
  marginLeft: 'var(--space-1)',
  fontFamily: 'var(--font-mono)',
  fontSize: '10px',
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const itemRight = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  marginLeft: 'auto',
  flexShrink: 0,
})

export const itemDetailMono = style([
  menuItemDetail,
  {
    fontFamily: 'var(--font-mono)',
  },
])

export const menuHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-1)',
  padding: 'var(--space-2)',
  borderBottom: '1px solid var(--border)',
  flexShrink: 0,
})

export const menuHeaderTitle = style([
  clippedText,
  {
    ...overlineProperties,
    padding: '0 var(--space-1)',
  },
])

export const menuSearchInput = style({
  'flex': 1,
  'minWidth': 0,
  'height': '28px',
  'padding': '0 var(--space-2)',
  'margin': 0,
  'fontSize': 'var(--text-8)',
  'fontFamily': 'var(--font-sans)',
  'borderRadius': 'var(--radius-medium)',
  'border': '1px solid var(--border)',
  'backgroundColor': 'var(--background)',
  'color': 'var(--foreground)',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      // Match the mobile 16px floor in the global stylesheet so class specificity
      // does not drop `<input>` below 16px and trigger iOS Safari auto-zoom.
      fontSize: '16px',
    },
  },
  'selectors': {
    '&:focus-visible': {
      outline: 'none',
      borderColor: 'var(--ring)',
      boxShadow: `0 0 0 ${DESIGN_TOKENS.focus.inputHaloWidthPx}px rgb(from var(--ring) r g b / ${DESIGN_TOKENS.focus.inputHaloAlpha})`,
    },
  },
})

export const menuList = style([
  touchScrollContain,
  {
    display: 'flex',
    flexDirection: 'column',
    flex: '1 1 auto',
    minHeight: 0,
    overflow: 'auto',
    touchAction: 'pan-y',
    padding: 'var(--space-1) 0',
  },
])

export const menuDivider = style({
  height: '1px',
  backgroundColor: 'var(--border)',
  margin: 'var(--space-1) 0',
  flexShrink: 0,
})

export const menuEmpty = style({
  padding: 'var(--space-3)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  textAlign: 'center',
})

export const menuFooter = style({
  borderTop: '1px solid var(--border)',
  padding: 'var(--space-1) 0',
  flexShrink: 0,
})
