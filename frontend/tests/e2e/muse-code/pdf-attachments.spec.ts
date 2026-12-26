import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { expect } from '@playwright/test'
import { MUSE_WORKFLOW_RECONCILIATION } from '../../../src/components/chat/providers/muse/protocol'
import { isObject, pickObject } from '../../../src/lib/jsonPick'
import { withCleanup } from '../helpers/cleanup'
import { stepRequest } from '../helpers/mockModelScript'
import { requestRows } from '../helpers/modelRequestBody'
import { expectNativeOptionValue, nativeModelLastUserText, selectedAgentTabId } from '../helpers/nativeScenario'
import { readNativeSidebarSnapshot } from '../helpers/nativeSidebarSnapshot'
import { withNativeWorker } from '../helpers/nativeWorker'
import { decodeNativeXmlText } from '../helpers/nativeXml'
import { exercisePDFChild, exercisePDFPathSend, exercisePDFPathSteer, openPDFWorkspace, pdfApprovalButton, pdfRouteTitle, withPDFChildApprovals } from '../helpers/pdfPathScenario'
import { museSubmitResultToolCall } from '../helpers/providerToolCalls'
import { selectRunningChildTask } from '../helpers/runningChildProof'
import { museTest } from '../muse-fixtures'
import { readMusePDFToolResult } from './pdfToolResult'
import { nativeContext } from './scenarios'
import { MUSE_CHILD_GATE, MUSE_CHILD_TASK, openMuseChild } from './subagent-common.muse'

const PDF_CHILD_SUBMIT_ID = 'child-finished'
const PDF_CHILD_SUMMARY = 'The PDF read completed.'

async function expectMusePDFChildCompletion(modelScript: ManagedNativeScenarioContext['modelScript'], workflowStep: number) {
  const status = await modelScript.status()
  const launch = stepRequest(status, workflowStep)
  const workflowCalls = launch.response?.toolCalls?.filter(call => call.namespace === 'muse' && call.name === 'workflow') ?? []
  expect(workflowCalls).toHaveLength(1)
  const workflowCallId = workflowCalls[0]!.id

  // Muse 1.5.5 returns `{"status":"launched"}` immediately on workflowStep + 1
  // and delivers `<workflow-launch-reconciled>` on workflowStep + 2 after child submission.
  const parent = stepRequest(status, workflowStep + 2)
  const submissions = status.requests.filter(request => request.response?.toolCalls?.some(call =>
    call.id === PDF_CHILD_SUBMIT_ID && call.namespace === 'muse' && call.name === 'submit_result'))
  expect(submissions).toHaveLength(1)
  expect(status.requests.indexOf(parent)).toBeGreaterThan(status.requests.indexOf(submissions[0]!))

  const input = requestRows(parent.protocol, parent.body)
  if (!Array.isArray(input))
    throw new TypeError('The Muse parent request must contain conversation rows.')
  const receipts = input.filter(isObject).filter(row => row.role === 'user').map(row => row.content).filter(
    (content): content is string => typeof content === 'string'
      && content.startsWith(MUSE_WORKFLOW_RECONCILIATION.Open)
      && content.endsWith(MUSE_WORKFLOW_RECONCILIATION.Close),
  )
  expect(receipts).toHaveLength(1)
  const receipt: unknown = JSON.parse(receipts[0]!.slice(MUSE_WORKFLOW_RECONCILIATION.Open.length, -MUSE_WORKFLOW_RECONCILIATION.Close.length))
  if (!isObject(receipt))
    throw new TypeError('The Muse workflow receipt must contain a JSON object.')
  expect(receipt).toMatchObject({
    type: MUSE_WORKFLOW_RECONCILIATION.Type,
    call_id: workflowCallId,
    latest_failure: null,
  })
  const outcome = pickObject(receipt, 'final_summary')
  if (outcome?.status !== 'completed' || typeof outcome.summary !== 'string')
    throw new Error('The Muse parent did not receive a completed workflow summary.')
  const summary: unknown = JSON.parse(outcome.summary)
  expect(summary).toMatchObject({ summary: PDF_CHILD_SUMMARY, text: PDF_CHILD_SUMMARY })
}

