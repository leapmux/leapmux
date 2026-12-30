import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Component } from 'solid-js'
import type { ArtifactSummary } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { BrowserFileChooser, ProvideBrowserFilesRequestSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import { batch, createEffect, createMemo, createSignal, For, onCleanup, Show } from 'solid-js'
import { workerBrowser } from '~/api/workerRpc'
import { catalogPageArtifacts, fetchArtifactCatalogPage } from '~/components/artifacts/artifactCatalog'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Dialog } from '~/components/common/Dialog'
import { PillGroup } from '~/components/common/PillGroup'
import { BROWSER_PROVIDED_BYTES_MAX, BROWSER_PROVIDED_FILES_MAX } from '~/generated/contracts/browser-files'
import { ArtifactListScope } from '~/generated/proto/leapmux/v1/artifact_pb'
import { joinClassNames } from '~/lib/classNames'
import { formatErrorMessage } from '~/lib/errors'
import { formatBytes } from '~/lib/formatBytes'
import { errorText } from '~/styles/shared.css'
import * as styles from './BrowserPane.css'

export interface BrowserFileChooserDialogProps {
  workerId: string
  tabId: string
  /** The file chooser that the page or its frame opened. */
  chooser: BrowserFileChooser
}

type ChooserTab = 'device' | 'artifacts'

const ARTIFACT_SEARCH_DEBOUNCE_MS = 150

/** Why a file or artifact selection cannot go to the page; undefined when it can. */
function refusalOfSelection(count: number, totalBytes: number, multiple: boolean): string | undefined {
  if (!multiple && count > 1)
    return 'The page takes one file. Choose one.'
  if (count > BROWSER_PROVIDED_FILES_MAX)
    return `You chose ${count} files. Choose at most ${BROWSER_PROVIDED_FILES_MAX} at a time.`
  // The total is not stated: a total just past the limit rounds to the same
  // number as the limit.
  if (totalBytes > BROWSER_PROVIDED_BYTES_MAX)
    return `The files hold more than ${formatBytes(BROWSER_PROVIDED_BYTES_MAX)} in total. Choose at most ${formatBytes(BROWSER_PROVIDED_BYTES_MAX)} at a time.`
  return undefined
}

/** Why the chosen files cannot go to the page; undefined when they can. */
export function refusalOfFiles(files: readonly File[], multiple: boolean): string | undefined {
  const total = files.reduce((sum, file) => sum + file.size, 0)
  return refusalOfSelection(files.length, total, multiple)
}

/** Why the selected artifacts cannot go to the page; undefined when they can. */
export function refusalOfArtifacts(items: readonly ArtifactSummary[], multiple: boolean): string | undefined {
  const total = items.reduce((sum, item) => sum + Number(item.latest?.revision?.sourceSize ?? 0n), 0)
  return refusalOfSelection(items.length, total, multiple)
}

/** Whether an artifact's media type or file name matches an HTML `accept` filter. */
export function artifactMatchesAccept(mediaType: string, fileName: string, accept: string): boolean {
  const tokens = accept
    .split(',')
    .map(t => t.trim().toLowerCase())
    .filter(t => t !== '')
  if (tokens.length === 0)
    return false
  const mime = mediaType.split(';')[0]?.trim().toLowerCase() ?? ''
  const lowerName = fileName.trim().toLowerCase()
  for (const token of tokens) {
    if (token === '*/*')
      return true
    if (token.startsWith('.')) {
      if (lowerName.endsWith(token))
        return true
      continue
    }
    if (token.endsWith('/*')) {
      const prefix = token.slice(0, -1)
      if (mime.startsWith(prefix))
        return true
      continue
    }
    if (mime !== '' && mime === token)
      return true
  }
  return false
}

/** The types that the page accepts, as the `accept` attribute lists them: `image/*, .pdf`. */
function acceptedTypes(accept: string): string {
  return accept
    .split(',')
    .map(type => type.trim())
    .filter(type => type !== '')
    .join(', ')
}

