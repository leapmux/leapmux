import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ImportableMemorySchema } from '~/generated/proto/leapmux/v1/memory_pb'
import type { FakeMemoryWorker } from '~/test-support/fakeMemoryWorker'
import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { Code } from '@connectrpc/connect'
import { cleanup, fireEvent, screen, within } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  AgentCommandAvailability,
  AgentCommandKind,
  AgentCommandOrigin,
  AgentCommandSchema,
  AgentCommandSource,
  AgentProvider,
  ListAgentCommandsResponseSchema,
  PermissionPresetKind,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { MemoryImportState } from '~/generated/proto/leapmux/v1/memory_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { levels, memoryMachine, memoryMachines, memoryWorkerRpc, refused } from '~/test-support/fakeMemoryWorker'
import { idle, press, renderMemoryView, type } from '~/test-support/memoryView'

const { showInfoToast, showWarnToast } = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn() }))
vi.mock('~/components/common/Toast', async importOriginal => ({ ...await importOriginal<object>(), showInfoToast, showWarnToast }))
vi.mock('~/stores/workerInfo.store', () => ({ workerInfoStore: { getName: (id: string) => id, getAppearance: () => null, getOs: () => undefined, workerInfo: () => ({ homeDir: '/home/me', os: 'linux' }) } }))
vi.mock('~/api/workerRpc', () => memoryWorkerRpc())
const { MemoryDialog } = await import('./MemoryDialog')
const { createMemoryStore } = await import('~/stores/memory.store')
const { resetSkillSourceCacheForTests } = await import('~/lib/completion/sources/skillSource')
const parts = { MemoryDialog, createMemoryStore }

const { NEW, SAVED, CHANGED, BOTH_CHANGED, DELETED, SECRET, TOO_LONG, UNREADABLE, INCOMPLETE } = MemoryImportState
const REPO = 'github.com/acme/payments-api'
type Item = MessageInitShape<typeof ImportableMemorySchema>

function note(itemId: string, item: Omit<Item, '$typeName'> = {}): Item {
  return { itemId, title: itemId, text: `The text of ${itemId}.`, parts: 1, state: NEW, itemSha256: new TextEncoder().encode(itemId), ...item }
}
const inRepository = (itemId: string, item: Omit<Item, '$typeName'> = {}) => note(itemId, { repositoryKey: REPO, folder: '/src/payments-api', suggestedLevel: levels.repository(REPO), ...item })

beforeEach(() => setStorageAccountForTests('user-1'))
afterEach(() => {
  cleanup()
  resetSkillSourceCacheForTests()
  memoryMachines.clear()
  vi.clearAllMocks()
})

const dialog = () => screen.getByTestId('memory-import')
const row = (id: string) => dialog().querySelector<HTMLElement>(`[data-memory-import="${id}"]`)!
const box = (id: string) => within(row(id)).getByRole<HTMLInputElement>('checkbox')
const footer = () => within(dialog()).getAllByRole('button').at(-1)!
const group = (name: string) => within(dialog()).getByRole('region', { name })

async function open(machine: FakeMemoryWorker, items: Item[], target = {}) {
  machine.programs = machine.programs.length > 0
    ? machine.programs
    : [{ program: AgentProvider.CLAUDE_CODE, notes: items.length }]
  machine.items = items
  machine.give('seed', { title: 'Seed', level: levels.repository(REPO) })
  const view = await renderMemoryView(parts, { level: `repository:${REPO}`, ...target })
  fireEvent.click(screen.getByTestId('memory-level-more'))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Import…' }))
  await idle()
  return view
}

async function check(...ids: string[]) {
  for (const id of ids)
    fireEvent.click(box(id))
  await idle()
}

async function chooseLevel(trigger: HTMLElement, name: string) {
  fireEvent.click(within(trigger).getByTestId('memory-import-level-trigger'))
  await idle()
  fireEvent.click(within(trigger).getByRole('menuitemradio', { name }))
  await idle()
}

async function chooseFile(content: string | Uint8Array, name = 'leapmux-memory.md') {
  const file = new File([content as BlobPart], name)
  fireEvent.change(screen.getByTestId('memory-import-file'), { target: { files: [file] } })
  await idle()
}

