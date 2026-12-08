import type { AgentInfo } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { isObject } from '../../../src/lib/jsonPick'
import { MOCK_MODELS, PI_PLAIN_MODEL_ID } from '../helpers/mockAgentEnvironment'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { withNativeConfigurationFile } from '../helpers/nativeConfigurationFile'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { currentNativeAgent, nativeOptionGroup } from '../helpers/nativeScenario'
import { chooseNativeModel, exerciseModelSwitchKeepsOption, exerciseNativeOption, waitForNativeOptionApplied } from '../helpers/nativeSettings'
import { withNativeWorker } from '../helpers/nativeWorker'
import { waitForWorkerConnection } from '../helpers/nativeWorkerRestart'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { getGlobalState } from '../helpers/server'
import { chooseSettingsOption, expectSettingsChip, expectSettingsOptionChosen, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { piTest } from '../pi-fixtures'
import { restartWorker, stopWorker } from '../process-control-fixtures'
import { createProviderProcessTest } from '../provider-fixture-factory'
import { nativeContext, PI_AGENT } from './scenarios'

/** Require the selected model at low effort in a native Pi Chat Completions request. */
function expectModelAtLowEffort(request: MockModelRequestRecord): void {
  expect(request.protocol).toBe('openai-chat-completions')
  expect(request.body).toMatchObject({ model: MOCK_MODELS.zai, reasoning_effort: 'low' })
}

piTest('keeps the low effort after a turn and reload', async ({ native }) => {
  await exerciseNativeOption(native, {
    groupId: 'effort',
    value: 'low',
    prepare: async () => {
      await chooseSettingsOption(native.page, `model-${MOCK_MODELS.zai}`)
      await waitForSettingsIdle(native.page)
    },
    nativeProof: expectModelAtLowEffort,
  })
  await expectSettingsChip(native.page, 'Low')
})

// Pi can move the thinking level when the model changes, and the update reads the level back after the switch.
piTest('keeps the chosen effort after a model switch and a reload', async ({ native }) => {
  await exerciseModelSwitchKeepsOption(native, {
    kept: { groupId: 'effort', value: 'low' },
    model: MOCK_MODELS.zai,
    nativeProof: expectModelAtLowEffort,
  })
})

// Pi offers a model that does not reason only Auto and Off (`pi/catalog.go`), and the static fallback lists one
// ladder for every model until Pi reports its live catalog. The menu of the default model must be the same before
// and after the trip. The plain model does not offer Low, so the Worker clears it on the switch
// (`clearEffortUnsupportedByModel`), and the agent holds no effort from then on: it states no level, Pi runs the plain
// model at Off and keeps Off after the switch back, and the agent shows Off as the level that runs without storing it.
piTest('keeps one effort menu over a round trip through a model without the chosen level', async ({ native }) => {
  const { page } = native
  const levelsOf = (agent: AgentInfo): string[] => nativeOptionGroup(agent, 'effort')?.options.map(option => option.id) ?? []
  await waitForNativeSettingsHydrated(page)
  await chooseNativeModel(native, MOCK_MODELS.pi)
  await chooseSettingsOption(page, 'effort-low')
  await waitForSettingsIdle(page)
  const before = levelsOf(await waitForNativeOptionApplied(native, 'effort', 'low'))

  await chooseNativeModel(native, PI_PLAIN_MODEL_ID)
  await retryUntilPass(async () => {
    expect([
      ...levelsOf(await currentNativeAgent(native)),
    ].sort(), 'the plain model offers Auto and Off').toEqual(['auto', 'off'])
  })

  await chooseNativeModel(native, MOCK_MODELS.pi)
  const after = await waitForObservedEffort(native, 'off')
  expect(levelsOf(after), 'the default model offers its levels again').toEqual(before)
  await expectSettingsChip(page, 'Off (configured)')
  const request = await sendNativeAnswer(native, 'Reply once after the model round trip.', 'Pi answered after the round trip.')
  expect(request.body).toMatchObject({
    model: MOCK_MODELS.pi,
    thinking: { type: 'disabled' },
  })
  expect(request.body).not.toHaveProperty('reasoning_effort')
})

/** The Pi settings of these tests state Low, which is neither the pinned High nor Pi's built-in Medium. */
const PI_SETTINGS_LEVEL = 'low'

const piProcessTest = createProviderProcessTest({ agent: PI_AGENT, nativeContext })

// Auto applies live and runs Pi's built-in level, Medium, over the level of the Pi settings. Pi reads its settings when
// it starts, so the settings apply from the Worker restart on: the relaunch states Auto again, and each later model
// switch would take the level of the settings without the Worker stating Auto again. Only the flash model states its
// level in the request (`supportsReasoningEffort`).
piProcessTest('runs Pi\'s built-in level for Auto live, and keeps Auto over a Worker restart and a model switch', async ({ native, page, separateHubWorker }) => {
  await withPiSettings(separateHubWorker.agentEnv, { defaultThinkingLevel: PI_SETTINGS_LEVEL }, async () => {
    await waitForNativeSettingsHydrated(page)
    await chooseNativeModel(native, MOCK_MODELS.zai)
    await waitForNativeOptionApplied(native, 'effort', 'high')

    await chooseSettingsOption(page, 'effort-auto')
    await waitForSettingsIdle(page)
    await waitForNativeOptionApplied(native, 'effort', 'auto')
    await expectSettingsOptionChosen(page, 'effort-auto')
    const live = await sendNativeAnswer(native, 'Reply once at the automatic level.', 'Pi answered at the automatic level.')
    expect(live.body).toMatchObject({ model: MOCK_MODELS.zai, reasoning_effort: 'medium' })

    await stopWorker(separateHubWorker)
    await waitForWorkerConnection(page, false)
    await restartWorker(separateHubWorker)
    await waitForWorkerConnection(page, true)
    await expectSettingsOptionChosen(page, 'effort-auto')
    const relaunched = await sendNativeAnswer(native, 'Reply once after the restart.', 'Pi answered after the restart.')
    expect(relaunched.body).toMatchObject({ model: MOCK_MODELS.zai, reasoning_effort: 'medium' })

    // The relaunched Pi read the settings, so each switch makes it take their level, Low.
    await chooseNativeModel(native, MOCK_MODELS.pi)
    await chooseNativeModel(native, MOCK_MODELS.zai)
    await expectSettingsOptionChosen(page, 'effort-auto')
    const switched = await sendNativeAnswer(native, 'Reply once after the model switches.', 'Pi answered after the switches.')
    expect(switched.body).toMatchObject({ model: MOCK_MODELS.zai, reasoning_effort: 'medium' })
    await expectSettingsOptionChosen(page, 'effort-auto')
  })
})

// An agent that nobody chose an effort for states no level, so Pi runs the level of its settings. The agent shows that
// level as the one that runs ("Low (configured)"), selects no option, and never stores it, also after a turn.
piTest('runs the thinking level of the Pi settings for a new agent', async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await withPiSettings(leapmuxServer.agentEnv, { defaultThinkingLevel: PI_SETTINGS_LEVEL }, async () => {
    await withUnsetEffortWorker(native, async (context) => {
      await openNativeAgent(context, {
        overrides: {
          model: MOCK_MODELS.zai,
          optionValues: { effort: '' },
        },
      })
      await waitForObservedEffort(context, PI_SETTINGS_LEVEL)
      await expectSettingsChip(page, 'Low (configured)')
      const request = await sendNativeAnswer(context, 'Reply once at the level of the settings.', 'Pi answered at the settings level.')
      expect(request.body).toMatchObject({ model: MOCK_MODELS.zai, reasoning_effort: PI_SETTINGS_LEVEL })
      await waitForObservedEffort(context, PI_SETTINGS_LEVEL)
    })
  })
})

