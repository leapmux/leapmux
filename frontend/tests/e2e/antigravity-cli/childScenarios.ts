import type { MockModelToolCall } from '../helpers/mockModelScript'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import type { RunningNativeChild } from '../helpers/runningChildProof'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { isObject, pickObject, pickString } from '../../../src/lib/jsonPick'
import { nativeMessageBody, readNativeMessageSnapshot } from '../helpers/nativeMessages'
import { currentNativeAgent, nativeAgentById } from '../helpers/nativeScenario'
import { antigravityFinishToolCall, antigravityRunWorkflowToolCall, bashToolCall, readToolCall, spawnSubagentToolCall } from '../helpers/providerToolCalls'
import { openRunningNativeChild } from '../helpers/runningChildProof'
import { printfMarkerCommand, uniqueMarker } from '../helpers/shellArguments'
import { openChildTabFromRow } from '../helpers/subagentRegistry'
import { chooseSettingsOption, messageContents, toolCallRow, waitForSettingsIdle } from '../helpers/ui'
import { antigravityNativeToolResult } from './toolResult'

export interface AntigravityRunningChild extends RunningNativeChild {
  prompt: string
  progress: string
  thought: string
  fileMarker: string
  readCallId: string
  finalReply: string
  nativeChildId: string
  /** The gate that holds the final reply of the child until `finish` releases it. */
  gate: string
}

