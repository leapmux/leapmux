import { describe, expect, it } from 'vitest'
import { contrast } from './colorMath'
import { sidebarVarsForVariant } from './sidebarPalette'
import { ALL_VARIANTS } from './themes'

describe('sidebarVarsForVariant', () => {
  it.each(ALL_VARIANTS)('keeps hover, selection and foregrounds distinct in $id', (variant) => {
    const colors = sidebarVarsForVariant(variant)
    const card = variant.palette['--card']!
    const fills = [
      card,
      colors['--sidebar-hover'],
      colors['--sidebar-selected'],
      colors['--sidebar-selected-hover'],
    ]
    let previous = 0
    for (const fill of fills) {
      const ratio = contrast(fill, card)
      expect(ratio).toBeGreaterThan(previous)
      previous = ratio
      for (const token of [
        '--sidebar-text',
        '--sidebar-meta',
        '--sidebar-added',
        '--sidebar-deleted',
        '--sidebar-untracked',
      ] as const)
        expect(contrast(colors[token], fill), token).toBeGreaterThanOrEqual(4.5)
      for (const token of ['--sidebar-icon', '--sidebar-focus'] as const)
        expect(contrast(colors[token], fill), token).toBeGreaterThanOrEqual(3)
    }
    // TabTypeIcon also paints its working comet frame with `--sidebar-icon` over `--background` in the tab bar.
    expect(contrast(colors['--sidebar-icon'], variant.palette['--background']!), '--sidebar-icon on --background')
      .toBeGreaterThanOrEqual(3)
  })
})
