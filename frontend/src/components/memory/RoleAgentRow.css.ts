import { style } from '@vanilla-extract/css'
import { breakpoints, iconButtonHover } from '~/styles/tokens'

const narrow = `(max-width: ${breakpoints.sm - 1}px)`

export const fieldset = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
  margin: 0,
  padding: 0,
  border: 'none',
})

export const legend = style({
  marginBottom: 'var(--space-1)',
  padding: 0,
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--muted-foreground)',
})

export const list = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
})

/** One agent row card inside **Starts with**. */
export const row = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  minWidth: 0,
  padding: 'var(--space-2)',
  backgroundColor: 'var(--background)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
})

export const rowDragging = style({
  opacity: 0.5,
})

export const rowTop = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const handle = style({
  'flexShrink': 0,
  'alignSelf': 'center',
  'color': 'var(--muted-foreground)',
  '@media': {
    // On phones, rows reorder through Move Up / Move Down in the row menu.
    [narrow]: { display: 'none' },
  },
})

export const rowActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
  marginInlineStart: 'auto',
})

export const removeButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  width: '26px',
  height: '26px',
  padding: 0,
  borderRadius: 'var(--radius-medium)',
  border: '1px solid transparent',
  backgroundColor: 'transparent',
  color: 'var(--muted-foreground)',
  cursor: 'pointer',
  flexShrink: 0,
  selectors: {
    '&:hover:not(:disabled)': iconButtonHover,
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
    '&:disabled': {
      opacity: 0.4,
      cursor: 'default',
    },
  },
})

export const summary = style({
  'margin': 0,
  'paddingInlineStart': 'var(--space-1)',
  'fontSize': 'var(--text-8)',
  'color': 'var(--muted-foreground)',
  'overflowWrap': 'anywhere',
  '@media': {
    [narrow]: { paddingInlineStart: 0 },
  },
})

export const summaryWithHandle = style([summary, {
  'paddingInlineStart': 'calc(24px + var(--space-1))',
  '@media': {
    [narrow]: { paddingInlineStart: 0 },
  },
}])

export const addButtonWrap = style({
  alignSelf: 'flex-start',
})

// ---- Submenus (Machines and Systems) ----

export const subPanel = style({
  minWidth: '220px',
  maxWidth: '280px',
  padding: 'var(--space-2)',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
})

export const subTitle = style({
  padding: '2px var(--space-1)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--muted-foreground)',
})

export const checkList = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  maxHeight: '200px',
  overflowY: 'auto',
})

export const checkRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-1)',
  borderRadius: 'var(--radius-small)',
  fontSize: 'var(--text-7)',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--accent)',
    },
  },
})

export const checkInput = style({
  margin: 0,
  flexShrink: 0,
})

export const checkLabel = style({
  flex: 1,
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const offlineTag = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const subDivider = style({
  border: 'none',
  borderTop: '1px solid var(--border)',
  margin: 'var(--space-1) 0',
})

export const patternSection = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  padding: '0 var(--space-1)',
})

export const patternLabel = style({
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--muted-foreground)',
})

export const patternInput = style({
  width: '100%',
  margin: 0,
  fontSize: 'var(--text-7)',
})

export const patternHint = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})
