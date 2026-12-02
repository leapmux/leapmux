import { randomUUID } from 'node:crypto'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { ControlResponseState } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { antigravityTest } from '../antigravity-fixtures'
import { withCleanup } from '../helpers/cleanup'
import { cssAttributeValue } from '../helpers/cssAttribute'
import { watchNativeControls } from '../helpers/nativeControlWatch'
import { createNativePermissionFileWrite, exerciseNativePermissionDecision, exerciseNativePermissionReason, exerciseNativePermissionWrite, expectDeclinedToolRow, expectDeclinedToolRowAcrossReload, expectSavedRefusalFeedback } from '../helpers/nativePermission'
import { currentNativeAgent, nativeAgentById, selectedAgentTabId } from '../helpers/nativeScenario'
import { bashToolCall, spawnSubagentToolCall, writeToolCall } from '../helpers/providerToolCalls'
import { openRunningNativeChild } from '../helpers/runningChildProof'
import { quotePosixShellArgument, uniqueMarker } from '../helpers/shellArguments'
import { openChildTabFromRow, registryRowChildAgentId, requireRegistryRow } from '../helpers/subagentRegistry'
import { answerControl, chooseSettingsOption, messageBubbles, openWorkspace, savedControlAnswer, sendMessage, toolCallRow, waitForControlBanner, waitForSettingsIdle } from '../helpers/ui'
import { scriptAntigravityWorkflow } from './childScenarios'
import { antigravityNativeToolResult, antigravityNativeToolResultContent } from './toolResult'

antigravityTest('requires a native permission decision before a real file change', async ({ native }) => {
  await exerciseNativePermissionWrite(native, {
    // The saved answer states the option that the decision chose.
    viewProof: () => expect(savedControlAnswer(native.page)).toHaveText('Allow once'),
  })
})

/**
 * Deny fails the tool and sends the refusal to the model as the function response of the same call.
 * The agent loop continues with that response, so the next model request carries it.
 */
antigravityTest('sends the exact native refusal after a Deny decision and keeps the file bytes', async ({ native }) => {
  const { page } = native
  const agent = await currentNativeAgent(native)
  const fileName = 'native-denied-write.txt'
  const file = join(agent.workingDir, fileName)
  const initialContent = `KEEP_THE_NATIVE_FILE_${randomUUID()}\n`
  const callId = 'antigravity-denied-write'
  const refusal = 'denied permission'
  const operation = await createNativePermissionFileWrite(native, {
    fileName,
    callId,
    outputPrefix: 'UNAPPROVED_WRITE',
    initialContent,
  })
  await exerciseNativePermissionDecision(native, {
    toolCall: operation.toolCall,
    decision: 'deny',
    beforeDecision: operation.beforeDecision,
    nativeProof: (request) => {
      expect(readFileSync(file, 'utf8')).toBe(initialContent)
      expect(JSON.stringify(antigravityNativeToolResultContent(request, callId))).toContain(refusal)
    },
    // The model receives the typed refusal. The visible tool row carries Antigravity's generic native error.
    viewProof: async () => {
      await expect(savedControlAnswer(page)).toHaveText('Reject')
      await expectDeclinedToolRowAcrossReload(native, callId, 'permission check failed for command')
    },
  })
})

/**
 * The renderer reads Path and Content from the native tool-call arguments.
 * After denial, both rows keep the file path visible and hide the proposed content.
 * The result row displays the native refusal.
 */
antigravityTest('reads a denied file write as declined, with its file and no proposed text', async ({ native }) => {
  const { page } = native
  const agent = await currentNativeAgent(native)
  const fileName = 'native-denied-file-write.txt'
  const file = join(agent.workingDir, fileName)
  const initialContent = `KEEP_THE_NATIVE_FILE_${randomUUID()}\n`
  const proposed = `PROPOSED_NATIVE_TEXT_${randomUUID()}\n`
  writeFileSync(file, initialContent)
  const callId = 'antigravity-denied-file-write'
  const refusal = 'denied permission'
  const renderedCallId = callId
  const callRows = messageBubbles(page).and(page.locator(`[data-tool-call-id="${cssAttributeValue(renderedCallId)}"]`))
  await exerciseNativePermissionDecision(native, {
    toolCall: writeToolCall(native.provider, callId, { path: file, content: proposed }),
    decision: 'deny',
    beforeDecision: () => {
      expect(readFileSync(file, 'utf8')).toBe(initialContent)
    },
    nativeProof: (request) => {
      expect(readFileSync(file, 'utf8')).toBe(initialContent)
      expect(JSON.stringify(antigravityNativeToolResultContent(request, callId))).toContain(refusal)
    },
    viewProof: async () => {
      for (const reload of [false, true]) {
        if (reload) {
          await page.reload()
          await openWorkspace(page, native.workspaceId)
        }
        await expectDeclinedToolRow(page, renderedCallId, refusal)
        await expect(toolCallRow(page, renderedCallId)).toContainText(fileName)
        await expect(toolCallRow(page, renderedCallId, 'request')).toContainText(fileName)
        await expect(callRows.filter({
          hasText: proposed.trim(),
        })).toHaveCount(0)
      }
    },
  })
})

