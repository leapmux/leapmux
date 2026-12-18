import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { CODEX_OPTION } from '../../../src/generated/contracts/codex-protocol'
import { codexProcessTest, codexTest } from '../codex-fixtures'
import { MOCK_MODELS } from '../helpers/mockAgentEnvironment'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { withNativeConfigurationFile } from '../helpers/nativeConfigurationFile'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { nativeOptionGroup } from '../helpers/nativeScenario'
import { chooseNativeModel, exerciseEffortModelRoundTrip, exerciseModelSwitchKeepsOption, exerciseNativeOption, expectSettingsOptionsOffered, waitForNativeOptionApplied, waitForUnsetEffort } from '../helpers/nativeSettings'
import { withNativeStartupWorker } from '../helpers/nativeStartupWorker'
import { waitForWorkerConnection } from '../helpers/nativeWorkerRestart'
import { getGlobalState } from '../helpers/server'
import { chooseSettingsOption, expectNoSettingsChip, expectSettingsChip, expectSettingsOptionChosen, visibleOnly, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { restartWorker, stopWorker } from '../process-control-fixtures'
import { nativeContext, nativeLaunch } from './scenarios'

/** A Codex model whose ladder lacks Max, which the default model offers. */
const CODEX_MODEL_WITHOUT_MAX = 'gpt-5.5'

/** The level that the config TOML of the Codex tests below selects. No mock model runs it by default. */
const CONFIGURED_EFFORT = 'low'

/** Open overrides that remove the pinned effort, so the agent opens as one that nobody chose an effort for. */
const UNSET_EFFORT = {
  optionValues: { effort: '' },
}

/** The levels that Codex offers for {@link CODEX_MODEL_WITHOUT_MAX}, Auto included. */
const EFFORTS_WITHOUT_MAX = [
  'auto',
  'xhigh',
  'high',
  'medium',
  'low',
]

/** The default level of the fixture model and of {@link CODEX_MODEL_WITHOUT_MAX}, which Codex reports in `model/list`. */
const MODEL_DEFAULT_EFFORT = 'medium'

/**
 * Run `use` while the Codex config TOML in `codexHome` sets `model_reasoning_effort`.
 * Codex reads the file when its process starts, and a thread start or resume applies the level.
 * The top-level key goes first, because a TOML key after a table header belongs to that table.
 */
async function withConfiguredEffort(codexHome: string | undefined, use: () => Promise<void>): Promise<void> {
  if (!codexHome)
    throw new Error('The Codex config test requires the private configuration directory of Codex.')
  const path = join(codexHome, 'config.toml')
  const content = `model_reasoning_effort = ${JSON.stringify(CONFIGURED_EFFORT)}\n${readFileSync(path, 'utf8')}`
  await withNativeConfigurationFile({ path, content, runDir: getGlobalState().tmpDir }, use)
}

codexTest.describe('applies Codex session settings', () => {
  codexTest('sends the selected effort and keeps it after a reload', async ({ native }) => {
    await exerciseNativeOption(native, {
      groupId: 'effort',
      value: 'low',
      nativeProof: request => expect(request.body).toMatchObject({
        reasoning: { effort: 'low' },
      }),
    })
    await expectSettingsChip(native.page, /low/i)
  })
})

// Codex states the model and the effort again in each turn, so both must hold after a switch.
codexTest('keeps the chosen effort after a model switch and a reload', async ({ native }) => {
  await exerciseModelSwitchKeepsOption(native, {
    kept: { groupId: 'effort', value: 'low' },
    model: 'gpt-5.6-sol',
    nativeProof: (request) => {
      expect(request.body).toMatchObject({
        model: 'gpt-5.6-sol',
        reasoning: { effort: 'low' },
      })
    },
  })
})

// The static Codex models carry effort tiers, and `model/list` replaces them with the live ladders
// (`codex/catalog.go`). The menu of the default model must be the same before and after a trip through a model
// whose ladder lacks Max. The Worker clears Max on the switch to that model (`clearEffortUnsupportedByModel`), so
// nobody's choice remains, and Codex's own configuration decides the level from then on: none is configured here, so
// Codex runs the default of each model, Medium, and the menu shows it as configured without storing it.
codexTest('keeps one effort menu over a round trip through a model without the chosen level', async ({ native }) => {
  await exerciseEffortModelRoundTrip(native, {
    effortGroupId: 'effort',
    model: MOCK_MODELS.openai,
    chosen: 'max',
    via: CODEX_MODEL_WITHOUT_MAX,
    viaEfforts: EFFORTS_WITHOUT_MAX,
    settled: { observed: MODEL_DEFAULT_EFFORT, chip: 'Medium (configured)' },
    nativeProof: request => expect(request.body).toMatchObject({
      model: MOCK_MODELS.openai,
      reasoning: { effort: MODEL_DEFAULT_EFFORT },
    }),
  })
})

// The user changes the model alone, so the switch carries no effort, and the Worker clears Max, which the new model
// lacks. Nobody's choice remains, so nothing is stored: Codex's own configuration decides the level, which is the
// default of the new model here, and the menu shows that level as configured.
codexTest('a model switch drops a level that the new model lacks and stores none', async ({ native }) => {
  const { page } = native
  await waitForNativeSettingsHydrated(page)
  await chooseSettingsOption(page, 'effort-max')
  await waitForSettingsIdle(page)
  await waitForNativeOptionApplied(native, 'effort', 'max')

  await chooseNativeModel(native, CODEX_MODEL_WITHOUT_MAX)
  await waitForUnsetEffort(native, MODEL_DEFAULT_EFFORT)
  await expectSettingsChip(page, 'Medium (configured)')
  const request = await sendNativeAnswer(native, 'Reply once after the switch to a model without Max.', 'Codex answered on the model without Max.')
  expect(request.body).toMatchObject({
    model: CODEX_MODEL_WITHOUT_MAX,
    reasoning: { effort: MODEL_DEFAULT_EFFORT },
  })
  await waitForUnsetEffort(native, MODEL_DEFAULT_EFFORT)
})

// An agent that nobody chose an effort for stores none. Each turn states the level that Codex's configuration
// selects, `model_reasoning_effort` of the config TOML, and the menu shows it as configured without storing it.
codexTest('a new agent runs the effort level from the Codex config', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await withNativeStartupWorker(native, nativeLaunch(native), {
    workerEnvironment: () => ({ LEAPMUX_CODEX_DEFAULT_EFFORT: '' }),
  }, async (_workerId, wrapper, { server }) => {
    const context = { ...native, leapmuxServer: server }
    await withConfiguredEffort(context.leapmuxServer.agentEnv.CODEX_HOME, async () => {
      await openNativeAgent(context, {
        directoryPrefix: 'codex-effort-config-',
        overrides: UNSET_EFFORT,
      })
      // Let the tab render its fallback options before Codex reads the configuration.
      await wrapper.entry
      await expect(visibleOnly(page.getByTestId('agent-startup-overlay'))).toBeVisible()
      await expect(page.getByTestId('composer-model-trigger')).toBeVisible()
      await expectNoSettingsChip(page, 'Low (configured)')
      await wrapper.release()

      const active = await waitForUnsetEffort(context, CONFIGURED_EFFORT)
      await expectSettingsChip(context.page, 'Low (configured)')
      for (const id of ['model', 'effort', CODEX_OPTION.CollaborationMode]) {
        const group = nativeOptionGroup(active, id)
        if (!group)
          throw new Error(`The active Codex agent has no ${id} group.`)
        await expectSettingsOptionsOffered(page, id, group.options.map(option => option.id))
        if (group.currentValue)
          await expectSettingsOptionChosen(page, `${id}-${group.currentValue}`)
      }

      const request = await sendNativeAnswer(context, 'Reply once at the level of the config file.', 'Codex answered at the configured level.')
      expect(request.body).toMatchObject({
        model: MOCK_MODELS.openai,
        reasoning: { effort: CONFIGURED_EFFORT },
      })
      await waitForUnsetEffort(context, CONFIGURED_EFFORT)
    })
  })
})

