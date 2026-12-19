import { style } from '@vanilla-extract/css'
import { statusDot } from '~/styles/shared.css'
import { statusDotWarning } from '~/styles/statusDot.css'

export const attentionDot = style([
  statusDot,
  statusDotWarning,
  {
    display: 'block',
    marginInlineStart: 'auto',
  },
])
