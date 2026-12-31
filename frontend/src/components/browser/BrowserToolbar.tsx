import type { MessageInitShape } from '@bufbuild/protobuf'
import type { LucideIcon } from 'lucide-solid'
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
import { createEffect, createMemo, createSignal, For, on, Show } from 'solid-js'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { Tooltip } from '~/components/common/Tooltip'
import { BrowserHistoryStep, BrowserPageOperation } from '~/generated/proto/leapmux/v1/browser_pb'
import { useIsMobileLayout } from '~/hooks/useIsMobileLayout'
import { shortcutHint } from '~/lib/shortcuts/display'
import * as styles from './BrowserPane.css'
import { browserUrlFromInput } from './browserUrl'

/** The last screenshot artifact family saved from this Browser tab, for 1-click v(N+1). */
export interface LastScreenshotFamily {
  artifactId: string
  revisionId: string
  ordinal: bigint
  title: string
  fullPage: boolean
}

/** Artifact-capture state and handlers exposed in the More (⋯) menu. */
export interface BrowserArtifactCaptureActions {
  /** Whether Save-to-Artifacts actions in More (⋯) can run (ready, non-archived, not busy). */
  canSave: boolean
  /** Prior screenshot family for 1-click "Save as v(N+1)" in More (⋯). */
  lastScreenshotFamily?: LastScreenshotFamily | undefined
  /** Save a viewport (`fullPage=false`) or full-page (`fullPage=true`) screenshot as an artifact. */
  onSaveScreenshot?: ((fullPage: boolean) => void) | undefined
  /** Save the next revision of `lastScreenshotFamily`. */
  onSaveNextScreenshotVersion?: (() => void) | undefined
  /** Open the revision picker to attach a screenshot as a new version of an existing IMAGE artifact. */
  onAddScreenshotAsVersion?: (() => void) | undefined
  /** Whether responsive viewport matrix capture can run (user controls, ready, non-archived, not busy). */
  canSaveViewportMatrix?: boolean | undefined
  /** Save a responsive viewport matrix report artifact. */
  onSaveViewportMatrix?: (() => void) | undefined
  /** Save a diagnostic snapshot report artifact (screenshot + console + network + activity). */
  onSaveDiagnosticReport?: (() => void) | undefined
}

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

export interface BrowserToolbarProps {
  /** The tab's state; absent before the stream answers. */
  state: BrowserState | undefined
  profileName?: string | undefined
  /**
   * The page controls are unusable: an agent controls the tab, or the
   * workspace is archived. The banner below the toolbar says which.
   */
  disabled: boolean
  /** Whether the viewport follows the pane (Fit to Pane), rather than a fixed size. */
  fitToPane: boolean
  onAct: (action: BrowserAction) => void
  /** Choose Fit to Pane: the viewport then follows the pane's size. */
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
  /** The To: menu, after Select Element; the pane builds it. */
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
   * Open the active page in the system's browser. Absent in the web client,
   * which hides the item: a page on localhost there would mean the client's
   * own machine, not the Worker's.
   */
  onOpenInSystemBrowser?: (() => void) | undefined
  /** True when the tab runs in hermetic offline artifact preview mode. */
  offline?: boolean | undefined
  /** Save-to-Artifacts actions and availability shown in the More (⋯) menu. */
  artifactCapture?: BrowserArtifactCaptureActions | undefined
}

/** Whether a page's URL is one that a system browser opens: http or https. */
function opensInSystemBrowser(url: string | undefined): boolean {
  return url?.startsWith('http://') === true || url?.startsWith('https://') === true
}

/**
 * The toolbar of a Browser tab: back, forward, reload or stop, the URL field,
 * Open in window (`⧉`, on a Worker whose browser has windows), the page menu,
 * the viewport menu, Select Element (`⌖`), the `To:` menu, Activity (`⟲`),
 * Record (`●`), Downloads (`⤓`, while the tab has downloads), and the `⋯`
 * menu.
 *
 * Every page control is disabled while an agent controls the tab: the Worker
 * refuses a user's action then, and an enabled control that always fails
 * would only say so after the click. The `⋯` items stay usable: most act on
 * this client alone. Select
 * element and the `To:` menu stay usable too: the picker takes control for the
 * user, and the user may bind the tab at any time. So do Activity, Record and
 * Downloads, which read the tab or record it without acting on the page, and
 * Open in window, which changes no page.
 */
