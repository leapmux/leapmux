import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import { collectFiles, frontendRoot, posixRelative } from '~/test-support/sourceTree'
import { collectStyleFiles } from '~/test-support/styleFiles'

// "No one-side borders" of CONTRIBUTING.md: nothing marks a row, a tab, a block, or an alert with a
// bar on one side. The only marker that stays is the bar at a changed line of a diff. A thin line of
// 1px is a divider, so only 2px and more count. The tabs of the web site come from Hextra, so
// scripts/verify-site-theme.mjs checks them on the built pages.

const srcRoot = join(frontendRoot, 'src')
const repoRoot = join(frontendRoot, '..')
const oatCss = (file: string) => readFileSync(join(frontendRoot, 'node_modules', '@knadh', 'oat', 'css', file), 'utf8')

const CHAT_LINES = 'the lines that connect the steps of a chat'
const CHAT_BAND = 'a divider of 1px above and below a band of the chat'
const TEXT_CURSOR = 'the text cursor'
const LINE_NUMBERS = 'a divider between the line numbers and the code'

/**
 * The bars that stay, and the reason of each. CONTRIBUTING.md lists the same uses, and a new entry
 * needs one of them. An entry holds the whole declaration, so another bar in the same file fails.
 */
const ALLOWED: ReadonlyMap<string, string> = new Map([
  ['components/chat/widgets/SpanLines.css.ts: border-left: <LINE_THICKNESS>px solid var(--span-passthrough-color, var(--border))', CHAT_LINES],
  ['components/chat/widgets/SpanLines.css.ts: border-right: <LINE_THICKNESS>px solid var(--span-passthrough-color, var(--border))', CHAT_LINES],
  ['components/chat/widgets/SpanLines.css.ts: border-top: <LINE_THICKNESS>px solid var(--span-passthrough-color, var(--border))', CHAT_LINES],
  ['components/chat/widgets/SpanLines.css.ts: width: <LINE_THICKNESS>px', CHAT_LINES],
  ['components/chat/widgets/SpanLines.css.ts: height: <LINE_THICKNESS>px', CHAT_LINES],
  ['components/chat/widgets/SpanLines.css.ts: height: <CONNECTOR_Y + LINE_THICKNESS>px', CHAT_LINES],
  ['components/chat/widgets/SpanLines.css.ts: width: <BRIDGE_DIAMETER>px', CHAT_LINES],
  ['components/chat/widgets/SpanLines.css.ts: height: <BRIDGE_BOTTOM - BRIDGE_TOP + BRIDGE_SEAM>px', CHAT_LINES],
  ['components/chat/toolStyles.css.ts: border-left: <LINE_THICKNESS>px solid transparent', CHAT_LINES],
  ['components/chat/messageStyles.css.ts: border-top: <BAND_BORDER_PX>px solid var(--border)', CHAT_BAND],
  ['components/chat/messageStyles.css.ts: border-bottom: <BAND_BORDER_PX>px solid var(--border)', CHAT_BAND],
  ['components/chat/markdownEditor/MarkdownEditor.css.ts: border-left-width: 2px', TEXT_CURSOR],
  ['components/shell/TerminalCommandInput.css.ts: width: 1ch', TEXT_CURSOR],
  ['components/chat/pierrePlainStyles.css.ts: border-right: 2px solid var(--code-background)', LINE_NUMBERS],
  ['components/chat/diff/diffStyles.css.ts: border-inline-end: 2px solid var(--code-background)', LINE_NUMBERS],
  ['components/chat/diff/diffStyles.css.ts: width: 4px', 'the change bars of a diff'],
  ['lib/pierreUnsafeCss.ts: border-left: 2px solid var(--diffs-bg)', LINE_NUMBERS],
  ['lib/pierreUnsafeCss.ts: border-inline-end: var(--diffs-gap-style, 2px solid var(--diffs-bg))', LINE_NUMBERS],
  ['components/artifacts/artifactHtmlExport.ts: border-left: 3px solid var(--border)', 'a blockquote'],
])

