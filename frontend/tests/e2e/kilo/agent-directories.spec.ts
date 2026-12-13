import { expect } from '@playwright/test'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { setWorkingDir, tabById, visibleLauncher } from '../helpers/ui'
import { kiloTest } from '../kilo-fixtures'

kiloTest('refuses additional directories before creating a native session', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'fresh')
})

kiloTest('disables additional directories for a history fork and enables them for settings only', async ({ native, page }) => {
  const source = await currentNativeAgent(native)
  expect(source.supportsFork).toBe(true)
  await tabById(page, source.id).click({ button: 'right' })
  await page.getByRole('menuitem', { name: 'Fork agent…' }).click()
  const launcher = visibleLauncher(page)
  const folders = launcher.getByRole('button', { name: 'Add folder' })
  const history = launcher.getByRole('radio', { name: 'Conversation history' })
  await expect(history).toBeEnabled()
  await history.click()
  await setWorkingDir(page, source.workingDir)
  await expect(folders).toBeDisabled()
  await launcher.getByRole('radio', { name: 'Settings only' }).click()
  await setWorkingDir(page, source.workingDir)
  await expect(folders).toBeEnabled()
  await launcher.getByRole('button', { name: 'Cancel', exact: true }).click()
})

kiloTest('refuses additional directories before restoring a saved native session', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'resume')
})
