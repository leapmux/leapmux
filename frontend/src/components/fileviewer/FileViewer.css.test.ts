import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { extractStyleCallBlock } from '~/test-support/styleSource'

const source = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'FileViewer.css.ts'),
  'utf8',
)

describe('FileViewer.css', () => {
  it('uses var(--warning-text) for truncationWarning text color', () => {
    const block = extractStyleCallBlock(source, 'truncationWarning')
    expect(block).toContain('var(--warning-text)')
    expect(block).not.toMatch(/['"]var\(--warning\)['"]/)
  })

  it('uses var(--danger-text) for errorState text color', () => {
    const block = extractStyleCallBlock(source, 'errorState')
    expect(block).toContain('var(--danger-text)')
    expect(block).not.toMatch(/['"]var\(--danger\)['"]/)
  })
})
