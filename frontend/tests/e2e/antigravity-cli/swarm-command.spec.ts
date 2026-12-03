import type { Locator } from '@playwright/test'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { expect } from '@playwright/test'
import { AgentInputState, AgentProvider, AgentStatus, BackgroundTaskKind, QueueHeadDispatch } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { escapeRegExp } from '../../../src/lib/regexp'
import { agentOpenOptions } from '../agentSettings'
import { antigravityTest } from '../antigravity-fixtures'
import { CLAUDE_AGENT } from '../claude-code/scenarios'
import { openAgentViaAPI } from '../helpers/api'
import { finishCleanup, withCleanup } from '../helpers/cleanup'
import { mintCLITokenForAdmin, runCLI } from '../helpers/cli'
import { lastUserText } from '../helpers/mockModelScript'
import { readNativeInputQueue } from '../helpers/nativeInputQueueIdle'
import { currentNativeAgent, nativeAgentById, selectedAgentTabId } from '../helpers/nativeScenario'
import { readNativeSidebarSnapshot } from '../helpers/nativeSidebarSnapshot'
import { waitForWorkerConnection } from '../helpers/nativeWorkerRestart'
import { antigravityPostMessageToolCall, antigravitySwarmToolCall, bashToolCall } from '../helpers/providerToolCalls'
import { newProviderWorkingDir } from '../helpers/providerWorkingDir'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { printfMarkerCommand, quotePosixShellArgument, uniqueMarker } from '../helpers/shellArguments'
import { queuedInputRow, steerButton } from '../helpers/steer'
import { backgroundTaskRows, expandBackgroundTasksSection, expectRowBecomesFinal, openChildTabFromRow } from '../helpers/subagentRegistry'
import { assistantBubbles, chooseSettingsOption, messageContents, sendMessage, tabById, toolCallRow, waitForAgentIdle, waitForAgentStarted, waitForSettingsIdle } from '../helpers/ui'
import { expectRowsInWorkflowGroup, workflowGroupHeading } from '../helpers/workflowGrouping'
import { ensureWorkerOnline, restartWorker, stopWorker, waitForWorkerOffline } from '../process-control-fixtures'
import { createProviderProcessTest } from '../provider-fixture-factory'
import { ANTIGRAVITY_AGENT, nativeContext } from './scenarios'

/**
 * Send `/swarm <task>` from the composer. The language server lists `swarm` as a skill command, and the agent becomes
 * the coordinator of a native swarm only when the model receives the swarm skill with the task.
 */
async function sendSwarmCommand(context: ManagedNativeScenarioContext, task: string): Promise<void> {
  await sendMessage(context.page, `/swarm ${context.modelScript.prompt(task)}`)
}

/** Switch the agent to Bypass, so the Worker answers each permission of the coordinator and of its workers. */
async function chooseBypass(context: ManagedNativeScenarioContext): Promise<void> {
  await chooseSettingsOption(context.page, 'permissionMode-bypass')
  await waitForSettingsIdle(context.page)
}

/** One worker of a scripted swarm: its name, the brief that routes its turns, and the call that adds it. */
interface SwarmWorker {
  name: string
  prompt: string
  addCallId: string
}

function swarmWorker(name: string, marker: string): SwarmWorker {
  return { name, prompt: `SWARM${name.toUpperCase()}${marker}`, addCallId: `antigravity-swarm-add-${name}-${marker}` }
}

/** The call by which the coordinator adds the worker. The brief reaches the worker in its first message. */
function addWorkerCall(context: ManagedNativeScenarioContext, worker: SwarmWorker) {
  return antigravitySwarmToolCall(worker.addCallId, {
    action: 'add',
    name: worker.name,
    brief: context.modelScript.prompt(`${worker.prompt}: do your part, then report.`),
  })
}

/** The sidebar row of the worker, by its name. */
function workerRow(context: ManagedNativeScenarioContext, worker: SwarmWorker): Locator {
  return backgroundTaskRows(context.page, { kind: 'subagent' }).filter({ hasText: worker.name })
}

