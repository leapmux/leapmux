import { style } from '@vanilla-extract/css'
import { popoverMenuClamp, popoverStructuredMenu, touchScrollContain } from '~/styles/popover.css'
import { controlReset } from '~/styles/shared.css'
import { iconButtonHover } from '~/styles/tokens'

export const panel = style([
  popoverMenuClamp,
  popoverStructuredMenu,
  {
    'width': '352px',
    'height': '380px',
    'maxHeight': 'min(380px, calc(100dvh - 16px))',
    'gap': 0,
    'color': 'var(--foreground)',
    '@media': {
      '(max-width: 640px)': {
        width: 'calc(100vw - 16px)',
        maxWidth: 'calc(100vw - 16px)',
      },
    },
  },
])

export const searchBar = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: 'var(--space-2) var(--space-2) var(--space-1)',
})

export const search = style({
  'flex': 1,
  'minWidth': 0,
  'height': '32px',
  'margin': 0,
  'padding': '0 var(--space-2)',
  'borderRadius': 'var(--radius-medium)',
  'fontSize': 'var(--text-7)',
  '@media': {
    '(pointer: coarse), (max-width: 640px)': {
      fontSize: '16px',
      height: '36px',
    },
  },
})

export const categories = style({
  display: 'grid',
  gridAutoFlow: 'column',
  gridAutoColumns: 'minmax(0, 1fr)',
  gap: '1px',
  padding: 'var(--space-1) var(--space-2) var(--space-2)',
  backgroundColor: 'transparent',
  borderRadius: 0,
  border: 'none',
  borderBottom: '1px solid var(--border)',
})

const choice = style([
  controlReset,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'justifyContent': 'center',
    'cursor': 'pointer',
    ':hover': iconButtonHover,
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-2px',
    },
  },
])

export const category = style([choice, {
  height: '30px',
  border: 'none',
  borderRadius: 'var(--radius-pill)',
  boxShadow: 'none',
  color: 'var(--muted-foreground)',
  selectors: {
    '&[aria-selected="true"]': {
      color: 'var(--foreground)',
      backgroundColor: 'var(--sidebar-selected)',
    },
  },
}])

export const grid = style([touchScrollContain, {
  flex: '1 1 auto',
  minHeight: 0,
  overflowY: 'auto',
  padding: 'var(--space-1)',
  scrollPadding: 'var(--space-1)',
}])

export const gridRow = style({
  display: 'grid',
  gridTemplateColumns: 'repeat(8, minmax(0, 1fr))',
  justifyItems: 'center',
  paddingBlock: '1px',
})

const gridCell = style([
  choice,
  {
    'height': '36px',
    'borderRadius': 'var(--radius-medium)',
    'selectors': {
      '&[aria-selected="true"]': {
        backgroundColor: 'var(--primary)',
        color: 'var(--primary-foreground)',
      },
    },
    '@media': {
      '(pointer: coarse), (max-width: 640px)': {
        height: '42px',
      },
    },
  },
])

export const emojiCell = style([gridCell, {
  'width': 'min(36px, 100%)',
  'lineHeight': 1,
  'fontSize': '22px',
  '@media': {
    '(pointer: coarse), (max-width: 640px)': {
      width: 'min(42px, 100%)',
    },
  },
}])

export const unicodeCell = style([gridCell, {
  boxSizing: 'border-box',
  width: '100%',
  fontSize: '18px',
  lineHeight: 1.4,
  // The symbol font draws arrows just below the center of its line box.
  paddingBottom: '2px',
}])

export const empty = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  justifyContent: 'center',
  gap: 'var(--space-2)',
  height: '100%',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-7)',
})

export const previewBar = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minHeight: '56px',
  padding: 'var(--space-2)',
  borderTop: '1px solid var(--border)',
  fontSize: 'var(--text-chrome)',
})

export const previewGlyph = style({
  fontSize: '26px',
  flexShrink: 0,
  lineHeight: 1,
})

export const prompt = style({
  color: 'var(--muted-foreground)',
})

export const details = style({
  display: 'flex',
  flexDirection: 'column',
  minWidth: 0,
  fontWeight: 500,
  lineHeight: 1.35,
})

export const shortcode = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  fontFamily: 'var(--font-mono)',
})
