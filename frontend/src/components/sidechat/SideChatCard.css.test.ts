import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { extractStyleCallBlock } from '~/test-support/styleSource'

const source = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'SideChatCard.css.ts'),
  'utf8',
)

describe('SideChatCard.css', () => {
  it('keeps the line breaks of an agent error, and breaks a long line of it inside the card', () => {
    const failure = extractStyleCallBlock(source, 'failure')
    expect(failure).toContain(`whiteSpace: 'pre-wrap'`)
    expect(failure).toContain(`overflowWrap: 'anywhere'`)
  })
})