/** The child agent of the worker, read from the Worker's registry. */
async function workerChildAgentId(context: ManagedNativeScenarioContext, coordinatorId: string, worker: SwarmWorker): Promise<string> {
  let childAgentId = ''
  await retryUntilPass(async () => {
    const snapshot = await readNativeSidebarSnapshot(context, coordinatorId)
    childAgentId = snapshot.backgroundTasks.find(task => task.kind === BackgroundTaskKind.SUBAGENT && task.title === worker.name)?.childAgentId ?? ''
    expect(childAgentId, `the Worker registers the swarm worker ${worker.name}`).not.toBe('')
  })
  return childAgentId
}

/**
 * Since agy 1.5.13 the swarm skill is hidden from the model (`disable-model-invocation`), so `/swarm` is the one way to
 * start a swarm. The language server states a skill command to the model as a `<SKILL>` mention of the skill's file,
 * and it renders that mention only from the full command that `GetSlashCommands` returned. A command that states its
 * name alone reaches the model as the literal text `/swarm`, and the coordinator never learns the swarm skill.
 */
antigravityTest('hands the native swarm skill to the model for a /swarm prompt', async ({ native }) => {
  const { page, modelScript } = native
  const task = `SWARMTASK${uniqueMarker()}: split the work across a swarm.`
  const answer = 'The coordinator read the swarm skill.'
  const start = await modelScript.queue({ text: answer })
  await sendSwarmCommand(native, task)
  await modelScript.waitForSteps(start + 1)
  await waitForAgentIdle(page)
  const request = await modelScript.requestAt(start)
  const prompt = lastUserText(request.protocol, request.body)
  expect(prompt, 'the task follows the command after its space').toContain(`/swarm ${task}`)
  expect(prompt, 'the coordinator receives the swarm skill').toMatch(/<SKILL>.*\/native_swarm\/SKILL\.md<\/SKILL>/s)
  await expect(assistantBubbles(page).filter({ hasText: answer }).first()).toBeVisible()
})

/**
 * `swarm add` starts each worker in a conversation of its own, which only the step's agent card states. A worker asks
 * each permission in its own conversation, so a Worker that does not stream the worker never sees the permission of
 * its first command, and the command never runs, even in Bypass. In Bypass, the Worker must answer that permission,
 * and LeapMux must show each worker as a child of its coordinator, in one group headed by the swarm's title.
 */
