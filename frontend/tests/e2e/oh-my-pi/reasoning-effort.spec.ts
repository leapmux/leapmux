import type { MockModelRule } from '../helpers/mockModelScript'
import type { ModelScript } from '../helpers/modelScriptFixture'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { isObject } from '../../../src/lib/jsonPick'
import { MOCK_MODELS, MOCK_PROVIDER_IDS, OH_MY_PI_ALT_MODEL_ID, OH_MY_PI_ALT_MODEL_WIRE_ID } from '../helpers/mockAgentEnvironment'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { withNativeConfigurationFile } from '../helpers/nativeConfigurationFile'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { currentNativeAgent, nativeOptionGroup } from '../helpers/nativeScenario'
import { exerciseEffortModelRoundTrip, exerciseModelSwitchKeepsOption, exerciseNativeOption, waitForNativeOptionApplied } from '../helpers/nativeSettings'
import { withNativeWorker } from '../helpers/nativeWorker'
import { waitForWorkerConnection } from '../helpers/nativeWorkerRestart'
import { ohMyPiAgentDirectory } from '../helpers/ohMyPiEnvironment'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { getGlobalState } from '../helpers/server'
import { ARITHMETIC_ANSWER_TEXT, ARITHMETIC_PROMPT, chooseSettingsOption, expectAssistantAnswer, expectSettingsChip, expectSettingsOptionChosen, sendMessage, waitForAgentIdle, waitForNativeSettingsHydrated, waitForSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { OH_MY_PI_YOLO, ohMyPiTest } from '../ohmypi-fixtures'
import { restartWorker, stopWorker } from '../process-control-fixtures'
import { createProviderProcessTest } from '../provider-fixture-factory'
import { nativeContext, OH_MY_PI_AGENT } from './scenarios'

/**
 * The selected effort must reach an actual native request. The setting must survive a page reload.
 *
 * The Worker drives `omp --mode rpc-ui` through its JSON Lines protocol.
 *
 * `set_thinking_level` changes native effort live. The approval mode changes at launch, so its change restarts the agent.
 * `oh-my-pi/mode.spec.ts` proves the approval mode itself, and `oh-my-pi/bypass-permissions-shortcut.spec.ts` proves
 * Bypass. This test proves that the thinking level survives the restart of a mode change.
 */
ohMyPiTest('applies Oh My Pi settings, keeps them over a restart and a reload, and sends the thinking level', async ({ native }) => {
  const { page, modelScript } = native
  await waitForSettingsHydrated(page)
  // The fixture opens the agent in omp's Yolo mode.
  await expectSettingsChip(page, 'Yolo')

  await chooseSettingsOption(page, 'effort-low')
  await waitForSettingsIdle(page)
  await expectSettingsChip(page, 'Low')

  // A new approval mode restarts omp with the new `--approval-mode`.
  await chooseSettingsOption(page, 'permissionMode-always-ask')
  await waitForSettingsIdle(page)
  await expectSettingsChip(page, 'Always Ask')
  await expectSettingsChip(page, 'Low')

  await page.reload()
  await waitForSettingsHydrated(page)
  await expectSettingsChip(page, 'Always Ask')
  await expectSettingsChip(page, 'Low')

  // The thinking level reaches the model after the restart.
  const lowStep = await modelScript.queue({ text: ARITHMETIC_ANSWER_TEXT })
  await sendMessage(page, modelScript.prompt(ARITHMETIC_PROMPT))
  await modelScript.waitForSteps(lowStep + 1)
  await waitForAgentIdle(page)
  await expectAssistantAnswer(page)
  expect((await modelScript.requestAt(lowStep)).body).toHaveProperty('reasoning_effort', 'low')
})

ohMyPiTest('sends low native effort before and after reload', async ({ native }) => {
  await exerciseNativeOption(native, {
    groupId: 'effort',
    value: 'low',
    nativeProof: (request) => {
      expect(request.body).toHaveProperty('reasoning_effort', 'low')
    },
  })
})

// omp keeps the thinking level between reasoning models, and LeapMux folds the level that omp reports.
ohMyPiTest('keeps the chosen effort after a model switch and a reload', async ({ native }) => {
  await exerciseModelSwitchKeepsOption(native, {
    kept: { groupId: 'effort', value: 'low' },
    model: OH_MY_PI_ALT_MODEL_ID,
    nativeProof: (request) => {
      expect(JSON.stringify(request.body)).toContain(`"model":"${OH_MY_PI_ALT_MODEL_WIRE_ID}"`)
      expect(request.body).toMatchObject({ reasoning_effort: 'low' })
    },
  })
})

// The alternate model lacks Max. omp keeps Max as its configured level: it runs the alternate model at Xhigh, the
// highest level that model offers, and it runs the default model at Max again when the model returns. LeapMux shows
// the level that omp reports (`ohmypi/settings.go`, `handleThinkingLevelChanged`), and the next request carries Max.
ohMyPiTest('keeps the configured level over a round trip through a model without it', async ({ native }) => {
  await exerciseEffortModelRoundTrip(native, {
    effortGroupId: 'effort',
    model: `${MOCK_PROVIDER_IDS.ohMyPi}/${MOCK_MODELS.ohMyPi}`,
    chosen: 'max',
    via: OH_MY_PI_ALT_MODEL_ID,
    viaEfforts: [
      'auto',
      'xhigh',
      'high',
      'medium',
      'low',
      'minimal',
      'off',
    ],
    settled: 'max',
    nativeProof: request => expect(request.body).toMatchObject({ model: MOCK_MODELS.ohMyPi, reasoning_effort: 'max' }),
  })
})

/**
 * omp's own auto asks a judge model before each user prompt and runs the level that the judge chooses. omp asks the
 * mock through a text judge: the system prompt states the level question, and the answer is one level. Low keeps the
 * judged level apart from the pinned High and from the level that omp runs for the model by itself.
 */
const OH_MY_PI_AUTO_THINKING_JUDGE: MockModelRule = {
  name: 'omp-auto-thinking-judge',
  when: { system: 'The state is a user\'s request to a coding agent' },
  respond: { text: 'low' },
}

/** The levels of omp other than its own auto. */
const OH_MY_PI_LEVEL = /^(?:off|minimal|low|medium|high|xhigh|max)$/

/** Open overrides that remove the pinned effort, so the agent opens as one that nobody chose an effort for. */
const UNSET_EFFORT = {
  optionValues: {
    ...OH_MY_PI_YOLO.optionValues,
    effort: '',
  },
}

const ohMyPiProcessTest = createProviderProcessTest({ agent: OH_MY_PI_AGENT, nativeContext, openOptions: OH_MY_PI_YOLO })

// Auto is omp's own auto, which `set_thinking_level` selects live. omp keeps it across a model switch, and the
// relaunch after a Worker restart states it with `--thinking auto`, so each prompt runs the level that the judge chose.
ohMyPiProcessTest('runs omp\'s own auto live, and keeps it over a model switch and a Worker restart', async ({ native, page, separateHubWorker }) => {
  const judgedPrompts = await scriptOhMyPiJudge(native.modelScript)
  await waitForNativeSettingsHydrated(page)

  await chooseSettingsOption(page, 'effort-auto')
  await waitForSettingsIdle(page)
  await waitForNativeOptionApplied(native, 'effort', 'auto')
  await expectSettingsOptionChosen(page, 'effort-auto')
  const live = await sendNativeAnswer(native, 'Reply once at the level that omp judged.', 'omp answered at the judged level.')
  expect(live.body).toMatchObject({ model: MOCK_MODELS.ohMyPi, reasoning_effort: 'low' })
  expect(await judgedPrompts(), 'omp asked the judge before the prompt').toBe(1)

  await chooseSettingsOption(page, `model-${OH_MY_PI_ALT_MODEL_ID}`)
  await waitForSettingsIdle(page)
  await waitForNativeOptionApplied(native, 'model', OH_MY_PI_ALT_MODEL_ID)
  await expectSettingsOptionChosen(page, 'effort-auto')
  const switched = await sendNativeAnswer(native, 'Reply once after the model switch.', 'omp answered on the other model.')
  expect(switched.body).toMatchObject({ model: OH_MY_PI_ALT_MODEL_WIRE_ID, reasoning_effort: 'low' })
  expect(await judgedPrompts(), 'omp kept its auto over the switch').toBe(2)

  await stopWorker(separateHubWorker)
  await waitForWorkerConnection(page, false)
  await restartWorker(separateHubWorker)
  await waitForWorkerConnection(page, true)
  await expectSettingsOptionChosen(page, 'effort-auto')
  const relaunched = await sendNativeAnswer(native, 'Reply once after the restart.', 'omp answered after the restart.')
  expect(relaunched.body).toMatchObject({ model: OH_MY_PI_ALT_MODEL_WIRE_ID, reasoning_effort: 'low' })
  expect(await judgedPrompts(), 'the relaunch runs omp\'s auto again').toBe(3)
  await expectSettingsOptionChosen(page, 'effort-auto')
})

// An agent that nobody chose an effort for states no level, so omp chooses the level from its configuration and the
// model. The agent shows that level as the one that runs ("<Level> (configured)"), selects no option, never stores it,
// and the next request runs it.
ohMyPiTest('shows the thinking level that omp runs for a new agent', async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await withUnsetEffortWorker(native, async (context) => {
    await openNativeAgent(context, { overrides: UNSET_EFFORT })
    const { level, name } = await waitForObservedEffort(context, OH_MY_PI_LEVEL)
    await expectSettingsChip(page, `${name} (configured)`)
    const request = await sendNativeAnswer(context, 'Reply once at the level that omp chose.', 'omp answered at its own level.')
    expect(request.body).toMatchObject({ model: MOCK_MODELS.ohMyPi, reasoning_effort: level })
    await waitForObservedEffort(context, OH_MY_PI_LEVEL)
  })
})

