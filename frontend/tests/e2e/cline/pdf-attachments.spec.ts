import type { PDFPathRoute } from '../helpers/pdfPathScenario'
import { clineTest } from '../cline-fixtures'
import { exercisePDFPathRoute, exerciseRefusalWithoutUpload, openPDFWorkspace, pdfRouteTitle } from '../helpers/pdfPathScenario'
import { readClinePDFToolResult } from './pdfToolResult'
import { nativeContext } from './scenarios'

clineTest.describe('Cline attachments', () => {
  clineTest('refuses a binary file', async ({ native }) => {
    await exerciseRefusalWithoutUpload(native, 'binary')
  })
})

for (const route of ['ordinary', 'nested', 'during'] satisfies PDFPathRoute[]) {
  clineTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const directory = await openPDFWorkspace(context, route === 'nested')
    context.readToolResult = readClinePDFToolResult
    await exercisePDFPathRoute(context, route, { directory })
  })
}
