import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { extractStyleCallBlock } from '~/test-support/styleSource'

const source = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'artifacts.css.ts'),
  'utf8',
)

const htmlPreviewSource = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'artifactHtmlPreview.css.ts'),
  'utf8',
)

const librarySource = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), 'artifactsLibrary.css.ts'),
  'utf8',
)

describe('artifacts.css', () => {
  it('bounds artifactReader and artifactReaderPane to the tile height with hidden overflow', () => {
    const reader = extractStyleCallBlock(source, 'artifactReader')
    expect(reader).toContain(`display: 'flex'`)
    expect(reader).toContain(`flexDirection: 'column'`)
    expect(reader).toContain(`height: '100%'`)
    expect(reader).toContain(`overflow: 'hidden'`)

    const pane = extractStyleCallBlock(source, 'artifactReaderPane')
    expect(pane).toContain(`display: 'flex'`)
    expect(pane).toContain(`flexDirection: 'column'`)
    expect(pane).toContain('minHeight: 0')
    expect(pane).toContain(`overflow: 'hidden'`)
  })

  it('pins a single-row artifactReaderHeader at the top and scrolls artifactReaderBody', () => {
    const header = extractStyleCallBlock(source, 'artifactReaderHeader')
    expect(header).toContain(`'flexDirection': 'row'`)
    expect(header).toContain(`'flexWrap': 'nowrap'`)
    expect(header).toContain(`'flexShrink': 0`)

    const title = extractStyleCallBlock(source, 'artifactHeaderTitle')
    expect(title).toContain(`fontSize: 'var(--text-6)'`)
    expect(title).toContain(`textOverflow: 'ellipsis'`)
    expect(title).toContain(`whiteSpace: 'nowrap'`)

    const versionDetails = extractStyleCallBlock(source, 'artifactVersionDetails')
    expect(versionDetails).toContain(`display: 'flex'`)
    expect(versionDetails).toContain(`alignItems: 'center'`)

    const versionMenu = extractStyleCallBlock(source, 'artifactVersionMenu')
    expect(versionMenu).toContain(`position: 'absolute'`)
    expect(versionMenu).toContain('margin: 0')
    expect(versionMenu).toContain(`animation: 'none'`)

    const versionOption = extractStyleCallBlock(source, 'artifactVersionOption')
    expect(versionOption).toContain(`'boxSizing': 'border-box'`)

    const body = extractStyleCallBlock(source, 'artifactReaderBody')
    expect(body).toContain('flex: 1')
    expect(body).toContain('minHeight: 0')
    expect(body).toContain(`overflow: 'auto'`)

    const scrollX = extractStyleCallBlock(source, 'artifactScrollX')
    expect(scrollX).toContain(`overflowX: 'auto'`)
    expect(scrollX).toContain(`overflowY: 'hidden'`)
    expect(scrollX).toContain(`touchAction: 'pan-x pan-y'`)
  })

  it('does not cap previewRegion with a viewport maxHeight inside scrollable tabs', () => {
    const region = extractStyleCallBlock(htmlPreviewSource, 'previewRegion')
    expect(region).not.toContain('maxHeight')
    expect(region).toContain(`overflowX: 'auto'`)
  })

  it('bleeds Artifacts sidebar rows edge-to-edge without one-side accent borders', () => {
    const list = extractStyleCallBlock(librarySource, 'sectionList')
    expect(list).toContain(`padding: 'var(--space-1) 0'`)

    const row = extractStyleCallBlock(librarySource, 'sectionRow')
    expect(row).not.toContain('borderRadius')

    const active = extractStyleCallBlock(librarySource, 'catalogRowActive')
    expect(active).toContain(`backgroundColor: 'var(--secondary)'`)
    expect(active).not.toContain('boxShadow')
    expect(active).not.toContain('borderLeft')
    expect(active).not.toContain('borderInlineStart')
    expect(librarySource).toContain('export const sectionRowActive = catalogRowActive')
    expect(librarySource).toContain('export const libraryRowActive = catalogRowActive')
  })
})
