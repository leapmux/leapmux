import assert from 'node:assert/strict'
import { describe, it } from 'bun:test'
import { buildLucideCatalog, emitLucideCatalogTs, extractAliasesFromIndex, parseIconModule, WORKER_SYNONYMS } from './generate-lucide-catalog.mjs'

describe('generate-lucide-catalog', () => {
  it('extracts Lucide alias words and strips Lucide/Icon wrappers', () => {
    const sample = `
      export { default as AlertTriangle, default as AlertTriangleIcon, default as LucideAlertTriangle, default as TriangleAlert } from './icons/triangle-exclamation-point.mjs';
      export { default as Rocket, default as RocketIcon, default as LucideRocket } from './icons/rocket.mjs';
    `
    const map = extractAliasesFromIndex(sample)
    assert.ok(map.get('triangle-exclamation-point')?.has('alert triangle'))
    assert.ok(map.get('triangle-exclamation-point')?.has('triangle alert'))
    assert.equal(map.get('rocket')?.size, 0)
  })

  it('parses __iconData and strips key attributes deterministically', () => {
    const src = `
      const __iconData = {
        name: 'rocket',
        size: 24,
        node: [['path', { key: 'abc', d: 'M1 2', stroke: 'none' }], ['circle', { cx: '12', key: 'def', cy: '12', r: '3' }]]
      };
    `
    const parsed = parseIconModule(src, 'rocket.mjs')
    assert.equal(parsed.name, 'rocket')
    assert.deepEqual(parsed.nodes, [
      ['path', { d: 'M1 2', stroke: 'none' }],
      ['circle', { cx: '12', cy: '12', r: '3' }],
    ])
  })

  it('builds a deterministic sorted catalog with >1500 icons, zero key props, and worker synonyms', () => {
    const first = buildLucideCatalog()
    const second = buildLucideCatalog()
    assert.ok(first.length > 1500, `expected >1500 icons, got ${first.length}`)
    assert.deepEqual(first, second)

    for (let i = 1; i < first.length; i++)
      assert.ok(first[i - 1].name < first[i].name, 'entries must be strictly sorted by code point')

    const byName = new Map(first.map(e => [e.name, e]))
    for (const key of Object.keys(WORKER_SYNONYMS))
      assert.ok(byName.has(key), `WORKER_SYNONYMS key ${key} must exist in lucide-solid catalog`)

    for (const entry of first) {
      assert.match(entry.name, /^[a-z][a-z0-9-]{0,63}$/)
      assert.ok(entry.nodes.length > 0, `${entry.name} must have SVG nodes`)
      for (const [, attrs] of entry.nodes)
        assert.equal('key' in attrs, false, `${entry.name} must strip key attributes`)
    }

    const cpu = first.find(e => e.name === 'cpu')
    assert.ok(cpu, 'cpu icon must exist')
    assert.ok(cpu.aliases.includes('gpu'), 'cpu should carry gpu synonym')

    const ts = emitLucideCatalogTs(first.slice(0, 3))
    assert.ok(ts.includes('export const LUCIDE_ICON_CATALOG'))
    assert.ok(ts.includes('export const LUCIDE_ICON_NODES'))
  })
})