async function readChildPDF(context: ManagedNativeScenarioContext, directory: string, active: boolean) {
  const { page, modelScript } = context
  const parent = await selectedAgentTabId(page)
  const workflowStep = active
    ? (await modelScript.status()).nextStep
    : undefined
  const release = async () => {
    await modelScript.releaseGateIfHeld(MUSE_CHILD_GATE)
  }
  await withCleanup(async () => {
    const spawn = pdfApprovalButton(page, parent, 'host.agent({ input:')
    const child = await withPDFChildApprovals(context, () => openMuseChild(context, active), async () => {
      const selected = await selectedAgentTabId(page)
      if (selected === parent)
        return spawn
      const { backgroundTasks } = await readNativeSidebarSnapshot(context, parent)
      const running = selectRunningChildTask(backgroundTasks, {
        parentId: parent,
        rootAgentId: parent,
        previousChildIds: new Set(),
        rowText: MUSE_CHILD_TASK,
      })
      return running?.childAgentId === selected
        ? pdfApprovalButton(page, selected, /MUSE_CHILD_(?:OUTPUT|LATER)_%s/)
        : undefined
    }, release)
    const protocol = 'Workflow child completion protocol'
    await exercisePDFChild(context, {
      directory,
      xml: active,
      currentInput: (request) => {
        if (!active)
          return nativeModelLastUserText(request)
        const last = isObject(request.body) && Array.isArray(request.body.input)
          ? request.body.input.at(-1)
          : undefined
        if (!isObject(last) || last.role !== 'developer' || typeof last.content !== 'string' || !last.content.startsWith('<runtime-context source="subagent_input"'))
          throw new Error('Muse did not inject a child input at the command boundary.')
        const body = /\nbody:\n([\s\S]*)\n<\/runtime-context>$/.exec(last.content)
        return decodeNativeXmlText(body?.[1] ?? '')
      },
      owner: (request) => {
        if (!isObject(request.body) || !Array.isArray(request.body.input))
          return 'unknown'
        const task = request.body.input.find(row => isObject(row) && row.role === 'user')
        if (!isObject(task) || typeof task.content !== 'string')
          return 'unknown'
        return task.content.startsWith(protocol)
          ? 'target'
          : 'other'
      },
    }, {
      parentId: child.parentId,
      childId: child.childId,
      active,
      release,
      ...(active
        ? { finish: child.finish, beforeReadApproval: 'MUSE_CHILD_LATER_%s' }
        : {}),
      matches: marker => ({
        body: [protocol, marker],
      }),
      complete: text => ({
        text,
        toolCalls: [
          museSubmitResultToolCall(PDF_CHILD_SUBMIT_ID, PDF_CHILD_SUMMARY),
        ],
      }),
    })
    if (workflowStep !== undefined)
      await expectMusePDFChildCompletion(modelScript, workflowStep)
  }, release)
}

for (const route of [
  'ordinary',
  'nested',
  'before',
  'idle child send',
  'active child steer',
]) {
  museTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    await withNativeWorker(leapmuxServer, {
      dataDirPrefix: 'muse-pdf',
      workerName: 'Muse PDF sandbox',
      env: { LEAPMUX_E2E_MUSE_SANDBOX: '1' },
    }, async ({ server }) => {
      const context = await nativeContext({
        page,
        modelScript,
        leapmuxServer: server,
        workspaceId: authenticatedEmptyWorkspace.workspaceId,
      })
      const idle = route === 'idle child send'
      context.readToolResult = readMusePDFToolResult
      const directory = await openPDFWorkspace(context, route === 'nested', {
        optionValues: {
          permissionMode: 'onRequest',
          ...(idle
            ? { workspaceTrust: 'agent' }
            : {}),
        },
      })
      expect(server.agentEnv.LEAPMUX_E2E_MUSE_SANDBOX).toBe('1')
      await expectNativeOptionValue(context, 'permissionMode', 'onRequest')
      const options = { directory }
      if (route === 'before')
        await exercisePDFPathSteer(context, options, 'before')
      else if (idle || route === 'active child steer')
        await readChildPDF(context, directory, !idle)
      else
        await exercisePDFPathSend(context, options)
    })
  })
}
