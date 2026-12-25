import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { renderSiteDiagramPaletteCss } from './prepare-site-diagrams.mjs'
import { scratchDirectories, writeFiles } from './test-support.mjs'
import { tabStyleErrors, themeColors, verifyCalloutClasses, verifyDarkGrayRamp, verifyDesignTokens, verifyDiagramPalette, verifySiteGrays, verifyThemeColors } from './verify-site-theme.mjs'

describe('themeColors', () => {
  it('gives each plain color as hex, under the name that the token stylesheet writes', () => {
    expect(themeColors({
      '--primary': 'rgb(13 148 136)',
      '--primary-foreground': 'rgb(255 255 255)',
      '--lm-danger-subtle': 'rgb(253 235 233)',
      '--lm-opencode-inner': '#4B4646',
      '--background': 'rgb(0 0 0)',
    })).toEqual({
      'primary': '#0d9488',
      'primary-foreground': '#ffffff',
      'danger-subtle': '#fdebe9',
      'opencode-inner': '#4b4646',
      'background': '#000000',
    })
  })

  it('reads a short hex color as layouts/_partials/theme-color.html reads it', () => {
    expect(themeColors({ '--lm-short': '#AbC' })).toEqual({ short: '#aabbcc' })
  })

  it('leaves out a value with an alpha part and a value that refers to another variable', () => {
    expect(themeColors({
      '--lm-bg-translucent': 'rgba(255, 254, 252, 0.5)',
      '--scrollbar-thumb': 'rgb(from var(--muted-foreground) r g b / 0.35)',
      '--scrollbar-track': 'transparent',
      '--half': 'rgb(13 148 136 / 0.5)',
    })).toEqual({})
    expect(themeColors({})).toEqual({})
  })
})

describe('verifySiteGrays', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)
  const THEME = {
    light: {
      '--faint': 'rgb(241 239 234)',
      '--input': 'rgb(215 210 203)',
      '--muted-foreground': 'rgb(120 117 111)',
      '--foreground': 'rgb(34 32 30)',
    },
    dark: {},
  }
  /** The stylesheet as the build writes it: the gray steps of Hextra, then the mixes and the steps of the site. */
  const stylesheet = (grays = {
    200: '#e5e2dd',
    600: '#5e5c57',
    700: '#464440',
    800: '#302e2b',
  }) => {
    const steps = Object.keys(grays)
    return `:root{${steps.map(step => `--hx-color-gray-${step}:#777`).join(';')}}`
      + `:root{${Object.entries(grays).map(([step, color]) => `--lm-site-gray-${step}:${color}`).join(';')}}`
      + `:root{${steps.map(step => `--hx-color-gray-${step}:var(--lm-site-gray-${step})`).join(';')}}`
  }
  const verify = (css, theme = THEME) => {
    const publicDir = scratch.create('site-grays')
    writeFiles(publicDir, { 'css/compiled/main.min.0123abcd.css': css })
    return verifySiteGrays(publicDir, theme)
  }
  const FILE = 'css/compiled/main.min.0123abcd.css'

  it('accepts each step that lies between its two tokens and that the scale uses', () => {
    expect(verify(stylesheet())).toEqual([])
  })

  // A palette change moves both tokens, and a step that kept its old value falls outside them.
  it('reports a step outside its two tokens', () => {
    expect(verify(stylesheet({
      200: '#c8c4bd',
      600: '#5e5c57',
      700: '#464440',
      800: '#302e2b',
    })))
      .toEqual([`${FILE}: --lm-site-gray-200 is #c8c4bd, outside --faint #f1efea and --input #d7d2cb`])
  })

  it('reports a step that is missing, that is no hex color, or that the scale does not use', () => {
    expect(verify(stylesheet().replace('--lm-site-gray-700:#464440', ''))).toContain(`${FILE}: --lm-site-gray-700 is [], expected one hex color`)
    expect(verify(stylesheet().replace('--lm-site-gray-800:#302e2b', '--lm-site-gray-800:color-mix(in srgb,red,blue)')))
      .toEqual([`${FILE}: --lm-site-gray-800 is ["color-mix(in srgb,red,blue)"], expected one hex color`])
    expect(verify(stylesheet().replace('--hx-color-gray-600:var(--lm-site-gray-600)', '--hx-color-gray-600:#5f5b55')))
      .toEqual([`${FILE}: --hx-color-gray-600 does not use --lm-site-gray-600`])
  })

  it('reports a contract without a token that a step mixes', () => {
    const { '--input': _input, ...light } = THEME.light
    expect(verify(stylesheet(), { light, dark: {} }))
      .toEqual([`${FILE}: the light palette of contracts/theme-default.json has no plain --faint or --input, which --lm-site-gray-200 mixes`])
  })
})

