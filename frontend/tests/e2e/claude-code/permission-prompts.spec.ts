import { Buffer } from 'node:buffer'
import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { LandmarkKind, MessageSource } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { claudeTest } from '../claude-fixtures'
import { recordActionRow } from '../helpers/actionRow'
import { attachFile, attachmentPills, writeAttachmentFixture } from '../helpers/attachments'
import { mintCLITokenForAdmin, runCLI } from '../helpers/cli'
import { expectActionRowAtComposerEdge, inNarrowComposer } from '../helpers/composerLayout'
import { expectAnswerRowNamesFile, expectAttachmentStripBetweenBannerAndEditor, expectStagedUpload } from '../helpers/controlAttachments'
import { cssAttributeValue } from '../helpers/cssAttribute'
import { readNativeMessageSnapshot } from '../helpers/nativeMessages'
import { exerciseNativePermissionDecision, exerciseNativePermissionReason, exerciseRememberedAllow, expectSavedRefusalFeedback } from '../helpers/nativePermission'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { bashToolCall } from '../helpers/providerToolCalls'
import { createTestDirectory } from '../helpers/runDirectory'
import { quotePosixShellArgument } from '../helpers/shellArguments'
import { answerControl, chatScrollContainer, chooseSettingsOption, controlButton, expectNoControlBanner, savedControlAnswer, sendMessage, stableBox, waitForAgentIdle, waitForControlBanner, waitForSettingsIdle } from '../helpers/ui'

for (const decision of ['allow', 'deny'] as const) {
  claudeTest(`returns the actual native ${decision} decision before a protected file changes`, async ({ native }) => {
    await chooseSettingsOption(native.page, 'permissionMode-default')
    await waitForSettingsIdle(native.page)
    const file = join(createTestDirectory('claude-native-permission-'), 'protected.txt')
    const callId = `native-permission-${decision}`
    const command = `printf 'PERMISSION%s\\n' "$((40 + 2))" > ${quotePosixShellArgument(file)}; cat ${quotePosixShellArgument(file)}`
    await exerciseNativePermissionDecision(native, {
      toolCall: bashToolCall(native.provider, callId, command),
      decision,
      beforeDecision: () => expect(existsSync(file)).toBe(false),
      nativeProof: (request) => {
        const result = nativeToolResult(request, callId)
        if (decision === 'allow') {
          expect(result).toContain('PERMISSION42')
          expect(readFileSync(file, 'utf8')).toBe('PERMISSION42\n')
        }
        else {
          expect(result).toMatch(/denied|permission|rejected/i)
          expect(existsSync(file)).toBe(false)
        }
      },
      // The saved answer states the option that the decision chose, connects
      // to the requesting tool's open span, and sits before its closing result.
      viewProof: async () => {
        await expect(savedControlAnswer(native.page)).toHaveText(decision === 'allow'
          ? 'Allow once'
          : 'Deny')
        const agent = await currentNativeAgent(native)
        const snapshot = await readNativeMessageSnapshot(native, agent.id)
        const controlResponses = snapshot.messages.filter(
          message => message.source === MessageSource.USER && message.landmarkKind === LandmarkKind.CONTROL_RESPONSE,
        )
        expect(controlResponses).toHaveLength(1)
        const [controlResponse] = controlResponses
        if (!controlResponse)
          throw new Error('The Worker stored no control response row.')
        const closingResults = snapshot.messages.filter((message) => {
          if (message.spanId !== callId || !message.spanLines)
            return false
          const parsed = JSON.parse(message.spanLines) as Array<{ span_id?: string, type?: string } | null>
          return parsed.some(line => line?.span_id === callId && line?.type === 'connector_end')
        })
        expect(closingResults).toHaveLength(1)
        const [closingResult] = closingResults
        if (!closingResult)
          throw new Error('The Worker stored no closing tool_result row.')

        expect(controlResponse.spanId).toBe('')
        expect(controlResponse.parentSpanId).toBe('')
        expect(controlResponse.depth).toBe(0)
        expect(controlResponse.spanColor).toBe(0)
        expect(controlResponse.seq).toBeLessThan(closingResult.seq)
        const controlSpanLines = JSON.parse(controlResponse.spanLines) as Array<{ span_id?: string, color?: number, type?: string } | null>
        expect(controlSpanLines[0]).toMatchObject({ span_id: callId, type: 'connector' })

        const chat = chatScrollContainer(native.page)
        const controlRow = chat.locator(`[data-chat-row-id="${cssAttributeValue(controlResponse.id)}"]:visible`)
        await expect(controlRow.locator('[data-span-line-column="0"]')).toBeVisible()
        await expect(chat.locator(`[data-span-gap-bridges-for="${cssAttributeValue(controlResponse.id)}"] [data-span-gap-bridge-segment="0"]`)).toBeVisible()

        const trailingMessages = snapshot.messages.filter(message => message.seq > closingResult.seq)
        expect(trailingMessages.length).toBeGreaterThan(0)
        const trailingRowSelectors = trailingMessages
          .map(trailing => `[data-chat-row-id="${cssAttributeValue(trailing.id)}"]:visible`)
          .join(', ')
        await expect(chat.locator(trailingRowSelectors).first()).toBeVisible()
        for (const trailing of trailingMessages) {
          await expect(chat.locator(`[data-span-gap-bridges-for="${cssAttributeValue(trailing.id)}"] [data-span-gap-bridge-segment="0"]`)).toHaveCount(0)
        }
      },
    })
  })
}

