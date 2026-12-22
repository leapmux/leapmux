import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { extractStyleCallBlock } from '~/test-support/styleSource'

const source = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'AppShell.css.ts'),
  'utf8',
)

describe('AppShell.css', () => {
  it('clears Oat tabpanel padding and fade-in-up animation on tilePane', () => {
    const pane = extractStyleCallBlock(source, 'tilePane')
    expect(pane).toContain('padding: 0')
    expect(pane).toContain('animation: \'none\'')
  })

  // The mobile layout renders the content without `tile` of `./Tile.css.ts`.
  it('keeps the z-index of the content inside mobileTilePaneSlot', () => {
    expect(extractStyleCallBlock(source, 'mobileTilePaneSlot')).toContain('isolation: \'isolate\'')
  })
})
