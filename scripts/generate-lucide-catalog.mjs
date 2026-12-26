#!/usr/bin/env bun
// Generates a compact, lazy-loadable catalog of all installed lucide-solid icons
// (SVG child element tuples + alias/synonym search keywords) into
// `frontend/src/generated/lucide-catalog/index.ts`.
//
// Reads directly from `frontend/node_modules/lucide-solid/dist/esm/` so no extra
// npm dependency is needed and every icon matches the installed lucide-solid version.

import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import vm from 'node:vm'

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
  'cloud': ['aws', 'gcp', 'azure', 'remote', 'saas', 'vm'],
  'container': ['docker', 'podman', 'kubernetes', 'k8s', 'sandbox'],
  'boxes': ['kubernetes', 'k8s', 'cluster', 'fleet', 'docker'],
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
  'network': ['cluster', 'lan', 'vpc', 'mesh'],
  'radio': ['edge', 'iot', 'raspberry', 'pi'],
  'circuit-board': ['raspberry', 'pi', 'sbc', 'embedded', 'arm', 'hardware'],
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

const SHARED_VM_CONTEXT = vm.createContext(Object.create(null))

function compareCodePoint(a, b) {
  return a < b ? -1 : a > b ? 1 : 0
}

/**
 * Parse `const __iconData = { name, size, node: [...] };` from one lucide-solid ESM icon file.
 * Strips Lucide's internal `key` attribute from every SVG element tuple.
 */
export function parseIconModule(source, fileLabel, vmContext = SHARED_VM_CONTEXT) {
  const start = source.indexOf('const __iconData = ')
  if (start === -1)
    throw new Error(`${fileLabel}: missing __iconData declaration`)
  const end = source.indexOf('};', start)
  if (end === -1)
    throw new Error(`${fileLabel}: unterminated __iconData object`)
  const objectLiteral = source.slice(start + 'const __iconData = '.length, end + 1)
  const parsed = vm.runInContext(`(${objectLiteral})`, vmContext)
  if (!parsed || typeof parsed.name !== 'string' || !Array.isArray(parsed.node))
    throw new Error(`${fileLabel}: malformed __iconData`)
  const nodes = []
  for (const entry of parsed.node) {
    if (!Array.isArray(entry) || entry.length < 2 || typeof entry[0] !== 'string' || typeof entry[1] !== 'object')
      throw new Error(`${fileLabel}: malformed SVG node tuple`)
    const [tag, rawAttrs] = entry
    /** @type {Record<string, string>} */
    const cleanAttrs = {}
    for (const key of Object.keys(rawAttrs).sort()) {
      if (key === 'key')
        continue
      const val = rawAttrs[key]
      if (val !== undefined && val !== null)
        cleanAttrs[key] = String(val)
    }
    nodes.push([tag, cleanAttrs])
  }
  return { name: parsed.name, nodes }
}

/** Build the deterministic catalog entries from a lucide-solid ESM directory. */
export function buildLucideCatalog(lucideEsmDir = DEFAULT_LUCIDE_ESM_DIR) {
  const iconsDir = path.join(lucideEsmDir, 'icons')
  const indexPath = path.join(lucideEsmDir, 'lucide-solid.mjs')
  if (!fs.existsSync(iconsDir))
    throw new Error(`lucide-solid icons directory not found: ${iconsDir}`)
  if (!fs.existsSync(indexPath))
    throw new Error(`lucide-solid index not found: ${indexPath}`)

  const aliasesByIcon = extractAliasesFromIndex(fs.readFileSync(indexPath, 'utf8'))
  const files = fs.readdirSync(iconsDir)
    .filter(f => f.endsWith('.mjs') && f !== 'index.mjs')
    .sort()

  /** @type {Array<{ name: string, aliases: string, nodes: Array<[string, Record<string, string>]> }>} */
  const entries = []
  for (const file of files) {
    const expectedName = file.slice(0, -'.mjs'.length)
    if (!/^[a-z][a-z0-9-]{0,63}$/.test(expectedName))
      continue
    const fullPath = path.join(iconsDir, file)
    const { name, nodes } = parseIconModule(fs.readFileSync(fullPath, 'utf8'), file)
    if (name !== expectedName)
      continue
    const aliasSet = new Set(aliasesByIcon.get(name) ?? [])
    for (const syn of WORKER_SYNONYMS[name] ?? [])
      aliasSet.add(syn)
    const aliases = [...aliasSet].sort().join(' ')
    entries.push({ name, aliases, nodes })
  }
  entries.sort((a, b) => compareCodePoint(a.name, b.name))
  return entries
}

/** Emit the TypeScript module source for `frontend/src/generated/lucide-catalog/index.ts`. */
export function emitLucideCatalogTs(entries) {
  const compact = entries.map(entry => [entry.name, entry.aliases, entry.nodes])
  const lines = [
    '// Code generated by scripts/generate-lucide-catalog.mjs from installed lucide-solid. DO NOT EDIT.',
    '',
    'export type LucideSvgNode = readonly [tag: string, attrs: Readonly<Record<string, string>>]',
    '',
    'export interface LucideCatalogEntry {',
    // oxlint-disable-next-line no-template-curly-in-string -- emitted TypeScript template literal type
    '  readonly id: `lucide:${string}`',
    '  readonly name: string',
    '  /** Space-separated search aliases and synonyms (lowercase). */',
    '  readonly aliases: string',
    '  readonly nodes: readonly LucideSvgNode[]',
    '}',
    '',
    'type CompactLucideRow = readonly [name: string, aliases: string, nodes: readonly LucideSvgNode[]]',
    '',
    `const RAW_CATALOG: readonly CompactLucideRow[] = JSON.parse(${JSON.stringify(JSON.stringify(compact))}) as readonly CompactLucideRow[]`,
    '',
    'export const LUCIDE_ICON_CATALOG: readonly LucideCatalogEntry[] = RAW_CATALOG.map(([name, aliases, nodes]) => ({',
    // oxlint-disable-next-line no-template-curly-in-string -- emitted TypeScript template literal expression
    '  id: `lucide:${name}`,',
    '  name,',
    '  aliases,',
    '  nodes,',
    '}))',
    '',
    'export const LUCIDE_ICON_NODES: ReadonlyMap<string, readonly LucideSvgNode[]> = new Map(',
    '  LUCIDE_ICON_CATALOG.map(entry => [entry.id, entry.nodes] as const),',
    ')',
    '',
  ]
  return lines.join('\n')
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
