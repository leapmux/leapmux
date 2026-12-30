import type { FileAttachment } from './attachments'
import type { AttachmentCapabilities } from './providers/registry'
import { createMemo, createRenderEffect, createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { MAX_AGENT_INPUT_ITEM_BYTES } from '~/generated/contracts/agent-input'
import { deleteAccountData } from '~/lib/browserStorage'
import { deferred } from '~/test-support/async'
import { testAttachment } from '~/test-support/attachments'
import { TEST_ACCOUNT } from '~/test-support/testAccount'
import {
  buildAcceptAttribute,
  clearAttachments,
  clearAttachmentsWithPrefix,
  collectDroppedAttachmentFiles,
  controlDraftKeyPrefix,
  describeUnsupportedAttachment,
  forgetAgentAttachments,
  getAttachments,
  hasAttachmentBucket,
  hasPendingAttachmentReads,
  inferAttachmentDetails,
  isAttachmentSupported,
  isImageMimeType,
  MAX_TOTAL_ATTACHMENT_SIZE,
  nextPastedImageName,
  readFileAsAttachment,
  setAttachments,
  toProtoAttachments,
  toReviewDraftAttachments,
  totalAttachmentSize,
  trackAttachmentRead,
} from './attachments'
import { queueEditDraftKey } from './composer/draftIdentity'

const claudeCapabilities: AttachmentCapabilities = {
  text: true,
  image: true,
  pdf: true,
  audio: false,
  binary: false,
}

const textAndImageCapabilities: AttachmentCapabilities = {
  text: true,
  image: true,
  pdf: false,
  audio: false,
  binary: false,
}

describe('inferAttachmentDetails', () => {
  it('does not decode known media or binary data as text', () => {
    const decode = vi.spyOn(TextDecoder.prototype, 'decode')
    try {
      const bytes = new TextEncoder().encode('Media bytes without a NUL byte.')
      for (const [filename, mime] of [
        ['voice.wav', 'audio/wav'],
        ['image.png', 'image/png'],
        ['document.pdf', 'application/pdf'],
        ['archive.zip', 'application/zip'],
      ] as const) {
        inferAttachmentDetails(filename, mime, bytes)
      }
      expect(decode).not.toHaveBeenCalled()
    }
    finally {
      decode.mockRestore()
    }
  })
  it.each([
    ['native.doc', 'application/msword'],
    ['native.DOCX', 'application/vnd.openxmlformats-officedocument.wordprocessingml.document'],
    ['native.xls', 'application/vnd.ms-excel'],
    ['native.XLSX', 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'],
  ])('infers the Office type of %s without treating its bytes as text', (filename, expectedMime) => {
    for (const given of ['', 'application/octet-stream']) {
      for (const data of [
        new Uint8Array(),
        new TextEncoder().encode('Office bytes'),
        new Uint8Array([0xFF, 0]),
      ])
        expect(inferAttachmentDetails(filename, given, data)).toEqual({ kind: 'binary', mimeType: expectedMime })
    }
  })

  it('accepts image types', () => {
    expect(inferAttachmentDetails('test.png', 'image/png', new Uint8Array([137, 80, 78, 71]))).toEqual({
      kind: 'image',
      mimeType: 'image/png',
    })
  })

  it('accepts pdf', () => {
    expect(inferAttachmentDetails('test.pdf', 'application/pdf', new Uint8Array([37, 80, 68, 70]))).toEqual({
      kind: 'pdf',
      mimeType: 'application/pdf',
    })
  })

  it('infers text mime from extension when browser omits it', () => {
    expect(inferAttachmentDetails('styles.css', '', new TextEncoder().encode('body {}'))).toEqual({
      kind: 'text',
      mimeType: 'text/css',
    })
  })

  it('treats extensionless utf8 files as text/plain', () => {
    expect(inferAttachmentDetails('README', '', new TextEncoder().encode('hello'))).toEqual({
      kind: 'text',
      mimeType: 'text/plain',
    })
  })

  it('classifies unknown binary as binary', () => {
    expect(inferAttachmentDetails('archive.bin', '', new Uint8Array([0, 255, 1]))).toEqual({
      kind: 'binary',
      mimeType: 'application/octet-stream',
    })
  })
})

describe('isImageMimeType', () => {
  it('returns true for image types', () => {
    expect(isImageMimeType('image/png')).toBe(true)
    expect(isImageMimeType('image/jpeg')).toBe(true)
  })

  it('returns false for non-image types', () => {
    expect(isImageMimeType('application/pdf')).toBe(false)
    expect(isImageMimeType('text/plain')).toBe(false)
  })
})

describe('attachment support', () => {
  it('allows text across the declared attachment policies', () => {
    expect(isAttachmentSupported('text', claudeCapabilities)).toBe(true)
    expect(isAttachmentSupported('text', textAndImageCapabilities)).toBe(true)
  })

  it('rejects pdf and binary for a text and image policy', () => {
    expect(isAttachmentSupported('pdf', textAndImageCapabilities)).toBe(false)
    expect(isAttachmentSupported('binary', textAndImageCapabilities)).toBe(false)
  })

  it('accepts a PDF without enabling arbitrary binaries', () => {
    const policy = { ...textAndImageCapabilities, pdf: true }
    const data = new Uint8Array([0xFF, 0])
    const pdf = inferAttachmentDetails('paper.PDF', 'application/octet-stream', data)
    expect(pdf.kind).toBe('pdf')
    expect(buildAcceptAttribute(policy)).toContain('application/pdf')
    expect(isAttachmentSupported(pdf.kind, policy)).toBe(true)
    const archive = inferAttachmentDetails('archive.bin', 'application/octet-stream', data)
    expect(archive.kind).toBe('binary')
    expect(isAttachmentSupported(archive.kind, policy)).toBe(false)
  })

  it('builds provider-specific rejection copy', () => {
    expect(describeUnsupportedAttachment('pdf', 'Codex')).toBe('Codex does not support PDF attachments')
    expect(describeUnsupportedAttachment('binary', 'Claude Code')).toBe('Claude Code does not support binary attachments')
  })
})

describe('buildAcceptAttribute', () => {
  it('includes text extensions for non-binary providers', () => {
    const accept = buildAcceptAttribute(textAndImageCapabilities)!
    expect(accept).toContain('.css')
    expect(accept).toContain('.csv')
    expect(accept).toContain('image/png')
    expect(accept).not.toContain('application/pdf')
  })

  it('omits accept when provider supports arbitrary binary attachments', () => {
    expect(buildAcceptAttribute({
      text: true,
      image: true,
      pdf: true,
      audio: false,
      binary: true,
    })).toBeUndefined()
  })
})

describe('totalAttachmentSize', () => {
  it('returns 0 for empty array', () => {
    expect(totalAttachmentSize([])).toBe(0)
  })

  it('sums attachment sizes', () => {
    const attachments = [
      { size: 100 } as FileAttachment,
      { size: 200 } as FileAttachment,
      { size: 300 } as FileAttachment,
    ]
    expect(totalAttachmentSize(attachments)).toBe(600)
  })
})

describe('attachment cache', () => {
  it('returns empty array for unknown agent', () => {
    expect(getAttachments('nonexistent')).toEqual([])
  })

  it('stores and retrieves attachments', () => {
    const attachments = [
      { id: 'a1', filename: 'test.png' } as FileAttachment,
    ]
    setAttachments('agent-1', attachments)
    expect(getAttachments('agent-1')).toBe(attachments)
  })

  it('clears attachments', () => {
    setAttachments('agent-2', [
      { id: 'a2' } as FileAttachment,
    ])
    clearAttachments('agent-2')
    expect(getAttachments('agent-2')).toEqual([])
  })

  it('forgets normal, queue-edit, and control-request attachments for a closed agent', () => {
    setAttachments('agent-3', [
      { id: 'normal' } as FileAttachment,
    ])
    setAttachments('agent-3-queue-input-1', [
      { id: 'queued' } as FileAttachment,
    ])
    setAttachments(`${controlDraftKeyPrefix('agent-3')}inst1`, [
      { id: 'ctrl-feedback' } as FileAttachment,
    ])
    setAttachments(`${controlDraftKeyPrefix('agent-3')}inst1-q-0`, [
      { id: 'ctrl-question' } as FileAttachment,
    ])
    setAttachments('agent-30', [
      { id: 'other' } as FileAttachment,
    ])
    setAttachments(`${controlDraftKeyPrefix('agent-30')}inst2`, [
      { id: 'other-ctrl' } as FileAttachment,
    ])

    forgetAgentAttachments('agent-3')

    expect(getAttachments('agent-3')).toEqual([])
    expect(getAttachments('agent-3-queue-input-1')).toEqual([])
    expect(getAttachments(`${controlDraftKeyPrefix('agent-3')}inst1`)).toEqual([])
    expect(getAttachments(`${controlDraftKeyPrefix('agent-3')}inst1-q-0`)).toEqual([])
    expect(getAttachments('agent-30')).toHaveLength(1)
    expect(getAttachments(`${controlDraftKeyPrefix('agent-30')}inst2`)).toHaveLength(1)
    forgetAgentAttachments('agent-30')
  })

  it('notifies reactive readers on set, clear, and prefix clear', () => {
    const key = 'reactive-agent'
    const ctrlKey = `${controlDraftKeyPrefix(key)}inst-1-q-0`
    let observedNormal!: () => FileAttachment[]
    let observedCtrl!: () => FileAttachment[]
    const dispose = createRoot((disposeRoot) => {
      observedNormal = createMemo(() => getAttachments(key))
      observedCtrl = createMemo(() => getAttachments(ctrlKey))
      return disposeRoot
    })
    try {
      expect(observedNormal()).toEqual([])
      expect(observedCtrl()).toEqual([])

      const first = { id: 'first', filename: 'a.txt' } as FileAttachment
      const second = { id: 'second', filename: 'b.txt' } as FileAttachment
      setAttachments(key, [first])
      setAttachments(ctrlKey, [second])
      expect(observedNormal()).toEqual([first])
      expect(observedCtrl()).toEqual([second])

      clearAttachmentsWithPrefix(controlDraftKeyPrefix(key))
      expect(observedCtrl()).toEqual([])
      expect(observedNormal()).toEqual([first])

      clearAttachments(key)
      expect(observedNormal()).toEqual([])
    }
    finally {
      dispose()
      forgetAgentAttachments(key)
    }
  })

  it('forgets the files and ends the reads when the account data is deleted', async () => {
    const read = deferred<number>()
    let observed!: () => FileAttachment[]
    const dispose = createRoot((disposeRoot) => {
      observed = createMemo(() => getAttachments('deleted'))
      return disposeRoot
    })
    try {
      setAttachments('deleted', [testAttachment()])
      void trackAttachmentRead('deleted', () => read.promise)
      expect(observed()).toHaveLength(1)
      await deleteAccountData(TEST_ACCOUNT)
      expect(observed()).toEqual([])
      expect(hasPendingAttachmentReads('deleted')).toBe(false)
    }
    finally {
      dispose()
      read.resolve(0)
    }
  })

  // The two tests are one check: the module is shared between the files of a worker, and
  // the reset hook must leave nothing for the next test. Their order does not matter,
  // because each one expects an empty cache and then writes it.
  it.each([1, 2])('starts with an empty cache in test %i of a pair that writes it', () => {
    expect(getAttachments('leftover')).toEqual([])
    expect(nextPastedImageName('leftover')).toBe('Pasted Image 1')
    setAttachments('leftover', [testAttachment()])
  })

  it('tells an emptied bucket from an absent one', () => {
    expect(hasAttachmentBucket('emptied')).toBe(false)
    setAttachments('emptied', [])
    expect(hasAttachmentBucket('emptied')).toBe(true)
    clearAttachments('emptied')
    expect(hasAttachmentBucket('emptied')).toBe(false)
  })

  it('does not run the readers of an empty bucket when another bucket changes', () => {
    let runs = 0
    const dispose = createRoot((disposeRoot) => {
      const empty = createMemo(() => getAttachments('empty'))
      createRenderEffect(() => {
        empty()
        runs++
      })
      return disposeRoot
    })
    try {
      expect(runs).toBe(1)
      setAttachments('other', [testAttachment()])
      expect(runs).toBe(1)
      setAttachments('empty', [testAttachment()])
      expect(runs).toBe(2)
    }
    finally {
      dispose()
    }
  })

  it('does not notify readers when a clear deletes nothing', () => {
    let runs = 0
    let reader!: () => FileAttachment[]
    const dispose = createRoot((disposeRoot) => {
      reader = createMemo(() => {
        runs++
        return getAttachments('reader')
      })
      return disposeRoot
    })
    try {
      clearAttachments('absent')
      clearAttachmentsWithPrefix('absent')
      expect(runs).toBe(1)
      setAttachments('reader', [testAttachment()])
      expect(reader()).toHaveLength(1)
      clearAttachments('reader')
      expect(reader()).toEqual([])
      expect(runs).toBe(3)
    }
    finally {
      dispose()
    }
  })
})

describe('trackAttachmentRead', () => {
  it('reports a pending read until the last read of the draft ends', async () => {
    const first = deferred<number>()
    const second = deferred<number>()
    let pending!: () => boolean
    const dispose = createRoot((disposeRoot) => {
      pending = createMemo(() => hasPendingAttachmentReads('draft'))
      return disposeRoot
    })
    try {
      expect(pending()).toBe(false)
      const reads = [
        trackAttachmentRead('draft', () => first.promise),
        trackAttachmentRead('draft', () => second.promise),
      ]
      expect(pending()).toBe(true)
      expect(hasPendingAttachmentReads('other')).toBe(false)
      first.resolve(1)
      await reads[0]
      expect(pending()).toBe(true)
      second.resolve(1)
      await reads[1]
      expect(pending()).toBe(false)
    }
    finally {
      dispose()
    }
  })

  it('ends the read of a promise that rejects, and passes the rejection on', async () => {
    const read = deferred<number>()
    const result = trackAttachmentRead('draft', () => read.promise)
    read.reject(new Error('unreadable'))
    await expect(result).rejects.toThrow('unreadable')
    expect(hasPendingAttachmentReads('draft')).toBe(false)
  })

  // A caller sends the draft as soon as the answer arrives (Shift+drop).
  it('ends the read before the caller that waits for it continues', async () => {
    const read = deferred<number>()
    const seen = trackAttachmentRead('draft', () => read.promise).then(() => hasPendingAttachmentReads('draft'))
    read.resolve(1)
    await expect(seen).resolves.toBe(false)
  })

  it.each([
    { label: 'a clear of the draft', clear: () => clearAttachments('agent-ctrl-r1') },
    { label: 'a clear of its prefix', clear: () => clearAttachmentsWithPrefix('agent-ctrl-') },
    { label: 'the end of the agent', clear: () => forgetAgentAttachments('agent') },
  ])('ends a read of a draft that holds no file yet on $label', async ({ clear }) => {
    const read = deferred<number>()
    let live!: () => boolean
    const result = trackAttachmentRead('agent-ctrl-r1', (isLive) => {
      live = isLive
      return read.promise
    })
    expect(live()).toBe(true)
    clear()
    expect(live()).toBe(false)
    expect(hasPendingAttachmentReads('agent-ctrl-r1')).toBe(false)

    // The end of the old read must not end a read that started after the clear.
    const next = deferred<number>()
    const nextResult = trackAttachmentRead('agent-ctrl-r1', () => next.promise)
    read.resolve(1)
    await result
    expect(live()).toBe(false)
    expect(hasPendingAttachmentReads('agent-ctrl-r1')).toBe(true)
    next.resolve(1)
    await nextResult
    expect(hasPendingAttachmentReads('agent-ctrl-r1')).toBe(false)
  })

  it('keeps a read of another draft when one draft is cleared', () => {
    let live!: () => boolean
    void trackAttachmentRead('agent-10', (isLive) => {
      live = isLive
      return new Promise<number>(() => {})
    })
    clearAttachments('agent-1')
    expect(live()).toBe(true)
  })
})

describe('toProtoAttachments', () => {
  it('sends the name, the type, and the bytes of each file, and nothing else', () => {
    const file = testAttachment({ filename: 'shot.png', mimeType: 'image/png', kind: 'image' })
    const [proto, ...rest] = toProtoAttachments([file])
    expect(rest).toEqual([])
    expect(proto).toStrictEqual({ filename: 'shot.png', mimeType: 'image/png', data: file.data })
    expect(proto?.data).toBe(file.data)
    expect(toProtoAttachments([])).toEqual([])
  })
})

describe('queueEditDraftKey', () => {
  it('produces a key that the agent sweep forgets', () => {
    const key = queueEditDraftKey('agent-sweep', 'input-1')
    setAttachments(key, [
      { id: 'queued' } as FileAttachment,
    ])

    forgetAgentAttachments('agent-sweep')

    expect(getAttachments(key)).toEqual([])
  })
})

const PASTED_IMAGE_RE = /^Pasted Image \d+$/

describe('nextPastedImageName', () => {
  it('increments counter per agent', () => {
    const name1 = nextPastedImageName('paste-agent-1')
    const name2 = nextPastedImageName('paste-agent-1')
    expect(name1).toMatch(PASTED_IMAGE_RE)
    expect(name2).toMatch(PASTED_IMAGE_RE)
    // Second should have a higher number
    const num1 = Number.parseInt(name1.replace('Pasted Image ', ''), 10)
    const num2 = Number.parseInt(name2.replace('Pasted Image ', ''), 10)
    expect(num2).toBe(num1 + 1)
  })
})

describe('readFileAsAttachment', () => {
  it('reads a file and returns attachment with Uint8Array data', async () => {
    const content = new Uint8Array([137, 80, 78, 71]) // PNG header bytes
    const file = new File([content], 'test.png', { type: 'image/png' })

    const attachment = await readFileAsAttachment(file)

    expect(attachment.id).toBeTruthy()
    expect(attachment.filename).toBe('test.png')
    expect(attachment.mimeType).toBe('image/png')
    expect(attachment.size).toBe(4)
    expect(attachment.data).toBeInstanceOf(Uint8Array)
    expect(attachment.data).toEqual(content)
    expect(attachment.file).toBe(file)
  })

  it('uses custom filename when provided', async () => {
    const file = new File(['hello'], 'original.txt', { type: 'image/png' })
    const attachment = await readFileAsAttachment(file, 'custom.png')
    expect(attachment.filename).toBe('custom.png')
  })

  it('infers text mime for files with empty browser mime', async () => {
    const file = new File(['name,value\nfoo,1\n'], 'report.csv', { type: '' })
    const attachment = await readFileAsAttachment(file)
    expect(attachment.mimeType).toBe('text/csv')
  })
})

/** Create a minimal DataTransfer-like object for testing. */
function mockDataTransfer(items: { webkitGetAsEntry: () => unknown }[]): DataTransfer {
  return { items, files: [] } as unknown as DataTransfer
}

describe('collectDroppedAttachmentFiles', () => {
  function createFileEntry(path: string, file: File) {
    const parts = path.split('/')
    const name = parts.at(-1) ?? file.name
    return {
      isFile: true,
      isDirectory: false,
      name,
      fullPath: `/${path}`,
      file: (resolve: (value: File) => void) => resolve(file),
    }
  }

  function createDirectoryEntry(name: string, entries: unknown[]) {
    return {
      isFile: false,
      isDirectory: true,
      name,
      fullPath: `/${name}`,
      createReader: () => {
        let done = false
        return {
          readEntries: (resolve: (value: unknown[]) => void) => {
            if (done) {
              resolve([])
              return
            }
            done = true
            resolve(entries)
          },
        }
      },
    }
  }

  it('accepts the last byte of the shared input limit and rejects the next one', async () => {
    // The limit comes from contracts/agent-input.json, so the Worker enforces
    // the same number. Restating the literal here would recreate the second
    // copy the contract exists to remove.
    const file = new File(['a'], 'last.txt', { type: 'text/plain' })
    const drop = {
      files: [file],
    } as unknown as DataTransfer
    const exact = await collectDroppedAttachmentFiles(drop, MAX_AGENT_INPUT_ITEM_BYTES - 1)
    expect(exact.sizeLimitHit).toBe(false)
    expect(exact.files).toEqual([
      { file },
    ])
    const over = await collectDroppedAttachmentFiles(drop, MAX_AGENT_INPUT_ITEM_BYTES)
    expect(over.sizeLimitHit).toBe(true)
    expect(over.files).toEqual([])
  })

  it('recursively expands directory drops and preserves relative paths', async () => {
    const readme = createFileEntry('project/README.md', new File(['# test'], 'README.md', { type: 'text/markdown' }))
    const logo = createFileEntry('project/assets/logo.png', new File([
      new Uint8Array([1, 2, 3]),
    ], 'logo.png', { type: 'image/png' }))
    const assets = createDirectoryEntry('assets', [logo])
    const project = createDirectoryEntry('project', [assets, readme])
    const dataTransfer = mockDataTransfer([
      {
        webkitGetAsEntry: () => project,
      },
    ])

    const result = await collectDroppedAttachmentFiles(dataTransfer)

    expect(result.sizeLimitHit).toBe(false)
    expect(result.files.map(file => file.filename)).toEqual([
      'project/assets/logo.png',
      'project/README.md',
    ])
  })

  it('stops traversal immediately once the size limit would be exceeded', async () => {
    const first = createFileEntry('big/first.txt', new File([
      new Uint8Array(64),
    ], 'first.txt', { type: 'text/plain' }))
    const tooLarge = createFileEntry(
      'big/second.txt',
      new File([
        new Uint8Array(64),
      ], 'second.txt', { type: 'text/plain' }),
    )
    const late = createFileEntry('big/late.txt', new File([
      new Uint8Array(64),
    ], 'late.txt', { type: 'text/plain' }))
    const directory = createDirectoryEntry('big', [first, tooLarge, late])
    const dataTransfer = mockDataTransfer([
      {
        webkitGetAsEntry: () => directory,
      },
    ])

    const result = await collectDroppedAttachmentFiles(dataTransfer, MAX_TOTAL_ATTACHMENT_SIZE - 96)

    expect(result.sizeLimitHit).toBe(true)
    expect(result.files.map(file => file.filename)).toEqual(['big/first.txt'])
  })

  it('keeps readable files before and after an unreadable directory entry', async () => {
    const first = createFileEntry('project/a.txt', new File(['first'], 'a.txt'))
    const broken = {
      ...createFileEntry('project/b.txt', new File([], 'b.txt')),
      file: (_resolve: (file: File) => void, reject: (error: DOMException) => void) => reject(new DOMException('Unavailable', 'NotReadableError')),
    }
    const last = createFileEntry('project/c.txt', new File(['last'], 'c.txt'))
    const transfer = mockDataTransfer([
      {
        webkitGetAsEntry: () => createDirectoryEntry('project', [first, broken, last]),
      },
    ])
    const result = await collectDroppedAttachmentFiles(transfer)
    expect(result.files.map(file => file.filename)).toEqual(['project/a.txt', 'project/c.txt'])
    expect(result).toMatchObject({
      sizeLimitHit: false,
      failures: [
        { path: 'project/b.txt' },
      ],
    })
  })

  it('keeps entries from earlier batches when directory enumeration fails', async () => {
    const first = createFileEntry('project/a.txt', new File(['first'], 'a.txt'))
    let batches = 0
    const directory = {
      ...createDirectoryEntry('project', []),
      createReader: () => ({
        readEntries: (resolve: (entries: unknown[]) => void, reject: (error: DOMException) => void) => {
          if (batches++ === 0)
            resolve([first])
          else
            reject(new DOMException('Unavailable', 'NotReadableError'))
        },
      }),
    }
    const result = await collectDroppedAttachmentFiles(mockDataTransfer([
      {
        webkitGetAsEntry: () => directory,
      },
    ]))
    expect(result.files.map(file => file.filename)).toEqual(['project/a.txt'])
    expect(result).toMatchObject({
      sizeLimitHit: false,
      failures: [
        { path: 'project' },
      ],
    })
  })

  it('keeps other dropped entries when one entry lookup fails', async () => {
    const first = createFileEntry('first.txt', new File(['first'], 'first.txt'))
    const last = createFileEntry('last.txt', new File(['last'], 'last.txt'))
    const transfer = mockDataTransfer([
      {
        webkitGetAsEntry: () => first,
      },
      {
        webkitGetAsEntry: () => { throw new DOMException('Unavailable', 'NotReadableError') },
      },
      {
        webkitGetAsEntry: () => last,
      },
    ])
    const result = await collectDroppedAttachmentFiles(transfer)
    expect(result.files.map(file => file.filename)).toEqual(['first.txt', 'last.txt'])
    expect(result).toMatchObject({
      failures: [{}],
    })
  })
})

describe('native audio MIME inference', () => {
  it.each([
    ['tone.flac', 'audio/flac'],
    ['tone.AAC', 'audio/aac'],
  ])('infers %s as audio for empty, text-like and binary bytes', (filename, mimeType) => {
    for (const supplied of ['', 'application/octet-stream']) {
      for (const data of [
        new Uint8Array(),
        new TextEncoder().encode('audio bytes'),
        new Uint8Array([0xFF, 0]),
      ])
        expect(inferAttachmentDetails(filename, supplied, data)).toEqual({ kind: 'audio', mimeType })
    }
    expect(inferAttachmentDetails(filename, 'text/plain', new TextEncoder().encode('explicit text'))).toEqual({ kind: 'text', mimeType: 'text/plain' })
  })

  it.each([
    ['sample.wav', 'audio/wav'],
    ['sample.MP3', 'audio/mpeg'],
    ['sample.m4a', 'audio/mp4'],
    ['sample.webm', 'audio/webm'],
    ['sample.ogg', 'audio/ogg'],
  ])('keeps %s audio when its bytes are valid UTF-8 and MIME is absent', (filename, mimeType) => {
    expect(inferAttachmentDetails(filename, '', new Uint8Array([0, 1, 2]))).toEqual({ kind: 'audio', mimeType })
    expect(inferAttachmentDetails(filename, 'application/octet-stream', new Uint8Array([0, 1, 2]))).toEqual({ kind: 'audio', mimeType })
  })
})

describe('restricted audio attachments', () => {
  const capabilities: AttachmentCapabilities = {
    text: true,
    image: false,
    pdf: false,
    audio: ['audio/wav'],
    binary: false,
  }

  it('allows only the declared audio MIME types', () => {
    expect(isAttachmentSupported('audio', capabilities, 'audio/wav')).toBe(true)
    expect(isAttachmentSupported('audio', capabilities, ' AUDIO/WAV ')).toBe(true)
    expect(isAttachmentSupported('audio', capabilities, 'audio/flac')).toBe(false)
    expect(isAttachmentSupported('audio', capabilities)).toBe(false)
    expect(isAttachmentSupported('audio', { ...capabilities, audio: [] }, 'audio/wav')).toBe(false)
    expect(isAttachmentSupported('audio', { ...capabilities, audio: true }, 'audio/flac')).toBe(true)
    expect(isAttachmentSupported('audio', { ...capabilities, audio: false, binary: true }, 'audio/wav')).toBe(false)
    expect(isAttachmentSupported('audio', undefined, 'audio/wav')).toBe(false)
  })

  it('lists restricted MIME types without allowing arbitrary binaries', () => {
    const accepted = buildAcceptAttribute(capabilities)?.split(',')
    expect(accepted).toContain('audio/wav')
    expect(accepted).toContain('.txt')
    expect(accepted).not.toContain('.wav')
    expect(accepted).not.toContain('application/zip')
    expect(buildAcceptAttribute({ ...capabilities, binary: true })).toBeUndefined()
    expect(describeUnsupportedAttachment('audio', 'Codex', capabilities)).toBe('Codex does not support this audio file type')
  })

  it('keeps a restricted binary policy independent from audio', () => {
    const restricted = {
      ...capabilities,
      audio: false,
      binary: ['application/zip'],
    }
    expect(isAttachmentSupported('binary', restricted, 'application/zip')).toBe(true)
    expect(isAttachmentSupported('binary', restricted, 'application/octet-stream')).toBe(false)
    expect(isAttachmentSupported('audio', restricted, 'audio/wav')).toBe(false)
  })
})

describe('native file MIME inference', () => {
  it('keeps a recognized image binary type when MIME is absent', () => {
    expect(inferAttachmentDetails('image.png', '', new Uint8Array([137, 80, 78, 71]))).toEqual({ kind: 'image', mimeType: 'image/png' })
  })

  it('keeps a recognized PDF type when MIME is generic and bytes are valid UTF-8', () => {
    expect(inferAttachmentDetails('notes.pdf', 'application/octet-stream', new TextEncoder().encode('%PDF-1.4'))).toEqual({ kind: 'pdf', mimeType: 'application/pdf' })
  })
})

describe('independent audio attachment kind', () => {
  it('classifies audio independently from arbitrary binary data', () => {
    expect(inferAttachmentDetails('voice.wav', 'audio/wav', new Uint8Array([0, 1]))).toEqual({ kind: 'audio', mimeType: 'audio/wav' })
  })
})

describe('toReviewDraftAttachments', () => {
  it('converts FileAttachment items into ReviewDraftAttachment payloads with computed sizeBytes and no id', () => {
    expect(toReviewDraftAttachments([])).toEqual([])
    const att = testAttachment({
      filename: 'spec.pdf',
      mimeType: 'application/pdf',
      data: new Uint8Array([37, 80, 68, 70]),
    })
    const result = toReviewDraftAttachments([att])
    expect(result).toEqual([{
      filename: 'spec.pdf',
      mimeType: 'application/pdf',
      sizeBytes: 4n,
      data: new Uint8Array([37, 80, 68, 70]),
    }])
  })
})