antigravityTest('streams the native swarm workers under their coordinator, with a command that Bypass approves, across a reload', async ({ native }) => {
  const { page, modelScript } = native
  await chooseBypass(native)
  const coordinator = await currentNativeAgent(native)
  const marker = uniqueMarker()
  const title = `Probe swarm ${marker}`
  const prober = swarmWorker('prober', marker)
  const checker = swarmWorker('checker', marker)
  const outputPrefix = `SWARMOUT${marker}`
  // printf joins the prefix and the value, so the output appears in no request before the command runs.
  const output = `${outputPrefix}7`
  const commandCallId = `antigravity-swarm-command-${marker}`
  const postCallId = `antigravity-swarm-post-${marker}`
  const report = `@coordinator [done] SWARMREPORT${marker}`
  const commandRule = 'the prober runs its command'
  const postRule = 'the prober posts its report'
  await modelScript.rule(
    {
      name: commandRule,
      when: { user: prober.prompt },
      respond: {
        toolCalls: [
          bashToolCall(native.provider, commandCallId, printfMarkerCommand(outputPrefix, 7)),
        ],
      },
      once: true,
    },
    {
      // Only a command that ran puts its output in a request, so this turn proves that Bypass answered the permission.
      name: postRule,
      priority: 'high',
      when: {
        user: prober.prompt,
        body: escapeRegExp(output),
      },
      respond: {
        toolCalls: [
          // `main` is the channel that every swarm board opens with; a post to a channel that nobody opened fails.
          antigravityPostMessageToolCall(postCallId, { text: report, channel: 'main' }),
        ],
      },
      once: true,
    },
    {
      name: 'the prober ends its turn',
      when: { userHistory: prober.prompt },
      respond: { text: 'The prober waits on the board.' },
    },
    {
      name: 'the checker ends its turn',
      when: { userHistory: checker.prompt },
      respond: { text: 'The checker waits on the board.' },
    },
  )
  // The post wakes the coordinator, and a swarm member that ends its turn waits on the board, where the language server
  // can wake it again by itself. The number of those turns is the language server's own.
  await modelScript.fallback({ text: 'The coordinator reads the board.' })
  const coordinatorAnswer = 'The swarm workers run.'
  const start = await modelScript.queue(
    {
      toolCalls: [
        antigravitySwarmToolCall(`antigravity-swarm-title-${marker}`, { action: 'title', title }),
        addWorkerCall(native, prober),
        addWorkerCall(native, checker),
      ],
    },
    { text: coordinatorAnswer },
  )
  await sendSwarmCommand(native, `SWARMTASK${marker}: run two workers.`)
  await modelScript.waitForSteps(start + 2)
  await expect(assistantBubbles(page).filter({ hasText: coordinatorAnswer }).first()).toBeVisible()
  await expect.poll(async () => (await modelScript.status()).ruleMatches[postRule] ?? 0, { message: 'the prober ran its command' }).toBe(1)
  const proberAgentId = await workerChildAgentId(native, coordinator.id, prober)
  const checkerAgentId = await workerChildAgentId(native, coordinator.id, checker)
  expect(proberAgentId, 'each worker has an agent of its own').not.toBe(checkerAgentId)

  const proveGroupAndCards = async () => {
    await expandBackgroundTasksSection(page)
    const rows = [
      workerRow(native, prober),
      workerRow(native, checker),
    ]
    for (const row of rows) {
      await expectRowBecomesFinal(page, row)
      await expect(row).toHaveAttribute('data-status', 'succeeded')
    }
    await expectRowsInWorkflowGroup(rows, new RegExp(escapeRegExp(title)))
    // Each add call names its own worker, and its result holds that worker's card alone.
    for (const worker of [prober, checker]) {
      await expect(toolCallRow(page, worker.addCallId, 'request')).toContainText(worker.name)
      const cards = toolCallRow(page, worker.addCallId).getByTestId('agent-run-open')
      await expect(cards).toHaveCount(1)
      await expect(cards).toHaveText(worker.name)
    }
  }
  const proveWorkerTranscript = async () => {
    await expect(toolCallRow(page, commandCallId)).toContainText(output)
    // The post's request states its text and channel; the row that draws them depends on whether its open frame landed.
    const post = toolCallRow(page, postCallId, 'request').or(toolCallRow(page, postCallId))
    await expect(post.filter({ hasText: report }).first()).toBeVisible()
    await expect(post.filter({ hasText: '#main' }).first()).toBeVisible()
  }
  await waitForAgentIdle(page)
  await proveGroupAndCards()
  await page.reload()
  await proveGroupAndCards()

  // Each add row's card opens the tab of its own worker.
  await toolCallRow(page, checker.addCallId).getByTestId('agent-run-open').filter({ hasText: checker.name }).click()
  await expect.poll(() => selectedAgentTabId(page), { message: 'the checker card opens the checker tab' }).toBe(checkerAgentId)
  await tabById(page, coordinator.id).click()
  await toolCallRow(page, prober.addCallId).getByTestId('agent-run-open').filter({ hasText: prober.name }).click()
  await expect.poll(() => selectedAgentTabId(page), { message: 'the prober card opens the prober tab' }).toBe(proberAgentId)
  await proveWorkerTranscript()
  await page.reload()
  await proveWorkerTranscript()
})

/**
 * `swarm kill` of a worker in a turn cancels the turn. The Worker must close the worker's row as stopped, retire its
 * stream so its held answer reaches no one, and draw the coordinator's kill call with the worker's card.
 */
