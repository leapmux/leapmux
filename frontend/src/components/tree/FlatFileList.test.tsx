import type { GitFileStatusEntry } from '~/generated/proto/leapmux/v1/common_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { GitFileStatusCode, GitFileStatusEntrySchema } from '~/generated/proto/leapmux/v1/common_pb'
import { withPreferences } from '~/test-support/preferencesProvider'
import { FlatFileList } from './FlatFileList'

const entry = (path: string, init: Partial<GitFileStatusEntry> = {}) => create(GitFileStatusEntrySchema, { path, unstagedStatus: GitFileStatusCode.MODIFIED, ...init } as never)

function setup(paths = ['db/schema.sql', 'src/app.ts', 'README.md'], activeFilePath?: string) {
  const [entries, setEntries] = createSignal(paths.map(path => entry(path)))
  const [active, setActive] = createSignal(activeFilePath)
  const onOpen = vi.fn()
  const onOpenAsChild = vi.fn()
  render(withPreferences(() => (
    <FlatFileList
      entries={entries()}
      root="/repo"
      flavor="posix"
      workerId="w1"
      activeFilePath={active()}
      isViewed={() => false}
      onOpen={onOpen}
      onOpenAsChild={onOpenAsChild}
    />
  )))
  return { setEntries, setActive, onOpen, onOpenAsChild }
}

const rows = () => screen.getAllByRole('treeitem')
const row = (index: number) => rows()[index]!
const tabStops = () => rows().filter(item => item.tabIndex === 0).map(item => item.textContent)
const press = (key: string, init: KeyboardEventInit = {}) => fireEvent.keyDown(document.activeElement!, { key, ...init })

describe('FlatFileList with the keyboard', () => {
  it('is one stop for Tab: the first file, then the one of the active tab, then the last focused one', () => {
    const { setActive } = setup()
    expect(tabStops()).toEqual(['db/schema.sql'])
    setActive('/repo/README.md')
    expect(tabStops()).toEqual(['README.md'])
    expect(row(2)).toHaveAttribute('aria-selected', 'true')
    row(1).focus()
    expect(tabStops()).toEqual(['src/app.ts'])
  })

  it('moves with the arrows, Home, and End, and stops at both ends', () => {
    setup()
    row(0).focus()
    press('ArrowUp')
    expect(row(0)).toHaveFocus()
    press('ArrowDown')
    expect(row(1)).toHaveFocus()
    press('End')
    expect(row(2)).toHaveFocus()
    press('ArrowDown')
    expect(row(2)).toHaveFocus()
    press('ArrowUp')
    expect(row(1)).toHaveFocus()
    press('Home')
    expect(row(0)).toHaveFocus()
  })

  it.each(['Enter', ' '])('opens the file with %j, as a click does', (key) => {
    const { onOpen } = setup()
    row(1).focus()
    press(key)
    expect(onOpen).toHaveBeenCalledExactlyOnceWith('/repo/src/app.ts')
    fireEvent.click(row(2))
    expect(onOpen).toHaveBeenLastCalledWith('/repo/README.md')
  })

  it('does not open a folder that Git lists as one entry', () => {
    const { onOpen } = setup(['new-folder/'])
    row(0).focus()
    press('Enter')
    expect(onOpen).not.toHaveBeenCalled()
  })

  it.each([['ContextMenu', {}], ['F10', { shiftKey: true }]])('opens the menu of the row with %s, whose keys stay in it', async (key, init) => {
    const { onOpen, onOpenAsChild } = setup()
    row(1).focus()
    press(key, init)
    const item = await within(row(1)).findByRole('menuitem', { name: 'Open as Child Tab…' })
    fireEvent.keyDown(item, { key: 'Enter' })
    expect(onOpen).not.toHaveBeenCalled()
    fireEvent.click(item)
    expect(onOpenAsChild).toHaveBeenCalledExactlyOnceWith('/repo/src/app.ts')
    expect(onOpen).not.toHaveBeenCalled()
  })

  // An agent that writes a file makes new entries for the whole list.
  it('keeps the focus when the entries change, and has a stop when the focused file goes away', () => {
    const { setEntries } = setup()
    const focused = row(1)
    focused.focus()
    setEntries([entry('a.ts'), entry('db/schema.sql'), entry('src/app.ts', { linesAdded: 3 })])
    expect(row(2)).toBe(focused)
    expect(focused).toHaveFocus()
    expect(focused).toHaveTextContent('+3')
    setEntries([entry('a.ts'), entry('db/schema.sql')])
    expect(tabStops()).toEqual(['a.ts'])
  })
})
