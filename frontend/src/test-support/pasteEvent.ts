/** What the clipboard of a fake paste holds: its files, and its text by MIME type. */
export interface PastedContent {
  files?: File[]
  data?: Record<string, string>
}

/**
 * A `paste` event with a fake clipboard that holds `files` and `data`. With neither, the
 * clipboard is empty, which is the shape that WebKitGTK sends for an image.
 */
export function pasteEvent({ files = [], data = {} }: PastedContent = {}): ClipboardEvent {
  const event = new Event('paste', { bubbles: true, cancelable: true }) as ClipboardEvent
  Object.defineProperty(event, 'clipboardData', {
    value: {
      files,
      items: files.map(file => ({ kind: 'file', type: file.type, getAsFile: () => file })),
      types: [
        ...(files.length > 0
          ? ['Files']
          : []),
        ...Object.keys(data),
      ],
      getData: (type: string) => data[type] ?? '',
    },
  })
  return event
}
