import type { MessageInitShape } from '@bufbuild/protobuf'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { BROWSER_PROVIDED_BYTES_MAX, BROWSER_PROVIDED_FILES_MAX } from '~/generated/contracts/browser-files'
import { ArtifactKind, ArtifactRevisionSchema, ArtifactRevisionViewSchema, ArtifactSummarySchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { BrowserFileChooserSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import { motion } from '~/styles/tokens'
import { flush } from '~/test-support/async'

const rpc = vi.hoisted(() => ({
  provideBrowserFiles: vi.fn(),
  listArtifacts: vi.fn(),
}))

vi.mock('~/api/workerRpc', () => ({
  workerBrowser: {
    provideBrowserFiles: rpc.provideBrowserFiles,
  },
  workerArtifact: {
    listArtifacts: rpc.listArtifacts,
  },
}))

const {
  BrowserFileChooserDialog,
  artifactMatchesAccept,
  refusalOfArtifacts,
  refusalOfFiles,
} = await import('./BrowserFileChooserDialog')

beforeEach(() => {
  rpc.provideBrowserFiles.mockResolvedValue({})
  rpc.listArtifacts.mockResolvedValue({ artifacts: [], entries: [], nextCursor: '' })
})

afterEach(() => {
  vi.useRealTimers()
  vi.clearAllMocks()
})

/** A file of `text`, which states `size` bytes when the test gives one. */
function file(name: string, text = 'x', size?: number): File {
  const made = new File([text], name, { type: 'text/plain' })
  if (size !== undefined)
    Object.defineProperty(made, 'size', { value: size })
  return made
}

function renderDialog(chooser: MessageInitShape<typeof BrowserFileChooserSchema> = {}, origin = 'http://localhost:5173') {
  render(() => (
    <BrowserFileChooserDialog
      workerId="w-1"
      tabId="b1"
      chooser={create(BrowserFileChooserSchema, {
        chooserId: 'chooser-1',
        multiple: true,
        accept: 'image/*,.pdf',
        origin,
        ...chooser,
      })}
    />
  ))
}

/** Choose `files` in the hidden file input, as the OS picker would. */
function choose(files: File[]) {
  const input = screen.getByTestId('browser-file-chooser-input') as HTMLInputElement
  Object.defineProperty(input, 'files', { value: files, configurable: true })
  fireEvent.change(input)
}

describe('refusalOfFiles', () => {
  it('accepts at most eight files and 15 MiB in total', () => {
    const eight = Array.from({ length: BROWSER_PROVIDED_FILES_MAX }, (_, i) => file(`f${i}.txt`, 'x', BROWSER_PROVIDED_BYTES_MAX / BROWSER_PROVIDED_FILES_MAX))
    expect(refusalOfFiles(eight, true)).toBeUndefined()
  })

  it('refuses nine files', () => {
    const nine = Array.from({ length: 9 }, (_, i) => file(`f${i}.txt`))
    expect(refusalOfFiles(nine, true)).toBe('You chose 9 files. Choose at most 8 at a time.')
  })

  it('refuses one byte past 15 MiB in total', () => {
    expect(refusalOfFiles([
      file('a.bin', 'x', BROWSER_PROVIDED_BYTES_MAX),
      file('b.bin', 'x', 1),
    ], true))
      .toBe('The files hold more than 15.0 MiB in total. Choose at most 15.0 MiB at a time.')
  })

  it('accepts a single file of exactly 15 MiB', () => {
    expect(refusalOfFiles([
      file('a.bin', 'x', BROWSER_PROVIDED_BYTES_MAX),
    ], false)).toBeUndefined()
  })

  it('refuses two files for a chooser that takes one', () => {
    expect(refusalOfFiles([
      file('a.txt'),
      file('b.txt'),
    ], false)).toBe('The page takes one file. Choose one.')
  })

  // A chooser that takes one file states that first: the count limit says
  // nothing that helps its user.
  it('states that the chooser takes one file before the count limit', () => {
    const nine = Array.from({ length: 9 }, (_, i) => file(`f${i}.txt`))
    expect(refusalOfFiles(nine, false)).toBe('The page takes one file. Choose one.')
  })

  it('accepts no file at all', () => {
    expect(refusalOfFiles([], true)).toBeUndefined()
    expect(refusalOfFiles([], false)).toBeUndefined()
  })

  it('accepts files of no bytes', () => {
    expect(refusalOfFiles([
      file('a.txt', '', 0),
      file('b.txt', '', 0),
    ], true)).toBeUndefined()
  })
})

describe('BrowserFileChooserDialog', () => {
  it('states the page and the types that it asks for', () => {
    renderDialog()
    expect(screen.getByTestId('browser-file-chooser')).toHaveTextContent('Upload to http://localhost:5173')
    expect(screen.getByTestId('browser-file-chooser-request')).toHaveTextContent('The page asks for files (image/*, .pdf).')
    expect(screen.getByTestId('browser-file-chooser-choose')).toHaveTextContent('Choose Files…')
    const input = screen.getByTestId('browser-file-chooser-input') as HTMLInputElement
    expect(input.multiple).toBe(true)
    expect(input.accept).toBe('image/*,.pdf')
  })

  it('asks for a file, with no types, for a chooser that takes one of any type', () => {
    renderDialog({ multiple: false, accept: '' }, '')
    expect(screen.getByTestId('browser-file-chooser')).toHaveTextContent('Upload to the Page')
    expect(screen.getByTestId('browser-file-chooser-request')).toHaveTextContent('The page asks for a file.')
    expect(screen.getByTestId('browser-file-chooser-choose')).toHaveTextContent('Choose a File…')
  })

  it('opens the file picker with Choose files', () => {
    renderDialog()
    const input = screen.getByTestId('browser-file-chooser-input') as HTMLInputElement
    const click = vi.spyOn(input, 'click').mockImplementation(() => {})
    fireEvent.click(screen.getByTestId('browser-file-chooser-choose'))
    expect(click).toHaveBeenCalledOnce()
  })

  it('sends the chosen files, by name and bytes, to the chooser', async () => {
    renderDialog()
    choose([
      file('a.png', 'png bytes'),
      file('b.pdf', 'pdf bytes'),
    ])
    await waitFor(() => expect(rpc.provideBrowserFiles).toHaveBeenCalledOnce())
    const [workerId, request] = rpc.provideBrowserFiles.mock.calls[0] as [string, { tabId: string, chooserId: string, files: Array<{ fileName: string, data: Uint8Array }> }]
    expect(workerId).toBe('w-1')
    expect(request.tabId).toBe('b1')
    expect(request.chooserId).toBe('chooser-1')
    // The bytes come from the test environment's File, so the test compares
    // their text rather than the arrays of two realms.
    expect(request.files.map(sent => [
      sent.fileName,
      new TextDecoder().decode(sent.data),
    ])).toEqual([
      ['a.png', 'png bytes'],
      ['b.pdf', 'pdf bytes'],
    ])
    // The chooser leaves with the next state; until then nothing answers twice.
    expect(screen.getByTestId('browser-file-chooser-cancel')).toBeDisabled()
  })

  it('refuses nine files with a message, and sends nothing', async () => {
    renderDialog()
    choose(Array.from({ length: 9 }, (_, i) => file(`f${i}.txt`)))
    expect(await screen.findByTestId('browser-file-chooser-refusal')).toHaveTextContent('You chose 9 files. Choose at most 8 at a time.')
    expect(rpc.provideBrowserFiles).not.toHaveBeenCalled()
    expect(screen.getByTestId('browser-file-chooser-choose')).toBeEnabled()
  })

  it('refuses files over 15 MiB in total with a message, and sends nothing', async () => {
    renderDialog()
    choose([
      file('big.bin', 'x', 10 * 1024 * 1024),
      file('more.bin', 'x', 6 * 1024 * 1024),
    ])
    expect(await screen.findByTestId('browser-file-chooser-refusal')).toHaveTextContent('The files hold more than 15.0 MiB in total. Choose at most 15.0 MiB at a time.')
    expect(rpc.provideBrowserFiles).not.toHaveBeenCalled()
  })

  it('refuses two files for a chooser that takes one, and sends nothing', async () => {
    renderDialog({ multiple: false })
    expect((screen.getByTestId('browser-file-chooser-input') as HTMLInputElement).multiple).toBe(false)
    choose([
      file('a.txt'),
      file('b.txt'),
    ])
    expect(await screen.findByTestId('browser-file-chooser-refusal')).toHaveTextContent('The page takes one file. Choose one.')
    expect(rpc.provideBrowserFiles).not.toHaveBeenCalled()
  })

  it('clears a refusal, and sends, when the user then chooses files that the page takes', async () => {
    renderDialog()
    choose(Array.from({ length: 9 }, (_, i) => file(`f${i}.txt`)))
    await screen.findByTestId('browser-file-chooser-refusal')

    choose([
      file('a.txt'),
    ])
    await waitFor(() => expect(rpc.provideBrowserFiles).toHaveBeenCalledOnce())
    expect(screen.queryByTestId('browser-file-chooser-refusal')).toBeNull()
  })

  it('sends nothing more after the Worker took an answer', async () => {
    renderDialog()
    choose([
      file('a.txt'),
    ])
    await waitFor(() => expect(rpc.provideBrowserFiles).toHaveBeenCalledOnce())
    await flush()

    choose([
      file('b.txt'),
    ])
    await flush()
    await flush()
    expect(rpc.provideBrowserFiles).toHaveBeenCalledOnce()
    expect(screen.getByTestId('browser-file-chooser-choose')).toBeDisabled()
  })

  it('sends nothing when the user closes the picker without a file', async () => {
    renderDialog()
    choose([])
    await Promise.resolve()
    expect(rpc.provideBrowserFiles).not.toHaveBeenCalled()
    expect(screen.queryByTestId('browser-file-chooser-refusal')).toBeNull()
  })

  it('cancels the chooser with Cancel, which sends no file', async () => {
    renderDialog()
    fireEvent.click(screen.getByTestId('browser-file-chooser-cancel'))
    await waitFor(() => expect(rpc.provideBrowserFiles).toHaveBeenCalledExactlyOnceWith('w-1', {
      tabId: 'b1',
      chooserId: 'chooser-1',
      files: [],
    }))
  })

  it('states a failed cancel, and lets the user cancel again', async () => {
    rpc.provideBrowserFiles.mockRejectedValueOnce(new Error('the Worker is offline'))
    renderDialog()
    fireEvent.click(screen.getByTestId('browser-file-chooser-cancel'))
    expect(await screen.findByTestId('browser-file-chooser-refusal')).toHaveTextContent('Cannot cancel the file chooser: the Worker is offline')
    expect(screen.getByTestId('browser-file-chooser-cancel')).toBeEnabled()

    fireEvent.click(screen.getByTestId('browser-file-chooser-cancel'))
    await waitFor(() => expect(rpc.provideBrowserFiles).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(screen.queryByTestId('browser-file-chooser-refusal')).toBeNull())
  })

  // Escape is a press of Cancel. The dialog stays until the Worker reports the
  // chooser gone, which the next state event does.
  it('cancels the chooser with Escape, and stays until the Worker drops the chooser', async () => {
    vi.useFakeTimers()
    renderDialog()
    screen.getByTestId('browser-file-chooser').dispatchEvent(new Event('cancel', { bubbles: false, cancelable: true }))
    await vi.advanceTimersByTimeAsync(motion.fast)
    await flush()
    expect(rpc.provideBrowserFiles).toHaveBeenCalledExactlyOnceWith('w-1', {
      tabId: 'b1',
      chooserId: 'chooser-1',
      files: [],
    })
    expect(screen.getByTestId('browser-file-chooser')).toBeInTheDocument()
  })

  it('states a failed send, and lets the user choose again', async () => {
    rpc.provideBrowserFiles.mockRejectedValueOnce(new Error('"" is not a file name'))
    renderDialog()
    choose([
      file('a.txt'),
    ])
    expect(await screen.findByTestId('browser-file-chooser-refusal')).toHaveTextContent('The page did not get the files: "" is not a file name')
    expect(screen.getByTestId('browser-file-chooser-choose')).toBeEnabled()

    choose([
      file('b.txt'),
    ])
    await waitFor(() => expect(rpc.provideBrowserFiles).toHaveBeenCalledTimes(2))
  })

  it('matches artifact media types and extensions against accept filters', () => {
    expect(artifactMatchesAccept('image/png', 'shot.png', 'image/*,.pdf')).toBe(true)
    expect(artifactMatchesAccept('application/pdf', 'doc.pdf', 'image/*,.pdf')).toBe(true)
    expect(artifactMatchesAccept('text/markdown', 'notes.md', 'image/*,.pdf')).toBe(false)
    expect(artifactMatchesAccept('text/plain', 'a.txt', '')).toBe(false)
  })

  it('lists Worker artifacts in From Artifacts mode, shows match badges, enforces limits, and submits artifactFiles', async () => {
    const mkSummary = (id: string, revId: string, fileName: string, mediaType: string, size: bigint) =>
      create(ArtifactSummarySchema, {
        latest: create(ArtifactRevisionViewSchema, {
          revision: create(ArtifactRevisionSchema, {
            ref: { artifactId: id, revisionId: revId },
            kind: ArtifactKind.IMAGE,
            fileName,
            title: fileName,
            mediaType,
            sourceSize: size,
          }),
        }),
      })

    const imgArt = mkSummary('art-img', 'rev-1', 'shot.png', 'image/png', 1024n)
    const mdArt = mkSummary('art-md', 'rev-2', 'notes.md', 'text/markdown', 512n)
    const hugeArt = mkSummary('art-huge', 'rev-3', 'huge.pdf', 'application/pdf', BigInt(BROWSER_PROVIDED_BYTES_MAX + 1))
    const eightArts = Array.from({ length: BROWSER_PROVIDED_FILES_MAX }, (_, i) =>
      mkSummary(`art-n-${i}`, `rev-n-${i}`, `f${i}.png`, 'image/png', 128n))
    const nineArts = [
      ...eightArts,
      mkSummary('art-n-8', 'rev-n-8', 'f8.png', 'image/png', 128n),
    ]

    expect(refusalOfArtifacts(eightArts, true)).toBeUndefined()
    expect(refusalOfArtifacts(nineArts, true)).toBe('You chose 9 files. Choose at most 8 at a time.')
    expect(refusalOfArtifacts([hugeArt], true)).toContain('15.0 MiB')
    expect(refusalOfArtifacts([imgArt, mdArt], false)).toBe('The page takes one file. Choose one.')

    rpc.listArtifacts.mockResolvedValue({
      entries: [],
      artifacts: [imgArt, mdArt, hugeArt],
      nextCursor: '',
    })
    renderDialog()
    // Switching to From Artifacts lazily loads the Worker catalog.
    expect(rpc.listArtifacts).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('radio', { name: 'From Artifacts' }))
    await waitFor(() => expect(rpc.listArtifacts).toHaveBeenCalledOnce())
    expect(await screen.findByTestId('browser-file-chooser-artifact-art-img')).toBeInTheDocument()
    expect(screen.getByTestId('browser-file-chooser-artifact-art-img')).toHaveTextContent('1.0 KiB')
    expect(screen.getByTestId('browser-file-chooser-selection-summary')).toHaveTextContent('Selected: 0 / 8 files (0 B / 15.0 MiB)')
    // Two items match `image/*,.pdf` (shot.png and huge.pdf); notes.md does not.
    expect(screen.getAllByTestId('browser-file-chooser-match-badge')).toHaveLength(2)

    // Typing into the search input forwards `query` to listArtifacts.
    fireEvent.input(screen.getByTestId('browser-file-chooser-artifact-search'), {
      target: { value: 'shot' },
    })
    await waitFor(() => expect(rpc.listArtifacts).toHaveBeenLastCalledWith(
      'w-1',
      expect.objectContaining({ query: 'shot' }),
      expect.anything(),
    ))

    // Oversized artifact selection updates the live summary and shows refusal without calling provideBrowserFiles.
    fireEvent.click(await screen.findByTestId('browser-file-chooser-artifact-art-huge'))
    expect(screen.getByTestId('browser-file-chooser-selection-summary')).toHaveTextContent('Selected: 1 / 8 files (15.0 MiB / 15.0 MiB)')
    fireEvent.click(screen.getByTestId('browser-file-chooser-upload-artifacts'))
    expect(await screen.findByTestId('browser-file-chooser-refusal')).toHaveTextContent('15.0 MiB')
    expect(rpc.provideBrowserFiles).not.toHaveBeenCalled()

    // Deselect huge, select valid image artifact, verify summary, and submit artifactFiles directly.
    fireEvent.click(screen.getByTestId('browser-file-chooser-artifact-art-huge'))
    fireEvent.click(screen.getByTestId('browser-file-chooser-artifact-art-img'))
    expect(screen.getByTestId('browser-file-chooser-selection-summary')).toHaveTextContent('Selected: 1 / 8 files (1.0 KiB / 15.0 MiB)')
    fireEvent.click(screen.getByTestId('browser-file-chooser-upload-artifacts'))
    await waitFor(() => expect(rpc.provideBrowserFiles).toHaveBeenCalledExactlyOnceWith('w-1', {
      tabId: 'b1',
      chooserId: 'chooser-1',
      artifactFiles: [
        { artifactId: 'art-img', revisionId: 'rev-1' },
      ],
    }))
  })

  it('refuses selecting nine artifacts in From Artifacts mode and shows the single-file cap when multiple is false', async () => {
    const mkSummary = (id: string, revId: string, fileName: string, size: bigint) =>
      create(ArtifactSummarySchema, {
        latest: create(ArtifactRevisionViewSchema, {
          revision: create(ArtifactRevisionSchema, {
            ref: { artifactId: id, revisionId: revId },
            kind: ArtifactKind.IMAGE,
            fileName,
            title: fileName,
            mediaType: 'image/png',
            sourceSize: size,
          }),
        }),
      })
    const nine = Array.from({ length: 9 }, (_, i) => mkSummary(`art-${i}`, `rev-${i}`, `shot-${i}.png`, 512n))
    rpc.listArtifacts.mockResolvedValue({
      entries: [],
      artifacts: nine,
      nextCursor: '',
    })

    const { unmount } = render(() => (
      <BrowserFileChooserDialog
        workerId="w-1"
        tabId="b1"
        chooser={create(BrowserFileChooserSchema, {
          chooserId: 'chooser-9',
          multiple: true,
          accept: 'image/*',
          origin: 'http://localhost:5173',
        })}
      />
    ))
    fireEvent.click(screen.getByRole('radio', { name: 'From Artifacts' }))
    expect(await screen.findByTestId('browser-file-chooser-artifact-art-0')).toBeInTheDocument()
    for (let i = 0; i < 9; i++)
      fireEvent.click(screen.getByTestId(`browser-file-chooser-artifact-art-${i}`))
    expect(screen.getByTestId('browser-file-chooser-selection-summary')).toHaveTextContent('Selected: 9 / 8 files (4.5 KiB / 15.0 MiB)')
    fireEvent.click(screen.getByTestId('browser-file-chooser-upload-artifacts'))
    expect(await screen.findByTestId('browser-file-chooser-refusal')).toHaveTextContent('You chose 9 files. Choose at most 8 at a time.')
    expect(rpc.provideBrowserFiles).not.toHaveBeenCalled()
    unmount()

    renderDialog({ multiple: false })
    fireEvent.click(screen.getByRole('radio', { name: 'From Artifacts' }))
    expect(await screen.findByTestId('browser-file-chooser-artifact-art-0')).toBeInTheDocument()
    expect(screen.getByTestId('browser-file-chooser-selection-summary')).toHaveTextContent('Selected: 0 / 1 file (0 B / 15.0 MiB)')
  })

  it('preserves selected artifacts across search queries that hide earlier selections', async () => {
    const mkSummary = (id: string, revId: string, fileName: string, size: bigint) =>
      create(ArtifactSummarySchema, {
        latest: create(ArtifactRevisionViewSchema, {
          revision: create(ArtifactRevisionSchema, {
            ref: { artifactId: id, revisionId: revId },
            kind: ArtifactKind.IMAGE,
            fileName,
            title: fileName,
            mediaType: 'image/png',
            sourceSize: size,
          }),
        }),
      })
    const artA = mkSummary('art-a', 'rev-a', 'alpha.png', 1024n)
    const artB = mkSummary('art-b', 'rev-b', 'beta.png', 2048n)
    rpc.listArtifacts.mockImplementation(async (_workerId: string, req: { query?: string }) => ({
      entries: [],
      artifacts: req.query === 'beta'
        ? [artB]
        : [artA],
      nextCursor: '',
    }))

    renderDialog({ multiple: true })
    fireEvent.click(screen.getByRole('radio', { name: 'From Artifacts' }))
    fireEvent.click(await screen.findByTestId('browser-file-chooser-artifact-art-a'))
    expect(screen.getByTestId('browser-file-chooser-selection-summary')).toHaveTextContent('Selected: 1 / 8 files (1.0 KiB / 15.0 MiB)')

    fireEvent.input(screen.getByTestId('browser-file-chooser-artifact-search'), {
      target: { value: 'beta' },
    })
    fireEvent.click(await screen.findByTestId('browser-file-chooser-artifact-art-b'))
    expect(screen.queryByTestId('browser-file-chooser-artifact-art-a')).toBeNull()
    expect(screen.getByTestId('browser-file-chooser-selection-summary')).toHaveTextContent('Selected: 2 / 8 files (3.0 KiB / 15.0 MiB)')

    fireEvent.click(screen.getByTestId('browser-file-chooser-upload-artifacts'))
    await waitFor(() => expect(rpc.provideBrowserFiles).toHaveBeenCalledExactlyOnceWith('w-1', {
      tabId: 'b1',
      chooserId: 'chooser-1',
      artifactFiles: [
        { artifactId: 'art-a', revisionId: 'rev-a' },
        { artifactId: 'art-b', revisionId: 'rev-b' },
      ],
    }))
  })

  it('fetches artifacts immediately on open and debounces subsequent search input by 150 ms', async () => {
    vi.useFakeTimers()
    rpc.listArtifacts.mockResolvedValue({ artifacts: [], entries: [], nextCursor: '' })
    renderDialog()

    fireEvent.click(screen.getByRole('radio', { name: 'From Artifacts' }))
    await flush()
    expect(rpc.listArtifacts).toHaveBeenCalledTimes(1)

    const input = screen.getByTestId('browser-file-chooser-artifact-search')
    fireEvent.input(input, {
      target: { value: 's' },
    })
    await vi.advanceTimersByTimeAsync(100)
    fireEvent.input(input, {
      target: { value: 'sh' },
    })
    await vi.advanceTimersByTimeAsync(100)
    fireEvent.input(input, {
      target: { value: 'shot' },
    })
    await vi.advanceTimersByTimeAsync(149)
    expect(rpc.listArtifacts).toHaveBeenCalledTimes(1)

    await vi.advanceTimersByTimeAsync(1)
    await flush()
    expect(rpc.listArtifacts).toHaveBeenCalledTimes(2)
    expect(rpc.listArtifacts).toHaveBeenLastCalledWith(
      'w-1',
      expect.objectContaining({ query: 'shot' }),
      expect.anything(),
    )
  })

  it('gives the artifact search input and listbox accessible names', async () => {
    rpc.listArtifacts.mockResolvedValue({ artifacts: [], entries: [], nextCursor: '' })
    renderDialog()
    fireEvent.click(screen.getByRole('radio', { name: 'From Artifacts' }))
    await flush()
    expect(screen.getByRole('searchbox', { name: 'Search Worker artifacts' })).toBeInTheDocument()
    expect(screen.getByRole('listbox', { name: 'Worker artifacts' })).toBeInTheDocument()
  })

  it('hides stale artifact rows when a subsequent search fails', async () => {
    vi.useFakeTimers()
    const item = create(ArtifactSummarySchema, {
      latest: create(ArtifactRevisionViewSchema, {
        revision: create(ArtifactRevisionSchema, {
          ref: { artifactId: 'art-stale', revisionId: 'rev-1' },
          kind: ArtifactKind.IMAGE,
          fileName: 'stale.png',
          title: 'Stale',
          mediaType: 'image/png',
          sourceSize: 100n,
        }),
      }),
    })
    rpc.listArtifacts
      .mockResolvedValueOnce({
        artifacts: [item],
        entries: [],
        nextCursor: '',
      })
      .mockRejectedValueOnce(new Error('search backend down'))

    renderDialog()
    fireEvent.click(screen.getByRole('radio', { name: 'From Artifacts' }))
    await flush()
    await flush()
    expect(screen.getByTestId('browser-file-chooser-artifact-art-stale')).toBeInTheDocument()

    fireEvent.input(screen.getByTestId('browser-file-chooser-artifact-search'), {
      target: { value: 'broken' },
    })
    await vi.advanceTimersByTimeAsync(150)
    await flush()
    await flush()
    expect(screen.getByText('search backend down')).toBeInTheDocument()
    expect(screen.queryByTestId('browser-file-chooser-artifact-art-stale')).toBeNull()
  })

  it('switches between From Artifacts and From this device via the Upload source radio group', async () => {
    rpc.listArtifacts.mockResolvedValue({ artifacts: [], entries: [], nextCursor: '' })
    renderDialog()
    expect(screen.getByRole('radio', { name: 'From this device' })).toHaveAttribute('aria-checked', 'true')
    expect(screen.queryByTestId('browser-file-chooser-artifacts-pane')).toBeNull()

    fireEvent.click(screen.getByRole('radio', { name: 'From Artifacts' }))
    expect(screen.getByRole('radio', { name: 'From Artifacts' })).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByTestId('browser-file-chooser-artifacts-pane')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('radio', { name: 'From this device' }))
    expect(screen.getByRole('radio', { name: 'From this device' })).toHaveAttribute('aria-checked', 'true')
    expect(screen.queryByTestId('browser-file-chooser-artifacts-pane')).toBeNull()
  })
})
