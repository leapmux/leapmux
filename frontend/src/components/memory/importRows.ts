import type { LevelKey } from './levelKeys'
import type { MemoryNames } from './memoryNames'
import type { ImportableMemory, MemoryLevel } from '~/generated/proto/leapmux/v1/memory_pb'
import type { ImportSelection } from '~/stores/memory.store'
import { create } from '@bufbuild/protobuf'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { MemoryImportState, MemoryLevelSchema } from '~/generated/proto/leapmux/v1/memory_pb'
import { basename } from '~/lib/paths'
import { utf8ByteLength } from '~/lib/validate'
import { keyOfLevel, levelKey, levelOfKey, levelParts } from './levelKeys'

/** A level that an import can choose. A repository without an ID has only its folder until its first entry. */
export type ImportLevel = LevelKey | `path:${string}`

/** What the user decided about one item. */
export interface ImportChoice {
  selected: boolean
  level: ImportLevel | undefined
  /** The text that the user wrote in the place of the one of the program. */
  text: string | undefined
  /** The user looked at both texts of an entry that changed on both sides. */
  compared: boolean
}

/** Items that stand together: the notes of one folder, or the items of one level of a file. */
export interface ImportGroup {
  key: string
  name: string
  /** What stands beside the name in the place of the number of the selected items. */
  about: string | undefined
  items: readonly ImportableMemory[]
}

const { NEW, SAVED, CHANGED, BOTH_CHANGED, DELETED, SECRET, TOO_LONG, UNREADABLE, INCOMPLETE } = MemoryImportState

export function importLevelOf(level: MemoryLevel | undefined): ImportLevel | undefined {
  return level?.level.case === 'repositoryPath'
    ? `path:${level.level.value}`
    : keyOfLevel(level)
}

function protoLevelOf(level: ImportLevel): MemoryLevel {
  return level.startsWith('path:')
    ? create(MemoryLevelSchema, { level: { case: 'repositoryPath', value: level.slice('path:'.length) } })
    : levelOfKey(level as LevelKey)
}

/** The size of the longest paragraph, which an import never cuts. */
export function longestParagraph(text: string): number {
  return Math.max(...text.split(/\n\s*\n/).map(paragraph => utf8ByteLength(paragraph.trim())))
}

/** Whether an item makes an entry. A file also has instructions, roles, and links. */
export function isEntry(item: ImportableMemory): boolean {
  return item.other.case === undefined
}

/** Whether the user can import an item, with the text that the user wrote for it. */
export function isUsable(item: ImportableMemory, choice: ImportChoice | undefined): boolean {
  switch (item.state) {
    case NEW:
    case CHANGED:
    case BOTH_CHANGED:
    case DELETED:
    case INCOMPLETE:
      return true
    case TOO_LONG:
      return choice?.text !== undefined && choice.text.trim() !== '' && longestParagraph(choice.text) <= MEMORY_LIMITS.entryTextMaxBytes
    default:
      return false
  }
}

/** Whether the user chooses the level of an item. An entry that exists keeps its own one, and most items of a file have one. */
export function choosesLevel(item: ImportableMemory, fromFile: boolean): boolean {
  if (item.other.case === 'role' || item.other.case === 'repositoryGroup')
    return false
  return fromFile
    ? item.suggestedLevel === undefined
    : item.state === NEW || item.state === DELETED || item.state === TOO_LONG
}

/** How many entries an item adds to its level. */
export function addedEntries(item: ImportableMemory): number {
  if (!isEntry(item))
    return 0
  switch (item.state) {
    case NEW:
    case DELETED:
    case TOO_LONG:
      return Math.max(item.parts, 1)
    case INCOMPLETE:
      return item.parts - item.entryIds.length
    default:
      return 0
  }
}

/** The number of entries that an item is, for the button and for "12 of 40 entries are saved". */
export function entriesOf(item: ImportableMemory): number {
  return Math.max(item.parts, 1)
}