// Antigravity reads userDenyInstruction as the alternative instruction in the refused tool result.
antigravityTest('sends the reader\'s typed refusal reason in the native reply', async ({ native }) => {
  const file = join((await currentNativeAgent(native)).workingDir, 'native-reason-write.txt')
  await exerciseNativePermissionReason(native, {
    toolCall: bashToolCall(native.provider, 'antigravity-reason-write', `printf refused > ${quotePosixShellArgument(file)}`),
    route: 'native-reply',
    expectNotRun: () => expect(existsSync(file)).toBe(false),
    // The reason reached Antigravity in the answer, so the saved answer states it as the feedback that it sent.
    viewProof: reason => expectSavedRefusalFeedback(native.page, reason),
  })
})

antigravityTest('approves a native wake-turn command without another user prompt', async ({ native }) => {
  await chooseSettingsOption(native.page, 'permissionMode-default')
  await waitForSettingsIdle(native.page)
  const marker = uniqueMarker()
  const prompt = native.modelScript.prompt(`ANTIGRAVITYWAKECHILD${marker}`)
  const gate = `antigravity-wake-child-${marker}`
  const callId = `antigravity-wake-approval-${marker}`
  const spawn = spawnSubagentToolCall(native.provider, `antigravity-wake-spawn-${marker}`, { description: 'Wake the parent', prompt })
  const output = `ANTIGRAVITY_WAKE_OUTPUT_${marker}`
  const start = (await native.modelScript.status()).nextStep
  let child: Awaited<ReturnType<typeof openRunningNativeChild>> | undefined
  await withCleanup(async () => {
    child = await openRunningNativeChild(native, {
      spawn,
      gate,
      child: {
        matcher: { user: prompt },
        finalStep: { text: 'The wake child completed.' },
      },
      parentSteps: [
        {
          toolCalls: [spawn],
        },
        {
          toolCalls: [
            bashToolCall(native.provider, callId, `printf ${output}`),
          ],
        },
        { text: 'The native wake turn completed.' },
      ],
    })
    await native.modelScript.releaseGate(gate)
    const banner = await waitForControlBanner(native.page)
    await expect(banner).toContainText(`printf ${output}`)
    await answerControl(native.page, 'allow')
    expect(antigravityNativeToolResult(await native.modelScript.requestAt(start + 2), callId)).toContain(output)
  }, async () => {
    if (child)
      await child.finish()
    else
      await native.modelScript.releaseGateIfHeld(gate)
  })
})

/**
 * A child's permission request shows in the parent's tab, so the parent states that its work waits for the user. The
 * answer reaches the child's cascade.
 */
