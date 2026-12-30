// The checks of the look of the built site: its colors against the theme contract (contracts/theme-default.json), and
// the style of the parts that Hextra draws.

import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { join, relative, resolve } from 'node:path'
import { computeDiagramPaletteVars, DIAGRAM_POLARITY_VARS } from '../frontend/src/styles/diagramPaletteCore.ts'
import { walkFilesByExtension, withDocument } from './built-site.mjs'

/** Put each local stylesheet into the page, so that jsdom applies it. Returns how many the page has. */
function inlineStylesheets(document, publicDir) {
  const stylesheets = document.querySelectorAll('link[rel~="stylesheet"][href^="/"]:not([href^="//"])')
  for (const link of stylesheets) {
    const style = document.createElement('style')
    style.textContent = readFileSync(join(publicDir, link.getAttribute('href')), 'utf8')
    link.replaceWith(style)
  }
  return stylesheets.length
}

/** Check that the built CSS shows one provider icon per slot in both themes. */
export function providerIconThemeErrors(html, publicDir) {
  return withDocument(html, (document, window) => {
    if (inlineStylesheets(document, publicDir) === 0)
      return ['the supported-agents page has no local stylesheet']

    const iconSlots = [
      ['logo grid', '.provider-logos > .provider-link'],
      ['matrix header', '.feature-matrix thead .provider-link'],
      ['feature group header', '.feature-group-logo .provider-link'],
    ]
    const errors = new Set()
    for (const theme of ['light', 'dark']) {
      document.documentElement.classList.toggle('dark', theme === 'dark')
      for (const [label, selector] of iconSlots) {
        const slots = document.querySelectorAll(selector)
        if (slots.length === 0)
          errors.add(`the ${label} contains no provider icons`)
        for (const slot of slots) {
          const lightIcon = slot.querySelector('img:not(.lm-theme-dark)')
          const darkIcon = slot.querySelector('img.lm-theme-dark')
          const expected = theme === 'dark'
            ? darkIcon ?? lightIcon
            : lightIcon
          const visible = Array.from(slot.querySelectorAll('img')).filter(icon => window.getComputedStyle(icon).display !== 'none')
          if (visible.length !== 1 || visible[0] !== expected) {
            const provider = slot.querySelector('.provider-hover-label')?.textContent ?? slot.outerHTML
            errors.add(`${label} icon for ${provider} must show only its ${theme} theme variant`)
          }
        }
      }
    }
    return [...errors]
  })
}

/**
 * Check in both themes that no tab of a page has a bar on one side, and that a fill marks the selected tab. Hextra
 * draws a line below its selected tab, and site/assets/css/custom.css removes it. The check reads the computed style,
 * so it also fails when a new version of Hextra draws a bar that no rule of the site removes.
 */
export function tabStyleErrors(html, publicDir) {
  return withDocument(html, (document, window) => {
    inlineStylesheets(document, publicDir)
    const tabs = Array.from(document.querySelectorAll('[role="tab"]'))
    const [selected, other] = ['true', 'false'].map(state => tabs.find(tab => tab.getAttribute('aria-selected') === state))
    if (!selected || !other)
      return ['the page has no selected tab beside another one']

    const hasBar = (tab) => {
      const style = window.getComputedStyle(tab)
      const borders = ['top', 'right', 'bottom', 'left'].map(side => style.getPropertyValue(`border-${side}-width`))
      const drawn = ['::before', '::after']
        .map(pseudo => window.getComputedStyle(tab, pseudo))
        .some(({ content, position }) => content.startsWith('"') && position === 'absolute')
      return new Set(borders).size > 1 || /\binset\b/.test(style.boxShadow) || drawn
    }
    const fillOf = tab => window.getComputedStyle(tab).backgroundColor
    return ['light', 'dark'].flatMap((theme) => {
      document.documentElement.classList.toggle('dark', theme === 'dark')
      const errors = tabs.filter(hasBar).map(tab => `the tab ${tab.textContent.trim()} has a bar on one side in the ${theme} theme`)
      if (fillOf(selected) === fillOf(other))
        errors.push(`no fill marks the selected tab in the ${theme} theme`)
      return errors
    })
  })
}

/** A hex color as six lowercase digits, or null for a value that is no hex color. */
function normalizeHexColor(value) {
  const match = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(value.trim())
  if (!match)
    return null
  const digits = match[1].toLowerCase()
  return `#${digits.length === 3
    ? [...digits].map(digit => digit + digit).join('')
    : digits}`
}

