import { beforeEach, describe, expect, it } from 'vitest'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { useTestStorage } from '~/test-support/persistentStorage'
import { TEST_ACCOUNT } from '~/test-support/testAccount'
import { loadEntityDataset } from '../unicodeLoader'
import {
  resolveCharacterCompletions,
  resolveExactVisibleEntitySync,
} from './characterSource'

useTestStorage()

describe('characterSource', () => {
  beforeEach(() => {
    setStorageAccountForTests(TEST_ACCOUNT)
  })

  it('auto-replaces visible entities (&middot; -> ·) and blocks invisible/BiDi entities (&nbsp;, &rlm;, &zwj;)', async () => {
    await loadEntityDataset()
    expect(resolveExactVisibleEntitySync('middot')).toBe('·')
    expect(resolveExactVisibleEntitySync('nbsp')).toBeNull()
    expect(resolveExactVisibleEntitySync('rlm')).toBeNull()
    expect(resolveExactVisibleEntitySync('zwj')).toBeNull()
  })

  it.each([['Tab', '\\t'], ['NewLine', '\\n']])('shows a visible preview for &%s; and requires explicit selection', async (query, glyph) => {
    const { items } = await resolveCharacterCompletions({ trigger: 'character', prefix: '&', query, from: 0, to: query.length + 1 })
    expect(resolveExactVisibleEntitySync(query)).toBeNull()
    expect(items.find(item => item.label === `&${query};`)).toMatchObject({ glyph, badge: 'Invisible' })
  })

  it('keeps the same Unicode matches when extending, shortening or replacing a query', async () => {
    const lookup = async (query: string, signal?: AbortSignal) =>
      (await resolveCharacterCompletions({ trigger: 'character', prefix: '&', query, from: 0, to: query.length + 1 }, signal)).items
    const cold = await lookup('interrobang')
    expect(cold.some(item => item.insertText === '‽')).toBe(true)
    const shorter = await lookup('interrob')
    expect(await lookup('interrobang')).toEqual(cold)
    expect(await lookup('interrob')).toEqual(shorter)
    expect(await lookup('interrobang', AbortSignal.abort())).toEqual([])
    expect((await lookup('snowman')).some(item => item.insertText === '☃')).toBe(true)
  })

  it('finds algorithmic names and marks direct nonbreaking spaces as invisible', async () => {
    const lookup = (query: string) => resolveCharacterCompletions({ trigger: 'character', prefix: '&', query, from: 0, to: query.length + 1 })
    expect.soft((await lookup('IDEOGRAPH-4E00')).items.some(i => i.insertText === '一')).toBe(true)
    expect((await lookup('U+00A0')).items[0]?.badge).toBe('Invisible')
  })

  it('resolves direct &U+XXXX / &#xXXXX codepoints, flags invisibleOrBidi items, and falls back to Tier-2 DerivedName for descriptive queries', async () => {
    const cpRes = await resolveCharacterCompletions({
      trigger: 'character',
      prefix: '&',
      query: 'U+2192',
      from: 0,
      to: 7,
    })
    expect(cpRes.items[0]?.insertText).toBe('→')
    expect(cpRes.items[0]?.invisibleOrBidi).toBe(false)

    const hexRes = await resolveCharacterCompletions({
      trigger: 'character',
      prefix: '&',
      query: '#x2192',
      from: 0,
      to: 7,
    })
    expect(hexRes.items[0]?.insertText).toBe('→')
    expect(hexRes.items[0]?.invisibleOrBidi).toBe(false)

    const nbspRes = await resolveCharacterCompletions({
      trigger: 'character',
      prefix: '&',
      query: 'nbsp',
      from: 0,
      to: 5,
    })
    const nbspItem = nbspRes.items.find(item => item.label === '&nbsp;')
    expect(nbspItem?.invisibleOrBidi).toBe(true)
    expect(nbspItem?.badge).toBe('Invisible')

    const zwspRes = await resolveCharacterCompletions({
      trigger: 'character',
      prefix: '&',
      query: '#x200B',
      from: 0,
      to: 7,
    })
    expect(zwspRes.items[0]?.invisibleOrBidi).toBe(true)

    const middotRes = await resolveCharacterCompletions({
      trigger: 'character',
      prefix: '&',
      query: 'middot',
      from: 0,
      to: 7,
    })
    const middotItem = middotRes.items.find(item => item.label === '&middot;')
    expect(middotItem?.invisibleOrBidi).toBe(false)

    const tier2Res = await resolveCharacterCompletions({
      trigger: 'character',
      prefix: '&',
      query: 'INTERROBANG',
      from: 0,
      to: 12,
    })
    expect(tier2Res.items.some(i => i.insertText === '‽')).toBe(true)
  })
})
