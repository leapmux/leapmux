import type { ThemeVariant } from '~/styles/themes'
import { createVar, globalStyle, style } from '@vanilla-extract/css'
import { declareAppLayers } from '~/styles/layers'
import { DARK_VARIANTS, LIGHT_VARIANTS, resolveVariant } from '~/styles/themes'
import { defaultTheme } from '~/styles/themes/default'
import { darkVariantSelector, lightVariantSelector } from '~/styles/variantSelectors'
import { confirmButtonColors } from './confirmButtonColors'

const { oatOverride } = declareAppLayers()
const fill = createVar()
const hover = createVar()

function declareColors(selector: string, variant: ThemeVariant) {
  const colors = confirmButtonColors(variant.palette)
  globalStyle(selector, {
    vars: { [fill]: colors.fill, [hover]: colors.hover },
  })
}

declareColors('html', resolveVariant(defaultTheme, undefined, 'light'))
for (const variant of LIGHT_VARIANTS)
  declareColors(lightVariantSelector(variant), variant)
for (const variant of DARK_VARIANTS)
  declareColors(darkVariantSelector(variant), variant)

// Keep custom controls such as the settings reset link above the Oat layer.
export const button = style({})
const solidDanger = `button.${button}[type="button"][data-variant="danger"]:not(.outline, .ghost)`
globalStyle(solidDanger, {
  '@layer': {
    [oatOverride]: { backgroundColor: fill, borderColor: fill },
  },
})
globalStyle(`${solidDanger}:hover:not(:disabled)`, {
  '@layer': {
    [oatOverride]: { backgroundColor: hover },
  },
})

// Both labels occupy one cell, so a state change cannot move adjacent controls.
export const labels = style({
  display: 'inline-grid',
  gap: 'inherit',
})

export const label = style({
  gridArea: '1 / 1',
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  gap: 'inherit',
  selectors: {
    '&[aria-hidden="true"]': { visibility: 'hidden' },
  },
})
