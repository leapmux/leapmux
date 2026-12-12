import type { Locator, Page } from '@playwright/test'
import type { AgentOpenOverrides } from '../agentSettings'
import type { RefusedAttachment } from './attachmentModelProbe'
import type { MockModelMatcher, MockModelRequestRecord, MockModelStep } from './mockModelScript'
import type { ManagedNativeScenarioContext } from './nativeScenario'
import type { NativeApprovalOptions } from './nativeToolExecution'
import type { PDFRequestOwner } from './pdfPathProof'
import { Buffer } from 'node:buffer'
import { execFileSync } from 'node:child_process'
import { existsSync, lstatSync, mkdirSync, readFileSync, realpathSync, writeFileSync } from 'node:fs'
import { basename, join } from 'node:path'
import { Code } from '@connectrpc/connect'
import { expect } from '@playwright/test'
import { INTERRUPTION_MARKER } from '../../../src/components/chat/assembledMessage'
import { BACKGROUND_TASK_ROLE_CAPABILITIES } from '../../../src/generated/contracts/background-task-roles'
import { AgentActivityState, AgentInputState, BackgroundTaskKind, MessageSource, QueuedInputDispatch, WorkerAgentInputService } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { isObject } from '../../../src/lib/jsonPick'
import { getTestChannel } from './api'
import { exerciseAttachmentRefusal } from './attachmentModelProbe'
import { attachmentPills, expectAttachmentOutcome, PDF_PAGE_MARKER, sendWithAttachment, writeAttachmentFixture } from './attachments'
import { cleanupOnFailure, finishCleanup, withCleanup } from './cleanup'
import { pasteText } from './composer'
import { cssAttributeValue } from './cssAttribute'
import { parseGenerationCounters } from './generationProgress'
import { ruleRequest, stepRequest } from './mockModelScript'
import { newNativeWorkingDir, openNativeAgent } from './nativeAgentOpen'
import { readNativeInputQueue } from './nativeInputQueueIdle'
import { nativeMessageBody, readNativeMessageSnapshot } from './nativeMessages'
import { assertPrivateNativePath } from './nativePrivatePath'
import { currentNativeAgent, nativeModelContextText, nativeModelLastUserText, nativeTextStep, selectedAgentTabId } from './nativeScenario'
import { readNativeSidebarSnapshot } from './nativeSidebarSnapshot'
import { approveNativeToolsUntil, runNativeToolTurn, waitForNativeToolSteps } from './nativeToolExecution'
import { containsPDFPath, expectPDFBytes, nextPDFRequest, PDF_PARAGRAPH, pdfPathCapture, readPDFPath, readPlainPDFToolResult } from './pdfPathProof'
import { bashToolCall } from './providerToolCalls'
import { deliberateWorkingDir, gitRepositoryWorkingDir } from './providerWorkingDir'
import { quotePosixShellArgument, uniqueMarker } from './shellArguments'
import { queuedInputRow, steerQueuedInput } from './steer'
import { AGENT_TAB_SELECTOR, tabIdSelector } from './tabSelectors'
import { createToolOutputControl } from './toolOutputControl'
import { assistantBubbles, controlBanner, focusComposer, interruptButton, messageContents, sendMessage, tabById, userBubbles, waitForAgentIdle } from './ui'

type Context = ManagedNativeScenarioContext

export interface PDFScenario {
  directory: string
  staged?: boolean
  requireReadApproval?: boolean
  owner?: PDFRequestOwner
  verifyServiceCall?: (read: PDFRead, path: string, next: MockModelRequestRecord) => Promise<void>
  xml?: boolean
  wrapOutput?: boolean
  currentInput?: (request: MockModelRequestRecord, marker: string) => string
  native?: {
    capture: { path: string, pattern: string }
    read: (text: string, request: MockModelRequestRecord, source: string) => string
  }
}

export async function exerciseRefusalWithoutUpload(context: Context, file: RefusedAttachment) {
  const { workingDir } = await currentNativeAgent(context)
  const before = (await context.modelScript.status()).requests.length
  const clean = await exerciseAttachmentRefusal(context, file)
  const requests = (await context.modelScript.status()).requests.slice(before)
  // A provider can generate a title for the clean turn.
  expect(requests.filter(request => request.rule !== 'title-system')).toEqual([clean])
  expect(existsSync(join(workingDir, '.leapmux', 'uploads'))).toBe(false)
}

