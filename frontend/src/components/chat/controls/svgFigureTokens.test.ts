import { describe, expect, it } from 'vitest'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { base64ToUint8Array } from '~/lib/base64'
import { mixOklab, paletteColorToHex } from '~/styles/colorMath'
import { diagramVarsForVariant } from '~/styles/diagramPalette'
import { resolveVariant, THEMES } from '~/styles/themes'
import { prepareSvgPicture, SVG_FIGURE_TOKENS, svgDataUrl, svgFigureColors } from './svgFigureTokens'

const COLORS = {
  fg: '#111111',
  muted: '#222222',
  border: '#333333',
  accent: '#444444',
  success: '#555555',
  warning: '#666666',
  error: '#777777',
  surface: '#888888',
  c1: '#a1a1a1',
  c2: '#a2a2a2',
  c3: '#a3a3a3',
  c4: '#a4a4a4',
  c5: '#a5a5a5',
  c6: '#a6a6a6',
}

describe('prepareSvgPicture', () => {
  // Each token that omp's figures colour themselves with takes its colour, wherever the markup uses it.
  it('replaces each figure token with its colour', () => {
    const markup = `<svg color="#000" font-family="serif"><g>${SVG_FIGURE_TOKENS.map(token => `<rect fill="var(--${token})"/>`).join('')}</g></svg>`
    expect(prepareSvgPicture(markup, COLORS)).toBe(
      `<svg color="#000" font-family="serif"><g>${SVG_FIGURE_TOKENS.map(token => `<rect fill="${COLORS[token]}"/>`).join('')}</g></svg>`,
    )
  })

  // omp reads a token with spaces around its name, and in a style attribute or a style sheet as in an attribute.
  it('replaces a token in a style and with spaces around its name', () => {
    expect(prepareSvgPicture(
      '<svg color="#000" font-family="serif"><style>.a{stroke:var( --accent )}</style><path style="fill: var(--surface);stroke:var(--border)"/></svg>',
      COLORS,
    )).toBe('<svg color="#000" font-family="serif"><style>.a{stroke:#444444}</style><path style="fill: #888888;stroke:#333333"/></svg>')
  })

  // A token that omp does not know takes its fallback, else the foreground, as omp's prepareSvg resolves it.
  it('resolves an unknown token to its fallback, else to the foreground', () => {
    expect(prepareSvgPicture(
      '<svg color="#000" font-family="serif"><rect fill="var(--brand, #ff0000)"/><rect fill="var(--brand,  )"/><rect fill="var(--brand)"/><rect fill="var(--fg, red)"/></svg>',
      COLORS,
    )).toBe('<svg color="#000" font-family="serif"><rect fill="#ff0000"/><rect fill="#111111"/><rect fill="#111111"/><rect fill="#111111"/></svg>')
    // A name of a property that every object has is no token either.
    expect(prepareSvgPicture('<svg color="#000" font-family="serif"><rect fill="var(--constructor)"/><rect fill="var(--__proto__, blue)"/></svg>', COLORS))
      .toBe('<svg color="#000" font-family="serif"><rect fill="#111111"/><rect fill="blue"/></svg>')
  })

  // currentColor draws in the colour of the root, and text in the font of the root. omp gives the root the foreground
  // and a sans-serif font, each unless the figure states its own; an <img> would draw text in a serif font otherwise.
  it('gives the root the foreground colour and a sans-serif font only when it states none', () => {
    expect(prepareSvgPicture('<svg xmlns="http://www.w3.org/2000/svg"><path stroke="currentColor"/></svg>', COLORS))
      .toBe('<svg color="#111111" font-family="sans-serif" xmlns="http://www.w3.org/2000/svg"><path stroke="currentColor"/></svg>')
    expect(prepareSvgPicture('<svg color="blue"><text>A</text></svg>', COLORS))
      .toBe('<svg font-family="sans-serif" color="blue"><text>A</text></svg>')
    expect(prepareSvgPicture('<svg font-family = "monospace"><text>A</text></svg>', COLORS))
      .toBe('<svg color="#111111" font-family = "monospace"><text>A</text></svg>')
    expect(prepareSvgPicture('<svg color="blue" font-family="serif"><text>A</text></svg>', COLORS))
      .toBe('<svg color="blue" font-family="serif"><text>A</text></svg>')
    // A font of a style attribute is no attribute of its own, as omp reads it; the style still wins in the browser.
    expect(prepareSvgPicture('<svg color="blue" style="font-family:serif"><text>A</text></svg>', COLORS))
      .toBe('<svg font-family="sans-serif" color="blue" style="font-family:serif"><text>A</text></svg>')
    // The root is the first svg tag: a nested svg gains no colour and no font.
    expect(prepareSvgPicture('<?xml version="1.0"?>\n<svg\nviewBox="0 0 1 1"><svg/></svg>', COLORS))
      .toBe('<?xml version="1.0"?>\n<svg color="#111111" font-family="sans-serif"\nviewBox="0 0 1 1"><svg/></svg>')
  })

  // Only the colours and the font of the root change: an attribute, a text or a custom property that is no var()
  // reference stays as it is, and the root gains no namespace.
  it('preserves the complete qualified root name and quoted attributes', () => {
    expect(prepareSvgPicture('<svg:svg xmlns:svg="http://www.w3.org/2000/svg"><svg:text>A</svg:text></svg:svg>', COLORS))
      .toBe('<svg:svg color="#111111" font-family="sans-serif" xmlns:svg="http://www.w3.org/2000/svg"><svg:text>A</svg:text></svg:svg>')
    expect(prepareSvgPicture('<s:svg title="a > b" color="blue"/>', COLORS))
      .toBe('<s:svg font-family="sans-serif" title="a > b" color="blue"/>')
  })

  it('changes nothing else', () => {
    const markup = '<svg color="#000" font-family="serif" xmlns="http://www.w3.org/2000/svg"><style>:root{--fg:red}</style><text>var(fg) --fg</text></svg>'
    expect(prepareSvgPicture(markup, COLORS)).toBe(markup)
    expect(prepareSvgPicture('', COLORS)).toBe('')
  })
})

