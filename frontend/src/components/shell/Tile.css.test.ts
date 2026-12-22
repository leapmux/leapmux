import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { extractStyleCallBlock } from '~/test-support/styleSource'

const source = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'Tile.css.ts'),
  'utf8',
)

describe('Tile.css', () => {
  // A `z-index` in a tile is above 9 for the toolbar of a file and for the scroll
  // rail of a chat. The Full View of the launcher covers all tiles at 9.
  it('keeps the z-index of the content inside the tile', () => {
    expect(extractStyleCallBlock(source, 'tile')).toContain(`isolation: 'isolate'`)
  })
})