export function pdfRouteTitle(route: string) {
  if (route.includes('child'))
    return `delivers a PDF to the addressed child via ${route}`
  return route === 'ordinary' || route === 'nested'
    ? `delivers the attached PDF through a native tool via ${route}`
    : `delivers the queued PDF through a native tool via ${route}`
}

export async function openPDFWorkspace(context: Context, nested: boolean, overrides: AgentOpenOverrides = {}) {
  const directory = nested
    ? gitRepositoryWorkingDir('pdf-project-')
    : newNativeWorkingDir(context, 'pdf-ordinary-')
  const workingDir = nested
    ? deliberateWorkingDir(join(directory, 'nested'), 'The Git root holds the PDF above the agent working directory.')
    : directory
  if (nested)
    mkdirSync(workingDir)
  await openNativeAgent(context, { workingDir, overrides })
  return directory
}

function pdfSource(name: string) {
  const source = writeAttachmentFixture('pdf', name)
  const original = readFileSync(source)
  const offset = original.lastIndexOf('%%EOF')
  const trailer = /trailer\n<< .* >>\nstartxref\n(\d+)\n%%EOF\n$/.exec(original.toString('ascii'))
  if (!trailer || !original.includes(PDF_PAGE_MARKER) || original.indexOf('xref\n') !== Number(trailer[1]))
    throw new Error('The PDF fixture needs a page marker and a valid cross-reference table.')
  const bytes = Buffer.concat([
    original.subarray(0, offset),
    Buffer.from(`%${uniqueMarker()}`),
    Buffer.from([0x80, 0xFE, 0xFF, 10]),
    original.subarray(offset),
  ])
  writeFileSync(source, bytes)
  return { source, bytes }
}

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

export function pdfReadStep(context: Context, options: PDFScenario, file?: {
  name: string
  ordinal?: number
  marker?: string
  original?: { source: string, bytes: Buffer }
}) {
  const marker = file?.marker ?? uniqueMarker('PDFINPUT')
  const callId = uniqueMarker('read')
  const nonce = uniqueMarker()
  const approvalText = `${nonce}!`
  const delimiter = `PDF${approvalText}`
  const name = file?.name ?? `${uniqueMarker('document')}.pdf`
  const { source, bytes } = file?.original ?? pdfSource(name)
  const root = join(options.directory, '.leapmux', 'uploads', 'pdfs')
  const staged = options.staged
    ? stagePDF(options.directory, root, bytes)
    : undefined
  const marked = context.modelScript.prompt(marker).replace('\n\n', ' ')
  const prompt = staged
    ? `${marked}\n\n${PDF_PARAGRAPH}\n${JSON.stringify({ name, path: staged })}`
    : marked
  const capture = options.native?.capture ?? pdfPathCapture(root, file?.ordinal ?? 1)
  const encode = 'require("node:fs").readFileSync(process.argv[1]).toString("base64")'
  const value = options.wrapOutput
    ? `${encode}.match(/.{1,512}/g).join("\\n")`
    : encode
  const program = `const d="PDF"+"${nonce}!";console.log(d+${value}+d)`
  const command = (path: string) => `node -e ${quotePosixShellArgument(program)} ${quotePosixShellArgument(path)}`
  const call = (path: string) => bashToolCall(context.provider, callId, command(path))
  const step = {
    toolCalls: [
      call(capture.path),
    ],
    captures: {
      batch: options.xml
        ? capture.pattern.replaceAll('"', '&quot;')
        : capture.pattern,
    },
  }
  const answer = uniqueMarker('PDFANSWER')
  const prepare = async () => {
    if (!staged) {
      await expectAttachmentOutcome(context.page, 'pdf', { supported: true, fixturePath: source })
      return prompt
    }
    // Typing Enter creates separate paragraphs and adds a blank line before the JSON mapping.
    const editor = await focusComposer(context.page)
    await pasteText(context.page, prompt)
    await expect(editor).toContainText(staged)
    return ''
  }
  const send = async () => {
    const text = await prepare()
    if (staged)
      await sendMessage(context.page, text)
    else
      await sendWithAttachment(context.page, text)
  }
  const steer = async () => steerQueuedInput(context.page, { message: await prepare(), match: marker })
  return {
    marker,
    callId,
    delimiter,
    approvalText,
    source,
    name,
    bytes,
    prompt,
    root,
    staged,
    call,
    step,
    answer,
    send,
    steer,
    options,
  }
}

