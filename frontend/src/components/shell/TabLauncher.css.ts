import { style } from '@vanilla-extract/css'

export const panel = style({
  containerType: 'inline-size',
  flex: '1 1 auto',
  width: '100%',
  minWidth: 0,
  minHeight: 0,
  overflow: 'auto',
  overscrollBehavior: 'contain',
  color: 'var(--foreground)',
  background: 'var(--background)',
  overflowWrap: 'anywhere',
  paddingBottom: 'env(safe-area-inset-bottom)',
  selectors: {
    '&[data-full="true"]': {
      position: 'fixed',
      inset: 0,
      height: '100dvh',
      zIndex: 50,
    },
  },
})
export const content = style({
  'display': 'flex',
  'flexDirection': 'column',
  'alignItems': 'stretch',
  'gap': 'var(--space-3)',
  'margin': 'clamp(0px, 6vh, 64px) auto',
  'width': 'min(100%, 680px)',
  'padding': 'var(--space-4)',
  '@container': {
    '(max-width: 559px)': { padding: 'var(--space-2)', marginBlock: 'var(--space-2)' },
  },
})
export const line = style({
  'display': 'flex',
  'flexWrap': 'wrap',
  'alignItems': 'center',
  'gap': 'var(--space-2)',
  'minWidth': 0,
  '@container': {
    '(max-width: 319px)': { flexDirection: 'column', alignItems: 'stretch' },
  },
})
export const prompt = style({
  'width': '100%',
  'minHeight': 'clamp(88px, 17vh, 160px)',
  'resize': 'vertical',
  'font': 'inherit',
  'padding': 'var(--space-3)',
  'background': 'var(--card)',
  'color': 'var(--foreground)',
  'border': '1px solid var(--border)',
  'borderRadius': 'var(--radius-medium)',
  'lineHeight': 1.5,
  ':focus-visible': { outline: '2px solid var(--ring)' },
})
export const folders = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  paddingBlock: 'var(--space-3)',
  borderBlock: '1px solid var(--border)',
  minWidth: 0,
})
export const path = style({
  flex: '1 1 160px',
  minWidth: 0,
  overflowWrap: 'anywhere',
  fontFamily: 'var(--font-mono)',
})
export const picker = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
  overflow: 'auto',
})
export const actions = style([
  line,
  {
    'justifyContent': 'flex-end',
    'paddingBlock': 'var(--space-2)',
    'backgroundColor': 'var(--background)',
    '@container': {
      '(max-width: 559px)': { flexDirection: 'column', alignItems: 'stretch' },
    },
  },
])
export const choices = style({
  'display': 'grid',
  'gridTemplateColumns': 'repeat(2, minmax(0, 1fr))',
  'gap': 'var(--space-3)',
  '@container': {
    '(max-width: 559px)': { gridTemplateColumns: 'minmax(0, 1fr)' },
  },
})
export const hint = style({ color: 'var(--muted-foreground)', fontSize: 'var(--text-7)' })
export const form = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  minWidth: 0,
})