describe('verifyThemeColors', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)
  const THEME = {
    light: {
      '--background': 'rgb(255 254 252)',
      '--primary': 'rgb(13 148 136)',
      '--scrollbar-thumb': 'rgb(from var(--muted-foreground) r g b / 0.35)',
    },
    dark: {
      '--background': 'rgb(26 25 23)',
      '--primary': 'rgb(20 184 166)',
      '--lm-opencode-inner': '#4B4646',
    },
  }
  // The stylesheet as the build writes it: the defaults of Hextra, then the tokens of the site.
  const HEXTRA = ':root{--primary-hue:212deg;--primary-saturation:100%;--primary-lightness:50%}.dark{--primary-hue:204deg;--primary-saturation:100%;--primary-lightness:50%}'
    + ':root{--hx-color-primary-600:hsl(var(--primary-hue) var(--primary-saturation) calc(calc(var(--primary-lightness) / 50) * 45))}'
  const tokens = (overrides = {}) => {
    const values = {
      lightBackground: '#fffefc',
      lightPrimary: '#0d9488',
      darkBackground: '#1a1917',
      darkPrimary: '#14b8a6',
      darkOpencode: '#4b4646',
      lightScale: '--primary-hue:174.67deg;--primary-saturation:83.85%;--primary-lightness:35.08%',
      darkScale: '--primary-hue:173.41deg;--primary-saturation:80.39%;--primary-lightness:44.44%',
      lightPin: '#0d9488',
      darkPin: '#14b8a6',
      ...overrides,
    }
    return `:root{--lm-theme-light-background:${values.lightBackground};--lm-theme-light-primary:${values.lightPrimary};`
      + `--lm-theme-dark-background:${values.darkBackground};--lm-theme-dark-primary:${values.darkPrimary};--lm-theme-dark-opencode-inner:${values.darkOpencode};`
      + `--lm-theme-background:var(--lm-theme-light-background);--lm-theme-primary:var(--lm-theme-light-primary);`
      + `${values.lightScale};--hx-color-primary-600:${values.lightPin}}`
      + `.dark{--lm-theme-background:var(--lm-theme-dark-background);--lm-theme-primary:var(--lm-theme-dark-primary);`
      + `${values.darkScale};--hx-color-primary-600:${values.darkPin}}`
  }
  function withStylesheet(css, name = 'main.min.0123abcd.css') {
    const publicDir = scratch.create('theme-colors')
    writeFiles(publicDir, { [`css/compiled/${name}`]: css })
    return publicDir
  }
  const verify = (overrides, theme = THEME) => verifyThemeColors(withStylesheet(HEXTRA + tokens(overrides)), theme)
  const FILE = 'css/compiled/main.min.0123abcd.css'

  it('accepts the stylesheet that states every plain color and a primary scale around the primary color', () => {
    expect(verify()).toEqual([])
  })

  it('accepts a color that the minifier shortened, and a color in capitals', () => {
    const theme = {
      light: { ...THEME.light, '--background': 'rgb(255 255 255)' },
      dark: THEME.dark,
    }
    expect(verify({ lightBackground: '#fff' }, theme)).toEqual([])
    expect(verify({ lightBackground: '#FFFFFF' }, theme)).toEqual([])
  })

  it('accepts the development build, which keeps the plain name of the stylesheet', () => {
    expect(verifyThemeColors(withStylesheet(HEXTRA + tokens(), 'main.css'), THEME)).toEqual([])
  })

  it('reports a color that differs from the contract', () => {
    expect(verify({ lightPrimary: '#0f766e', lightPin: '#0f766e' })).toEqual([
      `${FILE}: --lm-theme-light-primary is ["#0f766e"], expected ["#0d9488"] from contracts/theme-default.json`,
    ])
    expect(verify({ darkBackground: '#000000' })).toEqual([
      `${FILE}: --lm-theme-dark-background is ["#000000"], expected ["#1a1917"] from contracts/theme-default.json`,
    ])
  })

  it('reports a color that the stylesheet does not state, and one that it states twice', () => {
    const css = HEXTRA + tokens()
    expect(verifyThemeColors(withStylesheet(css.replace('--lm-theme-dark-opencode-inner:#4b4646;', '')), THEME)).toEqual([
      `${FILE}: --lm-theme-dark-opencode-inner is [], expected ["#4b4646"] from contracts/theme-default.json`,
    ])
    expect(verifyThemeColors(withStylesheet(`${css}:root{--lm-theme-light-primary:#123456}`), THEME)).toEqual([
      `${FILE}: --lm-theme-light-primary is ["#0d9488","#123456"], expected ["#0d9488"] from contracts/theme-default.json`,
    ])
  })

  it('does not take the variable of the active mode for the variable of one mode', () => {
    // `--lm-theme-primary` and `--lm-theme-light-primary-foreground` both hold the name of another variable.
    const theme = {
      light: { ...THEME.light, '--primary-foreground': 'rgb(255 255 255)' },
      dark: THEME.dark,
    }
    expect(verify({}, theme)).toEqual([
      `${FILE}: --lm-theme-light-primary-foreground is [], expected ["#ffffff"] from contracts/theme-default.json`,
    ])
  })

  it('reports a step 600 that is not pinned to the primary color of each mode', () => {
    expect(verify({ darkPin: '#2dd4bf' })).toEqual([
      `${FILE}: --hx-color-primary-600 is pinned to ["#0d9488","#2dd4bf"], expected ["#0d9488","#14b8a6"]`,
    ])
    expect(verifyThemeColors(withStylesheet((HEXTRA + tokens()).replace(';--hx-color-primary-600:#14b8a6', '')), THEME)).toEqual([
      `${FILE}: --hx-color-primary-600 is pinned to ["#0d9488"], expected ["#0d9488","#14b8a6"]`,
    ])
  })

  it('reports scale inputs that do not give the primary color at step 600', () => {
    // The values that the site stated by hand before it read the contract.
    expect(verify({ lightScale: '--primary-hue:174deg;--primary-saturation:76%;--primary-lightness:38%' })).toEqual([
      `${FILE}: the light primary scale gives rgb(21 153 140) at step 600, expected #0d9488`,
    ])
    expect(verify({ darkScale: '--primary-hue:172deg;--primary-saturation:68%;--primary-lightness:52%' })).toEqual([
      `${FILE}: the dark primary scale gives rgb(38 200 179) at step 600, expected #14b8a6`,
    ])
  })

  it('tolerates the rounding of the scale inputs by one unit of a channel', () => {
    expect(verify({ lightScale: '--primary-hue:174.7deg;--primary-saturation:83.9%;--primary-lightness:35.1%' })).toEqual([])
  })

  it('reports scale inputs that are no numbers', () => {
    expect(verify({ darkScale: '--primary-hue:var(--x);--primary-saturation:80.39%;--primary-lightness:44.44%' })).toEqual([
      `${FILE}: the dark inputs of the primary scale are not numbers`,
    ])
  })

  it('reports a palette without a plain primary color', () => {
    const theme = {
      light: { '--background': 'rgb(255 254 252)', '--primary': 'var(--other)' },
      dark: THEME.dark,
    }
    expect(verify({}, theme)).toContain(`${FILE}: the light palette of contracts/theme-default.json has no plain --primary color`)
  })

  it('reports a build without exactly one main stylesheet', () => {
    expect(verifyThemeColors(scratch.create('theme-colors-empty'), THEME)).toEqual([
      'css/compiled: found 0 main stylesheets, expected 1',
    ])
    const publicDir = withStylesheet(HEXTRA + tokens())
    writeFiles(publicDir, { 'css/compiled/main.min.ffff0000.css': HEXTRA + tokens() })
    expect(verifyThemeColors(publicDir, THEME)).toEqual([
      'css/compiled: found 2 main stylesheets, expected 1',
    ])
  })

  it('accepts the real contract shape: every plain color of both palettes', () => {
    const theme = JSON.parse(readFileSync(resolve(import.meta.dirname, '../contracts/theme-default.json'), 'utf8'))
    const light = themeColors(theme.light)
    const dark = themeColors(theme.dark)
    // The contract must keep a plain primary color, or the site has no accent.
    expect(light.primary).toMatch(/^#[0-9a-f]{6}$/)
    expect(dark.primary).toMatch(/^#[0-9a-f]{6}$/)
    expect(Object.keys(light).length).toBeGreaterThan(20)
    expect(Object.keys(dark).length).toBeGreaterThan(20)
  })
})

