import type { Component } from 'solid-js'
import type { Launcher } from './useLauncher'
import type { AgentActivityState } from '~/generated/proto/leapmux/v1/agent_pb'
import type { GetAgentSettings } from '~/lib/completion/agentSettings'
import type { PickerMode } from '~/lib/shortcuts/commands'
import type { DraftTab, LaunchMode } from '~/stores/draftTabs.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { TabView } from '~/stores/tabView'
import Lock from 'lucide-solid/icons/lock'
import Maximize2 from 'lucide-solid/icons/maximize-2'
import RotateCcw from 'lucide-solid/icons/rotate-ccw'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, For, Match, on, onCleanup, Show, Switch, untrack } from 'solid-js'
import { browserEndpointIssue, BrowserLaunchFields } from '~/components/browser/BrowserLaunchFields'
import { MarkdownEditor } from '~/components/chat/markdownEditor/MarkdownEditor'
import { Icon } from '~/components/common/Icon'
import { PillGroup } from '~/components/common/PillGroup'
import { isPillOptions } from '~/components/common/pillOptions'
import { RefreshButton } from '~/components/common/RefreshButton'
import { Tooltip } from '~/components/common/Tooltip'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { shortcutHint } from '~/lib/shortcuts/display'
import { hasOpenMenuPopover } from '~/lib/textInputBehavior'
import { accountStore } from '~/stores/accountStore.store'
import { draftFormError, draftTabLabel, isDraftDirty } from '~/stores/draftTabs.store'
import { srOnly } from '~/styles/shared.css'
import { AgentLaunchFields } from './AgentLaunchFields'
import { computerHostIssue, computerSessionMode } from './computerLaunch'
import { ComputerLaunchFields } from './ComputerLaunchFields'
import { draftGreeting } from './draftGreeting'
import { ForkLaunchFields } from './ForkLaunchFields'
import { LauncherFooter } from './LauncherFooter'
import { findFolderCancelButton, LAUNCH_MODE_ICONS, PROMPT_MAX_HEIGHT_PX, PROMPT_MIN_HEIGHT_PX } from './launcherHelpers'
import { PendingLaunches } from './PendingLaunches'
import * as css from './TabLauncher.css'
import { createTabParentDraft, TabParentPicker } from './TabParentPicker'
import { TerminalLaunchFields } from './TerminalLaunchFields'
import { launcherModes } from './useLauncher'

const CRAMPED_MIN_WIDTH_PX = 440
const CRAMPED_MIN_HEIGHT_PX = 420
const FULL_VIEW_MIN_VIEWPORT_WIDTH_PX = 640
const FULL_VIEW_MIN_VIEWPORT_HEIGHT_PX = 480
const FULL_VIEW_MIN_GAIN_PX = 120

/**
 * True when a tile is too small to show the inline launcher comfortably AND
 * expanding into full view would provide meaningfully more space (keeps
 * full-screen mobile phones on the responsive inline form).
 */
export function isCrampedTile(tileWidth: number, tileHeight: number, viewportWidth: number, viewportHeight: number): boolean {
  if (tileWidth <= 0 || tileHeight <= 0)
    return false
  if (tileWidth >= CRAMPED_MIN_WIDTH_PX && tileHeight >= CRAMPED_MIN_HEIGHT_PX)
    return false
  if (viewportWidth < FULL_VIEW_MIN_VIEWPORT_WIDTH_PX || viewportHeight < FULL_VIEW_MIN_VIEWPORT_HEIGHT_PX)
    return false
  return (viewportWidth - tileWidth >= FULL_VIEW_MIN_GAIN_PX) || (viewportHeight - tileHeight >= FULL_VIEW_MIN_GAIN_PX)
}

