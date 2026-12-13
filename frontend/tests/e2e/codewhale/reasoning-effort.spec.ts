import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { codewhaleTest } from '../codewhale-fixtures'
import { CODEWHALE_VISION_MODEL_ID } from '../helpers/mockAgentEnvironment'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { assertPrivateNativePath } from '../helpers/nativePrivatePath'
import { chooseNativeModel, exerciseModelSwitchKeepsOption, exerciseNativeOption, exerciseRestoredNativeOption, waitForNativeOptionApplied } from '../helpers/nativeSettings'
import { withNativeWorker } from '../helpers/nativeWorker'
import { createTestDirectory } from '../helpers/runDirectory'
import { getGlobalState } from '../helpers/server'
import { uniqueMarker } from '../helpers/shellArguments'
import { chooseSettingsOption, expectSettingsOptionChosen, expectUnsetEffortChip, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { nativeContext } from './scenarios'

/** Open overrides that remove any pinned effort, so the agent opens as one that nobody chose an effort for. */
const UNSET_EFFORT = {
  optionValues: { effort: '' },
}

/** The level that the private Codewhale configuration of the tests below sets. No turn runs it by default. */
const CONFIGURED_EFFORT = 'low'

/** The tier that Codewhale's own `auto` runs: its declared automatic tier, High, which the DeepSeek route keeps. */
const AUTO_TIER = 'high'

/**
 * Run `use` against a private Worker whose agents read a Codewhale configuration with `reasoning_effort` set to
 * {@link CONFIGURED_EFFORT}, and whose new agents have no operator default effort.
 *
 * The HTTP runtime reads its configuration from `CODEWHALE_CONFIG_PATH` and never merges a project file
 * (`workspace-trust.spec.ts`). The file is the isolated configuration with the key prepended, because a TOML key after
 * a table header belongs to that table.
 */
async function withConfiguredEffortWorker(native: ManagedNativeScenarioContext, use: (context: ManagedNativeScenarioContext) => Promise<void>): Promise<void> {
  const configHome = native.leapmuxServer.agentEnv?.CODEWHALE_HOME
  if (!configHome)
    throw new Error('The configured Codewhale effort test requires the isolated native configuration directory.')
  assertPrivateNativePath(configHome, getGlobalState().tmpDir)
  const directory = createTestDirectory('codewhale-configured-effort-')
  const config = join(directory, 'config.toml')
  writeFileSync(config, `reasoning_effort = "${CONFIGURED_EFFORT}"\n${readFileSync(join(configHome, 'config.toml'), 'utf8')}`, { mode: 0o600 })
  await withNativeWorker(native.leapmuxServer, {
    dataDirPrefix: 'codewhale-configured-effort-worker',
    workerName: 'Codewhale configured effort Worker',
    env: { LEAPMUX_CODEWHALE_DEFAULT_EFFORT: '', CODEWHALE_CONFIG_PATH: config },
    privateDirectories: [directory],
  }, async ({ server }) => {
    await use({ ...native, leapmuxServer: server })
  })
}

codewhaleTest.describe('Codewhale settings', () => {
  // The native catalog gives every tested route the same effort vocabulary.
  // It ignores reasoning=false and reasoning_effort="unsupported" in the private cache.
  // Thus this environment cannot offer a model that hides effort or lacks a selected level.
  // The runtime takes the effort per turn, so the model request is where the choice must arrive.
  codewhaleTest('sends the chosen effort with the next turn', async ({ native }) => {
    await exerciseNativeOption(native, {
      groupId: 'effort',
      value: 'high',
      nativeProof: request => expect(request.body).toHaveProperty('reasoning_effort', 'high'),
    })
  })
})

// The effort belongs to LeapMux, and the next turn sends it. Nothing in the runtime may reset it on a model switch.
codewhaleTest('keeps the chosen effort after a model switch and a reload', async ({ native }) => {
  await exerciseModelSwitchKeepsOption(native, {
    kept: { groupId: 'effort', value: 'high' },
    model: CODEWHALE_VISION_MODEL_ID,
    nativeProof: (request) => {
      expect(request.body).toHaveProperty('model', CODEWHALE_VISION_MODEL_ID)
      expect(request.body).toHaveProperty('reasoning_effort', 'high')
    },
  })
})

// An agent that nobody chose an effort for states none, so the runtime runs the `reasoning_effort` of its
// configuration. The runtime reports no level, so the chip states that the configuration decides.
codewhaleTest('runs the configured level for a new agent with no effort', async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await withConfiguredEffortWorker(native, async (context) => {
    await openNativeAgent(context, { overrides: UNSET_EFFORT })
    await waitForNativeSettingsHydrated(context.page)
    await waitForNativeOptionApplied(context, 'effort', '')
    await expectUnsetEffortChip(context.page)
    const request = await sendNativeAnswer(context, 'Reply once at the configured level.', `The configured level reached this turn: ${uniqueMarker('CONFIGURED')}.`)
    expect(request.body).toHaveProperty('reasoning_effort', CONFIGURED_EFFORT)
  })
})

// Auto sends Codewhale's own `auto` tier with each turn, which overrides the configuration, live. The effort belongs to
// LeapMux, so Auto stays after a model switch and a reload, and each turn states it again.
codewhaleTest('applies Auto live as Codewhale\'s automatic tier and keeps it after a model switch and a reload', async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await withConfiguredEffortWorker(native, async (context) => {
    await openNativeAgent(context, { overrides: UNSET_EFFORT })
    await waitForNativeSettingsHydrated(page)
    const before = await waitForNativeOptionApplied(context, 'effort', '')

    await chooseSettingsOption(page, 'effort-auto')
    await waitForSettingsIdle(page)
    const auto = await waitForNativeOptionApplied(context, 'effort', 'auto')
    expect(auto.agentSessionId, 'Auto applies without a new session').toBe(before.agentSessionId)
    await expectSettingsOptionChosen(page, 'effort-auto')
    const first = await sendNativeAnswer(context, 'Reply once at Auto.', `Auto reached this turn: ${uniqueMarker('AUTO')}.`)
    expect(first.body).toHaveProperty('reasoning_effort', AUTO_TIER)

    await chooseNativeModel(context, CODEWHALE_VISION_MODEL_ID)
    await waitForNativeOptionApplied(context, 'effort', 'auto')
    await expectSettingsOptionChosen(page, 'effort-auto')
    const switched = await sendNativeAnswer(context, 'Reply once at Auto after the switch.', `Auto reached the new model: ${uniqueMarker('AUTOSWITCH')}.`)
    expect(switched.body).toMatchObject({ model: CODEWHALE_VISION_MODEL_ID, reasoning_effort: AUTO_TIER })

    await exerciseRestoredNativeOption(context, {
      groupId: 'effort',
      value: 'auto',
      nativeProof: request => expect(request.body).toMatchObject({ model: CODEWHALE_VISION_MODEL_ID, reasoning_effort: AUTO_TIER }),
    })
  })
})