describe('verifyDesignTokens', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)
  const DESIGN_TOKENS = JSON.parse(readFileSync(resolve(import.meta.dirname, '../contracts/design-tokens.json'), 'utf8'))
  const FILE = 'css/compiled/main.min.0123abcd.css'
  const validCss = () =>
    ':root{'
    + '--lm-radius-small:.125rem;--lm-radius-medium:.25rem;--lm-radius-pill:.3125rem;--lm-radius-large:.5rem;--lm-radius-overlay:.625rem;--lm-radius-showcase:.75rem;--lm-radius-full:9999px;'
    + '--lm-code-wash:color-mix(in srgb,var(--lm-theme-foreground) 6%,transparent);'
    + '--lm-scrollbar-width:8px;--lm-scrollbar-inset:2px;'
    + '--lm-scrollbar:rgb(from var(--lm-theme-muted-foreground) r g b/.35);'
    + '--lm-scrollbar-hover:rgb(from var(--lm-theme-muted-foreground) r g b/.55);'
    + '--lm-scrim:rgb(0 0 0 / 0.28);'
    + '--lm-rich-card-max-height:480px;--lm-floating-toolbar-button:28px;--lm-floating-toolbar-clearance:44px}'
    + '.dark{--lm-scrim:rgb(0 0 0 / 0.50)}'
  const verify = (css) => {
    const publicDir = scratch.create('design-tokens')
    writeFiles(publicDir, { [FILE]: css })
    return verifyDesignTokens(publicDir, DESIGN_TOKENS)
  }

  it('accepts a stylesheet whose radii, code wash, scrollbar, scrim, and richCard tokens match contracts/design-tokens.json', () => {
    expect(verify(validCss())).toEqual([])
    expect(verify(validCss().replace('rgb(0 0 0 / 0.50)', 'rgb(0 0 0/.5)'))).toEqual([])
  })

  it('extracts :root and .dark blocks preceded by comments, escaped Tailwind selectors, inside @layer wrappers, or containing nested rules', () => {
    const wrappedCss = [
      '.hx\\:before\\:content-\\[\\"\\]:before{--tw-content:"\\""}',
      '@layer base{/*!comment*/:root{',
      '  @supports (color: oklch(0 0 0)){--unused:1}',
      '  --lm-radius-small:.125rem;--lm-radius-medium:.25rem;--lm-radius-pill:.3125rem;--lm-radius-large:.5rem;--lm-radius-overlay:.625rem;--lm-radius-showcase:.75rem;--lm-radius-full:9999px;',
      '  --lm-code-wash:color-mix(in srgb,var(--lm-theme-foreground) 6%,transparent);',
      '  --lm-scrollbar-width:8px;--lm-scrollbar-inset:2px;',
      '  --lm-scrollbar:rgb(from var(--lm-theme-muted-foreground) r g b/.35);',
      '  --lm-scrollbar-hover:rgb(from var(--lm-theme-muted-foreground) r g b/.55);',
      '  --lm-scrim:rgb(0 0 0 / 0.28);',
      '  --lm-rich-card-max-height:480px;--lm-floating-toolbar-button:28px;--lm-floating-toolbar-clearance:44px;',
      '}}',
      '/*!dark*/.dark{&:hover{color:red}--lm-scrim:rgb(0 0 0 / 0.50)}',
    ].join('')
    expect(verify(wrappedCss)).toEqual([])
  })

  it('reports drifted radii, stale code wash, wrong scrollbar geometry/alphas, or drifted scrim and richCard tokens', () => {
    expect(verify(validCss().replace('--lm-radius-medium:.25rem', '--lm-radius-medium:.375rem')))
      .toEqual([`${FILE}: --lm-radius-medium is ["0.375rem"], expected ["0.25rem"] from contracts/design-tokens.json`])
    expect(verify(validCss().replace('6%,transparent', '7.5%,transparent')))
      .toEqual([`${FILE}: --lm-code-wash is ["color-mix(in srgb,var(--lm-theme-foreground) 7.5%,transparent)"], expected one declaration using 6% from contracts/design-tokens.json`])
    expect(verify(validCss().replace('--lm-scrollbar-width:8px', '--lm-scrollbar-width:10px')))
      .toEqual([`${FILE}: --lm-scrollbar-width is ["10px"], expected ["8px"]`])
    expect(verify(validCss().replace('--lm-scrollbar-inset:2px', '--lm-scrollbar-inset:4px')))
      .toEqual([`${FILE}: --lm-scrollbar-inset is ["4px"], expected ["2px"]`])
    expect(verify(validCss().replace('/.35)', '/.4)')))
      .toEqual([`${FILE}: --lm-scrollbar is ["rgb(from var(--lm-theme-muted-foreground) r g b/0.4)"], expected one declaration with alpha 0.35 from contracts/design-tokens.json`])
    expect(verify(validCss().replace('/.55)', '/.65)')))
      .toEqual([`${FILE}: --lm-scrollbar-hover is ["rgb(from var(--lm-theme-muted-foreground) r g b/0.65)"], expected one declaration with alpha 0.55 from contracts/design-tokens.json`])
    expect(verify(validCss().replace('--lm-scrim:rgb(0 0 0 / 0.28)', '--lm-scrim:rgb(0 0 0 / 0.35)')))
      .toEqual([`${FILE}: :root --lm-scrim is ["rgb(0 0 0 / 0.35)"], expected ["rgb(0 0 0 / 0.28)"] from contracts/design-tokens.json`])
    expect(verify(validCss().replace('--lm-scrim:rgb(0 0 0 / 0.50)', '--lm-scrim:rgb(0 0 0 / 0.70)')))
      .toEqual([`${FILE}: .dark --lm-scrim is ["rgb(0 0 0 / 0.7)"], expected ["rgb(0 0 0 / 0.5)"] from contracts/design-tokens.json`])
    expect(verify(validCss().replace('--lm-rich-card-max-height:480px', '--lm-rich-card-max-height:400px')))
      .toEqual([`${FILE}: --lm-rich-card-max-height is ["400px"], expected ["480px"] from contracts/design-tokens.json`])
    expect(verify(validCss().replace('--lm-floating-toolbar-button:28px', '--lm-floating-toolbar-button:32px')))
      .toEqual([`${FILE}: --lm-floating-toolbar-button is ["32px"], expected ["28px"] from contracts/design-tokens.json`])
    expect(verify(validCss().replace('--lm-floating-toolbar-clearance:44px', '--lm-floating-toolbar-clearance:40px')))
      .toEqual([`${FILE}: --lm-floating-toolbar-clearance is ["40px"], expected ["44px"] from contracts/design-tokens.json`])
    expect(verifyDesignTokens(scratch.create('design-tokens-missing'), DESIGN_TOKENS))
      .toEqual(['css/compiled: found 0 main stylesheets, expected 1'])
  })

  it('isolates nested rule blocks, quoted braces/semicolons/escapes, comments inside strings, and unterminated comments', () => {
    const rootCore = validCss().slice(':root{'.length, validCss().indexOf('}.dark{'))

    // Checked var inside &:hover beside outer var must not leak; quoted {, }, ;, \", \', and /* inside strings stay intact.
    const rootWithNesting = rootCore.replace(
      '--lm-scrim:',
      '--lm-dq:"a { b } ; \\"/* not a comment";'
      + '--lm-sq:\'c { d } ; \\\'/* still not a comment\';'
      + '&:hover{content:"} \\"still nested\\"";--lm-scrim:rgb(0 0 0 / 0.99)}'
      + '--lm-scrim:',
    )
    const complexCss = [
      `:root{${rootWithNesting}}`,
      '.dark{&:hover{--lm-scrim:rgb(0 0 0 / 0.99)}--lm-scrim:rgb(0 0 0 / 0.50)}',
      '/* unterminated trailing comment .dark{--lm-scrim:rgb(0 0 0 / 0.99)}',
    ].join('')
    expect(verify(complexCss)).toEqual([])

    // Checked var ONLY inside &:hover must fail with actual: [].
    const hoverOnlyDark = `:root{${rootCore}}.dark{&:hover{--lm-scrim:rgb(0 0 0 / 0.50)}}`
    expect(verify(hoverOnlyDark)).toEqual([
      `${FILE}: .dark --lm-scrim is [], expected ["rgb(0 0 0 / 0.5)"] from contracts/design-tokens.json`,
    ])

    // Unterminated /* before .dark comments out .dark to EOF.
    const commentedOutDark = `:root{${rootCore}}/* unterminated .dark{--lm-scrim:rgb(0 0 0 / 0.50)}`
    expect(verify(commentedOutDark)).toEqual([
      `${FILE}: .dark --lm-scrim is [], expected ["rgb(0 0 0 / 0.5)"] from contracts/design-tokens.json`,
    ])
  })

  it('splits selector lists accurately, handles @layer and top-level at-rules, merges multiple blocks without trailing semicolons, and terminates on truncated braces', () => {
    const rootWithoutRichCard = ':root{'
      + '--lm-radius-small:.125rem;--lm-radius-medium:.25rem;--lm-radius-pill:.3125rem;--lm-radius-large:.5rem;--lm-radius-overlay:.625rem;--lm-radius-showcase:.75rem;--lm-radius-full:9999px;'
      + '--lm-code-wash:color-mix(in srgb,var(--lm-theme-foreground) 6%,transparent);'
      + '--lm-scrollbar-width:8px;--lm-scrollbar-inset:2px;'
      + '--lm-scrollbar:rgb(from var(--lm-theme-muted-foreground) r g b/.35);'
      + '--lm-scrollbar-hover:rgb(from var(--lm-theme-muted-foreground) r g b/.55);'
      + '--lm-scrim:rgb(0 0 0 / 0.28)}'
    const rootRichCard = '--lm-rich-card-max-height:480px;--lm-floating-toolbar-button:28px;--lm-floating-toolbar-clearance:44px'

    // Selector lists, semicolon-terminated at-rules, nested/anonymous @layer, non-@layer at-rule skipping,
    // multiple blocks without trailing semicolons, and truncated trailing block.
    const richCss = [
      '@charset "UTF-8";@layer theme, base;',
      '@layer outer{@layer inner{html, :root{',
      rootWithoutRichCard.slice(':root{'.length, -1),
      '}}}',
      `@layer{:root{${rootRichCard}}}`,
      ':where(.a, .b), .dark, [data-theme="dark"]{--lm-scrim:rgb(0 0 0 / 0.50)}',
      ':is(.a, .dark){--lm-scrim:rgb(0 0 0 / 0.99)}',
      ':where(.a, .dark){--lm-scrim:rgb(0 0 0 / 0.99)}',
      '[data-x="a,.dark"]{--lm-scrim:rgb(0 0 0 / 0.99)}',
      '.dark-mode, .foo .dark, .dark:hover, :root.dark{--lm-scrim:rgb(0 0 0 / 0.99)}',
      '@media print{.dark{--lm-scrim:rgb(0 0 0 / 0.99)}}',
      '@supports (display: grid){:root{--lm-scrim:rgb(0 0 0 / 0.99)}}',
      '.truncated{--lm-scrim:rgb(0 0 0 / 0.99',
    ].join('')
    expect(verify(richCss)).toEqual([])

    // Non-exact selectors, commas inside pseudo/attribute selectors, and non-@layer at-rules must not satisfy .dark.
    const falseDarkOnly = [
      `${rootWithoutRichCard}:root{${rootRichCard}}`,
      ':is(.a, .dark){--lm-scrim:rgb(0 0 0 / 0.50)}',
      ':where(.a, .dark){--lm-scrim:rgb(0 0 0 / 0.50)}',
      '[data-x="a,.dark"]{--lm-scrim:rgb(0 0 0 / 0.50)}',
      '.dark-mode{--lm-scrim:rgb(0 0 0 / 0.50)}',
      '.foo .dark{--lm-scrim:rgb(0 0 0 / 0.50)}',
      '.dark:hover{--lm-scrim:rgb(0 0 0 / 0.50)}',
      ':root.dark{--lm-scrim:rgb(0 0 0 / 0.50)}',
      '@media print{.dark{--lm-scrim:rgb(0 0 0 / 0.50)}}',
      '@supports (display: grid){.dark{--lm-scrim:rgb(0 0 0 / 0.50)}}',
    ].join('')
    expect(verify(falseDarkOnly)).toEqual([
      `${FILE}: .dark --lm-scrim is [], expected ["rgb(0 0 0 / 0.5)"] from contracts/design-tokens.json`,
    ])

    // Unclosed nested brace inside a matching block terminates cleanly without throwing.
    const unclosedNested = `${rootWithoutRichCard}:root{${rootRichCard}}.dark{--lm-scrim:rgb(0 0 0 / 0.50);&:hover{color:red`
    expect(verify(unclosedNested)).toEqual([
      `${FILE}: .dark --lm-scrim is [], expected ["rgb(0 0 0 / 0.5)"] from contracts/design-tokens.json`,
    ])
  })
})