export const TabLauncher: Component<{
  launcher: Launcher
  draft: DraftTab
  view: TabView
  repoGitStore: ReturnType<typeof createRepoGitStore>
  activity: (id: string) => AgentActivityState | undefined
  /** True when rendered inside the center-area `LauncherFullViewOverlay`. */
  fullView?: boolean
  /** The current inline slot can change without remounting the editor. */
  slot?: () => HTMLElement
  /** True while the center-area overlay is playing its slide-out animation. */
  closing?: boolean
}> = (props) => {
  const registry = useWorkerRegistry()
  // The keyed launcher owns one draft for its entire lifetime.
  const { draft, launcher } = untrack(() => ({ draft: props.draft, launcher: props.launcher }))
  const { drafts } = launcher
  const modes = launcherModes(draft.origin)
  const isOverlay = () => props.fullView === true
  const expandedInOverlay = () => !isOverlay() && launcher.isExpanded(draft.id)
  const openFullView = () => launcher.expand(draft.id)
  const closeFullView = () => launcher.collapse(draft.id)
  const sameSize = (a: { width: number, height: number }, b: { width: number, height: number }) =>
    a.width === b.width && a.height === b.height
  const [tileSize, setTileSize] = createSignal({ width: 0, height: 0 }, { equals: sameSize })
  const [viewportSize, setViewportSize] = createSignal({
    width: typeof window === 'undefined'
      ? 0
      : window.innerWidth,
    height: typeof window === 'undefined'
      ? 0
      : window.innerHeight,
  }, { equals: sameSize })
  const cramped = createMemo(() =>
    !isOverlay()
    && launcher.canExpand(draft)
    && isCrampedTile(tileSize().width, tileSize().height, viewportSize().width, viewportSize().height),
  )
  const [composing, setComposing] = createSignal(false)
  const [editorFocused, setEditorFocused] = createSignal(false)
  const compactView = createMemo(() => !composing() && !editorFocused() && cramped() && !expandedInOverlay())
  const showFullViewAction = createMemo(() => !isOverlay() && launcher.canExpand(draft) && viewportSize().width >= FULL_VIEW_MIN_VIEWPORT_WIDTH_PX)
  const showCompactQuickModes = createMemo(() =>
    tileSize().width >= 230 && tileSize().height >= 120 && modes.length > 1 && !isDraftDirty(draft) && draft.phase === 'editing')
  const compactModePills = createMemo(() => tileSize().width > 0 && tileSize().width <= 460)
  const modePillOptions = createMemo(() => {
    const mapped = modes.map(choice => ({
      ...choice,
      icon: LAUNCH_MODE_ICONS[choice.key],
      ...(!compactModePills()
        ? { showLabel: true }
        : {}),
    }))
    return isPillOptions(mapped)
      ? mapped
      : modes
  })
  const readOnlineWorkers = () => registry?.workers().filter(w => w.online) ?? []
  const online = createMemo(readOnlineWorkers)
  const tabs = () => (draft.workspaceId
    ? props.view.forWorkspace(draft.workspaceId)
    : [])
  const source = () => {
    const tab = draft.origin.forkId
      ? props.view.getAgentTab(draft.origin.forkId)
      : undefined
    return tab?.workspaceId === draft.workspaceId && tab.workerId === draft.origin.workerId
      ? tab
      : undefined
  }
  const isWelcomeScreen = () => !draft.workspaceId
  const greeting = draftGreeting(draft.id)
  const heading = (headingClass: string) => (
    <h1 class={headingClass} data-testid="launcher-heading">
      <Show when={draft.origin.forkId || draft.origin.parentTabId}>
        <span class={css.draftContext}>{draft.origin.forkId ? 'Fork Agent' : 'New Child Tab'}</span>
      </Show>
      <span data-testid="draft-greeting">{greeting}</span>
    </h1>
  )
  const isTileDraft = () => !draft.implicit && !!draft.workspaceId
  const showTipOfTheDay = createMemo(() => isWelcomeScreen() || !(tileSize().height > 0 && tileSize().height < 520))
  const close = () => launcher.close(draft)
  const blocked = () => launcher.blocked(draft)
  const sharedParent = Boolean(draft.sharedParent)
  const sharedParentDraft = sharedParent
    ? createTabParentDraft(() => ({
        tabs: () => tabs().filter(tab => !!tab.workerId),
        initialChoice: untrack(() => draft.sharedParent),
        reportMissingParent: true,
        onChoiceChange: (choice, user) => launcher.setSharedParent(draft, choice, user),
      }))
    : undefined
  if (sharedParentDraft) {
    if (draft.sharedParent?.placement === 'child' && draft.sharedParent.status === 'selected' && sharedParentDraft.unavailable())
      launcher.setSharedParent(draft, { placement: 'child', status: 'unavailable' }, false)
    createEffect(on(() => draft.sharedParent, (choice) => {
      if (choice?.placement === 'child' && choice.status === 'unavailable' && !sharedParentDraft.unavailable())
        sharedParentDraft.markUnavailable()
    }, { defer: true }))
  }
  const parentOptions = {
    tabs,
    ...(draft.origin.focusedTabId
      ? { defaultParentId: draft.origin.focusedTabId }
      : {}),
  }
  let container: HTMLDivElement | undefined
  let checkedAutoFull = false
  let readSettings: GetAgentSettings | undefined
  let openCharacterPicker: ((mode: PickerMode) => void) | undefined
  let focusPrompt: (() => void) | undefined
  let readPrompt: (() => string) | undefined
  let writePrompt: ((markdown: string) => boolean | void) | undefined
  const bindPrompt = (write: typeof writePrompt, read?: () => string) => {
    writePrompt = write
    readPrompt = read
  }
  let submitForeground: (() => void) | undefined
  let submitBackground: (() => void) | undefined
  let refreshFields: (() => Promise<void>) | undefined
  let refreshInFlight: Promise<void> | undefined
  let refreshGeneration = 0
  let disposed = false
  const [refreshing, setRefreshing] = createSignal(false)
  onCleanup(() => {
    disposed = true
  })
  createEffect(on(() => draft.mode, () => {
    refreshGeneration++
    refreshInFlight = undefined
    setRefreshing(false)
  }, { defer: true }))
  const handleRefresh = (): Promise<void> => {
    if (draft.phase !== 'editing')
      return Promise.resolve()
    if (refreshInFlight)
      return refreshInFlight
    const gen = refreshGeneration
    setRefreshing(true)
    const run = (async () => {
      try {
        if (refreshFields)
          await refreshFields()
        else
          await registry?.refetch()
      }
      catch {
        // Individual refresh hooks surface their own error states/toasts.
      }
      finally {
        if (gen === refreshGeneration) {
          refreshInFlight = undefined
          if (!disposed)
            setRefreshing(false)
        }
      }
    })()
    refreshInFlight = run
    return run
  }
  createEffect(() => {
    if (expandedInOverlay() || props.closing)
      return
    const unregister = launcher.registerRefresh?.(draft.id, handleRefresh)
    if (unregister)
      onCleanup(unregister)
  })
  createEffect(() => {
    if (expandedInOverlay() || props.closing || draft.mode !== 'agent')
      return
    const unregister = launcher.registerPromptWriter?.(draft.id, {
      openCharacterPicker: mode => openCharacterPicker?.(mode),
      settings: () => readSettings?.(),
      read: () => readPrompt?.(),
      write: markdown => writePrompt?.(markdown),
      focus: () => { focusPrompt?.() },
    })
    if (unregister)
      onCleanup(unregister)
  })
  // Open the Full View for a tab that the user opens in a cramped tile, once for
  // each draft, so that Exit Full View stays in effect. The launcher of an empty
  // tile waits until the user opens a tab there: New Tab can reuse its draft, and
  // this component then stays mounted.
  createEffect(() => {
    if (checkedAutoFull || isOverlay() || draft.implicit || tileSize().width <= 0 || tileSize().height <= 0)
      return
    checkedAutoFull = true
    if (cramped())
      openFullView()
  })
  createEffect(() => {
    if (isOverlay())
      return
    const target = props.slot?.() ?? container?.parentElement ?? container
    const centerEl = target?.closest<HTMLElement>('[data-launcher-center]') ?? null
    const readViewport = () => {
      if (centerEl) {
        const rect = centerEl.getBoundingClientRect()
        if (rect.width > 0 && rect.height > 0)
          return { width: rect.width, height: rect.height }
      }
      return { width: window.innerWidth, height: window.innerHeight }
    }
    const syncViewport = () => {
      setViewportSize(readViewport())
    }
    syncViewport()
    const measure = (width: number, height: number) => {
      if (width > 0 && height > 0)
        setTileSize({ width, height })
    }
    if (target) {
      const rect = target.getBoundingClientRect()
      measure(rect.width, rect.height)
      const observer = createRafResizeObserver((entries) => {
        const entry = entries[entries.length - 1]
        if (entry)
          measure(entry.contentRect.width, entry.contentRect.height)
      })
      observer?.observe(target)
      onCleanup(() => observer?.disconnect())
    }
    if (centerEl) {
      const centerObserver = createRafResizeObserver((entries) => {
        const entry = entries[entries.length - 1]
        if (entry && entry.contentRect.width > 0 && entry.contentRect.height > 0)
          setViewportSize({ width: entry.contentRect.width, height: entry.contentRect.height })
      })
      centerObserver?.observe(centerEl)
      onCleanup(() => centerObserver?.disconnect())
    }
    else {
      window.addEventListener('resize', syncViewport)
      onCleanup(() => window.removeEventListener('resize', syncViewport))
    }
  })
  const openPicker = () => findFolderCancelButton(container)
  const statusText = () => {
    if (draft.phase === 'published')
      return 'Waiting for the workspace to show the new tab.'
    if (draft.phase === 'sending') {
      if (!draft.workspaceId)
        return 'Creating workspace and opening tab…'
      return draft.mode === 'agent'
        ? 'Starting agent…'
        : 'Opening tab…'
    }
    return 'The Worker could not confirm the launch.'
  }
  const WORKER_SETUP_FOCUS_SELECTOR = '[data-testid="worker-setup-panel"] button:enabled, [data-testid="worker-setup-desktop-settings"]'
  const focusPrimaryControl = () => {
    if (!container?.isConnected)
      return
    if (draft.mode === 'agent' && focusPrompt) {
      focusPrompt()
      return
    }
    if (draft.mode === 'terminal') {
      // Only focus the initial-command input when the form is ready to launch;
      // when a folder is still needed, leave focus for TerminalLaunchFields to
      // move to the worker/directory picker (or Worker setup when offline).
      const target = container.querySelector('[data-testid="launch-terminal"]:enabled')
        ? container.querySelector<HTMLElement>('[data-testid="terminal-initial-command"]:enabled')
        : container.querySelector<HTMLElement>(WORKER_SETUP_FOCUS_SELECTOR)
      target?.focus()
      return
    }
    const selector = {
      // Claim focus before the closing menu returns it to its trigger.
      // The prompt takes over from its wrapper when the editor is ready.
      agent: '[data-testid="launcher-editor"]',
      browser: 'input[aria-label="URL"]',
      computer: '[data-testid="computer-launch-action"]:enabled',
      file: '[data-testid="file-launch-action"]:enabled',
    }[draft.mode]
    const fallbackSelector = {
      agent: undefined,
      browser: WORKER_SETUP_FOCUS_SELECTOR,
      // The action waits for the choice of a Worker.
      computer: '[data-testid="computer-launch-worker-trigger"]:enabled',
      file: undefined,
    }[draft.mode]
    const target = container.querySelector<HTMLElement>(selector)
      ?? (fallbackSelector === undefined
        ? undefined
        : container.querySelector<HTMLElement>(fallbackSelector))
    target?.focus()
  }
  const restoreFocus = () => {
    queueMicrotask(() => untrack(() => {
      if (!container?.isConnected || draft.phase !== 'editing' || compactView() || expandedInOverlay() || props.closing)
        return
      const active = document.activeElement
      const isTrigger = active instanceof HTMLElement && (
        active.matches('[aria-haspopup], [aria-expanded], [data-testid$="-trigger"]')
        || active.closest('[popover]') !== null
      )
      if (active && active !== document.body && !isTrigger)
        return
      focusPrimaryControl()
    }))
  }
  createEffect(() => {
    if ((draft.implicit && !isOverlay()) || draft.phase !== 'editing' || compactView() || expandedInOverlay() || props.closing)
      return
    const mode = draft.mode
    const workersLoaded = registry?.loaded()
    if ((mode === 'terminal' || mode === 'browser' || mode === 'computer') && workersLoaded === false)
      return
    queueMicrotask(() => untrack(() => {
      if (!container?.isConnected || draft.phase !== 'editing' || compactView() || expandedInOverlay() || props.closing
        || (!isOverlay() && drafts.selected(drafts.effectiveTileId(draft)) !== draft) || draft.mode !== mode || container.contains(document.activeElement)) {
        return
      }
      focusPrimaryControl()
    }))
  })
  const renderCompactCloseButton = () => (
    <Show when={isTileDraft()}>
      <Tooltip text="Close" ariaLabel>
        <button type="button" class={css.headerIconAction} onClick={close}>
          <Icon icon={X} size="sm" />
        </button>
      </Tooltip>
    </Show>
  )
  const panelLabelId = `launcher-label-${draft.id}`
  return (
    <div
      class={css.panel}
      ref={container}
      data-testid={expandedInOverlay()
        ? 'launcher-in-full-view'
        : props.closing
          ? 'tab-launcher-closing'
          : 'tab-launcher'}
      data-menu-container=""
      data-command-page
      data-full={isOverlay()}
      data-draft-id={draft.id}
      onCompositionStart={() => setComposing(true)}
      onCompositionEnd={() => setComposing(false)}
      onFocusIn={() => {
        if (!compactView())
          setEditorFocused(true)
      }}
      onFocusOut={(event) => {
        const next = event.relatedTarget
        if (!(next instanceof Node) || !event.currentTarget.contains(next))
          setEditorFocused(false)
      }}
      role={expandedInOverlay()
        ? undefined
        : 'tabpanel'}
      id={expandedInOverlay()
        ? undefined
        : `launcher-${draft.id}`}
      aria-labelledby={expandedInOverlay()
        ? undefined
        : panelLabelId}
      aria-hidden={expandedInOverlay()
        ? 'true'
        : undefined}
      onKeyDown={(e) => {
        if (
          e.key === 'Enter'
          && (e.metaKey || e.ctrlKey)
          && !e.shiftKey
          && !e.defaultPrevented
          && !e.isComposing
          && !hasOpenMenuPopover()
        ) {
          if (draft.phase !== 'editing' || openPicker())
            return
          e.preventDefault()
          e.stopPropagation()
          if (e.altKey && (draft.mode === 'agent' || draft.mode === 'terminal') && submitBackground) {
            submitBackground()
            return
          }
          if (submitForeground) {
            submitForeground()
            return
          }
          if (draft.mode === 'file' && !blocked())
            launcher.openFile(draft)
          return
        }
        // ProseMirror's captureKeyDown unconditionally calls preventDefault() on
        // Escape (keyCode 27); allow Escape from the launcher editor unless a
        // popover (such as LinkPopover or CodeLanguagePopover) is open.
        const fromEditor = e.target instanceof Element && !!e.target.closest('[data-testid="launcher-editor"]')
        if (e.key === 'Escape' && (!e.defaultPrevented || fromEditor) && !e.isComposing && !hasOpenMenuPopover()) {
          const picker = openPicker()
          if (picker) {
            e.preventDefault()
            e.stopPropagation()
            picker.click()
            return
          }
          // Otherwise the same Escape can cancel the dialog we just opened.
          if (!isOverlay() && !isTileDraft())
            return
          e.preventDefault()
          e.stopPropagation()
          if (isOverlay())
            closeFullView()
          else
            close()
        }
      }}
    >
      <Show when={!expandedInOverlay()}>
        <span id={panelLabelId} class={srOnly}>{draftTabLabel(draft)}</span>
        <Show
          when={!compactView()}
          fallback={(
            <div class={css.compactTile} data-testid="launcher-compact">
              {heading(css.compactTileTitle)}
              <Show when={draft.phase !== 'editing'}>
                <p class={css.compactTileHint} role="status">{statusText()}</p>
              </Show>
              <Show
                when={showCompactQuickModes()}
                fallback={(
                  <div class={css.compactTileActions}>
                    <button
                      type="button"
                      class={`outline ${css.compactTileButton}`}
                      data-testid="launcher-open-full"
                      onClick={openFullView}
                    >
                      <Icon icon={Maximize2} size="xs" />
                      <span>
                        {isDraftDirty(draft)
                          ? 'Resume Draft'
                          : 'New Tab'}
                      </span>
                    </button>
                    {renderCompactCloseButton()}
                  </div>
                )}
              >
                <div class={css.compactTileActions}>
                  <For each={modes}>
                    {choice => (
                      <button
                        type="button"
                        class={`outline ${css.compactTileButton}`}
                        data-testid={`launcher-quick-${choice.key}`}
                        onClick={() => {
                          if (launcher.changeMode(draft, choice.key))
                            openFullView()
                        }}
                      >
                        <Icon icon={LAUNCH_MODE_ICONS[choice.key]} size="xs" />
                        <span>{choice.label}</span>
                      </button>
                    )}
                  </For>
                  {renderCompactCloseButton()}
                </div>
                <Show when={tileSize().height >= 160}>
                  <button
                    type="button"
                    class={css.headerAction}
                    data-testid="launcher-open-full"
                    onClick={openFullView}
                  >
                    <Icon icon={Maximize2} size="xs" />
                    <span>Open in Full View</span>
                  </button>
                </Show>
              </Show>
            </div>
          )}
        >
          <>
            <div class={css.content}>
              <header class={css.header}>
                {heading(modes.length > 1 ? css.headingRow : css.heading)}
                <Show when={modes.length > 1}>
                  <PillGroup<LaunchMode>
                    label="Tab type"
                    options={modePillOptions()}
                    selectedKey={draft.mode}
                    disabled={draft.phase !== 'editing'}
                    onSelect={mode => launcher.changeMode(draft, mode)}
                  />
                </Show>
                <div class={css.headerActions}>
                  <RefreshButton
                    loading={refreshing()}
                    disabled={draft.phase !== 'editing'}
                    onClick={() => void handleRefresh()}
                    title={shortcutHint('Refresh', 'app.refreshNewTab')}
                    data-testid="launcher-refresh"
                  />
                  <Show when={showFullViewAction()}>
                    <button type="button" class={css.headerAction} onClick={openFullView}>
                      <Icon icon={Maximize2} size="xs" />
                      Full View
                    </button>
                  </Show>
                </div>
              </header>
              <Show when={draft.review}>
                <div class={css.statusBanner} role="status">
                  <span>{draft.review}</span>
                  <button type="button" class={`outline ${css.compactActionButton}`} onClick={() => drafts.update(draft.id, { review: '' })}>Use This Tile</button>
                </div>
              </Show>
              <Show when={draft.phase !== 'editing'}>
                <p class={css.statusBanner} role="status">{statusText()}</p>
              </Show>
              <Show when={draftFormError(draft)}>{message => <p class={css.alertBanner} role="alert">{message()}</p>}</Show>
              <Show when={launcher.workspaceBlock(draft) && draft.phase === 'editing'}>
                <div>
                  <button type="button" class="outline" onClick={launcher.retry}>Refresh Workspace</button>
                </div>
              </Show>
              <fieldset disabled={draft.phase !== 'editing'} class={css.form}>
                <Show when={sharedParentDraft}>
                  {parent => <TabParentPicker draft={parent()} hideIssue={draft.mode !== 'file'} />}
                </Show>
                <Switch>
                  <Match when={draft.mode === 'agent'}>
                    <Show
                      when={draft.origin.forkId}
                      fallback={(
                        <AgentLaunchFields
                          launch={launcher.bind(draft, 'agent')}
                          launchDefault={draft.forms.agent.resume.trim() ? undefined : accountStore.launchDefaultForNewTab()}
                          editorDisabled={draft.phase !== 'editing'}
                          editorDisabledPlaceholder={statusText()}
                          suppressAutoFocus={() => (draft.implicit && !isOverlay()) || draft.phase !== 'editing' || props.closing === true}
                          characterPickerRef={(fn) => { openCharacterPicker = fn }}
                          settingsRef={(fn) => { readSettings = fn }}
                          focusPromptRef={(fn) => { focusPrompt = fn }}
                          writePromptRef={bindPrompt}
                          submitRef={(fn) => { submitForeground = fn }}
                          submitBackgroundRef={(fn) => { submitBackground = fn }}
                          refreshRef={(fn) => { refreshFields = fn }}
                          onPickerClose={restoreFocus}
                          parentOptions={sharedParent
                            ? undefined
                            : parentOptions}
                          repoGitStore={props.repoGitStore}
                          blockedReason={blocked}
                          onCreate={(input, validate, opts) => launcher.submit(draft, input, validate, opts)}
                        />
                      )}
                    >
                      <Show
                        when={source()}
                        fallback={(
                          <>
                            <p class={css.alertBanner} role="alert">The source agent is no longer available in this workspace.</p>
                            <div class={css.composerField}>
                              <MarkdownEditor
                                surface="launcher"
                                ariaLabel="Agent prompt"
                                disabled
                                disabledPlaceholder="The source agent is no longer available in this workspace."
                                suppressAutoFocus={() => true}
                                initialMarkdown={untrack(() => draft.forms.agent.prompt)}
                                minHeight={PROMPT_MIN_HEIGHT_PX}
                                maxHeight={PROMPT_MAX_HEIGHT_PX}
                                placeholder="What would you like to do?"
                                onSend={() => false}
                              />
                            </div>
                          </>
                        )}
                      >
                        {agent => (
                          <ForkLaunchFields
                            focusedTabId={draft.origin.parentTabId}
                            launch={launcher.bind(draft, 'agent')}
                            editorDisabled={draft.phase !== 'editing'}
                            editorDisabledPlaceholder={statusText()}
                            suppressAutoFocus={() => (draft.implicit && !isOverlay()) || draft.phase !== 'editing' || props.closing === true}
                            characterPickerRef={(fn) => { openCharacterPicker = fn }}
                            settingsRef={(fn) => { readSettings = fn }}
                            focusPromptRef={(fn) => { focusPrompt = fn }}
                            writePromptRef={bindPrompt}
                            submitRef={(fn) => { submitForeground = fn }}
                            refreshRef={(fn) => { refreshFields = fn }}
                            onPickerClose={restoreFocus}
                            source={agent()}
                            sourceActivity={props.activity(agent().id)}
                            tabs={tabs}
                            blockedReason={blocked}
                            repoGitStore={props.repoGitStore}
                            onCreate={(input, validate, opts) => launcher.submit(draft, input, validate, opts)}
                          />
                        )}
                      </Show>
                    </Show>
                  </Match>
                  <Match when={draft.mode === 'terminal'}>
                    <TerminalLaunchFields
                      launch={launcher.bind(draft, 'terminal')}
                      suppressAutoFocus={() => (draft.implicit && !isOverlay()) || draft.phase !== 'editing' || props.closing === true}
                      submitRef={(fn) => { submitForeground = fn }}
                      submitBackgroundRef={(fn) => { submitBackground = fn }}
                      refreshRef={(fn) => { refreshFields = fn }}
                      onPickerClose={restoreFocus}
                      parentOptions={sharedParent
                        ? undefined
                        : parentOptions}
                      repoGitStore={props.repoGitStore}
                      blockedReason={blocked}
                      onCreate={(input, validate, opts) => launcher.submit(draft, input, validate, opts)}
                    />
                  </Match>
                  <Match when={draft.mode === 'file'}>
                    <div class={css.card}>
                      <p class={css.subtleNote}>Choose a file on the parent tab&apos;s Worker to open as a child tab.</p>
                      <div class={css.actions}>
                        <button
                          type="button"
                          data-testid="file-launch-action"
                          disabled={!!blocked()}
                          onClick={() => launcher.openFile(draft)}
                        >
                          Open File
                        </button>
                      </div>
                    </div>
                  </Match>
                  <Match when={draft.mode === 'browser'}>
                    <Show when={blocked()}>{reason => <p class={css.alertBanner} role="alert">{reason()}</p>}</Show>
                    <BrowserLaunchFields
                      launch={launcher.bind(draft, 'browser')}
                      workers={online}
                      blocked={!!blocked()}
                      submitRef={(fn) => { submitForeground = fn }}
                      refreshRef={(fn) => { refreshFields = fn }}
                      onPickerClose={restoreFocus}
                      onOpen={(choice) => {
                        const { workerId, networkWorkerId, url, workingDir, checkoutPinId, profileId } = draft.forms.browser
                        void launcher.submit(draft, undefined, () => untrack(() => {
                          const current = draft.forms.browser
                          const changed = current.workerId !== workerId || current.networkWorkerId !== networkWorkerId
                            || current.url !== url || current.workingDir !== workingDir || current.checkoutPinId !== checkoutPinId || current.profileId !== profileId
                          return browserEndpointIssue(readOnlineWorkers(), choice.hostWorkerId, choice.networkWorkerId)
                            ?? (changed
                              ? 'The Browser settings changed. Review them before opening the tab.'
                              : undefined)
                        }))
                      }}
                    />
                  </Match>
                  <Match when={draft.mode === 'computer'}>
                    <Show when={blocked()}>{reason => <p class={css.alertBanner} role="alert">{reason()}</p>}</Show>
                    <ComputerLaunchFields
                      launch={launcher.bind(draft, 'computer')}
                      selected={isOverlay() || (!expandedInOverlay() && (draft.implicit || drafts.selected(drafts.effectiveTileId(draft)) === draft))}
                      workers={online}
                      blocked={!!blocked()}
                      submitRef={(fn) => { submitForeground = fn }}
                      refreshRef={(fn) => { refreshFields = fn }}
                      onPickerClose={restoreFocus}
                      onOpen={() => {
                        const { workerId } = draft.forms.computer
                        const mode = computerSessionMode(draft.forms.computer)
                        void launcher.submit(draft, undefined, () => untrack(() => {
                          const current = draft.forms.computer
                          return computerHostIssue(readOnlineWorkers(), workerId)
                            ?? (current.workerId !== workerId || computerSessionMode(current) !== mode
                              ? 'The Computer settings changed. Review them before opening the tab.'
                              : undefined)
                        }))
                      }}
                    />
                  </Match>
                </Switch>
              </fieldset>
              <Show when={isWelcomeScreen()}>
                <p class={css.newWorkspaceNote} data-testid="launcher-new-workspace-note">
                  <Icon icon={Lock} size="xs" class={css.newWorkspaceNoteIcon} aria-hidden="true" />
                  <span>Opens in a new workspace. It can use any folder or machine. Only your devices and Workers can read its title.</span>
                </p>
              </Show>
              <Show when={launcher.restorableDraft(draft)}>
                {offer => (
                  <div class={css.restoreChipRow} data-testid="launcher-restore-draft">
                    <div class={css.restoreChip}>
                      <button
                        type="button"
                        class={css.restoreChipAction}
                        data-testid="launcher-restore-draft-action"
                        onClick={() => {
                          if (launcher.restoreSavedDraft(draft)) {
                            if (draft.mode === 'agent' && drafts.get(draft.id) === draft)
                              writePrompt?.(draft.forms.agent.prompt)
                            restoreFocus()
                          }
                        }}
                      >
                        <Icon icon={RotateCcw} size="xs" class={css.restoreChipIcon} />
                        <span class={css.restoreChipText}>
                          Restore &ldquo;
                          {offer().label}
                          &rdquo;
                        </span>
                      </button>
                      <Tooltip text="Dismiss Saved Draft" ariaLabel>
                        <button
                          type="button"
                          class={css.restoreChipDismiss}
                          data-testid="launcher-restore-draft-dismiss"
                          onClick={() => launcher.dismissSavedDraft(draft)}
                        >
                          <Icon icon={X} size="xs" />
                        </button>
                      </Tooltip>
                    </div>
                  </div>
                )}
              </Show>
              <PendingLaunches launcher={launcher} />
            </div>
            <Show when={showTipOfTheDay()}>
              <LauncherFooter showLinks={isWelcomeScreen()} />
            </Show>
          </>
        </Show>
      </Show>
    </div>
  )
}