claudeTest('records the verified choice after answering a permission prompt through raw rpc', async ({ native, authenticatedWorkspace, leapmuxServer }) => {
  await chooseSettingsOption(native.page, 'permissionMode-default')
  await waitForSettingsIdle(native.page)
  const file = join(createTestDirectory('claude-rpc-permission-'), 'approved.txt')
  const callId = 'native-permission-rpc'
  const command = `printf PERMISSION42 > ${quotePosixShellArgument(file)}; cat ${quotePosixShellArgument(file)}`
  const start = await native.modelScript.queue({
    toolCalls: [
      bashToolCall(native.provider, callId, command),
    ],
  }, { text: 'The approved command ran.' })
  await sendMessage(native.page, native.modelScript.prompt('Run the scripted permission probe.'))
  await waitForControlBanner(native.page)
  expect(existsSync(file)).toBe(false)

  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const target = { agent_id: authenticatedWorkspace.agentId }
  const worker = ['--worker', leapmuxServer.workerId]
  const listed = await runCLI(cli, [
    'rpc',
    'WorkerAgentService/ListControlRequests',
    JSON.stringify(target),
    ...worker,
  ]) as { requests: Array<{ request_id: string, claim_token: string }> }
  expect(listed.requests).toHaveLength(1)
  const [pending] = listed.requests
  if (!pending)
    throw new Error('The Worker returned no pending permission request.')
  const { request_id: requestId, claim_token: claimToken } = pending
  const content = Buffer.from(JSON.stringify({
    type: 'control_response',
    response: {
      request_id: requestId,
      subtype: 'success',
      response: { behavior: 'allow', choice: 'once' },
    },
  })).toString('base64')
  const answered = await runCLI(cli, [
    'rpc',
    'WorkerAgentService/AnswerControl',
    JSON.stringify({
      ...target,
      request_id: requestId,
      claim_token: claimToken,
      native_response: { content },
    }),
    ...worker,
  ])
  expect(answered).toMatchObject({ state: 'CONTROL_RESPONSE_STATE_COMPLETED' })
  await native.modelScript.waitForSteps(start + 2)
  const result = nativeToolResult(await native.modelScript.requestAt(start + 1), callId)
  expect(result).toContain('PERMISSION42')
  expect(readFileSync(file, 'utf8')).toBe('PERMISSION42')
  await expect(savedControlAnswer(native.page)).toHaveText('Allow once')
})

// The reason rides in the `message` of Claude's own permission answer, and Claude hands it to the model as the result
// of the refused call.
claudeTest('hands the reader\'s typed refusal reason to the model as the result of the call', async ({ native }) => {
  await chooseSettingsOption(native.page, 'permissionMode-default')
  await waitForSettingsIdle(native.page)
  const file = join(createTestDirectory('claude-native-permission-'), 'refused.txt')
  await exerciseNativePermissionReason(native, {
    toolCall: bashToolCall(native.provider, 'native-permission-reason', `printf refused > ${quotePosixShellArgument(file)}`),
    route: 'native-reply',
    expectNotRun: () => expect(existsSync(file)).toBe(false),
    viewProof: reason => expectSavedRefusalFeedback(native.page, reason),
  })
})