export const BrowserToolbar: Component<BrowserToolbarProps> = (props) => {
  const isMobile = useIsMobileLayout()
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
  const pageIds = createMemo<readonly string[]>(
    () => (props.state?.pages ?? []).map(page => page.pageId),
    [],
    {
      equals: (a, b) => a.length === b.length && a.every((id, i) => id === b[i]),
    },
  )
  const pagesById = createMemo(() => new Map((props.state?.pages ?? []).map(page => [page.pageId, page])))

  /** A recording of the tab is in progress. */
  const recording = () => (props.state?.recordingId ?? '') !== ''

  /** The window of the active page is shown. */
  const windowShown = () => props.state?.windowShown === true

  interface SecondaryToolbarAction {
    key: 'window' | 'pick' | 'activity' | 'record'
    testId: string
    icon: LucideIcon
    visible?: () => boolean
    active: () => boolean
    disabled: () => boolean
    desktopTitle: () => string
    mobileLabel: () => string
    desktopClass?: () => string
    onClick: () => void
  }

  const windowAction: SecondaryToolbarAction = {
    key: 'window',
    testId: 'browser-window',
    icon: AppWindow,
    visible: () => Boolean(props.state?.windowSupported),
    active: windowShown,
    disabled: () => !props.windowEnabled,
    desktopTitle: () => windowShown()
      ? 'Hide Window'
      : 'Open in Window',
    mobileLabel: () => windowShown()
      ? 'Hide Window'
      : 'Open in Window',
    onClick: () => props.onToggleWindow(),
  }

  const pickAction: SecondaryToolbarAction = {
    key: 'pick',
    testId: 'browser-pick',
    icon: Crosshair,
    active: () => props.pickerActive,
    disabled: () => !props.pickerActive && !props.pickerEnabled,
    desktopTitle: () => shortcutHint('Select Element', 'browser.selectElement'),
    mobileLabel: () => props.pickerActive
      ? 'Stop Selecting Element'
      : 'Select Element',
    onClick: () => props.onTogglePicker(),
  }

  const activityAction: SecondaryToolbarAction = {
    key: 'activity',
    testId: 'browser-activity-toggle',
    icon: RotateCcwClock,
    active: () => props.activityOpen,
    disabled: () => !props.activityOpen && props.state === undefined,
    desktopTitle: () => 'Activity',
    mobileLabel: () => props.activityOpen
      ? 'Hide Activity'
      : 'Activity',
    onClick: () => props.onToggleActivity(),
  }

  const recordAction: SecondaryToolbarAction = {
    key: 'record',
    testId: 'browser-record',
    icon: Circle,
    active: recording,
    disabled: () => !props.recordEnabled,
    desktopTitle: () => recording()
      ? 'Stop Recording'
      : 'Record',
    mobileLabel: () => recording()
      ? 'Stop Recording'
      : 'Record',
    desktopClass: () => recording()
      ? styles.recordingActive
      : '',
    onClick: () => props.onToggleRecording(),
  }

  const secondaryActions: readonly SecondaryToolbarAction[] = [
    windowAction,
    pickAction,
    activityAction,
    recordAction,
  ]

  const renderDesktopAction = (action: SecondaryToolbarAction) => (
    <Show when={!isMobile() && (action.visible?.() ?? true)}>
      <IconButton
        icon={action.icon}
        size="md"
        title={action.desktopTitle()}
        data-testid={action.testId}
        aria-pressed={action.active()}
        class={action.desktopClass?.() ?? ''}
        state={action.disabled()
          ? IconButtonState.Disabled
          : action.active()
            ? IconButtonState.Active
            : IconButtonState.Enabled}
        onClick={action.onClick}
      />
    </Show>
  )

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
      <Show when={props.profileName}>
        {name => (
          <Tooltip text={`Persistent profile ${name()}`}>
            <span class={`badge compact ${styles.profileBadge}`} data-variant="secondary" data-testid="browser-profile-badge">
              <span class={styles.profileBadgeLabel}>{name()}</span>
            </span>
          </Tooltip>
        )}
      </Show>
      {renderDesktopAction(windowAction)}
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
        <For each={pageIds()}>
          {(pageId) => {
            const page = () => pagesById().get(pageId)
            return (
              <DropdownMenuCheckableItem
                kind="radio"
                label={page()?.title || page()?.url || pageId}
                checked={pageId === props.state?.activePageId}
                detail={() => pageId}
                revealClippedLabel
                data-testid={`browser-page-${pageId}`}
                onSelect={() => props.onAct({
                  case: 'page',
                  value: { operation: BrowserPageOperation.SELECT, pageId },
                })}
              />
            )
          }}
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
          New Page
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
          Close Page
        </button>
      </DropdownMenu>
      <DropdownMenu
        aria-label="Viewport Size"
        data-testid="browser-viewport-menu"
        trigger={triggerProps => (
          <Tooltip text="Viewport Size" ariaLabel>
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
          label="Fit to Pane"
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
      {renderDesktopAction(pickAction)}
      {props.bindMenu}
      {renderDesktopAction(activityAction)}
      {renderDesktopAction(recordAction)}
      {props.downloadsMenu}
      <DropdownMenu
        aria-label="More"
        data-testid="browser-more-menu"
        trigger={triggerProps => (
          <IconButton icon={Ellipsis} size="md" title="More" data-testid="browser-more-menu-trigger" {...triggerProps} />
        )}
      >
        <Show when={isMobile()}>
          <For each={secondaryActions}>
            {action => (
              <Show when={action.visible?.() ?? true}>
                <button
                  type="button"
                  role="menuitem"
                  data-testid={action.testId}
                  disabled={action.disabled()}
                  onClick={action.onClick}
                >
                  {action.mobileLabel()}
                </button>
              </Show>
            )}
          </For>
          <hr />
        </Show>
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
          Reload Session
        </button>
        <Show when={props.onOpenInSystemBrowser}>
          {open => (
            <button
              type="button"
              role="menuitem"
              data-testid="browser-open-in-system-browser"
              disabled={props.offline === true || !opensInSystemBrowser(activePage()?.url)}
              onClick={() => open()()}
            >
              <Icon icon={ExternalLink} size="sm" />
              Open in System Browser
            </button>
          )}
        </Show>
        <Show when={Boolean(props.artifactCapture && (props.artifactCapture.onSaveScreenshot || props.artifactCapture.onAddScreenshotAsVersion || props.artifactCapture.onSaveViewportMatrix || props.artifactCapture.onSaveDiagnosticReport))}>
          <hr />
          <Show when={Boolean(props.artifactCapture?.lastScreenshotFamily && props.artifactCapture?.onSaveNextScreenshotVersion)}>
            <button
              type="button"
              role="menuitem"
              data-testid="browser-save-screenshot-next-version"
              disabled={!props.artifactCapture?.canSave}
              onClick={() => props.artifactCapture?.onSaveNextScreenshotVersion?.()}
            >
              {`Save as v${(props.artifactCapture?.lastScreenshotFamily?.ordinal ?? 0n) + 1n} of "${props.artifactCapture?.lastScreenshotFamily?.title ?? ''}"`}
            </button>
          </Show>
          <Show when={Boolean(props.artifactCapture?.onSaveScreenshot)}>
            <button
              type="button"
              role="menuitem"
              data-testid="browser-save-screenshot-artifact"
              disabled={!props.artifactCapture?.canSave}
              onClick={() => props.artifactCapture?.onSaveScreenshot?.(false)}
            >
              Save Screenshot as Artifact
            </button>
            <button
              type="button"
              role="menuitem"
              data-testid="browser-save-full-page-screenshot-artifact"
              disabled={!props.artifactCapture?.canSave}
              onClick={() => props.artifactCapture?.onSaveScreenshot?.(true)}
            >
              Save Full-Page Screenshot as Artifact
            </button>
          </Show>
          <Show when={Boolean(props.artifactCapture?.onAddScreenshotAsVersion)}>
            <button
              type="button"
              role="menuitem"
              data-testid="browser-add-screenshot-version"
              disabled={!props.artifactCapture?.canSave}
              onClick={() => props.artifactCapture?.onAddScreenshotAsVersion?.()}
            >
              Add Screenshot as Version…
            </button>
          </Show>
          <Show when={Boolean(props.artifactCapture?.onSaveViewportMatrix)}>
            <button
              type="button"
              role="menuitem"
              data-testid="browser-save-viewport-matrix-artifact"
              disabled={!props.artifactCapture?.canSaveViewportMatrix}
              onClick={() => props.artifactCapture?.onSaveViewportMatrix?.()}
            >
              Save Responsive Views as Report
            </button>
          </Show>
          <Show when={Boolean(props.artifactCapture?.onSaveDiagnosticReport)}>
            <button
              type="button"
              role="menuitem"
              data-testid="browser-save-diagnostic-report-artifact"
              disabled={!props.artifactCapture?.canSave}
              onClick={() => props.artifactCapture?.onSaveDiagnosticReport?.()}
            >
              Save Diagnostic Report
            </button>
          </Show>
        </Show>
      </DropdownMenu>
    </div>
  )
}