// A configuration of omp that selects its own auto makes omp run its auto for an agent that states no level. omp then
// reports `auto`, which nobody chose in LeapMux, so the agent shows "Auto (configured)", selects no option and stores
// nothing, and each prompt runs the level that the judge chose.
ohMyPiTest('shows Auto as configured for a new agent when the omp configuration selects omp\'s own auto', async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  const judgedPrompts = await scriptOhMyPiJudge(modelScript)
  await withOhMyPiConfiguration(leapmuxServer.agentEnv, { defaultThinkingLevel: 'auto' }, async () => {
    await withUnsetEffortWorker(native, async (context) => {
      await openNativeAgent(context, { overrides: UNSET_EFFORT })
      await waitForObservedEffort(context, /^auto$/)
      await expectSettingsChip(page, 'Auto (configured)')
      const request = await sendNativeAnswer(context, 'Reply once at the level that omp judged.', 'omp answered at the judged level.')
      expect(request.body).toMatchObject({ model: MOCK_MODELS.ohMyPi, reasoning_effort: 'low' })
      expect(await judgedPrompts(), 'omp asked the judge before the prompt').toBe(1)
      await waitForObservedEffort(context, /^auto$/)
    })
  })
})

/**
 * Wait until the Worker reports a level that matches `level` as the one that runs for an effort that nobody chose,
 * and return it with its menu name. The effort stays unstored: the group has no current value, only the observed one.
 */
