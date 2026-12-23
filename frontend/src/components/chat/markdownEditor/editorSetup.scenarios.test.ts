import { describe, expect, it } from 'vitest'
import { makeComposer } from '~/test-support/composerEditor'
import { COMPOSER_SCENARIOS } from '~/test-support/composerScenarios'

/**
 * The composer with all of its plugins and rules, driven by the scenarios that the browser
 * also runs. A key goes to the plugins and the keymaps only, so a scenario whose key the
 * browser handles runs in tests/e2e/markdown-editor-typing.spec.ts alone.
 */

describe.each(Object.entries(COMPOSER_SCENARIOS))('composer: %s', (_group, scenarios) => {
  it.each(scenarios.filter(scenario => !scenario.browser).map(scenario => [scenario.keys, scenario] as const))('handles %s', async (_keys, scenario) => {
    const composer = await makeComposer()
    composer.enter(scenario.keys)
    expect(composer.outline()).toBe(scenario.outline)
    expect(composer.sent()).toBe(scenario.sent)
  })
})
