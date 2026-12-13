import type { Component } from 'solid-js'
import type { Launcher } from './useLauncher'
import type { AgentActivityState } from '~/generated/proto/leapmux/v1/agent_pb'
import type { Platform } from '~/lib/shortcuts/types'
import type { DraftTab, LaunchMode } from '~/stores/draftTabs.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { TabView } from '~/stores/tabView'
import ArrowUpRight from 'lucide-solid/icons/arrow-up-right'
import FileText from 'lucide-solid/icons/file-text'
import Globe from 'lucide-solid/icons/globe'
import Maximize2 from 'lucide-solid/icons/maximize-2'
import Sparkles from 'lucide-solid/icons/sparkles'
import Terminal from 'lucide-solid/icons/terminal'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, For, Match, on, onCleanup, onMount, Show, Switch, untrack } from 'solid-js'
import { browserEndpointIssue, BrowserLaunchFields } from '~/components/browser/BrowserLaunchFields'
import { MarkdownEditor } from '~/components/chat/markdownEditor/MarkdownEditor'
import { Icon } from '~/components/common/Icon'
import { PillGroup } from '~/components/common/PillGroup'
import { ThemeChooser } from '~/components/common/ThemeChooser'
import { Tooltip } from '~/components/common/Tooltip'
import { useThemeChooser } from '~/components/common/useThemeChooser'
import { usePreferences } from '~/context/PreferencesContext'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { formatShortcut } from '~/lib/shortcuts/display'
import { themeStore } from '~/lib/themeStore'
import { draftTabLabel } from '~/stores/draftTabs.store'
import { AgentLaunchFields } from './AgentLaunchFields'
import { ForkLaunchFields } from './ForkLaunchFields'
import { PendingLaunches } from './PendingLaunches'
import * as css from './TabLauncher.css'
import { createTabParentDraft, TabParentPicker } from './TabParentPicker'
import { TerminalLaunchFields } from './TerminalLaunchFields'
import { TipOfTheDay } from './TipOfTheDay'
import { launcherModes } from './useLauncher'
import { openPreferences, setShowAboutDialog } from './UserMenuState'

/** Format the Agent prompt shortcut hint for the active platform and Enter-key preference. */
export function formatLauncherSendHint(enterSends: boolean, platform?: Platform): string {
  const enter = formatShortcut('Enter', platform)
  return enterSends
    ? `${enter} to send · ${formatShortcut('Shift+Enter', platform)} for a new line`
    : `${formatShortcut('$mod+Enter', platform)} to send · ${enter} for a new line`
}

/**
 * The prompt editor opens at 104px and grows to 320px before scrolling,
 * matching SetGoalDialog's ceiling while keeping the inline launcher compact.
 */
const PROMPT_MIN_HEIGHT_PX = 104
const PROMPT_MAX_HEIGHT_PX = 320
const CRAMPED_MIN_WIDTH_PX = 340
const CRAMPED_MIN_HEIGHT_PX = 240
const FULL_VIEW_MIN_VIEWPORT_WIDTH_PX = 640
const FULL_VIEW_MIN_VIEWPORT_HEIGHT_PX = 480
const FULL_VIEW_MIN_GAIN_PX = 120

