import type { PDFScenario } from '../helpers/pdfPathScenario'
import { expect } from '@playwright/test'
import { ampTest } from '../amp-fixtures'
import { ampToolUseID } from '../helpers/ampSurface'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { nativeToolCallArguments } from '../helpers/nativeToolResult'
import { exercisePDFPathSend, exercisePDFPathSteer, openPDFWorkspace, pdfRouteTitle } from '../helpers/pdfPathScenario'
import { nativeContext } from './scenarios'
import { ampToolResultReader, readAmpPDFToolResult } from './toolResult'

for (const route of ['ordinary', 'nested', 'during']) {
  ampTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    context.readToolResult = ampToolResultReader(context, readAmpPDFToolResult)
    const directory = await openPDFWorkspace(context, route === 'nested')
    // Amp assigns its thread ID on the first turn. Resolve it after the read completes.
    if (route === 'during')
      await sendNativeAnswer(context, 'Create the native thread.', 'The thread is ready.')
    const options: PDFScenario = {
      directory,
      verifyServiceCall: async (read, path, next) => {
        const agent = await currentNativeAgent(context)
        const call = nativeToolCallArguments(next, ampToolUseID(agent.agentSessionId, read.callId))
        expect(call.arguments).toEqual(read.call(path).arguments)
      },
    }
    if (route === 'during')
      await exercisePDFPathSteer(context, options, 'during', 2)
    else
      await exercisePDFPathSend(context, options)
  })
}
