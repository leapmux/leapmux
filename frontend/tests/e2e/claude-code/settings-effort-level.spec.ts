import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { expect } from '@playwright/test'
import { claudeTest as test } from '../claude-fixtures'
import { newNativeWorkingDir, openNativeAgent } from '../helpers/nativeAgentOpen'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { waitForNativeOptionApplied } from '../helpers/nativeSettings'
import { withNativeWorker } from '../helpers/nativeWorker'
import { chooseSettingsOption, expectSettingsChip, expectSettingsOptionChosen, waitForSettingsIdle } from '../helpers/ui'
import { nativeContext, writeClaudeProjectSettings } from './scenarios'

/** Open overrides that remove the pinned effort, so the agent opens as one that nobody chose an effort for. */
const UNSET_EFFORT = {
  optionValues: { effort: '' },
}

// An agent that nobody chose an effort for pins none, so Claude Code runs the effortLevel of its settings
// files. These tests write that level into the project settings file of the agent, which a launch reads.
// Every model of the installed CLI runs Medium by default, and Low is no default, so only the settings file
// supplies it.
test.describe('Agent Settings', () => {
  test('a new agent runs the effort level from the Claude Code settings', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
    const native = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await withUnsetEffortWorker(native, async (context) => {
      const workingDir = newNativeWorkingDir(context, 'claude-effort-settings-')
      writeClaudeProjectSettings(workingDir, { effortLevel: 'low' })
      await openNativeAgent(context, { workingDir, overrides: UNSET_EFFORT })
      await waitForNativeOptionApplied(context, 'effort', 'low')
      await expectSettingsOptionChosen(page, 'effort-low')

      const request = await sendNativeAnswer(context, 'Reply once at the level of the settings file.', 'Claude answered at the settings level.')
      expect(request.body).toMatchObject({
        model: expect.stringMatching(/^claude-sonnet-/),
        output_config: { effort: 'low' },
      })
    })
  })

  // The menu shows the level that the CLI chose, and a model switch must keep it. The settings file gives
  // Low to Sonnet alone, so the CLI would run the Medium default of Fable after a switch that pins nothing,
  // and the user would see the effort change although only the model changed.
  test('a model switch keeps the level that the CLI chose for a new agent', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
    const native = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await withUnsetEffortWorker(native, async (context) => {
      const workingDir = newNativeWorkingDir(context, 'claude-effort-switch-')
      writeClaudeProjectSettings(workingDir, {
        modelSettings: {
          sonnet: { effortLevel: 'low' },
        },
      })
      await openNativeAgent(context, { workingDir, overrides: UNSET_EFFORT })
      await waitForNativeOptionApplied(context, 'effort', 'low')
      await expectSettingsOptionChosen(page, 'effort-low')

      await chooseSettingsOption(page, 'model-fable[1m]')
      await expectSettingsChip(page, 'Fable')
      await waitForSettingsIdle(page)
      await expectSettingsOptionChosen(page, 'effort-low')

      const request = await sendNativeAnswer(context, 'Reply once after the switch to Fable.', 'Claude answered on Fable.')
      expect(request.body).toMatchObject({
        model: expect.stringMatching(/^claude-fable-/),
        output_config: { effort: 'low' },
      })
    })
  })
})

/**
 * Run `use` against a private Worker that has no operator default effort.
 * The suite Workers set `LEAPMUX_CLAUDE_DEFAULT_EFFORT`, which gives every new agent a pinned effort. An empty value
 * reads as unset, so an agent of this Worker opens with no effort.
 */
async function withUnsetEffortWorker(native: ManagedNativeScenarioContext, use: (context: ManagedNativeScenarioContext) => Promise<void>): Promise<void> {
  await withNativeWorker(
    native.leapmuxServer,
    {
      dataDirPrefix: 'claude-unset-effort-worker',
      workerName: 'Claude unset effort Worker',
      env: { LEAPMUX_CLAUDE_DEFAULT_EFFORT: '' },
    },
    async ({ server }) => {
      await use({ ...native, leapmuxServer: server })
    },
  )
}