// Auto runs the default effort of the model and ignores `model_reasoning_effort` of the config TOML. LeapMux applies it
// live: each turn/start states a null effort, which Codex resolves to the model's default. The menu keeps Auto, also
// after a Worker restart, whose thread/resume applies the config level again until the first turn states Auto. The
// test keeps every other source apart from the default: the user pins Xhigh before Auto, and the config states Low.
codexProcessTest('choosing Auto runs the default effort of the model, and a restart keeps it', async ({ native, page, separateHubWorker }) => {
  await withConfiguredEffort(separateHubWorker.agentEnv.CODEX_HOME, async () => {
    await waitForNativeSettingsHydrated(page)
    await chooseSettingsOption(page, 'effort-xhigh')
    await waitForSettingsIdle(page)
    await waitForNativeOptionApplied(native, 'effort', 'xhigh')
    await chooseSettingsOption(page, 'effort-auto')
    await waitForSettingsIdle(page)
    await waitForNativeOptionApplied(native, 'effort', 'auto')
    await expectSettingsOptionChosen(page, 'effort-auto')
    const live = await sendNativeAnswer(native, 'Reply once at the automatic effort.', 'Codex answered at the automatic effort.')
    expect(live.body).toMatchObject({
      model: MOCK_MODELS.openai,
      reasoning: { effort: MODEL_DEFAULT_EFFORT },
    })

    await stopWorker(separateHubWorker)
    await waitForWorkerConnection(page, false)
    await restartWorker(separateHubWorker)
    await waitForWorkerConnection(page, true)
    await expectSettingsOptionChosen(page, 'effort-auto')

    const relaunched = await sendNativeAnswer(native, 'Reply once after the restart.', 'Codex answered after the restart.')
    expect(relaunched.body).toMatchObject({
      model: MOCK_MODELS.openai,
      reasoning: { effort: MODEL_DEFAULT_EFFORT },
    })
    await expectSettingsOptionChosen(page, 'effort-auto')
  })
})
