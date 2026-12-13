import type { PDFPathRoute } from '../helpers/pdfPathScenario'
import { exercisePDFPathRoute, openPDFWorkspace, pdfRouteTitle } from '../helpers/pdfPathScenario'
import { qoderTest } from '../qoder-fixtures'
import { nativeContext } from './scenarios'

for (const route of ['ordinary', 'nested', 'before'] satisfies PDFPathRoute[]) {
  qoderTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const directory = await openPDFWorkspace(context, route === 'nested')
    await exercisePDFPathRoute(context, route, { directory })
  })
}
