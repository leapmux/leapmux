import type { DirectoryRevealRequest } from './directoryReveal'
import type { FilesSectionHandle } from './FilesSection'
import type { GitFileStatusEntry } from '~/generated/proto/leapmux/v1/common_pb'
import type { GitFilterTab } from '~/stores/repoGit.store'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal, For } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerFile, workerGit } from '~/api/workerRpc'
import { GitFileStatusCode, GitFileStatusEntrySchema } from '~/generated/proto/leapmux/v1/common_pb'
import { ListGitBranchChangesResponseSchema, ListReviewDraftCommentsResponseSchema, ListReviewMarksResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { localStorageGet, localStorageSet, PREFIX_FILES_SORT_ORDER, PREFIX_FILES_VIEW_MODE } from '~/lib/browserStorage'
import { DEFAULT_FILE_SORT_ORDER } from '~/lib/fileSort'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { createReviewMarksStore, ReviewMarksContext } from '~/stores/reviewMarks.store'
import { settle } from '~/test-support/async'
import { pickMenuValue } from '~/test-support/menu'
import { findTreeRowByName, makeDirFixture } from '~/test-support/treeTestHelpers'
import { FilesSection, FilesSectionHeaderActions } from './FilesSection'
import { nodeSelected } from './sharedTree.css'

vi.mock('~/api/workerRpc', () => ({
  workerFile: {
    listDirectory: vi.fn(async () => ({
      listings: [
        {
          path: '',
          entries: [],
          truncated: false,
          totalEntries: 0,
        },
      ],
    })),
    statFile: vi.fn(async () => ({
      info: { modTime: '2026-01-01T00:00:00Z' },
    })),
    globFiles: vi.fn(async () => ({
      paths: [],
      truncated: false,
    })),
  },
  workerGit: {
    listGitBranchChanges: vi.fn(),
    listReviewMarks: vi.fn(),
    listReviewDraftComments: vi.fn(),
  },
  channelManager: {
    subscribe: () => () => {},
  },
}))

const WORKER_ID = 'w1'
const WORKING_DIR = '/repo'

interface EntryInit {
  path: string
  size?: bigint
  modTime?: string
  staged?: boolean
  isDir?: boolean
}

function gitEntry(init: EntryInit): GitFileStatusEntry {
  return {
    path: init.path,
    stagedStatus: init.staged ? GitFileStatusCode.MODIFIED : GitFileStatusCode.UNSPECIFIED,
    unstagedStatus: init.staged ? GitFileStatusCode.UNSPECIFIED : GitFileStatusCode.MODIFIED,
    linesAdded: 0,
    linesDeleted: 0,
    stagedLinesAdded: 0,
    stagedLinesDeleted: 0,
    oldPath: '',
    isDir: init.isDir ?? false,
    size: init.size,
    modTime: init.modTime,
  } as GitFileStatusEntry
}

/**
 * The narrow slice of the git status store FilesSection reads. A real store
 * would need an RPC round trip to hold any entries, and this test is about the
 * ordering the section applies to whatever the store returns.
 */
function fakeGitStore(files: GitFileStatusEntry[], branchFiles: GitFileStatusEntry[] = files): ReturnType<typeof createRepoGitStore> {
  return {
    focusedState: () => ({ toplevel: WORKING_DIR, files }),
    statusRoot: () => WORKING_DIR,
    getChangedFiles: (filter: GitFilterTab) => {
      if (filter === 'branch')
        return branchFiles
      if (filter === 'all')
        return files
      if (filter === 'staged')
        return files.filter(f => f.stagedStatus !== GitFileStatusCode.UNSPECIFIED)
      if (filter === 'unstaged')
        return files.filter(f => f.unstagedStatus !== GitFileStatusCode.UNSPECIFIED)
      return files.filter(f => f.stagedStatus !== GitFileStatusCode.UNSPECIFIED || f.unstagedStatus !== GitFileStatusCode.UNSPECIFIED)
    },
    getFileStatus: () => undefined,
    getNodeDiffStats: () => ({ added: 0, deleted: 0, untracked: 0 }),
    hasChanges: () => false,
    branchStatus: {
      getFileStatus: () => undefined,
      getNodeDiffStats: () => ({ added: 0, deleted: 0, untracked: 0 }),
      hasChanges: () => false,
    },
    focusedKey: () => undefined,
    branches: { get: () => undefined },
  } as unknown as ReturnType<typeof createRepoGitStore>
}

function renderSection(files: GitFileStatusEntry[]) {
  let handle!: FilesSectionHandle
  const result = render(() => (
    <FilesSection
      workerId={WORKER_ID}
      workingDir={WORKING_DIR}
      homeDir="/home/alice"
      flavor="posix"
      fileTreePath={WORKING_DIR}
      onFileSelect={() => {}}
      gitStatusStore={fakeGitStore(files)}
      hasActiveFileTab={false}
      ref={(h) => { handle = h }}
    />
  ))
  return {
    ...result,
    handle: () => handle,
  }
}

function flatListNames(): string[] {
  const list = document.querySelector('[data-testid="files-flat-list"]')
  return [
    ...(list?.children ?? []),
  ].map(el => el.textContent ?? '')
}

const FILES = [
  gitEntry({ path: 'src/apple.ts', size: 900n, modTime: '2020-01-01T00:00:00Z' }),
  gitEntry({ path: 'src/banana.md', size: 10n, modTime: '2026-06-01T00:00:00Z' }),
  gitEntry({ path: 'src/cherry.js', size: 100n, modTime: '2023-01-01T00:00:00Z' }),
]

describe('FilesSection git error hint', () => {
  it('shows errorHint when the focused repo probe failed', () => {
    render(() => (
      <FilesSection
        workerId={WORKER_ID}
        workingDir={WORKING_DIR}
        homeDir="/home/alice"
        flavor="posix"
        fileTreePath={WORKING_DIR}
        onFileSelect={() => {}}
        gitStatusStore={{
          focusedState: () => ({ toplevel: '', errorHint: 'not a git repository', files: [] }),
          statusRoot: () => '',
          getChangedFiles: () => [],
          getFileStatus: () => undefined,
          getNodeDiffStats: () => ({ added: 0, deleted: 0, untracked: 0 }),
          hasChanges: () => false,
        } as unknown as ReturnType<typeof createRepoGitStore>}
        hasActiveFileTab={false}
      />
    ))

    expect(screen.getByTestId('files-git-error-hint')).toHaveTextContent(/not a git repository/i)
  })

  it('shows errorHint even when the repo is otherwise valid', () => {
    render(() => (
      <FilesSection
        workerId={WORKER_ID}
        workingDir={WORKING_DIR}
        homeDir="/home/alice"
        flavor="posix"
        fileTreePath={WORKING_DIR}
        onFileSelect={() => {}}
        gitStatusStore={{
          focusedState: () => ({ toplevel: WORKING_DIR, errorHint: 'dubious ownership', files: [] }),
          statusRoot: () => WORKING_DIR,
          getChangedFiles: () => [],
          getFileStatus: () => undefined,
          getNodeDiffStats: () => ({ added: 0, deleted: 0, untracked: 0 }),
          hasChanges: () => false,
        } as unknown as ReturnType<typeof createRepoGitStore>}
        hasActiveFileTab={false}
      />
    ))

    expect(screen.getByTestId('files-git-error-hint')).toHaveTextContent(/dubious ownership/i)
    expect(screen.getByTestId('files-filter-tab-bar')).toBeInTheDocument()
  })
})

describe('FilesSection sort preference', () => {
  it('defaults to name ascending', () => {
    const { handle } = renderSection([])
    expect(handle().sortOrder()).toEqual(DEFAULT_FILE_SORT_ORDER)
  })

  it('persists a change under the worker and working-directory key', async () => {
    const { handle } = renderSection([])
    handle().setSortOrder({ key: 'size', direction: 'desc' })
    await waitFor(() => expect(
      localStorageGet(`${PREFIX_FILES_SORT_ORDER}${WORKER_ID}:${WORKING_DIR}`),
    ).toEqual({ key: 'size', direction: 'desc' }))
  })

  it('restores a stored preference on mount', () => {
    localStorageSet(`${PREFIX_FILES_SORT_ORDER}${WORKER_ID}:${WORKING_DIR}`, { key: 'type', direction: 'desc' })
    const { handle } = renderSection([])
    expect(handle().sortOrder()).toEqual({ key: 'type', direction: 'desc' })
  })

  it('falls back to the default when the stored value is not a sort order', () => {
    localStorageSet(`${PREFIX_FILES_SORT_ORDER}${WORKER_ID}:${WORKING_DIR}`, { key: 'colour', direction: 'sideways' })
    const { handle } = renderSection([])
    expect(handle().sortOrder()).toEqual(DEFAULT_FILE_SORT_ORDER)
  })
})

describe('FilesSection flat list ordering', () => {
  // The flat list only replaces the tree while a git filter is active, so the
  // tab has to move off "All" first.
  function openFlatList(handle: () => FilesSectionHandle) {
    fireEvent.click(screen.getByTestId('files-filter-changes'))
    handle().setViewMode('flat')
  }

  it('orders by path ascending by default', async () => {
    const { handle } = renderSection(FILES)
    openFlatList(handle)
    await waitFor(() => expect(flatListNames()).toHaveLength(3))
    expect(flatListNames()).toEqual(['src/apple.ts', 'src/banana.md', 'src/cherry.js'])
  })

  it('orders by size', async () => {
    const { handle } = renderSection(FILES)
    openFlatList(handle)
    handle().setSortOrder({ key: 'size', direction: 'asc' })
    await waitFor(() => expect(flatListNames()[0]).toBe('src/banana.md'))
    expect(flatListNames()).toEqual(['src/banana.md', 'src/cherry.js', 'src/apple.ts'])
  })

  it('orders by modification time, newest first', async () => {
    const { handle } = renderSection(FILES)
    openFlatList(handle)
    handle().setSortOrder({ key: 'modified', direction: 'desc' })
    await waitFor(() => expect(flatListNames()[0]).toBe('src/banana.md'))
    expect(flatListNames()).toEqual(['src/banana.md', 'src/cherry.js', 'src/apple.ts'])
  })

  it('orders by extension', async () => {
    const { handle } = renderSection(FILES)
    openFlatList(handle)
    handle().setSortOrder({ key: 'type', direction: 'asc' })
    await waitFor(() => expect(flatListNames()[0]).toBe('src/cherry.js'))
    expect(flatListNames()).toEqual(['src/cherry.js', 'src/banana.md', 'src/apple.ts'])
  })

  /**
   * Git collapses a wholly untracked subtree into one "build/" row. It stands
   * for a directory, so it groups first and keeps path order, exactly as a
   * directory does in the tree.
   */
  it('groups an untracked-directory row first and leaves it in path order', async () => {
    const { handle } = renderSection([
      ...FILES,
      gitEntry({ path: 'zzz-build/' }),
    ])
    openFlatList(handle)
    handle().setSortOrder({ key: 'size', direction: 'desc' })
    await waitFor(() => expect(flatListNames()).toHaveLength(4))
    expect(flatListNames()).toEqual([
      'zzz-build/',
      'src/apple.ts',
      'src/cherry.js',
      'src/banana.md',
    ])
  })

  /**
   * A submodule is a DIRECTORY that git names without a trailing slash, so the
   * slash convention never caught it. Before the worker reported `is_dir` it
   * grouped with the files and, carrying no stat, pinned to the bottom next to
   * genuinely deleted files.
   */
  it('groups a submodule with the directories, though its path has no slash', async () => {
    const { handle } = renderSection([
      ...FILES,
      gitEntry({ path: 'zzz-vendor/lib', isDir: true }),
    ])
    openFlatList(handle)
    handle().setSortOrder({ key: 'size', direction: 'desc' })
    await waitFor(() => expect(flatListNames()).toHaveLength(4))
    // First, with the directories -- not last, with the unstat-able entries.
    expect(flatListNames()[0]).toBe('zzz-vendor/lib')
  })

  /**
   * The worker leaves size and mod_time unset for an entry it could not stat
   * (a deleted file). Those sort last rather than reading as a zero-byte file
   * at the epoch, which is where a defaulted 0 / "" would put them.
   */
  it('sorts an entry with no stat last under both directions', async () => {
    const { handle } = renderSection([
      ...FILES,
      gitEntry({ path: 'src/deleted.ts' }),
    ])
    openFlatList(handle)

    handle().setSortOrder({ key: 'size', direction: 'asc' })
    await waitFor(() => expect(flatListNames()).toHaveLength(4))
    expect(flatListNames().at(-1)).toBe('src/deleted.ts')

    handle().setSortOrder({ key: 'size', direction: 'desc' })
    await waitFor(() => expect(flatListNames()[0]).toBe('src/apple.ts'))
    expect(flatListNames().at(-1)).toBe('src/deleted.ts')
  })
})

/**
 * The toolbar reads everything through the section's handle, which is undefined
 * until the section mounts. Every default therefore lives in this component,
 * once -- the mirrored props it replaced each carried their own copy in
 * buildSectionDef, a second value that could drift from what the toolbar shows.
 */
describe('FilesSectionHeaderActions', () => {
  function renderActions(handle: FilesSectionHandle | undefined) {
    return render(() => (
      <FilesSectionHeaderActions
        handle={() => handle}
        onLocateFile={() => {}}
        onRefresh={() => {}}
        hasActiveFileTab={false}
      />
    ))
  }

  function stubHandle(overrides: Partial<FilesSectionHandle> = {}): FilesSectionHandle {
    return {
      collapseAll: () => {},
      refresh: () => {},
      isFiltered: () => false,
      viewMode: () => 'tree',
      setViewMode: () => {},
      allowReviewRisk: () => false,
      effectiveSortOrder: () => DEFAULT_FILE_SORT_ORDER,
      showHiddenFiles: () => true,
      toggleShowHiddenFiles: () => {},
      sortOrder: () => DEFAULT_FILE_SORT_ORDER,
      setSortOrder: () => {},
      ...overrides,
    }
  }

  it('renders with no handle at all, before the section mounts', () => {
    renderActions(undefined)
    // Defaults: hidden files shown, no filter, so no segmented view-mode toggle.
    expect(screen.getByTestId('files-show-hidden-toggle')).toBeInTheDocument()
    expect(screen.getByTestId('files-collapse-all')).toBeInTheDocument()
    expect(screen.getByTestId('files-refresh')).toBeInTheDocument()
    expect(screen.queryByRole('radiogroup', { name: 'View Mode' })).not.toBeInTheDocument()
  })

  it('shows the segmented view-mode toggle only while a filter is active', () => {
    const { unmount } = renderActions(stubHandle({
      isFiltered: () => true,
    }))
    const group = screen.getByRole('radiogroup', { name: 'View Mode' })
    expect(group).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'Tree View' })).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByRole('radio', { name: 'Flat List' })).toHaveAttribute('aria-checked', 'false')
    unmount()

    renderActions(stubHandle({
      isFiltered: () => false,
    }))
    expect(screen.queryByRole('radiogroup', { name: 'View Mode' })).not.toBeInTheDocument()
  })

  it('routes each toolbar click to the handle', () => {
    const calls: string[] = []
    const [viewMode, setViewModeState] = createSignal<'tree' | 'flat'>('tree')
    renderActions(stubHandle({
      isFiltered: () => true,
      viewMode,
      collapseAll: () => calls.push('collapseAll'),
      setViewMode: (mode) => {
        calls.push(`setViewMode:${mode}`)
        setViewModeState(mode)
      },
      toggleShowHiddenFiles: () => calls.push('toggleShowHiddenFiles'),
    }))

    fireEvent.click(screen.getByTestId('files-collapse-all'))
    fireEvent.click(screen.getByRole('radio', { name: 'Flat List' }))
    fireEvent.click(screen.getByRole('radio', { name: 'Tree View' }))
    fireEvent.click(screen.getByTestId('files-show-hidden-toggle'))

    expect(calls).toEqual(['collapseAll', 'setViewMode:flat', 'setViewMode:tree', 'toggleShowHiddenFiles'])
  })

  it('reads the effective sort order and allowReviewRisk off the handle', () => {
    renderActions(stubHandle({
      effectiveSortOrder: () => ({ key: 'size', direction: 'desc' }),
      allowReviewRisk: () => true,
    }))
    expect(screen.getByTestId('files-sort-key-size').getAttribute('aria-checked')).toBe('true')
    expect(screen.getByTestId('files-sort-direction-desc').getAttribute('aria-checked')).toBe('true')
    expect(screen.getByTestId('files-sort-key-review-risk')).toBeInTheDocument()
  })

  it('hides Review Risk in FilesSortMenu when allowReviewRisk is false', () => {
    renderActions(stubHandle({
      allowReviewRisk: () => false,
    }))
    expect(screen.queryByTestId('files-sort-key-review-risk')).toBeNull()
  })

  it('falls back to the default sort order with no handle', () => {
    renderActions(undefined)
    expect(screen.getByTestId('files-sort-key-name').getAttribute('aria-checked')).toBe('true')
    expect(screen.getByTestId('files-sort-direction-asc').getAttribute('aria-checked')).toBe('true')
  })
})

