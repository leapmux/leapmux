import type { Component } from 'solid-js'
import type { Launcher } from './useLauncher'
import type { AgentActivityState } from '~/generated/proto/leapmux/v1/agent_pb'
import type { DraftTab, LaunchMode } from '~/stores/draftTabs.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { TabView } from '~/stores/tabView'
import { createEffect, createMemo, createSignal, For, Match, Show, Switch, untrack } from 'solid-js'
import { BrowserLaunchFields } from '~/components/browser/BrowserLaunchFields'
import { PillGroup } from '~/components/common/PillGroup'
import { usePreferences } from '~/context/PreferencesContext'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { copyTextToClipboard } from '~/lib/clipboard'
import { AgentLaunchFields } from './AgentLaunchFields'
import { ForkLaunchFields } from './ForkLaunchFields'
import * as css from './TabLauncher.css'
import { TerminalLaunchFields } from './TerminalLaunchFields'

export function launchShortcut(e: KeyboardEvent, plain: boolean, text: string, popup: boolean) {
  if (e.key !== 'Enter' || e.repeat || e.isComposing || e.keyCode === 229 || e.shiftKey || e.altKey || popup || !text.trim())
    return false
  return plain
    ? !e.ctrlKey && !e.metaKey
    : e.ctrlKey || e.metaKey
}

const modes = [
  { key: 'agent', label: 'Agent' },
  { key: 'terminal', label: 'Terminal' },
  { key: 'browser', label: 'Browser' },
] as const

