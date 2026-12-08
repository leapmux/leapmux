import { expect } from '@playwright/test'
import { claudeTest as test } from '../claude-fixtures'
import { newNativeWorkingDir, openNativeAgent } from '../helpers/nativeAgentOpen'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { currentNativeAgent, nativeAgentById } from '../helpers/nativeScenario'
import { waitForUnsetEffort } from '../helpers/nativeSettings'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { chooseSettingsOption, expectSettingsChip, sendMessage, visibleOnly, waitForSettingsIdle } from '../helpers/ui'
import { withUnsetEffortWorker } from '../helpers/unsetEffortWorker'
import { nativeContext, writeClaudeProjectSettings } from './scenarios'

/** Open overrides that remove the pinned effort, so the agent opens as one that nobody chose an effort for. */
const UNSET_EFFORT = {
  optionValues: { effort: '' },
}

// An agent that nobody chose an effort for states none, so Claude Code runs the effortLevel of its settings
// files. The Worker shows that level as the observed value of the effort group and never stores it, so every
// launch states no effort and the settings files decide again. These tests write the level into the project
// settings file of the agent, which a launch reads. Every model of the installed CLI runs Medium by default, and
// Low and High are no default, so only the settings file supplies them.
test.describe('Agent Settings', () => {
  test('a new agent runs the effort level from the Claude Code settings', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
    const native = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await withUnsetEffortWorker(native, 'LEAPMUX_CLAUDE_DEFAULT_EFFORT', async (context) => {
      const workingDir = newNativeWorkingDir(context, 'claude-effort-settings-')
      writeClaudeProjectSettings(workingDir, { effortLevel: 'low' })
      await openNativeAgent(context, { workingDir, overrides: UNSET_EFFORT })
      await waitForUnsetEffort(context, 'low')
      await expectSettingsChip(page, 'Low (configured)')

      const request = await sendNativeAnswer(context, 'Reply once at the level of the settings file.', 'Claude answered at the settings level.')
      expect(request.body).toMatchObject({
        model: expect.stringMatching(/^claude-sonnet-/),
        output_config: { effort: 'low' },
      })
    })
  })

  // The Worker stored the level of the first launch, and the relaunch that a clear starts pinned it with --effort,
  // so a later change of the settings file never took effect.
  test('a relaunch runs the effort level that the settings give now', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
    const native = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await withUnsetEffortWorker(native, 'LEAPMUX_CLAUDE_DEFAULT_EFFORT', async (context) => {
      const workingDir = newNativeWorkingDir(context, 'claude-effort-relaunch-')
      writeClaudeProjectSettings(workingDir, { effortLevel: 'low' })
      await openNativeAgent(context, { workingDir, overrides: UNSET_EFFORT })
      await waitForUnsetEffort(context, 'low')
      const before = await currentNativeAgent(context)

      writeClaudeProjectSettings(workingDir, { effortLevel: 'high' })
      await sendMessage(page, '/clear')
      await expect(visibleOnly(page.getByText('Context cleared', { exact: true })).first()).toBeVisible()
      await retryUntilPass(async () => {
        expect((await nativeAgentById(context, before.id))?.agentSessionId ?? '', 'the clear relaunches the agent in a new native session').not.toBe(before.agentSessionId)
      })
      await waitForUnsetEffort(context, 'high')
      await expectSettingsChip(page, 'High (configured)')

      const request = await sendNativeAnswer(context, 'Reply once after the relaunch.', 'Claude answered at the new settings level.')
      expect(request.body).toMatchObject({
        model: expect.stringMatching(/^claude-sonnet-/),
        output_config: { effort: 'high' },
      })
    })
  })

  // The settings file gives Low to Sonnet alone. A model switch states no effort for an agent that nobody chose an
  // effort for, so the CLI runs the Medium default of Fable, and the menu shows that level as the observed value.
  test('a model switch runs the effort level that the settings give the new model', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
    const native = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await withUnsetEffortWorker(native, 'LEAPMUX_CLAUDE_DEFAULT_EFFORT', async (context) => {
      const workingDir = newNativeWorkingDir(context, 'claude-effort-switch-')
      writeClaudeProjectSettings(workingDir, {
        modelSettings: {
          sonnet: { effortLevel: 'low' },
        },
      })
      await openNativeAgent(context, { workingDir, overrides: UNSET_EFFORT })
      await waitForUnsetEffort(context, 'low')
      await expectSettingsChip(page, 'Low (configured)')

      await chooseSettingsOption(page, 'model-fable[1m]')
      await expectSettingsChip(page, 'Fable')
      await waitForSettingsIdle(page)
      await waitForUnsetEffort(context, 'medium')
      await expectSettingsChip(page, 'Medium (configured)')

      const request = await sendNativeAnswer(context, 'Reply once after the switch to Fable.', 'Claude answered on Fable.')
      expect(request.body).toMatchObject({
        model: expect.stringMatching(/^claude-fable-/),
        output_config: { effort: 'medium' },
      })
    })
  })
})
