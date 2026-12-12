import type { PDFScenario } from '../helpers/pdfPathScenario'
import { exercisePDFPathQueue, exercisePDFPathSend, openPDFWorkspace, pdfRouteTitle } from '../helpers/pdfPathScenario'
import { lettaTest } from '../letta-fixtures'
import { LETTA_TITLE_RULE } from './housekeeping'
import { nativeContext } from './scenarios'

for (const route of ['ordinary', 'nested', 'queue']) {
  lettaTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const directory = await openPDFWorkspace(context, route === 'nested')
    const options: PDFScenario = {
      directory,
      owner: request => request.rule === LETTA_TITLE_RULE.name
        ? 'housekeeping'
        : 'target',
    }
    if (route === 'queue')
      await exercisePDFPathQueue(context, options)
    else
      await exercisePDFPathSend(context, options)
  })
}
