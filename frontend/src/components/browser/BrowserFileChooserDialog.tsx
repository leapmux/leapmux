import type { Component } from 'solid-js'
import type { BrowserFileChooser } from '~/generated/proto/leapmux/v1/browser_pb'
import { createSignal, Show } from 'solid-js'
import { workerBrowser } from '~/api/workerRpc'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { BROWSER_PROVIDED_BYTES_MAX, BROWSER_PROVIDED_FILES_MAX } from '~/generated/contracts/browser-files'
import { formatErrorMessage } from '~/lib/errors'
import { formatBytes } from '~/lib/formatBytes'
import { errorText } from '~/styles/shared.css'
import * as styles from './BrowserPane.css'

export interface BrowserFileChooserDialogProps {
  workerId: string
  tabId: string
  /** The file chooser that the active page opened. */
  chooser: BrowserFileChooser
  /** The host of the page, for the title: "Upload to localhost:5173". */
  origin: string
}

/** Why the chosen files cannot go to the page; undefined when they can. */
export function refusalOfFiles(files: readonly File[], multiple: boolean): string | undefined {
  if (!multiple && files.length > 1)
    return 'The page takes one file. Choose one.'
  if (files.length > BROWSER_PROVIDED_FILES_MAX)
    return `You chose ${files.length} files. Choose at most ${BROWSER_PROVIDED_FILES_MAX} at a time.`
  // The total is not stated: a total just past the limit rounds to the same
  // number as the limit.
  const total = files.reduce((sum, file) => sum + file.size, 0)
  if (total > BROWSER_PROVIDED_BYTES_MAX)
    return `The files hold more than ${formatBytes(BROWSER_PROVIDED_BYTES_MAX)} in total. Choose at most ${formatBytes(BROWSER_PROVIDED_BYTES_MAX)} at a time.`
  return undefined
}

/** The types that the page accepts, as the `accept` attribute lists them: `image/*, .pdf`. */
function acceptedTypes(accept: string): string {
  return accept
    .split(',')
    .map(type => type.trim())
    .filter(type => type !== '')
    .join(', ')
}

/**
 * A file chooser that the page opened while the user controls the tab. The
 * Worker runs the browser headless, so the page's own chooser never shows;
 * this dialog asks the user for files from this device and sends them with
 * `ProvideBrowserFiles`. Cancel, Escape and the close button cancel the
 * chooser, as a browser's own chooser does.
 *
 * It refuses more than `BROWSER_PROVIDED_FILES_MAX` files, or more than
 * `BROWSER_PROVIDED_BYTES_MAX` in total, with a message, before it reads them.
 */
export const BrowserFileChooserDialog: Component<BrowserFileChooserDialogProps> = (props) => {
  const [busy, setBusy] = createSignal(false)
  const [refusal, setRefusal] = createSignal<string>()
  // The Worker took an answer: the chooser leaves the state with the next
  // event, and the dialog with it. Until then, nothing may answer twice.
  let answered = false
  let input!: HTMLInputElement

  const send = async (files: readonly File[]) => {
    if (answered || busy())
      return
    setBusy(true)
    setRefusal(undefined)
    try {
      const provided = await Promise.all(files.map(async file => ({
        fileName: file.name,
        data: new Uint8Array(await file.arrayBuffer()),
      })))
      await workerBrowser.provideBrowserFiles(props.workerId, {
        tabId: props.tabId,
        chooserId: props.chooser.chooserId,
        files: provided,
      })
      answered = true
    }
    catch (err) {
      setRefusal(files.length === 0
        ? `Cannot cancel the file chooser: ${formatErrorMessage(err)}`
        : `The page did not get the files: ${formatErrorMessage(err)}`)
    }
    finally {
      if (!answered)
        setBusy(false)
    }
  }

  const choose = (files: readonly File[]) => {
    if (files.length === 0)
      return
    const reason = refusalOfFiles(files, props.chooser.multiple)
    if (reason !== undefined) {
      setRefusal(reason)
      return
    }
    void send(files)
  }

  const types = () => acceptedTypes(props.chooser.accept)
  const request = () => {
    const what = props.chooser.multiple
      ? 'files'
      : 'a file'
    return types()
      ? `The page asks for ${what} (${types()}).`
      : `The page asks for ${what}.`
  }

  return (
    <ConfirmDialog
      title={props.origin
        ? `Upload to ${props.origin}`
        : 'Upload to the page'}
      confirmLabel={props.chooser.multiple
        ? 'Choose files…'
        : 'Choose a file…'}
      busy={busy()}
      data-testid="browser-file-chooser"
      confirmTestId="browser-file-chooser-choose"
      cancelTestId="browser-file-chooser-cancel"
      onConfirm={() => input.click()}
      onCancel={() => {
        void send([])
        // The dialog leaves with the chooser, when the Worker reports it gone.
        return false
      }}
    >
      <p class={styles.dialogMessage} data-testid="browser-file-chooser-request">{request()}</p>
      <input
        ref={input}
        type="file"
        hidden
        multiple={props.chooser.multiple}
        accept={props.chooser.accept}
        data-testid="browser-file-chooser-input"
        onChange={(e) => {
          const files = Array.from(e.currentTarget.files ?? [])
          // The same files chosen again must fire the next change too.
          e.currentTarget.value = ''
          choose(files)
        }}
      />
      <Show when={refusal()}>
        {message => <p class={`${errorText} ${styles.chooserError}`} role="alert" data-testid="browser-file-chooser-refusal">{message()}</p>}
      </Show>
    </ConfirmDialog>
  )
}