describe('verifyDiagramPalette', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)
  const THEME = JSON.parse(readFileSync(resolve(import.meta.dirname, '../contracts/theme-default.json'), 'utf8'))
  const DESIGN_TOKENS = JSON.parse(readFileSync(resolve(import.meta.dirname, '../contracts/design-tokens.json'), 'utf8'))
  const validPaletteCss = () => renderSiteDiagramPaletteCss(
    THEME,
    DESIGN_TOKENS.derivedColors.dangerTextForegroundMixPercent,
  )

  it('accepts single and multi-bundle diagram-palette stylesheets including minified 3-digit hex values', () => {
    const minifiedShortHex = validPaletteCss()
      .replace('#000000', '#000')
      .replace('#ffffff', '#fff')

    const singleBundleDir = scratch.create('diagram-palette-single-valid')
    writeFiles(singleBundleDir, {
      'css/page/diagram-palette-mermaid-card.min.1111.css': minifiedShortHex,
    })
    expect(verifyDiagramPalette(singleBundleDir, THEME, DESIGN_TOKENS)).toEqual([])

    const multiBundleDir = scratch.create('diagram-palette-multi-valid')
    writeFiles(multiBundleDir, {
      'css/page/diagram-palette-mermaid-card.min.1111.css': minifiedShortHex,
      'css/page/matrix-diagram-palette-mermaid-card.min.2222.css': validPaletteCss(),
    })
    expect(verifyDiagramPalette(multiBundleDir, THEME, DESIGN_TOKENS)).toEqual([])
  })

  it('fails when zero diagram-palette bundles exist', () => {
    const publicDir = scratch.create('diagram-palette-empty')
    writeFiles(publicDir, { 'css/page/home.min.1111.css': ':root{}' })
    expect(verifyDiagramPalette(publicDir, THEME, DESIGN_TOKENS)).toEqual([
      'css/page: found 0 diagram-palette stylesheets, expected at least 1',
    ])
  })

  it('reports drift in a second bundle and missing .dark declarations', () => {
    const driftedSecond = validPaletteCss().replace(/(--pele-accent:\s*)#[0-9a-f]{6}/i, '$1#123456')
    const publicDir = scratch.create('diagram-palette-drift')
    writeFiles(publicDir, {
      'css/page/diagram-palette-mermaid-card.min.1111.css': validPaletteCss(),
      'css/page/matrix-diagram-palette-mermaid-card.min.2222.css': driftedSecond,
    })
    const driftErrors = verifyDiagramPalette(publicDir, THEME, DESIGN_TOKENS)
    expect(driftErrors).toHaveLength(1)
    expect(driftErrors[0]).toContain('css/page/matrix-diagram-palette-mermaid-card.min.2222.css: :root --pele-accent is ["#123456"]')

    const missingDark = validPaletteCss().replace(/\.dark\s*\{[\s\S]*\}/, '')
    const missingDir = scratch.create('diagram-palette-missing-dark')
    writeFiles(missingDir, {
      'css/page/diagram-palette-mermaid-card.min.1111.css': missingDark,
    })
    const darkErrors = verifyDiagramPalette(missingDir, THEME, DESIGN_TOKENS)
    expect(darkErrors.length).toBeGreaterThan(0)
    expect(darkErrors.some(err => err.includes('.dark --pele-accent is []'))).toBe(true)
  })

  it('reports missing css/page directory, drifted or missing polarity vars, and duplicate --pele-* declarations', () => {
    const missingPageDir = scratch.create('diagram-palette-no-dir')
    expect(verifyDiagramPalette(missingPageDir, THEME, DESIGN_TOKENS)).toEqual([
      'css/page: found 0 diagram-palette stylesheets, expected at least 1',
    ])

    const driftedPolarity = validPaletteCss()
      .replace('--pele-fg-on-light: #000000;', '--pele-fg-on-light: #111111;')
      .replace('  --pele-fg-on-dark: #ffffff;\n', '')
    const polarityDir = scratch.create('diagram-palette-polarity')
    writeFiles(polarityDir, {
      'css/page/diagram-palette.min.1111.css': driftedPolarity,
    })
    expect(verifyDiagramPalette(polarityDir, THEME, DESIGN_TOKENS)).toEqual([
      'css/page/diagram-palette.min.1111.css: :root --pele-fg-on-light is ["#111111"], expected ["#000000"]',
      'css/page/diagram-palette.min.1111.css: :root --pele-fg-on-dark is [], expected ["#ffffff"]',
    ])

    const duplicateAccent = `${validPaletteCss()}\n:root { --pele-accent: #123456; }\n`
    const duplicateDir = scratch.create('diagram-palette-duplicate')
    writeFiles(duplicateDir, {
      'css/page/diagram-palette.min.2222.css': duplicateAccent,
    })
    const duplicateErrors = verifyDiagramPalette(duplicateDir, THEME, DESIGN_TOKENS)
    expect(duplicateErrors).toHaveLength(1)
    expect(duplicateErrors[0]).toMatch(/^css\/page\/diagram-palette\.min\.2222\.css: :root --pele-accent is \["#[0-9a-f]{6}","#123456"\], expected \["#[0-9a-f]{6}"\]$/)
  })
})