/**
 * The plain colors of one palette of contracts/theme-default.json, as `{ name: hex }`. The name
 * is the token without its `--` and without a leading `lm-`, as site/assets/css/theme-tokens.css
 * writes it. A token with an alpha part, or one that refers to another variable, has no entry.
 */
export function themeColors(palette) {
  const colors = {}
  for (const [token, value] of Object.entries(palette)) {
    const rgb = /^rgb\((\d{1,3}) (\d{1,3}) (\d{1,3})\)$/.exec(value)
    const hex = rgb
      ? `#${rgb.slice(1).map(part => Number(part).toString(16).padStart(2, '0')).join('')}`
      : normalizeHexColor(value)
    if (hex)
      colors[token.replace(/^--/, '').replace(/^lm-/, '')] = hex
  }
  return colors
}

/** The main stylesheet of the build, as `{ rel, css }`, or `{ error }` when the build holds not exactly one. */
function mainStylesheet(publicDir) {
  const cssDir = resolve(publicDir, 'css/compiled')
  const names = existsSync(cssDir)
    ? readdirSync(cssDir).filter(name => /^main\..*css$/.test(name))
    : []
  if (names.length !== 1)
    return { error: `css/compiled: found ${names.length} main stylesheets, expected 1` }
  return {
    rel: `css/compiled/${names[0]}`,
    css: readFileSync(resolve(cssDir, names[0]), 'utf8'),
  }
}

/**
 * The steps of the gray scale of the site that the app has no token for, and the two light tokens of the contract
 * that site/assets/css/theme-tokens.css mixes each one from. The check reads no ratio: a step must lie between its
 * two tokens, channel by channel.
 */
const SITE_GRAY_STEPS = {
  200: ['faint', 'input'],
  600: ['muted-foreground', 'foreground'],
  700: ['muted-foreground', 'foreground'],
  800: ['muted-foreground', 'foreground'],
}

/** The red, green, and blue parts of a `#rrggbb` color. */
function hexChannels(hex) {
  return [1, 3, 5].map(start => Number.parseInt(hex.slice(start, start + 2), 16))
}

/**
 * Check the gray steps that the site mixes from the contract (SITE_GRAY_STEPS): each `--lm-site-gray-<step>` is one
 * hex color between its two tokens of `theme`, and `--hx-color-gray-<step>` uses it.
 */
export function verifySiteGrays(publicDir, theme) {
  const stylesheet = mainStylesheet(publicDir)
  if (stylesheet.error)
    return [stylesheet.error]
  const { rel, css } = stylesheet
  const light = themeColors(theme.light)
  const errors = []
  for (const [step, [from, to]] of Object.entries(SITE_GRAY_STEPS)) {
    const property = `--lm-site-gray-${step}`
    if (!light[from] || !light[to]) {
      errors.push(`${rel}: the light palette of contracts/theme-default.json has no plain --${from} or --${to}, which ${property} mixes`)
      continue
    }
    const values = declaredValues(css, property)
    const value = values.length === 1
      ? normalizeHexColor(values[0])
      : null
    if (!value) {
      errors.push(`${rel}: ${property} is ${JSON.stringify(values)}, expected one hex color`)
      continue
    }
    const [low, high] = [
      hexChannels(light[from]),
      hexChannels(light[to]),
    ]
    if (hexChannels(value).some((channel, index) => channel < Math.min(low[index], high[index]) || channel > Math.max(low[index], high[index])))
      errors.push(`${rel}: ${property} is ${value}, outside --${from} ${light[from]} and --${to} ${light[to]}`)
    if (!declaredValues(css, `--hx-color-gray-${step}`).includes(`var(${property})`))
      errors.push(`${rel}: --hx-color-gray-${step} does not use ${property}`)
  }
  return errors
}

/** Every value that a stylesheet declares for one custom property, in the order of the file. */
function declaredValues(css, property) {
  const pattern = new RegExp(`(?:^|[{;\\s])${property.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}\\s*:\\s*([^;}]+)`, 'g')
  return Array.from(css.matchAll(pattern), match => match[1].trim())
}

/** The red, green, and blue parts of `hsl(hue saturation lightness)`, each from 0 to 255. */
function hslToRgb(hue, saturation, lightness) {
  const chroma = (1 - Math.abs(2 * lightness - 1)) * saturation
  const sector = (((hue % 360) + 360) % 360) / 60
  const second = chroma * (1 - Math.abs((sector % 2) - 1))
  const [red, green, blue] = [
    [chroma, second, 0],
    [second, chroma, 0],
    [0, chroma, second],
    [0, second, chroma],
    [second, 0, chroma],
    [chroma, 0, second],
  ][Math.min(5, Math.floor(sector))]
  const offset = lightness - chroma / 2
  return [red, green, blue].map(part => Math.round((part + offset) * 255))
}