/**
 * Wait until the Worker reports `level` as the level that runs for an effort that nobody chose, and return the agent.
 * The effort stays unstored: the group has no current value, only the observed one.
 */
async function waitForObservedEffort(context: ManagedNativeScenarioContext, level: string): Promise<AgentInfo> {
  return retryUntilPass(async () => {
    const agent = await currentNativeAgent(context)
    const effort = nativeOptionGroup(agent, 'effort')
    expect(effort?.currentValue ?? '', 'the Worker stores no effort that nobody chose').toBe('')
    expect(effort?.observedValue, 'the Worker reports the level that Pi runs').toBe(level)
    return agent
  })
}

/**
 * Run `use` while the Pi settings hold `changes` over their run values. Pi reads the file when it starts.
 * `agentEnv` is the agent environment of the run, which locates the settings.
 */
async function withPiSettings(agentEnv: Record<string, string>, changes: Record<string, unknown>, use: () => Promise<void>): Promise<void> {
  const configRoot = agentEnv.PI_CODING_AGENT_DIR
  if (!configRoot)
    throw new Error('The settings scenario needs an isolated Pi agent directory.')
  const path = join(configRoot, 'settings.json')
  const settings: unknown = JSON.parse(readFileSync(path, 'utf8'))
  if (!isObject(settings))
    throw new Error('The settings scenario needs the isolated Pi settings.')
  await withNativeConfigurationFile({
    path,
    content: JSON.stringify({
      ...settings,
      ...changes,
    }),
    runDir: getGlobalState().tmpDir,
  }, use)
}

/**
 * Run `use` against a private Worker that has no operator default effort.
 * The suite Workers set `LEAPMUX_PI_DEFAULT_EFFORT`, which gives every new agent a pinned effort. An empty value reads
 * as unset, so an agent of this Worker opens with no effort.
 */
async function withUnsetEffortWorker(native: ManagedNativeScenarioContext, use: (context: ManagedNativeScenarioContext) => Promise<void>): Promise<void> {
  await withNativeWorker(
    native.leapmuxServer,
    {
      dataDirPrefix: 'pi-unset-effort-worker',
      workerName: 'Pi unset effort Worker',
      env: { LEAPMUX_PI_DEFAULT_EFFORT: '' },
    },
    async ({ server }) => {
      await use({ ...native, leapmuxServer: server })
    },
  )
}
