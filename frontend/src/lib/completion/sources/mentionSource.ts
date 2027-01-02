import type { FuzzyMatchResult } from '../fuzzyRank'
import type {
  CompletionItem,
  CompletionMatch,
  CompletionSourceResult,
  CompletionTargetContext,
  MentionCategoryFilter,
} from '../types'
import type { FindFilesResponse } from '~/generated/proto/leapmux/v1/file_pb'
import type { SearchHit } from '~/generated/proto/leapmux/v1/search_pb'
import type { MentionKind } from '~/lib/mentions/mentionUri'
import { create } from '@bufbuild/protobuf'
import { onCleanup } from 'solid-js'
import { workerFile } from '~/api/workerRpc'
import { collectSearchStream, streamSearchArtifacts, streamSearchAutomations, streamSearchMemory } from '~/api/workerSearch'
import { FindFilesRequestSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { SearchResultMode, SearchSort } from '~/generated/proto/leapmux/v1/search_pb'
import { formatLeapMuxMentionHref, formatMentionMarkdown, isTabMentionKind, mentionDisplayLabel } from '~/lib/mentions/mentionUri'
import { basename, detectFlavor, isFilesystemPath, resolvePath, toPosixSeparators } from '~/lib/paths'
import { fuzzyRank } from '../fuzzyRank'
import { loadAgentCommands } from './skillSource'

export interface CompletionMentionEntity {
  kind: MentionKind
  id: string
  label: string
  detail?: string | undefined
  badge?: string | undefined
  workerId?: string | undefined
  params?: Record<string, string | undefined> | undefined
  /** Optional priority boost (e.g., active workspace tabs). */
  boost?: number | undefined
}

export type CompletionMentionSnapshotProvider = () => readonly CompletionMentionEntity[]

const providers = new Set<CompletionMentionSnapshotProvider>()
let mentionSnapshotProvider: CompletionMentionSnapshotProvider | undefined

/** Register the live shell's mention entities snapshot (tabs, memory, roles, workspaces, branches, artifacts, automations). */
export function provideCompletionMentions(provider: CompletionMentionSnapshotProvider): void {
  providers.add(provider)
  onCleanup(() => providers.delete(provider))
}

export function setCompletionMentionsProviderForTests(provider?: CompletionMentionSnapshotProvider): void {
  mentionSnapshotProvider = provider
}

type FindFilesRpc = (
  workerId: string,
  req: ReturnType<typeof create<typeof FindFilesRequestSchema>>,
  opts?: { signal?: AbortSignal },
) => Promise<FindFilesResponse>

let findFilesRpc: FindFilesRpc = (workerId, req, opts) =>
  workerFile.findFiles(workerId, req, opts)

export function setFindFilesRpcForTests(rpc?: FindFilesRpc): void {
  findFilesRpc = rpc ?? ((workerId, req, opts) => workerFile.findFiles(workerId, req, opts))
}

type ContentDomain = 'artifact' | 'memory' | 'automation'
type ContentSearch = (domain: ContentDomain, workerId: string, query: string, signal?: AbortSignal) => Promise<readonly SearchHit[]>

/** The largest number of content matches of one domain. A longer list belongs in Global Search. */
const MAX_CONTENT_HITS = 8

const searchContent: ContentSearch = async (domain, workerId, rawQuery, signal) => {
  const common = { rawQuery, sort: SearchSort.BEST, resultMode: SearchResultMode.RANKED, limit: MAX_CONTENT_HITS }
  const stream = domain === 'artifact'
    ? streamSearchArtifacts(workerId, { common }, signal)
    : domain === 'memory'
      ? streamSearchMemory(workerId, { common, includeRoles: true }, signal)
      : streamSearchAutomations(workerId, { common }, signal)
  return (await collectSearchStream(stream, undefined, signal)).hits
}
let contentSearch = searchContent

export function setContentSearchForTests(search?: ContentSearch): void {
  contentSearch = search ?? searchContent
}

/** The entity of a content match, or undefined for a match that no mention can address. */
function entityOfHit(hit: SearchHit, workerId: string): CompletionMentionEntity | undefined {
  const { target, title } = hit
  const detail = hit.snippet.map(segment => segment.text).join('').replace(/\s+/g, ' ').trim() || undefined
  const entity = (kind: MentionKind, id: string, rest: Partial<CompletionMentionEntity> = {}) =>
    id ? { kind, id, label: title || id, detail, ...rest } : undefined
  switch (target.case) {
    case 'artifact':
      return target.value.isGroup
        ? entity('artifact-group', target.value.groupId, { workerId })
        : entity('artifact', target.value.artifactId, { workerId, params: { rev: target.value.revisionId || undefined } })
    case 'memory':
      if (target.value.isInstruction)
        return undefined
      return target.value.isRole
        ? entity('role', target.value.entryId.replace(/^role:/, ''))
        : entity('memory', target.value.entryId)
    case 'automation':
      return entity('automation', target.value.automationId, { workerId })
    default:
      return undefined
  }
}

function categoryForKind(kind: MentionKind): Exclude<MentionCategoryFilter, 'all'> {
  switch (kind) {
    case 'file':
    case 'dir':
      return 'files'
    case 'tab':
    case 'agent':
    case 'terminal':
    case 'browser':
    case 'computer':
    case 'worker':
    case 'workspace':
    case 'artifact':
    case 'artifact-group':
    case 'automation':
      return 'tabs'
    case 'memory':
    case 'role':
      return 'memory'
    case 'skill':
      return 'skills'
    case 'branch':
    case 'worktree':
      return 'branches'
  }
}

const KIND_BADGES: Readonly<Record<MentionKind, string>> = {
  'file': 'File',
  'dir': 'Folder',
  'tab': 'Tab',
  'agent': 'Agent',
  'terminal': 'Terminal',
  'browser': 'Browser',
  'computer': 'Computer',
  'worker': 'Worker',
  'workspace': 'Workspace',
  'artifact': 'Artifact',
  'artifact-group': 'Artifact Group',
  'automation': 'Automation',
  'memory': 'Memory',
  'role': 'Role',
  'skill': 'Skill',
  'branch': 'Branch',
  'worktree': 'Worktree',
}

function isDurableMentionKind(kind: MentionKind): boolean {
  return kind === 'memory' || kind === 'role' || kind === 'file' || kind === 'dir' || kind === 'artifact' || kind === 'artifact-group' || kind === 'skill'
}

/** A shorter query is the start of too many words. */
const MIN_KIND_QUERY_LENGTH = 3

/**
 * The rank of a tab by its kind, when the query starts the word. The kind counts as a second
 * name of the tab, because the title often leaves it out, as "imac · Display 1" does.
 */
function kindRank(kind: MentionKind, query: string): FuzzyMatchResult | null {
  const word = KIND_BADGES[kind].toLowerCase()
  return isTabMentionKind(kind) && query.length >= MIN_KIND_QUERY_LENGTH && word.startsWith(query.toLowerCase())
    ? fuzzyRank(query.toLowerCase(), word)
    : null
}

function scopeMatchesKind(scope: string | undefined, kind: MentionKind): boolean {
  if (!scope)
    return true
  if (scope === 'tab')
    return isTabMentionKind(kind)
  if (scope === 'artifact')
    return kind === 'artifact' || kind === 'artifact-group'
  return scope === kind
}

// Keep the full path for matching and insertion. In a suggestion the
// checkout folder is more useful than the first directories of a long path.
function mentionDetail({ kind, detail }: CompletionMentionEntity): string | undefined {
  if (isFilesystemPath(detail) && (isTabMentionKind(kind)
    || kind === 'worktree' || kind === 'branch' || kind === 'dir' || kind === 'file')) {
    return basename(detail) || detail
  }
  return detail
}

function buildMentionItem(
  entity: CompletionMentionEntity,
  score: number,
  matchIndices: readonly number[] | undefined,
  inCommandArgs: boolean,
): CompletionItem | undefined {
  const params: Record<string, string | undefined> = {
    ...(entity.workerId ? { worker: entity.workerId } : {}),
    ...entity.params,
  }
  if (params.dir && detectFlavor(params.dir) === 'win32')
    params.dir = toPosixSeparators(params.dir)
  const id = entity.kind === 'worktree' && detectFlavor(entity.id) === 'win32' ? toPosixSeparators(entity.id) : entity.id
  let href: string
  let insertText: string
  try {
    href = formatLeapMuxMentionHref(entity.kind, id, params)
    const argument = inCommandArgs && params.dir && (entity.kind === 'file' || entity.kind === 'dir')
      ? resolvePath(params.dir, id)
      : id
    insertText = formatMentionMarkdown(entity.kind, argument, entity.label, params, { inCommandArgs })
  }
  catch {
    // An invalid candidate must not discard other matches or report an offline Worker.
    return undefined
  }
  const displayLabel = entity.kind === 'dir' && !entity.label.endsWith('/') ? `${entity.label}/` : entity.label
  return {
    id: href,
    trigger: 'mention',
    label: displayLabel,
    detail: mentionDetail(entity),
    badge: entity.badge ?? KIND_BADGES[entity.kind],
    iconKind: entity.kind,
    insertText: `${insertText} `,
    insertMention: inCommandArgs
      ? undefined
      : {
          kind: entity.kind,
          id,
          href,
          label: mentionDisplayLabel(displayLabel) || id,
        },
    category: categoryForKind(entity.kind),
    score,
    matchIndices,
  }
}

const MAX_MENTION_RESULTS = 40
export const FIND_FILES_DEBOUNCE_MS = 80
/** A content search costs the Worker more than a search of the file names, so it waits for a longer pause. */
export const CONTENT_SEARCH_DEBOUNCE_MS = 200
/** Below each match of a name, and above a description that only has the letters of the query. */
const CONTENT_MATCH_SCORE = 700

function waitForDebounce(ms: number, signal?: AbortSignal): Promise<boolean> {
  if (ms <= 0)
    return Promise.resolve(!signal?.aborted)
  if (signal?.aborted)
    return Promise.resolve(false)
  return new Promise<boolean>((resolve) => {
    let timer: ReturnType<typeof setTimeout> | undefined
    const onAbort = () => {
      if (timer !== undefined)
        clearTimeout(timer)
      resolve(false)
    }
    timer = setTimeout(() => {
      signal?.removeEventListener('abort', onAbort)
      resolve(true)
    }, ms)
    signal?.addEventListener('abort', onAbort, { once: true })
  })
}

export async function resolveMentionCompletions(
  match: CompletionMatch,
  target: CompletionTargetContext,
  opts: {
    category: MentionCategoryFilter
    publishPartial?: ((result: CompletionSourceResult) => void) | undefined
    signal?: AbortSignal
    prioritizeDurableMentions?: boolean
  },
): Promise<CompletionSourceResult> {
  const scope = match.scope
  const category = scope ? 'all' : opts.category
  const inCommandArgs = Boolean(match.inCommandArgs)
  const query = match.query
  const candidates: Array<{ item: CompletionItem, score: number }> = []
  const seen = new Set<string>()
  const add = ({ item, score }: { item: CompletionItem | undefined, score: number }) => {
    if (item && !seen.has(item.id)) {
      seen.add(item.id)
      candidates.push({ item, score })
    }
  }
  /** The loaded entities that match by name, so that a content match does not repeat them. */
  const named = new Set<string>()
  let statusNote: string | undefined

  // 1. Local shell entities (tabs, workspaces, workers, memory, roles, branches, artifacts, automations).
  const localEntities = mentionSnapshotProvider?.() ?? [...providers].flatMap(read => read())
  for (const entity of localEntities) {
    if (!scopeMatchesKind(scope, entity.kind))
      continue
    const cat = categoryForKind(entity.kind)
    if (category !== 'all' && cat !== category)
      continue

    let score = entity.boost ?? 0
    let indices: number[] | undefined
    if (query.length > 0) {
      const labelRank = fuzzyRank(query, entity.label)
      const detailRank = entity.detail ? fuzzyRank(query, entity.detail) : null
      const byKind = kindRank(entity.kind, query)
      if (labelRank) {
        score += Math.max(labelRank.score, byKind?.score ?? 0) + 400
        indices = labelRank.indices
      }
      else if (byKind) {
        score += byKind.score + 350
      }
      else if (detailRank) {
        score += detailRank.score
      }
      else {
        continue
      }
    }
    else {
      score += 200
    }

    if (opts.prioritizeDurableMentions) {
      score += isDurableMentionKind(entity.kind) ? 350 : -100
    }

    named.add(`${entity.kind}:${entity.id}`)
    add({
      score,
      item: buildMentionItem(entity, score, indices, inCommandArgs),
    })
  }

  const result = (): CompletionSourceResult => ({
    items: candidates.toSorted((a, b) => b.score - a.score || a.item.label.localeCompare(b.item.label))
      .slice(0, MAX_MENTION_RESULTS)
      .map(c => c.item),
    statusNote,
  })
  const publish = () => {
    if (!opts.signal?.aborted && candidates.length)
      opts.publishPartial?.(result())
  }
  publish()

  const loadSkills = async () => {
    // 2. `@skill:` or `Skills` category -> reference-only skill mentions.
    const wantSkills = scope === 'skill' || (!scope && (category === 'all' || category === 'skills'))
    if (wantSkills && target.workerId) {
      try {
        const catalog = await loadAgentCommands(target, opts.signal ? { signal: opts.signal } : undefined)
        for (const cmd of catalog.commands) {
          let score = 150
          let indices: number[] | undefined
          if (query.length > 0) {
            const rank = fuzzyRank(query, cmd.name)
            const descRank = cmd.description ? fuzzyRank(query, cmd.description) : null
            if (rank) {
              score += rank.score + 300
              indices = rank.indices
            }
            else if (descRank) {
              score += descRank.score
            }
            else {
              continue
            }
          }
          add({
            score,
            item: buildMentionItem(
              {
                kind: 'skill',
                id: cmd.name,
                label: `/${cmd.name}`,
                detail: cmd.description || undefined,
                badge: cmd.sourceLabel || undefined,
              },
              score,
              indices,
              inCommandArgs,
            ),
          })
        }
      }
      catch {
        // Ignore skill lookup failure inside @ mentions; local mentions stay usable.
      }
    }
  }

  const loadFiles = async () => {
    // 3. Files & directories via WorkerFileService.FindFiles.
    const wantFiles = scope === 'file' || scope === 'dir' || (!scope && (category === 'all' || category === 'files'))
    if (wantFiles && target.workerId && target.workingDir) {
      if (target.workerOnline === false) {
        statusNote = `${target.workerName || 'Worker'} is offline`
      }
      else {
        const ready = query.length > 0
          ? await waitForDebounce(FIND_FILES_DEBOUNCE_MS, opts.signal)
          : !opts.signal?.aborted
        if (ready) {
          try {
            const req = create(FindFilesRequestSchema, {
              rootPath: target.workingDir,
              additionalRoots: [...(target.additionalDirs ?? [])],
              query,
              limit: 30,
              includeDirs: scope !== 'file',
              directoriesOnly: scope === 'dir',
              openPaths: [...(target.openPaths ?? [])],
              changedPaths: [...(target.changedPaths ?? [])],
            })
            const resp = await findFilesRpc(target.workerId, req, opts.signal ? { signal: opts.signal } : undefined)
            for (const entry of resp.entries) {
              const kind: MentionKind = entry.isDir ? 'dir' : 'file'
              if (scope === 'file' && entry.isDir)
                continue
              if (scope === 'dir' && !entry.isDir)
                continue
              const root = entry.rootIndex ? target.additionalDirs?.[entry.rootIndex - 1] : undefined
              if (entry.rootIndex && !root)
                continue
              const score = entry.score + 450 + (entry.isChanged ? 80 : 0) + (opts.prioritizeDurableMentions ? 200 : 0)
              add({
                score,
                item: buildMentionItem(
                  {
                    kind,
                    id: entry.path,
                    label: entry.path,
                    params: root ? { dir: toPosixSeparators(root), worker: target.workerId } : undefined,
                    detail: root ?? (entry.isChanged ? 'Modified' : undefined),
                  },
                  score,
                  entry.matchIndices,
                  inCommandArgs,
                ),
              })
            }
          }
          catch {
            if (!opts.signal?.aborted)
              statusNote = `${target.workerName || 'Worker'} is offline`
          }
        }
      }
    }
  }

  // 4. Artifacts, memory, roles, and Automations by their content, from the search index of the
  // target's Worker. It also finds an artifact that no tab shows. The other Workers have their own index.
  const loadContent = async () => {
    const domains = ([
      ['artifact', ['artifact', 'artifact-group']],
      ['memory', ['memory', 'role']],
      ['automation', ['automation']],
    ] as const).filter(([, kinds]) => kinds.some(kind =>
      scopeMatchesKind(scope, kind) && (category === 'all' || categoryForKind(kind) === category)))
    // One character matches too much, and a query without a letter or a digit matches nothing.
    if (!target.workerId || target.workerOnline === false || domains.length === 0
      || Array.from(query).length < 2 || !/[\p{L}\p{N}]/u.test(query)
      || !await waitForDebounce(CONTENT_SEARCH_DEBOUNCE_MS, opts.signal)) {
      return
    }
    const { workerId } = target
    const known = new Map(localEntities.map(entity => [`${entity.kind}:${entity.id}`, entity]))
    await Promise.all(domains.map(async ([domain]) => {
      try {
        const hits = await contentSearch(domain, workerId, query, opts.signal)
        hits.forEach((hit, index) => {
          const found = entityOfHit(hit, workerId)
          if (!found || !scopeMatchesKind(scope, found.kind))
            return
          const key = `${found.kind}:${found.id}`
          if (named.has(key))
            return
          // An open artifact keeps the version that its tab shows.
          const entity = { ...found, ...known.get(key), detail: found.detail }
          const score = CONTENT_MATCH_SCORE - index
            + (opts.prioritizeDurableMentions ? (isDurableMentionKind(entity.kind) ? 350 : -100) : 0)
          add({ score, item: buildMentionItem(entity, score, undefined, inCommandArgs) })
        })
        publish()
      }
      catch {
        // The matches of the names stay usable without the search index.
      }
    }))
  }

  await Promise.all([loadSkills().then(publish), loadFiles().then(publish), loadContent()])
  return result()
}
