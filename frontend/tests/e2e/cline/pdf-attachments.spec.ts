import type { PDFScenario } from '../helpers/pdfPathScenario'
import { clineTest } from '../cline-fixtures'
import { contentText } from '../helpers/mockModelScript'
import { nativeToolResultContent } from '../helpers/nativeToolResult'
import { exercisePDFPathSend, exercisePDFPathSteer, exerciseRefusalWithoutUpload, openPDFWorkspace, pdfRouteTitle } from '../helpers/pdfPathScenario'
import { nativeContext } from './scenarios'

clineTest.describe('Cline attachments', () => {
  clineTest('refuses a binary file', async ({ native }) => {
    await exerciseRefusalWithoutUpload(native, 'binary')
  })
})

for (const route of ['ordinary', 'nested', 'during']) {
  clineTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const directory = await openPDFWorkspace(context, route === 'nested')
    context.readToolResult = (request, id) => {
      const text = contentText(nativeToolResultContent(request, id))
      return {
        text,
        failed: text.includes('Command exited with code'),
      }
    }
    const options: PDFScenario = { directory }
    if (route === 'during')
      await exercisePDFPathSteer(context, options, 'during')
    else
      await exercisePDFPathSend(context, options)
  })
}
