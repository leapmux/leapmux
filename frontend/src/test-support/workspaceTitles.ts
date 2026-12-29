import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { WorkspaceTitle } from '~/lib/workspaceTitle'
import type { WorkspaceTitlesStore } from '~/stores/workspaceTitles.store'
import { create } from '@bufbuild/protobuf'
import { WorkspaceSchema } from '~/generated/proto/leapmux/v1/workspace_pb'

// Stand-ins for the titles that the Workers keep, for a test that shows a title and does not
// test where it comes from. `workspaceTitles.store.test.ts` covers the real store.

/** The title of each workspace that a test made, by its ID. */
const titles = new Map<string, WorkspaceTitle>()

/** A workspace with a title. Without one, nobody can give its title. */
export function titledWorkspace(id: string, title?: string, init: MessageInitShape<typeof WorkspaceSchema> = {}): Workspace {
  setFakeTitle(id, title === undefined
    ? { kind: 'unavailable' }
    : { kind: 'known', title, changeId: `change-of-${title}` })
  return create(WorkspaceSchema, { id, ...init })
}

export function setFakeTitle(id: string, title: WorkspaceTitle): void {
  titles.set(id, title)
}

export function fakeTitleOf({ id }: Pick<Workspace, 'id'>): WorkspaceTitle {
  return titles.get(id) ?? { kind: 'unavailable' }
}

/** A title store with a machine online, unless `overrides` says something else. */
export function fakeWorkspaceTitles(overrides: Partial<WorkspaceTitlesStore> = {}): WorkspaceTitlesStore {
  return {
    titleOf: fakeTitleOf,
    automationOf: () => undefined,
    renameBlockedReason: () => undefined,
    noneAvailable: () => undefined,
    setFirstTitle: () => {},
    readTitle: async () => '',
    rename: async () => ({ kind: 'renamed' }),
    sweep: () => {},
    ...overrides,
  }
}
