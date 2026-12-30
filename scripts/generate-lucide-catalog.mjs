#!/usr/bin/env bun
// Generates a compact, lazy-loadable catalog of all installed lucide-solid icons
// (direct dynamic imports and search keywords) into
// `frontend/src/generated/lucide-catalog/index.ts`.
//
// Reads directly from `frontend/node_modules/lucide-solid/dist/esm/` so no extra
// npm dependency is needed and every icon matches the installed lucide-solid version.

import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const SCRIPT_DIR = path.dirname(fileURLToPath(import.meta.url))
const REPO_ROOT = path.resolve(SCRIPT_DIR, '..')
const DEFAULT_LUCIDE_ESM_DIR = path.join(REPO_ROOT, 'frontend/node_modules/lucide-solid/dist/esm')
const DEFAULT_OUT_FILE = path.join(REPO_ROOT, 'frontend/src/generated/lucide-catalog/index.ts')

/**
 * Curated Worker/infrastructure synonyms merged into search aliases so users
 * can find icons using familiar machine and developer terms.
 */
export const WORKER_SYNONYMS = {
  'server': ['host', 'machine', 'node', 'backend', 'vps', 'rack', 'daemon'],
  'laptop': ['macbook', 'notebook', 'workstation', 'portable'],
  'monitor': ['desktop', 'display', 'screen', 'imac', 'workstation'],
  'cpu': ['gpu', 'cuda', 'processor', 'compute', 'chip', 'cluster', 'ml', 'ai'],
  'microchip': ['gpu', 'cuda', 'chip', 'silicon', 'arm', 'hardware'],
  'terminal': ['shell', 'ssh', 'bash', 'zsh', 'cli', 'console'],
  'cloud': ['gcp', 'google cloud', 'vultr', 'remote', 'saas', 'vm'],
  'square-letter-h': ['hetzner'],
  'server-nas': ['truenas'],
  'router': ['openwrt'],
  'gpu': ['cuda', 'graphics', 'compute', 'ml', 'ai'],
  'container': ['podman', 'sandbox'],
  'boxes': ['cluster', 'fleet'],
  'rocket': ['prod', 'production', 'deploy', 'launch', 'fast'],
  'flame': ['hot', 'gpu', 'fast', 'build', 'compile'],
  'zap': ['fast', 'lightning', 'bolt', 'power', 'gpu'],
  'database': ['db', 'postgres', 'sqlite', 'mysql', 'storage', 'data'],
  'hard-drive': ['disk', 'ssd', 'nvme', 'nas', 'storage', 'backup'],
  'globe': ['web', 'remote', 'region', 'edge', 'eu', 'us', 'asia'],
  'house': ['home', 'local', 'homelab', 'personal', 'lan'],
  'building': ['office', 'work', 'corp', 'datacenter'],
  'building-complex': ['office', 'work', 'corp', 'datacenter'],
  'shield': ['secure', 'bastion', 'prod', 'vault'],
  'lock': ['private', 'secure', 'bastion', 'vpn'],
  'wrench': ['dev', 'build', 'ci', 'runner', 'tools'],
  'hammer': ['build', 'compile', 'ci', 'runner'],
  'flask-conical': ['lab', 'staging', 'test', 'experiment', 'qa'],
  'bug': ['debug', 'test', 'qa'],
  'bot': ['agent', 'ai', 'automation', 'runner'],
  'brain': ['ai', 'ml', 'llm', 'gpu', 'inference'],
  'sparkles': ['ai', 'magic', 'llm'],
  'gamepad-2': ['gaming', 'gpu', 'rig', 'pc'],
  'pc-case': ['tower', 'desktop', 'workstation', 'rig', 'linux'],
  'smartphone': ['mobile', 'phone', 'android', 'ios'],
  'tablet': ['ipad', 'mobile'],
  'wifi': ['network', 'edge', 'lan'],
  'network': ['cluster', 'lan', 'vpc', 'mesh', 'tailscale'],
  'radio': ['edge', 'iot'],
  'circuit-board': ['sbc', 'embedded', 'arm', 'hardware'],
}

/** Convert PascalCase export name (e.g. `AlarmClockCheck`) to space-separated lowercase words. */
function pascalToWords(pascal) {
  return pascal
    .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
    .replace(/([A-Z]+)([A-Z][a-z])/g, '$1 $2')
    .replace(/([a-z])([0-9])/g, '$1 $2')
    .replace(/([0-9])([a-z])/g, '$1 $2')
    .toLowerCase()
    .trim()
}

