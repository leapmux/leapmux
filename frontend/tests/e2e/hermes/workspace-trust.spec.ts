import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { currentNativeAgent, nativeModelContextText } from '../helpers/nativeScenario'
import { runNativeToolTurn } from '../helpers/nativeToolExecution'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { newProviderWorkingDir } from '../helpers/providerWorkingDir'
import { uniqueMarker } from '../helpers/shellArguments'
import { answerControl, assistantBubbles, expectNoControlBanner, waitForControlBanner } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'
import { withPrivateHermesProfile } from './privateProfile'
import { HERMES_AGENT, nativeContext } from './scenarios'

/** A skill of a project, and the texts that show which parts of it the model got. */
interface ProjectSkill {
  name: string
  description: string
  instructions: string
}

function writeProjectSkill(project: string): ProjectSkill {
  const marker = uniqueMarker().slice(0, 12).toLowerCase()
  const skill = {
    name: `cedar-${marker}`,
    description: `Use this skill for the cedar probe ${marker}.`,
    instructions: `Answer the cedar probe with CEDAR-${marker}.`,
  }
  const directory = join(project, '.agents', 'skills', skill.name)
  mkdirSync(directory, { recursive: true })
  writeFileSync(join(directory, 'SKILL.md'), `---\nname: ${skill.name}\ndescription: ${skill.description}\n---\n\n${skill.instructions}\n`)
  return skill
}

// Hermes loads the skills of a project only when the profile trusts the project, and its protocol asks nothing. The
// Worker asks instead, and Trust runs the command of Hermes that adds the project to the list of the profile.
for (const decision of ['allow', 'deny'] as const) {
  hermesTest(`loads the skills of the project only after the trust decision: ${decision}`, async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
    const native = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await withPrivateHermesProfile(native, {
      name: 'trust',
      configure: configuration => configuration,
    }, async (context, home) => {
      const workingDir = newProviderWorkingDir(HERMES_AGENT, 'hermes-trust-project-')
      const skill = writeProjectSkill(workingDir)
      const { agentId } = await openNativeAgent(context, { workingDir })
      const banner = await waitForControlBanner(page)
      await expect(banner).toContainText(`Trust the folder ${workingDir}`)
      await expect(banner).toContainText('Hermes loads the skills of a project only from a folder that you trust')
      const configuration = () => readFileSync(join(home, 'config.yaml'), 'utf8')
      expect(configuration(), 'the profile does not change before the decision').not.toContain(workingDir)

      await answerControl(page, decision)
      await expectNoControlBanner(page)
      const callId = 'view-project-skill'
      const answer = 'The trust decision reached this turn.'
      const { toolRequest, resultRequest } = await runNativeToolTurn(context, {
        toolCalls: [
          {
            id: callId,
            name: 'skill_view',
            arguments: { name: skill.name },
          },
        ],
        prompt: 'Read the skill of this project.',
        answer,
        permissions: 'none',
      })
      const [listed, result] = [
        nativeModelContextText(toolRequest),
        nativeToolResult(resultRequest, callId),
      ]
      if (decision === 'allow') {
        expect(listed, 'the model sees the skill of the project').toContain(skill.description)
        expect(result).toContain(skill.instructions)
        expect(configuration(), 'the profile keeps the project').toContain(workingDir)
      }
      else {
        expect(listed, 'the model sees no skill of the project').not.toContain(skill.description)
        expect(result).not.toContain(skill.instructions)
        expect(configuration()).not.toContain(workingDir)
      }
      expect((await currentNativeAgent(context)).id).toBe(agentId)

      // The answered question stays answered.
      await page.reload()
      await expect(assistantBubbles(page).filter({ hasText: answer })).toHaveCount(1)
      await expectNoControlBanner(page)
    })
  })
}

hermesTest('opens a project without skills without a trust question', async ({ native }) => {
  await runNativeToolTurn(native, {
    toolCalls: [
      { id: 'list-skills', name: 'skills_list', arguments: {} },
    ],
    prompt: 'List the skills.',
    answer: 'The skills are listed.',
    permissions: 'none',
  })
  await expectNoControlBanner(native.page)
})
