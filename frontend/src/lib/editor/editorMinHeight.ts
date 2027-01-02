import type { AsyncLocalKey } from '~/lib/browserStorage'
import { localStorageDrop, localStorageLoad, localStorageStore, PREFIX_EDITOR_MIN_HEIGHT } from '~/lib/browserStorage'

/** Build the storage key for a per-agent editor min-height override. */
export function editorMinHeightKey(agentId: string): AsyncLocalKey {
  return `${PREFIX_EDITOR_MIN_HEIGHT}${agentId}`
}

/** Drag limits apply to the text area. The browser supplies its one-line height in CSS pixels. */
export function clampEditorHeight(rawHeight: number, maxHeight: number, singleLine: number): number {
  return Math.max(singleLine, Math.min(maxHeight, rawHeight))
}

/** A stored override smaller than the current one-line height no longer enlarges the editor. */
export async function getStoredEditorMinHeight(agentId: string, singleLine: number): Promise<number | undefined> {
  const stored = await localStorageLoad<number>(editorMinHeightKey(agentId))
  if (stored !== undefined && Number.isFinite(stored) && stored > singleLine)
    return stored
  return undefined
}

/** A one-line draft can stay collapsed until the user clears it. Only larger overrides survive a reload. */
export function persistEditorMinHeight(agentId: string, value: number | undefined, singleLine: number): void {
  if (value !== undefined && value > singleLine)
    localStorageStore(editorMinHeightKey(agentId), value)
  else
    clearEditorMinHeight(agentId)
}

/** Unconditionally clear a per-agent override (used by the double-click reset). */
export function clearEditorMinHeight(agentId: string): void {
  localStorageDrop(editorMinHeightKey(agentId))
}