export type PDFRead = ReturnType<typeof pdfReadStep>

export function expectNoPDFSourceData(request: MockModelRequestRecord, files: readonly Pick<PDFRead, 'source' | 'bytes'>[]) {
  const input = nativeModelContextText(request)
  if (input.includes(PDF_PAGE_MARKER) || files.some(({ source, bytes }) => containsPDFPath(input, source) || input.includes(bytes.toString('base64'))))
    throw new Error('The PDF input leaked source data or the fixture path.')
}

export async function verifyPDFRead(context: Context, read: PDFRead, selector: number | string, checkResult = true) {
  const status = await context.modelScript.status()
  const request = typeof selector === 'number'
    ? stepRequest(status, selector)
    : ruleRequest(status, selector)
  const { options, marker, callId, source, root, bytes, name } = read
  const text = options.currentInput?.(request, marker)
    ?? context.readConversationTurns?.(request).findLast(turn => turn.role === 'user')?.text
    ?? nativeModelLastUserText(request)
  const path = readPDFPath(text, {
    root,
    marker,
    names: [name],
    ordinal: 1,
    ...(options.native
      ? {
          nativePath: (input: string) => options.native!.read(input, request, source),
        }
      : {}),
  })
  if (read.staged)
    expect(path).toBe(read.staged)
  expectNoPDFSourceData(request, [read])
  if (checkResult) {
    const service = options.verifyServiceCall
    if (!service) {
      expect(request.response?.toolCalls).toEqual([
        read.call(path),
      ])
    }
    const next = nextPDFRequest(status, selector, service
      ? { service: true }
      : callId, options.owner)
    await service?.(read, path, next)
    const result = await (context.readToolResult ?? readPlainPDFToolResult)(next, callId)
    expectPDFBytes(read, { callId, ...result }, options.wrapOutput)
  }
  assertPrivateNativePath(path, options.directory)
  expect(realpathSync(path)).toBe(path)
  expect(path).not.toBe(realpathSync(source))
  expect(lstatSync(path).isFile()).toBe(true)
  expect(readFileSync(path).equals(bytes)).toBe(true)
  return { path, request }
}

export async function expectPDFHistory(context: Context, read: PDFRead) {
  const { page } = context
  const user = userBubbles(page).filter({ hasText: read.marker })
  const [agent] = await Promise.all([
    currentNativeAgent(context),
    expect(user).toHaveCount(1),
    expect(assistantBubbles(page).filter({ hasText: read.answer }).first()).toBeVisible(),
  ])
  await expect.poll(async () => (await readNativeInputQueue(context.leapmuxServer, agent.id)).items).toEqual([])
  if (read.staged)
    return
  await Promise.all([
    expect(attachmentPills(page)).toHaveCount(0),
    expect(user).toContainText(read.name),
  ])
  // The Worker snapshot uses the selected ID and an independent channel. It needs no browser state.
  const [{ messages }] = await Promise.all([
    readNativeMessageSnapshot(context, agent.id),
    page.reload(),
  ])
  await Promise.all([
    expect(user).toHaveCount(1),
    expect(user).toContainText(read.name),
  ])
  expect((await user.textContent())?.split(basename(read.source))).toHaveLength(2)
  const rows = messages.filter(message => message.source === MessageSource.USER).map(nativeMessageBody).filter(row => isObject(row) && typeof row.content === 'string' && row.content.includes(read.marker))
  expect(rows).toEqual([
    {
      content: read.prompt,
      attachments: [
        { filename: read.name, mime_type: 'application/pdf' },
      ],
    },
  ])
}

