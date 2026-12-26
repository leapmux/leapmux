import type { MemoryLevel } from '~/generated/proto/leapmux/v1/memory_pb'
import { create } from '@bufbuild/protobuf'
import { MemoryLevelSchema } from '~/generated/proto/leapmux/v1/memory_pb'

export type LevelKind = 'user' | 'repository' | 'workspace' | 'role'

/** The identity of a level as one text, such as "repository:github.com/acme/app". */
export type LevelKey = `${LevelKind}:${string}`

export const USER_LEVEL: LevelKey = 'user:'

export function levelKey(kind: LevelKind, id: string): LevelKey {
  return `${kind}:${id}`
}

export function levelParts(key: LevelKey): { kind: LevelKind, id: string } {
  const at = key.indexOf(':')
  return { kind: key.slice(0, at) as LevelKind, id: key.slice(at + 1) }
}

/** The key of a level of a Worker, or undefined for one that this version does not know. */
export function keyOfLevel(level: MemoryLevel | undefined): LevelKey | undefined {
  switch (level?.level.case) {
    case 'user':
      return USER_LEVEL
    case 'repositoryKey':
      return levelKey('repository', level.level.value)
    case 'workspaceId':
      return levelKey('workspace', level.level.value)
    case 'roleId':
      return levelKey('role', level.level.value)
    default:
      return undefined
  }
}

/** The level that a key identifies, for a request. */
export function levelOfKey(key: LevelKey): MemoryLevel {
  const { kind, id: value } = levelParts(key)
  switch (kind) {
    case 'user':
      return create(MemoryLevelSchema, { level: { case: 'user', value: {} } })
    case 'repository':
      return create(MemoryLevelSchema, { level: { case: 'repositoryKey', value } })
    case 'workspace':
      return create(MemoryLevelSchema, { level: { case: 'workspaceId', value } })
    case 'role':
      return create(MemoryLevelSchema, { level: { case: 'roleId', value } })
  }
}
