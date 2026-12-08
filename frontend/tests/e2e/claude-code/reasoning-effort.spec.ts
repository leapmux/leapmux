import { expect } from '@playwright/test'
import { claudeProcessTest as test } from '../claude-fixtures'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { exerciseModelSwitchKeepsOption, exerciseNativeOption, waitForNativeOptionApplied } from '../helpers/nativeSettings'
import { waitForWorkerConnection } from '../helpers/nativeWorkerRestart'
import { chooseSettingsOption, expectSettingsChip, expectSettingsOptionChosen, offeredSettingsOptions, openPlusMenu, settingsBar, settingsGroupTrigger, waitForSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { restartWorker, stopWorker } from '../process-control-fixtures'
import { writeClaudeProjectSettings } from './scenarios'
import { claudeUltracodeEnabled } from './ultracodeRequest'

test.describe('Agent Settings', () => {
  test('sends the selected effort in the next native request', async ({ native, page }) => {
    await expect(settingsBar(page)).toBeVisible()
    await exerciseNativeOption(native, {
      groupId: 'effort',
      value: 'high',
      nativeProof: request => expect(request.body).toMatchObject({
        output_config: { effort: 'high' },
      }),
    })
  })

  // Claude 2.1.295 grants every offered model the same effort axis -- the CLI's own
  // rule excludes only opus-4-6, which its list no longer offers -- so the group no
  // longer hides for Haiku. Both surfaces must keep it, and the choice must survive
  // the trip through Haiku and back.
  test('every offered model keeps the effort group and the selected level', async ({ native, page }) => {
    await expect(settingsBar(page)).toBeVisible()

    const effortSubmenu = settingsGroupTrigger(page, 'effort')
    const effortChip = page.locator('[data-testid="composer-effort-trigger"]')

    const onSonnet = await offeredSettingsOptions(page, 'effort')
    await chooseSettingsOption(page, 'effort-xhigh')
    await waitForSettingsIdle(page)
    await expectSettingsOptionChosen(page, 'effort-xhigh')

    for (const model of ['haiku', 'opus[1m]', 'sonnet']) {
      await chooseSettingsOption(page, `model-${model}`)
      await waitForSettingsIdle(page)
      // The group stays on both surfaces, and the menu offers the same levels.
      await openPlusMenu(page)
      await expect(effortSubmenu).toHaveCount(1)
      await expect(effortChip).toHaveCount(1)
      await page.keyboard.press('Escape')
      expect(await offeredSettingsOptions(page, 'effort')).toEqual(onSonnet)
      await expectSettingsOptionChosen(page, 'effort-xhigh')
    }

    const request = await sendNativeAnswer(native, 'Reply once after the model tour.', 'Claude answered after the tour.')
    expect(request.body).toMatchObject({
      output_config: { effort: 'xhigh' },
    })
  })

  test('the effort menu is the same before and after a model round trip', async ({ authenticatedWorkspace, page }) => {
    void authenticatedWorkspace // fixture trigger
    const trigger = settingsBar(page)
    await expect(trigger).toBeVisible()

    // The static and live catalogs must offer the same effort levels for capable models.
    // The old fallback offered Max alone, then the live catalog added Xhigh after a model change.
    // Compare the original and restored menus to prevent that change.
    const effortOptions = async (): Promise<string[]> => {
      await waitForSettingsHydrated(page)
      const values = await offeredSettingsOptions(page, 'effort')
      expect(values, 'a capable model offers the automatic effort').toContain('auto')
      return values
    }

    const onSonnet = await effortOptions()
    expect(onSonnet, 'Sonnet offers an effort menu').not.toHaveLength(0)

    await chooseSettingsOption(page, 'model-opus[1m]')
    await expectSettingsChip(page, 'Opus')
    await waitForSettingsIdle(page)
    expect(await effortOptions(), 'Opus offers the same tiers').toEqual(onSonnet)

    await chooseSettingsOption(page, 'model-sonnet')
    await expectSettingsChip(page, 'Sonnet')
    await waitForSettingsIdle(page)
    expect(await effortOptions(), 'and Sonnet still does on the way back').toEqual(onSonnet)
  })

  test('ultracode effort is selectable and keeps the agent working', async ({ native, page }) => {
    await expect(settingsBar(page)).toBeVisible()
    // The isolated native CLI supports Ultracode and applies xhigh with its harness instruction.
    await exerciseNativeOption(native, {
      groupId: 'effort',
      value: 'ultracode',
      prepare: async () => {
        await chooseSettingsOption(page, 'model-sonnet')
        await waitForSettingsIdle(page)
      },
      nativeProof: (request) => {
        expect(request.protocol).toBe('anthropic-messages')
        expect(request.body).toMatchObject({
          model: expect.stringMatching(/^claude-sonnet-/),
          output_config: { effort: 'xhigh' },
        })
        expect(claudeUltracodeEnabled(request)).toBe(true)
      },
    })
  })

  // The user changes the model alone, so the switch carries no effort. The stored tier stays when
  // the new model offers it. Opus and Sonnet both offer xhigh in the installed CLI.
  test('a model switch keeps an effort that the new model supports', async ({ native, page }) => {
    await expect(settingsBar(page)).toBeVisible()
    await exerciseModelSwitchKeepsOption(native, {
      prepare: async () => {
        await chooseSettingsOption(page, 'model-opus[1m]')
        await expectSettingsChip(page, 'Opus')
        await waitForSettingsIdle(page)
      },
      kept: { groupId: 'effort', value: 'xhigh' },
      model: 'sonnet',
      nativeProof: request => expect(request.body).toMatchObject({
        model: expect.stringMatching(/^claude-sonnet-/),
        output_config: { effort: 'xhigh' },
      }),
    })
  })

  // No offered model lacks effort under the installed CLI, so nothing resets the
  // stored tier: a round trip through Haiku keeps the chosen level, and the next
  // native request proves it. Medium remains a real level of the shared set, so
  // choosing it after the trip proves the level follows the user, not the model.
  test('a round trip through Haiku keeps the selected effort', async ({ native, page }) => {
    const trigger = settingsBar(page)
    await expect(trigger).toBeVisible()

    await chooseSettingsOption(page, 'model-sonnet')
    await expectSettingsChip(page, 'Sonnet')
    await waitForSettingsIdle(page)
    await chooseSettingsOption(page, 'effort-xhigh')
    await waitForSettingsIdle(page)
    await expectSettingsOptionChosen(page, 'effort-xhigh')

    await chooseSettingsOption(page, 'model-haiku')
    await expectSettingsChip(page, 'Haiku')
    await waitForSettingsIdle(page)
    await expectSettingsOptionChosen(page, 'effort-xhigh')
    await chooseSettingsOption(page, 'model-sonnet')
    await expectSettingsChip(page, 'Sonnet')
    await waitForSettingsIdle(page)
    await expectSettingsOptionChosen(page, 'effort-xhigh')

    const request = await sendNativeAnswer(native, 'Reply once after the round trip through Haiku.', 'Claude answered after the round trip.')
    expect(request.body).toMatchObject({
      output_config: { effort: 'xhigh' },
    })
  })

  // Auto runs the default effort of the model and ignores the effortLevel of the settings files. The menu
  // keeps Auto, also after a Worker restart: the relaunch omits --effort, so the CLI would run the settings
  // level again until the startup handshake selects the automatic effort. Every model of the installed CLI
  // runs Medium by default, so the test keeps every other source apart from it: the user pins Xhigh before
  // Auto, and the settings file states Low.
  test('choosing Auto runs the default effort of the model, and a restart keeps it', async ({ native, page, authenticatedWorkspace, separateHubWorker }) => {
    const workingDir = authenticatedWorkspace.workingDir
    if (workingDir === undefined)
      throw new Error('The Claude Code agent of this test needs a known working directory for its settings file.')
    writeClaudeProjectSettings(workingDir, { effortLevel: 'low' })
    await expect(settingsBar(page)).toBeVisible()
    await waitForSettingsHydrated(page)

    await chooseSettingsOption(page, 'effort-xhigh')
    await waitForSettingsIdle(page)
    await waitForNativeOptionApplied(native, 'effort', 'xhigh')
    await chooseSettingsOption(page, 'effort-auto')
    await waitForSettingsIdle(page)
    await waitForNativeOptionApplied(native, 'effort', 'auto')
    await expectSettingsOptionChosen(page, 'effort-auto')
    const live = await sendNativeAnswer(native, 'Reply once at the automatic effort.', 'Claude answered at the automatic effort.')
    expect(live.body).toMatchObject({
      model: expect.stringMatching(/^claude-sonnet-/),
      output_config: { effort: 'medium' },
    })

    await stopWorker(separateHubWorker)
    await waitForWorkerConnection(page, false)
    await restartWorker(separateHubWorker)
    await waitForWorkerConnection(page, true)
    await expectSettingsOptionChosen(page, 'effort-auto')

    const relaunched = await sendNativeAnswer(native, 'Reply once after the restart.', 'Claude answered after the restart.')
    expect(relaunched.body).toMatchObject({
      model: expect.stringMatching(/^claude-sonnet-/),
      output_config: { effort: 'medium' },
    })
    await expectSettingsOptionChosen(page, 'effort-auto')
  })
})
