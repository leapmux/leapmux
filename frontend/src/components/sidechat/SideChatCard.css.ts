import { globalStyle, style } from '@vanilla-extract/css'
import { axisChipBar } from '~/components/chat/composer/composer.css'
import { trigger as launcherTrigger } from '~/components/shell/LauncherModelPicker.css'
import { appUiSurfaceReset } from '~/styles/appUiSurface.css'

export const card = style({
  ...appUiSurfaceReset,
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
  minHeight: 0,
  padding: 'var(--space-2) var(--space-3)',
  color: 'var(--foreground)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-7)',
  lineHeight: 1.45,
  whiteSpace: 'normal',
  userSelect: 'text',
  cursor: 'default',
  outline: 'none',
})

/** The floating layer draws the surface around the card. */
export const cardFloating = style({
  border: 'none',
  borderRadius: 0,
  backgroundColor: 'transparent',
  maxHeight: '100%',
  padding: 0,
})

export const header = style({
  display: 'flex',
  // One half of a split diff on a phone has no room for the title and the buttons in one line.
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
  flexShrink: 0,
})

export const title = style({ flexShrink: 0 })

export const collapsedQuestion = style({
  color: 'var(--muted-foreground)',
  minWidth: 0,
  flex: '1 1 0',
})

export const headerActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  marginInlineStart: 'auto',
  flexShrink: 0,
})

/** The conversation without the header of the card. */
export const view = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
  minHeight: 0,
})

export const scroll = style({
  minWidth: 0,
  minHeight: 0,
  maxHeight: 'min(25rem, 45vh)',
  overflowY: 'auto',
})

export const scrollContent = style({ display: 'flex', flexDirection: 'column', gap: 'var(--space-2)', minWidth: 0 })

/** The parent limits the height, as in the floating card and in the tab. */
export const scrollFill = style({ maxHeight: 'none', flex: '0 1 auto' })

export const sourceBadge = style({ alignSelf: 'flex-start' })

export const source = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  minWidth: 0,
  padding: 'var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--muted)',
  flexShrink: 0,
})

export const sourceLocation = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const excerpt = style({
  display: '-webkit-box',
  WebkitBoxOrient: 'vertical',
  WebkitLineClamp: 3,
  overflow: 'hidden',
  color: 'var(--muted-foreground)',
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
})

export const excerptCode = style({ fontFamily: 'var(--font-mono)', fontSize: 'var(--text-8)' })

export const note = style({ color: 'var(--muted-foreground)', fontSize: 'var(--text-8)' })

export const turn = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
  flexShrink: 0,
})

export const question = style({
  alignSelf: 'stretch',
  marginInlineStart: 'min(var(--space-12), 15%)',
  padding: 'var(--space-1) var(--space-3)',
  borderRadius: 'var(--radius-large)',
  backgroundColor: 'var(--muted)',
  minWidth: 0,
  overflowWrap: 'anywhere',
})

export const answer = style({ minWidth: 0, overflowWrap: 'anywhere' })

export const turnFooter = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minHeight: '1.75rem',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})

export const provider = style({ display: 'inline-flex', flexShrink: 0 })

export const turnActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  marginInlineStart: 'auto',
})

/** The reason can be the error of an agent, which has line breaks. */
export const failure = style({ margin: 0, color: 'var(--danger-text)', overflowWrap: 'anywhere', whiteSpace: 'pre-wrap' })

export const notice = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexShrink: 0,
})

export const composer = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  flexShrink: 0,
  minWidth: 0,
})

export const editor = style({ flex: '1 1 auto', minWidth: 0 })

export const footer = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  flexShrink: 0,
  minWidth: 0,
})

/** The menus have the border of the picker beside them. */
export const menus = style({ display: 'contents' })

globalStyle(`${menus} .${launcherTrigger}, ${menus} .${axisChipBar}`, { border: '1px solid var(--border)', minWidth: 0 })

export const footerActions = style({
  display: 'flex',
  gap: 'var(--space-2)',
  marginInlineStart: 'auto',
})
