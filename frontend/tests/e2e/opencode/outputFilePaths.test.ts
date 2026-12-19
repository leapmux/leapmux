import { describe, expect, it } from 'vitest'
import { openCodeToolFrame, openCodeToolSnapshot } from './nativeToolRecords.fixtures'
import { openCodeCutWindowMarkers, readOpenCodeNativeOutput } from './outputFilePaths'

describe('readOpenCodeNativeOutput', () => {
  /** A truncated native shell result whose metadata omits the pointer. */
  const shellFrame = (text: string) => openCodeToolFrame(undefined, {
    metadata: { truncated: true },
    content: [
      { type: 'text', text },
    ],
  })

  it.each([
    'head\n\n[lines 2-9 of 10 cut (2 KB); full output saved to /native/sh_1.out]\n\ntail',
    'head\n\n[part of line 2 of 10 cut (1.2 MB); full output saved to /native/sh_1.out]\n\ntail',
    'head\n\n[652 KB cut; full output saved to /native/sh_1.out]',
    '[lines 1-9 of 10 cut (2 KB); full output saved to /native/sh_1.out]\n\ntail\n\n[output file /native/sh_1.out stopped early: EIO]',
  ])('reads the cut note of a truncated shell result when metadata omits the pointer: %j', (text) => {
    expect(readOpenCodeNativeOutput(openCodeToolSnapshot(shellFrame(text)), 'native-call').paths).toEqual(['/native/sh_1.out'])
  })

  it.each([
    ['no note', 'head\n\ntail'],
    ['the footer of an older shell', 'tail\n\n[showing lines 9-10 of 10; full output saved to /native/sh_1.out]'],
    ['two notes', '[1 KB cut; full output saved to /native/a.out]\n\n[2 KB cut; full output saved to /native/b.out]'],
  ])('rejects a truncated shell result with %s', (_case, text) => {
    expect(() => readOpenCodeNativeOutput(openCodeToolSnapshot(shellFrame(text)), 'native-call')).toThrow('one cut note')
  })

  it('reads the original native pointer and preview without supplements', () => {
    const snapshot = openCodeToolSnapshot()
    const before = JSON.stringify(snapshot, (_key, value: unknown) => typeof value === 'bigint'
      ? value.toString()
      : value)
    expect(readOpenCodeNativeOutput(snapshot, 'native-call')).toMatchObject({
      paths: ['/native/shell/output'],
      previewText: 'native preview',
    })
    expect(JSON.stringify(snapshot, (_key, value: unknown) => typeof value === 'bigint'
      ? value.toString()
      : value)).toBe(before)
  })

  it.each([
    'https://example.com/output',
    'file:///output',
    'relative/output',
    ' ',
    '/bad\0path',
    null,
  ])('rejects a non-filesystem pointer %j', (outputPath) => {
    expect(() => readOpenCodeNativeOutput(openCodeToolSnapshot(openCodeToolFrame(undefined, {
      metadata: { outputPath },
    })), 'native-call')).toThrow('filesystem output pointer')
  })

  it('rejects absent and duplicate final frames', () => {
    expect(() => readOpenCodeNativeOutput(openCodeToolSnapshot(openCodeToolFrame('session.tool.called')), 'native-call')).toThrow('one completed')
    const snapshot = openCodeToolSnapshot()
    snapshot.messages.push({ ...snapshot.messages[0]!, id: 'duplicate' })
    expect(() => readOpenCodeNativeOutput(snapshot, 'native-call')).toThrow('one completed')
  })
})

describe('openCodeCutWindowMarkers', () => {
  const output = { lineMarker: 'MARK-line-' }

  it('takes the middle line of the stated cut range, counted from zero', () => {
    expect(openCodeCutWindowMarkers(output, 'head\n\n[lines 289-7717 of 8001 cut (652 KB); full output saved to /native/sh_1.out]\n\ntail'))
      .toEqual({ absentMarker: 'MARK-line-4002:' })
    expect(openCodeCutWindowMarkers(output, 'head\n\n[part of lines 3-5 of 9 cut (1 KB); full output saved to /native/sh_1.out]\n\ntail'))
      .toEqual({ absentMarker: 'MARK-line-3:' })
  })

  it.each([
    ['a note without a line range', 'head\n\n[652 KB cut; full output saved to /native/sh_1.out]', 'line range'],
    ['a note of one line', 'head\n\n[part of line 3 of 9 cut (1 KB); full output saved to /native/sh_1.out]', 'line range'],
    ['a range without a whole line', 'head\n\n[part of lines 3-4 of 9 cut (1 KB); full output saved to /native/sh_1.out]', 'too few lines'],
    ['no note', 'head\n\ntail', 'line range'],
  ])('refuses %s', (_case, text, reason) => {
    expect(() => openCodeCutWindowMarkers(output, text)).toThrow(reason)
  })
})