describe('FilesSection tree root', () => {
  function rootRowName(): string | undefined {
    return document
      .querySelector('[data-testid="tree-root-node"] [data-testid="tree-row-name"]')
      ?.textContent ?? undefined
  }

  function renderWithDirs(workingDir: string, homeDir: string) {
    return render(() => (
      <FilesSection
        workerId={WORKER_ID}
        workingDir={workingDir}
        homeDir={homeDir}
        flavor="posix"
        fileTreePath=""
        onFileSelect={() => {}}
        gitStatusStore={fakeGitStore([])}
        hasActiveFileTab={false}
      />
    ))
  }

  // The root ROW's label is the observable statement of the tree's root.
  it('roots the tree at the working directory', async () => {
    renderWithDirs('/repo', '/home/alice')
    await waitFor(() => expect(rootRowName()).toBe('repo'))
  })

  /**
   * A tab mounts from the CRDT before its working directory arrives. The tree
   * used to receive the literal `'~'` in that window, which `DirectoryTree`
   * documents as forbidden: a tilde resolves only on the worker, so
   * `filesystemRoot('~')` is undefined, `relativeUnder(abs, '~')` is null, and
   * the reveal, the auto-expand and "Copy relative path" all quietly stop
   * working against a root that names nothing on disk.
   */
  it('falls back to the worker home directory, never to a tilde', async () => {
    renderWithDirs('', '/home/alice')
    await waitFor(() => expect(rootRowName()).toBe('alice'))
  })

  it('renders no tree at all while neither directory is known', async () => {
    renderWithDirs('', '')
    // A tick, so this cannot pass merely because the tree has not painted yet.
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(document.querySelector('[data-testid="tree-root-node"]')).toBeNull()
  })
})

