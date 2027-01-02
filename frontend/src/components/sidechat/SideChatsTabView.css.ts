import { style } from '@vanilla-extract/css'

export const root = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  height: '100%',
  minWidth: 0,
  minHeight: 0,
  overflow: 'hidden',
  background: 'var(--background)',
})

export const header = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  borderBottom: '1px solid var(--border)',
  flexShrink: 0,
})

export const title = style({ margin: 0, fontSize: 'var(--text-6)', fontWeight: 600, marginInlineEnd: 'auto' })

/** On a narrow tab, the title gets a line of its own above the search and the scope. */
export const titleNarrow = style({ flexBasis: '100%' })

export const search = style({
  height: '28px',
  minWidth: '8rem',
  flex: '0 1 14rem',
  padding: '0 var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-8)',
})

export const searchNarrow = style({ flex: '1 1 0' })

/** The list and the detail. A narrow tab shows one of them over the whole area. */
export const panes = style({
  position: 'relative',
  display: 'flex',
  flex: 1,
  minWidth: 0,
  minHeight: 0,
})

export const list = style({
  display: 'flex',
  flexDirection: 'column',
  flexShrink: 0,
  minWidth: 0,
  minHeight: 0,
  overflowY: 'auto',
  padding: 'var(--space-1)',
  borderRight: '1px solid var(--border)',
})

export const narrowPane = style({ position: 'absolute', inset: 0, width: '100%', borderRight: 'none' })

/** The pane stays in the layout while it is hidden, so that it keeps its scroll position. */
export const hiddenPane = style({ visibility: 'hidden', pointerEvents: 'none' })

export const rows = style({ listStyle: 'none', margin: 0, padding: 0 })

export const row = style({
  'all': 'unset',
  'boxSizing': 'border-box',
  'display': 'grid',
  'gridTemplateColumns': 'auto minmax(0, 1fr) auto',
  'columnGap': 'var(--space-2)',
  'alignItems': 'center',
  'width': '100%',
  'padding': 'var(--space-2)',
  'borderRadius': 'var(--radius-medium)',
  'cursor': 'pointer',
  'fontSize': 'var(--text-7)',
  'color': 'var(--foreground)',
  ':hover': { backgroundColor: 'var(--faint)' },
  ':focus-visible': { outline: '2px solid var(--ring)', outlineOffset: '-2px' },
  'selectors': {
    '&[aria-current="true"]': { backgroundColor: 'var(--muted)' },
  },
})

export const rowIcon = style({ display: 'inline-flex', color: 'var(--muted-foreground)' })

export const rowSecondary = style({
  gridColumn: 2,
  minWidth: 0,
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})

export const rowAge = style({ color: 'var(--muted-foreground)', fontSize: 'var(--text-8)', whiteSpace: 'nowrap', textAlign: 'right' })

export const rowBadge = style({ gridColumn: 3, justifySelf: 'end' })

export const message = style({
  margin: 0,
  padding: 'var(--space-2)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  overflowWrap: 'anywhere',
})

export const failure = style([message, {
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  color: 'var(--danger-text)',
}])

export const loadMore = style({ alignSelf: 'center', margin: 'var(--space-2)' })

export const detail = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minWidth: 0,
  minHeight: 0,
  outline: 'none',
})

export const detailHeader = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
  padding: 'var(--space-2) var(--space-3)',
  borderBottom: '1px solid var(--border)',
  flexShrink: 0,
})

/** On a narrow tab, the title gets a line of its own under the buttons. */
export const detailHeaderNarrow = style({ flexWrap: 'wrap' })

export const detailTitle = style({ display: 'flex', alignItems: 'center', gap: 'var(--space-2)', minWidth: 0, fontWeight: 600 })

export const detailTitleNarrow = style({ order: 1, flexBasis: '100%' })

export const detailActions = style({ display: 'flex', alignItems: 'center', gap: 'var(--space-1)', marginInlineStart: 'auto', flexShrink: 0 })

export const detailBody = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  flex: 1,
  minWidth: 0,
  minHeight: 0,
  padding: 'var(--space-3)',
})

export const labeled = style({ display: 'inline-flex', alignItems: 'center', gap: 'var(--space-1)' })
