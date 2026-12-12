import { chooseSettingsOption, expectSettingsOptionChosen, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { kimiTest } from '../kimi-fixtures'
import { expectKimiSwarmMode } from './scenarios'

kimiTest('runs native swarm members only while enabled and keeps the choice after reload', async ({ native }) => {
  const { page } = native
  await waitForNativeSettingsHydrated(page)
  for (const mode of ['on', 'off', 'on']) {
    await chooseSettingsOption(page, `swarmMode-${mode}`)
    await waitForSettingsIdle(page)
    await expectSettingsOptionChosen(page, `swarmMode-${mode}`)
    await expectKimiSwarmMode(native, mode === 'on')
    await page.reload()
    await waitForNativeSettingsHydrated(page)
    await expectSettingsOptionChosen(page, `swarmMode-${mode}`)
    await expectKimiSwarmMode(native, mode === 'on')
  }
})
