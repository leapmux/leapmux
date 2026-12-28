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
  it('fits wrapped Worker text in mobile Library cards', () => {
    const badge = extractStyleCallBlock(librarySource, 'libraryWorkerBadge')
    expect(badge).toContain('minHeight: \'18px\'')
    expect(badge).not.toMatch(/\bheight:/u)
    expect(badge).toContain('maxWidth: \'100%\'')
    expect(badge).toContain('minWidth: 0')
    expect(badge).toContain('overflowWrap: \'anywhere\'')
    expect(badge).toContain('whiteSpace: \'normal\'')
  })

  it('limits the sidebar Worker badge while leaving clipping to ClippedText', () => {
    const badge = extractStyleCallBlock(librarySource, 'sectionRowWorkerBadge')
    expect(badge).toContain('maxWidth: \'40%\'')
    expect(badge).toContain('flexShrink: 1')
    expect(badge).not.toContain('textOverflow')

    const title = extractStyleCallBlock(librarySource, 'sectionRowTitle')
    expect(title).not.toContain('textOverflow')
    expect(title).not.toContain('whiteSpace')

    const meta = extractStyleCallBlock(librarySource, 'sectionRowMeta')
    expect(meta).not.toContain('textOverflow')
    expect(meta).not.toContain('whiteSpace')
  })

  it('keeps numeric metadata together with tabular digits', () => {
    const numeric = extractStyleCallBlock(librarySource, 'libraryNumeric')
    expect(numeric).toContain('whiteSpace: \'nowrap\'')
    expect(numeric).toContain('fontVariantNumeric: \'tabular-nums\'')
  })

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

  it('pins the shared header above the scrollable artifact body', () => {
    const viewerStyles = readFileSync(join(dirname(fileURLToPath(import.meta.url)), '../common/ViewerHeader.css.ts'), 'utf8')
    const header = extractStyleCallBlock(viewerStyles, 'header')
    expect(header).toContain(`'flexDirection': 'row'`)
    expect(header).toContain(`'flexWrap': 'nowrap'`)
    expect(header).toContain(`'flexShrink': 0`)

    const title = extractStyleCallBlock(viewerStyles, 'title')
    expect(title).toContain(`display: 'flex'`)
    expect(title).toContain(`fontSize: 'var(--text-6)'`)
    expect(title).toContain('minWidth: 0')
    expect(title).not.toContain('textOverflow')
    expect(title).not.toContain('whiteSpace')

    const summary = extractStyleCallBlock(source, 'artifactCardSummary')
    expect(summary).toContain(`display: 'flex'`)
    expect(summary).toContain('minWidth: 0')
    expect(summary).not.toContain('textOverflow')
    expect(summary).not.toContain('whiteSpace')

    const versionOptionTitle = extractStyleCallBlock(source, 'artifactVersionOptionTitle')
    expect(versionOptionTitle).not.toContain('textOverflow')
    expect(versionOptionTitle).not.toContain('whiteSpace')

    const versionMenu = extractStyleCallBlock(source, 'artifactVersionMenu')
    expect(versionMenu).toContain(`minWidth: '16rem'`)
    expect(versionMenu).not.toContain(`position: 'absolute'`)

    const versionOption = extractStyleCallBlock(source, 'artifactVersionOption')
    expect(versionOption).toContain(`boxSizing: 'border-box'`)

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

  it('styles Artifacts sidebar rows as inset pills without one-side accent borders', () => {
    const list = extractStyleCallBlock(librarySource, 'sectionList')
    expect(list).toContain('sidebarRowInsetRight')
    expect(list).toContain('var(--overlay-inset)')

    const row = extractStyleCallBlock(librarySource, 'sectionRow')
    expect(row).toContain(`'borderRadius': 'var(--radius-pill)'`)
    expect(row).toContain(`'position': 'relative'`)
    expect(row).not.toContain('var(--primary)')

    const active = extractStyleCallBlock(librarySource, 'catalogRowActive')
    expect(active).toMatch(/'?backgroundColor'?:\s*'var\(--secondary\)'/)
    expect(active).not.toContain('boxShadow')
    expect(active).not.toContain('borderLeft')
    expect(active).not.toContain('borderInlineStart')
    const sidebarActive = extractStyleCallBlock(librarySource, 'sectionRowActive')
    expect(sidebarActive).toContain('var(--sidebar-selected)')
    expect(sidebarActive).toContain('var(--sidebar-selected-hover)')
    expect(librarySource).toContain('export const libraryRowActive = catalogRowActive')
  })

  it('uses overflow clip on artifactCard and provides a pinned stage and natural-height Markdown wrapper', () => {
    const card = extractStyleCallBlock(source, 'artifactCard')
    expect(card).toContain(`overflow: 'clip'`)
    expect(card).not.toContain(`overflow: 'hidden'`)

    const stage = extractStyleCallBlock(source, 'artifactReaderStage')
    expect(stage).toContain(`position: 'relative'`)
    expect(stage).toContain(`overflow: 'hidden'`)
    expect(stage).toContain(`display: 'flex'`)
    expect(stage).toContain(`flexDirection: 'column'`)
    expect(stage).toContain('minHeight: 0')

    const docContent = extractStyleCallBlock(source, 'artifactDocumentContent')
    expect(docContent).toContain('minWidth: 0')
    expect(docContent).not.toContain('flex:')
    expect(docContent).not.toContain(`height: '100%'`)
  })
})
