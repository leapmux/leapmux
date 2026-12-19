import type { PDFPathRoute } from '../helpers/pdfPathScenario'
import { devinTest } from '../devin-fixtures'
import { exercisePDFPathRoute, exerciseRefusalWithoutUpload, openPDFWorkspace, pdfRouteTitle } from '../helpers/pdfPathScenario'
import { readDevinCommandResult } from './commandResult'

devinTest('keeps refused binary attachments out of the next request', async ({ native }) => {
  await exerciseRefusalWithoutUpload(native, { kind: 'binary', fileName: 'devin-blob.bin' })
})

// A steer during a command moves that command to the background, so its output reaches a later request. The steer here
// interrupts streaming text.
for (const route of ['ordinary', 'nested', 'preempt'] satisfies PDFPathRoute[]) {
  devinTest(pdfRouteTitle(route), async ({ nativeWithoutAgent: context }) => {
    context.readToolResult = readDevinCommandResult
    const directory = await openPDFWorkspace(context, route === 'nested')
    await exercisePDFPathRoute(context, route, { directory })
  })
}