export async function exercisePDFPathSend(context: Context, options: PDFScenario) {
  const read = pdfReadStep(context, options)
  const approval = options.requireReadApproval
    ? pdfReadApproval(context.page, (await currentNativeAgent(context)).id, read)
    : undefined
  const { start } = await runNativeToolTurn(context, {
    ...(approval
      ? { approval }
      : {}),
    ...read.step,
    prompt: read.prompt,
    answer: read.answer,
    send: read.send,
  })
  const proof = await verifyPDFRead(context, read, start)
  await expectPDFHistory(context, read)
  return { ...proof, read }
}

/** Find Allow in the selected owner's editor while its banner describes the expected operation. */
export function pdfApprovalButton(page: Page, ownerId: string, operation: string | RegExp): Locator {
  const tab = page.locator(`${AGENT_TAB_SELECTOR}${tabIdSelector(ownerId)}[aria-selected="true"]`)
  // The focused editor can render outside its tile. Match both elements by the same agent ID.
  return page.locator('body').filter({ has: tab }).locator(`[data-testid="agent-editor-panel"][data-agent-id="${cssAttributeValue(ownerId)}"]`).filter({
    has: controlBanner(page).filter({ hasText: operation }),
    visible: true,
  }).getByTestId('control-allow-btn').filter({ visible: true })
}

function pdfReadApproval(page: Page, ownerId: string, read: PDFRead): NativeApprovalOptions {
  return {
    allow: pdfApprovalButton(page, ownerId, read.approvalText),
    requireApproval: true,
  }
}

/** A child can ask for approval before its opening operation resolves. */
export async function withPDFChildApprovals<T>(
  context: Pick<Context, 'page'>,
  operation: () => Promise<T>,
  allow: NonNullable<NativeApprovalOptions['allow']>,
  release: () => Promise<void>,
): Promise<T> {
  let done = false
  const work = operation().finally(() => {
    done = true
  })
  const approvals = approveNativeToolsUntil(context.page, async () => done, {
    allow,
    canClick: () => !done,
  })
  return cleanupOnFailure(async () => (await Promise.all([work, approvals]))[0], async () => {
    done = true
    await withCleanup(release, async () => {
      await Promise.allSettled([work, approvals])
    })
  })
}

export async function exercisePDFPathSteer(context: Context, options: PDFScenario, timing: 'before' | 'during' | 'preempt', dividers = 1) {
  const { page, modelScript } = context
  const agent = await currentNativeAgent(context)
  const read = pdfReadStep(context, options)
  const gate = uniqueMarker('hold')
  const head = uniqueMarker('PARTIAL')
  const tail = uniqueMarker('UNSENT')
  const output = timing === 'during'
    ? createToolOutputControl(agent.workingDir)
    : undefined
  const beforeToolCommand = 'printf provider-steer-ready'
  const initial: MockModelStep = timing === 'preempt'
    ? {
        text: `${head} ${tail}`,
        stream: {
          chunkChars: head.length,
          delayMs: 0,
          gates: [
            { afterChunk: 1, name: gate },
          ],
        },
      }
    : {
        ...(output
          ? {}
          : { gate }),
        toolCalls: [
          bashToolCall(context.provider, uniqueMarker('held'), output
            ? `node ${quotePosixShellArgument(output.scriptPath)}`
            : beforeToolCommand),
        ],
      }
  const start = await modelScript.queue(initial, read.step, nativeTextStep(context, read.answer))
  const release = async () => {
    if (output) {
      await finishCleanup([
        output.releaseFirstOutput(),
        output.releaseFinalOutput(),
      ])
    }
    else {
      await modelScript.releaseGateIfHeld(gate)
    }
  }
  await withCleanup(async () => {
    await sendMessage(page, modelScript.prompt('Start the scripted turn.'))
    if (output) {
      await modelScript.waitForSteps(start + 1)
      await withPDFChildApprovals(context, output.waitForFirstOutput, pdfApprovalButton(page, agent.id, output.scriptPath), release)
    }
    else {
      await modelScript.waitForGate(gate)
      if (timing === 'preempt') {
        const counts = page.locator('[data-testid="thinking-indicator"]:visible [data-animated-count] > :first-child')
        await expect.poll(async () => (await counts.allTextContents()).some(count => (parseGenerationCounters(count).tokens ?? 0) > 0)).toBe(true)
      }
    }
    await expect.poll(async () => (await currentNativeAgent(context)).activityState).toBe(AgentActivityState.WORKING)
    await expect(interruptButton(page)).toBeVisible()
    await read.steer()
    if (output) {
      await output.releaseFirstOutput()
      await output.waitForSecondOutput()
      await output.releaseFinalOutput()
    }
    else if (timing !== 'preempt') {
      await modelScript.releaseGateIfHeld(gate)
    }
    if (timing === 'before' && options.requireReadApproval) {
      // Let the first command reach the next model step before counting the PDF approval.
      await approveNativeToolsUntil(page, async () => (await modelScript.status()).nextStep >= start + 2, {
        allow: pdfApprovalButton(page, agent.id, beforeToolCommand),
      })
    }
    await waitForNativeToolSteps(context, start + 3, options.requireReadApproval
      ? {
          approval: pdfReadApproval(page, agent.id, read),
        }
      : {})
    const { request } = await verifyPDFRead(context, read, start + 1)
    if (output) {
      const previous = nativeModelContextText(request)
      expect(previous).toContain(output.firstMarker)
      expect(previous).toContain(output.secondLiveTail)
    }
    if (timing === 'preempt') {
      await expect(assistantBubbles(page).filter({ hasText: head }).filter({ hasText: INTERRUPTION_MARKER })).toHaveCount(1)
      await expect(messageContents(page).filter({ hasText: tail })).toHaveCount(0)
    }
    else {
      await expect(page.locator('[data-testid="result-divider"]:visible')).toHaveCount(dividers)
    }
    await expect(queuedInputRow(page, read.marker)).toHaveCount(0)
    await expectPDFHistory(context, read)
  }, release)
}

