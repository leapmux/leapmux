import type { PDFScenario } from '../helpers/pdfPathScenario'
import { diracTest } from '../dirac-fixtures'
import { nativeModelLastUserText } from '../helpers/nativeScenario'
import { decodeNativeXmlText, nativeXmlField } from '../helpers/nativeXml'
import { exercisePDFPathSend, exercisePDFPathSteer, openPDFWorkspace, pdfRouteTitle } from '../helpers/pdfPathScenario'
import { nativeContext } from './scenarios'

for (const route of ['ordinary', 'nested', 'before']) {
  diracTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace, approvalDisabledDiracHome }) => {
    void approvalDisabledDiracHome
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const directory = await openPDFWorkspace(context, route === 'nested')
    const options: PDFScenario = {
      directory,
      xml: route === 'before',
      currentInput: (request) => {
        const text = nativeModelLastUserText(request)
        if (route !== 'before')
          return nativeXmlField(text, 'task') ?? ''
        const whispers = [
          ...text.matchAll(/<steering_message>([\s\S]*?)<\/steering_message>/g),
        ]
        if (whispers.length !== 1)
          throw new Error('Dirac must receive one PDF whisper.')
        return decodeNativeXmlText(whispers[0]![1]!)
      },
    }
    if (route === 'before')
      await exercisePDFPathSteer(context, options, 'before')
    else
      await exercisePDFPathSend(context, options)
  })
}
