import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { SEARCH_DOMAIN_TOKENS, SEARCH_FILTER_KEYS } from '~/generated/contracts/search'
import { ArtifactKind, ArtifactKindSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import {
  artifactKindWireName,
  parseArtifactKindTokens,
  parseSearchDomainToken,
  providerWireName,
  searchCaseModeWireName,
  searchDomainWireName,
  searchRoleWireName,
  searchSortWireName,
  translateSearchFilters,
} from './filterTranslator'
import { parseSearchQuery } from './queryParser'

interface ConformanceExpected {
  domains?: string[]
  unknown_domains?: string[]
  parts?: string[]
  roles?: string[]
  exclude_roles?: string[]
  invalid_role?: boolean
  workers?: string[]
  workspace?: string
  agents?: string[]
  providers?: string[]
  unknown_providers?: string[]
  repos?: string[]
  repo_roots?: string[]
  branch?: string
  paths?: string[]
  include_globs?: string[]
  exclude_globs?: string[]
  languages?: string[]
  artifact_kinds?: string[]
  all_versions?: boolean
  levels?: string[]
  since_rfc3339?: string
  invalid_since?: string
  before_rfc3339?: string
  invalid_before?: string
  include_archived?: boolean
  include_closed?: boolean
  include_hidden?: boolean
  include_deleted?: boolean
  include_superseded?: boolean
  no_ignore?: boolean
  is_definition?: boolean
  case_mode?: string
  whole_word?: boolean
  sort?: string
  invalid_sort?: string
}

interface ConformanceCorpus {
  now_rfc3339: string
  cases: Array<{
    name: string
    input: string
    expect: ConformanceExpected
  }>
}

function normalizeExpected(exp: ConformanceExpected) {
  return {
    domains: exp.domains ?? [],
    unknown_domains: exp.unknown_domains ?? [],
    parts: exp.parts ?? [],
    roles: exp.roles ?? [],
    exclude_roles: exp.exclude_roles ?? [],
    invalid_role: exp.invalid_role ?? false,
    workers: exp.workers ?? [],
    workspace: exp.workspace ?? '',
    agents: exp.agents ?? [],
    providers: exp.providers ?? [],
    unknown_providers: exp.unknown_providers ?? [],
    repos: exp.repos ?? [],
    repo_roots: exp.repo_roots ?? [],
    branch: exp.branch ?? '',
    paths: exp.paths ?? [],
    include_globs: exp.include_globs ?? [],
    exclude_globs: exp.exclude_globs ?? [],
    languages: exp.languages ?? [],
    artifact_kinds: exp.artifact_kinds ?? [],
    all_versions: exp.all_versions ?? false,
    levels: exp.levels ?? [],
    since_rfc3339: exp.since_rfc3339 ?? '',
    invalid_since: exp.invalid_since ?? '',
    before_rfc3339: exp.before_rfc3339 ?? '',
    invalid_before: exp.invalid_before ?? '',
    include_archived: exp.include_archived ?? false,
    include_closed: exp.include_closed ?? false,
    include_hidden: exp.include_hidden ?? false,
    include_deleted: exp.include_deleted ?? false,
    include_superseded: exp.include_superseded ?? false,
    no_ignore: exp.no_ignore ?? false,
    is_definition: exp.is_definition ?? false,
    case_mode: exp.case_mode ?? '',
    whole_word: exp.whole_word ?? false,
    sort: exp.sort ?? '',
    invalid_sort: exp.invalid_sort ?? '',
  }
}

describe('translateSearchFilters conformance (ALTITUDE-9 and DESIGN-15)', () => {
  const corpusPath = resolve(__dirname, '../../../../testdata/search_filter_conformance.json')
  const corpus = JSON.parse(readFileSync(corpusPath, 'utf8')) as ConformanceCorpus
  const now = new Date(corpus.now_rfc3339)

  for (const tc of corpus.cases) {
    it(tc.name, () => {
      const parsed = parseSearchQuery(tc.input)
      expect(parsed.error).toBeUndefined()
      const tr = translateSearchFilters(parsed.filters, now)
      expect({
        domains: tr.domains.map(searchDomainWireName),
        unknown_domains: [...tr.unknownDomains],
        parts: [...tr.parts],
        roles: tr.roles.map(searchRoleWireName),
        exclude_roles: tr.excludeRoles.map(searchRoleWireName),
        invalid_role: tr.invalidRole,
        workers: [...tr.workers],
        workspace: tr.workspace,
        agents: [...tr.agents],
        providers: tr.providers.map(providerWireName),
        unknown_providers: [...tr.unknownProviders],
        repos: [...tr.repos],
        repo_roots: [...tr.repoRoots],
        branch: tr.branch,
        paths: [...tr.paths],
        include_globs: [...tr.includeGlobs],
        exclude_globs: [...tr.excludeGlobs],
        languages: [...tr.languages],
        artifact_kinds: tr.artifactKinds.map(artifactKindWireName),
        all_versions: tr.allVersions,
        levels: [...tr.levels],
        since_rfc3339: tr.sinceRfc3339,
        invalid_since: tr.invalidSince,
        before_rfc3339: tr.beforeRfc3339,
        invalid_before: tr.invalidBefore,
        include_archived: tr.includeArchived,
        include_closed: tr.includeClosed,
        include_hidden: tr.includeHidden,
        include_deleted: tr.includeDeleted,
        include_superseded: tr.includeSuperseded,
        no_ignore: tr.noIgnore,
        is_definition: tr.isDefinition,
        case_mode: searchCaseModeWireName(tr.caseMode),
        whole_word: tr.wholeWord,
        sort: searchSortWireName(tr.sort),
        invalid_sort: tr.invalidSort,
      }).toEqual(normalizeExpected(tc.expect))
    })
  }

  it('exercises every filter key in contracts/search.json', () => {
    const seen = new Set<string>()
    for (const tc of corpus.cases) {
      const parsed = parseSearchQuery(tc.input)
      for (const f of parsed.filters) seen.add(f.key)
    }
    for (const key of SEARCH_FILTER_KEYS) {
      expect(seen.has(key), `conformance corpus must cover filter key "${key}"`).toBe(true)
    }
  })

  it('recognizes every domain token in contracts/search.json and every ArtifactKindSchema value', () => {
    for (const tok of SEARCH_DOMAIN_TOKENS) {
      expect(parseSearchDomainToken(tok), `missing SearchDomain mapping for "${tok}"`).toBeDefined()
    }
    for (const val of ArtifactKindSchema.values) {
      if (val.number === ArtifactKind.UNSPECIFIED)
        continue
      const wire = val.name.replace(/^ARTIFACT_KIND_/, '').toLowerCase()
      expect(parseArtifactKindTokens([wire])).toEqual([val.number])
    }
    expect(parseArtifactKindTokens(['md', 'markdown'])).toEqual([ArtifactKind.MARKDOWN])
  })
})