const MODE_ICONS = {
  agent: Sparkles,
  terminal: Terminal,
  browser: Globe,
  file: FileText,
} as const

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
  /** True while the center-area overlay is playing its slide-out animation. */
  closing?: boolean
}> = (props) => {
  const prefs = usePreferences()
  const themeBinding = useThemeChooser()
  const registry = useWorkerRegistry()
  // The keyed launcher owns one draft for its entire lifetime.
  const { draft, launcher } = untrack(() => ({ draft: props.draft, launcher: props.launcher }))
  const { drafts } = launcher
  const modes = launcherModes(draft.origin)
  const isOverlay = () => props.fullView === true
  const expandedInOverlay = () => !isOverlay() && launcher.isExpanded(draft.id)
  const openFullView = () => launcher.expand(draft.id)
  const closeFullView = () => launcher.collapse(draft.id)
  const [tileSize, setTileSize] = createSignal({ width: 0, height: 0 })
  const [viewportSize, setViewportSize] = createSignal({
    width: typeof window === 'undefined'
      ? 0
      : window.innerWidth,
    height: typeof window === 'undefined'
      ? 0
      : window.innerHeight,
  })
  const cramped = createMemo(() => !isOverlay() && isCrampedTile(tileSize().width, tileSize().height, viewportSize().width, viewportSize().height))
  const compactView = createMemo(() => cramped() && !expandedInOverlay())
  const showFullViewAction = createMemo(() => !isOverlay() && launcher.canExpand(draft) && viewportSize().width >= FULL_VIEW_MIN_VIEWPORT_WIDTH_PX)
  const showCompactQuickModes = createMemo(() =>
    tileSize().width >= 230 && tileSize().height >= 120 && modes.length > 1 && !draft.dirty && draft.phase === 'editing')
  const showCompactHeader = createMemo(() => tileSize().width >= 180 && tileSize().height >= 110)
  const readOnlineWorkers = () => registry?.workers().filter(w => w.online) ?? []
  const online = createMemo(readOnlineWorkers)
  const form = () => draft.forms[draft.mode]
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
  const isTileDraft = () => !draft.implicit && !!draft.workspaceId
  const close = () => launcher.close(draft)
  const blocked = () => launcher.blocked(draft)
  const enterSends = () => prefs.enterKeyMode() === 'enter-sends'
  const sharedParent = !!draft.origin.parentTabId && !draft.origin.forkId
  const sharedParentDraft = sharedParent
    ? createTabParentDraft(() => ({
        tabs: () => tabs().filter(tab => !!tab.workerId),
        defaultParentId: draft.parentTabId ?? undefined,
        reportMissingParent: true,
        initialPlacement: draft.parentTabId === null
          ? 'top-level'
          : 'child',
        onSelection: id => launcher.setParent(draft, id),
      }))
    : undefined
  if (sharedParentDraft) {
    createEffect(on(() => draft.parentTabId, (id, previous) => {
      if (id === undefined && previous)
        sharedParentDraft.invalidate(previous)
    }, { defer: true }))
  }
  const parentOptions = { tabs }
  let container: HTMLDivElement | undefined
  let composing = false
  let checkedInitialAutoFull = false
  let readPrompt: (() => string) | undefined
  let focusPrompt: (() => void) | undefined
  onMount(() => {
    if (isOverlay())
      return
    const syncViewport = () => {
      setViewportSize({ width: window.innerWidth, height: window.innerHeight })
    }
    const measure = (width: number, height: number) => {
      setTileSize({ width, height })
      if (!checkedInitialAutoFull && width > 0 && height > 0) {
        checkedInitialAutoFull = true
        if (!draft.implicit && isCrampedTile(width, height, window.innerWidth, window.innerHeight))
          openFullView()
      }
    }
    const target = container?.parentElement ?? container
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
    window.addEventListener('resize', syncViewport)
    onCleanup(() => window.removeEventListener('resize', syncViewport))
  })
  const openPicker = () => container?.querySelector<HTMLButtonElement>('[data-cancel-folder-selection]')
  const syncPrompt = () => {
    if (!readPrompt || draft.mode !== 'agent' || draft.phase !== 'editing')
      return
    const text = readPrompt()
    if (text !== draft.forms.agent.prompt)
      drafts.edit(draft.id, { prompt: text })
  }
  const handlePromptSend = (markdown: string) => {
    if (composing || openPicker() || document.querySelector('[popover]:popover-open'))
      return false
    if (markdown !== draft.forms.agent.prompt)
      drafts.edit(draft.id, { prompt: markdown })
    const button = container?.querySelector<HTMLButtonElement>('[data-testid="launch-agent"]')
    if (button && !button.disabled)
      button.click()
    // Keep the text in the editor until the launch is observed and the draft unmounts.
    return false
  }
  const statusText = () => {
    if (draft.phase === 'published')
      return 'Waiting for the workspace to show the new tab.'
    if (draft.phase === 'sending') {
      return draft.workspaceId
        ? 'Opening tab…'
        : 'Creating workspace and opening tab…'
    }
    return 'The Worker could not confirm the launch.'
  }
  createEffect(() => {
    if ((draft.implicit && !isOverlay()) || draft.phase !== 'editing' || compactView() || expandedInOverlay() || props.closing)
      return
    const mode = draft.mode
    const workersLoaded = registry?.loaded()
    if (mode === 'terminal' && workersLoaded === false)
      return
    queueMicrotask(() => {
      if (!container?.isConnected || (!isOverlay() && drafts.selected(draft.tileId) !== draft) || draft.mode !== mode || container.contains(document.activeElement))
        return
      if (mode === 'agent' && focusPrompt) {
        focusPrompt()
        return
      }
      const selector = {
        agent: '[data-testid="launcher-editor"] .ProseMirror',
        browser: 'input[aria-label="URL"]',
        file: '[data-testid="file-launch-action"]:enabled',
        terminal: '[data-testid="worker-select-menu-trigger"]:enabled',
      }[mode]
      const target = container.querySelector<HTMLElement>(selector)
        ?? (mode === 'terminal'
          ? container.querySelector<HTMLElement>('[data-testid="worker-setup-panel"] button:enabled, [data-testid="worker-setup-desktop-settings"]')
          : undefined)
      target?.focus()
    })
  })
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
      data-full={isOverlay()}
      data-draft-id={draft.id}
      role={expandedInOverlay()
        ? undefined
        : 'tabpanel'}
      id={expandedInOverlay()
        ? undefined
        : `launcher-${draft.id}`}
      aria-label={expandedInOverlay()
        ? undefined
        : draftTabLabel(draft)}
      aria-hidden={expandedInOverlay()
        ? 'true'
        : undefined}
      onKeyDown={(e) => {
        // ProseMirror's captureKeyDown unconditionally calls preventDefault() on
        // Escape (keyCode 27); allow Escape from the launcher editor unless a
        // popover (such as LinkPopover or CodeLanguagePopover) is open.
        const fromEditor = e.target instanceof Element && !!e.target.closest('[data-testid="launcher-editor"]')
        if (e.key === 'Escape' && (!e.defaultPrevented || fromEditor) && !e.isComposing && !document.querySelector('[popover]:popover-open')) {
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
        <Show
          when={!compactView()}
          fallback={(
            <div class={css.compactTile} data-testid="launcher-compact">
              <Show when={showCompactHeader()}>
                <div class={css.compactTileHeader}>
                  <h1 class={css.compactTileTitle}>
                    {draft.dirty
                      ? 'Local draft'
                      : 'New tab'}
                  </h1>
                </div>
              </Show>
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
                        {draft.dirty
                          ? 'Resume draft'
                          : 'New tab'}
                      </span>
                    </button>
                    <Show when={isTileDraft()}>
                      <Tooltip text="Close" ariaLabel>
                        <button type="button" class={css.headerIconAction} onClick={close}>
                          <Icon icon={X} size="sm" />
                        </button>
                      </Tooltip>
                    </Show>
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
                          launcher.changeMode(draft, choice.key)
                          openFullView()
                        }}
                      >
                        <Icon icon={MODE_ICONS[choice.key]} size="xs" />
                        <span>{choice.label}</span>
                      </button>
                    )}
                  </For>
                </div>
                <Show when={tileSize().height >= 160}>
                  <button
                    type="button"
                    class={css.headerAction}
                    data-testid="launcher-open-full"
                    onClick={openFullView}
                  >
                    <Icon icon={Maximize2} size="xs" />
                    <span>Open in full view</span>
                  </button>
                </Show>
              </Show>
            </div>
          )}
        >
          <>
            <div class={css.content}>
              <header class={css.header}>
                <div class={css.headerTitleGroup}>
                  <h1 class={css.heading}>New tab</h1>
                  <Show when={isTileDraft()}>
                    <span class={css.draftBadge}>Local draft</span>
                  </Show>
                </div>
                <Show when={showFullViewAction() || (!isOverlay() && isTileDraft())}>
                  <div class={css.headerActions}>
                    <Show when={showFullViewAction()}>
                      <button type="button" class={css.headerAction} onClick={openFullView}>
                        <Icon icon={Maximize2} size="xs" />
                        Full view
                      </button>
                    </Show>
                    <Show when={!isOverlay() && isTileDraft()}>
                      <Tooltip text="Close" ariaLabel>
                        <button type="button" class={css.headerIconAction} onClick={close}>
                          <Icon icon={X} size="sm" />
                        </button>
                      </Tooltip>
                    </Show>
                  </div>
                </Show>
              </header>
              <Show when={draft.review}>
                <div class={css.statusBanner} role="status">
                  <span>{draft.review}</span>
                  <button type="button" class={`outline ${css.compactActionButton}`} onClick={() => drafts.update(draft.id, { review: '' })}>Use this tile</button>
                </div>
              </Show>
              <Show when={draft.phase !== 'editing'}>
                <p class={css.statusBanner} role="status">{statusText()}</p>
              </Show>
              <Show when={form().error}><p class={css.alertBanner} role="alert">{form().error}</p></Show>
              <Show when={launcher.workspaceBlock(draft) && draft.phase === 'editing'}>
                <div>
                  <button type="button" class="outline" onClick={launcher.retry}>Refresh workspace</button>
                </div>
              </Show>
              <fieldset disabled={draft.phase !== 'editing'} class={css.form} onInput={() => drafts.edit(draft.id, {})}>
                <Show when={modes.length > 1}>
                  <PillGroup<LaunchMode> label="Tab type" options={modes} selectedKey={draft.mode} onSelect={mode => launcher.changeMode(draft, mode)} />
                </Show>
                <Show when={sharedParentDraft}>
                  {parent => <TabParentPicker draft={parent()} hideIssue={draft.mode !== 'file'} />}
                </Show>
                <Switch>
                  <Match when={draft.mode === 'agent'}>
                    {(() => {
                      onCleanup(() => {
                        syncPrompt()
                        readPrompt = undefined
                        focusPrompt = undefined
                      })
                      const promptSlot = (
                        <div
                          class={css.composerField}
                          onCompositionStart={() => { composing = true }}
                          onCompositionEnd={() => { composing = false }}
                        >
                          <MarkdownEditor
                            surface="launcher"
                            ariaLabel="Agent prompt"
                            disabled={draft.phase !== 'editing'}
                            disabledPlaceholder={statusText()}
                            suppressAutoFocus={() => (draft.implicit && !isOverlay()) || draft.phase !== 'editing' || props.closing === true}
                            initialMarkdown={untrack(() => draft.forms.agent.prompt)}
                            minHeight={PROMPT_MIN_HEIGHT_PX}
                            maxHeight={PROMPT_MAX_HEIGHT_PX}
                            placeholder="What would you like to do?"
                            onDocChange={syncPrompt}
                            onMarkdownChange={(markdown) => {
                              if (draft.phase === 'editing' && markdown !== draft.forms.agent.prompt)
                                drafts.edit(draft.id, { prompt: markdown })
                            }}
                            onSend={handlePromptSend}
                            imperative={{
                              contentRef: (get) => { readPrompt = get },
                              focusRef: (focus) => { focusPrompt = focus },
                            }}
                          />
                          <div class={css.composerHint}>
                            <span class={css.hint} data-testid="launcher-send-hint">
                              {formatLauncherSendHint(enterSends())}
                            </span>
                          </div>
                        </div>
                      )
                      return (
                        <Show
                          when={draft.origin.forkId}
                          fallback={(
                            <AgentLaunchFields
                              promptSlot={promptSlot}
                              launch={launcher.bind(draft, 'agent')}
                              parentOptions={sharedParent
                                ? undefined
                                : parentOptions}
                              repoGitStore={props.repoGitStore}
                              blockedReason={blocked}
                              onClose={close}
                              onCreate={(input, validate) => launcher.submit(draft, input, validate)}
                            />
                          )}
                        >
                          <Show
                            when={source()}
                            fallback={(
                              <>
                                <p class={css.alertBanner} role="alert">The source agent is no longer available in this workspace.</p>
                                {promptSlot}
                              </>
                            )}
                          >
                            {agent => (
                              <ForkLaunchFields
                                promptSlot={promptSlot}
                                focusedTabId={draft.origin.parentTabId}
                                launch={launcher.bind(draft, 'agent')}
                                source={agent()}
                                sourceActivity={props.activity(agent().id)}
                                tabs={tabs}
                                blockedReason={blocked}
                                repoGitStore={props.repoGitStore}
                                onCreate={(input, validate) => launcher.submit(draft, input, validate)}
                                onCancel={close}
                              />
                            )}
                          </Show>
                        </Show>
                      )
                    })()}
                  </Match>
                  <Match when={draft.mode === 'terminal'}>
                    <TerminalLaunchFields
                      launch={launcher.bind(draft, 'terminal')}
                      parentOptions={sharedParent
                        ? undefined
                        : parentOptions}
                      repoGitStore={props.repoGitStore}
                      blockedReason={blocked}
                      onClose={close}
                      onCreate={(input, validate) => launcher.submit(draft, input, validate)}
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
                          Open file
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
                      onClose={close}
                      onOpen={(choice) => {
                        const { workerId, networkWorkerId, url, workingDir, checkoutPinId } = draft.forms.browser
                        void launcher.submit(draft, undefined, () => untrack(() => {
                          const current = draft.forms.browser
                          const changed = current.workerId !== workerId || current.networkWorkerId !== networkWorkerId
                            || current.url !== url || current.workingDir !== workingDir || current.checkoutPinId !== checkoutPinId
                          return browserEndpointIssue(readOnlineWorkers(), choice.hostWorkerId, choice.networkWorkerId)
                            ?? (changed
                              ? 'The Browser settings changed. Review them before opening the tab.'
                              : undefined)
                        }))
                      }}
                    />
                  </Match>
                </Switch>
              </fieldset>
              <PendingLaunches launcher={launcher} />
            </div>
            <div class={css.bottomBand}>
              <TipOfTheDay />
              <footer class={css.footer} data-testid="launcher-footer">
                <div class={css.footerInner}>
                  <ThemeChooser
                    value={themeBinding.value()}
                    onChange={themeBinding.onChange}
                    showLabel={false}
                    compact
                    systemMode={themeStore.systemMode()}
                  />
                  <nav class={css.footerLinks} aria-label="Quick links">
                    <button type="button" class={css.footerLink} onClick={() => openPreferences('appearance')}>
                      Appearance
                    </button>
                    <button type="button" class={css.footerLink} onClick={() => openPreferences('devtools')}>
                      Dev tools
                    </button>
                    <a class={css.footerLink} href="https://leapmux.dev/" target="_blank" rel="noopener noreferrer">
                      Homepage
                      <Icon icon={ArrowUpRight} size="xs" class={css.footerExternalIcon} aria-hidden="true" />
                    </a>
                    <a class={css.footerLink} href="https://github.com/leapmux/leapmux" target="_blank" rel="noopener noreferrer">
                      GitHub
                      <Icon icon={ArrowUpRight} size="xs" class={css.footerExternalIcon} aria-hidden="true" />
                    </a>
                    <button type="button" class={css.footerLink} onClick={() => setShowAboutDialog(true)}>
                      About
                    </button>
                  </nav>
                </div>
              </footer>
            </div>
          </>
        </Show>
      </Show>
    </div>
  )
}
