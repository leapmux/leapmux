import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { newProviderWorkingDir } from '../helpers/providerWorkingDir'
import { expectSecretKeptNowhere, expectSecretSentAndRedacted, testSecret } from '../helpers/secretRequest'
import { answerControl, openWorkspace, sendMessage, waitForSettingsHydrated } from '../helpers/ui'
import { openProviderAgent } from '../helpers/workspace'
import { ohMyPiTest } from '../ohmypi-fixtures'
import { OH_MY_PI_AGENT } from './scenarios'

// An extension of Oh My Pi can ask for a secret: an input dialog with `secret: true`. LeapMux masks the field, sends
// the value to the extension once, and stores a placeholder in its place.
for (const scenario of [
  { title: 'sends a secret that an extension asks for, and shows it nowhere', cancel: false },
  { title: 'cancels the secret that an extension asks for', cancel: true },
] as const) {
  ohMyPiTest(scenario.title, async ({ authenticatedEmptyWorkspace, page, leapmuxServer }) => {
    const workingDir = newProviderWorkingDir(OH_MY_PI_AGENT, 'omp-native-secret-')
    const log = join(workingDir, 'native-secret-reply.json')
    const extensionDirectory = join(workingDir, '.omp', 'extensions')
    mkdirSync(extensionDirectory, { recursive: true })
    writeFileSync(join(extensionDirectory, 'e2e-secret.js'), `
import { writeFileSync } from 'node:fs'
export default function(pi) {
  pi.registerCommand('e2e-secret', {
    description: 'Open the isolated native secret probe.',
    handler: async (_args, ctx) => {
      const value = await ctx.ui.input('Native E2E secret request', 'Paste the key', { secret: true })
      writeFileSync(${JSON.stringify(log)}, JSON.stringify({ answered: value !== undefined, ...(value === undefined ? {} : { value }) }))
    },
  })
}
`)
    const secret = testSecret()
    await openProviderAgent(leapmuxServer, authenticatedEmptyWorkspace.workspaceId, OH_MY_PI_AGENT, { workingDir })
    await openWorkspace(page, authenticatedEmptyWorkspace.workspaceId)
    await waitForSettingsHydrated(page)
    await sendMessage(page, '/e2e-secret')

    const field = page.locator('[data-testid="dialog-secret"]:visible')
    await expect(field).toBeVisible()
    await expect(field).toHaveAttribute('type', 'password')
    await expect(field).toHaveAttribute('placeholder', 'Paste the key')
    await expect(field).toHaveAccessibleName('Native E2E secret request')
    expect(existsSync(log)).toBe(false)
    // The cancel types the secret first, so the proof below also covers a secret that the user typed and withdrew.
    await field.fill(secret)
    await answerControl(page, scenario.cancel
      ? 'deny'
      : 'allow')

    await expect.poll(() => existsSync(log)).toBe(true)
    const reply: unknown = JSON.parse(readFileSync(log, 'utf8'))
    expect(reply).toEqual(scenario.cancel
      ? { answered: false }
      : { answered: true, value: secret })
    await expect(field).toHaveCount(0)
    if (scenario.cancel)
      await expectSecretKeptNowhere({ page, leapmuxServer }, secret, 'Cancelled')
    else
      await expectSecretSentAndRedacted({ page, leapmuxServer }, secret)
  })
}
