import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { expect } from '@playwright/test'
import { isObject } from '../../../src/lib/jsonPick'
import { withCleanup } from '../helpers/cleanup'
import { expectNativeOptionValue, nativeModelLastUserText, selectedAgentTabId } from '../helpers/nativeScenario'
import { withNativeWorker } from '../helpers/nativeWorker'
import { decodeNativeXmlText } from '../helpers/nativeXml'
import { exercisePDFChild, exercisePDFPathSend, exercisePDFPathSteer, openPDFWorkspace, pdfRouteTitle, withPDFChildApprovals } from '../helpers/pdfPathScenario'
import { museSubmitResultToolCall } from '../helpers/providerToolCalls'
import { controlBanner } from '../helpers/ui'
import { museTest } from '../muse-fixtures'
import { nativeContext } from './scenarios'
import { MUSE_CHILD_GATE, openMuseChild } from './subagent-common.muse'

async function readChildPDF(context: ManagedNativeScenarioContext, directory: string, active: boolean) {
  const { page, modelScript } = context
  const parent = await selectedAgentTabId(page)
  const release = async () => {
    await modelScript.releaseGateIfHeld(MUSE_CHILD_GATE)
  }
  await withCleanup(async () => {
    const child = await withPDFChildApprovals(context, () => openMuseChild(context, active), async (id) => {
      const command = id === parent
        ? /workflow|host\.agent/i
        : /MUSE_CHILD_(?:OUTPUT|LATER)/
      return controlBanner(page).filter({ hasText: command }).isVisible()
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
        ? { finish: child.finish }
        : {}),
      matches: marker => ({
        body: [protocol, marker],
      }),
      complete: text => ({
        text,
        toolCalls: [
          museSubmitResultToolCall('child-finished', 'The PDF read completed.'),
        ],
      }),
    })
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