describe('the notes of a program', () => {
  it('lists the notes by their folder, with nothing selected', async () => {
    const machine = memoryMachine('mac-mini')
    await open(machine, [
      note('rooms', { title: 'Meeting rooms', folder: '/home/me/notes' }),
      inRepository('clock', { title: 'Fake clock', modifiedAt: timestampFromDate(new Date(Date.now() - 3 * 24 * 3600 * 1000)) }),
      inRepository('commits', { title: 'Small commits', suggestedLevel: levels.user() }),
      inRepository('release', { title: 'The release', parts: 3 }),
      note('loose', { title: 'Loose' }),
    ])
    expect(machine.requestsOf('listImportableMemories')).toMatchObject([{ origin: { origin: { case: 'program', value: AgentProvider.CLAUDE_CODE } } }])
    // The repository whose menu opened the dialog stands first.
    expect(within(dialog()).getAllByRole('region').map(region => region.getAttribute('aria-label'))).toEqual(['acme/payments-api', '~/notes', 'Without a folder'])
    expect(group('acme/payments-api')).toHaveTextContent('0 of 3 selected')
    expect(group('~/notes')).toHaveTextContent('no repository')
    expect(row('clock')).toHaveTextContent('3d ago·18 bytes')
    expect(row('release')).toHaveTextContent('split into 33 entries')
    expect(within(row('commits')).getByTestId('memory-import-level-trigger')).toHaveTextContent('You')
    expect(within(row('clock')).getByTestId('memory-import-level-trigger')).toHaveTextContent('Repository')
    expect(within(row('rooms')).getByTestId('memory-import-level-trigger')).toHaveTextContent('Choose a level')
    expect(footer()).toHaveTextContent('Import')
    expect(footer()).toBeDisabled()
  })

  it('keeps the selection when the list of the machines arrives again', async () => {
    const machine = memoryMachine('mac-mini')
    const { offline } = await open(machine, [inRepository('a'), inRepository('b')])
    await check('a')
    const reads = machine.requestsOf('listImportableMemories').length
    // The same machines, in a new list.
    await offline()
    expect(box('a').checked).toBe(true)
    expect(footer()).toHaveTextContent('Import 1 Entry')
    expect(machine.requestsOf('listImportableMemories')).toHaveLength(reads)
  })

  it('selects a group, sets its level, and imports with the digest of each text', async () => {
    const machine = memoryMachine('mac-mini')
    await open(machine, [inRepository('a'), inRepository('b', { parts: 3 }), inRepository('c', { state: SAVED }), note('d', { folder: '/x' })])
    const all = within(group('acme/payments-api')).getByRole<HTMLInputElement>('checkbox', { name: 'Import everything of acme/payments-api' })
    await check('a')
    expect(all.indeterminate).toBe(true)
    expect(all.checked).toBe(false)
    fireEvent.click(all)
    await idle()
    expect(all.indeterminate).toBe(false)
    expect(all.checked).toBe(true)
    expect(box('b').checked).toBe(true)
    expect(footer()).toHaveTextContent('Import 4 Entries')
    await check('d')
    expect(footer()).toBeDisabled()
    await chooseLevel(group('/x').firstElementChild as HTMLElement, 'Token store')
    expect(footer()).toBeEnabled()
    fireEvent.click(footer())
    await idle()
    expect(machine.requestsOf('importMemories')).toHaveLength(1)
    expect(machine.requestsOf('importMemories')[0].selections).toEqual([
      { itemId: 'a', itemSha256: new TextEncoder().encode('a'), level: levels.repository(REPO) },
      { itemId: 'b', itemSha256: new TextEncoder().encode('b'), level: levels.repository(REPO) },
      { itemId: 'd', itemSha256: new TextEncoder().encode('d'), level: levels.workspace('w1') },
    ])
    expect(showInfoToast).toHaveBeenCalledWith('Imported 3 entries.')
    expect(screen.queryByTestId('memory-import')).toBeNull()
    fireEvent.click(screen.getByTestId('memory-level-more'))
  })

  it.each([
    [SAVED, 'Saved already', false],
    [CHANGED, 'Changed since the last import', true],
    [BOTH_CHANGED, 'Both changed', true],
    [DELETED, 'Deleted before', true],
    [SECRET, 'Contains a secret', false],
    [UNREADABLE, 'Cannot be read', false],
    [TOO_LONG, 'Too long', false],
    [INCOMPLETE, '2 of 5 parts are missing', true],
  ])('says what state %i means', async (state, text, usable) => {
    await open(memoryMachine('mac-mini'), [inRepository('a', { state, parts: 5, entryIds: ['x', 'y', 'z'] })])
    expect(within(row('a')).getByText(text)).toBeVisible()
    expect(box('a').disabled).toBe(!usable)
    if (state === UNREADABLE)
      expect(row('a')).toHaveTextContent('LeapMux cannot read this note.')
    // An entry that exists keeps its level.
    expect(within(row('a')).queryByTestId('memory-import-level-trigger') !== null).toBe(state === DELETED || state === TOO_LONG)
  })

  it('shows both texts of an entry that changed on both sides', async () => {
    const machine = memoryMachine('mac-mini')
    await open(machine, [inRepository('a', { state: BOTH_CHANGED, savedText: 'Mine.', text: 'Theirs.' }), inRepository('b', { state: BOTH_CHANGED, savedText: 'Mine too.' })])
    expect(row('a')).toHaveTextContent('In LeapMuxMine.In Claude CodeTheirs.')
    await press('Use Theirs', row('a'))
    expect(box('a').checked).toBe(true)
    expect(row('a')).not.toHaveTextContent('In LeapMux')
    await press('Keep Mine', row('b'))
    expect(box('b').checked).toBe(false)
    expect(row('b')).not.toHaveTextContent('In LeapMux')
    expect(footer()).toHaveTextContent('Import 1 Entry')
  })

  it('imports a note with a paragraph that is too long after an edit', async () => {
    const machine = memoryMachine('mac-mini')
    await open(machine, [inRepository('a', { title: 'Architecture notes', state: TOO_LONG, text: `Short.\n\n${'x'.repeat(6120)}` })])
    expect(row('a')).toHaveTextContent('“Architecture notes” has a paragraph of 6,120 bytes, and an entry holds 4,096. Edit it, or leave it out.')
    await press('Edit', row('a'))
    await type(within(row('a')).getByLabelText('Text of “Architecture notes”'), 'x'.repeat(4097))
    expect(box('a')).toBeDisabled()
    await type(within(row('a')).getByLabelText('Text of “Architecture notes”'), 'Shorter.')
    expect(row('a')).not.toHaveTextContent('has a paragraph of')
    await check('a')
    fireEvent.click(footer())
    await idle()
    expect(machine.requestsOf('importMemories')[0].selections).toMatchObject([{ itemId: 'a', text: 'Shorter.' }])
  })

  it('refuses more entries than a level has room for', async () => {
    const machine = memoryMachine('mac-mini')
    for (let i = 0; i < 487; i++)
      machine.give(`e${i}`, { title: `E${i}`, level: levels.repository(REPO) })
    await open(machine, [inRepository('a', { parts: 13 }), inRepository('b', { state: CHANGED, parts: 9 })])
    await check('a', 'b')
    expect(within(dialog()).getByRole('alert')).toHaveTextContent('acme/payments-api has room for 12 more entries, and you selected 13. Select fewer, or choose another level.')
    expect(footer()).toBeDisabled()
    await check('a')
    expect(footer()).toBeEnabled()
  })

  it('warns when the notes are longer than what an agent reads', async () => {
    await open(memoryMachine('mac-mini'), [inRepository('a', { text: 'x'.repeat(12_000) }), inRepository('b', { text: 'x'.repeat(8480) })])
    expect(within(dialog()).getByText('Claude Code has 2 notes with 20.0 KiB. An agent reads at most 16.0 KiB at its start. Select only what every agent needs.')).toBeVisible()
  })

  it('shows a note that the program changed meanwhile', async () => {
    const machine = memoryMachine('mac-mini')
    await open(machine, [inRepository('a', { title: 'Fake clock' }), inRepository('b')])
    await check('a', 'b')
    machine.changedItems = [inRepository('a', { title: 'Fake clock', text: 'The new text.' })]
    fireEvent.click(footer())
    await idle()
    expect(within(dialog()).getByText('Claude Code changed “Fake clock” meanwhile, so LeapMux did not save it. The list shows the new text.')).toBeVisible()
    expect(within(row('b')).getByText('Saved already')).toBeVisible()
    expect(box('a').checked).toBe(false)
    fireEvent.click(within(row('a')).getByRole('button', { name: 'Fake clock' }))
    expect(within(row('a')).getByLabelText('Text of “Fake clock”')).toHaveValue('The new text.')
  })

  it('imports the rest after an interruption', async () => {
    const machine = memoryMachine('mac-mini')
    await open(machine, [inRepository('a', { parts: 2 }), inRepository('b'), inRepository('c')])
    await check('a', 'b', 'c')
    // The machine saves the first note, and then its connection ends.
    machine.before = (method) => {
      if (method !== 'importMemories')
        return
      machine.items = machine.items.map(item => (item.itemId === 'a' ? { ...item, state: SAVED } : item))
      throw new ChannelError('transport', 'The connection ended.')
    }
    fireEvent.click(footer())
    await idle()
    expect(within(dialog()).getByText('2 of 4 entries are saved. mac-mini did not answer.')).toBeVisible()
    machine.before = undefined
    await press('Import the Rest', dialog())
    expect(machine.requestsOf('importMemories')[1].selections.map(({ itemId }: { itemId: string }) => itemId)).toEqual(['b', 'c'])
    expect(showInfoToast).toHaveBeenCalledWith('Imported 2 entries.')
  })

  it('says what the machine refuses, and that nothing is saved', async () => {
    const machine = memoryMachine('mac-mini')
    await open(machine, [inRepository('a')])
    await check('a')
    machine.before = (method) => {
      if (method === 'importMemories')
        throw refused(Code.InvalidArgument, '“a”: This text contains a GitHub token.')
    }
    fireEvent.click(footer())
    await idle()
    expect(within(dialog()).getByText('0 of 1 entries are saved. “a”: This text contains a GitHub token.')).toBeVisible()
    expect(within(dialog()).queryByRole('button', { name: 'Import the Rest' })).toBeNull()
    expect(box('a').checked).toBe(true)
  })

  it('resolves @skill: mentions in ImportItemTextField when editing an importable note', async () => {
    const listCommandsRpc = vi.fn(async () => create(ListAgentCommandsResponseSchema, {
      commands: [
        create(AgentCommandSchema, {
          name: 'audit-notes',
          description: 'Audit memory notes',
          kind: AgentCommandKind.SKILL,
          source: AgentCommandSource.USER,
          leadingText: '/audit-notes ',
          availability: AgentCommandAvailability.AVAILABLE,
          userInvocable: true,
        }),
      ],
      origin: AgentCommandOrigin.PREDICTED,
      triggerPrefixes: ['/'],
      revision: 1n,
    }))
    resetSkillSourceCacheForTests(listCommandsRpc)

    const machine = memoryMachine('mac-mini')
    await open(machine, [inRepository('a', { title: 'Architecture notes', text: 'Initial.' })])
    fireEvent.click(within(row('a')).getByRole('button', { name: 'Architecture notes' }))
    const textarea = within(row('a')).getByLabelText('Text of “Architecture notes”') as HTMLTextAreaElement

    textarea.value = 'Run @skill:aud'
    textarea.setSelectionRange(14, 14)
    fireEvent.input(textarea)

    expect(await within(dialog()).findByRole('option', { name: /\/audit-notes/ })).toBeInTheDocument()
    expect(listCommandsRpc).toHaveBeenCalledWith(
      'mac-mini',
      expect.objectContaining({
        target: expect.objectContaining({
          case: 'draft',
          value: expect.objectContaining({ provider: AgentProvider.UNSPECIFIED }),
        }),
      }),
    )

    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    expect(textarea.value).toBe('Run [／audit-notes](leapmux:skill/audit-notes) ')
  })
})

