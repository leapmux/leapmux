import { describe, expect, it } from 'vitest'
import { antigravityReadImages, antigravityReadRequest, antigravityReadResult } from './read'
import { antigravityStep } from './toolCommon'

describe('antigravity read extraction', () => {
  const raw = {
    type: 'CORTEX_STEP_TYPE_VIEW_FILE',
    status: 'CORTEX_STEP_STATUS_DONE',
    metadata: {
      toolCall: { id: 'read', name: 'read_file', argumentsJson: '{"Path":"/p/a.ts"}' },
    },
    viewFile: {
      absolutePathUri: 'file:///p/a.ts',
      content: 'Showing lines 1-2 of 2\n1: alpha\n2: beta',
      binaryData: { base64Data: 'aGVsbG8=', mimeType: 'image/png', uri: 'file:///p/a.ts' },
    },
  }

  it('strips the range header and line prefixes', () => {
    const step = antigravityStep(raw)!
    expect(antigravityReadRequest(step)).toEqual({ path: '/p/a.ts' })
    expect(antigravityReadResult(step)).toEqual({
      lines: [
        { num: 1, text: 'alpha' },
        { num: 2, text: 'beta' },
      ],
      fallbackContent: '1: alpha\n2: beta',
    })
  })

  it.each(['\n', '\r\n'])('shows the file line below the native header with separator %j', (separator) => {
    const step = antigravityStep({
      ...raw,
      viewFile: {
        ...raw.viewFile,
        content: [
          'Created At: 2026-11-22T05:38:41+09:00',
          'Completed At: 2026-11-22T05:38:41+09:00',
          'Showing lines 1-1 of 1',
          '1: Created At: a line in the file',
        ].join(separator),
      },
    })!
    expect(antigravityReadResult(step)).toEqual({
      lines: [
        { num: 1, text: 'Created At: a line in the file' },
      ],
      fallbackContent: '1: Created At: a line in the file',
    })
  })

  it('keeps timestamp-like output when there is no native range header', () => {
    const content = 'Created At: report metadata\nThe file is unavailable.'
    const step = antigravityStep({
      ...raw,
      viewFile: { ...raw.viewFile, content },
    })!
    expect(antigravityReadResult(step)).toEqual({ lines: null, fallbackContent: content })
  })

  it('returns an empty result for an empty native view', () => {
    const step = antigravityStep({
      ...raw,
      viewFile: {
        ...raw.viewFile,
        content: 'Showing lines 1-0 of 0\n',
      },
    })!
    expect(antigravityReadResult(step)).toEqual({ lines: [], fallbackContent: '' })
  })

  it('retains native text when a result line has no number', () => {
    const step = antigravityStep({
      ...raw,
      viewFile: {
        ...raw.viewFile,
        content: 'Showing lines 1-1 of 1\nnative output',
      },
    })!
    expect(antigravityReadResult(step)).toEqual({ lines: null, fallbackContent: 'native output' })
  })

  it('reads native image bytes without throwing on an empty payload', () => {
    expect(antigravityReadImages(antigravityStep(raw)!).map(image => image.data)).toEqual(['aGVsbG8='])
    expect(antigravityReadImages(antigravityStep({ type: 'CORTEX_STEP_TYPE_VIEW_FILE' })!)).toEqual([])
  })

  it('reads image bytes from the native media field', () => {
    const step = antigravityStep({
      ...raw,
      metadata: {
        toolCall: { id: 'read', name: 'read_file', argumentsJson: '{"Path":"/p/image.png"}' },
      },
      viewFile: {
        absolutePathUri: 'file:///p/image.png',
        mediaData: { inlineData: 'aGVsbG8=', mimeType: 'image/png', uri: 'file:///p/image.png' },
      },
    })!
    expect(antigravityReadImages(step).map(image => image.data)).toEqual(['aGVsbG8='])
    expect(antigravityReadRequest(step)).toEqual({ path: '/p/image.png' })
  })

  it('extracts file-backed images from generic read_file binary steps with or without media entries', () => {
    const noticeOnly = antigravityStep({
      type: 'CORTEX_STEP_TYPE_GENERIC',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: { id: 'read-img-1', name: 'read_file', argumentsJson: '{"Path":"/workspace/shots/sidebar.png"}' },
      },
      generic: {
        result: {
          result: 'Created At: 2026-12-20T22:56:44+09:00\nCompleted At: 2026-12-20T22:56:46+09:00\nShowing binary file of type image/png (MediaResolution=high)',
        },
      },
    })!
    expect(antigravityReadImages(noticeOnly)).toEqual([
      { filePath: '/workspace/shots/sidebar.png', mimeType: 'image/png' },
    ])

    const withMedia = antigravityStep({
      type: 'CORTEX_STEP_TYPE_GENERIC',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: { id: 'read-img-2', name: 'read_file', argumentsJson: '{"Path":"/workspace/shots/doc.pdf"}' },
      },
      generic: {
        result: {
          result: 'Showing binary file of type application/pdf',
          media: [
            { mimeType: 'image/png', uri: 'file:///cache/page-1.png' },
            { mime_type: 'image/jpeg', uri: '/cache/page-2.jpg' },
            { mimeType: 'application/pdf', uri: '/workspace/shots/doc.pdf' },
          ],
        },
      },
    })!
    expect(antigravityReadImages(withMedia)).toEqual([
      { filePath: '/cache/page-1.png', mimeType: 'image/png' },
      { filePath: '/cache/page-2.jpg', mimeType: 'image/jpeg' },
    ])

    const withTempMedia = antigravityStep({
      type: 'CORTEX_STEP_TYPE_GENERIC',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: { id: 'read-img-3', name: 'read_file', argumentsJson: '{"Path":"/workspace/shots/sidebar.png"}' },
      },
      generic: {
        result: {
          result: 'Showing binary file of type image/png (MediaResolution=high)',
          media: [
            { mime_type: 'image/png', uri: '/Users/u/.gemini/brain/id/.tempmediaStorage/media_123.png' },
          ],
        },
      },
    })!
    expect(antigravityReadImages(withTempMedia)).toEqual([
      { filePath: '/workspace/shots/sidebar.png', mimeType: 'image/png' },
    ])

    const viewFileUriOnly = antigravityStep({
      type: 'CORTEX_STEP_TYPE_VIEW_FILE',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: { id: 'read-img-4', name: 'read_file', argumentsJson: '{"Path":"/workspace/shots/banner.webp"}' },
      },
      viewFile: {
        absolutePathUri: 'file:///workspace/shots/banner.webp',
        mediaData: { mimeType: 'image/webp', uri: 'file:///workspace/shots/banner.webp' },
      },
    })!
    expect(antigravityReadImages(viewFileUriOnly)).toEqual([
      { filePath: '/workspace/shots/banner.webp', mimeType: 'image/webp' },
    ])

    const viewFileTempMedia = antigravityStep({
      type: 'CORTEX_STEP_TYPE_VIEW_FILE',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: { id: 'read-img-5', name: 'read_file', argumentsJson: '{"Path":"/workspace/shots/photo.png"}' },
      },
      viewFile: {
        absolutePathUri: 'file:///workspace/shots/photo.png',
        mediaData: {
          mimeType: 'image/png',
          inlineData: '',
          sourceUri: 'file:///workspace/shots/photo.png',
          uri: '/tmp/brain/.tempmediaStorage/media_abc.png',
        },
      },
    })!
    expect(antigravityReadImages(viewFileTempMedia)).toEqual([
      { filePath: '/workspace/shots/photo.png', mimeType: 'image/png' },
    ])

    const viewFileTempMediaSourceUriOnly = antigravityStep({
      type: 'CORTEX_STEP_TYPE_VIEW_FILE',
      status: 'CORTEX_STEP_STATUS_DONE',
      viewFile: {
        mediaData: {
          mimeType: 'image/png',
          inlineData: '',
          source_uri: 'file:///workspace/shots/source-only.png',
          uri: '/tmp/brain/.tempmediaStorage/media_xyz.png',
        },
      },
    })!
    expect(antigravityReadImages(viewFileTempMediaSourceUriOnly)).toEqual([
      { filePath: '/workspace/shots/source-only.png', mimeType: 'image/png' },
    ])

    const nonImageBinary = antigravityStep({
      type: 'CORTEX_STEP_TYPE_GENERIC',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: { id: 'read-pdf', name: 'read_file', argumentsJson: '{"Path":"/workspace/report.pdf"}' },
      },
      generic: {
        result: {
          result: 'Showing binary file of type application/pdf',
        },
      },
    })!
    expect(antigravityReadImages(nonImageBinary)).toEqual([])
  })
})

describe('antigravityReadRequest', () => {
  it('preserves the host of a native file URI', () => {
    expect(antigravityReadRequest(antigravityStep({
      type: 'CORTEX_STEP_TYPE_VIEW_FILE',
      viewFile: { absolutePathUri: 'file://server/share/My%20File.txt' },
    })!).path).toBe('//server/share/My File.txt')
  })
})