describe('FilesSection request for the review of a branch', () => {
  const CHECKOUT = repoKey(WORKER_ID, WORKING_DIR)
  const request = { tabId: 'tab-1', checkout: CHECKOUT }

  /** One section for each entry. A hidden one stands in a sidebar that the user does not see. */
  function renderSections(hidden: boolean[], initial?: typeof request, paths = ['a.ts']) {
    const [focusedKey, setFocusedKey] = createSignal(CHECKOUT)
    vi.spyOn(Element.prototype, 'getClientRects').mockImplementation(function (this: Element) {
      return (this.closest('[data-hidden="true"]')
        ? []
        : [new DOMRect()]) as unknown as DOMRectList
    })
    const [branchReview, setBranchReview] = createSignal(initial)
    const onBranchReviewHandled = vi.fn(() => setBranchReview(undefined))
    const store = { ...fakeGitStore(paths.map(path => gitEntry({ path }))), focusedKey, branches: { get: () => undefined } } as unknown as ReturnType<typeof createRepoGitStore>
    render(() => (
      <For each={hidden}>
        {isHidden => (
          <div data-hidden={isHidden}>
            <FilesSection
              workerId={WORKER_ID}
              workingDir={WORKING_DIR}
              homeDir="/home/alice"
              flavor="posix"
              fileTreePath={WORKING_DIR}
              onFileSelect={() => {}}
              gitStatusStore={store}
              hasActiveFileTab={false}
              branchReview={branchReview()}
              onBranchReviewHandled={onBranchReviewHandled}
            />
          </div>
        )}
      </For>
    ))
    return { setBranchReview, onBranchReviewHandled, setFocusedKey }
  }

  afterEach(() => void vi.restoreAllMocks())

  it('shows Branch and gives its list the focus, once', () => {
    const { setBranchReview, onBranchReviewHandled } = renderSections([false])
    expect(screen.getByTestId('files-filter-all')).toHaveAttribute('aria-selected', 'true')
    setBranchReview(request)
    expect(onBranchReviewHandled).toHaveBeenCalledExactlyOnceWith(request)
    expect(screen.getByTestId('files-filter-branch')).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('tabpanel')).toHaveFocus()
    // Nothing repeats the request when the user chooses another tab.
    fireEvent.click(screen.getByTestId('files-filter-all'))
    expect(screen.getByTestId('files-filter-all')).toHaveAttribute('aria-selected', 'true')
  })

  it('answers a request that waits when the section mounts', () => {
    const { onBranchReviewHandled } = renderSections([false], request)
    expect(onBranchReviewHandled).toHaveBeenCalledOnce()
    expect(screen.getByRole('tabpanel')).toHaveFocus()
  })

  it.each([[[true, false], 1], [[false, true], 0]])('leaves the focus to the section that the user sees: hidden %j', (hidden, visible) => {
    const frames: FrameRequestCallback[] = []
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(callback => frames.push(callback))
    const { setBranchReview, onBranchReviewHandled } = renderSections(hidden)
    setBranchReview(request)
    for (const frame of frames.splice(0))
      frame(0)
    expect(screen.getAllByRole('tabpanel')[visible]).toHaveFocus()
    expect(onBranchReviewHandled).toHaveBeenCalledOnce()
  })

  // The choice switches the workspace also, whose tab can load after the request came.
  it('waits until Files shows the checkout of the request', () => {
    const { setBranchReview, onBranchReviewHandled, setFocusedKey } = renderSections([false])
    setFocusedKey(repoKey(WORKER_ID, '/other'))
    setBranchReview(request)
    expect(onBranchReviewHandled).not.toHaveBeenCalled()
    expect(screen.getByTestId('files-filter-all')).toHaveAttribute('aria-selected', 'true')
    setFocusedKey(CHECKOUT)
    expect(onBranchReviewHandled).toHaveBeenCalledOnce()
    expect(screen.getByTestId('files-filter-branch')).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('tabpanel')).toHaveFocus()
  })

  it('leaves everything as it is when the request ends before Files shows its checkout', () => {
    const { setBranchReview, onBranchReviewHandled, setFocusedKey } = renderSections([false])
    setFocusedKey(repoKey(WORKER_ID, '/other'))
    setBranchReview(request)
    setBranchReview(undefined)
    setFocusedKey(CHECKOUT)
    expect(onBranchReviewHandled).not.toHaveBeenCalled()
    expect(screen.getByTestId('files-filter-all')).toHaveAttribute('aria-selected', 'true')
    expect(document.body).toHaveFocus()
  })

  it('gives the focus to the panel also when the branch changes nothing', () => {
    const { setBranchReview } = renderSections([false], undefined, [])
    setBranchReview(request)
    expect(screen.getByTestId('files-filter-branch')).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('tabpanel')).toHaveFocus()
  })

  it('ends a request that no visible section answers', () => {
    const frames: FrameRequestCallback[] = []
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(callback => frames.push(callback))
    const { setBranchReview, onBranchReviewHandled } = renderSections([true])
    setBranchReview(request)
    // The section looks for its panel in each frame, and gives up after a fixed number of them.
    for (let frame = frames.shift(); frame; frame = frames.shift())
      frame(0)
    expect(onBranchReviewHandled).toHaveBeenCalledOnce()
    expect(document.body).toHaveFocus()
  })
})

