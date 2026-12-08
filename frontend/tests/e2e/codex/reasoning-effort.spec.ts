import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { codexProcessTest, codexTest } from '../codex-fixtures'
import { MOCK_MODELS } from '../helpers/mockAgentEnvironment'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { withNativeConfigurationFile } from '../helpers/nativeConfigurationFile'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { currentNativeAgent, nativeOptionGroup } from '../helpers/nativeScenario'
import { chooseNativeModel, exerciseModelSwitchKeepsOption, exerciseNativeOption, waitForNativeOptionApplied } from '../helpers/nativeSettings'
import { withNativeWorker } from '../helpers/nativeWorker'
import { waitForWorkerConnection } from '../helpers/nativeWorkerRestart'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { getGlobalState } from '../helpers/server'
import { chooseSettingsOption, expectSettingsChip, expectSettingsOptionChosen, offeredSettingsOptions, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { restartWorker, stopWorker } from '../process-control-fixtures'
import { nativeContext } from './scenarios'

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
 * Wait until the Worker holds no effort for the active agent and reports `observed` as the level that runs.
 * An effort that nobody chose is never stored, so the group's current value stays empty.
 */
async function waitForUnsetEffort(context: Pick<ManagedNativeScenarioContext, 'page' | 'leapmuxServer'>, observed: string): Promise<void> {
  await retryUntilPass(async () => {
    const group = nativeOptionGroup(await currentNativeAgent(context), 'effort')
    expect(group?.currentValue, 'the Worker stores no effort that nobody chose').toBe('')
    expect(group?.observedValue, 'the level that runs').toBe(observed)
  })
}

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

/**
 * Run `use` against a private Worker that has no operator default effort.
 * The suite Workers set `LEAPMUX_CODEX_DEFAULT_EFFORT`, which gives every new agent a pinned effort. An empty value
 * reads as unset, so an agent of this Worker opens with no effort. `use` also receives the agent environment of the
 * Worker.
 */
async function withUnsetEffortWorker(
  native: ManagedNativeScenarioContext,
  use: (context: ManagedNativeScenarioContext, agentEnv: Record<string, string>) => Promise<void>,
): Promise<void> {
  await withNativeWorker(
    native.leapmuxServer,
    {
      dataDirPrefix: 'codex-unset-effort-worker',
      workerName: 'Codex unset effort Worker',
      env: { LEAPMUX_CODEX_DEFAULT_EFFORT: '' },
    },
    async ({ server }) => {
      await use({ ...native, leapmuxServer: server }, server.agentEnv)
    },
  )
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
  const { page } = native
  const sorted = (levels: readonly string[]): string[] => [...levels].sort()
  await waitForNativeSettingsHydrated(page)
  await chooseNativeModel(native, MOCK_MODELS.openai)
  await chooseSettingsOption(page, 'effort-max')
  await waitForSettingsIdle(page)
  await waitForNativeOptionApplied(native, 'effort', 'max')
  const before = await offeredSettingsOptions(page, 'effort')

  await chooseNativeModel(native, CODEX_MODEL_WITHOUT_MAX)
  await retryUntilPass(async () => {
    expect(sorted(await offeredSettingsOptions(page, 'effort')), 'the effort menu of the model without Max').toEqual(sorted(EFFORTS_WITHOUT_MAX))
  })

  await chooseNativeModel(native, MOCK_MODELS.openai)
  await waitForUnsetEffort(native, MODEL_DEFAULT_EFFORT)
  await retryUntilPass(async () => {
    expect(await offeredSettingsOptions(page, 'effort'), 'the effort menu after the trip').toEqual(before)
  })
  await expectSettingsChip(page, 'Medium (configured)')
  const request = await sendNativeAnswer(native, 'Reply once after the model round trip.', 'Codex answered after the round trip.')
  expect(request.body).toMatchObject({
    model: MOCK_MODELS.openai,
    reasoning: { effort: MODEL_DEFAULT_EFFORT },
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
  await withUnsetEffortWorker(native, async (context, agentEnv) => {
    await withConfiguredEffort(agentEnv.CODEX_HOME, async () => {
      await openNativeAgent(context, {
        directoryPrefix: 'codex-effort-config-',
        overrides: UNSET_EFFORT,
      })
      await waitForUnsetEffort(context, CONFIGURED_EFFORT)
      await expectSettingsChip(context.page, 'Low (configured)')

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
