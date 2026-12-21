import type { Component } from 'solid-js'
import type { StoredSecretsActions } from './storedSecrets'
import type { AgentStoredSecret } from '~/generated/proto/leapmux/v1/agent_pb'
import { createSignal, For, Match, onCleanup, onMount, Show, Switch, untrack } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { Dialog } from '~/components/common/Dialog'
import { AgentSecretScope } from '~/generated/proto/leapmux/v1/agent_pb'
import { createTrustScopedConfirm } from '~/hooks/createTrustScopedConfirm'
import { formatErrorMessage } from '~/lib/errors'
import { errorText } from '~/styles/shared.css'
import { storedSecretKey, storedSecretScopeLabel } from './storedSecrets'
import * as styles from './StoredSecretsDialog.css'

interface StoredSecretsDialogProps {
  /** The name of the agent's provider, such as "OpenCode". */
  providerLabel: string
  actions: StoredSecretsActions
  onClose: () => void
}

/**
 * The secrets that the runtime of an agent stores for the agent's shell
 * commands, by name and scope, with a removal for each. No value reaches the
 * browser: the Worker states names and scopes only.
 *
 * A removal asks for confirmation first. A failed removal keeps the
 * confirmation open with its reason, so the user can try again or cancel.
 */
export const StoredSecretsDialog: Component<StoredSecretsDialogProps> = (props) => {
  // A prop update cannot move an open dialog to another agent.
  const actions = untrack(() => props.actions)
  const providerLabel = untrack(() => props.providerLabel)
  const [secrets, setSecrets] = createSignal<readonly AgentStoredSecret[]>()
  const [loading, setLoading] = createSignal(true)
  const [loadError, setLoadError] = createSignal('')
  let alive = true
  let loadGeneration = 0
  onCleanup(() => {
    alive = false
  })

  const load = async () => {
    const generation = ++loadGeneration
    setLoading(true)
    setLoadError('')
    try {
      const listed = await actions.list()
      if (alive && generation === loadGeneration)
        setSecrets(listed)
    }
    catch (error) {
      if (alive && generation === loadGeneration)
        setLoadError(formatErrorMessage(error, 'The stored secrets could not be listed.'))
    }
    finally {
      if (alive && generation === loadGeneration)
        setLoading(false)
    }
  }
  onMount(() => {
    void load()
  })

  const listed = (secret: AgentStoredSecret) =>
    secrets()?.some(candidate => storedSecretKey(candidate) === storedSecretKey(secret)) ?? false

  const removal = createTrustScopedConfirm<{ secret: AgentStoredSecret }>({
    run: async ({ secret }) => {
      await actions.remove(secret)
      if (!alive)
        return
      setSecrets(current => current?.filter(candidate => storedSecretKey(candidate) !== storedSecretKey(secret)))
      // The store can change outside this dialog, such as through a new
      // request of the agent, so the list reads it again.
      void load()
    },
    errorFallback: 'The secret could not be removed. Try again.',
    stillValid: ({ secret }) => listed(secret),
  })

  // The confirmation is a sibling of the dialog, not a child: the dialog
  // handles the keys of each element inside it, such as an Enter.
  return (
    <>
      <Dialog title="Stored secrets" onClose={() => props.onClose()} data-testid="stored-secrets-dialog">
        <section>
          <p>
            {providerLabel}
            {' '}
            stores these secrets and sets them in the environment of the agent's shell commands. LeapMux shows their names, never their values.
          </p>
          <Switch>
            <Match when={loadError()}>
              <p class={errorText} role="alert" data-testid="stored-secrets-load-error">{loadError()}</p>
              <button type="button" class="outline" disabled={loading()} onClick={() => { void load() }} data-testid="stored-secrets-retry">Try Again</button>
            </Match>
            <Match when={secrets() === undefined}>
              <p role="status" data-testid="stored-secrets-loading">Loading the stored secrets…</p>
            </Match>
            <Match when={secrets()?.length === 0}>
              <p class={styles.empty} data-testid="stored-secrets-empty">
                {providerLabel}
                {' '}
                stores no secrets for this agent.
              </p>
            </Match>
            <Match when={secrets()}>
              {list => (
                <ul class={styles.list} data-testid="stored-secrets-list">
                  <For each={list()}>
                    {secret => (
                      <li class={styles.row} data-testid="stored-secret-row" data-secret-name={secret.name} data-secret-scope={AgentSecretScope[secret.scope]}>
                        <code class={styles.name}>{secret.name}</code>
                        <span class={styles.scope}>{storedSecretScopeLabel(secret.scope)}</span>
                        <button
                          type="button"
                          class="outline small"
                          data-variant="danger"
                          disabled={removal.busy()}
                          onClick={() => removal.open({ secret })}
                          data-testid="stored-secret-remove"
                        >
                          Remove…
                        </button>
                      </li>
                    )}
                  </For>
                </ul>
              )}
            </Match>
          </Switch>
        </section>
        <footer class={actionsFooter}>
          <button type="button" onClick={() => props.onClose()} data-testid="stored-secrets-close">Done</button>
        </footer>
      </Dialog>

      <Show when={removal.target()} keyed>
        {target => (
          <ConfirmDialog
            title={`Remove ${target.secret.name}?`}
            danger
            busy={removal.busy()}
            confirmLabel="Remove"
            confirmTestId="confirm-remove-stored-secret"
            data-testid="remove-stored-secret-dialog"
            onConfirm={() => void removal.confirm(target)}
            onCancel={() => removal.close(target)}
          >
            <p>
              {providerLabel}
              {' '}
              deletes the stored value of
              {' '}
              <strong>{target.secret.name}</strong>
              {target.secret.scope === AgentSecretScope.GLOBAL
                ? ' for every project. Shell commands in every project no longer receive it.'
                : ' for this project. Shell commands of this project no longer receive it.'}
            </p>
            <Show when={removal.error()}>
              <p class={errorText} role="alert" data-testid="remove-stored-secret-error">{removal.error()}</p>
            </Show>
          </ConfirmDialog>
        )}
      </Show>
    </>
  )
}
