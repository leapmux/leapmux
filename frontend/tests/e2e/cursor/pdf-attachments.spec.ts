import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import type { PDFRead } from '../helpers/pdfPathScenario'
import { expect } from '@playwright/test'
import { CURSOR_OPTION } from '../../../src/generated/contracts/cursor-protocol'
import { isObject } from '../../../src/lib/jsonPick'
import { cursorTest } from '../cursor-fixtures'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { nativeMessageBody, readNativeMessageSnapshot } from '../helpers/nativeMessages'
import { currentNativeAgent, expectNativeOptionValue } from '../helpers/nativeScenario'
import { approveNativeToolsUntil } from '../helpers/nativeToolExecution'
import { expectPDFBytes, nextPDFRequest } from '../helpers/pdfPathProof'
import { exercisePDFPathQueue, exerciseRefusalWithoutUpload, expectPDFHistory, openPDFWorkspace, pdfReadStep, pdfRouteTitle, verifyPDFRead } from '../helpers/pdfPathScenario'
import { assistantBubbles, waitForAgentIdle } from '../helpers/ui'
import { cursorNativeToolOutput } from './nativeExecutionScenario'
import { nativeContext } from './scenarios'

cursorTest('keeps refused binary attachments out of the next request', async ({ native }) => {
  await exerciseRefusalWithoutUpload(native, { kind: 'binary', fileName: 'cursor-blob.bin' })
})

async function proveCursorRead(context: ManagedNativeScenarioContext, read: PDFRead, start: number) {
  const { page, modelScript } = context
  await modelScript.waitForSteps(start + 1)
  await approveNativeToolsUntil(page, () => assistantBubbles(page).filter({ hasText: read.answer }).first().isVisible())
  await waitForAgentIdle(page)
  const output = await cursorNativeToolOutput(context, read.callId)
  if (output.exitCode !== 0 || output.stderr !== '' || typeof output.stdout !== 'string')
    throw new Error('Cursor did not complete the PDF read with clean stdout.')
  expectPDFBytes(read, { callId: read.callId, text: output.stdout, exitCode: 0 })
  const neutral = 'Reply once to this new prompt.'
  await sendNativeAnswer(context, neutral, 'The neutral prompt completed.')
  // The HTTP/2 response can stay open. Check the command Cursor actually executed in the Worker transcript.
  const { request, path } = await verifyPDFRead(context, read, start, false)
  if (!isObject(request.body) || typeof request.body.conversationId !== 'string' || !request.body.conversationId)
    throw new Error('The PDF Run needs an actual Cursor conversation ID.')
  const conversation = request.body.conversationId
  const snapshot = await readNativeMessageSnapshot(context, (await currentNativeAgent(context)).id)
  const calls = snapshot.messages.filter(message => message.spanId === read.callId).map(nativeMessageBody).filter(frame => isObject(frame) && frame.toolCallId === read.callId && isObject(frame.rawInput))
  expect(calls).toContainEqual(expect.objectContaining({
    rawInput: expect.objectContaining(read.call(path).arguments!),
  }))
  const next = nextPDFRequest(await modelScript.status(), start, { service: true }, (candidate) => {
    if (!isObject(candidate.body) || !candidate.body.conversationId)
      return 'unknown'
    return candidate.body.conversationId === conversation
      ? 'target'
      : 'other'
  })
  expect(next.body).toMatchObject({
    prompt: expect.stringContaining(neutral),
    conversationId: conversation,
  })
  expect(next.serverContext?.conversationId).toBe(conversation)
  const executions = next.serverContext?.previousExecutions
  const receipt = executions?.[0]
  const shellHeader = 'Exit code: 0\n'
  if (executions?.length !== 1 || !receipt || receipt.kind !== 'shell' || !receipt.success || receipt.exitCode !== 0
    || receipt.text !== shellHeader + output.stdout) {
    throw new Error('The Cursor service did not retain the exact client shell receipt.')
  }
  expectPDFBytes(read, {
    ...receipt,
    text: receipt.text.slice(shellHeader.length),
  })
}

for (const route of ['ordinary', 'nested', 'queue']) {
  cursorTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const directory = await openPDFWorkspace(context, route === 'nested')
    await expectNativeOptionValue(context, CURSOR_OPTION.BypassPermissions, 'false')
    const options = { directory }
    if (route === 'queue') {
      await exercisePDFPathQueue(context, options, {
        steps: read => [
          { ...read.step, text: read.answer },
        ],
        verify: (read, start) => proveCursorRead(context, read, start),
      })
      return
    }
    const read = pdfReadStep(context, options)
    const start = await modelScript.queue({ ...read.step, text: read.answer })
    await read.send()
    await proveCursorRead(context, read, start)
    await expectPDFHistory(context, read)
  })
}
