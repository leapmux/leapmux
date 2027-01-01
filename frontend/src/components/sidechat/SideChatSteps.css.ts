import { globalStyle, style } from '@vanilla-extract/css'
import { bandMessage } from '~/components/chat/messageStyles.css'
import { toolUseTitle } from '~/components/chat/toolStyles.css'

export const steps = style({ display: 'flex', flexDirection: 'column', gap: 'var(--space-1)', minWidth: 0 })

/** A quiet button in the line of the text, so it does not compete with the answer. */
export const toggle = style({
  'alignSelf': 'flex-start',
  'display': 'inline-flex',
  'alignItems': 'center',
  'gap': 'var(--space-1)',
  'minHeight': '1.5rem',
  'padding': 0,
  'border': 'none',
  'background': 'none',
  'color': 'var(--muted-foreground)',
  'fontSize': 'var(--text-8)',
  'fontWeight': 'var(--font-normal)',
  'cursor': 'pointer',
  ':hover': { color: 'var(--foreground)' },
})

export const list = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
  maxHeight: '40vh',
  overflowY: 'auto',
  overscrollBehavior: 'contain',
  padding: 'var(--space-2)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.45,
})

/** The chat gives its text rows the height of a band, which is too much for a list of steps. */
globalStyle(`${list} .${bandMessage}`, { paddingBlock: 0, lineHeight: 'inherit' })

export const notice = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})

/** What the helper does now, and for how long. */
export const activity = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
  minHeight: '1.5rem',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})

export const activityDot = style({ backgroundColor: 'var(--warning)', flexShrink: 0 })

export const activityText = style({
  flex: '1 1 auto',
  minWidth: 0,
  whiteSpace: 'nowrap',
})

globalStyle(`${activityText} .${toolUseTitle}`, { alignItems: 'center' })

export const elapsed = style({ flexShrink: 0, fontVariantNumeric: 'tabular-nums' })
