import type { PDFScenario } from '../helpers/pdfPathScenario'
import { randomUUID } from 'node:crypto'
import { existsSync, mkdirSync, readdirSync, readFileSync, truncateSync, unlinkSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { expect } from '@playwright/test'
import { CODEX_OPTION } from '../../../src/generated/contracts/codex-protocol'
import { AgentInputQueuePauseReason, AgentInputState, MessageSource, WorkerAgentInputService } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { codexProcessTest, codexTest } from '../codex-fixtures'
import { getTestChannel } from '../helpers/api'
import { attachmentPills, expectAttachmentOutcome, sendWithAttachment, writeAttachmentFixture } from '../helpers/attachments'
import { withCleanup } from '../helpers/cleanup'
import { stepRequest } from '../helpers/mockModelScript'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { readNativeInputQueue } from '../helpers/nativeInputQueueIdle'
import { expectNativeInputRefusal } from '../helpers/nativeInputQueueRefusal'
import { nativeMessageBody, readNativeMessageSnapshot } from '../helpers/nativeMessages'
import { assertPrivateNativePath } from '../helpers/nativePrivatePath'
import { currentNativeAgent, expectNativeOptionValue, nativeModelConversationTurns, nativeModelLastUserText, nativeTextStep } from '../helpers/nativeScenario'
import { runNativeToolTurn, waitForNativeToolSteps } from '../helpers/nativeToolExecution'
import { waitForWorkerConnection } from '../helpers/nativeWorkerRestart'
import { containsPDFPath, expectPDFBytes, nextPDFRequest, readPDFPath } from '../helpers/pdfPathProof'
import { exercisePDFPathSend, exercisePDFPathSteer, expectNoPDFSourceData, expectPDFHistory, openPDFWorkspace, pdfReadStep, pdfRouteTitle, verifyPDFRead } from '../helpers/pdfPathScenario'
import { queuedInputRow, steerButton } from '../helpers/steer'
import { expectToastRecorded } from '../helpers/toast'
import { assistantBubbles, composerEditor, fillComposer, inputQueue, sendMessage, userBubbles, waitForAgentIdle, waitForNativeSettingsHydrated } from '../helpers/ui'
import { ensureWorkerOnline, restartWorker, stopWorker, waitForWorkerOffline } from '../process-control-fixtures'
import { readCodexPDFToolResult } from './execResult'
import { waitForCodexPDFCheckpoint } from './resumeCheckpoint'
import { nativeContext } from './scenarios'

for (const profile of [':workspace', ':read-only']) {
  for (const route of ['ordinary', 'nested', 'preempt']) {
    codexTest(`${pdfRouteTitle(route)} under ${profile}`, async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
      const context = await nativeContext({
        page,
        modelScript,
        leapmuxServer,
        workspaceId: authenticatedEmptyWorkspace.workspaceId,
      })
      const directory = await openPDFWorkspace(context, route === 'nested', {
        optionValues: { permissionMode: 'on-request', [CODEX_OPTION.PermissionProfile]: profile },
      })
      await expectNativeOptionValue(context, CODEX_OPTION.PermissionProfile, profile)
      await expectNativeOptionValue(context, 'permissionMode', 'on-request')
      context.readToolResult = readCodexPDFToolResult
      const options: PDFScenario = { directory }
      if (route === 'preempt')
        await exercisePDFPathSteer(context, options, 'preempt')
      else
        await exercisePDFPathSend(context, options)
    })
  }
}

