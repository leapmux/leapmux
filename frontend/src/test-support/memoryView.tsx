/** Renders the memory view over the machines of `fakeMemoryWorker.ts`. The test mocks `~/api/workerRpc` itself. */

import type { MemoryDialog } from '~/components/memory/MemoryDialog'
import type { MemoryShell, MemoryTarget } from '~/components/memory/memoryShell'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { createMemoryStore } from '~/stores/memory.store'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { expect, vi } from 'vitest'
import { userClient } from '~/api/clients'
import { provideMemoryShell } from '~/components/memory/memoryShell'
import { ListUserSettingsResponseSchema } from '~/generated/proto/leapmux/v1/user_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { createAccountStoreStore } from '~/stores/accountStore.store'
import { settle } from './async'
import { memoryMachines } from './fakeMemoryWorker'
import { withPreferences } from './preferencesProvider'

export interface MemoryViewParts {
  MemoryDialog: typeof MemoryDialog
  createMemoryStore: typeof createMemoryStore
}

/** Runs everything that is ready: each answer, each effect, and each focus. It also waits for an editor that starts. */
export async function idle(): Promise<void> {
  await settle()
  await settle()
  await waitFor(() => {
    for (const editor of document.querySelectorAll('[data-testid="memory-text-editor"]'))
      expect(editor.querySelector('.ProseMirror')).not.toBeNull()
  })
  await settle()
}

export async function renderMemoryView(parts: MemoryViewParts, target: MemoryTarget = {}, shell: Partial<MemoryShell> = {}) {
  const accounts = createAccountStoreStore()
  const [workers, setWorkers] = createSignal<Worker[]>([...memoryMachines.keys()].map(id => create(WorkerSchema, { id, online: true })))
  const titles = new Map([['w1', 'Token store'], ['w2', 'Checkout retry backoff']])
  const onClose = vi.fn()
  const incorporate = vi.fn()
  // The preferences load the settings of the account. A test has no Hub that answers.
  vi.spyOn(userClient, 'listUserSettings').mockResolvedValue(create(ListUserSettingsResponseSchema))
  let store!: ReturnType<typeof createMemoryStore>
  const view = render(withPreferences(() => {
    store = parts.createMemoryStore({ workers, workersLoaded: () => true, accounts })
    provideMemoryShell({
      activeWorkspaces: () => [...titles].map(([id, title]) => ({ id, title })),
      workspaceTitle: id => titles.get(id),
      workspacesLoaded: () => true,
      repositories: () => [],
      incorporate,
      ...shell,
    })
    return <parts.MemoryDialog store={store} target={target} onClose={onClose} />
  }))
  const push = async (...from: string[]) => {
    for (const id of from.length > 0
      ? from
      : memoryMachines.keys())
      accounts.applyLevel(id, memoryMachines.get(id)!.level())
    await idle()
  }
  await push()
  return {
    ...view,
    store,
    onClose,
    incorporate,
    push,
    offline: async (...ids: string[]) => {
      setWorkers(prev => prev.filter(({ id }) => !ids.includes(id)))
      for (const id of ids)
        accounts.forgetWorker(id)
      await idle()
    },
  }
}

/** The card of an entry, by its title. */
export function card(title: string): HTMLElement {
  return screen.getByRole('listitem', { name: title })
}

export function cards(): string[] {
  return screen.queryAllByRole('listitem').map(item => item.getAttribute('aria-label') ?? '')
}

export async function press(name: string | RegExp, scope: HTMLElement = document.body): Promise<void> {
  fireEvent.click(within(scope).getByRole('button', { name }))
  await idle()
}

/** Open the menu of an entry, and select one of its items. */
export async function pick(entry: string, item: string | RegExp): Promise<void> {
  fireEvent.click(within(card(entry)).getByTestId('memory-entry-more'))
  await idle()
  fireEvent.click(screen.getByRole('menuitem', { name: item }))
  await idle()
}

/** Select a level at the left, by the start of its name. */
export async function openLevel(name: string): Promise<void> {
  const rows = within(screen.getByTestId('memory-levels')).getAllByRole('button')
  fireEvent.click(rows.find(row => row.textContent?.startsWith(name))!)
  await idle()
}

/** Replace the text of a field. An editor gets it as a paste, which reads Markdown. */
export async function type(field: HTMLElement, text: string): Promise<void> {
  if (field.isContentEditable || field.contentEditable === 'true') {
    fireEvent.keyDown(field, { key: 'a', metaKey: true, ctrlKey: true })
    if (text === '')
      fireEvent.keyDown(field, { key: 'Backspace' })
    else
      fireEvent.paste(field, { clipboardData: { getData: (type: string) => type === 'text/plain' ? text : '', files: [], items: [], types: ['text/plain'] } })
  }
  else {
    fireEvent.input(field, { target: { value: text } })
  }
  await idle()
}
