import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { extractStyleCallBlock } from '~/test-support/styleSource'

const source = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'CloseTabTreeDialog.css.ts'),
  'utf8',
)

describe('CloseTabTreeDialog.css', () => {
  // A bullet lies in the padding of its list. The dialog content scrolls, so it
  // clips each bullet that needs more room than this padding.
  it('leaves room for the whole bullet of each tab in the scrolling content', () => {
    expect(extractStyleCallBlock(source, 'content')).toContain(`overflowY: 'auto'`)
    expect(extractStyleCallBlock(source, 'tabs')).toContain(`paddingInlineStart: 'var(--space-6)'`)
  })
})
