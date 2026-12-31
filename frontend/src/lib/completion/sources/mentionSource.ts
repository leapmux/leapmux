import type {
  CompletionItem,
  CompletionMatch,
  CompletionSourceResult,
  CompletionTargetContext,
  MentionCategoryFilter,
} from '../types'
import type { FindFilesResponse } from '~/generated/proto/leapmux/v1/file_pb'
import type { MentionKind } from '~/lib/mentions/mentionUri'
import { create } from '@bufbuild/protobuf'
import { onCleanup } from 'solid-js'
import { workerFile } from '~/api/workerRpc'
import { FindFilesRequestSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { formatLeapMuxMentionHref, formatMentionMarkdown, mentionDisplayLabel } from '~/lib/mentions/mentionUri'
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

function categoryForKind(kind: MentionKind): Exclude<MentionCategoryFilter, 'all'> {
  switch (kind) {
    case 'file':
    case 'dir':
      return 'files'
    case 'tab':
    case 'agent':
    case 'terminal':
    case 'browser':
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

function isDurableMentionKind(kind: MentionKind): boolean {
  return kind === 'memory' || kind === 'role' || kind === 'file' || kind === 'dir' || kind === 'artifact' || kind === 'artifact-group' || kind === 'skill'
}

function scopeMatchesKind(scope: string | undefined, kind: MentionKind): boolean {
  if (!scope)
    return true
  if (scope === 'tab')
    return kind === 'tab' || kind === 'agent' || kind === 'terminal' || kind === 'browser'
  if (scope === 'artifact')
    return kind === 'artifact' || kind === 'artifact-group'
  return scope === kind
}

// Keep the full path for matching and insertion. In a suggestion the
// checkout folder is more useful than the first directories of a long path.
function mentionDetail({ kind, detail }: CompletionMentionEntity): string | undefined {
  if (isFilesystemPath(detail) && (kind === 'agent' || kind === 'tab' || kind === 'terminal' || kind === 'browser'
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
    badge: entity.badge ?? entity.kind,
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
      if (labelRank) {
        score += labelRank.score + 400
        indices = labelRank.indices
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
                badge: cmd.sourceLabel || 'skill',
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
                    badge: entry.isDir ? 'dir' : 'file',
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

  await Promise.all([loadSkills().then(publish), loadFiles().then(publish)])
  return result()
}
