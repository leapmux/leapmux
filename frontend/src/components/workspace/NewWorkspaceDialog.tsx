import type { Component } from 'solid-js'
import type { WorkspaceCreationInput } from '~/components/shell/useWorkspaceCreation'
import { createSignal, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Dialog } from '~/components/common/Dialog'
import { PathTail } from '~/components/common/PathTail'
import { TitleInput } from '~/components/shell/TitleInput'
import { createTitleState } from '~/hooks/createTitleState'
import { generateSlug } from '~/lib/wordSlugs'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { errorText } from '~/styles/shared.css'
import * as styles from './NewWorkspaceDialog.css'

interface NewWorkspaceDialogProps extends Omit<WorkspaceCreationInput, 'title' | 'pin'> {
  onCreate: (input: WorkspaceCreationInput) => Promise<boolean>
  onClose: () => void
  onRefresh: () => void
  sectionName: string
  submitting: boolean
  uncertain: boolean
  error: string | null
}

export const NewWorkspaceDialog: Component<NewWorkspaceDialogProps> = (props) => {
  const title = createTitleState(() => generateSlug(3, { format: 'title' }))
  const [pin, setPin] = createSignal(false)
  const [abandon, setAbandon] = createSignal(false)
  let field!: HTMLInputElement
  const close = () => {
    if (props.uncertain) {
      setAbandon(true)
      return false
    }
    props.onClose()
    return true
  }
  return (
    <Dialog title="New workspace" busy={props.submitting} onClose={close} initialFocus={() => field}>
      <form
        on:keydown={(event) => {
          if (event.key === 'Enter' && (event.isComposing || event.repeat))
            event.preventDefault()
        }}
        onSubmit={(event) => {
          event.preventDefault()
          if (props.submitting || title.error() || abandon())
            return
          void props.onCreate({
            title: title.cleaned(),
            targetSectionId: props.targetSectionId,
            startPoint: props.startPoint,
            mode: props.mode,
            pin: pin(),
          })
        }}
      >
        <section class="vstack gap-3">
          <div class={styles.sectionMeta}>{props.sectionName}</div>
          <fieldset class={styles.fieldset} disabled={props.submitting || props.uncertain}>
            <div class="vstack gap-1">
              <TitleInput
                state={title}
                inputRef={(el) => {
                  field = el
                  el.addEventListener('focus', () => el.select(), { once: true })
                }}
              />
              <small class={styles.helperText}>The Hub can read this title.</small>
            </div>
            <Show when={props.startPoint.kind === 'repo' && props.startPoint} keyed>
              {repo => (
                <div class={styles.repoSection}>
                  <div class={styles.repoPath} data-testid="new-workspace-repo-path">
                    <PathTail path={repo.gitToplevel} mutedPrefix strongName tooltip />
                    {' '}
                    <span class={styles.repoWorker}>
                      on
                      {' '}
                      {workerInfoStore.getName(repo.workerId) || repo.workerId}
                    </span>
                  </div>
                  <label class={styles.pinToggle}>
                    <input class={styles.pinCheckbox} type="checkbox" checked={pin()} onChange={event => setPin(event.currentTarget.checked)} />
                    Pin this checkout
                  </label>
                </div>
              )}
            </Show>
          </fieldset>
          <Show when={props.error}><div role="alert" class={errorText}>{props.error}</div></Show>
          <Show when={abandon()}>
            <p role="alert" class={styles.abandonNotice}>The Hub may have created this workspace. Closing loses the option to retry the same request.</p>
          </Show>
        </section>
        <footer class={actionsFooter}>
          <Show
            when={!abandon()}
            fallback={(
              <>
                <button type="button" class="outline" onClick={() => setAbandon(false)}>Keep editing</button>
                <button type="button" class="outline" data-variant="danger" onClick={() => props.onClose()}>Abandon retry</button>
              </>
            )}
          >
            <button type="button" class="outline" disabled={props.submitting} onClick={close}>Cancel</button>
            <Show when={props.uncertain}>
              <button type="button" class="outline" onClick={() => props.onRefresh()}>Refresh list</button>
            </Show>
            <button type="submit" disabled={props.submitting || Boolean(title.error())}>
              {props.submitting
                ? 'Creating...'
                : props.uncertain ? 'Retry same creation' : 'Create'}
            </button>
          </Show>
        </footer>
      </form>
    </Dialog>
  )
}
