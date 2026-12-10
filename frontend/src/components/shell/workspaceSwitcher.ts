import { KEY_WORKSPACE_MRU, localStorageGet, localStorageRemove, localStorageSet } from '~/lib/browserStorage'

export const MAX_WORKSPACE_MRU = 100

export interface CreateWorkspaceSwitcherOpts {
  setActiveWorkspaceId: (next: string | null) => void
}

function sanitizeWorkspaceMru(raw: unknown): string[] {
  if (!Array.isArray(raw))
    return []
  const seen = new Set<string>()
  const out: string[] = []
  for (const item of raw) {
    if (typeof item !== 'string' || item.length === 0 || seen.has(item))
      continue
    seen.add(item)
    out.push(item)
    if (out.length >= MAX_WORKSPACE_MRU)
      break
  }
  return out
}

function sameStringArray(raw: unknown, next: readonly string[]): boolean {
  return Array.isArray(raw)
    && raw.length === next.length
    && raw.every((item, index) => item === next[index])
}

/** Read the persisted workspace MRU list (most recent first, sanitized and capped). */
export function readWorkspaceMru(): string[] {
  return sanitizeWorkspaceMru(localStorageGet<unknown>(KEY_WORKSPACE_MRU))
}

/** Move `workspaceId` to the head of the persisted workspace MRU list. */
export function touchWorkspaceMru(workspaceId: string): void {
  if (!workspaceId)
    return
  const raw = localStorageGet<unknown>(KEY_WORKSPACE_MRU)
  const current = sanitizeWorkspaceMru(raw)
  const next = [
    workspaceId,
    ...current.filter(id => id !== workspaceId),
  ].slice(0, MAX_WORKSPACE_MRU)
  if (sameStringArray(raw, next))
    return
  localStorageSet(KEY_WORKSPACE_MRU, next)
}

/** Remove `workspaceIds` from the persisted workspace MRU list. */
export function removeWorkspaceFromMru(workspaceIds: readonly string[]): void {
  if (workspaceIds.length === 0)
    return
  const raw = localStorageGet<unknown>(KEY_WORKSPACE_MRU)
  if (raw === undefined)
    return
  const doomed = new Set(workspaceIds)
  const next = sanitizeWorkspaceMru(raw).filter(id => !doomed.has(id))
  if (sameStringArray(raw, next))
    return
  if (next.length === 0)
    localStorageRemove(KEY_WORKSPACE_MRU)
  else
    localStorageSet(KEY_WORKSPACE_MRU, next)
}

/** Retain only workspace IDs present in `liveWorkspaceIds` in the persisted MRU list. */
export function pruneWorkspaceMru(liveWorkspaceIds: ReadonlySet<string>): void {
  const raw = localStorageGet<unknown>(KEY_WORKSPACE_MRU)
  if (raw === undefined)
    return
  const next = sanitizeWorkspaceMru(raw).filter(id => liveWorkspaceIds.has(id))
  if (sameStringArray(raw, next))
    return
  if (next.length === 0)
    localStorageRemove(KEY_WORKSPACE_MRU)
  else
    localStorageSet(KEY_WORKSPACE_MRU, next)
}

/**
 * Builds the one function allowed to change which workspace is active.
 *
 * It used to snapshot the outgoing workspace's whole tab + layout state into
 * the registry, in a strict order, because switching wiped the active store and
 * a late snapshot would capture the WRONG workspace's tabs. None of that
 * remains: every workspace's tabs are derived from the projection at all times,
 * so switching changes which slice the shell renders and nothing else.
 *
 * Terminal scrollback used to be flushed here too, because the outgoing
 * workspace's `TerminalView`s were about to unmount and dispose their xterm
 * instances. That capture now lives in `disposeTerminalInstance`, the teardown
 * chokepoint every disposal passes through — a switch is only ONE of the ways a
 * terminal's view goes away, and hanging the capture off this caller silently
 * lost the buffer for the others (a terminal tab moved to another workspace, a
 * floating window closed with a terminal in it).
 *
 * So what remains is two statements: flip the signal, then persist the new
 * selection into the workspace MRU list so a reload reopens here (and deleting
 * it later falls back in MRU order). Persisting after the flip rather than
 * before means a throwing write leaves the signal already correct for this
 * session and only loses the reload hint.
 *
 * The switcher used to take the user id and skip the write while it was empty,
 * because the key was templated by user. `browserStorage` now scopes every key
 * to the signed-in account, so there is no id to thread and no
 * not-signed-in-yet case to guard: the shell constructs this only inside
 * `AuthGuard`, where an account always exists.
 */
export function createWorkspaceSwitcher(opts: CreateWorkspaceSwitcherOpts): (next: string | null) => void {
  return (next: string | null) => {
    opts.setActiveWorkspaceId(next)

    if (next)
      touchWorkspaceMru(next)
    else
      localStorageRemove(KEY_WORKSPACE_MRU)
  }
}
