import { describe, expect, it } from 'vitest'
import { makeComposer } from '~/test-support/composerEditor'
import { COMPOSER_SCENARIOS, FORMATS } from '~/test-support/composerScenarios'

/**
 * The composer with all of its plugins and rules, driven by the scenarios that the browser
 * also runs. A key goes to the plugins and the keymaps only, so a scenario whose key the
 * browser handles runs in tests/e2e/markdown-editor-typing.spec.ts alone.
 */

/** An outline without the spaces and lines at the end of a block, which a draft does not keep. */
const withoutEnds = (outline: string) => outline.replace(/[ ↵]+(?=\))/g, '').replace(/(?:\|p\(\))+$/, '')

describe.each(Object.entries(COMPOSER_SCENARIOS))('composer: %s', (_group, scenarios) => {
  it.each(scenarios.filter(scenario => !scenario.browser).map(scenario => [scenario.keys, scenario] as const))('handles %s', async (_keys, scenario) => {
    const composer = await makeComposer()
    composer.enter(scenario.keys)
    expect(composer.outline()).toBe(scenario.outline)
    expect(composer.sent()).toBe(scenario.sent)
    const restored = await makeComposer(composer.draft())
    expect(withoutEnds(restored.outline())).toBe(withoutEnds(scenario.outline))
  })
})

describe('composer: a loaded text', () => {
  it.each(FORMATS.map(({ sent, outline }) => [sent, outline]))('reads %s as the chat does', async (sent, outline) => {
    const composer = await makeComposer(sent)
    expect(composer.outline()).toBe(outline)
    expect(composer.sent()).toBe(sent)
  })

  it.each([
    '**굵게(bold)**은 좋다',
    '**"인용"**이라고',
    '이것은**(중요)**합니다',
    '~~취소(x)~~는',
    '이것은~~(취소)~~합니다',
    '日本**太字（ふとじ）**です',
  ])('saves a draft of %s without character references', async (markdown) => {
    const composer = await makeComposer(markdown)
    expect(composer.draft()).toBe(markdown)
  })

  it.each([
    '3~5분, 약 10~15분 걸린다',
    '-v ~/a:~/b',
    '~word~ x',
  ])('takes a single tilde for a character in %s', async (text) => {
    const composer = await makeComposer(text)
    expect(composer.outline()).toBe(`p(${text})`)
    expect(composer.sent()).toBe(text)
  })

  it('keeps the signs of an italic text beside a letter', async () => {
    const composer = await makeComposer('*강조(x)*는 _강조_ 다')
    expect(composer.outline()).toBe('p(i(강조(x))는 i(강조) 다)')
    expect(composer.sent()).toBe('*강조(x)*는 _강조_ 다')
  })
})
