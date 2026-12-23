import type { Component } from 'solid-js'
import type { BrowserDownload } from '~/generated/proto/leapmux/v1/browser_pb'
import type { FileChunks } from '~/lib/fileDownload'
import BookmarkPlus from 'lucide-solid/icons/bookmark-plus'
import Download from 'lucide-solid/icons/download'
import { createSignal, For, Show } from 'solid-js'
import { platformBridge } from '~/api/platformBridge'
import { workerBrowser } from '~/api/workerRpc'
import { DropdownMenu, DropdownMenuItemContent } from '~/components/common/DropdownMenu'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { showWarnToast } from '~/components/common/Toast'
import { usePreferences } from '~/context/PreferencesContext'
import { MAX_ARTIFACT_SOURCE_BYTES } from '~/generated/contracts/artifacts'
import { ownedBytes } from '~/lib/bytes'
import { DOWNLOAD_CHUNK_SIZE, saveStreamedFile } from '~/lib/fileDownload'
import { formatBytes } from '~/lib/formatBytes'
import * as styles from './BrowserPane.css'

export interface BrowserDownloadsMenuProps {
  workerId: string
  tabId: string
  /** The tab's downloads, oldest first, as `InspectBrowser downloads` lists them. */
  downloads: readonly BrowserDownload[]
  /** Whether the workspace is archived (disables saving to Artifacts). */
  archived?: boolean | undefined
  /** Save a completed download directly to the Worker's Artifacts Library. */
  onSaveAsArtifact?: ((download: BrowserDownload) => Promise<void>) | undefined
}

/**
 * The bytes of a completed download, read from the Worker in chunks through
 * `ReadBrowserDownload`, for `saveStreamedFile`.
 */
export async function* browserDownloadChunks(workerId: string, tabId: string, download: BrowserDownload): FileChunks {
  const totalSize = Number(download.bytes)
  let received = 0
  while (true) {
    const response = await workerBrowser.readBrowserDownload(workerId, {
      tabId,
      downloadId: download.downloadId,
      offset: BigInt(received),
      limit: DOWNLOAD_CHUNK_SIZE,
    })
    if (response.data.length > 0) {
      const chunk = ownedBytes(response.data)
      received += chunk.length
      yield {
        chunk,
        received,
        totalSize: Math.max(totalSize, received),
      }
    }
    if (response.end)
      return
    // A read that moves nothing forward would repeat forever.
    if (response.data.length === 0)
      throw new Error(`The Worker sent no bytes of ${download.fileName} after ${received} bytes, before its end.`)
  }
}

/**
 * The `⤓` menu of a Browser tab: the files that its pages downloaded on the
 * Worker. Choosing a completed one saves it on this device: as a browser
 * download on the web, or through the platform bridge into the Downloads
 * folder in LeapMux Desktop, which then shows it when the user's preference
 * says so. The pane shows the menu only while the tab has downloads.
 */
export const BrowserDownloadsMenu: Component<BrowserDownloadsMenuProps> = (props) => {
  const prefs = usePreferences()
  // The download that a save reads now; one save runs at a time.
  const [saving, setSaving] = createSignal<string>()
  const [savingArtifact, setSavingArtifact] = createSignal<string>()

  const save = (download: BrowserDownload) => {
    if (saving() !== undefined || !download.complete)
      return
    setSaving(download.downloadId)
    saveStreamedFile(browserDownloadChunks(props.workerId, props.tabId, download), download.fileName)
      .then((savedPath) => {
        if (savedPath && prefs.revealAfterDownload())
          void platformBridge.revealInFileManager(savedPath)
      })
      .catch((err: unknown) => showWarnToast(`Cannot save ${download.fileName}`, err))
      .finally(() => setSaving(undefined))
  }

  const artifactDisabledReason = (download: BrowserDownload): string | undefined => {
    if (props.archived)
      return 'Unarchive this workspace to save artifacts'
    if (!download.complete)
      return 'Wait for download to finish'
    if (download.bytes > BigInt(MAX_ARTIFACT_SOURCE_BYTES))
      return `Exceeds ${formatBytes(MAX_ARTIFACT_SOURCE_BYTES)} artifact limit`
    return undefined
  }

  const saveAsArtifact = (download: BrowserDownload) => {
    const handler = props.onSaveAsArtifact
    if (!handler || savingArtifact() !== undefined || artifactDisabledReason(download) !== undefined)
      return
    setSavingArtifact(download.downloadId)
    void handler(download)
      .catch(() => {})
      .finally(() => setSavingArtifact(undefined))
  }

  return (
    <DropdownMenu
      aria-label="Downloads"
      data-testid="browser-downloads-menu"
      trigger={triggerProps => (
        <IconButton
          icon={Download}
          size="md"
          title="Downloads"
          data-testid="browser-downloads-trigger"
          state={saving() !== undefined
            ? IconButtonState.Loading
            : IconButtonState.Enabled}
          {...triggerProps}
        />
      )}
    >
      <For each={props.downloads}>
        {download => (
          <div class={styles.downloadRow}>
            <button
              type="button"
              role="menuitem"
              class={styles.downloadPrimaryButton}
              data-testid="browser-download"
              data-download-id={download.downloadId}
              disabled={!download.complete || saving() !== undefined}
              onClick={() => save(download)}
            >
              <DropdownMenuItemContent
                label={download.fileName}
                detail={download.complete
                  ? formatBytes(download.bytes)
                  : `Downloading… ${formatBytes(download.bytes)}`}
              />
            </button>
            <Show when={props.onSaveAsArtifact}>
              <IconButton
                icon={BookmarkPlus}
                size="sm"
                title={artifactDisabledReason(download) ?? 'Save as Artifact'}
                data-testid="browser-download-save-artifact"
                data-download-id={download.downloadId}
                state={savingArtifact() === download.downloadId
                  ? IconButtonState.Loading
                  : artifactDisabledReason(download) !== undefined || savingArtifact() !== undefined
                    ? IconButtonState.Disabled
                    : IconButtonState.Enabled}
                onClick={(e) => {
                  e.stopPropagation()
                  saveAsArtifact(download)
                }}
              />
            </Show>
          </div>
        )}
      </For>
    </DropdownMenu>
  )
}
