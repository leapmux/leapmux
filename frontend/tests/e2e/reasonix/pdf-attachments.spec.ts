import { join } from 'node:path'
import { exerciseAttachmentDelivery } from '../helpers/attachmentModelProbe'
import { nativeModelLastUserText } from '../helpers/nativeScenario'
import { exercisePDFPathSend, exercisePDFPathSteer, openPDFWorkspace } from '../helpers/pdfPathScenario'
import { reasonixTest } from '../reasonix-fixtures'
import { expectReasonixAttachmentBytes } from './attachmentScenario'
import { nativeContext } from './scenarios'

reasonixTest('delivers every PDF byte to the native attachment that the current prompt addresses', async ({ native, authenticatedReasonixWorkspace }) => {
  await exerciseAttachmentDelivery(native, 'pdf', 'reasonix-document.pdf', {
    proof: (request, sourcePath) => { expectReasonixAttachmentBytes(request, sourcePath, authenticatedReasonixWorkspace.workingDir) },
  })
})

for (const route of ['ordinary', 'nested', 'steer']) {
  reasonixTest(`reads the current native PDF copy via ${route}`, async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const directory = await openPDFWorkspace(context, route === 'nested')
    const workingDir = route === 'nested'
      ? join(directory, 'nested')
      : directory
    const pattern = /@\.reasonix\/attachments\/(clipboard-[a-zA-Z0-9.-]+\.pdf)(?=\s|$)/
    const capture = {
      path: join(workingDir, '.reasonix', 'attachments', '{{batch}}'),
      pattern: pattern.source,
    }
    if (route === 'steer') {
      await exercisePDFPathSteer(context, {
        directory,
        currentInput: (request) => {
          const parts = nativeModelLastUserText(request).split('[Mid-turn steer queued by the user.')
          if (parts.length !== 2 || !parts[1])
            throw new Error('The latest Reasonix message must contain one injected steer.')
          return parts[1]
        },
        native: {
          capture,
          read: (text) => {
            const matches = [
              ...text.matchAll(new RegExp(pattern, 'g')),
            ]
            if (matches.length !== 1 || !matches[0]?.[1])
              throw new Error('The current Reasonix steer must contain one native PDF path.')
            return join(workingDir, '.reasonix', 'attachments', matches[0][1])
          },
        },
      }, 'before')
    }
    else {
      await exercisePDFPathSend(context, {
        directory,
        native: {
          capture,
          read: (_text, request, source) => expectReasonixAttachmentBytes(request, source, workingDir),
        },
      })
    }
  })
}