antigravityTest('stops a native swarm worker that its coordinator kills mid-turn', async ({ native }) => {
  const { page, modelScript } = native
  await chooseBypass(native)
  const marker = uniqueMarker()
  const prober = swarmWorker('prober', marker)
  const workerGate = `antigravity-swarm-worker-${marker.slice(-12)}`
  const killGate = `antigravity-swarm-kill-${marker.slice(-12)}`
  const killCallId = `antigravity-swarm-kill-${marker}`
  const outputPrefix = `SWARMKILLED${marker}`
  const reportRule = 'the killed worker reports its command'
  await modelScript.rule(
    {
      name: 'the worker holds its turn',
      when: { user: prober.prompt },
      respond: {
        toolCalls: [
          bashToolCall(native.provider, `antigravity-swarm-killed-command-${marker}`, printfMarkerCommand(outputPrefix, 7)),
        ],
        gate: workerGate,
      },
      once: true,
    },
    {
      name: reportRule,
      priority: 'high',
      when: {
        userHistory: prober.prompt,
        body: escapeRegExp(`${outputPrefix}7`),
      },
      respond: { text: 'The killed worker ran its command.' },
      once: true,
    },
  )
  // The language server can wake the coordinator when the killed worker ends, and the number of such turns is its own.
  await modelScript.fallback({ text: 'The coordinator saw the worker end.' })
  modelScript.allowUnconsumed('the held answer of the killed worker reaches no one')
  await withCleanup(async () => {
    const start = await modelScript.queue(
      {
        toolCalls: [
          addWorkerCall(native, prober),
        ],
      },
      // The kill waits in the same turn until the worker's turn holds, so no user prompt comes in between.
      {
        toolCalls: [
          antigravitySwarmToolCall(killCallId, { action: 'kill', name: prober.name }),
        ],
        gate: killGate,
      },
      { text: 'The coordinator killed the worker.' },
    )
    await sendSwarmCommand(native, `SWARMTASK${marker}: run one worker, then kill it.`)
    await modelScript.waitForGate(workerGate)
    await expandBackgroundTasksSection(page)
    const row = workerRow(native, prober)
    await expect(row).toHaveAttribute('data-status', 'running')
    await modelScript.waitForGate(killGate)
    await modelScript.releaseGate(killGate)
    await modelScript.waitForSteps(start + 3)
    await waitForAgentIdle(page)
    const killRow = toolCallRow(page, killCallId)
    const proveStopped = async () => {
      await expandBackgroundTasksSection(page)
      await expectRowBecomesFinal(page, row)
      await expect(row).toHaveAttribute('data-status', 'stopped')
      // The card states the worker and its outcome. agy's native text of a kill names the worker too, but never in
      // the card's words, so a kill row that keeps its native text fails here.
      await expect(killRow.getByTestId('agent-run-open')).toHaveText(prober.name)
      await expect(killRow).toContainText(`Agent "${prober.name}" killed`)
    }
    await proveStopped()
    // The kill canceled the worker's held request, so no request waits on its gate any more, and its answer, a
    // command, never reaches the worker.
    await expect.poll(async () => (await modelScript.status()).pendingGates, { message: 'the kill canceled the held request of the worker' }).not.toContain(workerGate)
    expect(await modelScript.releaseGateIfHeld(workerGate), 'no request of the killed worker waits on its gate').toBe(false)
    expect((await modelScript.status()).ruleMatches[reportRule] ?? 0, 'the killed worker ran no command').toBe(0)
    await page.reload()
    await proveStopped()
  }, () => finishCleanup([
    modelScript.releaseGateIfHeld(workerGate),
    modelScript.releaseGateIfHeld(killGate),
  ]))
})

/**
 * A busy worker is a running background row of its coordinator, so the coordinator's queue holds the user's next
 * prompt while the coordinator is idle. Antigravity can steer, so the held prompt offers Steer and no Preempt, and
 * Steer sends it at once.
 */