export const TabLauncher: Component<{
  launcher: Launcher
  draft: DraftTab
  view: TabView
  repoGitStore: ReturnType<typeof createRepoGitStore>
  activity: (id: string) => AgentActivityState | undefined
}> = (props) => {
  const prefs = usePreferences()
  const registry = useWorkerRegistry()
  // The keyed launcher owns one draft for its entire lifetime.
  const { draft, launcher } = untrack(() => ({ draft: props.draft, launcher: props.launcher }))
  const { drafts } = launcher
  const [full, setFull] = createSignal(false)
  const online = createMemo(() => registry?.workers().filter(w => w.online) ?? [])
  const form = () => draft.forms[draft.mode]
  const tabs = () => props.view.forWorkspace(draft.workspaceId)
  const source = () => {
    const tab = draft.origin.forkId
      ? props.view.getAgentTab(draft.origin.forkId)
      : undefined
    return tab?.workspaceId === draft.workspaceId && tab.workerId === draft.origin.workerId
      ? tab
      : undefined
  }
  const close = () => launcher.close(draft)
  const blocked = () => launcher.blocked(draft)
  const enterSends = () => prefs.enterKeyMode() === 'enter-sends'
  const options = () => draft.origin.parentTabId
    ? [
        ...modes,
        { key: 'file', label: 'File' },
      ] as const
    : modes
  const parentOptions = () => ({
    tabs,
    defaultParentId: form().parentTabId || undefined,
    initialPlacement: form().parentTabId
      ? 'child' as const
      : 'top-level' as const,
  })
  let container: HTMLDivElement | undefined
  let composing = false
  const openPicker = () => container?.querySelector<HTMLButtonElement>('[data-cancel-folder-selection]')
  const keydown = (event: KeyboardEvent) => {
    if (composing || openPicker() || !launchShortcut(event, enterSends(), draft.forms.agent.prompt, !!document.querySelector('[popover]:popover-open')))
      return
    event.preventDefault()
    const button = container?.querySelector<HTMLButtonElement>('[data-testid="launch-agent"]')
    if (button && !button.disabled)
      button.click()
  }
  createEffect(() => {
    if (draft.implicit || draft.phase !== 'editing')
      return
    const mode = draft.mode
    queueMicrotask(() => {
      if (!container?.isConnected || drafts.selected(draft.tileId) !== draft || container.contains(document.activeElement))
        return
      container.querySelector<HTMLElement>(mode === 'agent'
        ? 'textarea'
        : mode === 'browser'
          ? 'input[aria-label="URL"]'
          : '[data-testid="worker-select-menu"]')?.focus()
    })
  })
  return (
    <div
      class={css.panel}
      ref={container}
      data-testid="tab-launcher"
      data-menu-container=""
      data-full={full()}
      data-draft-id={draft.id}
      role="tabpanel"
      id={`launcher-${draft.id}`}
      aria-label="New tab"
      onKeyDown={(e) => {
        if (e.key === 'Escape' && !e.defaultPrevented && !e.isComposing && !document.querySelector('[popover]:popover-open')) {
          const picker = openPicker()
          if (picker) {
            e.preventDefault()
            e.stopPropagation()
            picker.click()
            return
          }
          // Otherwise the same Escape can cancel the dialog we just opened.
          if (!full() && draft.implicit)
            return
          e.preventDefault()
          e.stopPropagation()
          if (full())
            setFull(false)
          else
            close()
        }
      }}
    >
      <div class={css.content}>
        <div class={css.line}>
          <strong>New tab</strong>
          <span class={css.hint}>Local draft</span>
          <button type="button" class="outline" onClick={() => setFull(v => !v)}>
            {full()
              ? 'Return to tile'
              : 'Full view'}
          </button>
          <Show when={!draft.implicit}><button type="button" class="outline" onClick={close}>Close</button></Show>
        </div>
        <Show when={draft.review}>
          <p role="status">{draft.review}</p>
          <button type="button" onClick={() => drafts.update(draft.id, { review: '' })}>Use this tile</button>
        </Show>
        <Show when={draft.phase !== 'editing'}>
          <p role="status">
            {draft.phase === 'published'
              ? 'Waiting for the workspace to show the new tab.'
              : draft.phase === 'sending'
                ? 'Opening tab…'
                : 'The Worker could not confirm the launch.'}
          </p>
        </Show>
        <Show when={form().error}><p role="alert">{form().error}</p></Show>
        <Show when={blocked() && draft.phase === 'editing'}>
          <button type="button" class="outline" onClick={launcher.retry}>Refresh workspace</button>
        </Show>
        <fieldset disabled={draft.phase !== 'editing'} class={css.form} onInput={() => drafts.edit(draft.id, {})}>
          <PillGroup<LaunchMode> label="Tab type" options={options()} selectedKey={draft.mode} onSelect={mode => launcher.changeMode(draft, mode)} />
          <Switch>
            <Match when={draft.mode === 'agent'}>
              <textarea
                class={css.prompt}
                rows={4}
                placeholder="What would you like to do?"
                aria-label="Agent prompt"
                data-testid="launcher-prompt"
                value={draft.forms.agent.prompt}
                onInput={e => drafts.edit(draft.id, { prompt: e.currentTarget.value })}
                onCompositionStart={() => { composing = true }}
                onCompositionEnd={() => { composing = false }}
                onKeyDown={keydown}
              />
              <span class={css.hint}>
                {enterSends()
                  ? 'Enter to send · Shift + Enter for a new line'
                  : 'Cmd / Ctrl + Enter to send · Enter for a new line'}
              </span>
              <Show
                when={draft.origin.forkId}
                fallback={(
                  <AgentLaunchFields
                    launch={launcher.bind(draft, 'agent')}
                    parentOptions={parentOptions()}
                    repoGitStore={props.repoGitStore}
                    blockedReason={blocked}
                    onClose={close}
                    onCreate={input => launcher.submit(draft, input)}
                  />
                )}
              >
                <Show when={source()} fallback={<p role="alert">The source agent is no longer available in this workspace.</p>}>
                  {agent => (
                    <ForkLaunchFields
                      focusedTabId={draft.origin.parentTabId}
                      launch={launcher.bind(draft, 'agent')}
                      source={agent()}
                      sourceActivity={props.activity(agent().id)}
                      tabs={tabs}
                      blockedReason={blocked}
                      repoGitStore={props.repoGitStore}
                      onCreate={input => launcher.submit(draft, input)}
                      onCancel={close}
                    />
                  )}
                </Show>
              </Show>
            </Match>
            <Match when={draft.mode === 'terminal'}>
              <TerminalLaunchFields
                launch={launcher.bind(draft, 'terminal')}
                parentOptions={parentOptions()}
                repoGitStore={props.repoGitStore}
                blockedReason={blocked}
                onClose={close}
                onCreate={input => launcher.submit(draft, input)}
              />
            </Match>
            <Match when={draft.mode === 'browser'}>
              <Show when={blocked()}>{reason => <p role="alert">{reason()}</p>}</Show>
              <BrowserLaunchFields
                launch={launcher.bind(draft, 'browser')}
                workers={online}
                blocked={!!blocked()}
                onClose={close}
                onOpen={(choice) => {
                  drafts.edit(draft.id, { workerId: choice.hostWorkerId, url: choice.url, networkWorkerId: choice.networkWorkerId })
                  void launcher.submit(draft)
                }}
              />
            </Match>
          </Switch>
        </fieldset>
        <Show when={drafts.pending().length}>
          <h3>Pending launches</h3>
          <For each={drafts.pending()}>
            {pending => (
              <div class={css.line}>
                <span class={css.path}>
                  {pending.forms[pending.mode].workingDir || 'Scratch'}
                  {' '}
                  ·
                  {' '}
                  {pending.workspaceId}
                  {' '}
                  ·
                  {' '}
                  {pending.preparedTabId}
                </span>
                <Show when={launcher.workspaceBlock(pending)}>{reason => <span role="status">{reason()}</span>}</Show>
                <button
                  type="button"
                  disabled={pending.phase !== 'pending' || !!launcher.workspaceBlock(pending)}
                  onClick={() => void drafts.recoverAttempt(pending.id)}
                >
                  Retry same launch
                </button>
              </div>
            )}
          </For>
        </Show>
        <For each={drafts.recoveredText()}>
          {row => (
            <div>
              <p>The workspace was deleted. This text remains in this window until you reload.</p>
              <textarea readOnly value={row.text} aria-label="Recovered draft" />
              <button type="button" onClick={() => void copyTextToClipboard(row.text)}>Copy text</button>
              <button type="button" onClick={() => drafts.discardText(row.id)}>Discard</button>
            </div>
          )}
        </For>
      </div>
    </div>
  )
}
