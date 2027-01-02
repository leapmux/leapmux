import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { extractStyleCallBlock } from '~/test-support/styleSource'

const source = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'SideChatsTabView.css.ts'),
  'utf8',
)

describe('SideChatsTabView.css', () => {
  it('gives the title of a narrow tab a whole row, and the search the rest of the row with the scope', () => {
    expect(extractStyleCallBlock(source, 'titleNarrow')).toContain(`flexBasis: '100%'`)
    expect(extractStyleCallBlock(source, 'searchNarrow')).toContain(`flex: '1 1 0'`)
  })
})