antigravityTest('lets the user steer past a busy swarm worker', async ({ native }) => {
  const { page, modelScript, leapmuxServer } = native
  await chooseBypass(native)
  const coordinator = await currentNativeAgent(native)
  const marker = uniqueMarker()
  const prober = swarmWorker('prober', marker)
  const workerGate = `antigravity-swarm-busy-${marker.slice(-12)}`
  const steerPrompt = `SWARMSTEER${marker}`
  const steerAnswer = `SWARMSTEERANSWER${marker}`
  await modelScript.rule(
    {
      name: 'the worker holds its turn',
      when: { user: prober.prompt },
      respond: { text: 'The worker finished its part.', gate: workerGate },
      once: true,
    },
    {
      name: 'the coordinator answers the steered prompt',
      when: { user: steerPrompt },
      respond: { text: steerAnswer },
      once: true,
    },
  )
  // A swarm member that ends its turn waits on the board, where the language server can wake it again by itself.
  await modelScript.fallback({ text: 'The swarm member waits on the board.' })
  await withCleanup(async () => {
    const coordinatorAnswer = 'The coordinator waits for its worker.'
    const start = await modelScript.queue({
      toolCalls: [
        addWorkerCall(native, prober),
      ],
    }, { text: coordinatorAnswer })
    await sendSwarmCommand(native, `SWARMTASK${marker}: run one worker.`)
    await modelScript.waitForGate(workerGate)
    await modelScript.waitForSteps(start + 2)
    await expect(assistantBubbles(page).filter({ hasText: coordinatorAnswer }).first()).toBeVisible()
    const readQueue = () => readNativeInputQueue(leapmuxServer, coordinator.id)
    // The coordinator's own turn must end first, or its active turn and not the worker would hold the prompt.
    await retryUntilPass(async () => {
      expect((await readQueue()).activeTurn, 'the coordinator is idle').toBe(false)
    })

    await sendMessage(page, modelScript.prompt(steerPrompt))
    await retryUntilPass(async () => {
      const queue = await readQueue()
      expect({
        activeTurn: queue.activeTurn,
        items: queue.items.filter(item => item.text.includes(steerPrompt)).map(item => ({ state: item.state, canSteer: item.canSteer })),
      }, 'the busy worker alone holds the prompt, which can steer').toEqual({
        activeTurn: false,
        items: [
          { state: AgentInputState.QUEUED, canSteer: true },
        ],
      })
    })
    // A provider that can steer offers its held head Steer, and the browser offers Preempt only for a provider that
    // cannot (`queueHeadAction`).
    expect((await nativeAgentById(native, coordinator.id))?.queueHeadDispatch).toBe(QueueHeadDispatch.STEER)
    const row = queuedInputRow(page, steerPrompt).filter({ visible: true })
    await expect(steerButton(row)).toBeVisible()
    await expect(row.getByRole('button', { name: 'Preempt', exact: true })).toHaveCount(0)
    await steerButton(row).click()
    await expect(assistantBubbles(page).filter({ hasText: steerAnswer }).first()).toBeVisible()
    await expandBackgroundTasksSection(page)
    await expect(workerRow(native, prober), 'the coordinator answered while the worker still works').toHaveAttribute('data-status', 'running')
    await modelScript.releaseGate(workerGate)
    await expectRowBecomesFinal(page, workerRow(native, prober))
  }, () => finishCleanup([
    modelScript.releaseGateIfHeld(workerGate),
  ]))
})

/**
 * An agent that sends `/swarm <task>` with `leapmux agent send` runs the command as a person who types it does:
 * LeapMux delivers the message as the sender wrote it, so the recipient's provider matches the slash command, and its
 * model receives the swarm skill. The browser and the CLI state the sender beside the message instead.
 */
