import type { PDFPathRoute } from '../helpers/pdfPathScenario'
import { codewhaleTest } from '../codewhale-fixtures'
import { exercisePDFPathRoute, openPDFWorkspace, pdfRouteTitle } from '../helpers/pdfPathScenario'
import { codewhaleModelTurns } from './modelTurns'
import { nativeContext } from './scenarios'

for (const route of ['ordinary', 'nested', 'before'] satisfies PDFPathRoute[]) {
  codewhaleTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const directory = await openPDFWorkspace(context, route === 'nested')
    await exercisePDFPathRoute(context, route, {
      directory,
      currentInput: request => codewhaleModelTurns(request).findLast(turn => turn.role === 'user')?.text.replace(/\n<turn_meta>\n[\s\S]*<\/turn_meta>$/u, '') ?? '',
    })
  })
}