export async function exercisePDFPathQueue(context: Context, options: PDFScenario, singleRun?: (read: PDFRead, start: number) => Promise<void>) {
  const { page, modelScript, leapmuxServer: server } = context
  const agent = await currentNativeAgent(context)
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  const gate = uniqueMarker('queue')
  const first = uniqueMarker('first')
  const read = pdfReadStep(context, options)
  const start = await modelScript.queue(
    {
      ...nativeTextStep(context, first),
      gate,
    },
    ...(singleRun
      ? [
          { ...read.step, text: read.answer },
        ]
      : [
          read.step,
          nativeTextStep(context, read.answer),
        ]),
  )
  const firstHeldRequest = (await modelScript.status()).requests.length
  await withCleanup(async () => {
    await sendMessage(page, modelScript.prompt('Hold the first answer.'))
    await modelScript.waitForGate(gate)
    await read.send()
    const queue = () => readNativeInputQueue(server, agent.id)
    await expect.poll(async () => (await queue()).items.map(({ state, canSteer, canPreempt }) => ({ state, canSteer, canPreempt })))
      .toEqual([
        { state: AgentInputState.QUEUED, canSteer: false, canPreempt: true },
      ])
    const item = (await queue()).items[0]!
    expect(item.text).toContain(read.marker)
    const row = queuedInputRow(page, read.marker).filter({ visible: true })
    await expect(row.getByRole('button', { name: 'Preempt', exact: true })).toBeVisible()
    await expect(row.getByRole('button', { name: 'Steer', exact: true })).toHaveCount(0)
    expect((await currentNativeAgent(context)).queuedInputDispatch).toBe(QueuedInputDispatch.PREEMPT)
    await expect(channel.callWorker(server.workerId, WorkerAgentInputService.method.steerQueuedAgentInput, { agentId: agent.id, inputId: item.id }))
      .rejects
      .toMatchObject({ source: 'rpc', code: Code.FailedPrecondition, message: 'agent provider does not support steering' })
    expect((await queue()).items[0]?.id).toBe(item.id)
    const held = await modelScript.status()
    expect(held.nextStep).toBe(start + 1)
    const heldRequests = held.requests.slice(firstHeldRequest)
    expect(heldRequests).toContainEqual(stepRequest(held, start))
    expectNoPDFSubmission(heldRequests, read)
    await modelScript.releaseGate(gate)
    if (singleRun) {
      await singleRun(read, start + 1)
    }
    else {
      await waitForNativeToolSteps(context, start + 3)
      await verifyPDFRead(context, read, start + 1)
    }
    expect(nativeModelContextText(await modelScript.requestAt(start + 1))).toContain(first)
    await expect(queuedInputRow(page, read.marker)).toHaveCount(0)
    await expectPDFHistory(context, read)
  }, async () => { await modelScript.releaseGateIfHeld(gate) })
}

