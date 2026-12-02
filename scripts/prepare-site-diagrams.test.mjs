import { createHash } from 'node:crypto'
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { stripMermaidSeriesOverrides } from '../frontend/src/lib/mermaidPreprocess.ts'
import {
  DEFAULT_REPO_ROOT,
  extractMermaidFences,
  hashMermaidSource,
  normalizeMermaidSource,
  prepareSiteDiagrams,
} from './prepare-site-diagrams.mjs'

const REAL_FRONTEND_DIR = resolve(DEFAULT_REPO_ROOT, 'frontend')

function createSiteFixture(docs) {
  const root = mkdtempSync(join(tmpdir(), 'leapmux-prepare-diagrams-'))
  mkdirSync(join(root, 'contracts'), { recursive: true })
  copyFileSync(resolve(DEFAULT_REPO_ROOT, 'contracts/theme-default.json'), join(root, 'contracts/theme-default.json'))
  copyFileSync(resolve(DEFAULT_REPO_ROOT, 'contracts/design-tokens.json'), join(root, 'contracts/design-tokens.json'))
  mkdirSync(join(root, 'site/content/docs'), { recursive: true })
  for (const [relPath, content] of Object.entries(docs)) {
    const abs = join(root, 'site/content', relPath)
    mkdirSync(resolve(abs, '..'), { recursive: true })
    writeFileSync(abs, content, 'utf8')
  }
  return root
}

describe('prepare-site-diagrams', () => {
  const tempRoots = []

  afterEach(() => {
    while (tempRoots.length > 0)
      rmSync(tempRoots.pop(), { recursive: true, force: true })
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
    tempRoots.push(root)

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

    const strippedFlow = stripMermaidSeriesOverrides(flowSource)
    expect(strippedFlow).not.toContain('pie1')
    expect(strippedFlow).toContain('classDef hi fill:#0f766e,color:#ffffff')
    expect(stripMermaidSeriesOverrides(seqSource)).not.toContain('cScale0')

    const beforeMtimes = [cssPath, metaPath, jsPath].map(p => statSync(p).mtimeMs)
    await new Promise(resolveDelay => setTimeout(resolveDelay, 20))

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
    tempRoots.push(dedupRoot)

    const dedupResult = await prepareSiteDiagrams({ repoRoot: dedupRoot, frontendDir: REAL_FRONTEND_DIR })
    expect(dedupResult.diagramCount).toBe(2)
    expect(Object.keys(dedupResult.dimensions)).toEqual([
      hashMermaidSource(sharedSource),
    ])

    const emptyRoot = createSiteFixture({
      'docs/empty.md': '# Empty\n\n```mermaid\n   \n```\n',
    })
    tempRoots.push(emptyRoot)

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
    tempRoots.push(root)

    const result = await prepareSiteDiagrams({ repoRoot: root, frontendDir: REAL_FRONTEND_DIR })
    expect(result.registeredTypes).toEqual([])
    expect(result.dimensions).toEqual({})
    const meta = JSON.parse(readFileSync(join(root, 'site/data/generated/mermaid_diagrams.json'), 'utf8'))
    expect(meta).toEqual({ registeredTypes: [], dimensions: {} })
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
    tempRoots.push(root)

    await expect(
      prepareSiteDiagrams({ repoRoot: root, frontendDir: REAL_FRONTEND_DIR }),
    ).rejects.toThrow(/site\/content\/docs\/broken\.md:3:/)

    expect(() => readFileSync(join(root, 'site/data/generated/mermaid_diagrams.json'), 'utf8')).toThrow()
    expect(() => readFileSync(join(root, 'site/assets/js/generated/mermaid-card.js'), 'utf8')).toThrow()
    expect(() => readFileSync(join(root, 'site/assets/css/generated/diagram-palette.css'), 'utf8')).toThrow()
  })
})