async function waitForObservedEffort(context: ManagedNativeScenarioContext, level: RegExp): Promise<{ level: string, name: string }> {
  return retryUntilPass(async () => {
    const effort = nativeOptionGroup(await currentNativeAgent(context), 'effort')
    expect(effort?.currentValue ?? '', 'the Worker stores no effort that nobody chose').toBe('')
    const observed = effort?.observedValue ?? ''
    expect(observed, 'the Worker reports the level that omp runs').toMatch(level)
    return { level: observed, name: effort?.options.find(option => option.id === observed)?.name ?? observed }
  })
}

/**
 * Answer the judge of omp's own auto for the prompts of `modelScript`, and return a function that counts the questions
 * that the judge answered. omp puts the prompt in the state of its question, so the scenario marker of the prompt sends
 * the question to the test's own scenario (see `newScenarioID`).
 */
async function scriptOhMyPiJudge(modelScript: ModelScript): Promise<() => Promise<number>> {
  await modelScript.rule(OH_MY_PI_AUTO_THINKING_JUDGE)
  return async () => (await modelScript.status()).ruleMatches[OH_MY_PI_AUTO_THINKING_JUDGE.name] ?? 0
}

/**
 * Run `use` while the profile configuration of omp holds `changes` over its run values. A launch reads the file.
 * `agentEnv` is the agent environment of the run, which locates the profile.
 */
async function withOhMyPiConfiguration(agentEnv: Record<string, string>, changes: Record<string, unknown>, use: () => Promise<void>): Promise<void> {
  const { HOME: home, OMP_PROFILE: profile } = agentEnv
  if (!home || !profile)
    throw new Error('The configuration scenario needs a private Oh My Pi profile.')
  const path = join(ohMyPiAgentDirectory(home, profile), 'config.yml')
  const config: unknown = JSON.parse(readFileSync(path, 'utf8'))
  if (!isObject(config))
    throw new Error('The configuration scenario needs the native configuration of omp.')
  await withNativeConfigurationFile({
    path,
    content: JSON.stringify({
      ...config,
      ...changes,
    }),
    runDir: getGlobalState().tmpDir,
  }, use)
}

/**
 * Run `use` against a private Worker that has no operator default effort.
 * The suite Workers set `LEAPMUX_OHMYPI_DEFAULT_EFFORT`, which gives every new agent a pinned effort. An empty value
 * reads as unset, so an agent of this Worker opens with no effort.
 */
async function withUnsetEffortWorker(native: ManagedNativeScenarioContext, use: (context: ManagedNativeScenarioContext) => Promise<void>): Promise<void> {
  await withNativeWorker(
    native.leapmuxServer,
    {
      dataDirPrefix: 'omp-unset-effort-worker',
      workerName: 'Oh My Pi unset effort Worker',
      env: { LEAPMUX_OHMYPI_DEFAULT_EFFORT: '' },
    },
    async ({ server }) => {
      await use({ ...native, leapmuxServer: server })
    },
  )
}
