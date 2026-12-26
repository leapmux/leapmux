import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { extractStyleCallBlock } from '~/test-support/styleSource'

const source = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'FileViewer.css.ts'),
  'utf8',
)
const diffToolbarSource = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'DiffModeToolbar.css.ts'),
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

  it('coordinates DiffModeToolbar and top-right actions inside a wrapping container-queried floatingTopBar', () => {
    const topBarBlock = extractStyleCallBlock(source, 'floatingTopBar')
    expect(topBarBlock).toContain(`position: 'absolute'`)
    expect(topBarBlock).toContain(`flexWrap: 'wrap'`)
    expect(topBarBlock).toContain(`containerType: 'inline-size'`)

    const topRightBlock = extractStyleCallBlock(source, 'floatingTopRight')
    expect(topRightBlock).not.toContain(`position: 'absolute'`)

    const diffWrapperBlock = extractStyleCallBlock(diffToolbarSource, 'toolbarWrapper')
    expect(diffWrapperBlock).not.toContain(`position: 'absolute'`)

    const labelBlock = extractStyleCallBlock(source, 'artifactMenuTriggerLabel')
    expect(labelBlock).toContain(`display: 'none'`)
    expect(source).toMatch(/globalStyle\(`\$\{hasFloatingToolbar\} \$\{htmlControls\}`/u)
  })

  it('pins toggleViewContainer and splitPaneStage with hidden overflow and constrains splitPane height', () => {
    const toggleBlock = extractStyleCallBlock(source, 'toggleViewContainer')
    expect(toggleBlock).toContain(`position: 'relative'`)
    expect(toggleBlock).toContain(`overflow: 'hidden'`)

    const stageBlock = extractStyleCallBlock(source, 'splitPaneStage')
    expect(stageBlock).toContain(`position: 'relative'`)
    expect(stageBlock).toContain(`display: 'flex'`)
    expect(stageBlock).toContain(`flexDirection: 'column'`)
    expect(stageBlock).toContain('minHeight: 0')
    expect(stageBlock).toContain(`overflow: 'hidden'`)

    const paneBlock = extractStyleCallBlock(source, 'splitPane')
    expect(paneBlock).toContain('minHeight: 0')
    expect(paneBlock).toContain(`overflow: 'auto'`)
  })
})
