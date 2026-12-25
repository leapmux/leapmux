import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import { collectFiles, frontendRoot, posixRelative } from '~/test-support/sourceTree'
import { collectStyleFiles } from '~/test-support/styleFiles'

// "No one-side borders" of CONTRIBUTING.md: nothing marks a row, a tab, a block, or an alert with a
// bar on one side. The only marker that stays is the bar at a changed line of a diff. A thin line of
// 1px is a divider, so only 2px and more count.

const srcRoot = join(frontendRoot, 'src')
const repoRoot = join(frontendRoot, '..')
const oatCss = (file: string) => readFileSync(join(frontendRoot, 'node_modules', '@knadh', 'oat', 'css', file), 'utf8')

/**
 * The bars that stay. CONTRIBUTING.md lists the same uses, and a new entry needs one of them. Each of
 * these bars marks nothing, except the one of a diff, which marks a changed line.
 */
const ALLOWED: ReadonlyMap<string, string> = new Map([
  ['components/chat/widgets/SpanLines.css.ts', 'the lines that connect the steps of a chat'],
  ['components/chat/toolStyles.css.ts', 'the lines that connect the steps of a chat'],
  ['components/chat/markdownEditor/MarkdownEditor.css.ts', 'the text cursor'],
  ['components/chat/pierrePlainStyles.css.ts', 'a divider between the line numbers and the code'],
  ['components/chat/diff/diffStyles.css.ts', 'the change bars of a diff, and a divider between the line numbers and the code'],
  ['lib/pierreUnsafeCss.ts', 'a divider between the line numbers and the code'],
  ['components/artifacts/artifactHtmlExport.ts', 'a blockquote'],
])

