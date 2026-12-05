import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Component, JSX } from 'solid-js'
import type { ActOnBrowserRequestSchema, BrowserState } from '~/generated/proto/leapmux/v1/browser_pb'
import AppWindow from 'lucide-solid/icons/app-window'
import ArrowLeft from 'lucide-solid/icons/arrow-left'
import ArrowRight from 'lucide-solid/icons/arrow-right'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import Circle from 'lucide-solid/icons/circle'
import Crosshair from 'lucide-solid/icons/crosshair'
import Ellipsis from 'lucide-solid/icons/ellipsis'
import ExternalLink from 'lucide-solid/icons/external-link'
import Monitor from 'lucide-solid/icons/monitor'
import RotateCcwClock from 'lucide-solid/icons/rotate-ccw-clock'
import RotateCw from 'lucide-solid/icons/rotate-cw'
import X from 'lucide-solid/icons/x'
import { createEffect, createSignal, For, on, Show } from 'solid-js'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { Tooltip } from '~/components/common/Tooltip'
import { BrowserHistoryStep, BrowserPageOperation } from '~/generated/proto/leapmux/v1/browser_pb'
import { shortcutHint } from '~/lib/shortcuts/display'
import * as styles from './BrowserPane.css'

/** The `action` of an `ActOnBrowserRequest`: what the toolbar asks the page to do. */
export type BrowserAction = NonNullable<MessageInitShape<typeof ActOnBrowserRequestSchema>['action']>

/** A fixed page viewport that the viewport menu offers, in CSS px. */
export interface ViewportPreset {
  width: number
  height: number
}

/** The fixed sizes of the viewport menu: two desktops and a phone. */
export const VIEWPORT_PRESETS: readonly ViewportPreset[] = [
  { width: 1280, height: 800 },
  { width: 1440, height: 900 },
  { width: 390, height: 844 },
]

/** Whether `host` names this machine or the local network, which a dev server serves over plain http. */
function isLocalHost(host: string): boolean {
  const name = host.replace(/:\d+$/, '').toLowerCase()
  return name === 'localhost'
    || name.endsWith('.localhost')
    || name.startsWith('[')
    || /^\d{1,3}(?:\.\d{1,3}){3}$/.test(name)
    || !name.includes('.')
}

/** Whether `raw` parses as a URL. */
function parses(raw: string): boolean {
  try {
    void new URL(raw)
    return true
  }
  catch {
    return false
  }
}

/**
 * The URL that the URL field's text asks for, or null when the text names
 * none.
 *
 * - A port alone, such as `5173`, opens `http://localhost:5173`: the dev server
 *   of an agent on the same Worker. A number out of the port range names
 *   nothing, whatever its length: a URL parser would read `123456` as the IPv4
 *   address 0.1.226.64.
 * - A URL with a scheme, and `about:blank`, stay as they are; the Worker
 *   refuses every scheme but http and https.
 * - A host, with a port or a path, gets `http://` when it names this machine
 *   or a local network (`localhost:5173/x`, `192.168.1.5`, `devbox`), and
 *   `https://` otherwise (`example.com`).
 */
