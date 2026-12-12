import type { PDFScenario } from '../helpers/pdfPathScenario'
import { codewhaleTest } from '../codewhale-fixtures'
import { exercisePDFPathSend, exercisePDFPathSteer, openPDFWorkspace, pdfRouteTitle } from '../helpers/pdfPathScenario'
import { codewhaleModelTurns } from './modelTurns'
import { nativeContext } from './scenarios'

for (const route of ['ordinary', 'nested', 'before']) {
  codewhaleTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const directory = await openPDFWorkspace(context, route === 'nested')
    const options: PDFScenario = {
      directory,
      currentInput: request => codewhaleModelTurns(request).findLast(turn => turn.role === 'user')?.text.replace(/\n<turn_meta>\n[\s\S]*<\/turn_meta>$/u, '') ?? '',
    }
    if (route === 'before')
      await exercisePDFPathSteer(context, options, 'before')
    else
      await exercisePDFPathSend(context, options)
  })
}
