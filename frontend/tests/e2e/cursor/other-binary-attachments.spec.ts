import { cursorTest } from '../cursor-fixtures'
import { exerciseRefusalWithoutUpload } from '../helpers/pdfPathScenario'

cursorTest('other-binary-attachments: keeps refused binary attachments out of the next request', async ({ native }) => {
  await exerciseRefusalWithoutUpload(native, { kind: 'binary', fileName: 'cursor-blob.bin' })
})