/**
 * The lightness of step 600 of the primary scale of Hextra, as a part of the lightness input.
 * Hextra derives the step as `calc(calc(var(--primary-lightness) / 50) * 45)`.
 */
const HEXTRA_PRIMARY_600_LIGHTNESS = 45 / 50

/**
 * Check that the main stylesheet of the built site states the colors of the default theme of the
 * app, which `theme` holds (contracts/theme-default.json). site/assets/css/theme-tokens.css writes
 * them, and every other stylesheet of the site reads them, so one wrong value here recolors the
 * whole site. The check covers:
 * - each plain color of both palettes, as `--lm-theme-<mode>-<name>`
 * - step 600 of the primary scale of Hextra, which must be the primary color of each mode
 * - the three inputs of that scale, which must give the primary color at step 600
 */
export function verifyThemeColors(publicDir, theme) {
  const stylesheet = mainStylesheet(publicDir)
  if (stylesheet.error)
    return [stylesheet.error]
  const { rel, css } = stylesheet
  const errors = []

  const primary = {}
  for (const mode of ['light', 'dark']) {
    const colors = themeColors(theme[mode])
    primary[mode] = colors.primary
    if (!primary[mode])
      errors.push(`${rel}: the ${mode} palette of contracts/theme-default.json has no plain --primary color`)
    for (const [name, expected] of Object.entries(colors)) {
      const property = `--lm-theme-${mode}-${name}`
      const actual = declaredValues(css, property).map(value => normalizeHexColor(value) ?? value)
      if (actual.length !== 1 || actual[0] !== expected)
        errors.push(`${rel}: ${property} is ${JSON.stringify(actual)}, expected [${JSON.stringify(expected)}] from contracts/theme-default.json`)
    }
  }
  if (errors.length > 0)
    return errors

  // Hextra declares step 600 as a formula. The two hex values after it are the pins of the site.
  const pins = declaredValues(css, '--hx-color-primary-600').map(normalizeHexColor).filter(Boolean)
  const expectedPins = [primary.light, primary.dark]
  if (JSON.stringify(pins) !== JSON.stringify(expectedPins))
    errors.push(`${rel}: --hx-color-primary-600 is pinned to ${JSON.stringify(pins)}, expected ${JSON.stringify(expectedPins)}`)

  // Each input has the two defaults of Hextra first, and then the light and the dark value of the site.
  const inputs = ['hue', 'saturation', 'lightness'].map(input => declaredValues(css, `--primary-${input}`).slice(-2).map(Number.parseFloat))
  for (const [index, mode] of ['light', 'dark'].entries()) {
    const [hue, saturation, lightness] = inputs.map(values => values[index])
    if (![hue, saturation, lightness].every(Number.isFinite)) {
      errors.push(`${rel}: the ${mode} inputs of the primary scale are not numbers`)
      continue
    }
    const expected = hexChannels(primary[mode])
    const actual = hslToRgb(hue, saturation / 100, (lightness / 100) * HEXTRA_PRIMARY_600_LIGHTNESS)
    if (actual.some((part, channel) => Math.abs(part - expected[channel]) > 1))
      errors.push(`${rel}: the ${mode} primary scale gives rgb(${actual.join(' ')}) at step 600, expected ${primary[mode]}`)
  }
  return errors
}

/** Normalize a CSS numeric literal so minified `.25rem` matches `0.25rem`. */
function normalizeCssNumber(value) {
  return value.trim().replace(/(^|[\s(/,])\.(\d)/g, '$10.$2')
}

/** Normalize a CSS scrim `rgb(r g b / a)` literal across minified whitespace and trailing decimal zeros. */
function normalizeCssColorExpr(value) {
  return normalizeCssNumber(value)
    .replace(/\s*\/\s*/g, ' / ')
    .replace(/\s+/g, ' ')
    .replace(/(\d\.\d*[1-9])0+(?=[)\s]|$)/g, '$1')
}