describe('FilesSection directory reveal', () => {
  afterEach(() => {
    vi.mocked(workerFile.listDirectory).mockImplementation(async () => ({
      listings: [
        {
          path: '',
          entries: [],
          truncated: false,
          totalEntries: 0,
        },
      ],
    }) as never)
  })

  it('exits flatListMode on directoryReveal so DirectoryTree mounts and reveals the target', async () => {
    vi.mocked(workerFile.listDirectory).mockImplementation((async (_workerId: string, req: { path: string }) => {
      if (req.path === WORKING_DIR) {
        return {
          listings: [
            {
              path: WORKING_DIR,
              entries: [
                makeDirFixture('/repo/src', 'src'),
              ],
              truncated: false,
              totalEntries: 1,
            },
          ],
        }
      }
      return {
        listings: [
          {
            path: req.path,
            entries: [],
            truncated: false,
            totalEntries: 0,
          },
        ],
      }
    }) as never)

    const [reveal, setReveal] = createSignal<DirectoryRevealRequest | undefined>(undefined)
    const handled: number[] = []
    let handle!: FilesSectionHandle
    render(() => (
      <FilesSection
        workerId={WORKER_ID}
        workingDir={WORKING_DIR}
        homeDir="/home/alice"
        flavor="posix"
        fileTreePath={WORKING_DIR}
        onFileSelect={() => {}}
        gitStatusStore={fakeGitStore(FILES)}
        hasActiveFileTab={false}
        directoryReveal={reveal()}
        onDirectoryRevealHandled={(nonce) => {
          handled.push(nonce)
          setReveal(prev => (prev?.nonce === nonce
            ? undefined
            : prev))
        }}
        ref={(h) => { handle = h }}
      />
    ))

    fireEvent.click(screen.getByTestId('files-filter-changes'))
    handle.setViewMode('flat')
    expect(screen.getByTestId('files-flat-list')).toBeInTheDocument()

    setReveal({ path: '/repo/src', nonce: 1 })
    await waitFor(() => expect(handled).toEqual([1]))

    expect(screen.queryByTestId('files-flat-list')).toBeNull()
    expect(handle.viewMode()).toBe('tree')
    expect(findTreeRowByName('src')).toHaveAttribute('data-reveal-cue', 'true')
    expect(document.activeElement).toBe(findTreeRowByName('src'))
  })

  it('resets the Changed git filter only when the target directory is excluded by the filter', async () => {
    vi.mocked(workerFile.listDirectory).mockImplementation((async (_workerId: string, req: { path: string }) => {
      if (req.path === WORKING_DIR) {
        return {
          listings: [
            {
              path: WORKING_DIR,
              entries: [
                makeDirFixture('/repo/src', 'src'),
                makeDirFixture('/repo/docs', 'docs'),
              ],
              truncated: false,
              totalEntries: 2,
            },
          ],
        }
      }
      return {
        listings: [
          {
            path: req.path,
            entries: [],
            truncated: false,
            totalEntries: 0,
          },
        ],
      }
    }) as never)

    const [reveal, setReveal] = createSignal<DirectoryRevealRequest | undefined>(undefined)
    const [enabled, setEnabled] = createSignal(true)
    const handled: number[] = []
    let handle!: FilesSectionHandle
    render(() => (
      <FilesSection
        workerId={WORKER_ID}
        workingDir={WORKING_DIR}
        homeDir="/home/alice"
        flavor="posix"
        fileTreePath={WORKING_DIR}
        onFileSelect={() => {}}
        gitStatusStore={fakeGitStore(FILES)}
        hasActiveFileTab={false}
        enabled={enabled()}
        directoryReveal={reveal()}
        onDirectoryRevealHandled={(nonce) => {
          handled.push(nonce)
          setReveal(prev => (prev?.nonce === nonce
            ? undefined
            : prev))
        }}
        ref={(h) => { handle = h }}
      />
    ))

    // Switch to Changes filter (src is changed; docs is unchanged).
    fireEvent.click(screen.getByTestId('files-filter-changes'))
    expect(handle.isFiltered()).toBe(true)

    // Revealing changed `/repo/src` keeps Changed active.
    setReveal({ path: '/repo/src', nonce: 1 })
    await waitFor(() => expect(handled).toEqual([1]))
    expect(handle.isFiltered()).toBe(true)

    // While DirectoryTree is paused (enabled=false), FilesSection must NOT
    // prematurely clear the active filter; once enabled, DirectoryTree clears
    // it authoritatively via onClearFilterRequired.
    setEnabled(false)
    setReveal({ path: '/repo/docs', nonce: 2 })
    expect(handle.isFiltered()).toBe(true)

    setEnabled(true)
    await waitFor(() => expect(handled).toEqual([1, 2]))
    expect(handle.isFiltered()).toBe(false)
    expect(findTreeRowByName('docs')).toHaveAttribute('data-reveal-cue', 'true')
  })

  it('resets the git filter via onClearFilterRequired when a symlink logical row is filtered out even though canonicalPath matches Changed', async () => {
    vi.mocked(workerFile.listDirectory).mockImplementation((async (_workerId: string, req: { path: string }) => {
      if (req.path === WORKING_DIR) {
        return {
          listings: [
            {
              path: WORKING_DIR,
              entries: [
                makeDirFixture('/repo/src', 'src'),
                makeDirFixture('/repo/link-src', 'link-src'),
              ],
              truncated: false,
              totalEntries: 2,
            },
          ],
        }
      }
      return {
        listings: [
          {
            path: req.path,
            entries: [],
            truncated: false,
            totalEntries: 0,
          },
        ],
      }
    }) as never)

    const [reveal, setReveal] = createSignal<DirectoryRevealRequest | undefined>(undefined)
    const handled: number[] = []
    let handle!: FilesSectionHandle
    render(() => (
      <FilesSection
        workerId={WORKER_ID}
        workingDir={WORKING_DIR}
        homeDir="/home/alice"
        flavor="posix"
        fileTreePath={WORKING_DIR}
        onFileSelect={() => {}}
        gitStatusStore={fakeGitStore(FILES)}
        hasActiveFileTab={false}
        directoryReveal={reveal()}
        onDirectoryRevealHandled={(nonce) => {
          handled.push(nonce)
          setReveal(prev => (prev?.nonce === nonce
            ? undefined
            : prev))
        }}
        ref={(h) => { handle = h }}
      />
    ))

    // Changes filter includes `/repo/src` (canonicalPath) but excludes `/repo/link-src`.
    fireEvent.click(screen.getByTestId('files-filter-changes'))
    expect(handle.isFiltered()).toBe(true)

    setReveal({ path: '/repo/link-src', canonicalPath: '/repo/src', nonce: 1 })
    await waitFor(() => expect(handled).toEqual([1]))

    expect(handle.isFiltered()).toBe(false)
    const linkRow = findTreeRowByName('link-src')
    expect(linkRow).toHaveAttribute('data-reveal-cue', 'true')
    expect(document.activeElement).toBe(linkRow)
  })

  it('enables showHiddenFiles when revealing a path with a dot-prefixed segment', async () => {
    vi.mocked(workerFile.listDirectory).mockImplementation((async (_workerId: string, req: { path: string }) => {
      if (req.path === WORKING_DIR) {
        return {
          listings: [
            {
              path: WORKING_DIR,
              entries: [
                makeDirFixture('/repo/.github', '.github', true),
              ],
              truncated: false,
              totalEntries: 1,
            },
          ],
        }
      }
      if (req.path === '/repo/.github') {
        return {
          listings: [
            {
              path: '/repo/.github',
              entries: [
                makeDirFixture('/repo/.github/workflows', 'workflows'),
              ],
              truncated: false,
              totalEntries: 1,
            },
          ],
        }
      }
      return {
        listings: [
          {
            path: req.path,
            entries: [],
            truncated: false,
            totalEntries: 0,
          },
        ],
      }
    }) as never)

    const [reveal, setReveal] = createSignal<DirectoryRevealRequest | undefined>(undefined)
    const [enabled, setEnabled] = createSignal(false)
    const handled: number[] = []
    let handle!: FilesSectionHandle
    render(() => (
      <FilesSection
        workerId={WORKER_ID}
        workingDir={WORKING_DIR}
        homeDir="/home/alice"
        flavor="posix"
        fileTreePath={WORKING_DIR}
        onFileSelect={() => {}}
        gitStatusStore={fakeGitStore([])}
        hasActiveFileTab={false}
        enabled={enabled()}
        directoryReveal={reveal()}
        onDirectoryRevealHandled={(nonce) => {
          handled.push(nonce)
          setReveal(prev => (prev?.nonce === nonce
            ? undefined
            : prev))
        }}
        ref={(h) => { handle = h }}
      />
    ))

    // Turn hidden files off first while DirectoryTree is paused: persisted
    // `showHiddenFiles` stays untouched until DirectoryTree actually walks.
    handle.toggleShowHiddenFiles()
    expect(handle.showHiddenFiles()).toBe(false)

    setReveal({ path: '/repo/.github/workflows', nonce: 1 })
    expect(handle.showHiddenFiles()).toBe(false)

    setEnabled(true)
    await waitFor(() => expect(handled).toEqual([1]))

    expect(handle.showHiddenFiles()).toBe(true)
    expect(document.activeElement).toBe(findTreeRowByName('workflows'))
    expect(findTreeRowByName('workflows')).toHaveAttribute('data-reveal-cue', 'true')
  })
})

