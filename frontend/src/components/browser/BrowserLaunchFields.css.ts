import { style } from '@vanilla-extract/css'
import { narrowLauncher } from '~/components/shell/TabLauncher.css'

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
