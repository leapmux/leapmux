import type { MessageInitShape } from '@bufbuild/protobuf'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { BROWSER_PROVIDED_BYTES_MAX, BROWSER_PROVIDED_FILES_MAX } from '~/generated/contracts/browser-files'
import { BrowserFileChooserSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import { motion } from '~/styles/tokens'
import { flush } from '~/test-support/async'

const rpc = vi.hoisted(() => ({
  provideBrowserFiles: vi.fn(),
}))

vi.mock('~/api/workerRpc', () => ({
  workerBrowser: {
    provideBrowserFiles: rpc.provideBrowserFiles,
  },
}))

const { BrowserFileChooserDialog, refusalOfFiles } = await import('./BrowserFileChooserDialog')

beforeEach(() => {
  rpc.provideBrowserFiles.mockResolvedValue({})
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
      .toBe('The files hold more than 15.0 MB in total. Choose at most 15.0 MB at a time.')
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
    expect(screen.getByTestId('browser-file-chooser-choose')).toHaveTextContent('Choose files…')
    const input = screen.getByTestId('browser-file-chooser-input') as HTMLInputElement
    expect(input.multiple).toBe(true)
    expect(input.accept).toBe('image/*,.pdf')
  })

  it('asks for a file, with no types, for a chooser that takes one of any type', () => {
    renderDialog({ multiple: false, accept: '' }, '')
    expect(screen.getByTestId('browser-file-chooser')).toHaveTextContent('Upload to the page')
    expect(screen.getByTestId('browser-file-chooser-request')).toHaveTextContent('The page asks for a file.')
    expect(screen.getByTestId('browser-file-chooser-choose')).toHaveTextContent('Choose a file…')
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
    expect(await screen.findByTestId('browser-file-chooser-refusal')).toHaveTextContent('The files hold more than 15.0 MB in total. Choose at most 15.0 MB at a time.')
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
})
