import type { PDFPathRoute } from '../helpers/pdfPathScenario'
import { exercisePDFPathRoute, openPDFWorkspace, pdfRouteTitle } from '../helpers/pdfPathScenario'
import { junieTest } from '../junie-fixtures'
import { JUNIE_HOUSEKEEPING_RULES } from './housekeeping'
import { junieModelTurns } from './modelTurns'
import { readJuniePDFToolResult } from './pdfToolResult'
import { nativeContext } from './scenarios'

for (const route of ['ordinary', 'nested', 'during'] satisfies PDFPathRoute[]) {
  junieTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    context.readToolResult = readJuniePDFToolResult
    const directory = await openPDFWorkspace(context, route === 'nested')
    await exercisePDFPathRoute(context, route, {
      directory,
      currentInput: (request) => {
        const text = junieModelTurns(request).findLast(turn => turn.role === 'user')?.text ?? ''
        const section = route === 'during'
          ? /<real_time_follow_up>\n([\s\S]*?)\n<\/real_time_follow_up>/.exec(text)
          : /<issue_description>\n## Issue Task\n([\s\S]*?)\n<\/issue_description>/.exec(text)
        return section?.[1] ?? ''
      },
      owner: request => JUNIE_HOUSEKEEPING_RULES.some(rule => rule.name === request.rule)
        ? 'housekeeping'
        : 'target',
    })
  })
}
