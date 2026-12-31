import { globalStyle, style } from '@vanilla-extract/css'
import { axisChipBar } from '~/components/chat/composer/composer.css'

/** The three inline choice chips inside a role agent row. */
export const chips = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flex: 1,
  minWidth: 0,
})

// Match LauncherModelPicker's `--space-1` horizontal padding so wrapped chips align flush-left with row 1.
globalStyle(`${chips} .${axisChipBar}`, {
  paddingInline: 'var(--space-1)',
})