describe('verifyDarkGrayRamp', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)
  const THEME = JSON.parse(readFileSync(resolve(import.meta.dirname, '../contracts/theme-default.json'), 'utf8'))
  const FILE = 'css/compiled/main.min.0123abcd.css'
  const validDarkCss = () =>
    '.dark{'
    + '--hx-color-gray-50:var(--lm-theme-dark-foreground);'
    + '--hx-color-gray-100:var(--lm-theme-dark-foreground);'
    + '--hx-color-gray-200:var(--lm-theme-dark-secondary-foreground);'
    + '--hx-color-gray-300:var(--lm-theme-dark-secondary-foreground);'
    + '--hx-color-gray-400:var(--lm-theme-dark-muted-foreground);'
    + '--hx-color-gray-500:var(--lm-theme-dark-muted-foreground);'
    + '--hx-color-gray-600:var(--lm-theme-dark-faint-foreground);'
    + '--hx-color-gray-700:var(--lm-theme-dark-border);'
    + '--hx-color-gray-800:var(--lm-theme-dark-secondary);'
    + '--hx-color-gray-900:var(--lm-theme-dark-card);'
    + '--hx-color-gray-950:var(--lm-theme-dark-background)}'
  const verify = (css, theme = THEME) => {
    const publicDir = scratch.create('dark-gray-ramp')
    writeFiles(publicDir, { [FILE]: css })
    return verifyDarkGrayRamp(publicDir, theme)
  }

  it('accepts a stylesheet whose .dark block maps all eleven gray steps onto dark contract tokens', () => {
    expect(verify(validDarkCss())).toEqual([])
  })

  it('reports any gray step missing from .dark, including step 500', () => {
    expect(verify(validDarkCss().replace('--hx-color-gray-500:var(--lm-theme-dark-muted-foreground);', '')))
      .toEqual([`${FILE}: .dark does not map --hx-color-gray-500 to var(--lm-theme-dark-muted-foreground) (found [])`])
  })

  it('accepts .dark inside @layer base with nested rules and split blocks, and rejects :root-only gray-500, missing contract tokens, and missing main stylesheet', () => {
    const layeredNested = `@layer base{${validDarkCss().replace('.dark{', '.dark{&:hover{--hx-color-gray-500:#000}')}}`
    expect(verify(layeredNested)).toEqual([])

    // Split across two .dark blocks without trailing semicolons.
    const splitDark = validDarkCss().replace(';--hx-color-gray-500:', '}.dark{--hx-color-gray-500:')
    expect(verify(splitDark)).toEqual([])

    // Step 500 declared only in :root must fail verifyDarkGrayRamp.
    const rootOnly500 = `:root{--hx-color-gray-500:var(--lm-theme-dark-muted-foreground)}${validDarkCss().replace('--hx-color-gray-500:var(--lm-theme-dark-muted-foreground);', '')}`
    expect(verify(rootOnly500)).toEqual([
      `${FILE}: .dark does not map --hx-color-gray-500 to var(--lm-theme-dark-muted-foreground) (found [])`,
    ])

    // Missing dark token in contract is reported.
    const { '--border': _border, ...darkWithoutBorder } = THEME.dark
    expect(verify(validDarkCss(), { ...THEME, dark: darkWithoutBorder })).toEqual([
      `${FILE}: contracts/theme-default.json dark palette is missing plain token --border needed for --hx-color-gray-700`,
    ])

    // Missing main stylesheet is reported.
    expect(verifyDarkGrayRamp(scratch.create('dark-gray-ramp-missing'), THEME)).toEqual([
      'css/compiled: found 0 main stylesheets, expected 1',
    ])
  })
})