function artifactKey(summary: ArtifactSummary): string {
  const ref = summary.latest?.revision?.ref
  return `${ref?.artifactId ?? ''}:${ref?.revisionId ?? ''}`
}

/**
 * A file chooser that the page opened while the user controls the tab. The
 * Worker runs the browser headless, so the page's own chooser never shows;
 * this dialog lets the user attach files from this device or directly from
 * Worker-local Artifacts via `ProvideBrowserFiles`. Cancel, Escape and the
 * close button cancel the chooser, as a browser's own chooser does.
 *
 * It refuses more than `BROWSER_PROVIDED_FILES_MAX` files, or more than
 * `BROWSER_PROVIDED_BYTES_MAX` in total, with a message, before sending.
 */
export const BrowserFileChooserDialog: Component<BrowserFileChooserDialogProps> = (props) => {
  const [activeTab, setActiveTab] = createSignal<ChooserTab>('device')
  const [busy, setBusy] = createSignal(false)
  const [refusal, setRefusal] = createSignal<string>()
  const [search, setSearch] = createSignal('')
  const [debouncedSearch, setDebouncedSearch] = createSignal('')
  const [artifacts, setArtifacts] = createSignal<ArtifactSummary[]>([])
  const [loadingArtifacts, setLoadingArtifacts] = createSignal(false)
  const [artifactLoadError, setArtifactLoadError] = createSignal<string>()
  const [selectedByKey, setSelectedByKey] = createSignal<ReadonlyMap<string, ArtifactSummary>>(new Map())

  // The Worker took an answer: the chooser leaves the state with the next
  // event, and the dialog with it. Until then, nothing may answer twice.
  let answered = false
  let input!: HTMLInputElement

  createEffect(() => {
    const trimmed = search().trim()
    if (!trimmed) {
      setDebouncedSearch('')
      return
    }
    const timer = globalThis.setTimeout(setDebouncedSearch, ARTIFACT_SEARCH_DEBOUNCE_MS, trimmed)
    onCleanup(() => globalThis.clearTimeout(timer))
  })

  createEffect(() => {
    if (activeTab() !== 'artifacts')
      return
    const workerId = props.workerId
    const q = debouncedSearch()
    if (!workerId)
      return
    const controller = new AbortController()
    onCleanup(() => controller.abort())
    batch(() => {
      setLoadingArtifacts(true)
      setArtifactLoadError(undefined)
      setArtifacts([])
    })
    void (async () => {
      try {
        const page = await fetchArtifactCatalogPage(
          workerId,
          {
            scope: ArtifactListScope.ALL,
            ...(q
              ? { query: q }
              : {}),
            limit: 50,
          },
          { signal: controller.signal },
        )
        if (!controller.signal.aborted) {
          batch(() => {
            setArtifacts(catalogPageArtifacts(page))
            setLoadingArtifacts(false)
          })
        }
      }
      catch (err) {
        if (!controller.signal.aborted) {
          batch(() => {
            setArtifacts([])
            setArtifactLoadError(formatErrorMessage(err))
            setLoadingArtifacts(false)
          })
        }
      }
    })()
  })

  const selectedArtifacts = createMemo(() => [
    ...selectedByKey().values(),
  ])
  const selectedArtifactBytes = createMemo(() =>
    selectedArtifacts().reduce((sum, item) => sum + Number(item.latest?.revision?.sourceSize ?? 0n), 0),
  )
  const maxArtifactFiles = () => (props.chooser.multiple
    ? BROWSER_PROVIDED_FILES_MAX
    : 1)

  type ProvideFilesPayload = Pick<MessageInitShape<typeof ProvideBrowserFilesRequestSchema>, 'files' | 'artifactFiles'>

  const submitChooser = async (buildPayload: () => Promise<ProvideFilesPayload>, errorPrefix: string) => {
    if (answered || busy())
      return
    setBusy(true)
    setRefusal(undefined)
    try {
      const payload = await buildPayload()
      await workerBrowser.provideBrowserFiles(props.workerId, {
        tabId: props.tabId,
        chooserId: props.chooser.chooserId,
        ...payload,
      })
      answered = true
    }
    catch (err) {
      setRefusal(`${errorPrefix}: ${formatErrorMessage(err)}`)
    }
    finally {
      if (!answered)
        setBusy(false)
    }
  }

  const cancelChooser = () => submitChooser(
    async () => ({ files: [] }),
    'Cannot cancel the file chooser',
  )

  const sendDeviceFiles = (files: readonly File[]) => submitChooser(
    async () => ({
      files: await Promise.all(files.map(async file => ({
        fileName: file.name,
        data: new Uint8Array(await file.arrayBuffer()),
      }))),
    }),
    'The page did not get the files',
  )

  const sendSelectedArtifacts = () => {
    const chosen = selectedArtifacts()
    if (chosen.length === 0)
      return Promise.resolve()
    const reason = refusalOfArtifacts(chosen, props.chooser.multiple)
    if (reason !== undefined) {
      setRefusal(reason)
      return Promise.resolve()
    }
    return submitChooser(
      async () => ({
        artifactFiles: chosen
          .map(item => item.latest?.revision?.ref)
          .filter((ref): ref is NonNullable<typeof ref> => Boolean(ref?.artifactId && ref.revisionId))
          .map(ref => ({
            artifactId: ref.artifactId,
            revisionId: ref.revisionId,
          })),
      }),
      'The page did not get the files',
    )
  }

  const choose = (files: readonly File[]) => {
    if (files.length === 0)
      return
    const reason = refusalOfFiles(files, props.chooser.multiple)
    if (reason !== undefined) {
      setRefusal(reason)
      return
    }
    void sendDeviceFiles(files)
  }

  const toggleArtifact = (summary: ArtifactSummary) => {
    if (busy() || answered)
      return
    const key = artifactKey(summary)
    setRefusal(undefined)
    setSelectedByKey((prev) => {
      if (!props.chooser.multiple) {
        return prev.has(key)
          ? new Map<string, ArtifactSummary>()
          : new Map<string, ArtifactSummary>([
              [key, summary],
            ])
      }
      const next = new Map(prev)
      if (next.has(key))
        next.delete(key)
      else
        next.set(key, summary)
      return next
    })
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
    <Dialog
      title={props.chooser.origin
        ? `Upload to ${props.chooser.origin}`
        : 'Upload to the Page'}
      busy={busy()}
      data-testid="browser-file-chooser"
      onClose={() => {
        void cancelChooser()
        // The dialog leaves with the chooser, when the Worker reports it gone.
        return false
      }}
    >
      <section>
        <p class={styles.dialogMessage} data-testid="browser-file-chooser-request">{request()}</p>
        <div class={styles.chooserSourceSwitcher}>
          <PillGroup<ChooserTab>
            label="Upload source"
            small
            disabled={busy()}
            selectedKey={activeTab()}
            options={[
              { key: 'device', label: 'From this device' },
              { key: 'artifacts', label: 'From Artifacts' },
            ]}
            onSelect={(tab) => {
              setRefusal(undefined)
              setActiveTab(tab)
            }}
          />
        </div>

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

        <Show when={activeTab() === 'artifacts'}>
          <div class={styles.chooserArtifactPane} data-testid="browser-file-chooser-artifacts-pane">
            <input
              type="search"
              class={styles.chooserSearchInput}
              aria-label="Search Worker artifacts"
              placeholder="Search Worker artifacts…"
              value={search()}
              data-testid="browser-file-chooser-artifact-search"
              onInput={e => setSearch(e.currentTarget.value)}
            />
            <div class={styles.chooserArtifactList} role="listbox" aria-label="Worker artifacts" aria-multiselectable={props.chooser.multiple}>
              <Show when={loadingArtifacts()}>
                <div class={styles.chooserEmpty}>Loading artifacts…</div>
              </Show>
              <Show when={!loadingArtifacts() && artifactLoadError()}>
                {msg => <div class={`${errorText} ${styles.chooserEmpty}`}>{msg()}</div>}
              </Show>
              <Show when={!loadingArtifacts() && !artifactLoadError() && artifacts().length === 0}>
                <div class={styles.chooserEmpty}>No artifacts found on this Worker.</div>
              </Show>
              <Show when={!loadingArtifacts() && !artifactLoadError()}>
                <For each={artifacts()}>
                  {(item) => {
                    const rev = () => item.latest?.revision
                    const key = () => artifactKey(item)
                    const selected = () => selectedByKey().has(key())
                    const matches = () => artifactMatchesAccept(rev()?.mediaType ?? '', rev()?.fileName ?? '', props.chooser.accept)
                    const label = () => rev()?.fileName || rev()?.title || rev()?.ref?.artifactId || 'Artifact'
                    const sizeText = () => formatBytes(Number(rev()?.sourceSize ?? 0n))
                    return (
                      <button
                        type="button"
                        role="option"
                        aria-selected={selected()}
                        class={joinClassNames(styles.chooserArtifactRow, selected() && styles.chooserArtifactRowSelected)}
                        data-testid={`browser-file-chooser-artifact-${rev()?.ref?.artifactId ?? ''}`}
                        disabled={busy()}
                        onClick={() => toggleArtifact(item)}
                      >
                        <span class={styles.chooserArtifactMeta}>
                          <span class={styles.chooserArtifactTitle}>{label()}</span>
                          <span class={styles.chooserArtifactSub}>
                            {`${rev()?.title && rev()?.fileName
                              ? `${rev()?.title} · `
                              : ''}${sizeText()}`}
                          </span>
                        </span>
                        <Show when={matches()}>
                          <span class="badge compact" data-variant="secondary" data-testid="browser-file-chooser-match-badge">Matches</span>
                        </Show>
                      </button>
                    )
                  }}
                </For>
              </Show>
            </div>
            <p class={styles.chooserSelectionSummary} aria-live="polite" data-testid="browser-file-chooser-selection-summary">
              {`Selected: ${selectedArtifacts().length} / ${maxArtifactFiles()} ${maxArtifactFiles() === 1
                ? 'file'
                : 'files'} (${formatBytes(selectedArtifactBytes())} / ${formatBytes(BROWSER_PROVIDED_BYTES_MAX)})`}
            </p>
          </div>
        </Show>

        <Show when={refusal()}>
          {message => <p class={`${errorText} ${styles.chooserError}`} role="alert" data-testid="browser-file-chooser-refusal">{message()}</p>}
        </Show>
      </section>
      <footer class={actionsFooter}>
        <button
          type="button"
          class="outline"
          data-testid="browser-file-chooser-cancel"
          disabled={busy()}
          onClick={() => void cancelChooser()}
        >
          Cancel
        </button>
        <Show
          when={activeTab() === 'artifacts'}
          fallback={(
            <button
              type="button"
              data-testid="browser-file-chooser-choose"
              disabled={busy()}
              onClick={() => input.click()}
            >
              {props.chooser.multiple
                ? 'Choose Files…'
                : 'Choose a File…'}
            </button>
          )}
        >
          <button
            type="button"
            data-testid="browser-file-chooser-upload-artifacts"
            disabled={busy() || selectedArtifacts().length === 0}
            onClick={() => void sendSelectedArtifacts()}
          >
            {selectedArtifacts().length > 1
              ? `Upload ${selectedArtifacts().length} Artifacts`
              : 'Upload Artifact'}
          </button>
        </Show>
      </footer>
    </Dialog>
  )
}
