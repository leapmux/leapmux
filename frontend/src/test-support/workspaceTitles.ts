import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { AccountKeyringStore, WorkspaceTitle } from '~/stores/accountKeyring.store'
import { create } from '@bufbuild/protobuf'
import { WorkspaceSchema } from '~/generated/proto/leapmux/v1/workspace_pb'

// Stand-ins for the sealed titles, for a test that shows a title and does not test its
// encryption. `accountKeyring.store.test.ts` covers the real one.

const FAKE_SEAL = 'sealed:'
const NONCE = '\0'
let seals = 0

/** An envelope that `fakeTitleOf` opens. */
export function fakeSealedTitle(title: string): Uint8Array {
  return new TextEncoder().encode(FAKE_SEAL + title)
}

/** A workspace with a title. Without one, no key opens its title. */
export function titledWorkspace(id: string, title?: string, init: MessageInitShape<typeof WorkspaceSchema> = {}): Workspace {
  return create(WorkspaceSchema, {
    id,
    revision: 1n,
    sealedMeta: title === undefined
      ? new Uint8Array(1)
      : fakeSealedTitle(title),
    ...init,
  })
}

export function fakeTitleOf(workspace: Pick<Workspace, 'sealedMeta'>): WorkspaceTitle {
  const text = new TextDecoder().decode(workspace.sealedMeta)
  return text.startsWith(FAKE_SEAL)
    ? { kind: 'open', title: text.slice(FAKE_SEAL.length).split(NONCE)[0]! }
    : { kind: 'locked' }
}

/** Seal like the real one: two envelopes of the same title differ. */
export async function fakeSealTitle(_workspaceId: string, title: string): Promise<Uint8Array> {
  return fakeSealedTitle(`${title}${NONCE}${seals++}`)
}

/** A keyring store that holds the current key, unless `overrides` says something else. */
export function fakeKeyring(overrides: Partial<AccountKeyringStore> = {}): AccountKeyringStore {
  return {
    access: () => 'current',
    canSeal: () => true,
    recoveryKeyOutdated: () => false,
    titleOf: fakeTitleOf,
    refresh: async () => {},
    sealTitle: fakeSealTitle,
    openTitle: async (workspace) => {
      const title = fakeTitleOf(workspace)
      return title.kind === 'open'
        ? title.title
        : null
    },
    rememberTitle: () => {},
    exportRecoveryKey: async () => 'LMXR1-TEST',
    importRecoveryKey: async () => ({ older: false }),
    startOver: async () => {},
    ...overrides,
  }
}
