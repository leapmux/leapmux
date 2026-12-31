import type { EmojiRecord } from '~/generated/unicode/emojiData'
import type { EntityRecord } from '~/generated/unicode/entityData'
import type { UnicodeNameRecord } from '~/generated/unicode/unicodeNamesData'

export interface EmojiDataset {
  readonly records: readonly EmojiRecord[]
  readonly byShortcode: Readonly<Record<string, number>>
}

export interface EntityDataset {
  readonly records: readonly EntityRecord[]
  readonly byName: Readonly<Record<string, number>>
}

export interface UnicodeNamesDataset {
  readonly entries: readonly UnicodeNameRecord[]
  readonly ranges: readonly (readonly [number, number, string])[]
}

export interface CharacterDataset {
  readonly entities: EntityDataset
  readonly names: UnicodeNamesDataset
  readonly byCodepoint: ReadonlyMap<number, string>
  readonly primaryEntity: ReadonlyMap<string, string>
}

export interface UnicodeChunkLoaders {
  emoji: () => Promise<EmojiDataset>
  entity: () => Promise<EntityDataset>
  unicodeNames: () => Promise<UnicodeNamesDataset>
}

const defaultLoaders: UnicodeChunkLoaders = {
  emoji: async () => {
    const mod = await import('~/generated/unicode/emojiData')
    return { records: mod.EMOJI_DATA, byShortcode: mod.EMOJI_BY_SHORTCODE }
  },
  entity: async () => {
    const mod = await import('~/generated/unicode/entityData')
    return { records: mod.ENTITY_DATA, byName: mod.ENTITY_BY_NAME }
  },
  unicodeNames: async () => {
    const mod = await import('~/generated/unicode/unicodeNamesData')
    return { entries: mod.UNICODE_NAMES_DATA, ranges: mod.UNICODE_NAME_RANGES }
  },
}

let loaders: UnicodeChunkLoaders = defaultLoaders

function createDatasetLoader<T>(read: () => Promise<T>) {
  let pending: Promise<T> | undefined
  let loaded: T | undefined
  return {
    peek: () => loaded,
    load: () => {
      if (pending)
        return pending
      const request = read().then((data) => {
        if (pending === request)
          loaded = data
        return data
      }, (err: unknown) => {
        if (pending === request)
          pending = undefined
        throw err
      })
      pending = request
      return request
    },
    reset: () => {
      pending = undefined
      loaded = undefined
    },
  }
}

const emoji = createDatasetLoader(() => loaders.emoji())
const entity = createDatasetLoader(() => loaders.entity())
const namesLoader = createDatasetLoader(() => loaders.unicodeNames())

// Prefer readable long arrow names over abbreviations such as xrarr.
// For other synonyms prefer the short form, then lowercase on a tie.
function entityPriority(name: string) {
  if (/^Long.*Arrow$/.test(name))
    return 0
  return 2 * name.length + (name === name.toLowerCase() ? 0 : 1)
}

// Only the visual picker needs reverse lookup for an arbitrary glyph.
const characters = createDatasetLoader<CharacterDataset>(async () => {
  const [entities, names] = await Promise.all([entity.load(), namesLoader.load()])
  const primaryEntity = new Map<string, string>()
  for (const { c, n } of entities.records) {
    const current = primaryEntity.get(c)
    if (!current || entityPriority(n) < entityPriority(current))
      primaryEntity.set(c, n)
  }
  return { entities, names, byCodepoint: new Map(names.entries), primaryEntity }
})

export const loadCharacterDataset = characters.load
export const loadEmojiDataset = emoji.load
export const loadEntityDataset = entity.load
export const loadUnicodeNamesDataset = namesLoader.load
export const peekEmojiDataset = emoji.peek
export const peekEntityDataset = entity.peek

export function setUnicodeChunkLoadersForTests(next: Partial<UnicodeChunkLoaders> = {}): void {
  loaders = { ...defaultLoaders, ...next }
  emoji.reset()
  entity.reset()
  namesLoader.reset()
  characters.reset()
}
