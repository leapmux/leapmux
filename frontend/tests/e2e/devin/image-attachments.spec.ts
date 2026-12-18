import { join } from 'node:path'
import { devinTest } from '../devin-fixtures'
import { exerciseImageAttachmentDelivery } from '../helpers/attachmentModelProbe'
import { createTestDirectory } from '../helpers/runDirectory'
import { writeToolImage } from '../helpers/toolImages'

devinTest('accepts an image attachment and carries it through the turn', async ({ native }) => {
  const directory = createTestDirectory('devin-attachment-image-')
  const fileName = writeToolImage(directory, 'devin-attachment')
  await exerciseImageAttachmentDelivery(native, fileName, {
    fixturePath: join(directory, fileName),
  })
})
