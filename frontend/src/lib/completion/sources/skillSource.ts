import type { CompletionItem, CompletionMatch, CompletionSourceResult, CompletionTargetContext } from '../types'
import type { AgentCommand, ListAgentCommandsResponse } from '~/generated/proto/leapmux/v1/agent_pb'
import { create } from '@bufbuild/protobuf'
import { workerAgent } from '~/api/workerRpc'
import {
  AgentCommandAvailability,
  AgentCommandDraftSchema,
  AgentCommandKind,
  AgentCommandOrigin,
  AgentCommandSchema,
  AgentCommandSource,
  ListAgentCommandsRequestSchema,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { fuzzyRank } from '../fuzzyRank'

export interface CachedSkillCatalog {
  commands: readonly AgentCommand[]
  origin: AgentCommandOrigin
  triggerPrefixes: readonly string[]
  revision: bigint
  fetchedAt: number
}

type ListCommandsRpc = (
  workerId: string,
  req: ReturnType<typeof create<typeof ListAgentCommandsRequestSchema>>,
  opts?: { signal?: AbortSignal },
) => Promise<ListAgentCommandsResponse>

let listCommandsRpc: ListCommandsRpc = (workerId, req, opts) =>
  workerAgent.listAgentCommands(workerId, req, opts)

const catalogCache = new Map<string, CachedSkillCatalog>()
const inFlightRequests = new Map<string, Promise<CachedSkillCatalog>>()
let globalResetGeneration = 0
const workerInvalidationGenerations = new Map<string, number>()
const keyInvalidationGenerations = new Map<string, number>()

function createAbortError(): Error {
  return typeof DOMException !== 'undefined'
    ? new DOMException('Aborted', 'AbortError')
    : Object.assign(new Error('Aborted'), { name: 'AbortError' })
}

function raceWithAbortSignal<T>(promise: Promise<T>, signal?: AbortSignal): Promise<T> {
  if (!signal)
    return promise
  if (signal.aborted)
    return Promise.reject(signal.reason ?? createAbortError())
  return new Promise<T>((resolve, reject) => {
    const onAbort = () => {
      reject(signal.reason ?? createAbortError())
    }
    signal.addEventListener('abort', onAbort, { once: true })
    promise.then(
      (value) => {
        signal.removeEventListener('abort', onAbort)
        resolve(value)
      },
      (err: unknown) => {
        signal.removeEventListener('abort', onAbort)
        reject(err)
      },
    )
  })
}

function cacheKeyForTarget(target: CompletionTargetContext): string | null {
  if (!target.workerId)
    return null
  if (target.agentId && !target.isDraft)
    return `live:${target.workerId}:${target.agentId}`
  if (target.provider !== undefined) {
    const extra = [...(target.additionalDirs ?? [])].sort().join('\0')
    return `draft:${target.workerId}:${target.provider}:${target.workingDir ?? ''}:${extra}`
  }
  return null
}

/** Synthesize LeapMux's built-in `/btw` command for eligible live agents. */
export function buildLeapMuxBtwCommand(): AgentCommand {
  return create(AgentCommandSchema, {
    name: 'btw',
    description: 'Ask a read-only side question without interrupting the current turn',
    argumentHint: '[question]',
    kind: AgentCommandKind.COMMAND,
    source: AgentCommandSource.LEAPMUX,
    sourceLabel: 'LeapMux',
    leadingText: '/btw ',
    inlineText: '',
    availability: AgentCommandAvailability.AVAILABLE,
    userInvocable: true,
    steerable: true,
    fastPathBuiltin: false,
  })
}

export function isLeapMuxBtwCommand(cmd: AgentCommand | undefined): boolean {
  return cmd !== undefined
    && cmd.source === AgentCommandSource.LEAPMUX
    && cmd.name.toLowerCase() === 'btw'
}

function mergeClientBuiltins(commands: readonly AgentCommand[], target: CompletionTargetContext): AgentCommand[] {
  const list = [...commands]
  if (target.agentId && !target.isDraft && target.supportsSideQuestion === true && target.allowClientBuiltins === true) {
    const filtered = list.filter(cmd => cmd.name.toLowerCase() !== 'btw')
    filtered.unshift(buildLeapMuxBtwCommand())
    return filtered
  }
  return list
}

export function peekCachedAgentCommands(target: CompletionTargetContext): CachedSkillCatalog | undefined {
  const key = cacheKeyForTarget(target)
  if (!key)
    return undefined
  const cached = catalogCache.get(key)
  if (!cached)
    return undefined
  return {
    ...cached,
    commands: mergeClientBuiltins(cached.commands, target),
  }
}

/**
 * Invalidate cached command catalogs for `workerId`.
 * When `agentId === ''` (e.g., after `UpdateWorkerSkills`), invalidates all
 * live and draft entries for that Worker.
 */
export function invalidateAgentCommandsCache(workerId: string, agentId: string): void {
  if (!workerId)
    return
  if (agentId) {
    const key = `live:${workerId}:${agentId}`
    keyInvalidationGenerations.set(key, (keyInvalidationGenerations.get(key) ?? 0) + 1)
    catalogCache.delete(key)
    inFlightRequests.delete(key)
    return
  }
  workerInvalidationGenerations.set(workerId, (workerInvalidationGenerations.get(workerId) ?? 0) + 1)
  for (const key of [...catalogCache.keys()]) {
    if (key.startsWith(`live:${workerId}:`) || key.startsWith(`draft:${workerId}:`))
      catalogCache.delete(key)
  }
  for (const key of [...inFlightRequests.keys()]) {
    if (key.startsWith(`live:${workerId}:`) || key.startsWith(`draft:${workerId}:`))
      inFlightRequests.delete(key)
  }
}

export function resetSkillSourceCacheForTests(rpcOverride?: ListCommandsRpc): void {
  globalResetGeneration++
  workerInvalidationGenerations.clear()
  keyInvalidationGenerations.clear()
  catalogCache.clear()
  inFlightRequests.clear()
  listCommandsRpc = rpcOverride ?? ((workerId, req, opts) => workerAgent.listAgentCommands(workerId, req, opts))
}

export async function loadAgentCommands(
  target: CompletionTargetContext,
  opts?: { forceRefresh?: boolean, signal?: AbortSignal },
): Promise<CachedSkillCatalog> {
  const key = cacheKeyForTarget(target)
  if (!key || !target.workerId) {
    return {
      commands: mergeClientBuiltins([], target),
      origin: AgentCommandOrigin.UNSPECIFIED,
      triggerPrefixes: ['/'],
      revision: 0n,
      fetchedAt: Date.now(),
    }
  }

  if (!opts?.forceRefresh) {
    const cached = catalogCache.get(key)
    if (cached) {
      return {
        ...cached,
        commands: mergeClientBuiltins(cached.commands, target),
      }
    }
  }

  if (target.workerOnline === false) {
    const stale = catalogCache.get(key)
    return {
      commands: mergeClientBuiltins(stale?.commands ?? [], target),
      origin: stale?.origin ?? AgentCommandOrigin.UNSPECIFIED,
      triggerPrefixes: stale?.triggerPrefixes ?? ['/'],
      revision: stale?.revision ?? 0n,
      fetchedAt: stale?.fetchedAt ?? Date.now(),
    }
  }

  if (opts?.signal?.aborted)
    throw opts.signal.reason ?? createAbortError()

  let pending = opts?.forceRefresh ? undefined : inFlightRequests.get(key)
  if (!pending) {
    if (opts?.forceRefresh)
      keyInvalidationGenerations.set(key, (keyInvalidationGenerations.get(key) ?? 0) + 1)

    const req = create(ListAgentCommandsRequestSchema, {
      target: target.agentId && !target.isDraft
        ? { case: 'agentId', value: target.agentId }
        : {
            case: 'draft',
            value: create(AgentCommandDraftSchema, {
              ...(target.provider !== undefined ? { provider: target.provider } : {}),
              workingDir: target.workingDir ?? '',
              additionalDirs: [...(target.additionalDirs ?? [])],
            }),
          },
      forceRefresh: Boolean(opts?.forceRefresh),
    })
    const workerId = target.workerId
    const startGlobalGen = globalResetGeneration
    const startWorkerGen = workerInvalidationGenerations.get(workerId) ?? 0
    const startKeyGen = keyInvalidationGenerations.get(key) ?? 0

    // Do not bind the shared in-flight RPC to any single caller's AbortSignal;
    // each caller races `pending` against its own signal below.
    pending = listCommandsRpc(workerId, req).then((resp) => {
      const entry: CachedSkillCatalog = {
        commands: resp.commands,
        origin: resp.origin,
        triggerPrefixes: resp.triggerPrefixes.length > 0 ? resp.triggerPrefixes : ['/'],
        revision: resp.revision,
        fetchedAt: Date.now(),
      }
      const isStillCurrent = globalResetGeneration === startGlobalGen
        && (workerInvalidationGenerations.get(workerId) ?? 0) === startWorkerGen
        && (keyInvalidationGenerations.get(key) ?? 0) === startKeyGen
      if (isStillCurrent)
        catalogCache.set(key, entry)
      return entry
    }).finally(() => {
      if (inFlightRequests.get(key) === pending)
        inFlightRequests.delete(key)
    })
    inFlightRequests.set(key, pending)
  }

  const resolved = await raceWithAbortSignal(pending, opts?.signal)
  return {
    ...resolved,
    commands: mergeClientBuiltins(resolved.commands, target),
  }
}

export function getCachedTriggerPrefixes(target: CompletionTargetContext): readonly string[] {
  const cached = peekCachedAgentCommands(target)
  return cached?.triggerPrefixes ?? ['/']
}

function sourceBadgeOf(cmd: AgentCommand): string {
  if (cmd.sourceLabel)
    return cmd.sourceLabel
  switch (cmd.source) {
    case AgentCommandSource.BUILTIN:
      return 'Built-in'
    case AgentCommandSource.LEAPMUX:
      return 'LeapMux'
    case AgentCommandSource.PROJECT:
      return 'Project'
    case AgentCommandSource.USER:
      return 'User'
    case AgentCommandSource.PLUGIN:
      return 'Plugin'
    case AgentCommandSource.EXTENSION:
      return 'Extension'
    default:
      return 'Skill'
  }
}

export async function resolveSkillCompletions(
  match: CompletionMatch,
  target: CompletionTargetContext,
  signal?: AbortSignal,
): Promise<CompletionSourceResult> {
  let catalog: CachedSkillCatalog
  try {
    catalog = await loadAgentCommands(target, signal ? { signal } : undefined)
  }
  catch {
    if (signal?.aborted)
      return { items: [] }
    const stale = peekCachedAgentCommands(target)
    if (!stale) {
      return {
        items: [],
        statusNote: target.workerOnline === false
          ? `${target.workerName || 'Worker'} is offline`
          : undefined,
      }
    }
    catalog = stale
  }

  const isDollar = match.prefix === '$'
  const ranked: Array<{ item: CompletionItem, score: number }> = []

  for (const cmd of catalog.commands) {
    if (!cmd.userInvocable)
      continue
    if (isDollar && !cmd.inlineText && !catalog.triggerPrefixes.includes('$'))
      continue
    if (isDollar && !cmd.inlineText)
      continue

    const displayName = isDollar
      ? (cmd.inlineText.trim() || `$${cmd.name}`)
      : (cmd.leadingText.trim() || `/${cmd.name}`)

    let bestScore: number
    let bestIndices: number[] | undefined
    if (match.query.length > 0) {
      const nameRank = fuzzyRank(match.query, cmd.name)
      const aliasRanks = cmd.aliases.map(a => fuzzyRank(match.query, a)).filter(Boolean)
      const descRank = cmd.description ? fuzzyRank(match.query, cmd.description) : null
      const topAlias = aliasRanks.sort((a, b) => b!.score - a!.score)[0] ?? null

      if (nameRank) {
        bestScore = nameRank.score + 500
        bestIndices = nameRank.indices
      }
      else if (topAlias) {
        bestScore = topAlias.score + 300
      }
      else if (descRank) {
        bestScore = descRank.score
      }
      else {
        continue
      }
    }
    else {
      // Empty query: sort built-in/LeapMux commands predictably, then project/user skills.
      bestScore = cmd.source === AgentCommandSource.LEAPMUX
        ? 400
        : cmd.source === AgentCommandSource.PROJECT
          ? 300
          : cmd.source === AgentCommandSource.BUILTIN
            ? 200
            : 100
    }

    const trustRequired = cmd.availability === AgentCommandAvailability.TRUST_REQUIRED
    const insertText = isDollar
      ? (cmd.inlineText.endsWith(' ') ? cmd.inlineText : `${cmd.inlineText} `)
      : (cmd.leadingText ? (cmd.leadingText.endsWith(' ') ? cmd.leadingText : `${cmd.leadingText} `) : `/${cmd.name} `)

    ranked.push({
      score: bestScore,
      item: {
        id: `skill:${match.prefix}:${cmd.name}`,
        trigger: 'skill',
        label: displayName,
        detail: cmd.description || undefined,
        badge: sourceBadgeOf(cmd),
        iconKind: 'skill',
        insertText,
        argumentHint: cmd.argumentHint || undefined,
        disabled: trustRequired,
        disabledReason: trustRequired
          ? 'Trust this project directory before running this project skill.'
          : undefined,
        command: cmd,
        score: bestScore,
        matchIndices: bestIndices,
      },
    })
  }

  ranked.sort((a, b) => b.score - a.score || a.item.label.localeCompare(b.item.label))

  let statusNote: string | undefined
  if (target.workerOnline === false)
    statusNote = `${target.workerName || 'Worker'} is offline`
  else if (catalog.origin === AgentCommandOrigin.PREDICTED)
    statusNote = 'More skills may appear after launch'

  return {
    items: ranked.map(r => r.item),
    origin: catalog.origin,
    statusNote,
  }
}
