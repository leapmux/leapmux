import type { Accessor, Component } from 'solid-js'
import type { LoadingMenuOption } from '~/components/common/LoadingMenu'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { createEffect, createMemo, createSignal, on, onCleanup, onMount, Show } from 'solid-js'
import { LabeledField } from '~/components/common/LabeledField'
import { LoadingMenu } from '~/components/common/LoadingMenu'
import { DialogFormFooter, WorkerDialogShell } from '~/components/shell/WorkerDialogShell'
import { formatErrorMessage } from '~/lib/errors'
import { shouldPrefetchOnline, workerInfoStore } from '~/stores/workerInfo.store'
import { profileNameError } from './browserProfiles'
import { browserUrlFromInput } from './BrowserToolbar'
import * as styles from './NewBrowserTabDialog.css'

/** What the New browser tab dialog opens. */
export interface NewBrowserTabChoice {
  /** The Worker that runs the browser. */
  hostWorkerId: string
  /**
   * The Worker whose network carries the tab's connections; empty when it is
   * the host's own network.
   */
  networkWorkerId: string
  /** The URL that the tab opens; empty opens about:blank. */
  url: string
  /**
   * The named profile of the host Worker that the tab runs in; empty for a
   * fresh, isolated context. A name that the host has not seen creates the
   * profile.
   */
  profile: string
}

export interface NewBrowserTabDialogProps {
  /** The Worker that the Browser item targeted: the first host and network. */
  initialWorkerId: string
  /** The online Workers of the account, which the two menus offer. */
  workers: Accessor<readonly Worker[]>
  /** Lists the named profiles of a Worker, for the Profile row. */
  listProfiles: (workerId: string) => Promise<readonly string[]>
  /** Open the tab. The dialog closes after it returns. */
  onOpen: (choice: NewBrowserTabChoice) => void
  onClose: () => void
}

const URL_ERROR_ID = 'new-browser-tab-url-error'
const PROFILE_ERROR_ID = 'new-browser-tab-profile-error'
const PROFILE_NAME_ERROR_ID = 'new-browser-tab-profile-name-error'

// The values of the Profile row besides the names of the profiles. A profile
// name starts with a lowercase letter or a digit, so neither can be one.
const FRESH_PROFILE = '_fresh'
const NEW_PROFILE = '_new'

/**
 * The **New browser tab** dialog: the Worker that runs the browser, the Worker
 * whose network its connections leave from, the profile that the browser runs
 * in, and the URL to open.
 *
 * The network follows the host until the user chooses one, so a user who only
 * moves the browser also moves its network, as a tab with no route does. When
 * the two differ, the URL resolves on the network Worker: `localhost` is that
 * Worker's machine.
 *
 * The Profile row lists the profiles of the host Worker, after **(fresh,
 * isolated)**, the default, and before **New profile...**, which asks for a
 * name. Another host lists its own profiles, and the row starts again at the
 * default.
 */
