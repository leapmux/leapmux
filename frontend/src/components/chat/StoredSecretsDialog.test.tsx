/// <reference types="vitest/globals" />
import type { StoredSecretsActions } from './storedSecrets'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { AgentStoredSecret } from '~/generated/proto/leapmux/v1/agent_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentSecretScope, AgentStoredSecretSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { deferred } from '~/test-support/async'
import { StoredSecretsDialog } from './StoredSecretsDialog'

const authState = vi.hoisted(() => ({
  setUserId: undefined as undefined | ((id: string | undefined) => void),
  scope: undefined as undefined | (() => WorkerTrustScope),
}))
vi.mock('~/context/AuthContext', async () => {
  const { createTestWorkerTrustState } = await import('~/test-support/workerTrust')
  const state = createTestWorkerTrustState()
  authState.scope = state.scope
  authState.setUserId = state.setUserId
  return {
    useAuth: () => ({ workerTrustScope: state.scope }),
  }
})

beforeEach(() => {
  authState.setUserId?.('user-1')
})

function secret(name: string, scope: AgentSecretScope): AgentStoredSecret {
  return create(AgentStoredSecretSchema, { name, scope })
}

const projectKey = secret('API_KEY', AgentSecretScope.PROJECT)
const globalKey = secret('API_KEY', AgentSecretScope.GLOBAL)
const otherKey = secret('OTHER_KEY', AgentSecretScope.GLOBAL)

function renderDialog(actions: Partial<StoredSecretsActions> = {}) {
  const list = vi.fn<StoredSecretsActions['list']>(actions.list ?? (async () => [projectKey, globalKey, otherKey]))
  const remove = vi.fn<StoredSecretsActions['remove']>(actions.remove ?? (async () => {}))
  const onClose = vi.fn()
  render(() => <StoredSecretsDialog providerLabel="OpenCode" actions={{ list, remove }} onClose={onClose} />)
  return { list, remove, onClose }
}

function rows() {
  return screen.getAllByTestId('stored-secret-row').map(row => ({
    name: row.dataset.secretName,
    scope: row.dataset.secretScope,
    text: row.textContent,
  }))
}

/** Click Remove… on the row of `name` in `scope`, and confirm. A danger action takes one click to arm it. */
async function removeAndConfirm(name: string, scope: string) {
  const row = screen.getAllByTestId('stored-secret-row').find(candidate => candidate.dataset.secretName === name && candidate.dataset.secretScope === scope)!
  await fireEvent.click(within(row).getByTestId('stored-secret-remove'))
  const confirm = await screen.findByTestId('confirm-remove-stored-secret')
  await fireEvent.click(confirm)
  await fireEvent.click(confirm)
}