interface Declaration {
  /** The name as CSS spells it: `border-left`, also for the key `borderLeft`. */
  property: string
  value: string
}

const DECLARATION = /([\w-]+)['"]?\s*:\s*(?:(['"`])([^;{}\n]*?)\2|((?:\((?:[^()]|\([^()]*\))*\)|[^;,{}()\n])+))/g

/** Each `property: value` of an object of styles, or of plain CSS. */
function declarationsIn(source: string): Declaration[] {
  return [...source.matchAll(DECLARATION)].map(([, name, , quoted, bare]) => ({
    property: name!.replace(/[A-Z]/g, letter => `-${letter.toLowerCase()}`),
    value: (quoted ?? bare!).trim(),
  }))
}

/** The parts of a value between its spaces. The arguments of a function are no parts of their own. */
function partsOf(value: string): string[] {
  let flat = value.replace(/['"`]/g, '')
  for (let last = ''; last !== flat;) {
    last = flat
    flat = flat.replace(/\([^()]*\)/g, '()')
  }
  return flat.trim().split(/\s+/)
}

/** The size of 1rem with the default font size of a browser. */
const REM_PX = 16

/** A part of a value in pixels, or NaN when the part does not say it. A constant counts as 2 pixels. */
function pixelsOf(part: string | undefined): number {
  if (part === 'none')
    return 0
  if (/^<[^<>]*>px$/.test(part ?? ''))
    return 2
  const [, size, unit] = /^-?(\d+(?:\.\d+)?|\.\d+)(px|rem)?$/.exec(part ?? '') ?? []
  return Number(size ?? Number.NaN) * (unit === 'rem'
    ? REM_PX
    : 1)
}

const ONE_SIDE = /^border-(?:left|right|top|bottom|(?:inline|block)-(?:start|end))(?:-width)?$/
const WIDTH_PER_SIDE = /^border(?:-inline|-block)?-width$/

/** A border passes only when its value proves a width below 2 pixels, or the same width on each side. */
function isBorderBar({ property, value }: Declaration): boolean {
  const parts = partsOf(value)
  if (WIDTH_PER_SIDE.test(property))
    return new Set(parts).size > 1 && !parts.every(part => pixelsOf(part) < 2)
  const widths = parts.map(pixelsOf).filter(width => !Number.isNaN(width))
  return ONE_SIDE.test(property) && (widths.length === 0 || widths.some(width => width >= 2))
}

/** An inset shadow that moves along one axis and has no blur. Its spread does not matter. */
function isShadowBar(shadow: string): boolean {
  const parts = partsOf(shadow)
  const [x, y, blur] = parts.filter(part => part !== 'inset').map(pixelsOf)
  return parts.includes('inset') && !(blur! > 0) && ((x === 0 && !(y! < 2)) || (y === 0 && !(x! < 2)))
}

/** A bar of a pseudo-element has at most this size on its short axis. A wider one is a box, such as a switch. */
const MAX_BAR_PX = 8

const SIZE = /^(?:width|height|inline-size|block-size)$/
/** A size that follows the box or its content: a percentage, also as the start of a `calc()`, or a keyword. */
const SIZE_OF_THE_BOX = /^(?:(?:calc\()?[\d.]+%.*|auto|stretch|(?:min|max|fit)-content|inherit|initial|unset|revert(?:-layer)?)$/

/**
 * The bar that a `::before` or an `::after` draws: an absolute position, and a small size on one axis.
 * A size that the check cannot read counts as small, such as a constant or a token. Two sizes with the
 * same value draw a dot or a box, and a size below 2 pixels draws a divider.
 */
function drawnBar(block: Declaration[]): Declaration[] {
  const hasContent = block.some(({ property }) => property === 'content')
  const isAbsolute = block.some(({ property, value }) => property === 'position' && value === 'absolute')
  const sizes = block.filter(({ property, value }) => SIZE.test(property) && !SIZE_OF_THE_BOX.test(value))
  if (!hasContent || !isAbsolute || sizes.some(({ value }) => pixelsOf(value) < 2))
    return []
  const small = sizes.filter(({ value }) => !(pixelsOf(value) > MAX_BAR_PX))
  return small.length === 2 && small[0]!.value === small[1]!.value
    ? []
    : small
}

/** The text of each block, without the blocks inside it. */
function blocksOf(text: string): string[] {
  const blocks: string[] = []
  let rest = text
  for (let last = ''; last !== rest;) {
    last = rest
    rest = rest.replace(/\{([^{}]*)\}/g, (_, own: string) => {
      blocks.push(own)
      return ';'
    })
  }
  return blocks
}

/** Each bar of a source as its declaration, in which a template part `${NAME}` reads `<NAME>`. */
function barsIn(source: string): string[] {
  const text = source.replace(/\$\{([^{}]*)\}/g, '<$1>')
  // The shadow of a constant or of a custom property counts also, so this reads each text.
  const shadows = text.split(/[,;:'"`{}]/)
    .filter(isShadowBar)
    .map(shadow => ({ property: 'box-shadow', value: partsOf(shadow).join(' ') }))
  const drawnBars = blocksOf(text).map(declarationsIn).flatMap(drawnBar)
  return [...declarationsIn(text).filter(isBorderBar), ...shadows, ...drawnBars]
    .map(({ property, value }) => `${property}: ${value}`)
}

/** The bars of the files, each with the path of its file from `root`. */
function barsOfFiles(root: string, files: readonly string[]): string[] {
  return files.flatMap(file => barsIn(readFileSync(file, 'utf8')).map(bar => `${posixRelative(root, file)}: ${bar}`))
}

/** The bars that the list does not allow, and the entries of the list that match no bar. */
function compareWithList(found: readonly string[], list: readonly string[]) {
  return {
    unlisted: found.filter(bar => !list.includes(bar)),
    unused: list.filter(entry => !found.includes(entry)),
  }
}

describe('one-sided bars', () => {
  it.each([
    ['a border', `borderInlineStart: '3px solid var(--danger)'`],
    ['the width of a border', `borderInlineStartWidth: '3px'`],
    ['a width without a unit', `borderLeftWidth: 3`],
    ['a width for each side', `borderWidth: '0 0 0 3px'`],
    ['a width for each side from a token', `border-width: 0 0 0 var(--space-2);`],
    ['a quoted key', `'borderBottom': '2px solid transparent'`],
    ['a constant', `borderLeft: \`\${BAR}px solid red\``],
    ['a constant that holds the unit', `borderLeft: \`\${BAR} solid red\``],
    ['a constant that holds the whole border', `borderLeft: BAR`],
    ['a width from a token', `borderLeft: 'var(--space-1) solid red'`],
    ['a border of one state', `borderLeft: active ? '3px solid red' : 'none'`],
    ['an inset shadow', `boxShadow: 'inset 3px 0 0 var(--primary)'`],
    ['an inset shadow at the bottom', `boxShadow: 'inset 0 -2px 0 var(--primary)'`],
    ['an inset shadow without a blur', `boxShadow: 'inset 3px 0 var(--primary)'`],
    ['an inset shadow with a spread', `boxShadow: 'inset 3px 0 0 0 var(--primary)'`],
    ['an inset shadow from a constant', `boxShadow: \`inset \${BAR}px 0 0 var(--primary)\``],
    ['an inset shadow behind another shadow', `box-shadow: 0 1px 2px var(--border), 3px 0 0 var(--primary) inset;`],
    ['plain CSS', `border-left: 3px solid var(--danger);`],
    ['a pseudo-element', `'&::before': { content: '""', position: 'absolute', left: 0, width: '4px', height: '100%' }`],
    ['a pseudo-element from a constant', `'&::before': { content: '""', position: 'absolute', left: 0, width: \`\${BAR}px\` }`],
    ['a pseudo-element at the bottom, in plain CSS', `.tab::after { content: ""; position: absolute; bottom: 0; height: 2px; }`],
    ['a pseudo-element from a constant that holds the unit', `'&::before': { content: '""', position: 'absolute', left: 0, width: BAR }`],
    ['a pseudo-element from a constant with the unit in a template', `'&::before': { content: '""', position: 'absolute', left: 0, width: \`\${BAR}\`, height: '100%' }`],
    ['a pseudo-element with a size from a token', `'&::before': { content: '""', position: 'absolute', left: 0, width: 'var(--space-1)', height: 'auto' }`],
    ['a pseudo-element with a size in another unit', `'&::before': { content: '""', position: 'absolute', left: 0, width: '0.25rem', height: 'calc(100% - 8px)' }`],
    ['a pseudo-element with quoted keys', `'&::before': { 'content': '""', 'position': 'absolute', 'left': 0, 'width': '4px' }`],
    ['a pseudo-element with a nested rule', `'&::before': { 'content': '""', 'position': 'absolute', '@media': { '(hover: hover)': { opacity: 1 } }, 'width': '4px' }`],
    ['a pseudo-element with a nested rule, in plain CSS', `.tab::after { content: ""; position: absolute; a:hover & { opacity: 1; } height: 2px; }`],
  ])('finds %s', (_, source) => {
    expect(barsIn(source)).toHaveLength(1)
  })

  it.each([
    ['a divider', `borderBottom: '1px solid var(--border)'`],
    ['a divider with a color of many parts', `borderTop: '1px solid color-mix(in srgb, var(--border) 35%, transparent)'`],
    ['no border', `borderBottom: 'none', borderRight: 0`],
    ['a border on every side', `border: '2px solid var(--ring)'`],
    ['the same width on every side', `borderWidth: 'var(--space-1)'`],
    ['dividers for each side', `borderWidth: '1px 0'`],
    ['the radius of a corner', `borderTopLeftRadius: 'var(--radius-pill)'`],
    ['a ring', `boxShadow: 'inset 0 0 0 1.5px var(--primary)'`],
    ['a blurred inset shadow', `boxShadow: 'inset 0 2px 4px var(--border)'`],
    ['the offsets of a box', `inset: '3px 0 0'`],
    ['a drawn divider', `'&::before': { content: '""', position: 'absolute', left: 0, width: '1px', height: '100%' }`],
    ['a drawn divider with a length from a token', `'&::before': { content: '""', position: 'absolute', left: 0, width: '1px', height: 'var(--row-height)' }`],
    ['a fade over the end of a text', `'&::after': { content: '""', position: 'absolute', insetInline: 0, bottom: 0, height: '2.5rem' }`],
    ['a dot', `'&::before': { content: '""', position: 'absolute', left: 0, width: '4px', height: '4px' }`],
    ['a dot from a constant', `'&::before': { content: '""', position: 'absolute', left: 0, width: DOT, height: DOT }`],
    ['a pseudo-element that covers a row', `'&::before': { content: '""', position: 'absolute', inset: 0 }`],
    ['a pseudo-element with the size of its row', `'&::before': { content: '""', position: 'absolute', width: '100%', height: 'auto' }`],
    ['a small part that is no pseudo-element', `mark: { justifyContent: 'center', position: 'absolute', width: '4px' }`],
  ])('accepts %s', (_, source) => {
    expect(barsIn(source)).toEqual([])
  })

  // Only the same size on both axes proves a dot. Otherwise each of the two can be the short one.
  it.each([
    ['a token', `width: '4px', height: 'var(--row-height)'`, ['width: 4px', 'height: var(--row-height)']],
    ['a constant', `width: BAR, height: \`\${ROW_HEIGHT}px\``, ['width: BAR', 'height: <ROW_HEIGHT>px']],
  ])('count as bars when the other size comes from %s', (_, sizes, bars) => {
    expect(barsIn(`'&::before': { content: '""', position: 'absolute', left: 0, ${sizes} }`)).toEqual(bars)
  })

  it('need an entry of their own in the list, and an entry needs its bar', () => {
    const divider = 'a.css.ts: border-right: 2px solid var(--code-background)'
    const highlight = 'a.css.ts: box-shadow: inset 3px 0 0 var(--primary)'
    expect(compareWithList([divider, highlight], [divider])).toEqual({ unlisted: [highlight], unused: [] })
    expect(compareWithList([], [divider])).toEqual({ unlisted: [], unused: [divider] })
  })

  // The web site and the OAuth pages follow the same rule, and they use no `.css.ts` file.
  it('exist on no other surface', () => {
    const siteStyles = collectFiles(join(repoRoot, 'site', 'assets', 'css'), { matches: name => name.endsWith('.css') })
    const pages = collectFiles(join(repoRoot, 'backend', 'internal', 'oauthpage'), { matches: name => name.endsWith('.go') })
    expect(siteStyles.length).toBeGreaterThan(5)
    expect(pages.length).toBeGreaterThan(0)
    // The dashed line is the tunnel in the drawing of the network, and it belongs to no row and no box.
    expect(barsOfFiles(repoRoot, [...siteStyles, ...pages])).toEqual(['site/assets/css/home.css: border-bottom: 2px dashed var(--lm-theme-primary)'])
  })

  it('exist in no stylesheet of the app, except where the rule allows them', () => {
    const styles = [...collectStyleFiles(srcRoot), join(srcRoot, 'lib', 'pierreUnsafeCss.ts'), join(srcRoot, 'components', 'artifacts', 'artifactHtmlExport.ts')]
    expect(compareWithList(barsOfFiles(srcRoot, styles), [...ALLOWED.keys()])).toEqual({ unlisted: [], unused: [] })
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

  /** The declarations of a border outside `@layer components`, which win over every layer of the app. */
  function bordersOutsideLayer(css: string): Declaration[] {
    const open: string[] = []
    return css.replace(/\/\*[\s\S]*?\*\//g, '').split(/(?<=[{};])/).flatMap((text) => {
      const layered = open.some(prelude => /^@layer\s+components\s*\{$/.test(prelude))
      if (text.endsWith('{'))
        open.push(text.trim())
      else if (text.endsWith('}'))
        open.pop()
      return layered || text.endsWith('{')
        ? []
        : declarationsIn(text).filter(({ property }) => property.startsWith('border'))
    })
  }

  // A border shorthand resets the width, the style, and the color of each side, so it removes the
  // bar in every variant. When Oat draws the bar in another way, one of these lists changes.
  it.each([
    ['alerts', 'alert.css', '[role="alert"]', ['border-left-width: var(--space-2)', 'border-width: 0 0 0 var(--space-2)']],
    ['toasts', 'toast.css', '.toast', ['border-inline-start-width: var(--space-1)']],
  ])('are gone from %s', (_, file, selector, bars) => {
    expect(barsIn(oatCss(file))).toEqual(bars)
    expect(bordersOutsideLayer(oatCss(file))).toEqual([])
    expect(override(selector)).toMatch(/\n\s+border: '1px solid var\(--[\w-]+\)',\n/)
  })

  it('would return when a rule of Oat left its layer', () => {
    const rule = '.toast { color: red; &[data-variant] { border-left: 3px solid red } }'
    expect(bordersOutsideLayer(`@layer components { ${rule} }`)).toEqual([])
    const bar = [{ property: 'border-left', value: '3px solid red' }]
    expect(bordersOutsideLayer(`@layer components { .alert { border: 0; } } ${rule}`)).toEqual(bar)
    expect(bordersOutsideLayer(`@layer utilities { ${rule} }`)).toEqual(bar)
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
