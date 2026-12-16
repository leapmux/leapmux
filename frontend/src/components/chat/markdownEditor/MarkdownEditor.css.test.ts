import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { extractBalancedBlock, extractStyleCallBlock } from '~/test-support/styleSource'

const source = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'MarkdownEditor.css.ts'),
  'utf8',
)

function extractGlobalStyleBlock(selectorSuffix: string): string {
  const needle = `globalStyle(\`$\{editorWrapper} ${selectorSuffix}\``
  const start = source.indexOf(needle)
  expect(start, `expected globalStyle for ${selectorSuffix}`).toBeGreaterThanOrEqual(0)
  const block = extractBalancedBlock(source, source.indexOf('(', start), '(', ')')
  expect(block).toBeDefined()
  return block!
}

describe('MarkdownEditor.css', () => {
  it('stretches the Milkdown wrapper and ProseMirror editor to fill editorWrapper height', () => {
    const wrapper = extractStyleCallBlock(source, 'editorWrapper')
    expect(wrapper).toContain(`display: 'flex'`)
    expect(wrapper).toContain(`flexDirection: 'column'`)
    expect(wrapper).toContain('minWidth: 0')

    const milkdown = extractGlobalStyleBlock('> .milkdown')
    expect(milkdown).toContain(`display: 'flex'`)
    expect(milkdown).toContain(`flexDirection: 'column'`)
    expect(milkdown).toContain(`flex: '1 0 auto'`)
    expect(milkdown).toContain('minWidth: 0')

    const proseMirror = extractGlobalStyleBlock('.ProseMirror')
    expect(proseMirror).toContain(`'flex': '1 0 auto'`)
  })
})
