import { style as createStyle } from '@vanilla-extract/css'
import { breakpoints } from '~/styles/tokens'

export const pickerInline = createStyle({
  'display': 'flex',
  'flexDirection': 'column',
  'minWidth': 0,
  'height': 'clamp(280px, 46dvh, 420px)',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      height: 'clamp(260px, 44dvh, 360px)',
    },
  },
})

export const pickerFill = createStyle({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minWidth: 0,
  minHeight: 0,
})
