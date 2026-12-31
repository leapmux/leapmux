import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { describe, expect, it } from 'bun:test'
import {
  buildEmojiDataset,
  DEFAULT_ALIASES_PATH,
  DEFAULT_DERIVED_NAME_PATH,
  DEFAULT_EMOJIBASE_DIR,
  generateUnicodeData,
  loadDerivedNames,
} from './generate-unicode-data.mjs'

describe('generate-unicode-data', () => {
  it('generates deterministic emoji, entity, and Unicode name chunks with expected aliases and code points', async () => {
    const dirA = mkdtempSync(join(tmpdir(), 'unicode-gen-a-'))
    const dirB = mkdtempSync(join(tmpdir(), 'unicode-gen-b-'))
    try {
      const statsA = await generateUnicodeData({ outDir: dirA })
      const statsB = await generateUnicodeData({ outDir: dirB })
      expect(statsA).toEqual(statsB)
      expect(statsA.emojiCount).toBeGreaterThan(1900)
      expect(statsA.entityCount).toBeGreaterThan(2100)
      expect(statsA.unicodeNameCount).toBeGreaterThan(45000)

      for (const file of ['emojiData.ts', 'entityData.ts', 'unicodeNamesData.ts']) {
        expect(readFileSync(join(dirA, file), 'utf8')).toBe(readFileSync(join(dirB, file), 'utf8'))
      }

      const emojiMod = await import(join(dirA, 'emojiData.ts'))
      const emoji = code => emojiMod.EMOJI_DATA[emojiMod.EMOJI_BY_SHORTCODE[code]]
      expect(emoji('slight_smile').e).toBe('🙂')
      expect(emoji('upside_down').e).toBe('🙃')
      expect(emoji('nerd').e).toBe('🤓')
      expect(emoji('clown').e).toBe('🤡')
      expect(emoji('rolling_eyes').e).toBe('🙄')
      expect(emoji('skull_crossbones').e).toBe('☠️')
      expect(emoji('laugh').e).toBe('😆')
      expect(emoji('joy').e).toBe('😂')

      const entityMod = await import(join(dirA, 'entityData.ts'))
      const middot = entityMod.ENTITY_DATA[entityMod.ENTITY_BY_NAME.middot]
      expect(middot.c).toBe('·')
      expect(middot.u).toBe('MIDDLE DOT')

      const nbsp = entityMod.ENTITY_DATA[entityMod.ENTITY_BY_NAME.nbsp]
      expect(nbsp.c).toBe('\u00A0')

      const rlm = entityMod.ENTITY_DATA[entityMod.ENTITY_BY_NAME.rlm]
      expect(rlm.cp).toBe(0x200F)

      const zwj = entityMod.ENTITY_DATA[entityMod.ENTITY_BY_NAME.zwj]
      expect(zwj.cp).toBe(0x200D)

      const cmd = entityMod.ENTITY_DATA[entityMod.ENTITY_BY_NAME.cmd]
      expect(cmd.c).toBe('⌘')
    }
    finally {
      rmSync(dirA, { recursive: true, force: true })
      rmSync(dirB, { recursive: true, force: true })
    }
  })

  it('preserves source priority for displayed aliases and collisions across emoji', () => {
    const aliases = JSON.parse(readFileSync(DEFAULT_ALIASES_PATH, 'utf8'))
    const { records, byShortcode } = buildEmojiDataset(DEFAULT_EMOJIBASE_DIR, aliases)
    const emoji = code => records[byShortcode[code]]
    expect(emoji('laugh').s[0]).toBe('laugh')
    expect(emoji('+1').s).toEqual(['+1', 'thumbsup', 'thumbup', 'thumbs_up'])
    expect(emoji('hugs').s).toEqual(['hugs', 'hugging_face', 'hugging', 'smiling_face_with_open_hands'])
    // GitHub owns pouting_face and Slack owns medal. JoyPixels assigns each to a different glyph.
    expect(emoji('pouting_face').e).toBe('🙎')
    expect(emoji('medal').e).toBe('🎖️')
    expect(emoji('dog').e).toBe('🐶')
    expect(emoji('camel').e).toBe('🐫')
    const codes = records.flatMap(record => record.s)
    expect(codes.length).toBe(Object.keys(byShortcode).length)
    expect(records.every((record, index) => record.s.length > 0 && record.s.every(code => byShortcode[code] === index))).toBe(true)
  })

  it('rejects invalid gzip data and loads algorithmic name ranges', () => {
    const dir = mkdtempSync(join(tmpdir(), 'unicode-gen-tamper-'))
    try {
      const badFile = join(dir, 'DerivedName-16.0.0.txt.gz')
      writeFileSync(badFile, 'tampered')
      expect(() => loadDerivedNames(badFile)).toThrow()
      expect(loadDerivedNames().ranges).toContainEqual([0x4E00, 0x9FFF, 'CJK UNIFIED IDEOGRAPH-'])
      // Real file succeeds.
      expect(loadDerivedNames(DEFAULT_DERIVED_NAME_PATH).entries.length).toBeGreaterThan(45000)
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })
})
