import type { PrivateWorkerNativeContext } from '../helpers/unsetEffortWorker'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { nativeModelContextText, nativeTextStep } from '../helpers/nativeScenario'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { newProviderWorkingDir } from '../helpers/providerWorkingDir'
import { expectSecretKeptNowhere, expectSecretSentAndRedacted, testSecret } from '../helpers/secretRequest'
import { uniqueMarker } from '../helpers/shellArguments'
import { expectNoControlBanner, sendMessage, waitForAgentIdle, waitForControlBanner } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'
import { withPrivateHermesProfile } from './privateProfile'
import { HERMES_AGENT, nativeContext } from './scenarios'

/** A skill of the profile that needs one key, which Hermes asks the user for. */
interface KeyedSkill {
  name: string
  variable: string
  prompt: string
}

function writeKeyedSkill(home: string): KeyedSkill {
  const marker = uniqueMarker().slice(0, 12).toLowerCase()
  const skill = {
    name: `keyed-${marker}`,
    variable: `LEAPMUX_E2E_KEY_${marker.toUpperCase()}`,
    prompt: `Paste the probe key ${marker}`,
  }
  const directory = join(home, 'skills', skill.name)
  mkdirSync(directory, { recursive: true })
  writeFileSync(join(directory, 'SKILL.md'), [
    '---',
    `name: ${skill.name}`,
    `description: Use this skill for the keyed probe ${marker}.`,
    'required_environment_variables:',
    `  - name: ${skill.variable}`,
    `    prompt: ${skill.prompt}`,
    '---',
    '',
    `Answer the keyed probe with KEYED-${marker}.`,
    '',
  ].join('\n'))
  return skill
}

/** The setup state of a skill that the result of `skill_view` states. */
function skillSetup(result: string): { needed: unknown, skipped: unknown, missing: unknown } {
  const view = JSON.parse(result) as Record<string, unknown>
  return { needed: view.setup_needed, skipped: view.setup_skipped, missing: view.missing_required_environment_variables }
}

/** The line of the profile's `.env` that holds variable, or undefined. */
function savedKey(home: string, variable: string): string | undefined {
  let text: string
  try {
    text = readFileSync(join(home, '.env'), 'utf8')
  }
  catch {
    return undefined
  }
  return text.split('\n').find(line => line.startsWith(`${variable}=`))
}

/**
 * Start a turn whose model views the keyed skill, and wait for the secret dialog. The tool call blocks until the user
 * answers, so the turn cannot use the helpers that wait for the whole turn.
 */
async function viewKeyedSkill(context: PrivateWorkerNativeContext, skill: KeyedSkill, answer: string): Promise<number> {
  const callId = 'view-keyed-skill'
  const start = await context.modelScript.queue(
    {
      toolCalls: [
        {
          id: callId,
          name: 'skill_view',
          arguments: { name: skill.name },
        },
      ],
    },
    nativeTextStep(context, answer),
  )
  await sendMessage(context.page, context.modelScript.prompt('Read the keyed skill.'))
  return start
}

// Hermes asks for the key of a skill through its `secret` request. LeapMux masks the field, sends the value to Hermes
// once, and stores a placeholder in its place: the transcript states that the user sent a secret, and no page shows it.
hermesTest('sends a secret that a skill needs, and shows it nowhere', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await withPrivateHermesProfile(native, {
    name: 'secret',
    configure: configuration => configuration,
  }, async (context, home) => {
    const skill = writeKeyedSkill(home)
    const secret = testSecret()
    await openNativeAgent(context, {
      workingDir: newProviderWorkingDir(HERMES_AGENT, 'hermes-secret-'),
    })
    const answer = 'The keyed skill is ready.'
    const start = await viewKeyedSkill(context, skill, answer)

    const banner = await waitForControlBanner(page)
    await expect(banner).toContainText(skill.prompt)
    await expect(banner).toContainText(`Hermes saves the value as ${skill.variable} in the .env file of its profile.`)
    const field = page.getByTestId('dialog-secret')
    await expect(field).toHaveAttribute('type', 'password')
    await field.fill(secret)
    await page.getByTestId('dialog-secret-reveal').click()
    await expect(field).toHaveAttribute('type', 'text')
    await page.getByTestId('dialog-secret-reveal').click()
    await page.getByTestId('control-allow-btn').click()
    await expectNoControlBanner(page)

    await context.modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(page)
    expect(savedKey(home, skill.variable), 'Hermes saved the secret that the user typed').toBe(`${skill.variable}=${secret}`)
    const result = nativeToolResult(await context.modelScript.requestAt(start + 1), 'view-keyed-skill')
    expect(skillSetup(result)).toEqual({ needed: false, skipped: false, missing: [] })
    expect(result, 'the model never sees the secret').not.toContain(secret)
    expect(nativeModelContextText(await context.modelScript.requestAt(start + 1))).not.toContain(secret)

    await expectSecretSentAndRedacted(context, secret)
  })
})

hermesTest('skips the secret of a skill when the user cancels', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await withPrivateHermesProfile(native, {
    name: 'secret-skip',
    configure: configuration => configuration,
  }, async (context, home) => {
    const skill = writeKeyedSkill(home)
    await openNativeAgent(context, {
      workingDir: newProviderWorkingDir(HERMES_AGENT, 'hermes-secret-skip-'),
    })
    const start = await viewKeyedSkill(context, skill, 'The keyed skill waits for its key.')
    await waitForControlBanner(page)
    // The user types the secret before the cancel, so the proof below also covers a secret that the user withdrew.
    const secret = testSecret()
    await page.getByTestId('dialog-secret').fill(secret)
    await page.getByTestId('control-deny-btn').click()
    await expectNoControlBanner(page)

    await context.modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(page)
    expect(savedKey(home, skill.variable), 'Hermes saved no key').toBeUndefined()
    expect(skillSetup(nativeToolResult(await context.modelScript.requestAt(start + 1), 'view-keyed-skill')))
      .toEqual({
        needed: true,
        skipped: true,
        missing: [skill.variable],
      })
    await expectSecretKeptNowhere(context, secret, 'Cancelled')
  })
})