describe('svgFigureColors', () => {
  const variants = THEMES.flatMap(theme => [
    resolveVariant(theme, undefined, 'light'),
    resolveVariant(theme, undefined, 'dark'),
  ])

  // Each token takes the LeapMux colour of its role: the text colours that the theme paints, the Mermaid diagram
  // palette, and its ANSI series, as hex that an SVG image reads without the page's style sheet.
  it.each(variants.map(variant => [variant.id, variant] as const))('maps each token onto the colours of %s', (_id, variant) => {
    const palette = variant.palette
    const diagram = diagramVarsForVariant(variant)
    const fg = paletteColorToHex(palette['--foreground']!)
    const derived = DESIGN_TOKENS.derivedColors
    expect(svgFigureColors(variant)).toEqual({
      fg,
      muted: diagram['--pele-muted'],
      border: diagram['--pele-border'],
      accent: diagram['--pele-accent'],
      success: mixOklab(paletteColorToHex(palette['--success']!), fg, derived.successTextForegroundMixPercent),
      warning: mixOklab(paletteColorToHex(palette['--warning']!), fg, derived.warningTextForegroundMixPercent),
      error: diagram['--pele-error'],
      surface: paletteColorToHex(palette['--muted']!),
      c1: diagram['--pele-series-1'],
      c2: diagram['--pele-series-2'],
      c3: diagram['--pele-series-3'],
      c4: diagram['--pele-series-4'],
      c5: diagram['--pele-series-5'],
      c6: diagram['--pele-series-6'],
    })
    for (const color of Object.values(svgFigureColors(variant)))
      expect(color).toMatch(/^#[0-9a-f]{6}$/i)
  })

  // A variant computes its colours once, and each read returns them.
  it('computes the colours of a variant once', () => {
    const variant = variants[0]!
    expect(svgFigureColors(variant)).toBe(svgFigureColors(variant))
  })
})

describe('svgDataUrl', () => {
  // The URL carries the markup as UTF-8, so text outside ASCII survives.
  it('encodes the markup as a base64 data URL of UTF-8', () => {
    const markup = '<svg><text>Café ☕</text></svg>'
    const url = svgDataUrl(markup)
    expect(url.startsWith('data:image/svg+xml;base64,')).toBe(true)
    expect(new TextDecoder().decode(base64ToUint8Array(url.slice('data:image/svg+xml;base64,'.length)))).toBe(markup)
  })
})