/** Strip CSS block comments outside quoted strings while keeping token separation. */
function stripCssComments(css) {
  let out = ''
  let quote = null
  for (let i = 0; i < css.length; i++) {
    const ch = css[i]
    if (ch === '\\') {
      out += ch
      if (i + 1 < css.length)
        out += css[++i]
      continue
    }
    if (quote) {
      out += ch
      if (ch === quote)
        quote = null
      continue
    }
    if (ch === '\'' || ch === '"') {
      quote = ch
      out += ch
      continue
    }
    if (ch === '/' && css[i + 1] === '*') {
      const end = css.indexOf('*/', i + 2)
      out += ' '
      if (end === -1)
        break
      i = end + 1
      continue
    }
    out += ch
  }
  return out
}

/** Find the closing `}` matching the `{` at `openIndex`, respecting escapes, nested braces, and quoted strings. */
function findMatchingBrace(css, openIndex) {
  let depth = 1
  let quote = null
  for (let i = openIndex + 1; i < css.length; i++) {
    const ch = css[i]
    if (ch === '\\') {
      i++
      continue
    }
    if (quote) {
      if (ch === quote)
        quote = null
      continue
    }
    if (ch === '\'' || ch === '"') {
      quote = ch
      continue
    }
    if (ch === '{') {
      depth++
    }
    else if (ch === '}') {
      depth--
      if (depth === 0)
        return i
    }
  }
  return -1
}

/** Remove nested `{ ... }` blocks from a rule body, leaving its direct declarations separated by `;`. */
function stripNestedRuleBlocks(body) {
  let out = ''
  let quote = null
  let stmtStart = 0
  for (let i = 0; i < body.length; i++) {
    const ch = body[i]
    if (ch === '\\') {
      i++
      continue
    }
    if (quote) {
      if (ch === quote)
        quote = null
      continue
    }
    if (ch === '\'' || ch === '"') {
      quote = ch
      continue
    }
    if (ch === ';') {
      out += body.slice(stmtStart, i + 1)
      stmtStart = i + 1
      continue
    }
    if (ch === '{') {
      const closeIndex = findMatchingBrace(body, i)
      if (closeIndex === -1)
        break
      if (out.length > 0 && !out.endsWith(';'))
        out += ';'
      i = closeIndex
      stmtStart = closeIndex + 1
    }
  }
  if (stmtStart < body.length)
    out += body.slice(stmtStart)
  return out
}

/** Split a CSS selector list on top-level commas outside escapes, parentheses, brackets, and quoted strings. */
function splitSelectorList(prelude) {
  const selectors = []
  let start = 0
  let parenDepth = 0
  let bracketDepth = 0
  let quote = null
  for (let i = 0; i < prelude.length; i++) {
    const ch = prelude[i]
    if (ch === '\\') {
      i++
      continue
    }
    if (quote) {
      if (ch === quote)
        quote = null
      continue
    }
    if (ch === '\'' || ch === '"') {
      quote = ch
    }
    else if (ch === '(') {
      parenDepth++
    }
    else if (ch === ')') {
      parenDepth = Math.max(0, parenDepth - 1)
    }
    else if (ch === '[') {
      bracketDepth++
    }
    else if (ch === ']') {
      bracketDepth = Math.max(0, bracketDepth - 1)
    }
    else if (ch === ',' && parenDepth === 0 && bracketDepth === 0) {
      selectors.push(prelude.slice(start, i).trim())
      start = i + 1
    }
  }
  selectors.push(prelude.slice(start).trim())
  return selectors
}

/** Extract direct declarations from matching `:root` or `.dark` rule blocks, including inside `@layer` wrappers. */
function extractRuleBlocks(css, selector) {
  const clean = stripCssComments(css)
  const collected = []

  const scan = (source) => {
    let i = 0
    let quote = null
    let preludeStart = 0
    while (i < source.length) {
      const ch = source[i]
      if (ch === '\\') {
        i += 2
        continue
      }
      if (quote) {
        if (ch === quote)
          quote = null
        i++
        continue
      }
      if (ch === '\'' || ch === '"') {
        quote = ch
        i++
        continue
      }
      if (ch === ';') {
        preludeStart = i + 1
        i++
        continue
      }
      if (ch === '{') {
        const closeIndex = findMatchingBrace(source, i)
        if (closeIndex === -1)
          break
        const prelude = source.slice(preludeStart, i).trim()
        const body = source.slice(i + 1, closeIndex)
        if (/^@layer(?:\s|$)/i.test(prelude))
          scan(body)
        else if (!prelude.startsWith('@') && splitSelectorList(prelude).includes(selector))
          collected.push(stripNestedRuleBlocks(body))
        i = closeIndex + 1
        preludeStart = i
        continue
      }
      i++
    }
  }

  scan(clean)
  return collected.join(';')
}

