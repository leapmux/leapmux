import type { Component } from 'solid-js'
import { createSignal, For, Show } from 'solid-js'
import { workerBrowser } from '~/api/workerRpc'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Dialog } from '~/components/common/Dialog'
import { NoticeBox } from '~/components/common/NoticeBox'
import { Tooltip } from '~/components/common/Tooltip'
import { browserProfilesStore } from '~/stores/browserProfiles.store'
import * as styles from './ManageBrowserProfilesDialog.css'

export const ManageBrowserProfilesDialog: Component<{
  workerId: string
  workerName: string
  onClose: () => void
}> = (props) => {
  const [newName, setNewName] = createSignal('')
  const [editId, setEditId] = createSignal('')
  const [editName, setEditName] = createSignal('')
  const [deleteId, setDeleteId] = createSignal('')
  const [busy, setBusy] = createSignal(false)
  const [error, setError] = createSignal('')

  async function update(operation: () => Promise<unknown>, finish: () => void): Promise<void> {
    if (busy())
      return
    setBusy(true)
    setError('')
    try {
      await operation()
      finish()
      await browserProfilesStore.refresh(props.workerId)
    }
    catch (err) {
      setError(err instanceof Error ? err.message : 'Could not save the browser profile')
    }
    finally {
      setBusy(false)
    }
  }

  return (
    <Dialog title={`Browser Profiles · ${props.workerName}`} class={styles.dialog} busy={busy()} onClose={props.onClose} data-testid="manage-browser-profiles">
      <section class={styles.content}>
        <p class={styles.description}>Keep cookies and sign-ins on this Worker. Each profile can be open in one tab at a time.</p>
        <form
          class={styles.createRow}
          onSubmit={(event) => {
            event.preventDefault()
            event.stopPropagation()
            const name = newName().trim()
            if (name)
              void update(() => workerBrowser.createBrowserProfile(props.workerId, { name }), () => setNewName(''))
          }}
        >
          <input class={styles.field} aria-label="New profile name" placeholder="New profile name" value={newName()} disabled={busy()} onInput={event => setNewName(event.currentTarget.value)} />
          <button type="submit" disabled={busy() || !newName().trim()}>Create Profile</button>
        </form>
        <Show when={error() || browserProfilesStore.error(props.workerId)}>
          {message => <NoticeBox warning>{message()}</NoticeBox>}
        </Show>
        <div class={styles.list}>
          <For each={browserProfilesStore.get(props.workerId)}>
            {profile => (
              <section class={styles.profile} aria-label={profile.name}>
                <Show
                  when={editId() === profile.id}
                  fallback={(
                    <>
                      <div class={styles.details}>
                        <strong class={styles.profileName}>{profile.name}</strong>
                        <span class={styles.profileStatus}>{profile.activeTabId ? 'In use' : 'Idle'}</span>
                      </div>
                      <button
                        type="button"
                        class="outline small"
                        disabled={busy()}
                        onClick={() => {
                          setDeleteId('')
                          setEditId(profile.id)
                          setEditName(profile.name)
                        }}
                      >
                        Rename
                      </button>
                      <Tooltip text={profile.activeTabId ? 'Close the tab that uses this profile to delete it.' : ''}>
                        <button type="button" class="outline small" disabled={busy() || !!profile.activeTabId} onClick={() => setDeleteId(profile.id)}>Delete</button>
                      </Tooltip>
                    </>
                  )}
                >
                  <input class={styles.field} aria-label="Profile name" value={editName()} disabled={busy()} onInput={event => setEditName(event.currentTarget.value)} />
                  <button type="button" class="outline small" onClick={() => setEditId('')}>Cancel</button>
                  <button
                    type="button"
                    class="small"
                    disabled={busy() || !editName().trim()}
                    onClick={() => {
                      void update(() => workerBrowser.updateBrowserProfile(props.workerId, { profileId: profile.id, name: editName().trim() }), () => setEditId(''))
                    }}
                  >
                    Save
                  </button>
                </Show>
                <Show when={deleteId() === profile.id}>
                  <NoticeBox
                    warning
                    actions={(
                      <>
                        <button type="button" class="outline small" onClick={() => setDeleteId('')}>Cancel</button>
                        <button
                          type="button"
                          class="small"
                          disabled={busy() || !!profile.activeTabId}
                          onClick={() => {
                            void update(() => workerBrowser.deleteBrowserProfile(props.workerId, { profileId: profile.id }), () => setDeleteId(''))
                          }}
                        >
                          Delete Profile
                        </button>
                      </>
                    )}
                  >
                    Deleting this profile removes its saved cookies and site data.
                  </NoticeBox>
                </Show>
              </section>
            )}
          </For>
        </div>
        <NoticeBox>Persistent profiles save sign-ins on this Worker until you delete the profile.</NoticeBox>
      </section>
      <footer class={actionsFooter}>
        <button type="button" class="outline" disabled={busy()} onClick={() => props.onClose()}>Close</button>
      </footer>
    </Dialog>
  )
}
