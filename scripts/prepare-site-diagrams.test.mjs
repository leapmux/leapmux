import { createHash } from 'node:crypto'
import { existsSync, mkdirSync, readFileSync, statSync, utimesSync } from 'node:fs'
import { join, resolve } from 'node:path'
import process from 'node:process'
import { afterEach, describe, expect, it } from 'bun:test'
import { MERMAID_CARD_ICONS } from '../frontend/src/site/mermaidIcons.ts'
import { computeDiagramPaletteVars } from '../frontend/src/styles/diagramPaletteCore.ts'
import {
  createSiteDiagramRenderer,
  DEFAULT_REPO_ROOT,
  extractMermaidFences,
  hashMermaidSource,
  normalizeMermaidSource,
  prepareSiteDiagrams,
  renderSiteDiagramPaletteCss,
} from './prepare-site-diagrams.mjs'
import { scratchDirectories, writeFiles } from './test-support.mjs'

const REAL_FRONTEND_DIR = resolve(DEFAULT_REPO_ROOT, 'frontend')
const THEME_CONTRACT_RAW = readFileSync(resolve(DEFAULT_REPO_ROOT, 'contracts/theme-default.json'), 'utf8')
const DESIGN_TOKENS_RAW = readFileSync(resolve(DEFAULT_REPO_ROOT, 'contracts/design-tokens.json'), 'utf8')

