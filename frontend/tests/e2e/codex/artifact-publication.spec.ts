import { codexTest } from '../codex-fixtures'
import { exerciseArtifactPublication } from '../helpers/artifactPublication'
import { applyPermissionPreset, expectSettingsOptionChosen, waitForSettingsHydrated } from '../helpers/ui'
import { codexExecContext } from './scenarios'

codexTest('publishes, retries, revises, and reads artifacts through the scoped CLI', async ({ native }) => {
  await waitForSettingsHydrated(native.page, 'permissionMode')
  await applyPermissionPreset(native.page, 'bypass')
  await expectSettingsOptionChosen(native.page, 'permission_profile-:danger-full-access')
  await exerciseArtifactPublication(codexExecContext(native))
})