describe('the source', () => {
  async function pickOption(trigger: string, name: string | RegExp) {
    fireEvent.click(within(dialog()).getByTestId(trigger))
    await idle()
    fireEvent.click(within(dialog()).getByRole('menuitemradio', { name }))
    await idle()
  }

  it('says that a program has a form that nobody knows, and reads another one', async () => {
    const machine = memoryMachine('mac-mini')
    machine.programs = [{ program: AgentProvider.GROK_BUILD, problem: 'schema 3' }, { program: AgentProvider.CODEX, notes: 125 }]
    await open(machine, [inRepository('a')])
    // The first program without a problem opens the list.
    expect(within(dialog()).getByTestId('memory-import-program-trigger')).toHaveTextContent('Codex125')
    await pickOption('memory-import-program-trigger', /^Grok Build/)
    expect(within(dialog()).getByText('Grok Build stores its notes in a newer form. LeapMux does not know it yet, so it imports nothing.')).toBeVisible()
    expect(row('a')).toBeNull()
    expect(machine.requestsOf('listImportableMemories')).toHaveLength(1)
  })

  it('says that a machine has no notes, and asks another one', async () => {
    const machine = memoryMachine('mac-mini')
    const laptop = memoryMachine('laptop')
    laptop.position = 0n
    machine.programs = []
    machine.give('seed', { title: 'Seed', level: levels.repository(REPO) })
    laptop.programs = [{ program: AgentProvider.CODEX, notes: 1 }]
    laptop.items = [note('from-laptop')]
    await renderMemoryView(parts, { level: `repository:${REPO}` })
    fireEvent.click(screen.getByTestId('memory-level-more'))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Import…' }))
    await idle()
    expect(within(dialog()).getByText('No agent program keeps notes on mac-mini.')).toBeVisible()
    await pickOption('memory-import-machine-trigger', 'laptop')
    expect(row('from-laptop')).toBeInTheDocument()
    expect(laptop.requestsOf('listImportableMemories')).toHaveLength(1)
  })

  it('says that the chosen machine went offline', async () => {
    const { offline } = await open(memoryMachine('mac-mini'), [inRepository('a')])
    await offline('mac-mini')
    expect(within(dialog()).getByText(/^No machine is online\. Start one of your machines, because it has the notes\.$|^mac-mini is offline\. Start its Worker, or choose another machine\.$/)).toBeVisible()
    expect(row('a')).toBeNull()
  })

  it('shows why the notes did not load, and reads again', async () => {
    const machine = memoryMachine('mac-mini')
    machine.before = (method) => {
      if (method === 'listImportableMemories')
        throw refused(Code.PermissionDenied, 'This needs the right to read files.')
    }
    await open(machine, [inRepository('a')])
    expect(within(dialog()).getByText('This needs the right to read files.')).toBeVisible()
    machine.before = undefined
    await press('Retry', dialog())
    expect(row('a')).toBeInTheDocument()
  })
})