// The Allow scope group offers the session tier: the answer carries the
// `updatedPermissions` grant Claude Code keeps in memory for the session -- one
// allow rule for the whole Bash tool. A LATER command of the same tool must
// raise no banner at any time, which also proves the rule is tool-wide rather
// than command-typed. A session destination writes no rule file.
claudeTest('a session allow covers the tool for the rest of the session', async ({ native }) => {
  await chooseSettingsOption(native.page, 'permissionMode-default')
  await waitForSettingsIdle(native.page)
  const dir = createTestDirectory('claude-native-session-')
  const firstFile = join(dir, 'first.txt')
  const secondFile = join(dir, 'second.txt')
  await exerciseRememberedAllow(native, {
    scope: 'Session',
    firstCall: bashToolCall(native.provider, 'native-session-first', `printf one > ${quotePosixShellArgument(firstFile)}`),
    secondCall: bashToolCall(native.provider, 'native-session-second', `printf two > ${quotePosixShellArgument(secondFile)}`),
    beforeDecision: () => expect(existsSync(firstFile)).toBe(false),
    firstProof: () => expect(readFileSync(firstFile, 'utf8')).toBe('one'),
    secondProof: () => expect(readFileSync(secondFile, 'utf8')).toBe('two'),
    viewProof: () => expect(savedControlAnswer(native.page)).toHaveText('Allow for this session'),
  })
})

claudeTest('refuses a permission prompt with an attached file and delivers its staged upload path', async ({ native }) => {
  await chooseSettingsOption(native.page, 'permissionMode-default')
  await waitForSettingsIdle(native.page)
  const protectedFile = join(createTestDirectory('claude-perm-attach-'), 'refused.txt')
  const callId = 'native-permission-attach-refusal'
  const start = await native.modelScript.queue(
    {
      toolCalls: [
        bashToolCall(native.provider, callId, `printf refused > ${quotePosixShellArgument(protectedFile)}`),
      ],
    },
    { text: 'Received the attached refusal feedback.' },
  )
  await sendMessage(native.page, native.modelScript.prompt('Run the scripted permission probe.'))
  await native.modelScript.waitForSteps(start + 1)
  await waitForControlBanner(native.page)
  expect(existsSync(protectedFile)).toBe(false)

  // Every decision shows while the composer is empty, so this row is the widest one.
  await expectActionRowAtComposerEdge(native.page, 'a permission')
  await inNarrowComposer(native.page, () => expectActionRowAtComposerEdge(native.page, 'a permission in a narrow composer'))
  const source = writeAttachmentFixture('text', 'perm-evidence.txt')
  await attachFile(native.page, source)
  await expect(attachmentPills(native.page)).toContainText('perm-evidence.txt')
  await expectAttachmentStripBetweenBannerAndEditor(native.page)

  await expect(controlButton(native.page, 'deny')).toHaveText('Send Feedback')
  await expectActionRowAtComposerEdge(native.page, 'a refusal with a file')
  await answerControl(native.page, 'deny')
  await expectNoControlBanner(native.page)
  await native.modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(native.page)
  expect(existsSync(protectedFile)).toBe(false)

  const result = nativeToolResult(await native.modelScript.requestAt(start + 1), callId)
  expectStagedUpload(result, source)
  await expectAnswerRowNamesFile(native.page, 'Sent feedback:', 'perm-evidence.txt')
})

claudeTest('moves no button of a permission prompt on a phone while the answer goes out', async ({ native }) => {
  const { page } = native
  await chooseSettingsOption(page, 'permissionMode-default')
  await waitForSettingsIdle(page)
  const file = join(createTestDirectory('claude-native-row-'), 'row.txt')
  await native.modelScript.fallback({ text: 'The command ended.' })
  await native.modelScript.queue({ toolCalls: [bashToolCall(native.provider, 'native-row', `printf row > ${quotePosixShellArgument(file)}`)] })
  await sendMessage(page, native.modelScript.prompt('Write the file.'))
  await waitForControlBanner(page)
  await page.setViewportSize({ width: 390, height: 780 })
  await stableBox(controlButton(page, 'allow'))

  const record = await recordActionRow(page)
  await controlButton(page, 'allow').click()
  await expectNoControlBanner(page)
  const { places, busyNames } = await record()
  expect(busyNames).toEqual(['Sending your answer…'])
  expect(Object.keys(places)).toEqual(expect.arrayContaining(['control-allow-btn', 'control-deny-btn']))
  for (const [button, seen] of Object.entries(places))
    expect(seen, button).toHaveLength(1)
  await expect.poll(() => existsSync(file)).toBe(true)
})
