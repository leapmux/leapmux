import { style } from '@vanilla-extract/css'
import { compactFleetQuery, detailHeader, machineButton } from '../fleetTable.css'

export * from '../fleetTable.css'

export const workerCol = style({
  width: '34%',
})

export const statusCell = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
})

export const checkingInline = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const agentDetailHeader = style([detailHeader, {
  alignItems: 'center',
}])

export const detailActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const kvList = style({
  'display': 'grid',
  'gridTemplateColumns': '120px minmax(0, 1fr)',
  'gap': 'var(--space-1) var(--space-3)',
  'margin': 0,
  'fontSize': 'var(--text-7)',
  '@container': {
    [compactFleetQuery]: {
      gridTemplateColumns: 'minmax(0, 1fr)',
      gap: 0,
    },
  },
})

export const kvTerm = style({
  color: 'var(--muted-foreground)',
})

export const kvValue = style({
  'margin': 0,
  'minWidth': 0,
  'overflowWrap': 'anywhere',
  '@container': {
    [compactFleetQuery]: {
      marginBottom: 'var(--space-2)',
    },
  },
})

export const agentCard = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-2)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-small)',
  background: 'var(--background)',
})

export const agentLine = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
  minWidth: 0,
})

export const agentToggle = style([machineButton, {
  width: 'auto',
}])

export const agentVersion = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const agentPath = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  minWidth: 0,
  maxWidth: '100%',
})

export const agentPathMono = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  minWidth: 0,
  maxWidth: '100%',
})

export const agentRefresh = style({
  marginInlineStart: 'auto',
})

export const mono = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  overflowWrap: 'anywhere',
})

export const entryList = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
})

export const entryLine = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const helpText = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})

// Override Oat's `[role="alert"] { display: flex; gap: var(--space-3) }` so the
// bold label flows inline with the error or hint and `alertLine` stacks below.
export const alertBlock = style({
  selectors: {
    '&[role="alert"]': {
      display: 'block',
    },
  },
})

export const alertLine = style({
  display: 'block',
  marginTop: '2px',
})

export const inlineError = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})