describe('an exported file', () => {
  const FILE_ITEMS: Item[] = [
    note('1', { title: 'Instructions', suggestedLevel: levels.user(), other: { case: 'levelInstructions', value: {} } }),
    note('2', { title: 'Small commits', suggestedLevel: levels.user() }),
    inRepository('3', { title: 'Fake clock', state: BOTH_CHANGED, savedText: 'Mine.' }),
    inRepository('4', { title: 'Port', state: SAVED }),
    note('5', { title: 'Staging', goneLevel: { level: levels.workspace('gone'), name: 'Old spike' } }),
    note('6', { title: 'On call', other: { case: 'role', value: { name: 'On call', instructions: 'x', agents: [{ provider: AgentProvider.CLAUDE_CODE, permissions: { case: 'permissionPreset', value: PermissionPresetKind.SMART } }] } } }),
    note('7', { title: 'a, b', text: '', other: { case: 'repositoryGroup', value: { repositoryKeys: ['a.example/x', 'b.example/x'] } } }),
    note('8', { title: 'Damaged', text: '', state: UNREADABLE }),
  ]

  it('selects everything that is new, and imports it', async () => {
    const machine = memoryMachine('mac-mini')
    await open(machine, [])
    machine.items = FILE_ITEMS
    await chooseFile('<!-- leapmux-memory-export 1 -->\n')
    expect(screen.getByRole('dialog', { name: 'Import a File' })).toBeVisible()
    expect(within(dialog()).queryByTestId('memory-import-machine-trigger')).toBeNull()
    expect(within(dialog()).getByText(/^leapmux-memory\.md · 33 B\. It has the entries,/)).toBeVisible()
    expect(within(dialog()).getAllByRole('region').map(region => region.getAttribute('aria-label'))).toEqual(['acme/payments-api', 'You', 'Old spike', 'Roles', 'Linked repositories', 'Without a level'])
    expect(['1', '2', '3', '4', '5', '6', '7', '8'].filter(id => box(id).checked)).toEqual(['1', '2', '6', '7'])
    expect(group('Old spike')).toHaveTextContent('this workspace does not exist any more')
    expect(within(row('3')).getByText('Changed since the export')).toBeVisible()
    expect(row('3')).toHaveTextContent('In the file')
    expect(row('6')).toHaveTextContent('instructions, Claude Code, Smart')
    expect(row('7')).toHaveTextContent('a.example/x and b.example/x')
    expect(row('8')).toHaveTextContent('LeapMux cannot read this item.')
    // Only an item without a level asks for one.
    expect(within(row('2')).queryByTestId('memory-import-level-trigger')).toBeNull()
    await check('5')
    expect(footer()).toBeDisabled()
    await chooseLevel(row('5'), 'Token store')
    expect(footer()).toHaveTextContent('Import 5 Items')
    fireEvent.click(footer())
    await idle()
    const request = machine.requestsOf('importMemories')[0]
    expect(request.origin.origin.case).toBe('exportFile')
    expect(new TextDecoder().decode(request.origin.origin.value)).toBe('<!-- leapmux-memory-export 1 -->\n')
    expect(request.selections.map(({ itemId, level }: { itemId: string, level: unknown }) => [itemId, level])).toEqual([
      ['1', levels.user()],
      ['2', levels.user()],
      ['5', levels.workspace('w1')],
      ['6', undefined],
      ['7', undefined],
    ])
    expect(showInfoToast).toHaveBeenCalledWith('Imported 2 entries and 3 other items.')
  })

  it('says that LeapMux cannot read a file, and takes another one', async () => {
    const machine = memoryMachine('mac-mini')
    await open(machine, [])
    machine.before = (method) => {
      if (method === 'listImportableMemories')
        throw refused(Code.InvalidArgument, 'This is no file of leapmux memory export, or a newer version of LeapMux wrote it.')
    }
    await chooseFile('# A README')
    expect(within(dialog()).getByText('This is no file of leapmux memory export, or a newer version of LeapMux wrote it.')).toBeVisible()
    expect(within(dialog()).getByRole('button', { name: 'Choose Another File…' })).toBeEnabled()
    machine.before = undefined
    machine.items = [FILE_ITEMS[1]!]
    await chooseFile('<!-- leapmux-memory-export 1 -->\n\n')
    expect(within(dialog()).queryByText(/^This is no file/)).toBeNull()
    expect(box('2').checked).toBe(true)
  })

  it('reads no file that is too long, and needs a machine', async () => {
    const machine = memoryMachine('mac-mini')
    const { offline } = await open(machine, [])
    await chooseFile(new Uint8Array(8 * 1024 * 1024 + 1), 'big.md')
    expect(within(dialog()).getByText('big.md is longer than 8.0 MiB, so LeapMux does not read it.')).toBeVisible()
    expect(screen.getByRole('dialog', { name: 'Import Memories' })).toBeVisible()
    await chooseFile('<!-- leapmux-memory-export 1 -->\n')
    await offline('mac-mini')
    expect(within(dialog()).getByText('No machine is online. Start one of your machines, because it reads the file.')).toBeVisible()
    expect(footer()).toBeDisabled()
  })
})