describe('StoredSecretsDialog', () => {
  it('lists each stored secret by name and scope, without a value', async () => {
    renderDialog()
    expect(screen.getByRole('heading', { name: 'Stored secrets' })).toBeVisible()
    await screen.findByTestId('stored-secrets-list')
    expect(rows()).toEqual([
      { name: 'API_KEY', scope: 'PROJECT', text: 'API_KEYProjectRemove…' },
      { name: 'API_KEY', scope: 'GLOBAL', text: 'API_KEYGlobalRemove…' },
      { name: 'OTHER_KEY', scope: 'GLOBAL', text: 'OTHER_KEYGlobalRemove…' },
    ])
    expect(screen.getByTestId('stored-secrets-dialog')).toHaveTextContent('OpenCode stores these secrets and sets them in the environment of the agent\'s shell commands. LeapMux shows their names, never their values.')
  })

  it('shows that the runtime stores no secret', async () => {
    renderDialog({
      list: async () => [],
    })
    expect(await screen.findByTestId('stored-secrets-empty')).toHaveTextContent('OpenCode stores no secrets for this agent.')
  })

  it('states the loading, then the reason of a failed list, and lists again on a retry', async () => {
    const first = deferred<readonly AgentStoredSecret[]>()
    const list = vi.fn<StoredSecretsActions['list']>()
      .mockReturnValueOnce(first.promise)
      .mockResolvedValueOnce([otherKey])
    renderDialog({ list })
    expect(screen.getByTestId('stored-secrets-loading')).toBeInTheDocument()
    first.reject(new Error('OpenCode refused to list the secrets that it stores: Environment secrets are disabled'))
    expect(await screen.findByTestId('stored-secrets-load-error')).toHaveTextContent('Environment secrets are disabled')
    await fireEvent.click(screen.getByTestId('stored-secrets-retry'))
    await screen.findByTestId('stored-secrets-list')
    expect(rows().map(row => row.name)).toEqual(['OTHER_KEY'])
  })

  it('removes the one secret that the user confirms, then lists the store again', async () => {
    const list = vi.fn<StoredSecretsActions['list']>()
      .mockResolvedValueOnce([projectKey, globalKey, otherKey])
      .mockResolvedValueOnce([globalKey, otherKey])
    const { remove } = renderDialog({ list })
    await screen.findByTestId('stored-secrets-list')
    await fireEvent.click(screen.getAllByTestId('stored-secret-remove')[0]!)
    const confirmation = await screen.findByTestId('remove-stored-secret-dialog')
    expect(confirmation).toHaveTextContent('Remove API_KEY?')
    expect(confirmation).toHaveTextContent('OpenCode deletes the stored value of API_KEY for this project. Shell commands of this project no longer receive it.')
    expect(remove).not.toHaveBeenCalled()

    const confirm = screen.getByTestId('confirm-remove-stored-secret')
    await fireEvent.click(confirm)
    await fireEvent.click(confirm)
    await waitFor(() => expect(screen.queryByTestId('remove-stored-secret-dialog')).toBeNull())
    expect(remove).toHaveBeenCalledTimes(1)
    expect(remove.mock.calls[0]![0]).toBe(projectKey)
    await waitFor(() => expect(list).toHaveBeenCalledTimes(2))
    expect(rows().map(row => `${row.name}:${row.scope}`)).toEqual(['API_KEY:GLOBAL', 'OTHER_KEY:GLOBAL'])
  })

  it('states that a global secret leaves every project', async () => {
    renderDialog()
    await screen.findByTestId('stored-secrets-list')
    await fireEvent.click(screen.getAllByTestId('stored-secret-remove')[2]!)
    expect(await screen.findByTestId('remove-stored-secret-dialog')).toHaveTextContent('OpenCode deletes the stored value of OTHER_KEY for every project. Shell commands in every project no longer receive it.')
  })

  it('keeps the confirmation open with the reason of a failed removal', async () => {
    const { remove } = renderDialog({
      remove: async () => { throw new Error('OpenCode refused to remove API_KEY: HTTP 400') },
    })
    await screen.findByTestId('stored-secrets-list')
    await removeAndConfirm('API_KEY', 'PROJECT')
    expect(await screen.findByTestId('remove-stored-secret-error')).toHaveTextContent('OpenCode refused to remove API_KEY: HTTP 400')
    expect(screen.getByTestId('remove-stored-secret-dialog')).toBeInTheDocument()
    expect(remove).toHaveBeenCalledTimes(1)
    expect(rows()).toHaveLength(3)
  })

  it('removes nothing when the user cancels the confirmation', async () => {
    const { remove } = renderDialog()
    await screen.findByTestId('stored-secrets-list')
    await fireEvent.click(screen.getAllByTestId('stored-secret-remove')[1]!)
    await screen.findByTestId('remove-stored-secret-dialog')
    await fireEvent.click(within(screen.getByTestId('remove-stored-secret-dialog')).getByText('Cancel'))
    await waitFor(() => expect(screen.queryByTestId('remove-stored-secret-dialog')).toBeNull())
    expect(remove).not.toHaveBeenCalled()
    expect(rows()).toHaveLength(3)
  })

  it('closes on Done', async () => {
    const { onClose } = renderDialog()
    await screen.findByTestId('stored-secrets-list')
    await fireEvent.click(screen.getByTestId('stored-secrets-close'))
    expect(onClose).toHaveBeenCalledTimes(1)
  })
})
