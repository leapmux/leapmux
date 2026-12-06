import type { ThemeVariant } from '~/styles/themes'
import { paletteColorToHex } from './colorMath'
import { ensureContrast } from './contrastPalette'

export const KEY_MATERIAL_GROUP_VARS = [
  '--lm-key-material-group-a',
  '--lm-key-material-group-b',
] as const

export const KEY_MATERIAL_SOURCE_SLOTS = [
  'yellow',
  'brightBlue',
] as const

/** Derive the two positional key-material colors for one UI theme variant. */
export function keyMaterialVarsForVariant(variant: ThemeVariant): Record<(typeof KEY_MATERIAL_GROUP_VARS)[number], string> {
  const foreground = paletteColorToHex(variant.palette['--foreground']!)
  const surfaces = [
    variant.palette['--background']!,
    variant.palette['--card']!,
    variant.palette['--muted']!,
  ]
  return {
    '--lm-key-material-group-a': ensureContrast(variant.terminal.yellow, foreground, surfaces, 4.5),
    '--lm-key-material-group-b': ensureContrast(variant.terminal.brightBlue, foreground, surfaces, 4.5),
  }
}