/** What the list says about the state of an item. Nothing for a new one. */
export function stateText(item: ImportableMemory, fromFile: boolean): { text: string, kind: 'secondary' | 'warning' | 'danger' } | undefined {
  switch (item.state) {
    case SAVED:
      return { text: 'Saved already', kind: 'secondary' }
    case CHANGED:
      return { text: 'Changed since the last import', kind: 'warning' }
    case BOTH_CHANGED:
      return fromFile
        ? { text: 'Changed since the export', kind: 'warning' }
        : { text: 'Both changed', kind: 'warning' }
    case DELETED:
      return { text: 'Deleted before', kind: 'secondary' }
    case SECRET:
      return { text: 'Contains a secret', kind: 'danger' }
    case TOO_LONG:
      return { text: 'Too long', kind: 'warning' }
    case UNREADABLE:
      return { text: 'Cannot be read', kind: 'warning' }
    case INCOMPLETE:
      return { text: `${item.parts - item.entryIds.length} of ${item.parts} parts are missing`, kind: 'warning' }
    default:
      return item.parts > 1
        ? { text: `${item.parts} entries`, kind: 'secondary' }
        : undefined
  }
}

/** What the user can import at once. Of a program, nothing is selected at the start, because an agent reads only a part. */
export function startChoices(items: readonly ImportableMemory[], fromFile: boolean): Map<string, ImportChoice> {
  return new Map(items.map((item) => {
    const level = importLevelOf(item.suggestedLevel)
    return [item.itemId, {
      selected: fromFile && item.state === NEW && (level !== undefined || !choosesLevel(item, fromFile)),
      level,
      text: undefined,
      compared: false,
    }]
  }))
}

export function selectionOf(item: ImportableMemory, choice: ImportChoice): ImportSelection {
  return {
    itemId: item.itemId,
    itemSha256: item.itemSha256,
    ...choice.level !== undefined && { level: protoLevelOf(choice.level) },
    ...choice.text !== undefined && choice.text !== item.text && { text: choice.text },
  }
}

/** The groups of the list, in the order of the source. `first` is the repository that the user came from. */
export function groupsOf(items: readonly ImportableMemory[], opts: {
  fromFile: boolean
  names: Pick<MemoryNames, 'nameOf'>
  /** A folder as the user knows it, such as "~/notes". */
  folderName: (folder: string) => string
  first?: string | undefined
}): ImportGroup[] {
  const groups = new Map<string, ImportGroup & { items: ImportableMemory[] }>()
  const place = (item: ImportableMemory): Omit<ImportGroup, 'items'> => {
    if (item.other.case === 'role')
      return { key: 'roles', name: 'Roles', about: undefined }
    if (item.other.case === 'repositoryGroup')
      return { key: 'links', name: 'Linked repositories', about: undefined }
    if (item.repositoryKey) {
      const key = levelKey('repository', item.repositoryKey)
      return { key, name: opts.names.nameOf(key), about: undefined }
    }
    if (opts.fromFile) {
      const key = keyOfLevel(item.suggestedLevel)
      if (key)
        return { key, name: opts.names.nameOf(key), about: undefined }
      const gone = keyOfLevel(item.goneLevel?.level)
      return gone
        ? { key: gone, name: item.goneLevel!.name || opts.names.nameOf(gone), about: `this ${levelParts(gone).kind} does not exist any more` }
        : { key: 'none', name: 'Without a level', about: undefined }
    }
    if (item.suggestedLevel?.level.case === 'repositoryPath')
      return { key: `path:${item.folder}`, name: basename(item.folder) || item.folder, about: undefined }
    return item.folder
      ? { key: `folder:${item.folder}`, name: opts.folderName(item.folder), about: 'no repository' }
      : { key: 'none', name: 'Without a folder', about: undefined }
  }
  for (const item of items) {
    const at = place(item)
    const group = groups.get(at.key)
    if (group)
      group.items.push(item)
    else
      groups.set(at.key, { ...at, items: [item] })
  }
  const first = opts.first && groups.get(levelKey('repository', opts.first))
  return first
    ? [first, ...[...groups.values()].filter(group => group !== first)]
    : [...groups.values()]
}