export const NewBrowserTabDialog: Component<NewBrowserTabDialogProps> = (props) => {
  // Read once: the caller's `<Show>` is keyed, so another target remounts the
  // dialog instead of moving the choice under the user.
  const initial = props.initialWorkerId
  const [hostWorkerId, setHostWorkerId] = createSignal(initial)
  const [chosenNetwork, setChosenNetwork] = createSignal<string | null>(null)
  const networkWorkerId = () => chosenNetwork() ?? hostWorkerId()
  const [urlText, setUrlText] = createSignal('')
  const [profileChoice, setProfileChoice] = createSignal(FRESH_PROFILE)
  const [newProfileName, setNewProfileName] = createSignal('')
  // The profiles of the host Worker: undefined while they load.
  const [profiles, setProfiles] = createSignal<readonly string[] | undefined>()
  const [profilesError, setProfilesError] = createSignal<string | null>(null)

  onMount(() => {
    if (initial)
      void workerInfoStore.fetchWorkerInfo(initial)
  })

  // Each host lists its own profiles. A list that arrives after the host
  // changed again, or after the dialog closed, is dropped.
  let disposed = false
  onCleanup(() => {
    disposed = true
  })
  createEffect(on(hostWorkerId, (host) => {
    setProfileChoice(FRESH_PROFILE)
    setProfiles(undefined)
    setProfilesError(null)
    if (!host)
      return
    props.listProfiles(host).then(
      (names) => {
        if (!disposed && hostWorkerId() === host)
          setProfiles(names)
      },
      (err: unknown) => {
        if (disposed || hostWorkerId() !== host)
          return
        setProfiles([])
        setProfilesError(formatErrorMessage(err, 'Cannot list the profiles of this Worker.'))
      },
    )
  }))

  const workerName = (id: string) => workerInfoStore.getName(id) || id

  const options = createMemo((): LoadingMenuOption[] =>
    props.workers().map(w => ({
      value: w.id,
      label: workerName(w.id),
    })))

  // The names of the other Workers arrive when a menu opens, as
  // `WorkerSelector` fetches them: one E2EE call per Worker, once a session.
  const prefetchNames = () => {
    for (const w of props.workers()) {
      if (shouldPrefetchOnline(w.id))
        void workerInfoStore.fetchWorkerInfo(w.id)
    }
  }

  /** The URL that the field asks for: empty for about:blank, or null when it names none. */
  const url = (): string | null => {
    const text = urlText().trim()
    if (!text)
      return ''
    return browserUrlFromInput(text)
  }
  const urlError = () => (url() === null
    ? 'Enter a URL, a host name, or a port, such as 5173.'
    : null)

  const profileOptions = createMemo((): LoadingMenuOption[] => [
    { value: FRESH_PROFILE, label: '(fresh, isolated)', pinned: true },
    ...(profiles() ?? []).map(name => ({ value: name, label: name })),
    { value: NEW_PROFILE, label: 'New profile...', pinned: true },
  ])

  /** The profile that the tab runs in: empty for none, or null when the new name is no profile name. */
  const profile = (): string | null => {
    const choice = profileChoice()
    if (choice === FRESH_PROFILE)
      return ''
    if (choice !== NEW_PROFILE)
      return choice
    const name = newProfileName().trim()
    return profileNameError(name) === undefined
      ? name
      : null
  }
  // Nothing is wrong with a name that the user has not started to type.
  const newProfileNameError = () => (profileChoice() === NEW_PROFILE && newProfileName() !== ''
    ? profileNameError(newProfileName().trim()) ?? null
    : null)

  const known = (id: string) => props.workers().some(w => w.id === id)
  const submitDisabled = () => !known(hostWorkerId()) || !known(networkWorkerId()) || url() === null || profile() === null

  const handleSubmit = (e: Event) => {
    e.preventDefault()
    const target = url()
    const chosenProfile = profile()
    if (submitDisabled() || target === null || chosenProfile === null)
      return
    const host = hostWorkerId()
    const network = networkWorkerId()
    props.onOpen({
      hostWorkerId: host,
      networkWorkerId: network === host
        ? ''
        : network,
      url: target,
      profile: chosenProfile,
    })
    props.onClose()
  }

  return (
    <WorkerDialogShell
      title="New browser tab"
      compact
      submitting={false}
      error={null}
      onClose={() => props.onClose()}
      onSubmit={handleSubmit}
      footer={(
        <DialogFormFooter
          submitLabel="Open"
          submitting={false}
          submitDisabled={submitDisabled()}
          onClose={() => props.onClose()}
        />
      )}
    >
      <div data-testid="new-browser-tab-dialog" class="vstack gap-4">
        <LabeledField label="Run the browser on">
          <LoadingMenu
            ariaLabel="Run the browser on"
            value={hostWorkerId()}
            onChange={setHostWorkerId}
            emptyLabel="No Workers online"
            placeholder="Select a Worker"
            options={options()}
            onOpen={prefetchNames}
            data-testid="new-browser-tab-host"
          />
        </LabeledField>
        <LabeledField label="Reach the network of">
          <LoadingMenu
            ariaLabel="Reach the network of"
            value={networkWorkerId()}
            onChange={setChosenNetwork}
            emptyLabel="No Workers online"
            placeholder="Select a Worker"
            options={options()}
            onOpen={prefetchNames}
            data-testid="new-browser-tab-network"
          />
        </LabeledField>
        <LabeledField label="Profile" error={profilesError()} errorId={PROFILE_ERROR_ID}>
          <LoadingMenu
            ariaLabel="Profile"
            value={profileChoice()}
            onChange={setProfileChoice}
            {...(profiles() === undefined
              ? { loadingLabel: 'Loading profiles...' }
              : {})}
            emptyLabel="No profiles"
            options={profileOptions()}
            data-testid="new-browser-tab-profile"
          />
        </LabeledField>
        <Show when={profileChoice() === NEW_PROFILE}>
          <LabeledField label="Profile name" error={newProfileNameError()} errorId={PROFILE_NAME_ERROR_ID}>
            <input
              type="text"
              aria-label="Profile name"
              aria-invalid={newProfileNameError() !== null}
              {...(newProfileNameError() !== null
                ? { 'aria-describedby': PROFILE_NAME_ERROR_ID }
                : {})}
              placeholder="work"
              autocomplete="off"
              spellcheck={false}
              value={newProfileName()}
              onInput={e => setNewProfileName(e.currentTarget.value)}
              data-testid="new-browser-tab-profile-name"
            />
          </LabeledField>
        </Show>
        <LabeledField label="URL" error={urlError()} errorId={URL_ERROR_ID}>
          <input
            type="text"
            aria-label="URL"
            aria-invalid={urlError() !== null}
            {...(urlError() !== null
              ? { 'aria-describedby': URL_ERROR_ID }
              : {})}
            placeholder="http://localhost:5173 (empty opens a blank page)"
            autocomplete="off"
            spellcheck={false}
            value={urlText()}
            onInput={e => setUrlText(e.currentTarget.value)}
            data-testid="new-browser-tab-url"
          />
        </LabeledField>
        <Show when={networkWorkerId() !== hostWorkerId() && known(networkWorkerId())}>
          <p class={styles.networkNote} data-testid="new-browser-tab-network-note">
            {`The URL resolves on ${workerName(networkWorkerId())}: localhost is that Worker's machine.`}
          </p>
        </Show>
      </div>
    </WorkerDialogShell>
  )
}
