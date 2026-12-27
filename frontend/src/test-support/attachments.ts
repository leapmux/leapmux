import type { FileAttachment } from '~/components/chat/attachments'

/**
 * One attachment as the composer holds it. A test states the fields that it reads. The
 * id, the bytes, the size, and the file come from the filename, unless the test states them.
 */
export function testAttachment(fields: Partial<FileAttachment> = {}): FileAttachment {
  const filename = fields.filename ?? 'note.txt'
  const mimeType = fields.mimeType ?? 'text/plain'
  const data = new Uint8Array(fields.data ?? new TextEncoder().encode(filename))
  return {
    id: filename,
    file: new File([data], filename, { type: mimeType }),
    filename,
    mimeType,
    data,
    size: data.byteLength,
    ...fields,
  }
}