describe('prepare-site-diagrams', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)

  function createSiteFixture(docs) {
    const root = scratch.create('prepare-diagrams')
    const files = {
      'contracts/theme-default.json': THEME_CONTRACT_RAW,
      'contracts/design-tokens.json': DESIGN_TOKENS_RAW,
    }
    for (const [relPath, content] of Object.entries(docs))
      files[`site/content/${relPath}`] = content
    writeFiles(root, files)
    return root
  }

  it('emits valid light and dark site diagram palette CSS from raw JSON contracts', () => {
    const theme = JSON.parse(THEME_CONTRACT_RAW)
    const tokens = JSON.parse(DESIGN_TOKENS_RAW)
    const dangerMix = tokens.derivedColors.dangerTextForegroundMixPercent
    const lightVars = computeDiagramPaletteVars({
      palette: theme.light,
      terminal: theme.terminal.light,
      dangerTextForegroundMixPercent: dangerMix,
    })
    const darkVars = computeDiagramPaletteVars({
      palette: theme.dark,
      terminal: theme.terminal.dark,
      dangerTextForegroundMixPercent: dangerMix,
    })

    const css = renderSiteDiagramPaletteCss(theme, dangerMix)
    const rootBlock = /:root\s*\{([^}]*)\}/.exec(css)?.[1]
    const darkBlock = /\.dark\s*\{([^}]*)\}/.exec(css)?.[1]
    expect(rootBlock, 'expected :root block').toBeDefined()
    expect(darkBlock, 'expected .dark block').toBeDefined()

    const staticLines = [
      '--pele-bg: var(--lm-theme-background);',
      '--pele-fg: var(--lm-theme-foreground);',
      '--pele-surface: var(--lm-theme-card);',
      '--pele-surface-alt: var(--lm-theme-muted);',
      '--pele-font: var(--hx-font-sans);',
      '--pele-font-mono: var(--hx-font-mono);',
      '--pele-radius: var(--lm-radius-medium);',
      '--pele-fg-on-light: #000000;',
      '--pele-fg-on-dark: #ffffff;',
    ]
    for (const staticLine of staticLines)
      expect(rootBlock).toContain(staticLine)

    expect(Object.keys(lightVars).length).toBeGreaterThan(0)
    expect(Object.keys(darkVars).length).toBeGreaterThan(0)

    const lightAccent = /--pele-accent:\s*(#[0-9a-f]{6});/i.exec(rootBlock)?.[1]
    const darkAccent = /--pele-accent:\s*(#[0-9a-f]{6});/i.exec(darkBlock)?.[1]
    expect(lightAccent).toBe(lightVars['--pele-accent'])
    expect(darkAccent).toBe(darkVars['--pele-accent'])
    expect(lightAccent).not.toBe(darkAccent)

    for (const staticProp of [
      '--pele-bg:',
      '--pele-fg:',
      '--pele-surface:',
      '--pele-surface-alt:',
      '--pele-font:',
      '--pele-font-mono:',
      '--pele-radius:',
      '--pele-fg-on-light:',
      '--pele-fg-on-dark:',
    ]) {
      expect(darkBlock).not.toContain(staticProp)
    }

    for (const [key, value] of Object.entries(lightVars))
      expect(rootBlock).toContain(`${key}: ${value};`)
    for (const [key, value] of Object.entries(darkVars))
      expect(darkBlock).toContain(`${key}: ${value};`)
  })

  it('normalizes CRLF and outer whitespace identically to Hugo sha256(strings.TrimSpace(replace .Inner "\\r\\n" "\\n"))', () => {
    const raw = '\r\n  flowchart LR\r\n    A --> B\r\n  \r\n'
    const normalized = normalizeMermaidSource(raw)
    expect(normalized).toBe('flowchart LR\n    A --> B')
    const expectedHash = createHash('sha256').update('flowchart LR\n    A --> B').digest('hex')
    expect(hashMermaidSource(raw)).toBe(expectedHash)
  })

  it('extracts indented, attributed, and tilde Mermaid fences while ignoring nested fences inside longer outer fences', () => {
    const md = [
      '# Examples',
      '',
      '````markdown',
      '```mermaid',
      'flowchart LR',
      '  Ignored --> InsideBackticks',
      '```',
      '````',
      '',
      '~~~~markdown',
      '~~~mermaid',
      'flowchart LR',
      '  Ignored --> InsideTildes',
      '~~~',
      '~~~~',
      '',
      '- Indented list item:',
      '  ```mermaid {class="wide"}',
      '  flowchart LR',
      '    A --> B',
      '  ```',
      '',
      '~~~mermaid',
      'sequenceDiagram',
      '  Client->>Hub: Ping',
      '~~~',
    ].join('\n')

    const fences = extractMermaidFences(md)
    expect(fences).toEqual([
      { source: 'flowchart LR\n  A --> B', line: 18 },
      { source: 'sequenceDiagram\n  Client->>Hub: Ping', line: 23 },
    ])
  })

  it('follows CommonMark container rules for blockquotes, tab-indented lists, 4-space indented code, closing-fence indentation, and YAML/TOML frontmatter', () => {
    const yamlDoc = [
      '---',
      'title: Frontmatter fence trap',
      'description: |',
      '  ```mermaid',
      '  flowchart LR',
      '    YamlTrap --> Ignored',
      '  ```',
      '---',
      '',
      '    ```mermaid',
      '    flowchart LR',
      '      IndentedCodeBlock --> Ignored',
      '    ```',
      '',
      '> ```mermaid',
      '> flowchart LR',
      '>   Quoted --> Included',
      '> ```',
      '',
      '-\t```mermaid',
      '\tflowchart LR',
      '\t  TabList --> Included',
      '\t```',
      '',
      '```mermaid',
      'flowchart LR',
      '    ```',
      '  A --> B',
      '```',
    ].join('\n')

    expect(extractMermaidFences(yamlDoc)).toEqual([
      { source: 'flowchart LR\n  Quoted --> Included', line: 15 },
      { source: 'flowchart LR\n  TabList --> Included', line: 20 },
      { source: 'flowchart LR\n    ```\n  A --> B', line: 25 },
    ])

    const tomlDoc = [
      '+++',
      'title = "TOML frontmatter"',
      'summary = """',
      '```mermaid',
      'flowchart LR',
      '  TomlTrap --> Ignored',
      '```',
      '"""',
      '+++',
      '',
      '```mermaid',
      'flowchart LR',
      '  AfterToml --> Included',
      '```',
    ].join('\n')

    expect(extractMermaidFences(tomlDoc)).toEqual([
      { source: 'flowchart LR\n  AfterToml --> Included', line: 11 },
    ])
  })

  it('sweeps stale temporary files left inside generated output directories', async () => {
    const root = createSiteFixture({
      'docs/plain.md': '# Plain\n',
    })
    writeFiles(root, {
      'site/data/generated/mermaid_diagrams.json.99999.deadbeef.tmp': 'orphan',
    })
    const staleTmp = join(root, 'site/data/generated/mermaid_diagrams.json.99999.deadbeef.tmp')

    await prepareSiteDiagrams({ repoRoot: root, frontendDir: REAL_FRONTEND_DIR })
    expect(() => readFileSync(staleTmp, 'utf8')).toThrow()
  })

  it('generates palette CSS, deterministic metadata, and unchunked JS bundle, strips series overrides while preserving classDef, and preserves mtimes on unchanged reruns', async () => {
    const flowSource = [
      '%%{init: {"themeVariables": {"pie1": "#ff0000"}}}%%',
      'flowchart LR',
      '  classDef hi fill:#0f766e,color:#ffffff',
      '  A["Start"]:::hi --> B["End"]',
    ].join('\n')
    const seqSource = [
      '---',
      'config:',
      '  themeVariables:',
      '    cScale0: "#00ff00"',
      '---',
      'sequenceDiagram',
      '  Client->>Hub: Connect',
      '  Hub-->>Client: Ready',
    ].join('\n')

    const root = createSiteFixture({
      'docs/arch.md': [
        '# Architecture',
        '',
        '````markdown',
        '```mermaid',
        'pie title Ignored Nested Pie',
        '  "A": 50',
        '```',
        '````',
        '',
        '  ```mermaid {id="flow"}',
        ...flowSource.split('\n').map(line => `  ${line}`),
        '  ```',
        '',
        '~~~mermaid',
        seqSource,
        '~~~',
      ].join('\n'),
    })

    const first = await prepareSiteDiagrams({ repoRoot: root, frontendDir: REAL_FRONTEND_DIR })
    expect(first.registeredTypes).toEqual(['flowchart', 'sequence'])
    expect(first.diagramCount).toBe(2)
    expect(first.writtenFiles).toHaveLength(3)

    const cssPath = join(root, 'site/assets/css/generated/diagram-palette.css')
    const metaPath = join(root, 'site/data/generated/mermaid_diagrams.json')
    const jsPath = join(root, 'site/assets/js/generated/mermaid-card.js')

    const css = readFileSync(cssPath, 'utf8')
    expect(css).toContain(':root {')
    expect(css).toContain('.dark {')
    expect(css).toContain('--pele-bg: var(--lm-theme-background);')
    expect(css).toContain('--pele-series-1:')

    const meta = JSON.parse(readFileSync(metaPath, 'utf8'))
    expect(meta.registeredTypes).toEqual(['flowchart', 'sequence'])
    expect(meta.icons).toEqual({
      copy: MERMAID_CARD_ICONS.copy,
      download: MERMAID_CARD_ICONS.download,
      expand: MERMAID_CARD_ICONS.expand,
    })
    const flowHash = hashMermaidSource(flowSource)
    const seqHash = hashMermaidSource(seqSource)
    expect(Object.keys(meta.dimensions)).toEqual([flowHash, seqHash].sort())
    expect(meta.dimensions[flowHash].width).toBeGreaterThan(0)
    expect(meta.dimensions[flowHash].height).toBeGreaterThan(0)
    expect(meta.dimensions[seqHash].width).toBeGreaterThan(0)
    expect(meta.dimensions[seqHash].height).toBeGreaterThan(0)

    const js = readFileSync(jsPath, 'utf8')
    expect(js.length).toBeGreaterThan(1000)
    expect(js).toContain('__lmMermaidCardsWired')
    expect(js).toContain('themeVariables')
    expect(js).toMatch(/type:\s*["']flowchart["']/)
    expect(js).toMatch(/type:\s*["']sequence["']/)
    expect(js).not.toMatch(/type:\s*["']gantt["']/)
    expect(js).not.toMatch(/type:\s*["']pie["']/)

    const renderer = await createSiteDiagramRenderer({ repoRoot: root, frontendDir: REAL_FRONTEND_DIR })
    const renderedFlow = await renderer.renderAndSanitize(flowSource)
    expect(renderedFlow.preprocessed).not.toContain('pie1')
    expect(renderedFlow.preprocessed).toContain('classDef hi fill:#0f766e,color:#ffffff')
    expect(renderedFlow.cleanSvg).toContain('#0f766e')
    expect(renderedFlow.cleanSvg).not.toContain('#ff0000')
    const renderedSeq = await renderer.renderAndSanitize(seqSource)
    expect(renderedSeq.preprocessed).not.toContain('cScale0')
    expect(renderedSeq.cleanSvg).not.toContain('#00ff00')

    const pastTime = new Date(Date.now() - 10_000)
    for (const filePath of [cssPath, metaPath, jsPath])
      utimesSync(filePath, pastTime, pastTime)
    const beforeMtimes = [cssPath, metaPath, jsPath].map(p => statSync(p).mtimeMs)

    const second = await prepareSiteDiagrams({ repoRoot: root, frontendDir: REAL_FRONTEND_DIR })
    expect(second.writtenFiles).toEqual([])
    const afterMtimes = [cssPath, metaPath, jsPath].map(p => statSync(p).mtimeMs)
    expect(afterMtimes).toEqual(beforeMtimes)
  })

  it('deduplicates identical Mermaid diagrams across docs and rejects empty Mermaid blocks without partial writes', async () => {
    const sharedSource = 'flowchart LR\n  A --> B'
    const dedupRoot = createSiteFixture({
      'docs/one.md': `# One\n\n\`\`\`mermaid\n${sharedSource}\n\`\`\`\n`,
      'docs/two.md': `# Two\n\n\`\`\`mermaid\r\n  ${sharedSource}  \r\n\`\`\`\n`,
    })

    const dedupResult = await prepareSiteDiagrams({ repoRoot: dedupRoot, frontendDir: REAL_FRONTEND_DIR })
    expect(dedupResult.diagramCount).toBe(2)
    expect(Object.keys(dedupResult.dimensions)).toEqual([
      hashMermaidSource(sharedSource),
    ])

    const emptyRoot = createSiteFixture({
      'docs/empty.md': '# Empty\n\n```mermaid\n   \n```\n',
    })

    await expect(
      prepareSiteDiagrams({ repoRoot: emptyRoot, frontendDir: REAL_FRONTEND_DIR }),
    ).rejects.toThrow(/site\/content\/docs\/empty\.md:3: Mermaid code block is empty/)
    expect(() => readFileSync(join(emptyRoot, 'site/data/generated/mermaid_diagrams.json'), 'utf8')).toThrow()
    expect(() => readFileSync(join(emptyRoot, 'site/assets/js/generated/mermaid-card.js'), 'utf8')).toThrow()
    expect(() => readFileSync(join(emptyRoot, 'site/assets/css/generated/diagram-palette.css'), 'utf8')).toThrow()
  })

  it('succeeds cleanly with registeredTypes: [] when docs contain zero Mermaid diagrams', async () => {
    const root = createSiteFixture({
      'docs/plain.md': '# Plain docs\n\nNo diagrams here.\n',
    })

    const result = await prepareSiteDiagrams({ repoRoot: root, frontendDir: REAL_FRONTEND_DIR })
    expect(result.registeredTypes).toEqual([])
    expect(result.dimensions).toEqual({})
    const meta = JSON.parse(readFileSync(join(root, 'site/data/generated/mermaid_diagrams.json'), 'utf8'))
    expect(meta).toEqual({
      registeredTypes: [],
      dimensions: {},
      icons: {
        copy: MERMAID_CARD_ICONS.copy,
        download: MERMAID_CARD_ICONS.download,
        expand: MERMAID_CARD_ICONS.expand,
      },
    })
  })

  it('throws with file path and line number on invalid Mermaid syntax without writing partial outputs', async () => {
    const root = createSiteFixture({
      'docs/broken.md': [
        '# Broken',
        '',
        '```mermaid',
        'not-a-valid-mermaid-diagram @@@',
        '```',
      ].join('\n'),
    })

    await expect(
      prepareSiteDiagrams({ repoRoot: root, frontendDir: REAL_FRONTEND_DIR }),
    ).rejects.toThrow(/site\/content\/docs\/broken\.md:3:/)

    expect(() => readFileSync(join(root, 'site/data/generated/mermaid_diagrams.json'), 'utf8')).toThrow()
    expect(() => readFileSync(join(root, 'site/assets/js/generated/mermaid-card.js'), 'utf8')).toThrow()
    expect(() => readFileSync(join(root, 'site/assets/css/generated/diagram-palette.css'), 'utf8')).toThrow()
  })

  it('handles BOM, CRLF with trailing spaces, YAML dot-close, unclosed thematic break, info-string boundaries, empty input, and unclosed EOF fences in extractMermaidFences', () => {
    expect(extractMermaidFences('')).toEqual([])

    const bomYaml = [
      '\uFEFF---   ',
      'title: BOM YAML',
      'description: |',
      '  ```mermaid',
      '  flowchart LR',
      '    Trap --> Ignored',
      '  ```',
      '...  ',
      '',
      '```MERMAID',
      'flowchart LR',
      '  BomYaml --> Ok',
      '```',
    ].join('\r\n')
    expect(extractMermaidFences(bomYaml)).toEqual([
      { source: 'flowchart LR\n  BomYaml --> Ok', line: 10 },
    ])

    const bomToml = [
      '\uFEFF+++  ',
      'title = "BOM TOML"',
      '+++ ',
      '',
      '```mermaid{class="wide"}',
      'flowchart LR',
      '  BomToml --> Ok',
      '```',
    ].join('\r\n')
    expect(extractMermaidFences(bomToml)).toEqual([
      { source: 'flowchart LR\n  BomToml --> Ok', line: 5 },
    ])

    // Unclosed leading thematic break must not swallow the following Mermaid block.
    const thematicBreak = [
      '---',
      '',
      '```mermaid',
      'flowchart LR',
      '  AfterRule --> Ok',
      '```',
    ].join('\n')
    expect(extractMermaidFences(thematicBreak)).toEqual([
      { source: 'flowchart LR\n  AfterRule --> Ok', line: 3 },
    ])

    // Info-string boundary checks: non-matching prefixes and bare fences are excluded.
    const infoStrings = [
      '```mermaidjs',
      'flowchart LR',
      '  No1 --> Ignored',
      '```',
      '',
      '```mermaid-config',
      'flowchart LR',
      '  No2 --> Ignored',
      '```',
      '',
      '```',
      'flowchart LR',
      '  Bare --> Ignored',
      '```',
      '',
      '```MERMAID',
      'flowchart LR',
      '  Upper --> Matched',
      '```',
      '',
      '```mermaid{class="wide"}',
      'flowchart LR',
      '  AttrNoSpace --> Matched',
      '```',
    ].join('\n')
    expect(extractMermaidFences(infoStrings)).toEqual([
      { source: 'flowchart LR\n  Upper --> Matched', line: 16 },
      { source: 'flowchart LR\n  AttrNoSpace --> Matched', line: 21 },
    ])

    // Unclosed Mermaid fence at EOF still extracts per CommonMark.
    const unclosed = '```mermaid\nflowchart LR\n  Open --> Eof'
    expect(extractMermaidFences(unclosed)).toEqual([
      { source: 'flowchart LR\n  Open --> Eof', line: 1 },
    ])
  })

  it('handles missing site/content, ignores non-.md files, writes zero-diagram stub and palette CSS, sweeps stale .tmp files safely, selectively rewrites changed outputs, and preserves signal listeners', async () => {
    const sigintBefore = process.listenerCount('SIGINT')
    const sigtermBefore = process.listenerCount('SIGTERM')

    // Missing site/content directory succeeds cleanly with zero diagrams and writes the stub JS + palette CSS.
    const noContentRoot = scratch.create('prepare-diagrams-no-content')
    writeFiles(noContentRoot, {
      'contracts/theme-default.json': THEME_CONTRACT_RAW,
      'contracts/design-tokens.json': DESIGN_TOKENS_RAW,
    })
    const noContentResult = await prepareSiteDiagrams({
      repoRoot: noContentRoot,
      frontendDir: REAL_FRONTEND_DIR,
    })
    expect(noContentResult.diagramCount).toBe(0)
    expect(noContentResult.registeredTypes).toEqual([])
    expect(noContentResult.dimensions).toEqual({})
    expect(noContentResult.writtenFiles.toSorted()).toEqual([
      'site/assets/css/generated/diagram-palette.css',
      'site/assets/js/generated/mermaid-card.js',
      'site/data/generated/mermaid_diagrams.json',
    ])
    expect(readFileSync(join(noContentRoot, 'site/assets/js/generated/mermaid-card.js'), 'utf8'))
      .toBe('// No Mermaid diagrams present in site/content.\n')
    expect(readFileSync(join(noContentRoot, 'site/assets/css/generated/diagram-palette.css'), 'utf8'))
      .toContain('--pele-bg: var(--lm-theme-background);')

    // Non-.md files with invalid Mermaid fences are ignored, and sweepStaleTempFiles removes only .tmp files.
    const root = createSiteFixture({
      'docs/notes.txt': '```mermaid\nnot-a-valid-mermaid-diagram @@@\n```\n',
      'docs/flow.md': '# Flow\n\n```mermaid\nflowchart LR\n  A --> B\n```\n',
    })
    writeFiles(root, {
      'site/assets/css/generated/diagram-palette.css.111.aaaa.tmp': 'stale css',
      'site/assets/css/generated/keep.txt': 'keep css sibling',
      'site/assets/js/generated/mermaid-card.js.222.bbbb.tmp': 'stale js',
      'site/assets/js/generated/keep.tmp/nested.txt': 'keep tmp dir',
      'site/data/generated/mermaid_diagrams.json.333.cccc.tmp': 'stale json',
    })
    mkdirSync(join(root, 'site/assets/css/generated/dir.tmp'), { recursive: true })

    const first = await prepareSiteDiagrams({ repoRoot: root, frontendDir: REAL_FRONTEND_DIR })
    expect(first.diagramCount).toBe(1)
    expect(first.registeredTypes).toEqual(['flowchart'])

    // Stale .tmp files across all three generated directories are swept; non-.tmp files and .tmp dirs remain.
    expect(existsSync(join(root, 'site/assets/css/generated/diagram-palette.css.111.aaaa.tmp'))).toBe(false)
    expect(existsSync(join(root, 'site/assets/js/generated/mermaid-card.js.222.bbbb.tmp'))).toBe(false)
    expect(existsSync(join(root, 'site/data/generated/mermaid_diagrams.json.333.cccc.tmp'))).toBe(false)
    expect(readFileSync(join(root, 'site/assets/css/generated/keep.txt'), 'utf8')).toBe('keep css sibling')
    expect(existsSync(join(root, 'site/assets/css/generated/dir.tmp'))).toBe(true)
    expect(readFileSync(join(root, 'site/assets/js/generated/keep.tmp/nested.txt'), 'utf8')).toBe('keep tmp dir')

    // Selective rewrite: adding a pie diagram updates metadata + JS bundle without touching diagram-palette.css.
    const cssPath = join(root, 'site/assets/css/generated/diagram-palette.css')
    const jsPath = join(root, 'site/assets/js/generated/mermaid-card.js')
    const pastTime = new Date(Date.now() - 10_000)
    utimesSync(cssPath, pastTime, pastTime)
    const cssMtimeBefore = statSync(cssPath).mtimeMs

    writeFiles(root, {
      'site/content/docs/pie.md': '# Pie\n\n```mermaid\npie title Share\n  "A": 60\n  "B": 40\n```\n',
    })
    const second = await prepareSiteDiagrams({ repoRoot: root, frontendDir: REAL_FRONTEND_DIR })
    expect(second.registeredTypes).toEqual(['flowchart', 'pie'])
    expect(second.writtenFiles.toSorted()).toEqual([
      'site/assets/js/generated/mermaid-card.js',
      'site/data/generated/mermaid_diagrams.json',
    ])
    expect(statSync(cssPath).mtimeMs).toBe(cssMtimeBefore)
    expect(readFileSync(jsPath, 'utf8')).toMatch(/type:\s*["']pie["']/)

    expect(process.listenerCount('SIGINT')).toBe(sigintBefore)
    expect(process.listenerCount('SIGTERM')).toBe(sigtermBefore)
  })
})

describe('createSiteDiagramRenderer', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)

  it('uses default repo contracts, configures site render options, caches pele/lazy, and sanitizes series overrides and links', async () => {
    const tokens = JSON.parse(DESIGN_TOKENS_RAW)
    const first = await createSiteDiagramRenderer()
    const second = await createSiteDiagramRenderer()

    expect(second.peleLazy).toBe(first.peleLazy)
    expect(first.renderOptions.links).toBe(true)
    expect(first.renderOptions.images).toBe(false)
    expect(first.renderOptions.linkSchemes).toEqual(['https', 'http'])
    expect(first.renderOptions.fontFamily).toBe(tokens.typography.sansStack)
    expect(first.renderOptions.fontFamilyMono).toBe(tokens.typography.monoFallbackStack)

    const pieSource = [
      '%%{init: {"themeVariables": {"pie1": "#ff0000"}}}%%',
      'pie title Share',
      '  "One": 60',
      '  "Two": 40',
    ].join('\n')
    const pieResult = await first.renderAndSanitize(pieSource)
    expect(pieResult.preprocessed).not.toContain('pie1')
    expect(pieResult.rendered.type).toBe('pie')
    expect(pieResult.cleanSvg).not.toContain('#ff0000')

    const flowSource = [
      '---',
      'config:',
      '  themeVariables:',
      '    cScale0: "#00ff00"',
      '---',
      'flowchart LR',
      '  classDef hi fill:#0f766e,color:#ffffff',
      '  A["Site"]:::hi --> B["External"] --> C["Bad"]',
      '  click A "/docs/target/"',
      '  click B "https://example.com"',
      '  click C "javascript:alert(1)"',
    ].join('\n')
    const flowResult = await first.renderAndSanitize(flowSource)
    expect(flowResult.preprocessed).not.toContain('cScale0')
    expect(flowResult.preprocessed).toContain('classDef hi fill:#0f766e,color:#ffffff')
    expect(flowResult.rendered.type).toBe('flowchart')
    expect(flowResult.cleanSvg).toContain('#0f766e')
    expect(flowResult.cleanSvg).not.toContain('#00ff00')
    const siteAnchor = /<a\s[^>]*\bhref="\/docs\/target\/"[^>]*>/.exec(flowResult.cleanSvg)?.[0]
    expect(siteAnchor).toBeDefined()
    expect(siteAnchor).not.toContain('target=')
    expect(siteAnchor).not.toContain('rel=')
    const externalAnchor = /<a\s[^>]*\bhref="https:\/\/example\.com\/"[^>]*>/.exec(flowResult.cleanSvg)?.[0]
    expect(externalAnchor).toBeDefined()
    expect(externalAnchor).toContain('target="_blank"')
    expect(externalAnchor).toContain('rel="noopener noreferrer"')
    expect(flowResult.cleanSvg).not.toContain('javascript:alert(1)')
  })

  it('accepts an explicit designTokens override without contracts/design-tokens.json and rejects missing tokens or invalid Mermaid syntax', async () => {
    const emptyRoot = scratch.create('renderer-no-tokens')
    const renderer = await createSiteDiagramRenderer({
      repoRoot: emptyRoot,
      frontendDir: REAL_FRONTEND_DIR,
      designTokens: {
        typography: {
          sansStack: 'CustomSans, sans-serif',
          monoFallbackStack: 'CustomMono, monospace',
        },
      },
    })
    expect(renderer.renderOptions.fontFamily).toBe('CustomSans, sans-serif')
    expect(renderer.renderOptions.fontFamilyMono).toBe('CustomMono, monospace')

    await expect(
      renderer.renderAndSanitize('not-a-valid-mermaid-diagram @@@'),
    ).rejects.toThrow()

    await expect(
      createSiteDiagramRenderer({
        repoRoot: emptyRoot,
        frontendDir: REAL_FRONTEND_DIR,
      }),
    ).rejects.toThrow(/design-tokens\.json/)
  })
})
