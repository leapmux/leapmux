import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { extractStyleCallBlock } from '~/test-support/styleSource'

const source = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'richMarkdownCard.css.ts'),
  'utf8',
)

describe('richMarkdownCard.css', () => {
  it('wraps header actions without crushing the leading controls in narrow panes', () => {
    const headerBlock = extractStyleCallBlock(source, 'header')
    expect(headerBlock).toContain(`flexWrap: 'wrap'`)

    const leftBlock = extractStyleCallBlock(source, 'headerLeft')
    expect(leftBlock).toContain('flexShrink: 0')

    const rightBlock = extractStyleCallBlock(source, 'headerRight')
    expect(rightBlock).toContain(`flexWrap: 'wrap'`)
    expect(rightBlock).toContain(`marginInlineStart: 'auto'`)
  })
})