export function expectNoPDFSubmission(requests: readonly MockModelRequestRecord[], read: Pick<PDFRead, 'marker' | 'root'>) {
  for (const request of requests) {
    const text = nativeModelContextText(request)
    if (read.marker)
      expect(text).not.toContain(read.marker)
    expect(containsPDFPath(text, read.root), 'the request contains an unexpected PDF upload path').toBe(false)
  }
}

export async function exercisePDFChild(context: Context, options: PDFScenario & { owner: PDFRequestOwner }, child: {
  parentId: string
  childId: string
  active: boolean
  approvalOwner?: string
  beforeReadApproval?: string
  matches: (marker: string) => MockModelMatcher
  complete: (answer: string) => MockModelStep
  release: () => Promise<void>
  finish?: () => Promise<void>
}) {
  const { page, modelScript } = context
  const read = pdfReadStep(context, options)
  const rule = uniqueMarker('childRead')
  const result = uniqueMarker('childResult')
  await modelScript.rule(
    {
      name: rule,
      priority: 'high',
      when: child.matches(read.marker),
      once: true,
      respond: read.step,
    },
    {
      name: result,
      priority: 'high',
      when: child.matches(read.delimiter),
      once: true,
      respond: child.complete(read.answer),
    },
  )
  expect(await selectedAgentTabId(page)).toBe(child.childId)
  await expect.poll(async () => (await readNativeInputQueue(context.leapmuxServer, child.childId)).activeTurn).toBe(child.active)
  const firstDeliveryRequest = (await modelScript.status()).requests.length
  const approvalOwner = child.approvalOwner ?? child.childId
  const readApproval = pdfApprovalButton(page, approvalOwner, read.approvalText)
  const allow = child.beforeReadApproval === undefined
    ? readApproval
    : readApproval.or(pdfApprovalButton(page, approvalOwner, child.beforeReadApproval))
  await withPDFChildApprovals(context, async () => {
    if (child.active) {
      await read.steer()
    }
    else {
      await read.send()
    }
    if (child.approvalOwner)
      await tabById(page, child.approvalOwner).click()
    await child.finish?.()
    await expect.poll(async () => (await modelScript.status()).ruleMatches[result]).toBe(1)
    await tabById(page, child.childId).click()
    await waitForAgentIdle(page)
  }, allow, child.release)
  await verifyPDFRead(context, read, rule)
  await expectPDFHistory(context, read)
  await tabById(page, child.parentId).click()
  await expect(userBubbles(page).filter({ hasText: read.marker })).toHaveCount(0)

  const [status, { backgroundTasks }] = await Promise.all([
    modelScript.status(),
    readNativeSidebarSnapshot(context, child.parentId),
  ])
  expect(status.ruleMatches[rule]).toBe(1)
  expect(nextPDFRequest(status, rule, read.callId, options.owner).rule).toBe(result)
  expect(status.requests.filter(request => request.response?.toolCalls?.some(call => call.id === read.callId)))
    .toEqual([
      ruleRequest(status, rule),
    ])
  expectNoPDFSubmission(status.requests.slice(firstDeliveryRequest).filter(request => options.owner(request) !== 'target'), read)

  const subagents = backgroundTasks.filter(task => task.kind === BackgroundTaskKind.SUBAGENT)
  const canonicalChildren = subagents.filter(task => BACKGROUND_TASK_ROLE_CAPABILITIES[task.role]?.canonicalChildActivity)
  expect(canonicalChildren.map(task => task.childAgentId)).toEqual([child.childId])
  expect([
    ...new Set(subagents.map(task => task.childAgentId).filter(Boolean)),
  ]).toEqual([child.childId])
  await tabById(page, child.childId).click()
}