/** Hold a real native child after its Read while its complete source records exist. */
export async function openAntigravityRunningChild(context: ManagedNativeScenarioContext, index = 0): Promise<AntigravityRunningChild> {
  await chooseSettingsOption(context.page, 'permissionMode-bypass')
  await waitForSettingsIdle(context.page)
  const parent = await currentNativeAgent(context)
  const marker = uniqueMarker()
  const task = `GEMINICHILDPROMPT${marker}: read the actual child file and complete the native task.`
  const scriptedPrompt = context.modelScript.prompt(task)
  const progress = `GEMINICHILDPROGRESS${marker}`
  const thought = `GEMINICHILDTHOUGHT${marker}`
  const fileMarker = `GEMINICHILDFILE${marker}`
  const readCallId = `antigravity-child-read-${marker}`
  const finalReply = `GEMINICHILDFINAL${marker}`
  const path = join(parent.workingDir, `antigravity-child-${index}.txt`)
  writeFileSync(path, `${fileMarker}\n`)
  const gate = `antigravity-child-${index}-${marker}`
  const childTurn = { user: scriptedPrompt }
  await context.modelScript.fallback({ text: 'The native parent finished its wake turn.' })
  const child = await openRunningNativeChild(context, {
    spawn: spawnSubagentToolCall(context.provider, `antigravity-child-spawn-${index}-${marker}`, { description: 'Read the native child file', prompt: scriptedPrompt }),
    gate,
    child: {
      matcher: childTurn,
      finalStep: { text: finalReply },
    },
    rules: [
      {
        name: 'the native child reads its actual file',
        when: childTurn,
        respond: {
          reasoning: thought,
          text: progress,
          toolCalls: [
            readToolCall(context.provider, readCallId, path),
          ],
        },
        once: true,
      },
    ],
    allowExistingRows: index > 0,
  })
  expect(antigravityNativeToolResult(await child.heldRequest(), readCallId)).toContain(fileMarker)
  const info = await nativeAgentById(context, child.childId)
  if (!info || !info.providerChildKey)
    throw new Error('The native child has no durable provider UUID.')
  expect(info.parentAgentId).toBe(parent.id)
  expect(info.rootAgentId).toBe(parent.rootAgentId)
  expect(info.spawnSpanId).toBe(`antigravity-child-spawn-${index}-${marker}`)
  expect(info.providerChildKey).toMatch(/^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/)
  const snapshot = await readNativeMessageSnapshot(context, child.childId)
  expect(snapshot.messages.length).toBeGreaterThan(0)
  const frames = snapshot.messages.map(message => nativeMessageBody(message)).filter(isObject)
  expect(frames.every(frame => !('sessionUpdate' in frame))).toBe(true)
  expect(frames.filter(frame => frame.type === 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE' && pickString(pickObject(pickObject(frame, 'systemMessage'), 'agentMessage'), 'content').includes(task))).toHaveLength(1)
  return {
    ...child,
    prompt: task,
    progress,
    thought,
    fileMarker,
    readCallId,
    finalReply,
    nativeChildId: info.providerChildKey,
    gate,
  }
}

/** One agent of {@link scriptAntigravityWorkflow}: what it runs, and the rules that answer its two model turns. */
export interface AntigravityWorkflowAgent {
  /** The role of the agent, which titles its card and its registry row. */
  title: string
  prompt: string
  commandCallId: string
  command: string
  /** What the command prints. Only a command that ran puts it in a model request. */
  output: string
  /** The rule that answers the first turn with the command. */
  commandRule: string
  /** The rule that answers the turn that holds the command output with `finish`. */
  finishRule: string
  /** What the agent returns to the workflow script through `finish`. */
  result: string
  /** The gate that holds the first answer, when the scenario asks for gates. */
  gate?: string
}

/** A scripted Antigravity workflow: the parent's `run_workflow` call and the agents that its script starts. */
export interface AntigravityWorkflow {
  description: string
  toolCall: MockModelToolCall
  agents: AntigravityWorkflowAgent[]
  /** The gate of each agent, in agent order. Empty unless the scenario asks for gates. */
  gates: readonly string[]
}

/**
 * Script a `run_workflow` whose script starts `agentCount` agents in parallel and prints their results.
 *
 * Each agent runs in a cascade of its own. Its first turn runs one shell command, which needs a permission because
 * LeapMux turns automatic command execution off. Its next turn holds the command output and calls `finish`, so the
 * finish rule answers only after the permission was answered and the command ran. With `gated`, a gate holds the
 * first answer of each agent, so a test can inspect the running workflow before any command runs.
 */
export async function scriptAntigravityWorkflow(
  context: ManagedNativeScenarioContext,
  options: { agentCount: number, gated: boolean },
): Promise<AntigravityWorkflow> {
  if (!Number.isSafeInteger(options.agentCount) || options.agentCount < 1)
    throw new Error('A scripted workflow starts one or more agents.')
  const parent = await currentNativeAgent(context)
  const marker = uniqueMarker()
  const agents = Array.from({ length: options.agentCount }, (_, index): AntigravityWorkflowAgent => {
    const outputPrefix = `WORKFLOWOUT${index}${marker}`
    return {
      title: `Workflow agent ${index} ${marker}`,
      prompt: context.modelScript.prompt(`WORKFLOWAGENT${index}${marker}: run your command, then finish.`),
      commandCallId: `antigravity-workflow-command-${index}-${marker}`,
      // printf joins the prefix and the value, so the output appears in no request before the command runs.
      command: printfMarkerCommand(outputPrefix, 7),
      output: `${outputPrefix}7`,
      commandRule: `workflow agent ${index} runs its command`,
      finishRule: `workflow agent ${index} finishes`,
      result: `WORKFLOWRESULT${index}${marker}`,
      ...(options.gated
        ? { gate: `antigravity-workflow-agent-${index}-${marker}` }
        : {}),
    }
  })
  await context.modelScript.rule(...agents.flatMap((agent, index) => [
    {
      name: agent.commandRule,
      when: { user: `WORKFLOWAGENT${index}${marker}` },
      respond: {
        toolCalls: [
          bashToolCall(context.provider, agent.commandCallId, agent.command),
        ],
        ...(agent.gate
          ? { gate: agent.gate }
          : {}),
      },
      once: true,
    },
    {
      name: agent.finishRule,
      priority: 'high' as const,
      when: { body: agent.output },
      respond: {
        toolCalls: [
          antigravityFinishToolCall(`antigravity-workflow-finish-${index}-${marker}`, agent.result),
        ],
      },
      once: true,
    },
  ]))
  const description = `Run ${options.agentCount} workflow agents ${marker}`
  const script = [
    `PROMPTS = ${JSON.stringify(agents.map(agent => agent.prompt))}`,
    `ROLES = ${JSON.stringify(agents.map(agent => agent.title))}`,
    `results = await parallel(list(range(${options.agentCount})), lambda i: agent(PROMPTS[i], schema={"type": "string"}, role=ROLES[i]))`,
    `print("WORKFLOW RESULTS", results)`,
  ].join('\n')
  return {
    description,
    toolCall: antigravityRunWorkflowToolCall(`antigravity-workflow-${marker}`, { description, script, cwd: parent.workingDir }),
    agents,
    gates: agents.flatMap(agent => agent.gate
      ? [agent.gate]
      : []),
  }
}

/** Inspect the child tab while its model call remains held. */
export async function expectAntigravityLiveChild(context: ManagedNativeScenarioContext, child: AntigravityRunningChild): Promise<void> {
  await openChildTabFromRow(context.page, child.row)
  await expect(toolCallRow(context.page, child.readCallId).getByText(child.fileMarker, { exact: true })).toBeVisible()
  for (const text of [
    child.prompt,
    child.progress,
    child.thought,
  ])
    await expect(messageContents(context.page).filter({ hasText: text }).first()).toBeVisible()
  await expect(messageContents(context.page).filter({ hasText: child.prompt })).toHaveCount(1)
  await expect(messageContents(context.page).filter({ hasText: child.finalReply })).toHaveCount(0)
  await expect(child.row).toHaveAttribute('data-status', 'running')
}

/** Complete the native task and verify its stored child transcript after reload. */
export async function finishAntigravityChildWithReload(
  context: ManagedNativeScenarioContext,
  child: AntigravityRunningChild,
  options: { beforeReload?: () => void | Promise<void> } = {},
): Promise<void> {
  await child.finish()
  await expect(child.row).toHaveAttribute('data-status', 'succeeded')
  await openChildTabFromRow(context.page, child.row)
  await expect(messageContents(context.page).filter({ hasText: child.finalReply }).first()).toBeVisible()
  await expect(messageContents(context.page).filter({ hasText: child.prompt })).toHaveCount(1)
  await options.beforeReload?.()
  await context.page.reload()
  await expect(messageContents(context.page).filter({ hasText: child.prompt })).toHaveCount(1)
  await expect(toolCallRow(context.page, child.readCallId).getByText(child.fileMarker, { exact: true })).toBeVisible()
  for (const text of [
    child.prompt,
    child.progress,
    child.thought,
    child.finalReply,
  ])
    await expect(messageContents(context.page).filter({ hasText: text }).first()).toBeVisible()
}
