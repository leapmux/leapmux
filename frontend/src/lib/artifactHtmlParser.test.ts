import { describe, expect, it } from 'vitest'
import { parseArtifactHtml } from './artifactHtmlParser'
import { HTML_PREVIEW_LIMITS, projectionUpdateTargets } from './artifactHtmlProtocol'
import { readPreviewTree, readProjectionPatches } from './artifactHtmlValidation'

describe('parseArtifactHtml', () => {
  it('separates inert markup, typed style rules, SVG, and classic scripts', () => {
    const document = parseArtifactHtml(`
      <style>.badge {color: teal; animation-name: pulse} @keyframes pulse {from {opacity: 0} to {opacity: 1}}</style>
      <p class="badge">Queued</p><svg viewBox="0 0 10 10"><circle id="dot" r="3"></circle></svg>
      <script>document.getElementById('dot').setAttribute('r', 5)</script>
    `)
    expect(document.diagnostic).toBeUndefined()
    expect(document.scripts).toMatchObject([
      { line: 4 },
    ])
    expect(document.nodes.find(node => node.tag === 'circle')?.attributes).toContainEqual({ name: 'r', value: '3' })
    expect(document.style[0]?.selector).toBe('.badge')
    expect(document.keyframes[0]?.steps.map(step => step.percent)).toEqual([0, 100])
    expect(readPreviewTree({ ...document, scripts: true })).toBeDefined()
  })

  it('reports an unsupported external resource at its source line and preserves safe content', () => {
    const document = parseArtifactHtml('<h1>Safe view</h1>\n<link rel="stylesheet" href="https://example.test/style.css">\n<p>Still here</p>')
    expect(document.diagnostic).toMatchObject({ line: 2 })
    expect(document.nodes.flatMap(node => node.text ?? [])).toEqual(expect.arrayContaining(['Safe view', 'Still here']))
    expect(document.nodes.some(node => node.attributes.some(attribute => attribute.name === 'href'))).toBe(false)
  })

  it('validates attributes on transparent wrappers at their source lines', () => {
    const parsed = parseArtifactHtml('<!doctype html>\n<html lang="en">\n<head><title>Report</title></head>\n<body\n  data-layout="compact"><p>Summary</p></body></html>')
    expect(parsed.diagnostic).toEqual({ line: 5, reason: 'Unsupported data-layout attribute on <body>.' })
    expect(parsed.nodes.slice(-2)).toMatchObject([
      { tag: 'p' },
      { tag: '#text', text: 'Summary' },
    ])
  })

  it('accepts exactly the projection limit with trailing comments and a stylesheet', () => {
    const markup = '<p>Row</p>'.repeat(HTML_PREVIEW_LIMITS.nodes / 2)
    const parsed = parseArtifactHtml(`${markup}<!-- report footer --><style>p {color: teal}</style>`)
    expect(parsed.diagnostic).toBeUndefined()
    expect(parsed.nodes).toHaveLength(HTML_PREVIEW_LIMITS.nodes)
    expect(parsed.style).toHaveLength(1)
  })

  it('caps HTML tree construction even for comments that never enter the projection', () => {
    const parsed = parseArtifactHtml(`<p>Summary</p>${'<!-- note -->'.repeat(HTML_PREVIEW_LIMITS.nodes * 4)}`)
    expect(parsed.diagnostic?.reason).toContain('HTML tree exceeds')
    expect(parsed.nodes).toMatchObject([
      { tag: 'p' },
      { tag: '#text', text: 'Summary' },
    ])
  })

  it('reports the number of nodes beyond the projection limit without returning them', () => {
    const document = parseArtifactHtml('<p>x</p>'.repeat(HTML_PREVIEW_LIMITS.nodes))
    expect(document.diagnostic?.reason).toContain('structure limit')
    expect(document.nodes).toHaveLength(HTML_PREVIEW_LIMITS.nodes)
  })

  it('rejects resource and style mutations in the host patch reader', () => {
    const tree = parseArtifactHtml('<img><svg><circle></circle></svg>')
    const elements = projectionUpdateTargets(tree.nodes)
    const circleId = tree.nodes.find(node => node.tag === 'circle')!.id
    expect(readProjectionPatches([
      { nodeId: 'n0', attribute: 'src', value: 'https://example.test/example.png' },
    ], elements)).toBeUndefined()
    expect(readProjectionPatches([
      { nodeId: circleId, attribute: 'style', value: 'opacity: 1' },
    ], elements)).toBeUndefined()
    expect(readProjectionPatches([
      { nodeId: circleId, attribute: 'r', value: 8 },
    ], elements)).toEqual([
      { nodeId: circleId, attribute: 'r', value: 8 },
    ])
  })
})