codexTest('reads two PDFs with the same name', async ({ native }) => {
  const { page, modelScript } = native
  const directory = (await currentNativeAgent(native)).workingDir
  const first = pdfReadStep(native, { directory }, { name: 'same.pdf' })
  const second = pdfReadStep(native, { directory }, { name: first.name, ordinal: 2, marker: first.marker })
  const files = [first, second]
  expect(first.bytes.equals(second.bytes)).toBe(false)
  await waitForNativeSettingsHydrated(page)
  await page.getByTestId('file-input').setInputFiles(files.map(file => file.source))
  await expect(attachmentPills(page)).toHaveCount(2)
  const start = await modelScript.queue(first.step, second.step, nativeTextStep(native, first.answer))
  await sendWithAttachment(page, first.prompt)
  await waitForNativeToolSteps(native, start + 3)
  const status = await modelScript.status()
  const request = stepRequest(status, start)
  expectNoPDFSourceData(request, files)
  const text = nativeModelLastUserText(request)
  const paths = new Set<string>()
  for (const [i, read] of files.entries()) {
    const path = readPDFPath(text, {
      names: ['same.pdf', 'same.pdf'],
      ordinal: i + 1,
      marker: first.marker,
      root: read.root,
    })
    assertPrivateNativePath(path, directory)
    expect(path).not.toBe(read.source)
    expect(readFileSync(path).equals(read.bytes)).toBe(true)
    paths.add(path)
    expect(stepRequest(status, start + i).response?.toolCalls).toEqual([
      read.call(path),
    ])
    const next = nextPDFRequest(status, start + i, read.callId)
    const result = readCodexPDFToolResult(next, read.callId)
    expectPDFBytes(read, { callId: read.callId, ...result })
  }
  expect(paths.size).toBe(2)
  await page.reload()
  const user = userBubbles(page).filter({ hasText: first.marker })
  await expect(user).toHaveCount(1)
  expect((await user.textContent())?.split(first.name)).toHaveLength(3)
  await expect(user).not.toContainText(first.root)
  await expect(assistantBubbles(page).filter({ hasText: first.answer })).toHaveCount(1)
})

codexTest('sends a PDF without typed text', async ({ native }) => {
  const { page, modelScript } = native
  await sendNativeAnswer(native, 'Prepare for an attachment without text.', 'Ready.')
  const agent = await currentNativeAgent(native)
  const read = pdfReadStep(native, { directory: agent.workingDir }, { name: 'only.pdf', marker: '' })
  const start = await modelScript.queue(read.step, nativeTextStep(native, read.answer))
  await expectAttachmentOutcome(page, 'pdf', { supported: true, fixturePath: read.source })
  await expect(composerEditor(page)).toHaveText('')
  await page.getByTestId('send-button').filter({ visible: true }).click()
  await expect(attachmentPills(page)).toHaveCount(0)
  await waitForNativeToolSteps(native, start + 2)
  await verifyPDFRead({ ...native, readToolResult: readCodexPDFToolResult }, read, start)
  await page.reload()
  await expect(userBubbles(page).filter({ hasText: read.name })).toHaveCount(1)
  await expect(assistantBubbles(page).filter({ hasText: read.answer })).toHaveCount(1)
  const rows = (await readNativeMessageSnapshot(native, agent.id)).messages.filter(message => message.source === MessageSource.USER).map(nativeMessageBody)
  expect(rows.at(-1)).toEqual({
    content: '',
    attachments: [
      { filename: read.name, mime_type: 'application/pdf' },
    ],
  })
})

codexTest('refuses an empty PDF by filename before a tool turn', async ({ native }) => {
  const { page, modelScript } = native
  const agent = await currentNativeAgent(native)
  const file = writeAttachmentFixture('pdf', 'empty.pdf')
  truncateSync(file, 0)
  await expectAttachmentOutcome(page, 'pdf', { supported: true, fixturePath: file })
  const text = 'Read this file.'
  await fillComposer(page, text)
  await page.getByTestId('send-button').filter({ visible: true }).click()
  await expectToastRecorded(page, /empty\.pdf.*empty/i)
  await expect(composerEditor(page)).toContainText(text)
  await expect(attachmentPills(page)).toContainText('empty.pdf')
  expect((await modelScript.status()).requests).toHaveLength(0)
  expect(existsSync(join(agent.workingDir, '.leapmux', 'uploads', 'pdfs'))).toBe(false)
})