antigravityTest('answers a permission owned by the native child cascade in the parent tab', async ({ native }) => {
  await chooseSettingsOption(native.page, 'permissionMode-default')
  await waitForSettingsIdle(native.page)
  const marker = uniqueMarker()
  const prompt = native.modelScript.prompt(`ANTIGRAVITYCHILDPERMISSION${marker}: run a command.`)
  const outputMarker = `ANTIGRAVITY_CHILD_PERMISSION_OUTPUT_${marker}`
  const gate = `antigravity-child-permission-${marker}`
  const callId = `antigravity-child-command-${marker}`
  // Antigravity keeps an internally spawned child's shell sandbox read-only even after approval.
  // Stdout proves that the approved command ran without depending on a sandbox file grant.
  const command = `printf '%s\\n' ${quotePosixShellArgument(outputMarker)}`
  await native.modelScript.fallback({ text: 'The parent acknowledged the child report.' })
  let child: Awaited<ReturnType<typeof openRunningNativeChild>> | undefined
  await withCleanup(async () => {
    const running = openRunningNativeChild(native, {
      spawn: spawnSubagentToolCall(native.provider, `antigravity-child-permission-spawn-${marker}`, { description: 'Run a command', prompt }),
      gate,
      child: {
        matcher: { user: prompt },
        finalStep: { text: 'The permitted child completed.' },
      },
      rules: [
        {
          name: 'the native child asks for command permission',
          when: { user: prompt },
          respond: {
            toolCalls: [
              bashToolCall(native.provider, callId, command),
            ],
          },
          once: true,
        },
      ],
    })
    const parent = await currentNativeAgent(native)
    const row = await requireRegistryRow(native.page)
    const childAgentId = await registryRowChildAgentId(row)
    const watch = await watchNativeControls(native.leapmuxServer, parent.id)
    try {
      const banner = await waitForControlBanner(native.page)
      await expect(banner).toContainText(command)
      expect(await selectedAgentTabId(native.page), 'the parent tab shows the request').toBe(parent.id)
      const currentChild = await nativeAgentById(native, childAgentId)
      expect(watch.controls().at(-1)?.payload.cascadeId, 'the request belongs to the child cascade').toBe(currentChild?.agentSessionId)
      await answerControl(native.page, 'allow')
      await expect.poll(() => watch.controls().at(-1), { message: 'the Worker completes the answered permission' }).toMatchObject({ responseState: ControlResponseState.COMPLETED })
      child = await running
      expect(antigravityNativeToolResult(await child.heldRequest(), callId)).toContain(outputMarker)
    }
    finally {
      watch.cancel()
    }
  }, async () => {
    if (child)
      await child.finish()
    else
      await native.modelScript.releaseGateIfHeld(gate)
  })
})

/**
 * Outside Bypass, the permission of a workflow agent goes to the user in the parent's tab, after the permission that
 * the workflow script asks for itself. The answer reaches the cascade of the workflow agent.
 */
antigravityTest('answers a command permission owned by a native workflow agent in the parent tab', async ({ native }) => {
  const { page, modelScript } = native
  await chooseSettingsOption(page, 'permissionMode-default')
  await waitForSettingsIdle(page)
  const workflow = await scriptAntigravityWorkflow(native, { agentCount: 1, gated: false })
  const agent = workflow.agents[0]
  if (!agent)
    throw new Error('The scripted workflow has no agent.')
  const finalAnswer = 'The native workflow finished after the approved command.'
  const start = await modelScript.queue(
    {
      toolCalls: [
        workflow.toolCall,
      ],
    },
    { text: 'The parent waits for the native workflow.' },
    { text: finalAnswer },
  )
  const parent = await currentNativeAgent(native)
  const watch = await watchNativeControls(native.leapmuxServer, parent.id)
  let row: Awaited<ReturnType<typeof requireRegistryRow>> | undefined
  try {
    await sendMessage(page, modelScript.prompt('Run the native workflow of one agent.'))
    await waitForControlBanner(page)
    await answerControl(page, 'allow')
    row = await requireRegistryRow(page)
    await expect(row).toContainText(agent.title)
    const agentId = await registryRowChildAgentId(row)
    const banner = await waitForControlBanner(page)
    await expect(banner).toContainText(agent.command)
    expect(await selectedAgentTabId(page), 'the parent tab shows the request').toBe(parent.id)
    const workflowAgent = await nativeAgentById(native, agentId)
    expect(workflowAgent?.agentSessionId, 'the request belongs to the cascade of the workflow agent').toBe(watch.controls().at(-1)?.payload.cascadeId)
    expect((await modelScript.status()).ruleMatches[agent.finishRule] ?? 0, 'the command waits for the answer').toBe(0)
    await answerControl(page, 'allow')
    await expect.poll(() => watch.controls().at(-1), { message: 'the Worker completes the answered permission' }).toMatchObject({ responseState: ControlResponseState.COMPLETED })
  }
  finally {
    watch.cancel()
  }
  await modelScript.waitForSteps(start + 3)
  const status = await modelScript.status()
  expect(status.ruleMatches[agent.commandRule]).toBe(1)
  expect(status.ruleMatches[agent.finishRule], 'the approved command ran and its output reached the model').toBe(1)
  if (!row)
    throw new Error('The workflow agent has no registry row.')
  await expect(row).toHaveAttribute('data-status', 'succeeded')
  // The agent's own transcript holds the command that the parent tab approved.
  await openChildTabFromRow(page, row)
  await expect(toolCallRow(page, agent.commandCallId)).toContainText(agent.output)
  expect(JSON.stringify((await modelScript.requestAt(start + 2)).body), 'the workflow returns the agent result to the parent').toContain(agent.result)
})
