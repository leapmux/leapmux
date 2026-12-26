import type { MemoryNames } from './memoryNames'
import type { EntryChange, MemoryStore } from '~/stores/memory.store'
import { formatErrorMessage } from '~/lib/errors'
import { isUnconfirmed } from '~/stores/memory.store'
import { keyOfLevel, levelKey, levelOfKey } from './levelKeys'
import { blockOf } from './memoryNotice'
import { noAnswerText, stoppedChange } from './useMemoryWriter'

/** What ends with a workspace, and where its entries can go before that. */
export interface WorkspaceMemory {
  /** The number of its entries. */
  entries: () => number
  hasInstructions: () => boolean
  /** The repositories that its tabs and its pins work in, each one once. */
  repositories: () => readonly { key: string, name: string }[]
  /** Why no entry can move now. */
  block: () => string | undefined
  /** Move every entry to a repository. It resolves with the reason when an entry can still be in the workspace. */
  move: (repositoryKey: string) => Promise<string | undefined>
}

/** Read the memory of one workspace. `repositoryKeys` can have a key more than once. It holds no memo, because a click makes it. */
export function createWorkspaceMemory(store: MemoryStore, names: MemoryNames, workspaceId: string, repositoryKeys: () => readonly string[]): WorkspaceMemory {
  const level = levelKey('workspace', workspaceId)
  const entries = () => store.entries().filter(({ entry }) => keyOfLevel(entry?.level) === level)
  return {
    entries: () => entries().length,
    hasInstructions: () => store.instructions().some(({ instructions }) => keyOfLevel(instructions?.level) === level && instructions!.text !== ''),
    repositories: () => {
      const keys = new Set<string>()
      for (const key of repositoryKeys()) {
        // Agents in a linked repository read the entries of both, so one of them is enough.
        if (key && !names.linkedWith(key).some(other => keys.has(other)))
          keys.add(key)
      }
      return [...keys].map(key => ({ key, name: names.nameOf(levelKey('repository', key)) })).sort((a, b) => a.name.localeCompare(b.name))
    },
    block: () => blockOf(store.status()),
    move: async (repositoryKey) => {
      const to = levelOfKey(levelKey('repository', repositoryKey))
      try {
        // Each try moves what is still there, so it needs a change of its own: the ID of an earlier one would stand for
        // the entries that the earlier one had.
        const changes = entries().map(({ entryId }): EntryChange => ({ entryId, change: { case: 'moveTo', value: to } }))
        const result = await store.changeEntries(changes)
        const stopped = stoppedChange(changes, result, count => `LeapMux moved ${count}.`)
        if (!stopped)
          return undefined
        return [
          ...(stopped.done
            ? [stopped.done, stopped.reason]
            : ['Somebody changed the memory of this workspace meanwhile.']),
          ...(result.conflict ? ['Try again.'] : []),
        ].join(' ')
      }
      catch (err) {
        return isUnconfirmed(err)
          ? `${noAnswerText(err, 'the move')} Try again.`
          : formatErrorMessage(err)
      }
    },
  }
}
