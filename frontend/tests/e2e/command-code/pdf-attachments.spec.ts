import type { Buffer } from 'node:buffer'
import { execFileSync } from 'node:child_process'
import { existsSync, mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { commandCodeTest } from '../command-code-fixtures'
import { withCleanup } from '../helpers/cleanup'
import { pasteText } from '../helpers/composer'
import { nativeTextStep } from '../helpers/nativeScenario'
import { waitForNativeToolSteps } from '../helpers/nativeToolExecution'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { nextPDFRequest, PDF_PARAGRAPH } from '../helpers/pdfPathProof'
import { exerciseRefusalWithoutUpload, openPDFWorkspace, pdfReadStep, verifyPDFRead } from '../helpers/pdfPathScenario'
import { readToolCall } from '../helpers/providerToolCalls'
import { uniqueMarker } from '../helpers/shellArguments'
import { steerQueuedInput } from '../helpers/steer'
import { focusComposer, sendMessage } from '../helpers/ui'
import { nativeContext } from './scenarios'

function stagePDF(directory: string, root: string, bytes: Buffer) {
  mkdirSync(root, { recursive: true, mode: 0o700 })
  const batch = join(root, uniqueMarker().slice(0, 13))
  mkdirSync(batch, { mode: 0o700 })
  const path = join(batch, '001.pdf')
  writeFileSync(path, bytes, { flag: 'wx', mode: 0o600 })
  if (existsSync(join(directory, '.git')))
    execFileSync('git', ['check-ignore', '--', path], { cwd: directory })
  return path
}

commandCodeTest('refuses the unsupported native pdf attachment and keeps it out of the next request', async ({ native }) => {
  await exerciseRefusalWithoutUpload(native, 'pdf')
})

for (const route of ['ordinary', 'nested', 'steer']) {
  commandCodeTest(`checks sandbox access to a staged PDF via ${route}`, async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const directory = await openPDFWorkspace(context, route === 'nested', {
      optionValues: { permissionMode: 'default' },
    })
    const read = pdfReadStep(context, { directory })
    const staged = stagePDF(directory, read.root, read.bytes)
    const stagedPrompt = `${read.prompt}\n\n${PDF_PARAGRAPH}\n${JSON.stringify({ name: read.name, path: staged })}`
    const pasteStagedPrompt = async () => {
      // Typing Enter creates separate paragraphs and adds a blank line before the JSON mapping.
      const editor = await focusComposer(page)
      await pasteText(page, stagedPrompt)
      await expect(editor).toContainText(staged)
    }
    const control = join(directory, 'control.txt')
    const marker = uniqueMarker('CONTROL')
    writeFileSync(control, marker, { flag: 'wx' })
    const controlID = uniqueMarker('control')
    const fileID = uniqueMarker('file')
    // Default refuses every shell command before execution. Hold a permitted file read to test steering.
    const gate = uniqueMarker('hold')
    const steer = route === 'steer'
    const controlStep = {
      toolCalls: [
        readToolCall(context.provider, controlID, control),
      ],
    }
    const start = await modelScript.queue(
      ...(steer
        ? [
            { ...controlStep, gate },
            read.step,
          ]
        : [read.step, controlStep]),
      {
        toolCalls: [
          readToolCall(context.provider, fileID, staged),
        ],
      },
      nativeTextStep(context, read.answer),
    )
    await withCleanup(async () => {
      if (steer) {
        await sendMessage(page, modelScript.prompt('Read the text control.'))
        await modelScript.waitForGate(gate)
        await pasteStagedPrompt()
        await steerQueuedInput(page, { message: '', match: read.marker })
        await modelScript.releaseGateIfHeld(gate)
      }
      else {
        await pasteStagedPrompt()
        await sendMessage(page, '')
      }
      await waitForNativeToolSteps(context, start + 4)
    }, async () => { await modelScript.releaseGateIfHeld(gate) })
    const shellStep = steer
      ? start + 1
      : start
    const fileStep = steer
      ? start
      : start + 1
    const status = await modelScript.status()
    const proof = await verifyPDFRead(context, read, shellStep, false)
    expect(proof.path).toBe(staged)
    expect(proof.request.response?.toolCalls).toEqual([
      read.call(proof.path),
    ])
    expect(nativeToolResult(nextPDFRequest(status, shellStep, read.callId), read.callId)).toContain('Tool "shell_command" requires permissions')
    expect(nativeToolResult(nextPDFRequest(status, fileStep, controlID), controlID)).toContain(marker)
    const converted = nativeToolResult(nextPDFRequest(status, start + 2, fileID), fileID)
    expect(converted).not.toContain(read.bytes.toString('base64'))
    expect(converted).toContain('read_file cannot attach PDF content')
  })
}
