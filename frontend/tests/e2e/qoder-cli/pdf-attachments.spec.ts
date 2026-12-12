import type { PDFScenario } from '../helpers/pdfPathScenario'
import { exercisePDFPathSend, exercisePDFPathSteer, openPDFWorkspace, pdfRouteTitle } from '../helpers/pdfPathScenario'
import { qoderTest } from '../qoder-fixtures'
import { nativeContext } from './scenarios'

for (const route of ['ordinary', 'nested', 'before']) {
  qoderTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const directory = await openPDFWorkspace(context, route === 'nested')
    const options: PDFScenario = { directory }
    if (route === 'before')
      await exercisePDFPathSteer(context, options, 'before')
    else
      await exercisePDFPathSend(context, options)
  })
}
