import type { PDFPathRoute } from '../helpers/pdfPathScenario'
import { exercisePDFPathRoute, openPDFWorkspace, pdfRouteTitle } from '../helpers/pdfPathScenario'
import { lettaTest } from '../letta-fixtures'
import { LETTA_TITLE_RULE } from './housekeeping'
import { nativeContext } from './scenarios'

for (const route of ['ordinary', 'nested', 'queue'] satisfies PDFPathRoute[]) {
  lettaTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const directory = await openPDFWorkspace(context, route === 'nested')
    await exercisePDFPathRoute(context, route, {
      directory,
      owner: request => request.rule === LETTA_TITLE_RULE.name
        ? 'housekeeping'
        : 'target',
    })
  })
}
