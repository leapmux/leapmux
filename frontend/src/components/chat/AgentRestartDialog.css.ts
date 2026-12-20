import { globalStyle, style } from '@vanilla-extract/css'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { body, closeButton, header } from '~/components/common/Dialog.css'
import { pillGroup, pillOption, selectionLabel, selectionLabels } from '~/components/common/PillGroup.css'
import { breakpoints } from '~/styles/tokens'

const compact = `(max-width: ${breakpoints.sm - 1}px) and (max-height: 650px)`

export const restartDialog = style({
  selectors: {
    'dialog&:modal': {
      position: 'fixed',
      top: 'calc(max(0px, var(--vv-shift, 0px)) + env(safe-area-inset-top, 0px))',
      bottom: 'calc(100dvh - var(--vvh, 100dvh) - max(0px, var(--vv-shift, 0px)) + env(safe-area-inset-bottom, 0px))',
      maxHeight: 'calc(var(--vvh, 100dvh) - env(safe-area-inset-top, 0px) - env(safe-area-inset-bottom, 0px) - var(--space-4))',
      minWidth: 0,
      width: 'min(32rem, calc(100dvw - var(--space-4)))',
    },
  },
})

// Keep the impact and cleanup disclosures above the actions on a short phone.
globalStyle(`${restartDialog} > .${header}`, {
  '@media': {
    [compact]: { padding: 'var(--space-3) var(--space-3) 0' },
  },
})
globalStyle(`${restartDialog} > .${header} > h2`, {
  '@media': {
    [compact]: { fontSize: 'var(--text-6)' },
  },
})
globalStyle(`${restartDialog} .${closeButton}`, {
  '@media': {
    [compact]: { top: 'var(--space-3)', right: 'var(--space-3)' },
  },
})
globalStyle(`${restartDialog} > .${body}`, {
  '@media': {
    [compact]: { padding: 'var(--space-3)' },
  },
})

export const restartBody = style({
  'display': 'flex',
  'flexDirection': 'column',
  'overflowY': 'auto',
  'overflowWrap': 'anywhere',
  'minHeight': 0,
  'gap': 'var(--space-3)',
  'fontSize': 'var(--text-7)',
  '@media': {
    [compact]: {
      fontSize: 'var(--text-8)',
      lineHeight: 1.4,
      gap: 'var(--space-2)',
    },
  },
})

globalStyle(`${restartDialog} > .${body} > .${restartBody}`, {
  '@media': {
    [compact]: {
      marginInline: 'calc(-1 * var(--space-3))',
      paddingInline: 'var(--space-3)',
    },
  },
})
globalStyle(`${restartBody} > *`, { flexShrink: 0 })

export const restartFooter = style([
  actionsFooter,
  { flexShrink: 0 },
])
globalStyle(`${restartDialog} > .${body} > .${restartFooter}`, {
  '@media': {
    [compact]: { paddingBlockStart: 'var(--space-2)' },
  },
})
export const scopes = style({ padding: '1px' })
globalStyle(`${scopes} ${pillGroup}, ${scopes} ${selectionLabels}`, { width: '100%' })
globalStyle(`${scopes} ${pillOption}, ${scopes} ${selectionLabel}`, {
  flex: '1 1 0',
  height: 'auto',
  paddingInline: 'var(--space-1)',
  whiteSpace: 'pre-line',
  overflowWrap: 'anywhere',
})
export const muted = style({ color: 'var(--muted-foreground)' })
export const warning = style({
  backgroundColor: 'var(--lm-warning-subtle)',
  color: 'var(--warning-text)',
  borderRadius: 'var(--radius-medium)',
  padding: 'var(--space-2)',
})
export const targetList = style({
  listStyle: 'none',
  padding: 0,
  marginBlock: 'var(--space-2)',
  display: 'grid',
  gap: 'var(--space-3)',
})
export const row = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
})
export const target = style({
  display: 'grid',
  flex: 1,
  minWidth: 0,
  gap: 'var(--space-1)',
})