const SIDE = '(?:Left|Right|Top|Bottom|InlineStart|InlineEnd|BlockStart|BlockEnd)'
/** `borderLeft: '3px …'`, `borderInlineStartWidth: '3px'`, and the same with a constant in a template. */
const BORDER_IN_TS = new RegExp(`'?border${SIDE}(?:Width)?'?:\\s*['"\`](\\$\\{\\w+\\}|\\d+(?:\\.\\d+)?)px`, 'g')
/** `border-left: 3px …` in a stylesheet that a string holds. */
const BORDER_IN_CSS = /border-(?:left|right|top|bottom|inline-start|inline-end|block-start|block-end)(?:-width)?:\s*(\d+(?:\.\d+)?)px/g
/** An inset shadow that moves along one axis and has no blur and no spread. */
const INSET_SHADOW = /inset\s+(?:-?(\d+(?:\.\d+)?)px\s+0(?:px)?|0(?:px)?\s+-?(\d+(?:\.\d+)?)px)\s+0(?:px)?(?=\s+[a-z#])/g

/** The innermost block of a pseudo-element. */
const PSEUDO_ELEMENT = /\{[^{}]*\bcontent:[^{}]*\}/g
const FIXED_WIDTH = /\b(?:width|inlineSize|inline-size):\s*'?(\d+(?:\.\d+)?)px/
const FIXED_HEIGHT = /\b(?:height|blockSize|block-size):\s*'?(\d+(?:\.\d+)?)px/
/** A pseudo-element of this size is a bar. A wider one is a box, such as a switch or an icon. */
const MAX_BAR_PX = 8

/**
 * The bars that a `::before` or an `::after` draws: an absolute position, and a small fixed size on
 * one axis only, because a dot has two. It does not find a size that comes from a constant.
 */
function drawnBarsIn(source: string): string[] {
  return [...source.matchAll(PSEUDO_ELEMENT)].flatMap(([block]) => {
    const sizes = [FIXED_WIDTH, FIXED_HEIGHT].flatMap(size => size.exec(block) ?? [])
    const [declaration, px] = sizes
    return /position:\s*'?absolute/.test(block) && sizes.length === 2 && Number(px) >= 2 && Number(px) <= MAX_BAR_PX
      ? [declaration!]
      : []
  })
}

/** Every numeric constant of the source, because a width can come from one. */
function numericConstants(files: readonly string[]): Map<string, number> {
  const constants = new Map<string, number>()
  for (const file of files) {
    for (const [, name, value] of readFileSync(file, 'utf8').matchAll(/const (\w+) = (\d+(?:\.\d+)?)$/gm))
      constants.set(name!, Number(value))
  }
  return constants
}

function barsIn(source: string, constants: ReadonlyMap<string, number> = new Map()): string[] {
  const widthOf = (raw: string) => raw.startsWith('$')
    ? constants.get(raw.slice(2, -1)) ?? Number.POSITIVE_INFINITY
    : Number(raw)
  const declared = [BORDER_IN_TS, BORDER_IN_CSS, INSET_SHADOW].flatMap(pattern => [...source.matchAll(pattern)]
    .filter(match => widthOf(match[1] ?? match[2]!) >= 2)
    .map(match => match[0]))
  return [...declared, ...drawnBarsIn(source)]
}

describe('one-sided bars', () => {
  it.each([
    ['a border', `borderInlineStart: '3px solid var(--danger)'`],
    ['the width of a border', `borderInlineStartWidth: '3px'`],
    ['a quoted key', `'borderBottom': '2px solid transparent'`],
    ['a constant that nobody declares', `borderLeft: \`\${BAR}px solid red\``],
    ['an inset shadow', `boxShadow: 'inset 3px 0 0 var(--primary)'`],
    ['an inset shadow at the bottom', `boxShadow: 'inset 0 -2px 0 var(--primary)'`],
    ['plain CSS', `border-left: 3px solid var(--danger);`],
    ['a pseudo-element', `'&::before': { content: '""', position: 'absolute', left: 0, width: '4px', height: '100%' }`],
    ['a pseudo-element at the bottom, in plain CSS', `.tab::after { content: ""; position: absolute; bottom: 0; height: 2px; }`],
  ])('finds %s', (_, source) => {
    expect(barsIn(source)).toHaveLength(1)
  })

  it.each([
    ['a divider', `borderBottom: '1px solid var(--border)'`],
    ['a border on every side', `border: '2px solid var(--ring)'`],
    ['a ring', `boxShadow: 'inset 0 0 0 1.5px var(--primary)'`],
    ['a constant of one pixel', `borderTop: \`\${BAND_BORDER_PX}px solid var(--border)\``],
    ['a drawn divider', `'&::before': { content: '""', position: 'absolute', left: 0, width: '1px', height: '100%' }`],
    ['a dot', `'&::before': { content: '""', position: 'absolute', left: 0, width: '4px', height: '4px' }`],
    ['a pseudo-element that covers a row', `'&::before': { content: '""', position: 'absolute', inset: 0 }`],
  ])('accepts %s', (_, source) => {
    expect(barsIn(source, new Map([['BAND_BORDER_PX', 1]]))).toEqual([])
  })

  // The web site and the OAuth pages follow the same rule, and they use no `.css.ts` file.
  it('exist on no other surface', () => {
    const siteStyles = collectFiles(join(repoRoot, 'site', 'assets', 'css'), { matches: name => name.endsWith('.css') })
    const pages = collectFiles(join(repoRoot, 'backend', 'internal', 'oauthpage'), { matches: name => name.endsWith('.go') })
    expect(siteStyles.length).toBeGreaterThan(5)
    expect(pages.length).toBeGreaterThan(0)
    const found = [...siteStyles, ...pages].flatMap(file => barsIn(readFileSync(file, 'utf8'))
      .map(bar => `${posixRelative(repoRoot, file)}: ${bar}`))
    // The dashed line is the tunnel in the drawing of the network, and it belongs to no row and no box.
    expect(found).toEqual(['site/assets/css/home.css: border-bottom: 2px'])
  })

  it('exist in no stylesheet of the app, except where the rule allows them', () => {
    const constants = numericConstants(collectFiles(srcRoot, { matches: name => name.endsWith('.ts') && !name.endsWith('.test.ts') }))
    const styles = [...collectStyleFiles(srcRoot), join(srcRoot, 'lib', 'pierreUnsafeCss.ts'), join(srcRoot, 'components', 'artifacts', 'artifactHtmlExport.ts')]
    const found = new Map(styles
      .map(file => [posixRelative(srcRoot, file), barsIn(readFileSync(file, 'utf8'), constants)] as const)
      .filter(([, bars]) => bars.length > 0))
    expect(Object.fromEntries([...found].filter(([file]) => !ALLOWED.has(file)))).toEqual({})
    expect([...ALLOWED.keys()].filter(file => !found.has(file)), 'files that no longer need their entry').toEqual([])
  })
})

describe('the bars of Oat', () => {
  const global = readFileSync(join(srcRoot, 'styles', 'global.css.ts'), 'utf8')
  /** The declarations of the rule that `global.css.ts` puts over the ones of Oat. */
  function override(selector: string): string {
    const start = global.indexOf(`globalStyle('${selector}', {`)
    expect(start, `global.css.ts has a rule for ${selector}`).toBeGreaterThan(0)
    const rule = global.slice(start, global.indexOf('\n})\n', start))
    expect(rule, 'the rule is in the layer that wins over the ones of Oat').toContain('[oatOverride]')
    return rule
  }

  // A border shorthand resets the width, the style, and the color of each side, so it removes the
  // bar in every variant. When Oat draws the bar in another way, one of these lists changes.
  it.each([
    ['alerts', 'alert.css', '[role="alert"]', ['border-left-width', 'border-left-color', 'border-width: 0 0 0 var(--space-2)', 'border-left-color']],
    ['toasts', 'toast.css', '.toast', ['border-inline-start-width', 'border-inline-start-style', 'border-inline-start-color']],
  ])('are gone from %s', (_, file, selector, bars) => {
    const found = [...oatCss(file).matchAll(/border-(?:left|right|top|bottom|inline-start|inline-end)-\w+(?=:)|border-width: [^;]+/g)].map(match => match[0])
    expect(found).toEqual(bars)
    expect(override(selector)).toMatch(/\n\s+border: '1px solid var\(--[\w-]+\)',\n/)
  })

  it('leaves the kind of a toast visible in its text', () => {
    expect(override('.toast[data-variant="danger"] :is(.toast-title, .toast-message:not(:has(.toast-title)))')).toContain(`color: 'var(--danger-text)'`)
    expect(override('.toast[data-variant="success"] .toast-title')).toContain(`color: 'var(--success-text)'`)
  })

  it('are gone from NOTICE.html, which holds every rule of Oat', () => {
    const notice = readFileSync(join(repoRoot, 'scripts', 'generate-notice.mjs'), 'utf8')
    expect(notice).toMatch(/\n\[role="alert"\], \.toast \{\n {2}border: 1px solid var\(--border\);\n\}/)
  })
})