codexProcessTest('reads the earlier PDF after a Worker restart', async ({ native, separateHubWorker }) => {
  const context = { ...native, readToolResult: readCodexPDFToolResult }
  const { page, modelScript } = native
  const directory = (await currentNativeAgent(native)).workingDir
  const { read, path } = await exercisePDFPathSend(context, { directory })
  await waitForAgentIdle(page)
  const before = await currentNativeAgent(native)
  const pdfInput = {
    marker: read.marker,
    root: read.root,
    names: [read.name],
    ordinal: 1,
  }
  await waitForCodexPDFCheckpoint(native.leapmuxServer.agentEnv?.CODEX_HOME ?? '', {
    sessionId: before.agentSessionId,
    pdfInput,
    pdfPath: path,
    answer: read.answer,
  })
  const batches = readdirSync(read.root)
  expect(batches).toHaveLength(1)
  await withCleanup(async () => {
    await stopWorker(separateHubWorker)
    await waitForWorkerOffline(separateHubWorker)
    await waitForWorkerConnection(page, false)
    await restartWorker(separateHubWorker)
    await waitForWorkerConnection(page, true)
    const restored = await currentNativeAgent(native)
    expect(restored.id).toBe(before.id)
    expect(restored.agentSessionId).toBe(before.agentSessionId)
    const fresh = pdfReadStep(context, { directory }, { name: read.name, original: read })
    const { start, toolRequest } = await runNativeToolTurn(context, {
      ...fresh.step,
      prompt: 'Read the earlier attachment again.',
      answer: fresh.answer,
    })
    expect(containsPDFPath(nativeModelLastUserText(toolRequest), path)).toBe(false)
    const original = nativeModelConversationTurns(toolRequest).filter(turn => turn.role === 'user' && turn.text.includes(read.marker))
    expect(original).toHaveLength(1)
    expect(readPDFPath(original[0]!.text, pdfInput)).toBe(path)
    const status = await modelScript.status()
    expect(stepRequest(status, start).response?.toolCalls).toEqual([
      fresh.call(path),
    ])
    const result = readCodexPDFToolResult(nextPDFRequest(status, start, fresh.callId), fresh.callId)
    expectPDFBytes(fresh, { callId: fresh.callId, ...result })
    expect(readFileSync(path).equals(read.bytes)).toBe(true)
    expect(readdirSync(read.root)).toEqual(batches)
  }, async () => { await ensureWorkerOnline(separateHubWorker) })
})

for (const steer of [false, true]) {
  codexTest(steer ? 'keeps a failed PDF steer for explicit retry' : 'retries a failed PDF upload', async ({ native }) => {
    const context = { ...native, readToolResult: readCodexPDFToolResult }
    const { page, leapmuxServer: server, modelScript } = native
    const agent = await currentNativeAgent(native)
    const agentId = agent.id
    const read = pdfReadStep(context, { directory: agent.workingDir })
    const gate = 'hold-before-pdf'
    const first = 'The original turn completed.'
    const queue = () => readNativeInputQueue(server, agentId)
    mkdirSync(dirname(read.root), { recursive: true })
    writeFileSync(read.root, 'obstruction', { flag: 'wx' })
    await withCleanup(async () => {
      if (steer) {
        await modelScript.queue({ text: first, gate })
        await sendMessage(page, modelScript.prompt('Hold this turn.'))
        await modelScript.waitForGate(gate)
      }
      const start = await modelScript.queue(read.step, nativeTextStep(native, read.answer))
      await read.send()
      if (steer) {
        await steerButton(queuedInputRow(page, read.marker)).click()
        await expect.poll(async () => (await queue()).items[0]?.state).toBe(AgentInputState.FAILED)
        expect((await queue()).pauseReason).toBe(AgentInputQueuePauseReason.DELIVERY_FAILED)
        await modelScript.releaseGate(gate)
        await expect(assistantBubbles(page).filter({ hasText: first })).toHaveCount(1)
        await waitForAgentIdle(page)
      }
      const failed = await expectNativeInputRefusal(native, 'save PDF attachments')
      expect((await queue()).pauseReason).toBe(AgentInputQueuePauseReason.DELIVERY_FAILED)
      expect((await modelScript.status()).nextStep).toBe(start)
      const channel = await getTestChannel(server.hubUrl, server.adminToken)
      const clientId = randomUUID()
      const edit = { agentId, inputId: failed.id, clientId }
      const item = await channel.callWorker(server.workerId, WorkerAgentInputService.method.beginQueuedAgentInputEdit, edit)
      try {
        expect(item.text).toBe(read.prompt)
        expect(item.attachments).toHaveLength(1)
        expect(item.attachments[0]?.filename).toBe(read.name)
        expect(read.bytes.equals(item.attachments[0]!.data)).toBe(true)
      }
      finally {
        await channel.callWorker(server.workerId, WorkerAgentInputService.method.cancelQueuedAgentInputEdit, edit)
      }
      unlinkSync(read.root)
      await inputQueue(page).getByTestId(`queued-input-${failed.id}`).getByRole('button', { name: 'Retry', exact: true }).click()
      await waitForNativeToolSteps(native, start + 2)
      await verifyPDFRead(context, read, start)
      await expectPDFHistory(context, read)
      expect(readdirSync(read.root)).toHaveLength(1)
      expect((await modelScript.status()).requests).toHaveLength(start + 2)
    }, async () => { await modelScript.releaseGateIfHeld(gate) })
  })
}
