import { style } from '@vanilla-extract/css'
import { overlineProperties } from '~/styles/shared.css'

// The pick popover of a Browser tab and of a Computer tab.

/**
 * The popover of a pick: a floating card in the page area, at the element.
 * The pane's script places it; its size follows the area, so a small tile
 * scrolls it rather than cutting it off.
 */
export const pickPopover = style({
  position: 'absolute',
  zIndex: 3,
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  width: 'min(420px, calc(100% - 2 * var(--space-2)))',
  maxHeight: 'calc(100% - 2 * var(--space-2))',
  overflowY: 'auto',
  padding: 'var(--space-3)',
  borderRadius: 'var(--radius-large)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  boxShadow: 'var(--shadow-large)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-7)',
})

export const pickHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
})

export const pickTitle = style({
  ...overlineProperties,
})

export const pickHeaderActions = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

/** The element line: the role and name, then the ref. */
export const pickElement = style({
  display: 'flex',
  alignItems: 'baseline',
  gap: 'var(--space-3)',
  minWidth: 0,
})

export const pickElementText = style({
  fontWeight: 600,
  overflowWrap: 'anywhere',
  minWidth: 0,
})

export const pickRef = style({
  flexShrink: 0,
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})

export const pickCrop = style({
  alignSelf: 'flex-start',
  maxWidth: '100%',
  maxHeight: '160px',
  objectFit: 'contain',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--background)',
})

export const pickNote = style({
  width: '100%',
  minHeight: '64px',
  resize: 'vertical',
})

export const pickActions = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
})

/**
 * Queue, Steer, and Send: one group at the end of the row. When To: leaves no
 * room, the group wraps to the next line as a whole, so no button sits alone.
 */
export const pickSendButtons = style({
  display: 'flex',
  flexShrink: 0,
  gap: 'var(--space-2)',
  marginLeft: 'auto',
})