/**
 * Check that the built site's main stylesheet emits the structural tokens from
 * contracts/design-tokens.json (radii ladder, code wash percentage, scrollbar
 * geometry and thumb alphas, scrim light/dark values, and richCard geometry).
 */
export function verifyDesignTokens(publicDir, designTokens) {
  const stylesheet = mainStylesheet(publicDir)
  if (stylesheet.error)
    return [stylesheet.error]
  const { rel, css } = stylesheet
  const errors = []

  for (const [key, expected] of Object.entries(designTokens.radii)) {
    const property = `--lm-radius-${key}`
    const actual = declaredValues(css, property).map(normalizeCssNumber)
    if (actual.length !== 1 || actual[0] !== normalizeCssNumber(expected))
      errors.push(`${rel}: ${property} is ${JSON.stringify(actual)}, expected [${JSON.stringify(expected)}] from contracts/design-tokens.json`)
  }

  const codeWash = declaredValues(css, '--lm-code-wash')
  const expectedWashPct = `${designTokens.code.blockTintPercent}%`
  if (codeWash.length !== 1 || !codeWash[0].includes(expectedWashPct))
    errors.push(`${rel}: --lm-code-wash is ${JSON.stringify(codeWash)}, expected one declaration using ${expectedWashPct} from contracts/design-tokens.json`)

  const expectedWidth = `${designTokens.scrollbar.widthPx}px`
  const widthValues = declaredValues(css, '--lm-scrollbar-width')
  if (widthValues.length !== 1 || widthValues[0] !== expectedWidth)
    errors.push(`${rel}: --lm-scrollbar-width is ${JSON.stringify(widthValues)}, expected [${JSON.stringify(expectedWidth)}]`)

  const expectedInset = `${designTokens.scrollbar.thumbInsetPx}px`
  const insetValues = declaredValues(css, '--lm-scrollbar-inset')
  if (insetValues.length !== 1 || insetValues[0] !== expectedInset)
    errors.push(`${rel}: --lm-scrollbar-inset is ${JSON.stringify(insetValues)}, expected [${JSON.stringify(expectedInset)}]`)

  for (const [property, alpha] of [
    ['--lm-scrollbar', designTokens.scrollbar.thumbAlpha],
    ['--lm-scrollbar-hover', designTokens.scrollbar.thumbHoverAlpha],
  ]) {
    const values = declaredValues(css, property).map(normalizeCssNumber)
    const alphaToken = `/ ${alpha})`
    if (values.length !== 1 || !values[0].replace(/\s*\/\s*/, ' / ').includes(alphaToken))
      errors.push(`${rel}: ${property} is ${JSON.stringify(values)}, expected one declaration with alpha ${alpha} from contracts/design-tokens.json`)
  }

  const rootBlocks = extractRuleBlocks(css, ':root')
  const darkBlocks = extractRuleBlocks(css, '.dark')

  for (const [selector, blocks, expectedRaw] of [
    [':root', rootBlocks, designTokens.scrim.light],
    ['.dark', darkBlocks, designTokens.scrim.dark],
  ]) {
    const actual = declaredValues(blocks, '--lm-scrim').map(normalizeCssColorExpr)
    const expected = normalizeCssColorExpr(expectedRaw)
    if (actual.length !== 1 || actual[0] !== expected)
      errors.push(`${rel}: ${selector} --lm-scrim is ${JSON.stringify(actual)}, expected [${JSON.stringify(expected)}] from contracts/design-tokens.json`)
  }

  for (const [property, expected] of [
    ['--lm-rich-card-max-height', `${designTokens.richCard.maxStageHeightPx}px`],
    ['--lm-floating-toolbar-button', `${designTokens.richCard.floatingToolbarButtonPx}px`],
    ['--lm-floating-toolbar-clearance', `${designTokens.richCard.floatingToolbarClearancePx}px`],
  ]) {
    const values = declaredValues(rootBlocks, property)
    if (values.length !== 1 || values[0] !== expected)
      errors.push(`${rel}: ${property} is ${JSON.stringify(values)}, expected [${JSON.stringify(expected)}] from contracts/design-tokens.json`)
  }

  return errors
}

/**
 * Check that every built `css/page/*diagram-palette*.css` bundle declares the
 * exact light (`:root`) and dark (`.dark`) `--pele-*` hex colors computed from
 * `contracts/theme-default.json` and `contracts/design-tokens.json`.
 */
