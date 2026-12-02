import { expect } from '@playwright/test'
import { AgentStatus } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { isObject, pickObject, pickString } from '../../../src/lib/jsonPick'
import { antigravityTest } from '../antigravity-fixtures'
import { withCleanup } from '../helpers/cleanup'
import { ruleRequest } from '../helpers/mockModelScript'
import { nativeMessageBody, readNativeMessageSnapshot } from '../helpers/nativeMessages'
import { currentNativeAgent, nativeAgentById, nativeModelContextText } from '../helpers/nativeScenario'
import { waitForWorkerConnection } from '../helpers/nativeWorkerRestart'
import { antigravitySendMessageToolCall, bashToolCall } from '../helpers/providerToolCalls'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { printfMarkerCommand, uniqueMarker } from '../helpers/shellArguments'
import { expectRowBecomesFinal, openChildTabFromRow } from '../helpers/subagentRegistry'
import { AGENT_TAB_SELECTOR, tabIdSelector } from '../helpers/tabSelectors'
import { messageContents, sendMessage, tabById, userBubbles, waitForAgentIdle } from '../helpers/ui'
import { ensureWorkerOnline, restartWorker, stopWorker, waitForWorkerOffline } from '../process-control-fixtures'
import { createProviderProcessTest } from '../provider-fixture-factory'
import { finishAntigravityChildWithReload, openAntigravityRunningChild } from './childScenarios'
import { ANTIGRAVITY_AGENT, nativeContext } from './scenarios'

antigravityTest('sends a new prompt to the finished native child and revives its row', async ({ native }) => {
  const child = await openAntigravityRunningChild(native)
  await finishAntigravityChildWithReload(native, child)
  const task = 'Answer the follow-up in the same native child.'
  const prompt = native.modelScript.prompt(task)
  const answer = 'ANTIGRAVITY_CHILD_FOLLOWUP_ANSWER'
  const gate = 'antigravity-child-followup'
  await native.modelScript.rule({
    name: 'the native child answers its follow-up',
    when: { user: task },
    respond: { text: answer, gate },
    once: true,
  })
  await withCleanup(async () => {
    await sendMessage(native.page, prompt)
    await native.modelScript.waitForGate(gate)
    await expect(child.row).toHaveAttribute('data-status', 'running')
    await native.modelScript.releaseGate(gate)
    await waitForAgentIdle(native.page)
    await expect(child.row).toHaveAttribute('data-status', 'succeeded')
    await expect(messageContents(native.page).filter({ hasText: answer }).first()).toBeVisible()
    for (const reload of [false, true]) {
      if (reload)
        await native.page.reload()
      await expect(userBubbles(native.page).filter({ hasText: task })).toHaveCount(1)
      const snapshot = await readNativeMessageSnapshot(native, child.childId)
      const frames = snapshot.messages.map(nativeMessageBody).filter(isObject)
      expect(frames.filter(frame => frame.type === 'CORTEX_STEP_TYPE_USER_INPUT' && pickString(pickObject(frame, 'userInput'), 'userResponse').includes(task))).toHaveLength(0)
      expect(frames.filter(frame => typeof frame.content === 'string' && frame.content.includes(task))).toHaveLength(1)
    }
  }, async () => {
    await native.modelScript.releaseGateIfHeld(gate)
  })
})

antigravityTest('preserves native agent messages in both directions after reload', async ({ native }) => {
  const root = await currentNativeAgent(native)
  const child = await openAntigravityRunningChild(native)
  await finishAntigravityChildWithReload(native, child)
  const marker = uniqueMarker('AGYNATIVEMESSAGE')
  const directions = [
    {
      sender: root.id,
      recipient: child.childId,
      nativeSender: root.agentSessionId,
      nativeRecipient: child.nativeChildId,
      label: 'parent-to-child',
    },
    {
      sender: child.childId,
      recipient: root.id,
      nativeSender: child.nativeChildId,
      nativeRecipient: root.agentSessionId,
      label: 'child-to-parent',
    },
  ]
  for (const direction of directions) {
    const message = `${marker}${direction.label}`
    const nativeMessage = `sender=${direction.nativeSender} priority=MESSAGE_PRIORITY_HIGH content=${message}`
    const prompt = `${marker} Send ${direction.label} through the native message tool.`
    const gate = `${direction.label}-${marker}`
    const recipientRule = `${direction.label} receives its native message`
    await native.modelScript.rule({
      name: `${direction.label} sends its native message`,
      when: { user: prompt },
      respond: {
        toolCalls: [
          antigravitySendMessageToolCall(`${direction.label}-${marker}`, direction.nativeRecipient, message),
        ],
      },
      once: true,
    }, {
      name: recipientRule,
      when: {
        body: [nativeMessage],
      },
      respond: { text: `Received ${direction.label}.`, gate },
      once: true,
    })
    await withCleanup(async () => {
      await native.page.locator(`${AGENT_TAB_SELECTOR}${tabIdSelector(direction.sender)}:visible`).click()
      await waitForAgentIdle(native.page)
      await sendMessage(native.page, native.modelScript.prompt(prompt))
      const held = await native.modelScript.waitForGate(gate)
      expect(nativeModelContextText(ruleRequest(held, recipientRule))).toContain(nativeMessage)
      // Root activity includes the child, so waiting here would block the parent-to-child case.
      await native.page.locator(`${AGENT_TAB_SELECTOR}${tabIdSelector(direction.recipient)}:visible`).click()
      await expect(messageContents(native.page).filter({ hasText: message })).toHaveCount(1)
      await native.modelScript.releaseGate(gate)
      await waitForAgentIdle(native.page)
      for (const reload of [false, true]) {
        if (reload)
          await native.page.reload()
        await expect(messageContents(native.page).filter({ hasText: message })).toHaveCount(1)
        const snapshot = await readNativeMessageSnapshot(native, direction.recipient)
        const messages = snapshot.messages.map(nativeMessageBody).filter(isObject).map(frame => pickObject(pickObject(frame, 'systemMessage'), 'agentMessage')).filter(frame => pickString(frame, 'content').includes(message))
        expect(messages).toHaveLength(1)
        expect(pickString(messages[0], 'sender')).toBe(direction.nativeSender)
      }
    }, async () => { await native.modelScript.releaseGateIfHeld(gate) })
  }
})

