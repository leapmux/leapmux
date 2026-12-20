import { lexer } from 'css-tree'
import { describe, expect, it } from 'vitest'
import { excludedCssLiterals, previewCssLiterals } from '~/test-support/artifactCssCases'
import { parseArtifactHtml, toPreviewTreePayload } from './artifactHtmlParser'
import { readPreviewTree } from './artifactHtmlValidation'

describe('preview CSS', () => {
  it.each(previewCssLiterals)('preserves valid %s declarations with value %s', (property, value) => {
    const parsed = parseArtifactHtml(`<style>p { ${property}: ${value} }</style>`)
    expect(lexer.matchProperty(property, value).error).toBeNull()
    expect(parsed.diagnostics).toEqual([])
    const tree = readPreviewTree(toPreviewTreePayload(parsed))
    expect(tree?.style[0]?.declarations).toEqual([
      { property, value },
    ])
  })

  it.each(excludedCssLiterals)('blocks valid CSS outside the preview policy for %s with value %s', (property, value) => {
    expect(lexer.matchProperty(property, value).error).toBeNull()
    const parsed = parseArtifactHtml(`<span style="${property}: ${value}"></span>`)
    expect(parsed.diagnostics).toHaveLength(1)
    expect(parsed.diagnostics[0]?.warning).toBeUndefined()
    expect(parsed.nodes[0]?.declarations).toEqual([])
    parsed.nodes[0]!.declarations.push({ property, value })
    expect(readPreviewTree(toPreviewTreePayload(parsed))).toBeUndefined()
  })

  it('keeps variable fallbacks and nested separators intact in shorthands', () => {
    // CSS Tree cannot match declarations containing var(). Exercise both validators directly.
    const token = `--${'x'.repeat(48)}`
    const parsed = parseArtifactHtml(`
      <p style="
        font: 475 small-caps italic var(--size, 14px)/1.5 var(--family, Open Sans, sans-serif);
        border-radius: calc(100% / 2) var(--gap, 0) / 0 1em;
        border-color: var(${token}, teal) rgb(0 0 0 / 50%);
        background: radial-gradient(ellipse at top, var(--a, red), blue) right / contain repeat;
        background-image: conic-gradient(at top, var(--a, teal) 40%, var(--b, gray) 0);
        --ring: conic-gradient(from 0.5rad, #0f766e 0%, transparent 60%);
      ">Sample</p>`)
    expect(parsed.diagnostics).toEqual([])
    const tree = readPreviewTree(toPreviewTreePayload(parsed))
    expect(tree?.nodes[0]?.declarations).toEqual([
      { property: 'font', value: '475 small-caps italic var(--size, 14px) / 1.5 var(--family, Open Sans, sans-serif)' },
      { property: 'border-radius', value: 'calc(100% / 2) var(--gap, 0) / 0 1em' },
      { property: 'border-color', value: `var(${token}, teal) rgb(0 0 0 / 50%)` },
      { property: 'background', value: 'radial-gradient(ellipse at top, var(--a, red), blue) right / contain repeat' },
      { property: 'background-image', value: 'conic-gradient(at top, var(--a, teal) 40%, var(--b, gray) 0)' },
      { property: '--ring', value: 'conic-gradient(from 0.5rad, #0f766e 0%, transparent 60%)' },
    ])
  })

  it('rejects malformed shorthands, excessive lists and forbidden functions at the host', () => {
    const parsed = parseArtifactHtml('<p>Label</p>')
    for (const [property, value] of [
      ['font-weight', '0'],
      ['font-weight', '1001'],
      ['font-weight', '-10'],
      ['font', '600 475 14px serif'],
      ['font', 'small-caps small-caps 14px serif'],
      ['font', 'small-caps 16px url(example.png)'],
      ['font-family', 'Open Sans, , serif'],
      ['font-family', 'Open Sans; position: fixed'],
      ['font-variant-numeric', 'tabular-nums proportional-nums'],
      ['text-decoration', 'dotted dashed underline'],
      ['border-radius', '1px / 5'],
      ['border-radius', ' / 5px'],
      ['border-radius', '5px / 6px / 7px'],
      ['border-radius', '5px / 1px 2px 3px 4px 5px'],
      ['border-width', 'thin medium thick 0 thin'],
      ['border-width', 'thin -2px'],
      ['border-width', 'thick 1fr'],
      ['border-color', 'red blue green yellow teal'],
      ['border-color', 'red url(example.png)'],
      ['grid-template-columns', 'minmax(1, 1fr)'],
      ['grid-template-columns', 'repeat(2, minmax(1fr, 3fr))'],
      ['grid-template-columns', 'minmax(0, 1fr, 2fr)'],
      ['grid-template-columns', 'repeat(100, minmax(0, 1fr))'],
      ['grid-template-columns', 'repeat(2, minmax(0, url(example.png)))'],
      ['background', 'var(--bg, fixed)'],
      ['--bg', 'FIXED'],
      ['background', 'linear-gradient(red, blue) center / cover fixed'],
      ['background', 'linear-gradient(red, blue) center / cover no-repeat, url(example.png)'],
      ['background', 'radial-gradient(circle at center, red, var(--a, var(--b)))'],
      ['background', 'conic-gradient(to right, red, blue)'],
      ['background', 'conic-gradient(circle, red, blue)'],
      ['background', 'conic-gradient(ellipse, red, blue)'],
      ['background', 'conic-gradient(from 90deg at top left, red, blue)'],
      ['background', 'conic-gradient(from 90deg, red 10px, blue 20px)'],
      ['background', 'conic-gradient(from 90deg, red)'],
      ['background', 'conic-gradient(from 90deg, red, var(--a, var(--b)))'],
      ['background', 'linear-gradient(circle, red, blue)'],
      ['background', 'linear-gradient(ellipse, red, blue)'],
      ['background', 'linear-gradient(from 90deg, red, blue)'],
      ['background', 'radial-gradient(90deg, red, blue)'],
    ] as const) {
      parsed.nodes[0]!.declarations = [
        { property, value },
      ]
      expect.soft(readPreviewTree(toPreviewTreePayload(parsed)), `${property}: ${value}`).toBeUndefined()
    }
  })
})