/**
 * Parse alias export lines in `lucide-solid.mjs`:
 * `export { default as Foo, default as FooIcon, default as LucideFoo, ... } from './icons/bar.mjs';`
 */
export function extractAliasesFromIndex(indexSource) {
  /** @type {Map<string, Set<string>>} */
  const aliasesByIcon = new Map()
  const exportRe = /export\s*\{([^}]+)\}\s*from\s*['"]\.\/icons\/([a-z0-9-]+)\.mjs['"]\s*;/g
  let match
  while ((match = exportRe.exec(indexSource)) !== null) {
    const specifiers = match[1]
    const iconName = match[2]
    let set = aliasesByIcon.get(iconName)
    if (!set) {
      set = new Set()
      aliasesByIcon.set(iconName, set)
    }
    const asRe = /default\s+as\s+([A-Za-z0-9_]+)/g
    let aliasMatch
    while ((aliasMatch = asRe.exec(specifiers)) !== null) {
      let raw = aliasMatch[1]
      if (raw.startsWith('Lucide') && raw.length > 6 && /[A-Z]/.test(raw[6]))
        raw = raw.slice(6)
      if (raw.endsWith('Icon') && raw.length > 4)
        raw = raw.slice(0, -4)
      const words = pascalToWords(raw)
      if (words && words !== iconName.replaceAll('-', ' '))
        set.add(words)
    }
  }
  return aliasesByIcon
}

/** The public index groups all aliases of an icon under its canonical module. */
export function buildLucideCatalog(lucideEsmDir = DEFAULT_LUCIDE_ESM_DIR) {
  const indexPath = path.join(lucideEsmDir, 'lucide-solid.mjs')
  const aliasesByIcon = extractAliasesFromIndex(fs.readFileSync(indexPath, 'utf8'))
  if (aliasesByIcon.size === 0)
    throw new Error(`No icons found in ${indexPath}`)

  return [...aliasesByIcon.keys()].sort().map((name) => {
    if (!/^[a-z][a-z0-9-]{0,63}$/.test(name))
      throw new Error(`Invalid Lucide icon ID ${name}`)
    const aliases = new Set(aliasesByIcon.get(name))
    for (const synonym of WORKER_SYNONYMS[name] ?? [])
      aliases.add(synonym)
    return { name, aliases: [...aliases].sort().join(' ') }
  })
}

/** Keep the icon modules out of the search index until a Worker or picker needs them. */
export function emitLucideCatalogTs(entries) {
  return [
    '// Code generated by scripts/generate-lucide-catalog.mjs from installed lucide-solid. DO NOT EDIT.',
    'import type { LucideIcon } from \'lucide-solid\'',
    '',
    'export interface LucideCatalogEntry {',
    // oxlint-disable-next-line no-template-curly-in-string -- emitted TypeScript template literal type
    '  readonly id: `lucide:${string}`',
    '  readonly name: string',
    '  readonly aliases: string',
    '  readonly load: () => Promise<{ default: LucideIcon }>',
    '}',
    '',
    'function icon(name: string, aliases: string, load: LucideCatalogEntry[\'load\']): LucideCatalogEntry {',
    // oxlint-disable-next-line no-template-curly-in-string -- emitted TypeScript template literal
    '  return { id: `lucide:${name}`, name, aliases, load }',
    '}',
    '',
    'export const LUCIDE_ICON_CATALOG: readonly LucideCatalogEntry[] = [',
    ...entries.map(({ name, aliases }) =>
      `  icon('${name}', ${JSON.stringify(aliases)}, () => import('lucide-solid/icons/${name}')),`),
    ']',
    '',
  ].join('\n')
}

function main() {
  const args = process.argv.slice(2)
  let outFile = DEFAULT_OUT_FILE
  for (let i = 0; i < args.length; i++) {
    if (args[i] === '--staging' && args[i + 1]) {
      outFile = path.join(args[i + 1], 'frontend/src/generated/lucide-catalog/index.ts')
      i++
    }
    else if (args[i] === '--out' && args[i + 1]) {
      outFile = args[i + 1]
      i++
    }
  }
  const entries = buildLucideCatalog()
  const content = emitLucideCatalogTs(entries)
  fs.mkdirSync(path.dirname(outFile), { recursive: true })
  fs.writeFileSync(outFile, content, 'utf8')
  console.log(`generate-lucide-catalog: wrote ${entries.length} icons to ${path.relative(REPO_ROOT, outFile)}`)
}

if (import.meta.main)
  main()
