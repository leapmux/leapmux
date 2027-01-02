import { afterEach, describe, expect, it } from 'vitest'
import { resolveArtifactQuoteContext } from './artifactQuoteContext'

function addArtifact(id: string) {
  const element = document.createElement('section')
  element.dataset.artifactRevision = id
  element.dataset.artifactTitle = 'CI queue'
  element.dataset.artifactOrdinal = '2'
  document.body.append(element)
  return element
}

function addRow(parent: Element | ShadowRoot, label: string) {
  const row = document.createElement('p')
  row.dataset.artifactElement = label
  const text = document.createTextNode('A free runner claims the queued job.')
  row.append(text)
  parent.append(row)
  return text
}

function range(from: Text, to: Text) {
  const selected = document.createRange()
  selected.setStart(from, 0)
  selected.setEnd(to, to.length)
  return selected
}

afterEach(() => document.body.replaceChildren())

describe('resolveArtifactQuoteContext', () => {
  it('reads the row and version across an open shadow root', () => {
    const surface = addArtifact('r2')
    const text = addRow(surface.attachShadow({ mode: 'open' }), 'row 12')
    expect(resolveArtifactQuoteContext([
      range(text, text),
    ])).toMatchObject({ title: 'CI queue', revision: '2', element: 'row 12' })
  })

  it('omits the row for a selection across rows of the same revision', () => {
    const surface = addArtifact('r2')
    const first = addRow(surface, 'row 12')
    const second = addRow(surface, 'row 13')
    expect(resolveArtifactQuoteContext([
      range(first, second),
    ])).toMatchObject({ revision: '2', element: undefined })
  })

  it('leaves selections across revisions to the ordinary quote formatter', () => {
    const first = addRow(addArtifact('r1'), 'row 12')
    const second = addRow(addArtifact('r2'), 'row 12')
    expect(resolveArtifactQuoteContext([
      range(first, second),
    ])).toBeUndefined()
  })

  it('invalidates a selection after the reader changes to another version', () => {
    const surface = addArtifact('r1')
    const text = addRow(surface, 'row 12')
    const context = resolveArtifactQuoteContext([
      range(text, text),
    ])
    expect(context?.isCurrent()).toBe(true)
    surface.dataset.artifactRevision = 'r2'
    expect(context?.isCurrent()).toBe(false)
  })

  it('captures browser origin attributes and invalidates if they change', () => {
    const surface = addArtifact('r3')
    surface.dataset.artifactOriginKind = 'browser'
    surface.dataset.artifactOriginUrl = 'http://localhost:5173/settings'
    const text = addRow(surface, 'section 1')
    const context = resolveArtifactQuoteContext([
      range(text, text),
    ])
    expect(context).toMatchObject({
      title: 'CI queue',
      revision: '2',
      element: 'section 1',
      originKind: 'browser',
      originUrl: 'http://localhost:5173/settings',
    })
    expect(context?.isCurrent()).toBe(true)
    surface.dataset.artifactOriginUrl = 'https://other.example/path'
    expect(context?.isCurrent()).toBe(false)
  })

  it('keeps the origin of a desktop capture and no origin that it does not know', () => {
    const surface = addArtifact('r4')
    surface.dataset.artifactOriginKind = 'computer'
    const text = addRow(surface, 'section 1')
    const resolve = () => resolveArtifactQuoteContext([range(text, text)])
    expect(resolve()).toMatchObject({ originKind: 'computer' })
    expect(resolve()).not.toHaveProperty('originUrl')
    surface.dataset.artifactOriginKind = 'constructor'
    expect(resolve()).not.toHaveProperty('originKind')
  })

  it('returns artifactId and elementId from data attributes and invalidates if elementId changes', () => {
    const surface = addArtifact('rev-4')
    surface.dataset.artifactId = 'art-99'
    const shadow = surface.attachShadow({ mode: 'open' })
    const text = addRow(shadow, 'section 3')
    const rowEl = text.parentElement!
    rowEl.dataset.artifactElementId = 'el-3'

    const context = resolveArtifactQuoteContext([range(text, text)])
    expect(context).toMatchObject({
      title: 'CI queue',
      revision: '2',
      artifactId: 'art-99',
      revisionId: 'rev-4',
      element: 'section 3',
      elementId: 'el-3',
    })
    expect(context?.isCurrent()).toBe(true)

    rowEl.dataset.artifactElementId = 'el-4'
    expect(context?.isCurrent()).toBe(false)
  })

  it('keeps artifactId and omits elementId when a selection spans multiple elements', () => {
    const surface = addArtifact('rev-5')
    surface.dataset.artifactId = 'art-100'
    const first = addRow(surface, 'row 1')
    first.parentElement!.dataset.artifactElementId = 'el-1'
    const second = addRow(surface, 'row 2')
    second.parentElement!.dataset.artifactElementId = 'el-2'

    const context = resolveArtifactQuoteContext([range(first, second)])
    expect(context).toMatchObject({
      artifactId: 'art-100',
      revisionId: 'rev-5',
      element: undefined,
    })
    expect(context?.elementId).toBeUndefined()
  })

  it('omits artifactId and elementId when their data attributes are absent', () => {
    const surface = addArtifact('rev-6')
    const text = addRow(surface, 'row 1')
    const context = resolveArtifactQuoteContext([range(text, text)])
    expect(context).toMatchObject({
      revisionId: 'rev-6',
      element: 'row 1',
    })
    expect(context?.artifactId).toBeUndefined()
    expect(context?.elementId).toBeUndefined()
  })
})
