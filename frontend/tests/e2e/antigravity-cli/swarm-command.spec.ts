import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { expect } from '@playwright/test'
import { BackgroundTaskKind } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { antigravityTest } from '../antigravity-fixtures'
import { lastUserText } from '../helpers/mockModelScript'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { readNativeSidebarSnapshot } from '../helpers/nativeSidebarSnapshot'
import { antigravitySwarmToolCall, bashToolCall } from '../helpers/providerToolCalls'
import { printfMarkerCommand, uniqueMarker } from '../helpers/shellArguments'
import { backgroundTaskRows, expandBackgroundTasksSection, openChildTabFromRow } from '../helpers/subagentRegistry'
import { assistantBubbles, chooseSettingsOption, messageContents, sendMessage, toolCallRow, waitForAgentIdle, waitForSettingsIdle } from '../helpers/ui'

/** The name that the coordinator gives its one worker. A swarm member name is short, lowercase, and unique. */
const WORKER_NAME = 'prober'

/**
 * Send `/swarm <task>` from the composer. The language server lists `swarm` as a skill command, and the agent becomes
 * the coordinator of a native swarm only when the model receives the swarm skill with the task.
 */
async function sendSwarmCommand(context: ManagedNativeScenarioContext, task: string): Promise<void> {
  await sendMessage(context.page, `/swarm ${context.modelScript.prompt(task)}`)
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
  expect(prompt, 'the task reaches the coordinator').toContain(task)
  expect(prompt, 'the coordinator receives the swarm skill').toMatch(/<SKILL>.*\/native_swarm\/SKILL\.md<\/SKILL>/s)
  await expect(assistantBubbles(page).filter({ hasText: answer }).first()).toBeVisible()
})

/**
 * `swarm add` starts each worker in a conversation of its own, and the result of the call states that conversation
 * as `conversation_id`. A worker asks each permission in its own conversation, so a Worker that does not stream the
 * worker never sees the permission of its first command, and the command never runs, even in Bypass. In Bypass, the
 * Worker must answer that permission, and LeapMux must show the worker as a child of its coordinator.
 */
antigravityTest('streams a native swarm worker under its coordinator, with a command that Bypass approves, across a reload', async ({ native }) => {
  const { page, modelScript } = native
  await chooseSettingsOption(page, 'permissionMode-bypass')
  await waitForSettingsIdle(page)
  const coordinator = await currentNativeAgent(native)
  const marker = uniqueMarker()
  const workerPrompt = `SWARMWORKER${marker}`
  const outputPrefix = `SWARMOUT${marker}`
  // printf joins the prefix and the value, so the output appears in no request before the command runs.
  const output = `${outputPrefix}7`
  const commandCallId = `antigravity-swarm-command-${marker}`
  const report = `SWARMREPORT${marker}`
  const commandRule = 'the swarm worker runs its command'
  const reportRule = 'the swarm worker reports its command output'
  await modelScript.rule(
    {
      name: commandRule,
      when: { user: workerPrompt },
      respond: {
        toolCalls: [
          bashToolCall(native.provider, commandCallId, printfMarkerCommand(outputPrefix, 7)),
        ],
      },
      once: true,
    },
    {
      name: reportRule,
      priority: 'high',
      when: { body: output },
      respond: { text: report },
      once: true,
    },
  )
  // A swarm member that ends its turn waits on the board, and the language server can wake a member again by itself,
  // so the number of later turns of the coordinator and the worker is the language server's own.
  await modelScript.fallback({ text: 'The swarm member waits on the board.' })
  const coordinatorAnswer = 'The swarm worker runs its command.'
  const start = await modelScript.queue(
    {
      toolCalls: [
        antigravitySwarmToolCall(`antigravity-swarm-title-${marker}`, { action: 'title', title: `Probe swarm ${marker}` }),
        // The brief reaches the worker in its first message, so the scenario marker routes the worker's turns here.
        antigravitySwarmToolCall(`antigravity-swarm-add-${marker}`, {
          action: 'add',
          name: WORKER_NAME,
          brief: modelScript.prompt(`${workerPrompt}: run your command, then report its output.`),
        }),
      ],
    },
    { text: coordinatorAnswer },
  )
  await sendSwarmCommand(native, `SWARMTASK${marker}: run one worker.`)
  await modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(page)
  await expect(assistantBubbles(page).filter({ hasText: coordinatorAnswer }).first()).toBeVisible()

  // Read the Worker's registry first: the sidebar draws no Background Tasks section while the registry is empty, so a
  // sidebar check alone would fail on a missing section instead of on the missing worker.
  const registeredWorkers = async () => (await readNativeSidebarSnapshot(native, coordinator.id)).backgroundTasks.filter(task => task.kind === BackgroundTaskKind.SUBAGENT)
  await expect.poll(async () => (await registeredWorkers()).length, { message: 'the Worker registers the swarm worker as a child of its coordinator' }).toBe(1)
  const [worker] = await registeredWorkers()
  expect(worker?.childAgentId, 'the swarm worker has an agent of its own').not.toBe('')
  const workerRows = backgroundTaskRows(page, { kind: 'subagent' })
  await expandBackgroundTasksSection(page)
  await expect(workerRows, 'LeapMux shows the swarm worker under its coordinator').toHaveCount(1)
  await expect(workerRows.first()).toContainText(WORKER_NAME)
  // The worker's first turn asks to run the command. The report rule answers only a request that holds the command
  // output, so a match proves that the Worker answered the worker's permission and the command ran.
  await expect.poll(async () => (await modelScript.status()).ruleMatches[commandRule] ?? 0, { message: 'the worker asked to run its command' }).toBe(1)
  await expect.poll(async () => (await modelScript.status()).ruleMatches[reportRule] ?? 0, { message: 'the worker ran its command' }).toBe(1)

  // The worker's row opens the worker's own tab, which holds its transcript with the output of the approved command.
  // The reload keeps that tab selected, so the second proof reads the same tab.
  const proveWorkerTranscript = async () => {
    await expect(toolCallRow(page, commandCallId)).toContainText(output)
    await expect(messageContents(page).filter({ hasText: report }).first()).toBeVisible()
  }
  await openChildTabFromRow(page, workerRows.first())
  await proveWorkerTranscript()
  await page.reload()
  await proveWorkerTranscript()
})
