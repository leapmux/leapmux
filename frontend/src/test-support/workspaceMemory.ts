import type { WorkspaceMemory } from '~/components/memory/workspaceMemory'
import { vi } from 'vitest'

/** The memory of a workspace, for the tests of the dialog that deletes it. Without a change, it holds nothing. */
export function workspaceMemory(parts: Partial<WorkspaceMemory> = {}) {
  return {
    entries: () => 0,
    hasInstructions: () => false,
    repositories: () => [],
    block: () => undefined,
    move: vi.fn<WorkspaceMemory['move']>(async () => undefined),
    ...parts,
  }
}
