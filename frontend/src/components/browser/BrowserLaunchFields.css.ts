import { style } from '@vanilla-extract/css'
import { narrowLauncher } from '~/components/shell/TabLauncher.css'

const ultraNarrowUrlRow = '(width < 380px)'

export const urlRow = style({
  'display': 'flex',
  'alignItems': 'flex-end',
  'gap': 'var(--space-2)',
  'minWidth': 0,
  '@container': {
    [ultraNarrowUrlRow]: {
      flexDirection: 'column',
      alignItems: 'stretch',
    },
  },
})

export const urlField = style({
  flex: '1 1 auto',
  minWidth: 0,
})

export const openButton = style({
  'flexShrink': 0,
  '@container': {
    [ultraNarrowUrlRow]: {
      alignSelf: 'flex-end',
    },
  },
})

export const endpointRow = style({
  'display': 'grid',
  'gridTemplateColumns': 'repeat(2, minmax(0, 1fr))',
  'gap': 'var(--space-2)',
  'minWidth': 0,
  '@container': {
    [narrowLauncher]: {
      gridTemplateColumns: 'minmax(0, 1fr)',
    },
  },
})

export const networkDetails = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'start',
  gap: 'var(--space-2)',
})

export const networkDetailsButton = style({
  'display': 'none',
  '@container': {
    [narrowLauncher]: { display: 'block' },
  },
})

/** The note under the fields that says where the URL resolves. */
export const networkNote = style({
  'margin': 0,
  'fontSize': 'var(--text-8)',
  'color': 'var(--muted-foreground)',
  '@container': {
    [narrowLauncher]: {
      selectors: {
        [`${networkDetails}[data-expanded="false"] &`]: { display: 'none' },
      },
    },
  },
})
