import type { SearchFilter } from '~/lib/search/queryParser'
import { AgentProvider, AgentProviderSchema, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { ArtifactKind, ArtifactKindSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { SearchCaseMode, SearchDomain, SearchSort } from '~/generated/proto/leapmux/v1/search_pb'

export type SearchDomainTabKey = 'chat' | 'code' | 'artifact' | 'memory' | 'review' | 'automation'

export interface SearchDomainMeta {
  readonly domain: SearchDomain
  readonly tab: SearchDomainTabKey
  readonly wire: SearchDomainTabKey
  readonly label: string
  readonly aliases: readonly string[]
}

export const SEARCH_DOMAIN_TABLE: readonly SearchDomainMeta[] = [
  { domain: SearchDomain.CHAT, tab: 'chat', wire: 'chat', label: 'Chats', aliases: ['chat', 'chats'] },
  { domain: SearchDomain.CODE, tab: 'code', wire: 'code', label: 'Files', aliases: ['code', 'file', 'files'] },
  { domain: SearchDomain.ARTIFACT, tab: 'artifact', wire: 'artifact', label: 'Artifacts', aliases: ['artifact', 'artifacts'] },
  { domain: SearchDomain.MEMORY, tab: 'memory', wire: 'memory', label: 'Memory', aliases: ['memory', 'memories'] },
  { domain: SearchDomain.REVIEW, tab: 'review', wire: 'review', label: 'Reviews', aliases: ['review', 'reviews'] },
  { domain: SearchDomain.AUTOMATION, tab: 'automation', wire: 'automation', label: 'Automations', aliases: ['automation', 'automations'] },
] as const

export const ALL_SEARCH_DOMAINS: readonly SearchDomain[] = SEARCH_DOMAIN_TABLE.map(entry => entry.domain)

const DOMAIN_BY_ALIAS = new Map<string, SearchDomain>()
const DOMAIN_META_BY_ENUM = new Map<SearchDomain, SearchDomainMeta>()
for (const entry of SEARCH_DOMAIN_TABLE) {
  DOMAIN_META_BY_ENUM.set(entry.domain, entry)
  for (const alias of entry.aliases) {
    DOMAIN_BY_ALIAS.set(alias, entry.domain)
  }
}

export function parseSearchDomainToken(raw: string): SearchDomain | undefined {
  return DOMAIN_BY_ALIAS.get(raw.toLowerCase().trim())
}

export function searchDomainWireName(domain: SearchDomain): string {
  return DOMAIN_META_BY_ENUM.get(domain)?.wire ?? 'unknown'
}

export function searchDomainToTab(domain: SearchDomain): SearchDomainTabKey | undefined {
  return DOMAIN_META_BY_ENUM.get(domain)?.tab
}

export function searchDomainTitle(domain: SearchDomain): string {
  return DOMAIN_META_BY_ENUM.get(domain)?.label ?? 'Results'
}

const ARTIFACT_KIND_BY_TOKEN = new Map<string, ArtifactKind>()
const ARTIFACT_KIND_WIRE_BY_ENUM = new Map<ArtifactKind, string>()
for (const val of ArtifactKindSchema.values) {
  if (val.number === ArtifactKind.UNSPECIFIED)
    continue
  const wire = val.name.replace(/^ARTIFACT_KIND_/, '').toLowerCase()
  const kind = val.number as ArtifactKind
  ARTIFACT_KIND_BY_TOKEN.set(wire, kind)
  ARTIFACT_KIND_WIRE_BY_ENUM.set(kind, wire)
}
ARTIFACT_KIND_BY_TOKEN.set('md', ArtifactKind.MARKDOWN)

export function parseArtifactKindToken(raw: string): ArtifactKind | undefined {
  return ARTIFACT_KIND_BY_TOKEN.get(raw.toLowerCase().trim())
}

export function parseArtifactKindTokens(tokens: readonly string[]): ArtifactKind[] {
  const out: ArtifactKind[] = []
  for (const raw of tokens) {
    const resolved = parseArtifactKindToken(raw)
    if (resolved !== undefined && !out.includes(resolved))
      out.push(resolved)
  }
  return out
}

export function artifactKindWireName(kind: ArtifactKind): string {
  return ARTIFACT_KIND_WIRE_BY_ENUM.get(kind) ?? 'unspecified'
}

const PROVIDER_BY_NORM = new Map<string, AgentProvider>()
const PROVIDER_WIRE_BY_ENUM = new Map<AgentProvider, string>()
for (const val of AgentProviderSchema.values) {
  if (val.number === AgentProvider.UNSPECIFIED)
    continue
  const wire = val.name.replace(/^AGENT_PROVIDER_/, '').toLowerCase()
  const prov = val.number as AgentProvider
  PROVIDER_WIRE_BY_ENUM.set(prov, wire)
  PROVIDER_BY_NORM.set(wire, prov)
  PROVIDER_BY_NORM.set(wire.replace(/_/g, ''), prov)
  PROVIDER_BY_NORM.set(wire.replace(/_/g, '-'), prov)
}
PROVIDER_BY_NORM.set('claude', AgentProvider.CLAUDE_CODE)
PROVIDER_BY_NORM.set('copilot', AgentProvider.GITHUB_COPILOT)
PROVIDER_BY_NORM.set('antigravity', AgentProvider.ANTIGRAVITY_CLI)

export function parseProviderToken(raw: string): AgentProvider | undefined {
  const key = raw.toLowerCase().trim()
  if (!key)
    return undefined
  return PROVIDER_BY_NORM.get(key) ?? PROVIDER_BY_NORM.get(key.replace(/[-_]/g, ''))
}

export function providerWireName(provider: AgentProvider): string {
  return PROVIDER_WIRE_BY_ENUM.get(provider) ?? 'unspecified'
}

export function parseSearchRoleToken(raw: string): MessageSource | undefined {
  switch (raw.toLowerCase().trim()) {
    case 'user':
      return MessageSource.USER
    case 'agent':
    case 'assistant':
      return MessageSource.AGENT
    case 'system':
    case 'leapmux':
      return MessageSource.LEAPMUX
    default:
      return undefined
  }
}

export function searchRoleWireName(role: MessageSource): string {
  switch (role) {
    case MessageSource.USER:
      return 'user'
    case MessageSource.AGENT:
      return 'agent'
    case MessageSource.LEAPMUX:
      return 'system'
    default:
      return ''
  }
}

export function searchSortWireName(sort: SearchSort | undefined): string {
  switch (sort) {
    case SearchSort.BEST:
      return 'best'
    case SearchSort.NEWEST:
      return 'newest'
    case SearchSort.OLDEST:
      return 'oldest'
    case SearchSort.SOURCE:
      return 'source'
    default:
      return ''
  }
}

export function searchCaseModeWireName(mode: SearchCaseMode | undefined): string {
  switch (mode) {
    case SearchCaseMode.SENSITIVE:
      return 'sensitive'
    case SearchCaseMode.INSENSITIVE:
      return 'insensitive'
    case SearchCaseMode.SMART:
      return 'smart'
    default:
      return ''
  }
}

const RELATIVE_TIME_RE = /^(\d+)([smhdw])$/i
const CALENDAR_DATE_RE = /^\d{4}-\d{2}-\d{2}$/
const RFC3339_RE = /^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/i

export function parseSearchTimeValue(raw: string, now: Date = new Date()): string | null {
  const trimmed = raw.trim()
  if (!trimmed)
    return ''
  if (trimmed.startsWith('+'))
    return null
  if (CALENDAR_DATE_RE.test(trimmed)) {
    const parsed = Date.parse(`${trimmed}T00:00:00.000Z`)
    if (Number.isNaN(parsed))
      return null
    return new Date(parsed).toISOString()
  }
  if (RFC3339_RE.test(trimmed)) {
    const parsed = Date.parse(trimmed)
    if (Number.isNaN(parsed))
      return null
    return new Date(parsed).toISOString()
  }
  const durRaw = trimmed.startsWith('-') ? trimmed.slice(1) : trimmed
  if (!durRaw || durRaw.startsWith('+'))
    return null
  const rel = RELATIVE_TIME_RE.exec(durRaw)
  if (rel) {
    const amount = Number(rel[1])
    if (!Number.isSafeInteger(amount) || amount <= 0)
      return null
    const unit = rel[2]!.toLowerCase()
    const mult = unit === 's'
      ? 1000
      : unit === 'm'
        ? 60_000
        : unit === 'h'
          ? 3_600_000
          : unit === 'd'
            ? 86_400_000
            : 604_800_000
    return new Date(now.getTime() - amount * mult).toISOString()
  }
  return null
}

function extToGlob(raw: string): string {
  const cleaned = raw.trim().replace(/^\.+/, '')
  return cleaned ? `**/*.${cleaned}` : ''
}

function parseBoolToken(raw: string): boolean {
  switch (raw.toLowerCase().trim()) {
    case 'true':
    case '1':
    case 'yes':
    case 'on':
      return true
    default:
      return false
  }
}

function pushUnique<T>(list: T[], value: T): void {
  if (!list.includes(value))
    list.push(value)
}

export interface TranslatedSearchFilters {
  readonly domains: readonly SearchDomain[]
  readonly unknownDomains: readonly string[]
  readonly parts: readonly string[]
  readonly roles: readonly MessageSource[]
  readonly excludeRoles: readonly MessageSource[]
  readonly invalidRole: boolean
  readonly workers: readonly string[]
  readonly workspace: string
  readonly agents: readonly string[]
  readonly providers: readonly AgentProvider[]
  readonly unknownProviders: readonly string[]
  readonly repos: readonly string[]
  readonly repoRoots: readonly string[]
  readonly branch: string
  readonly paths: readonly string[]
  readonly includeGlobs: readonly string[]
  readonly excludeGlobs: readonly string[]
  readonly languages: readonly string[]
  readonly artifactKinds: readonly ArtifactKind[]
  readonly allVersions: boolean
  readonly levels: readonly string[]
  readonly sinceRfc3339: string
  readonly invalidSince: string
  readonly beforeRfc3339: string
  readonly invalidBefore: string
  readonly includeArchived: boolean
  readonly includeClosed: boolean
  readonly includeHidden: boolean
  readonly includeDeleted: boolean
  readonly includeSuperseded: boolean
  readonly noIgnore: boolean
  readonly isDefinition: boolean
  readonly caseMode: SearchCaseMode | undefined
  readonly wholeWord: boolean
  readonly sort: SearchSort | undefined
  readonly invalidSort: string
}

/**
 * Translates parsed inline search filters into typed domain request parameters.
 * Symmetric with Go `TranslateSearchFilters` and pinned by
 * `testdata/search_filter_conformance.json` across all 23 keys in `contracts/search.json`.
 */
export function translateSearchFilters(
  filters: readonly SearchFilter[],
  now: Date = new Date(),
): TranslatedSearchFilters {
  const domains: SearchDomain[] = []
  const unknownDomains: string[] = []
  const parts: string[] = []
  const roles: MessageSource[] = []
  const excludeRoles: MessageSource[] = []
  let invalidRole = false
  const workers: string[] = []
  let workspace = ''
  const agents: string[] = []
  const providers: AgentProvider[] = []
  const unknownProviders: string[] = []
  const repos: string[] = []
  const repoRoots: string[] = []
  let branch = ''
  const paths: string[] = []
  const extGlobs: string[] = []
  const negPaths: string[] = []
  const negExts: string[] = []
  const languages: string[] = []
  const artifactKinds: ArtifactKind[] = []
  let allVersions = false
  const levels: string[] = []
  let rawSince = ''
  let rawBefore = ''
  let includeArchived = false
  let includeClosed = false
  let includeHidden = false
  let includeDeleted = false
  let includeSuperseded = false
  let noIgnore = false
  let isDefinition = false
  let caseMode: SearchCaseMode | undefined
  let wordBool = false
  let exactBool = false
  let rawSort = ''

  for (const f of filters) {
    const key = f.key.toLowerCase().trim()
    const val = f.value.trim()
    if (!key || !val)
      continue
    const negated = Boolean(f.negated)

    switch (key) {
      case 'type': {
        if (negated)
          break
        const dom = parseSearchDomainToken(val)
        if (dom !== undefined)
          pushUnique(domains, dom)
        else
          pushUnique(unknownDomains, val)
        break
      }
      case 'in':
      case 'part': {
        if (!negated)
          pushUnique(parts, val)
        break
      }
      case 'role': {
        const src = parseSearchRoleToken(val)
        if (src === undefined) {
          if (!negated)
            invalidRole = true
          break
        }
        if (negated)
          pushUnique(excludeRoles, src)
        else
          pushUnique(roles, src)
        break
      }
      case 'worker': {
        if (!negated)
          pushUnique(workers, val)
        break
      }
      case 'workspace': {
        if (!negated)
          workspace = val
        break
      }
      case 'agent': {
        if (!negated)
          pushUnique(agents, val)
        break
      }
      case 'provider': {
        if (negated)
          break
        const prov = parseProviderToken(val)
        if (prov !== undefined)
          pushUnique(providers, prov)
        else
          pushUnique(unknownProviders, val)
        break
      }
      case 'repo': {
        if (negated)
          break
        pushUnique(repos, val)
        if (val.startsWith('/') || val.startsWith('~') || val.startsWith('.'))
          pushUnique(repoRoots, val)
        pushUnique(levels, `repo:${val}`)
        break
      }
      case 'branch': {
        if (!negated)
          branch = val
        break
      }
      case 'path': {
        if (negated)
          pushUnique(negPaths, val)
        else
          pushUnique(paths, val)
        break
      }
      case 'ext': {
        const glob = extToGlob(val)
        if (!glob)
          break
        if (negated)
          pushUnique(negExts, glob)
        else
          pushUnique(extGlobs, glob)
        break
      }
      case 'lang': {
        if (!negated)
          pushUnique(languages, val)
        break
      }
      case 'kind': {
        if (negated)
          break
        const kind = parseArtifactKindToken(val)
        if (kind !== undefined)
          pushUnique(artifactKinds, kind)
        break
      }
      case 'versions': {
        if (!negated && val.toLowerCase() === 'all')
          allVersions = true
        break
      }
      case 'level': {
        if (!negated)
          pushUnique(levels, val)
        break
      }
      case 'since': {
        if (!negated)
          rawSince = val
        break
      }
      case 'before': {
        if (!negated)
          rawBefore = val
        break
      }
      case 'is': {
        if (negated)
          break
        switch (val.toLowerCase()) {
          case 'archived':
            includeArchived = true
            break
          case 'closed':
            includeClosed = true
            break
          case 'hidden':
            includeHidden = true
            break
          case 'deleted':
            includeDeleted = true
            break
          case 'superseded':
            includeSuperseded = true
            break
          case 'noignore':
          case 'unignored':
            noIgnore = true
            break
          case 'definition':
            isDefinition = true
            break
        }
        break
      }
      case 'case': {
        if (negated)
          break
        switch (val.toLowerCase()) {
          case 'sensitive':
          case 'exact':
          case 'true':
          case 'yes':
            caseMode = SearchCaseMode.SENSITIVE
            break
          case 'insensitive':
          case 'ignore':
          case 'false':
          case 'no':
            caseMode = SearchCaseMode.INSENSITIVE
            break
          case 'smart':
            caseMode = SearchCaseMode.SMART
            break
        }
        break
      }
      case 'word': {
        if (!negated)
          wordBool = parseBoolToken(val)
        break
      }
      case 'exact': {
        if (!negated)
          exactBool = parseBoolToken(val)
        break
      }
      case 'sort': {
        if (!negated)
          rawSort = val
        break
      }
    }
  }

  const includeGlobs: string[] = []
  for (const g of paths) pushUnique(includeGlobs, g)
  for (const g of extGlobs) pushUnique(includeGlobs, g)
  const excludeGlobs: string[] = []
  for (const g of negPaths) pushUnique(excludeGlobs, g)
  for (const g of negExts) pushUnique(excludeGlobs, g)

  let sinceRfc3339 = ''
  let invalidSince = ''
  if (rawSince) {
    const parsed = parseSearchTimeValue(rawSince, now)
    if (parsed !== null)
      sinceRfc3339 = parsed
    else
      invalidSince = rawSince
  }

  let beforeRfc3339 = ''
  let invalidBefore = ''
  if (rawBefore) {
    const parsed = parseSearchTimeValue(rawBefore, now)
    if (parsed !== null)
      beforeRfc3339 = parsed
    else
      invalidBefore = rawBefore
  }

  let sort: SearchSort | undefined
  let invalidSort = ''
  if (rawSort) {
    switch (rawSort.toLowerCase()) {
      case 'best':
        sort = SearchSort.BEST
        break
      case 'newest':
        sort = SearchSort.NEWEST
        break
      case 'oldest':
        sort = SearchSort.OLDEST
        break
      case 'source':
        sort = SearchSort.SOURCE
        break
      default:
        invalidSort = rawSort
        break
    }
  }

  return {
    domains,
    unknownDomains,
    parts,
    roles,
    excludeRoles,
    invalidRole,
    workers,
    workspace,
    agents,
    providers,
    unknownProviders,
    repos,
    repoRoots,
    branch,
    paths,
    includeGlobs,
    excludeGlobs,
    languages,
    artifactKinds,
    allVersions,
    levels,
    sinceRfc3339,
    invalidSince,
    beforeRfc3339,
    invalidBefore,
    includeArchived,
    includeClosed,
    includeHidden,
    includeDeleted,
    includeSuperseded,
    noIgnore,
    isDefinition,
    caseMode,
    wholeWord: wordBool || exactBool,
    sort,
    invalidSort,
  }
}
