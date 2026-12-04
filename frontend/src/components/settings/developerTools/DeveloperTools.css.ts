import { globalStyle, style } from '@vanilla-extract/css'

export const panel = style({
  display: 'grid',
  gap: 'var(--space-4)',
  minWidth: 0,
  maxWidth: '100%',
  overflowWrap: 'anywhere',
  color: 'var(--foreground)',
})
export const card = style({
  display: 'grid',
  gridTemplateColumns: 'minmax(0, 1fr)',
  gap: 'var(--space-2)',
  minWidth: 0,
  margin: 0,
  padding: 'var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  background: 'var(--card)',
})
export const inlineAction = style({ alignSelf: 'flex-start' })

export const actions = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
})
export const choice = style({
  display: 'flex',
  alignItems: 'baseline',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  cursor: 'pointer',
})
// Oat draws the checked mark. Mixed needs its own mark.
globalStyle(`${choice} input[type="checkbox"]:indeterminate`, {
  backgroundColor: 'var(--primary)',
  borderColor: 'var(--primary)',
})
globalStyle(`${choice} input[type="checkbox"]:indeterminate::after`, {
  content: '""',
  position: 'absolute',
  insetBlockStart: '50%',
  insetInline: '20%',
  blockSize: '2px',
  transform: 'translateY(-50%)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--primary-foreground)',
})
export const profileList = style({
  marginBlockStart: 'var(--space-1)',
  paddingInlineStart: 'var(--space-3)',
})
globalStyle(`${profileList} > :not(summary)`, { marginBlockStart: 'var(--space-2)' })
export const metadata = style({ color: 'var(--muted-foreground)', fontSize: 'var(--text-7)', fontWeight: 'var(--font-normal)' })
export const pre = style({
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
  maxWidth: '100%',
  padding: 'var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--muted)',
  color: 'var(--foreground)',
})
export const item = style({ minWidth: 0, borderBlockStart: '1px solid var(--border)', paddingBlock: 'var(--space-2)' })
export const shellFamily = style([
  item,
  { display: 'grid', gridTemplateColumns: 'minmax(0, 1fr)', gap: 'var(--space-1)' },
])
globalStyle(`${panel} :is(h3,h4,p,ul,pre)`, { marginBlock: 0 })
globalStyle(`${panel} :is(h3,h4)`, { fontSize: 'var(--text-6)', lineHeight: 1.4 })
globalStyle(`${panel} h3[tabindex="-1"]`, { justifySelf: 'start', maxWidth: '100%' })
globalStyle(`${panel} summary`, { cursor: 'pointer' })
globalStyle(`${panel} button`, { whiteSpace: 'normal' })

export const controls = style({
  display: 'grid',
  gap: 'var(--space-3)',
  minWidth: 0,
  margin: 0,
  padding: 0,
  border: 0,
})
