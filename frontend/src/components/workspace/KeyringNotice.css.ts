import { style } from '@vanilla-extract/css'
import { actionsFooter } from '~/components/common/actionsFooter.css'

export const notice = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-2)',
})

/** A warning that stays until its cause ends. The recovery key row of the settings uses it also. */
export const warningBanner = style({
  margin: 0,
  padding: 'var(--space-2) var(--space-3)',
  fontSize: 'var(--text-7)',
  lineHeight: 1.45,
  color: 'var(--warning-text)',
  backgroundColor: 'var(--lm-warning-subtle)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
})

export const actions = style([actionsFooter, { gap: 'var(--space-1)' }])

/** Both buttons fit in one row of the sidebar at its default width with this padding. A wider font wraps them. */
export const action = style({
  paddingInline: '6px',
  whiteSpace: 'nowrap',
})

/** The second paragraph of a dialog, which says when to choose the action. */
export const advice = style({
  color: 'var(--muted-foreground)',
})

export const recoveryKeyInput = style({
  width: '100%',
  minHeight: '6rem',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-7)',
  wordBreak: 'break-all',
})
