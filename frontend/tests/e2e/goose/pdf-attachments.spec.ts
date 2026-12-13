import type { PDFPathRoute } from '../helpers/pdfPathScenario'
import { gooseTest } from '../goose-fixtures'
import { nativeModelLastUserText } from '../helpers/nativeScenario'
import { exercisePDFPathRoute, exerciseRefusalWithoutUpload, openPDFWorkspace, pdfRouteTitle } from '../helpers/pdfPathScenario'
import { askBeforeEachTool, nativeContext } from './scenarios'

gooseTest('keeps refused binary attachments out of the next request', async ({ native }) => {
  await exerciseRefusalWithoutUpload(native, { kind: 'binary', fileName: 'goose-blob.bin' })
})

for (const route of ['ordinary', 'nested', 'during'] satisfies PDFPathRoute[]) {
  gooseTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const directory = await openPDFWorkspace(context, route === 'nested')
    await askBeforeEachTool(context)
    await exercisePDFPathRoute(context, route, {
      directory,
      requireReadApproval: true,
      currentInput: request => nativeModelLastUserText(request).replace(/\n<turn-context>\n[\s\S]*<\/turn-context>$/u, ''),
      owner: request => request.rule?.startsWith('goose-native-tool-judge-')
        ? 'housekeeping'
        : 'target',
    })
  })
}