it('offers only the primary and additional roots of this agent for inspection', () => {
  const choose = vi.fn()
  render(() => (
    <FilesSection
      workerId={WORKER_ID}
      workingDir={WORKING_DIR}
      homeDir="/home"
      flavor="posix"
      fileTreePath="/repo"
      onFileSelect={vi.fn()}
      gitStatusStore={fakeGitStore([])}
      hasActiveFileTab={false}
      roots={{
        paths: ['/repo', '/other dir'],
        choose,
      }}
    />
  ))
  pickMenuValue('files-root', '/other dir')
  expect(choose).toHaveBeenCalledExactlyOnceWith('/other dir')
})

describe('FilesSection Branch tab', () => {
  const KEY = repoKey(WORKER_ID, WORKING_DIR)
  const FILES_OF_BRANCH = [
    { path: 'README.md', blobOid: 'r1', linesAdded: 1 },
    { path: 'src/app.ts', blobOid: 'a1', linesAdded: 3, linesDeleted: 1 },
    { path: 'db/schema.sql', blobOid: 's1', linesAdded: 2 },
  ]

  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(workerGit.listGitBranchChanges).mockResolvedValue(create(ListGitBranchChangesResponseSchema, { branch: 'feat', baseRef: 'main', files: FILES_OF_BRANCH }))
    vi.mocked(workerGit.listReviewMarks).mockResolvedValue(create(ListReviewMarksResponseSchema, { marks: [{ filePath: 'src/app.ts', reviewedBlobOid: 'a1' }, { filePath: 'README.md', reviewedBlobOid: 'r0' }] }))
    vi.mocked(workerGit.listReviewDraftComments).mockResolvedValue(create(ListReviewDraftCommentsResponseSchema))
  })

  async function renderBranch(props: { activeFilePath?: string } = {}) {
    let handle!: FilesSectionHandle
    const onFileOpen = vi.fn()
    render(() => {
      const store = createRepoGitStore()
      const marks = createReviewMarksStore(store)
      store.upsert(KEY, { workerId: WORKER_ID, toplevel: WORKING_DIR, repoRoot: WORKING_DIR })
      store.setFocusedKey(KEY)
      store.branches.watch(new Set([KEY]))
      return (
        <ReviewMarksContext.Provider value={marks}>
          <FilesSection
            workerId={WORKER_ID}
            workingDir={WORKING_DIR}
            homeDir="/home/alice"
            flavor="posix"
            fileTreePath={WORKING_DIR}
            onFileSelect={() => {}}
            onFileOpen={onFileOpen}
            gitStatusStore={store}
            hasActiveFileTab={false}
            ref={(h) => { handle = h }}
            {...props}
          />
        </ReviewMarksContext.Provider>
      )
    })
    fireEvent.click(screen.getByTestId('files-filter-branch'))
    return { handle: () => handle, onFileOpen }
  }

  const rows = () => [...screen.getByTestId('files-flat-list').children]

  it('renders 3 streamlined tabs: All, Branch, and Changes with live counts', async () => {
    await renderBranch()
    await settle()
    expect(screen.getAllByRole('tab').map(tab => tab.textContent)).toEqual(['All', 'Branch3', 'Changes0'])
  })

  it('honors Review Risk sort in Branch Flat List, and marks only a viewed file', async () => {
    const { handle, onFileOpen } = await renderBranch({ activeFilePath: '/repo/README.md' })
    handle().setViewMode('flat')
    handle().setSortOrder({ key: 'review-risk', direction: 'desc' })
    expect(screen.getByTestId('files-flat-list')).toHaveTextContent('Loading changes…')
    await settle()
    expect(rows().map(row => row.textContent)).toEqual(['db/schema.sql+2', 'src/app.tsViewed', 'README.md+1'])
    expect(screen.getAllByTestId('files-viewed')).toHaveLength(1)
    expect(screen.getByTestId('files-branch-header')).toHaveTextContent('Sorted by review risk')
    expect(screen.getByTestId('files-branch-viewed')).toHaveTextContent('1 of 3 viewed')
    expect(screen.getByTestId('files-base-branch')).toHaveTextContent('3 changed since main')
    expect(rows().map(row => row.classList.contains(nodeSelected))).toEqual([false, false, true])

    fireEvent.click(rows()[0]!)
    expect(onFileOpen).toHaveBeenCalledExactlyOnceWith('/repo/db/schema.sql', 'branch')
  })

  it('shows the lines and the viewed mark of a committed file in the default tree view', async () => {
    const file = (path: string, name: string) => ({ ...makeDirFixture(path, name), isDir: false })
    const folders: Record<string, ReturnType<typeof makeDirFixture>[]> = {
      '/repo': [makeDirFixture('/repo/src', 'src'), file('/repo/README.md', 'README.md')],
      '/repo/src': [file('/repo/src/app.ts', 'app.ts')],
    }
    vi.mocked(workerFile.listDirectory).mockImplementation((async (_workerId: string, { path }: { path: string }) => {
      const entries = folders[path] ?? []
      return { listings: [{ path, entries, truncated: false, totalEntries: entries.length }] }
    }) as never)
    const { handle } = await renderBranch()
    await settle()
    expect(handle().viewMode()).toBe('tree')
    await waitFor(() => expect(findTreeRowByName('src')).toBeDefined())
    fireEvent.click(findTreeRowByName('src')!)
    await waitFor(() => expect(findTreeRowByName('app.ts')).toBeDefined())
    const rowOf = (name: string) => findTreeRowByName(name)!
    expect(rowOf('README.md').querySelector('[data-testid="git-diff-stats"]')).toHaveTextContent('+1')
    expect(rowOf('README.md').querySelector('[data-testid="files-viewed"]')).toBeNull()
    expect(rowOf('app.ts').querySelector('[data-testid="git-diff-stats"]')).toBeNull()
    expect(rowOf('app.ts').querySelector('[data-testid="files-viewed"]')).toHaveTextContent('Viewed')
    expect(rowOf('src').querySelector('[data-testid="git-diff-stats"]')).toHaveTextContent('+3 -1')
  })

  it('defaults both Branch and Changes to Tree View and shares one persisted view mode', async () => {
    const { handle } = await renderBranch()
    await settle()
    expect(handle().viewMode()).toBe('tree')
    expect(screen.queryByTestId('files-flat-list')).toBeNull()

    handle().setViewMode('flat')
    expect(screen.getByTestId('files-flat-list')).toBeInTheDocument()
    await waitFor(() => expect(
      localStorageGet(`${PREFIX_FILES_VIEW_MODE}${WORKER_ID}:${WORKING_DIR}`),
    ).toBe('flat'))

    fireEvent.click(screen.getByTestId('files-filter-changes'))
    expect(handle().viewMode()).toBe('flat')
    expect(screen.queryByTestId('files-branch-header')).toBeNull()

    handle().setViewMode('tree')
    fireEvent.click(screen.getByTestId('files-filter-branch'))
    expect(handle().viewMode()).toBe('tree')
  })

  it('falls back to tree view when persisted view mode is corrupt', async () => {
    localStorageSet(`${PREFIX_FILES_VIEW_MODE}${WORKER_ID}:${WORKING_DIR}`, 'invalid-mode')
    const { handle } = await renderBranch()
    await settle()
    expect(handle().viewMode()).toBe('tree')
  })

  it('falls back effectiveSortOrder off Branch when Review Risk is selected, preserving preference', async () => {
    const { handle } = await renderBranch()
    await settle()
    handle().setSortOrder({ key: 'review-risk', direction: 'desc' })
    expect(handle().allowReviewRisk()).toBe(true)
    expect(handle().effectiveSortOrder()).toEqual({ key: 'review-risk', direction: 'desc' })

    fireEvent.click(screen.getByTestId('files-filter-changes'))
    expect(handle().allowReviewRisk()).toBe(false)
    expect(handle().effectiveSortOrder()).toEqual(DEFAULT_FILE_SORT_ORDER)
    expect(handle().sortOrder()).toEqual({ key: 'review-risk', direction: 'desc' })

    fireEvent.click(screen.getByTestId('files-filter-branch'))
    expect(handle().allowReviewRisk()).toBe(true)
    expect(handle().effectiveSortOrder()).toEqual({ key: 'review-risk', direction: 'desc' })
  })

  it('shows why the branch has no list, with a usable menu', async () => {
    vi.mocked(workerGit.listGitBranchChanges).mockRejectedValue(new ConnectError('This branch and main have no common history.', Code.FailedPrecondition))
    const { handle } = await renderBranch()
    handle().setViewMode('flat')
    await settle()
    expect(screen.getByTestId('files-branch-error')).toHaveTextContent('This branch and main have no common history.')
    expect(screen.getByTestId('files-flat-list')).toHaveTextContent('')
    expect(screen.getByTestId('files-base-branch')).toBeEnabled()
  })

  it('says that a branch changes nothing, and that the list is cut', async () => {
    vi.mocked(workerGit.listGitBranchChanges).mockResolvedValue(create(ListGitBranchChangesResponseSchema, { branch: 'feat', baseRef: 'main', truncated: true }))
    const { handle } = await renderBranch()
    handle().setViewMode('flat')
    await settle()
    expect(screen.getByTestId('files-flat-list')).toHaveTextContent('No changes')
    expect(screen.getByTestId('files-branch-header')).toHaveTextContent('The branch changes more files than this list can show.')
  })

  it('counts no viewed files on a detached HEAD', async () => {
    vi.mocked(workerGit.listGitBranchChanges).mockResolvedValue(create(ListGitBranchChangesResponseSchema, { baseRef: 'main', files: FILES_OF_BRANCH }))
    vi.mocked(workerGit.listReviewMarks).mockRejectedValue(new ConnectError('Check out a branch to review it.', Code.FailedPrecondition))
    const { handle } = await renderBranch()
    handle().setViewMode('flat')
    await settle()
    expect(rows()).toHaveLength(3)
    expect(screen.queryByTestId('files-branch-viewed')).toBeNull()
  })
})

