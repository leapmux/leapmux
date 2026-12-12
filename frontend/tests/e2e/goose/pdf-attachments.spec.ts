import type { PDFScenario } from '../helpers/pdfPathScenario'
import { gooseTest } from '../goose-fixtures'
import { nativeModelLastUserText } from '../helpers/nativeScenario'
import { exercisePDFPathSend, exercisePDFPathSteer, exerciseRefusalWithoutUpload, openPDFWorkspace, pdfRouteTitle } from '../helpers/pdfPathScenario'
import { askBeforeEachTool, nativeContext } from './scenarios'

gooseTest('keeps refused binary attachments out of the next request', async ({ native }) => {
  await exerciseRefusalWithoutUpload(native, { kind: 'binary', fileName: 'goose-blob.bin' })
})

for (const route of ['ordinary', 'nested', 'during']) {
  gooseTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const directory = await openPDFWorkspace(context, route === 'nested')
    await askBeforeEachTool(context)
    const options: PDFScenario = {
      directory,
      requireReadApproval: true,
      currentInput: request => nativeModelLastUserText(request).replace(/\n<turn-context>\n[\s\S]*<\/turn-context>$/u, ''),
      owner: request => request.rule?.startsWith('goose-native-tool-judge-')
        ? 'housekeeping'
        : 'target',
    }
    if (route === 'during')
      await exercisePDFPathSteer(context, options, 'during')
    else
      await exercisePDFPathSend(context, options)
  })
}