antigravityTest('runs a /swarm that another agent sends', async ({ native }) => {
  const { page, modelScript, leapmuxServer } = native
  const coordinator = await currentNativeAgent(native)
  // The sender runs the CLI in its Bash tool, which Bypass runs without a prompt.
  const sender = await openAgentViaAPI(leapmuxServer, native.workspaceId, newProviderWorkingDir(CLAUDE_AGENT), {
    ...agentOpenOptions(AgentProvider.CLAUDE_CODE, {
      optionValues: { permissionMode: 'bypassPermissions' },
    }),
    title: 'Swarm sender',
  })
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  // The paused queue holds the message until the recipient's rule is registered.
  await runCLI(cli, [
    'agent',
    'queue',
    'pause',
    coordinator.id,
  ])
  const task = `SWARMTASK${uniqueMarker()}: split the work across a swarm.`
  const command = `/swarm ${modelScript.prompt(task)}`
  const start = await modelScript.queue(
    {
      toolCalls: [
        bashToolCall(AgentProvider.CLAUDE_CODE, 'send-the-swarm', `leapmux agent send ${coordinator.id} ${quotePosixShellArgument(command)}`),
      ],
    },
    { text: 'I asked the Antigravity agent to run a swarm.' },
  )
  await tabById(page, sender).click()
  await waitForAgentStarted(page)
  await sendMessage(page, modelScript.prompt('Ask the Antigravity agent to run a swarm.'))
  // The second step answers the tool result, so the CLI had finished.
  await modelScript.waitForSteps(start + 2)

  const recipientRule = 'the Antigravity agent runs the swarm command of another agent'
  const answer = 'The coordinator read the swarm skill that another agent asked for.'
  // agy also asks for a conversation title, with the raw text and no skill, so only the turn that holds the skill
  // mention takes this answer; a turn without it matches no rule and fails the test with its record.
  await modelScript.rule({
    name: recipientRule,
    once: true,
    when: {
      protocol: 'google-generative-language',
      user: [
        escapeRegExp(`/swarm ${task}`),
        escapeRegExp('/native_swarm/SKILL.md'),
      ],
    },
    respond: { text: answer },
  })
  await runCLI(cli, [
    'agent',
    'queue',
    'resume',
    coordinator.id,
  ])
  await expect.poll(async () => (await modelScript.status()).ruleMatches[recipientRule] ?? 0).toBe(1)
  const request = (await modelScript.status()).requests.find(record => record.rule === recipientRule)
  if (request === undefined)
    throw new Error('The mock holds no record of the Antigravity agent\'s request.')
  const prompt = lastUserText(request.protocol, request.body)
  expect(prompt, 'the command reaches the provider as the sender wrote it').toContain(`/swarm ${task}`)
  expect(prompt, 'the coordinator receives the swarm skill').toMatch(/<SKILL>.*\/native_swarm\/SKILL\.md<\/SKILL>/s)
  expect(prompt, 'LeapMux adds no words of its own').not.toContain('not from your operator')
  await tabById(page, coordinator.id).click()
  await expect(assistantBubbles(page).filter({ hasText: answer }).first()).toBeVisible()
})

const restartTest = createProviderProcessTest({ agent: ANTIGRAVITY_AGENT, nativeContext })

/**
 * A restart stops every worker, a fresh language server lists none of them, and a board post that revives a worker
 * states no cascade. The resumed Worker must still stream the worker, or a revived worker's first permission waits
 * forever, even in Bypass. The group keeps the swarm's title across the restart.
 */
