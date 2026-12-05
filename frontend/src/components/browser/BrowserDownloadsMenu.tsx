import type { Component } from 'solid-js'
import type { BrowserDownload } from '~/generated/proto/leapmux/v1/browser_pb'
import type { FileChunks } from '~/lib/fileDownload'
import Download from 'lucide-solid/icons/download'
import { createSignal, For } from 'solid-js'
import { platformBridge } from '~/api/platformBridge'
import { workerBrowser } from '~/api/workerRpc'
import { DropdownMenu, DropdownMenuItemContent } from '~/components/common/DropdownMenu'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { showWarnToast } from '~/components/common/Toast'
import { usePreferences } from '~/context/PreferencesContext'
import { ownedBytes } from '~/lib/bytes'
import { DOWNLOAD_CHUNK_SIZE, saveStreamedFile } from '~/lib/fileDownload'
import { formatBytes } from '~/lib/formatBytes'

export interface BrowserDownloadsMenuProps {
  workerId: string
  tabId: string
  /** The tab's downloads, oldest first, as `InspectBrowser downloads` lists them. */
  downloads: readonly BrowserDownload[]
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

  const save = (download: BrowserDownload) => {
    if (saving() !== undefined || !download.complete)
      return
    setSaving(download.downloadId)
    saveStreamedFile(browserDownloadChunks(props.workerId, props.tabId, download), download.fileName)
      .then((savedPath) => {
        if (savedPath && prefs.revealAfterDownload())
          void platformBridge.revealInFileManager(savedPath)
      })
      .catch(err => showWarnToast(`Cannot save ${download.fileName}`, err))
      .finally(() => setSaving(undefined))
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
          <button
            type="button"
            role="menuitem"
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
        )}
      </For>
    </DropdownMenu>
  )
}
