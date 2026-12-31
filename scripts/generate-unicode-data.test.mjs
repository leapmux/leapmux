import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { describe, expect, it } from 'bun:test'
import {
  DEFAULT_DERIVED_NAME_PATH,
  generateUnicodeData,
  loadDerivedNames,
} from './generate-unicode-data.mjs'

describe('generate-unicode-data', () => {
  it('generates deterministic emoji, entity, and Unicode name chunks with expected aliases and invisible flags', async () => {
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
      const laughIdx = emojiMod.EMOJI_BY_SHORTCODE.laugh
      const joyIdx = emojiMod.EMOJI_BY_SHORTCODE.joy
      expect(emojiMod.EMOJI_DATA[laughIdx].e).toBe('😆')
      expect(emojiMod.EMOJI_DATA[joyIdx].e).toBe('😂')

      const entityMod = await import(join(dirA, 'entityData.ts'))
      const middot = entityMod.ENTITY_DATA[entityMod.ENTITY_BY_NAME.middot]
      expect(middot.c).toBe('·')
      expect(middot.u).toBe('MIDDLE DOT')
      expect(middot.inv).toBeUndefined()

      const nbsp = entityMod.ENTITY_DATA[entityMod.ENTITY_BY_NAME.nbsp]
      expect(nbsp.c).toBe('\u00A0')
      expect(nbsp.inv).toBe(true)

      const rlm = entityMod.ENTITY_DATA[entityMod.ENTITY_BY_NAME.rlm]
      expect(rlm.inv).toBe(true)

      const zwj = entityMod.ENTITY_DATA[entityMod.ENTITY_BY_NAME.zwj]
      expect(zwj.inv).toBe(true)

      const cmd = entityMod.ENTITY_DATA[entityMod.ENTITY_BY_NAME.cmd]
      expect(cmd.c).toBe('⌘')
    }
    finally {
      rmSync(dirA, { recursive: true, force: true })
      rmSync(dirB, { recursive: true, force: true })
    }
  })

  it('rejects a tampered DerivedName-16.0.0.txt.gz via SHA-256 verification', () => {
    const dir = mkdtempSync(join(tmpdir(), 'unicode-gen-tamper-'))
    try {
      const badFile = join(dir, 'DerivedName-16.0.0.txt.gz')
      writeFileSync(badFile, 'tampered')
      expect(() => loadDerivedNames(badFile)).toThrow(/SHA-256 mismatch/)
      // Real file succeeds.
      expect(loadDerivedNames(DEFAULT_DERIVED_NAME_PATH).entries.length).toBeGreaterThan(45000)
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })
})