const restartTest = createProviderProcessTest({ agent: ANTIGRAVITY_AGENT, nativeContext })

// A restart stops every native child, and the resumed parent's stream lists none of them. The parent revives a child
// with its native message, and the Worker must stream the revived child: otherwise its row stays finished, nothing
// answers its permission in Bypass, its command waits forever, and its report never wakes the parent.
for (const before of ['finished', 'stopped'] as const) {
  restartTest(`streams a ${before} native child that its parent revives after a worker restart`, async ({ native, separateHubWorker }) => {
    const parent = await currentNativeAgent(native)
    const child = await openAntigravityRunningChild(native)
    if (before === 'finished')
      await finishAntigravityChildWithReload(native, child)
    const marker = uniqueMarker('AGYREVIVE')
    const prompt = `${marker} revive the native child`
    const message = `${marker} continue your work`
    const outputPrefix = `AGYREVIVEDOUT${marker}`
    const report = `AGYREVIVEDREPORT${marker}`
    const wake = `AGYPARENTWOKE${marker}`
    const commandGate = `agy-revived-child-${marker.slice(-12)}`
    await native.modelScript.rule(
      {
        name: 'the parent revives its native child',
        // The resumed parent receives a notice of the restart after the prompt, so the prompt is no longer the last
        // user text.
        when: { userHistory: prompt },
        respond: {
          toolCalls: [
            antigravitySendMessageToolCall(`antigravity-revive-${marker}`, child.nativeChildId, message),
          ],
        },
        once: true,
      },
      {
        name: 'the revived child runs its command',
        when: {
          body: [`sender=${parent.agentSessionId} priority=MESSAGE_PRIORITY_HIGH content=${message}`],
        },
        respond: {
          toolCalls: [
            bashToolCall(native.provider, `antigravity-revived-command-${marker}`, printfMarkerCommand(outputPrefix, 7)),
          ],
          gate: commandGate,
        },
        once: true,
      },
      {
        // Only a command that ran puts its output in a request, so this turn proves that Bypass answered the
        // permission of the revived child.
        name: 'the revived child reports after its command',
        priority: 'high',
        when: {
          body: [`${outputPrefix}7`],
        },
        respond: { text: report },
        once: true,
      },
      {
        name: 'the report of the revived child wakes the parent',
        priority: 'high',
        when: {
          body: [report],
        },
        respond: { text: wake },
        once: true,
      },
    )
    await withCleanup(async () => {
      await stopWorker(separateHubWorker)
      await waitForWorkerOffline(separateHubWorker)
      await waitForWorkerConnection(native.page, false)
      // The stopped child's held answer has no reader once its process ends.
      await native.modelScript.releaseGateIfHeld(child.gate)
      await restartWorker(separateHubWorker)
      await waitForWorkerConnection(native.page, true)
      await retryUntilPass(async () => {
        expect((await nativeAgentById(native, parent.id))?.status).toBe(AgentStatus.ACTIVE)
      })
      await tabById(native.page, parent.id).click()
      await expectRowBecomesFinal(native.page, child.row)
      await sendMessage(native.page, native.modelScript.prompt(prompt))
      await native.modelScript.waitForGate(commandGate)
      await expect(child.row).toHaveAttribute('data-status', 'running')
      await native.modelScript.releaseGate(commandGate)
      await expect(messageContents(native.page).filter({ hasText: wake }).first()).toBeVisible()
      await expectRowBecomesFinal(native.page, child.row)
      await expect(child.row).toHaveAttribute('data-status', 'succeeded')
      await openChildTabFromRow(native.page, child.row)
      await expect(messageContents(native.page).filter({ hasText: report }).first()).toBeVisible()
      // The child's stream starts at the revived turn, so no step from before the restart shows twice.
      for (const text of [message, child.prompt, child.progress])
        await expect(messageContents(native.page).filter({ hasText: text })).toHaveCount(1)
    }, async () => {
      await native.modelScript.releaseGateIfHeld(commandGate)
      await ensureWorkerOnline(separateHubWorker)
    })
  })
}
