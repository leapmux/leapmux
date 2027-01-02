import type { Component } from 'solid-js'
import type { ConfigurationHandle } from './AutomationDialog'
import type { AutomationFormTarget, AutomationRef, AutomationView } from './automationShell'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import { batch, createEffect, createMemo, createSignal, on, onCleanup, Show, untrack } from 'solid-js'
import { Portal } from 'solid-js/web'
import { ClippedText } from '~/components/common/ClippedText'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { NoticeBox } from '~/components/common/NoticeBox'
import { PillGroup } from '~/components/common/PillGroup'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { AutomationNews } from '~/generated/proto/leapmux/v1/automation_pb'
import { showHiddenCharacters } from '~/lib/hiddenCharacters'
import { automationsStore } from '~/stores/automations.store'
import { isAutomationDeleting, offlineText } from './automationActions'
import { ConnectedForm } from './AutomationFormHost'
import { AutomationVersions } from './AutomationReviewDialog'
import { AutomationRuns } from './AutomationRunsDialog'
import { isAutomationArchived, knownAutomation } from './automationShell'
import * as styles from './automationTab.css'

export interface AutomationTabViewProps {
  automation: AutomationRef
  visible: boolean
  repoGitStore: ReturnType<typeof createRepoGitStore>
  registerCloseGuard: (guard: () => Promise<boolean>) => () => void
  target?: { view: AutomationView, nonce: number } | undefined
}

/** Each tab follows one saved Automation. A new request can select the same view again. */
export const AutomationTabView: Component<AutomationTabViewProps> = (props) => {
  const registry = useWorkerRegistry()
  const known = createMemo(() => knownAutomation(props.automation))
  const deleted = () => known()?.automation.news === AutomationNews.DELETED
    || (!known() && automationsStore.knowsListOf(props.automation.workerId))
  const unavailable = () => {
    if (deleted())
      return 'This Automation was deleted.'
    if (isAutomationDeleting(props.automation.automationId))
      return 'Deleting Automation…'
    const { workerId } = props.automation
    const online = known()?.online ?? registry?.workers().find(worker => worker.id === workerId)?.online
    return online === false ? offlineText(workerId) : undefined
  }
  const title = () => showHiddenCharacters(known()?.automation.name || props.automation.name)
  const archived = () => isAutomationArchived(props.automation.workspaceId, known()?.automation)
  const [selectedView, setView] = createSignal<AutomationView>(untrack(() => props.target?.view ?? 'runs'))
  const view = () => archived() ? 'runs' : selectedView()
  createEffect(on(createMemo(() => props.target?.nonce), () => {
    if (props.target)
      setView(props.target.view)
  }))

  // Mount each view on first use. Keep its elements, scroll position and selection while hidden.
  const active = (name: AutomationView) => props.visible && view() === name
  const runs = createMemo(visited => visited || active('runs'), false)
  const versions = createMemo(visited => visited || active('versions'), false)
  const [draft, setDraft] = createSignal<AutomationFormTarget>()
  let editor: ConfigurationHandle | undefined
  createEffect(() => {
    if (!draft() && active('edit') && known()?.online && !unavailable())
      setDraft({ ...props.automation, kind: 'edit' })
  })
  const finish = () => batch(() => {
    if (view() === 'edit')
      setView('runs')
    setDraft(undefined)
  })

  // A restore or another client can change the saved version. Keep a draft on its original revision.
  createEffect(on(createMemo(() => known()?.automation.revision), () => {
    if (editor && !editor.saving() && !editor.isChanged())
      setDraft(undefined)
  }, { defer: true }))

  const [pending, setPending] = createSignal<(discard: boolean) => void>()
  const answer = (discard: boolean) => {
    const resolve = pending()
    setPending(undefined)
    resolve?.(discard)
  }
  const canClose = (): Promise<boolean> => {
    if (editor?.saving() || pending())
      return Promise.resolve(false)
    if (!editor?.isChanged())
      return Promise.resolve(true)
    return new Promise(resolve => setPending(() => resolve))
  }
  createEffect(() => onCleanup(props.registerCloseGuard(canClose)))
  onCleanup(() => answer(false))

  return (
    <div class={styles.tab} data-testid="automation-tab" hidden={!props.visible}>
      <header class={styles.header}>
        <h2 class={styles.title}>
          <ClippedText text={title()} focusWhenClipped />
        </h2>
        <Show when={!archived()}>
          <PillGroup<AutomationView>
            label="Automation View"
            small
            options={[
              { key: 'runs', label: 'Runs' },
              { key: 'edit', label: 'Configuration' },
              { key: 'versions', label: 'Versions' },
            ]}
            selectedKey={view()}
            onSelect={setView}
          />
        </Show>
      </header>
      <Show when={(!known() || deleted()) && !(view() === 'edit' && draft())}>
        <NoticeBox warning={!!unavailable()}>{unavailable() ?? 'Loading…'}</NoticeBox>
      </Show>
      <div class={styles.panel} hidden={view() !== 'runs'}>
        <Show when={runs() && known() && !deleted()}>
          <AutomationRuns automation={props.automation} visible={active('runs')} onEdit={() => setView('edit')} />
        </Show>
      </div>
      <div class={styles.configuration} data-testid="automation-configuration" hidden={view() !== 'edit'}>
        <Show when={!draft() && known() && !deleted() && unavailable()}>
          {text => <NoticeBox warning>{text()}</NoticeBox>}
        </Show>
        <Show when={draft()} keyed>
          {target => (
            <ConnectedForm
              target={target}
              repoGitStore={props.repoGitStore}
              tab={{
                visible: active('edit'),
                unavailable: archived() ? 'This workspace is archived.' : unavailable(),
                handleRef: (handle) => { editor = handle },
              }}
              onClose={finish}
            />
          )}
        </Show>
      </div>
      <div class={styles.panel} hidden={view() !== 'versions'}>
        <Show when={versions() && known()}>
          {current => <AutomationVersions known={current()} />}
        </Show>
      </div>
      <Show when={pending()}>
        <Portal>
          <ConfirmDialog
            title="Discard Your Changes"
            confirmLabel="Discard"
            cancelLabel="Keep Editing"
            onConfirm={() => answer(true)}
            onCancel={() => answer(false)}
          >
            <p>{`You did not save your changes to ${title()}.`}</p>
          </ConfirmDialog>
        </Portal>
      </Show>
    </div>
  )
}
