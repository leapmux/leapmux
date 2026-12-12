import type { PDFScenario } from '../helpers/pdfPathScenario'
import { diracTest } from '../dirac-fixtures'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { nativeModelLastUserText } from '../helpers/nativeScenario'
import { decodeNativeXmlText, nativeXmlField } from '../helpers/nativeXml'
import { exercisePDFPathSend, exercisePDFPathSteer, openPDFWorkspace, pdfRouteTitle } from '../helpers/pdfPathScenario'
import { diracPDFFeedbackInput } from './attachmentInput'
import { readDiracPDFToolResult } from './pdfToolResult'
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
    context.readToolResult = readDiracPDFToolResult
    const directory = await openPDFWorkspace(context, route === 'nested')
    if (route === 'nested')
      await sendNativeAnswer(context, 'Prepare to receive a PDF as feedback.', 'Ready for the PDF.')
    const options: PDFScenario = {
      directory,
      requireReadApproval: true,
      xml: route === 'before',
      currentInput: (request) => {
        if (route === 'nested')
          return diracPDFFeedbackInput(request)
        const text = nativeModelLastUserText(request)
        if (route === 'ordinary')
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