describe('FilesSection Changes sub-filter and inline search', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.mocked(workerFile.globFiles).mockReset()
    vi.mocked(workerFile.globFiles).mockResolvedValue({ paths: [], truncated: false } as never)
  })

  it('shows the All/Staged/Unstaged sub-filter inside Changes only when staged files exist', () => {
    const unstagedOnly = [gitEntry({ path: 'src/unstaged.ts', staged: false })]
    const first = renderSection(unstagedOnly)
    fireEvent.click(screen.getByTestId('files-filter-changes'))
    expect(screen.queryByTestId('files-changes-subfilter')).toBeNull()
    first.unmount()

    const mixed = [
      gitEntry({ path: 'src/staged.ts', staged: true }),
      gitEntry({ path: 'src/unstaged.ts', staged: false }),
    ]
    const second = renderSection(mixed)
    fireEvent.click(screen.getByTestId('files-filter-changes'))
    second.handle().setViewMode('flat')
    const subFilter = screen.getByTestId('files-changes-subfilter')
    expect(subFilter).toBeInTheDocument()
    expect(flatListNames()).toEqual(['src/staged.ts', 'src/unstaged.ts'])

    fireEvent.click(screen.getByRole('radio', { name: 'Staged 1' }))
    expect(flatListNames()).toEqual(['src/staged.ts'])

    fireEvent.click(screen.getByRole('radio', { name: 'Unstaged 1' }))
    expect(flatListNames()).toEqual(['src/unstaged.ts'])
  })

  it('filters Changes instantly with match count, Escape clear, and ArrowDown focus', async () => {
    const { handle } = renderSection(FILES)
    fireEvent.click(screen.getByTestId('files-filter-changes'))
    handle().setViewMode('flat')

    const input = screen.getByTestId('files-search-input') as HTMLInputElement
    fireEvent.input(input, { target: { value: 'ban' } })
    expect(screen.getByTestId('files-search-count')).toHaveTextContent('1 / 3')
    expect(flatListNames()).toEqual(['src/banana.md'])
    expect(screen.getByTestId('files-search-match')).toHaveTextContent('ban')

    fireEvent.keyDown(input, { key: 'ArrowDown' })
    expect(document.activeElement).toBe(screen.getByTestId('files-flat-list-item'))

    fireEvent.input(input, { target: { value: 'nomatch' } })
    expect(screen.getByTestId('files-search-count')).toHaveTextContent('0 / 3')
    expect(screen.getByTestId('files-flat-list')).toHaveTextContent('No matching files')

    fireEvent.keyDown(input, { key: 'Escape' })
    expect(input.value).toBe('')
    expect(flatListNames()).toHaveLength(3)
  })

  it('clears active search on directoryReveal', async () => {
    const [reveal, setReveal] = createSignal<DirectoryRevealRequest | undefined>(undefined)
    render(() => (
      <FilesSection
        workerId={WORKER_ID}
        workingDir={WORKING_DIR}
        homeDir="/home/alice"
        flavor="posix"
        fileTreePath={WORKING_DIR}
        onFileSelect={() => {}}
        gitStatusStore={fakeGitStore(FILES)}
        hasActiveFileTab={false}
        directoryReveal={reveal()}
      />
    ))
    const input = screen.getByTestId('files-search-input') as HTMLInputElement
    fireEvent.input(input, { target: { value: 'banana' } })
    expect(input.value).toBe('banana')

    setReveal({ path: '/repo/src', nonce: 1 })
    await waitFor(() => expect(input.value).toBe(''))
  })

  it('debounces All-tab globFiles search with literal, ignoreCase, excludeHidden, truncation, stale-discard, and error states', async () => {
    vi.useFakeTimers()
    let resolveFirst!: (value: { paths: string[], truncated: boolean }) => void
    const firstPromise = new Promise<{ paths: string[], truncated: boolean }>((resolve) => {
      resolveFirst = resolve
    })
    vi.mocked(workerFile.globFiles)
      .mockImplementationOnce(() => firstPromise as never)
      .mockResolvedValueOnce({ paths: ['routes/[id].tsx'], truncated: true } as never)
      .mockRejectedValueOnce(new Error('permission denied'))

    const { handle } = renderSection([])
    // Hide hidden files so excludeHidden: true is passed.
    handle().toggleShowHiddenFiles()
    expect(handle().showHiddenFiles()).toBe(false)

    const input = screen.getByTestId('files-search-input') as HTMLInputElement
    fireEvent.input(input, { target: { value: 'old' } })
    await vi.advanceTimersByTimeAsync(180)
    expect(workerFile.globFiles).toHaveBeenCalledTimes(1)
    expect(workerFile.globFiles).toHaveBeenLastCalledWith(
      WORKER_ID,
      {
        path: WORKING_DIR,
        pattern: 'old',
        limit: 200,
        ignoreCase: true,
        excludeHidden: true,
        literal: true,
      },
      expect.objectContaining({ signal: expect.any(AbortSignal) }),
    )

    // Supersede before the first request resolves.
    fireEvent.input(input, { target: { value: '[id]' } })
    await vi.advanceTimersByTimeAsync(180)
    expect(workerFile.globFiles).toHaveBeenCalledTimes(2)
    await Promise.resolve()
    await Promise.resolve()

    // Now resolve the stale first response — it must be discarded.
    resolveFirst({ paths: ['stale.ts'], truncated: false })
    await Promise.resolve()
    await Promise.resolve()

    expect(flatListNames()).toEqual(['routes/[id].tsx'])
    expect(screen.getByTestId('files-search-truncated')).toBeInTheDocument()
    expect(screen.getByTestId('files-search-count')).toHaveTextContent('1+')

    // Trigger RPC error state.
    fireEvent.input(input, { target: { value: 'boom' } })
    await vi.advanceTimersByTimeAsync(180)
    await Promise.resolve()
    await Promise.resolve()
    expect(screen.getByTestId('files-search-error')).toHaveTextContent('permission denied')
  })

  it('preserves workingDir-relative paths when All-tab search matches a changed file inside a repo subdirectory', async () => {
    vi.useFakeTimers()
    const subdir = '/repo/frontend'
    const key = repoKey(WORKER_ID, subdir)
    vi.mocked(workerFile.globFiles).mockResolvedValueOnce({
      paths: ['src/app.ts'],
      truncated: false,
    } as never)

    const onFileOpen = vi.fn()
    render(() => {
      const store = createRepoGitStore()
      store.upsert(key, {
        workerId: WORKER_ID,
        toplevel: WORKING_DIR,
        repoRoot: WORKING_DIR,
        files: [
          create(GitFileStatusEntrySchema, {
            path: 'frontend/src/app.ts',
            unstagedStatus: GitFileStatusCode.MODIFIED,
            linesAdded: 4,
            linesDeleted: 1,
          }),
        ],
      })
      store.setFocusedKey(key)
      return (
        <FilesSection
          workerId={WORKER_ID}
          workingDir={subdir}
          homeDir="/home/alice"
          flavor="posix"
          fileTreePath={subdir}
          activeFilePath="/repo/frontend/src/app.ts"
          onFileSelect={() => {}}
          onFileOpen={onFileOpen}
          gitStatusStore={store}
          hasActiveFileTab={true}
        />
      )
    })

    const input = screen.getByTestId('files-search-input') as HTMLInputElement
    fireEvent.input(input, { target: { value: 'app' } })
    await vi.advanceTimersByTimeAsync(180)
    await Promise.resolve()
    await Promise.resolve()

    const row = screen.getByTestId('files-flat-list-item')
    expect(row.textContent).toBe('src/app.ts+4 -1')
    expect(row).toHaveAttribute('data-active', 'true')
    expect(row).toHaveAttribute('aria-selected', 'true')

    fireEvent.click(row)
    expect(onFileOpen).toHaveBeenCalledExactlyOnceWith('/repo/frontend/src/app.ts', 'all')
  })

  it('re-runs All-tab globFiles search when FilesSectionHandle.refresh() is called', async () => {
    vi.useFakeTimers()
    vi.mocked(workerFile.globFiles)
      .mockRejectedValueOnce(new Error('temporary error'))
      .mockResolvedValueOnce({ paths: ['src/found.ts'], truncated: false } as never)

    const { handle } = renderSection([])
    const input = screen.getByTestId('files-search-input') as HTMLInputElement
    fireEvent.input(input, { target: { value: 'found' } })
    await vi.advanceTimersByTimeAsync(180)
    await Promise.resolve()
    await Promise.resolve()
    expect(workerFile.globFiles).toHaveBeenCalledTimes(1)

    handle().refresh()
    await vi.advanceTimersByTimeAsync(180)
    await Promise.resolve()
    await Promise.resolve()
    expect(workerFile.globFiles).toHaveBeenCalledTimes(2)
    expect(screen.getByTestId('files-flat-list-item')).toHaveTextContent('src/found.ts')
  })

  it('clamps non-Git folder state to All and preserves persisted flat viewMode across directoryReveal', async () => {
    const [reveal, setReveal] = createSignal<DirectoryRevealRequest | undefined>(undefined)
    const [inGitRepo, setInGitRepo] = createSignal(true)
    let sectionHandle: FilesSectionHandle | undefined
    const baseStore = fakeGitStore(FILES)
    const store = {
      ...baseStore,
      focusedState: () => (inGitRepo() ? baseStore.focusedState() : undefined),
    }
    render(() => (
      <FilesSection
        workerId={WORKER_ID}
        workingDir={WORKING_DIR}
        homeDir="/home/alice"
        flavor="posix"
        fileTreePath={WORKING_DIR}
        onFileSelect={() => {}}
        gitStatusStore={store}
        hasActiveFileTab={false}
        directoryReveal={reveal()}
        ref={(h) => { sectionHandle = h }}
      />
    ))

    // Switch to Changes + Flat List, then trigger directoryReveal -> view switches to tree transiently without overwriting storage.
    fireEvent.click(screen.getByTestId('files-filter-changes'))
    sectionHandle!.setViewMode('flat')
    expect(sectionHandle!.viewMode()).toBe('flat')
    const storageKey = `${PREFIX_FILES_VIEW_MODE}${WORKER_ID}:${WORKING_DIR}`
    expect(localStorageGet(storageKey)).toBe('flat')

    setReveal({ path: '/repo/src', nonce: 1 })
    await waitFor(() => expect(sectionHandle!.viewMode()).toBe('tree'))
    expect(localStorageGet(storageKey)).toBe('flat')

    // Switching the store out of a Git repo clamps isFiltered() to false so non-Git folders never stall.
    setInGitRepo(false)
    expect(sectionHandle!.isFiltered()).toBe(false)
  })
})
