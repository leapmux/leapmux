import { style } from '@vanilla-extract/css'
import { fieldTrigger } from '~/styles/shared.css'

export const trigger = style([
  fieldTrigger,
  {
    justifyContent: 'space-between',
    gap: 'var(--space-2)',
    width: '100%',
    padding: 'var(--space-2) var(--space-3)',
    textAlign: 'left',
    selectors: {
      '&:hover:not(:disabled)': {
        borderColor: 'var(--muted-foreground)',
      },
    },
  },
])