export function verifyDiagramPalette(publicDir, theme, designTokens) {
  const pageCssDir = resolve(publicDir, 'css/page')
  const names = existsSync(pageCssDir)
    ? readdirSync(pageCssDir).filter(name => /diagram-palette.*\.css$/.test(name)).sort()
    : []
  if (names.length === 0)
    return ['css/page: found 0 diagram-palette stylesheets, expected at least 1']

  const dangerMix = designTokens.derivedColors.dangerTextForegroundMixPercent
  const expectedLight = {
    ...DIAGRAM_POLARITY_VARS,
    ...computeDiagramPaletteVars({
      palette: theme.light,
      terminal: theme.terminal.light,
      dangerTextForegroundMixPercent: dangerMix,
    }),
  }
  const expectedDark = computeDiagramPaletteVars({
    palette: theme.dark,
    terminal: theme.terminal.dark,
    dangerTextForegroundMixPercent: dangerMix,
  })

  const errors = []
  for (const name of names) {
    const rel = `css/page/${name}`
    const css = readFileSync(resolve(pageCssDir, name), 'utf8')
    const rootBlocks = extractRuleBlocks(css, ':root')
    const darkBlocks = extractRuleBlocks(css, '.dark')

    for (const [selector, blocks, expectedMap] of [
      [':root', rootBlocks, expectedLight],
      ['.dark', darkBlocks, expectedDark],
    ]) {
      for (const [property, expectedHex] of Object.entries(expectedMap)) {
        const expected = normalizeHexColor(expectedHex) ?? expectedHex
        const actual = declaredValues(blocks, property).map(val => normalizeHexColor(val) ?? val)
        if (actual.length !== 1 || actual[0] !== expected)
          errors.push(`${rel}: ${selector} ${property} is ${JSON.stringify(actual)}, expected [${JSON.stringify(expected)}]`)
      }
    }
  }

  return errors
}

/**
 * Expected `.dark` mapping of Hextra's gray scale (50..950) onto LeapMux's dark
 * contract tokens.
 */
const DARK_GRAY_RAMP = {
  50: 'foreground',
  100: 'foreground',
  200: 'secondary-foreground',
  300: 'secondary-foreground',
  400: 'muted-foreground',
  500: 'muted-foreground',
  600: 'faint-foreground',
  700: 'border',
  800: 'secondary',
  900: 'card',
  950: 'background',
}

/**
 * Check that `.dark` remaps every step of `--hx-color-gray-50..950` onto its
 * corresponding dark contract variable (`--lm-theme-dark-<token>`).
 */
export function verifyDarkGrayRamp(publicDir, theme) {
  const stylesheet = mainStylesheet(publicDir)
  if (stylesheet.error)
    return [stylesheet.error]
  const { rel, css } = stylesheet
  const darkColors = themeColors(theme.dark)
  const darkBlocks = extractRuleBlocks(css, '.dark')
  const errors = []

  for (const [step, tokenName] of Object.entries(DARK_GRAY_RAMP)) {
    if (!darkColors[tokenName])
      errors.push(`${rel}: contracts/theme-default.json dark palette is missing plain token --${tokenName} needed for --hx-color-gray-${step}`)
    const expected = `var(--lm-theme-dark-${tokenName})`
    const values = declaredValues(darkBlocks, `--hx-color-gray-${step}`)
    if (!values.includes(expected))
      errors.push(`${rel}: .dark does not map --hx-color-gray-${step} to ${expected} (found ${JSON.stringify(values)})`)
  }

  return errors
}

const TAILWIND_CALLOUT_BG_RE = /\bhx:bg-(?:blue|amber|red|green|purple|orange)-100\b/g

/**
 * Check that built HTML pages emit zero Tailwind pastel callout classes
 * (`hx:bg-{blue,amber,red,green,purple,orange}-100`), confirming the warm
 * `_shortcodes/callout.html` override is active everywhere.
 */
export function verifyCalloutClasses(publicDir) {
  const errors = []
  for (const file of walkFilesByExtension(publicDir, '.html')) {
    const html = readFileSync(file, 'utf8')
    const leaked = [
      ...new Set(Array.from(html.matchAll(TAILWIND_CALLOUT_BG_RE), match => match[0])),
    ]
    if (leaked.length > 0)
      errors.push(`${relative(publicDir, file)}: leaked Tailwind callout classes: ${leaked.join(', ')}`)
  }
  return errors
}