restartTest('streams a native swarm worker that the board revives after a worker restart', async ({ native, separateHubWorker }) => {
  const { page, modelScript } = native
  await chooseBypass(native)
  const coordinator = await currentNativeAgent(native)
  const marker = uniqueMarker()
  const title = `Revived swarm ${marker}`
  const prober = swarmWorker('prober', marker)
  const firstAnswer = `SWARMFIRST${marker}`
  await modelScript.rule({
    name: 'the worker ends its first turn',
    when: { user: prober.prompt },
    respond: { text: firstAnswer },
    once: true,
  })
  // A swarm member that ends its turn waits on the board, where the language server can wake it again by itself, and
  // the revived worker's report wakes the coordinator. The number of those turns is the language server's own.
  await modelScript.fallback({ text: 'The swarm member waits on the board.' })
  const start = await modelScript.queue(
    {
      toolCalls: [
        antigravitySwarmToolCall(`antigravity-swarm-title-${marker}`, { action: 'title', title }),
        addWorkerCall(native, prober),
      ],
    },
    { text: 'The coordinator started its swarm.' },
  )
  await sendSwarmCommand(native, `SWARMTASK${marker}: run one worker.`)
  await modelScript.waitForSteps(start + 2)
  await expandBackgroundTasksSection(page)
  const row = workerRow(native, prober)
  await expectRowBecomesFinal(page, row)
  await expect(row).toHaveAttribute('data-status', 'succeeded')

  const revivePrompt = `SWARMREVIVE${marker}`
  const outputPrefix = `SWARMREVIVED${marker}`
  const commandGate = `antigravity-swarm-revived-${marker.slice(-12)}`
  const reportRule = 'the revived worker reports after its command'
  await withCleanup(async () => {
    await stopWorker(separateHubWorker)
    await waitForWorkerOffline(separateHubWorker)
    await waitForWorkerConnection(page, false)
    await restartWorker(separateHubWorker)
    await waitForWorkerConnection(page, true)
    await retryUntilPass(async () => {
      expect((await nativeAgentById(native, coordinator.id))?.status).toBe(AgentStatus.ACTIVE)
    })
    await tabById(page, coordinator.id).click()
    await expandBackgroundTasksSection(page)
    await expectRowBecomesFinal(page, row)

    // Registered after the restart: before it, a notice of the board could wake the stored worker and take the rule.
    await modelScript.rule(
      {
        // The resumed coordinator receives a notice of the restart after the prompt, so the prompt is no longer the
        // last user text.
        name: 'the coordinator posts to its stopped worker',
        when: { userHistory: revivePrompt },
        respond: {
          toolCalls: [
            antigravityPostMessageToolCall(`antigravity-swarm-revive-${marker}`, { text: `@${prober.name} continue ${marker}` }),
          ],
        },
        once: true,
      },
      {
        // The revived worker's first request holds only the board's notice. It reads the post from the board.
        name: 'the revived worker runs its command',
        priority: 'high',
        when: { userHistory: prober.prompt, body: 'new board message' },
        respond: {
          toolCalls: [
            bashToolCall(native.provider, `antigravity-swarm-revived-command-${marker}`, printfMarkerCommand(outputPrefix, 7)),
          ],
          gate: commandGate,
        },
        once: true,
      },
      {
        // Only a command that ran puts its output in a request, so this turn proves that Bypass answered its permission.
        name: reportRule,
        priority: 'high',
        when: {
          userHistory: prober.prompt,
          body: escapeRegExp(`${outputPrefix}7`),
        },
        respond: { text: `SWARMREVIVEDREPORT${marker}` },
        once: true,
      },
    )
    await sendMessage(page, modelScript.prompt(revivePrompt))
    await modelScript.waitForGate(commandGate)
    await expect(row).toHaveAttribute('data-status', 'running')
    await modelScript.releaseGate(commandGate)
    await expect.poll(async () => (await modelScript.status()).ruleMatches[reportRule] ?? 0, { message: 'the revived worker ran its command' }).toBe(1)
    await expectRowBecomesFinal(page, row)
    await expect(row).toHaveAttribute('data-status', 'succeeded')
    await expect.poll(() => workflowGroupHeading(row), { message: 'the group keeps the swarm title' }).toMatch(new RegExp(escapeRegExp(title)))
    await openChildTabFromRow(page, row)
    await expect(messageContents(page).filter({ hasText: `SWARMREVIVEDREPORT${marker}` }).first()).toBeVisible()
  }, async () => {
    await modelScript.releaseGateIfHeld(commandGate)
    await ensureWorkerOnline(separateHubWorker)
  })
})