export function browserUrlFromInput(text: string): string | null {
  const trimmed = text.trim()
  if (!trimmed || /\s/.test(trimmed))
    return null
  if (/^\d+$/.test(trimmed)) {
    const port = Number(trimmed)
    return port >= 1 && port <= 65535
      ? `http://localhost:${port}`
      : null
  }
  if (trimmed.toLowerCase() === 'about:blank')
    return 'about:blank'
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(trimmed)) {
    return parses(trimmed)
      ? trimmed
      : null
  }
  const host = trimmed.split(/[/?#]/, 1)[0] ?? ''
  const url = `${isLocalHost(host)
    ? 'http'
    : 'https'}://${trimmed}`
  return parses(url)
    ? url
    : null
}

export interface BrowserToolbarProps {
  /** The tab's state; absent before the stream answers. */
  state: BrowserState | undefined
  /**
   * The page controls are unusable: an agent controls the tab, or the
   * workspace is archived. The banner below the toolbar says which.
   */
  disabled: boolean
  /** Whether the viewport follows the pane (Fit to pane), rather than a fixed size. */
  fitToPane: boolean
  onAct: (action: BrowserAction) => void
  /** Choose Fit to pane: the viewport then follows the pane's size. */
  onFitToPane: () => void
  onCopyUrl: () => void
  /** Open the stream again, which also starts a stopped browser. */
  onReloadSession: () => void
  /** The element picker runs: Select element shows pressed. */
  pickerActive: boolean
  /**
   * Select element can start. It stays usable while an agent controls the
   * tab, because the picker takes control for the user; the browser must be
   * ready, and the workspace not archived.
   */
  pickerEnabled: boolean
  /** Select element: start the picker, or stop it while it runs. */
  onTogglePicker: () => void
  /** The To: menu, after Select element; the pane builds it. */
  bindMenu?: JSX.Element
  /** The activity drawer is open: Activity shows pressed. */
  activityOpen: boolean
  /** Activity: open the activity drawer, or close it. */
  onToggleActivity: () => void
  /**
   * Record can act. It stays usable while an agent controls the tab, because
   * a user may record an agent's work; the browser must be ready, and the
   * workspace not archived. The state's `recording_id` says whether it starts
   * or stops a recording.
   */
  recordEnabled: boolean
  /** Record: start a recording, or stop the one in progress. */
  onToggleRecording: () => void
  /**
   * Open in window can act. It stays usable while an agent controls the tab,
   * because the user watches the agent in the window. The workspace must not
   * be archived; a hidden window shows only on a ready browser, and a shown
   * window hides at any time. The toolbar shows the button only when the
   * state's `window_supported` is set, and the state's `window_shown` says
   * whether it shows or hides the window.
   */
  windowEnabled: boolean
  /** Open in window: show the window of the active page, or hide the shown window. */
  onToggleWindow: () => void
  /** The Downloads menu, which the pane builds while the tab has downloads. */
  downloadsMenu?: JSX.Element
  /**
   * Allow raw CDP can change: the stream stated the tab, and the workspace is
   * not archived. It stays usable while an agent controls the tab, because
   * that is when an agent's CDP client may attach.
   */
  rawCdpEnabled: boolean
  /** Allow or forbid raw CDP for the tab. */
  onSetRawCdp: (allowed: boolean) => void
  /**
   * Open the active page in the system's browser. Absent in the web client,
   * which hides the item: a page on localhost there would mean the client's
   * own machine, not the Worker's.
   */
  onOpenInSystemBrowser?: (() => void) | undefined
}

/** Whether a page's URL is one that a system browser opens: http or https. */
function opensInSystemBrowser(url: string | undefined): boolean {
  return url?.startsWith('http://') === true || url?.startsWith('https://') === true
}

/**
 * The toolbar of a Browser tab: back, forward, reload or stop, the URL field,
 * Open in window (`⧉`, on a Worker whose browser has windows), the page menu,
 * the viewport menu, Select element (`⌖`), the `To:` menu, Activity (`⟲`),
 * Record (`●`), Downloads (`⤓`, while the tab has downloads), and the `⋯`
 * menu.
 *
 * Every page control is disabled while an agent controls the tab: the Worker
 * refuses a user's action then, and an enabled control that always fails
 * would only say so after the click. The `⋯` items stay usable: most act on
 * this client alone, and Allow raw CDP is the user's at any time. Select
 * element and the `To:` menu stay usable too: the picker takes control for the
 * user, and the user may bind the tab at any time. So do Activity, Record and
 * Downloads, which read the tab or record it without acting on the page, and
 * Open in window, which changes no page.
 */
export const BrowserToolbar: Component<BrowserToolbarProps> = (props) => {
  const activePage = () => {
    const state = props.state
    return state?.pages.find(page => page.pageId === state.activePageId)
  }
  const disabled = () => props.disabled || props.state === undefined
  const buttonState = (usable: boolean) => disabled() || !usable
    ? IconButtonState.Disabled
    : IconButtonState.Enabled

  // The field shows the page's URL until the user edits it, and again after
  // the page navigates. A navigation keeps an edit that the user is still
  // typing, as the address bar of every browser does: a new tab reports
  // about:blank just after it opens, and a page can redirect at any time,
  // and either would otherwise erase what the user typed.
  let field!: HTMLInputElement
  const [draft, setDraft] = createSignal<string>()
  const [invalid, setInvalid] = createSignal(false)
  createEffect(on(() => activePage()?.url, () => {
    if (draft() !== undefined && field.ownerDocument.activeElement === field)
      return
    setDraft(undefined)
    setInvalid(false)
  }))
  const fieldValue = () => draft() ?? (activePage()?.url === 'about:blank'
    ? ''
    : activePage()?.url ?? '')

  const submit = (e: SubmitEvent) => {
    e.preventDefault()
    const url = browserUrlFromInput(fieldValue())
    if (url === null) {
      setInvalid(true)
      return
    }
    setInvalid(false)
    setDraft(undefined)
    props.onAct({ case: 'navigateUrl', value: url })
  }

  const viewportMatches = (preset: ViewportPreset) => {
    const viewport = props.state?.viewport
    return !props.fitToPane && viewport?.width === preset.width && viewport.height === preset.height
  }

  const pageCount = () => props.state?.pages.length ?? 0

  /** A recording of the tab is in progress. */
  const recording = () => (props.state?.recordingId ?? '') !== ''

  /** The window of the active page is shown. */
  const windowShown = () => props.state?.windowShown === true

  return (
    <div class={styles.toolbar} data-testid="browser-toolbar">
      <IconButton
        icon={ArrowLeft}
        size="md"
        title="Back"
        data-testid="browser-back"
        state={buttonState(activePage()?.canGoBack ?? false)}
        onClick={() => props.onAct({ case: 'history', value: BrowserHistoryStep.BACK })}
      />
      <IconButton
        icon={ArrowRight}
        size="md"
        title="Forward"
        data-testid="browser-forward"
        state={buttonState(activePage()?.canGoForward ?? false)}
        onClick={() => props.onAct({ case: 'history', value: BrowserHistoryStep.FORWARD })}
      />
      {/* One button that reloads, and stops a page that is loading, as every
          browser's does. */}
      <IconButton
        icon={activePage()?.loading
          ? X
          : RotateCw}
        size="md"
        title={activePage()?.loading
          ? 'Stop'
          : 'Reload'}
        data-testid="browser-reload"
        state={buttonState(activePage() !== undefined)}
        onClick={() => props.onAct({
          case: 'history',
          value: activePage()?.loading
            ? BrowserHistoryStep.STOP
            : BrowserHistoryStep.RELOAD,
        })}
      />
      <form class={styles.urlForm} onSubmit={submit}>
        <input
          ref={field}
          class={styles.urlInput}
          type="text"
          inputMode="url"
          autocomplete="off"
          spellcheck={false}
          aria-label="Address"
          aria-invalid={invalid()}
          placeholder="Enter a URL, a host, or a port"
          data-testid="browser-url"
          disabled={disabled()}
          value={fieldValue()}
          onInput={(e) => {
            setDraft(e.currentTarget.value)
            setInvalid(false)
          }}
        />
      </form>
      <Show when={props.state?.windowSupported}>
        <IconButton
          icon={AppWindow}
          size="md"
          title={windowShown()
            ? 'Hide window'
            : 'Open in window'}
          data-testid="browser-window"
          aria-pressed={windowShown()}
          state={!props.windowEnabled
            ? IconButtonState.Disabled
            : windowShown()
              ? IconButtonState.Active
              : IconButtonState.Enabled}
          onClick={() => props.onToggleWindow()}
        />
      </Show>
      <DropdownMenu
        aria-label="Pages"
        data-testid="browser-page-menu"
        trigger={triggerProps => (
          <Tooltip text="Pages">
            <button
              type="button"
              class={`ghost ${styles.menuTrigger}`}
              data-testid="browser-page-menu-trigger"
              disabled={disabled()}
              {...triggerProps}
            >
              {props.state?.activePageId || 'p1'}
              <Icon icon={ChevronDown} size="xs" />
            </button>
          </Tooltip>
        )}
      >
        <For each={props.state?.pages ?? []}>
          {page => (
            <DropdownMenuCheckableItem
              kind="radio"
              label={page.title || page.url || page.pageId}
              checked={page.pageId === props.state?.activePageId}
              detail={() => page.pageId}
              revealClippedLabel
              data-testid={`browser-page-${page.pageId}`}
              onSelect={() => props.onAct({
                case: 'page',
                value: { operation: BrowserPageOperation.SELECT, pageId: page.pageId },
              })}
            />
          )}
        </For>
        <hr />
        <button
          type="button"
          role="menuitem"
          data-testid="browser-new-page"
          onClick={() => props.onAct({
            case: 'page',
            value: { operation: BrowserPageOperation.NEW },
          })}
        >
          New page
        </button>
        {/* The last page is the tab itself; closing the tab closes it. */}
        <button
          type="button"
          role="menuitem"
          data-testid="browser-close-page"
          disabled={pageCount() <= 1}
          onClick={() => props.onAct({
            case: 'page',
            value: { operation: BrowserPageOperation.CLOSE, pageId: props.state?.activePageId ?? '' },
          })}
        >
          Close page
        </button>
      </DropdownMenu>
      <DropdownMenu
        aria-label="Viewport size"
        data-testid="browser-viewport-menu"
        trigger={triggerProps => (
          <Tooltip text="Viewport size" ariaLabel>
            <button
              type="button"
              class={`ghost ${styles.menuTrigger}`}
              data-testid="browser-viewport-menu-trigger"
              disabled={disabled()}
              {...triggerProps}
            >
              <Icon icon={Monitor} size="sm" />
              <Icon icon={ChevronDown} size="xs" />
            </button>
          </Tooltip>
        )}
      >
        <DropdownMenuCheckableItem
          kind="radio"
          label="Fit to pane"
          checked={props.fitToPane}
          data-testid="browser-viewport-fit"
          onSelect={() => props.onFitToPane()}
        />
        <For each={VIEWPORT_PRESETS}>
          {preset => (
            <DropdownMenuCheckableItem
              kind="radio"
              label={`${preset.width} × ${preset.height}`}
              checked={viewportMatches(preset)}
              data-testid={`browser-viewport-${preset.width}x${preset.height}`}
              onSelect={() => props.onAct({
                case: 'viewport',
                value: { width: preset.width, height: preset.height },
              })}
            />
          )}
        </For>
      </DropdownMenu>
      <IconButton
        icon={Crosshair}
        size="md"
        title={shortcutHint('Select element', 'browser.selectElement')}
        data-testid="browser-pick"
        aria-pressed={props.pickerActive}
        state={props.pickerActive
          ? IconButtonState.Active
          : props.pickerEnabled
            ? IconButtonState.Enabled
            : IconButtonState.Disabled}
        onClick={() => props.onTogglePicker()}
      />
      {props.bindMenu}
      <IconButton
        icon={RotateCcwClock}
        size="md"
        title="Activity"
        data-testid="browser-activity-toggle"
        aria-pressed={props.activityOpen}
        state={props.activityOpen
          ? IconButtonState.Active
          : props.state === undefined
            ? IconButtonState.Disabled
            : IconButtonState.Enabled}
        onClick={() => props.onToggleActivity()}
      />
      <IconButton
        icon={Circle}
        size="md"
        title={recording()
          ? 'Stop recording'
          : 'Record'}
        data-testid="browser-record"
        aria-pressed={recording()}
        class={recording()
          ? styles.recordingActive
          : ''}
        state={!props.recordEnabled
          ? IconButtonState.Disabled
          : recording()
            ? IconButtonState.Active
            : IconButtonState.Enabled}
        onClick={() => props.onToggleRecording()}
      />
      {props.downloadsMenu}
      <DropdownMenu
        aria-label="More"
        data-testid="browser-more-menu"
        trigger={triggerProps => (
          <IconButton icon={Ellipsis} size="md" title="More" data-testid="browser-more-menu-trigger" {...triggerProps} />
        )}
      >
        <button
          type="button"
          role="menuitem"
          data-testid="browser-copy-url"
          disabled={!activePage()?.url}
          onClick={() => props.onCopyUrl()}
        >
          Copy URL
        </button>
        <button
          type="button"
          role="menuitem"
          data-testid="browser-reload-session"
          onClick={() => props.onReloadSession()}
        >
          Reload session
        </button>
        <Show when={props.onOpenInSystemBrowser}>
          {open => (
            <button
              type="button"
              role="menuitem"
              data-testid="browser-open-in-system-browser"
              disabled={!opensInSystemBrowser(activePage()?.url)}
              onClick={() => open()()}
            >
              <Icon icon={ExternalLink} size="sm" />
              Open in system browser
            </button>
          )}
        </Show>
        <DropdownMenuCheckableItem
          kind="checkbox"
          label="Allow raw CDP"
          checked={props.state?.rawCdpAllowed === true}
          disabled={!props.rawCdpEnabled}
          data-testid="browser-allow-raw-cdp"
          onSelect={() => props.onSetRawCdp(props.state?.rawCdpAllowed !== true)}
        />
      </DropdownMenu>
    </div>
  )
}