describe('verifyCalloutClasses', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)

  it('accepts HTML pages using warm .lm-callout markup with zero Tailwind pastel backgrounds', () => {
    const publicDir = scratch.create('callouts-clean')
    writeFiles(publicDir, {
      'docs/index.html': '<div class="lm-callout" data-callout="info">Hello</div>',
    })
    expect(verifyCalloutClasses(publicDir)).toEqual([])
  })

  it('reports leaked Tailwind pastel callout classes including green-100', () => {
    const publicDir = scratch.create('callouts-leaked')
    writeFiles(publicDir, {
      'docs/guide/index.html': '<div class="hx:bg-blue-100 hx:bg-green-100">Oops</div>',
    })
    expect(verifyCalloutClasses(publicDir)).toEqual([
      'docs/guide/index.html: leaked Tailwind callout classes: hx:bg-blue-100, hx:bg-green-100',
    ])
  })
})

describe('tabStyleErrors', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)
  // The style of a tab as Hextra writes it: no fill, and a line below each tab that has a color only on the selected one.
  const HEXTRA = '@layer base{button{background-color:#0000}}@layer utilities{.border-b-2{border-bottom:2px solid #0000}.selected\\:border[data-state=selected]{border-color:teal}}'
  const OVERRIDE = '.tab{border:0}.tab[data-state=selected]{background-color:var(--fill)}:root{--fill:#e8e6e1}.dark{--fill:#33302d}'
  const TABS = '<button role="tab" class="tab border-b-2 selected:border" aria-selected="true" data-state="selected">macOS</button>'
    + '<button role="tab" class="tab border-b-2 selected:border" aria-selected="false">Linux</button>'
  const check = (css, tabs = TABS) => {
    const publicDir = scratch.create('site-tabs')
    writeFiles(publicDir, { 'css/main.css': css })
    return tabStyleErrors(`<html><head><link rel="stylesheet" href="/css/main.css"></head><body><div role="tablist">${tabs}</div></body></html>`, publicDir)
  }
  const barErrors = ['light', 'dark'].flatMap(theme => ['macOS', 'Linux'].map(tab => `the tab ${tab} has a bar on one side in the ${theme} theme`))

  it('accepts tabs whose line the site removes, with a fill on the selected one', () => {
    expect(check(HEXTRA + OVERRIDE)).toEqual([])
  })

  it('reports the line of Hextra and the missing fill when the override is gone', () => {
    const errors = check(HEXTRA)
    expect(errors).toEqual(expect.arrayContaining([
      ...barErrors,
      'no fill marks the selected tab in the light theme',
      'no fill marks the selected tab in the dark theme',
    ]))
    expect(errors).toHaveLength(6)
  })

  // A new version of Hextra can draw its bar in a way that `border: 0` does not remove.
  it.each([
    ['an inset shadow', '.border-b-2{box-shadow:inset 0 -2px 0 teal}'],
    ['a pseudo-element', '.border-b-2::after{content:"";position:absolute;bottom:0;height:2px}'],
  ])('reports a bar that the override does not remove: %s', (_, css) => {
    expect(check(HEXTRA + OVERRIDE + css)).toEqual(barErrors)
  })

  it('reports a fill that only one theme has', () => {
    expect(check(`${HEXTRA}${OVERRIDE}.dark .tab{--fill:transparent}`)).toEqual(['no fill marks the selected tab in the dark theme'])
  })

  it('reports a page without tabs', () => {
    expect(check(OVERRIDE, '')).toEqual(['the page has no selected tab beside another one'])
  })
})
