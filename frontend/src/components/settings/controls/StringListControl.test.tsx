import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { MAX_STRING_LIST_ITEMS, StringListControl } from './StringListControl'

afterEach(() => {
  cleanup()
})

describe('StringListControl', () => {
  it('shows an empty state when nothing is configured', () => {
    render(() => (
      <StringListControl value={[]} addLabel="Add font" ariaLabel="Fonts" onChange={vi.fn()} />
    ))
    expect(screen.getByText('None configured')).toBeTruthy()
  })

  it('refuses a blank add and does not call onChange', () => {
    const onChange = vi.fn()
    render(() => (
      <StringListControl value={['Inter']} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))
    const input = screen.getByPlaceholderText('Name') as HTMLInputElement
    fireEvent.input(input, {
      target: { value: '   ' },
    })
    expect((screen.getByRole('button', { name: 'Add font' }) as HTMLButtonElement).disabled).toBe(true)
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onChange).not.toHaveBeenCalled()
  })

  // The same one-sided rule the cap obeys, for the CHARACTER class: this tier
  // refuses what `usersettings.validateFontFamily` refuses and nothing more, so
  // a name that the hub would accept is never blocked here. The hub stores a
  // quote, a backslash, a `$` and a `%` — `buildFontFamily` escapes at the
  // emitter — and a stricter check here would refuse a name the account can
  // already hold.
  it('accepts a name carrying the characters the hub stores', () => {
    const onChange = vi.fn()
    render(() => (
      <StringListControl value={[]} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))
    const input = screen.getByPlaceholderText('Name') as HTMLInputElement
    fireEvent.input(input, {
      target: { value: 'Fira$Code "100%"' },
    })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onChange).toHaveBeenCalledWith(['Fira$Code "100%"'])
  })

  // The other side of the same rule: a name the hub REFUSES must not reach it,
  // or the write fails with the reason arriving as a failed save rather than at
  // the field.
  it('refuses a name the hub would refuse, and says why', () => {
    const onChange = vi.fn()
    render(() => (
      <StringListControl value={[]} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))
    const input = screen.getByPlaceholderText('Name') as HTMLInputElement
    fireEvent.input(input, {
      target: { value: '\u200B\uFEFF' },
    })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onChange).not.toHaveBeenCalled()
    expect(screen.getByText(/must not be empty/i)).toBeTruthy()
  })

  // The control writes the SANITIZED name, not the raw one, and this commit is
  // what made the difference reachable: the rule now FOLDS, so
  // `usersettings.validateFontFamily` REFUSES `Fira  Code` outright. Every
  // other case in this file supplies a name that is already in its sanitized
  // form, so raw and sanitized are equal in each and a regression to writing
  // the raw value passes them all. If it regresses, the user sees the refusal
  // arrive as a failed save with no message at the field.
  it.each([
    ['a repeated space', 'Fira  Code', 'Fira Code'],
    ['a tab', 'Fira\tCode', 'Fira Code'],
    ['surrounding whitespace', '  Fira Code  ', 'Fira Code'],
    ['an invisible format character', 'Fira\u200BCode', 'FiraCode'],
    ['a control character', 'Fira\x00Code', 'FiraCode'],
  ])('writes the cleaned name when the input carries %s', (_label, typed, stored) => {
    const onChange = vi.fn()
    render(() => (
      <StringListControl value={[]} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))
    const input = screen.getByPlaceholderText('Name') as HTMLInputElement
    fireEvent.input(input, {
      target: { value: typed },
    })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onChange).toHaveBeenCalledWith([stored])
  })

  it('removes an item', () => {
    const onChange = vi.fn()
    render(() => (
      <StringListControl value={['Inter', 'Roboto']} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))
    const remove = screen.getAllByRole('button', { name: 'Remove' })[0]
    if (remove === undefined)
      throw new Error('missing remove button')
    fireEvent.click(remove)
    expect(onChange).toHaveBeenCalledWith(['Roboto'])
  })

  // The hub caps the stored list at usersettings.MaxFonts and refuses a
  // longer one. This tier refuses the same boundary, never a stricter one,
  // so an add the hub would accept is never blocked here.
  it('accepts the entry that reaches the cap and refuses the one past it', () => {
    const atCapMinusOne = Array.from({ length: MAX_STRING_LIST_ITEMS - 1 }, (_, i) => `Face ${i}`)
    const onChange = vi.fn()
    const { unmount } = render(() => (
      <StringListControl value={atCapMinusOne} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))
    fireEvent.input(screen.getByPlaceholderText('Name'), {
      target: { value: 'Last' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Add font' }))
    expect(onChange).toHaveBeenCalledWith([...atCapMinusOne, 'Last'])
    const firstCall = onChange.mock.calls[0]
    expect(firstCall?.[0]).toHaveLength(MAX_STRING_LIST_ITEMS)
    unmount()

    const atCap = Array.from({ length: MAX_STRING_LIST_ITEMS }, (_, i) => `Face ${i}`)
    const refused = vi.fn()
    render(() => (
      <StringListControl value={atCap} addLabel="Add font" ariaLabel="Fonts" onChange={refused} />
    ))
    fireEvent.input(screen.getByPlaceholderText('Name'), {
      target: { value: 'OneTooMany' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Add font' }))
    expect(refused).not.toHaveBeenCalled()
    expect(screen.getByText(`Too many entries (max ${MAX_STRING_LIST_ITEMS})`)).toBeTruthy()
  })

  it('escape during rename does not commit, and does not reach the dialog', () => {
    const onChange = vi.fn()
    render(() => (
      <StringListControl value={['Inter']} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))
    fireEvent.dblClick(screen.getByText('Inter'))
    const editor = screen.getByLabelText('Rename Fonts') as HTMLInputElement
    fireEvent.input(editor, {
      target: { value: 'Hack' },
    })
    const escape = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
    editor.dispatchEvent(escape)
    expect(onChange).not.toHaveBeenCalled()
    expect(screen.getByText('Inter')).toBeTruthy()
    // An Escape left unconsumed becomes a close request, and the request
    // closes the Preferences dialog around the edit the user meant to cancel.
    expect(escape.defaultPrevented).toBe(true)
  })
})

/**
 * Reordering was bound to `draggable` alone and renaming to a double-click,
 * so the priority order of a font stack -- the whole point of an ordered
 * list -- needed a mouse.
 */
describe('StringListControl keyboard', () => {
  it('enter on a name starts the rename', () => {
    render(() => (
      <StringListControl value={['Inter']} addLabel="Add font" ariaLabel="Fonts" onChange={vi.fn()} />
    ))
    const name = screen.getByRole('button', { name: 'Rename Inter' })
    fireEvent.keyDown(name, { key: 'Enter' })
    expect(screen.getByLabelText('Rename Fonts')).toBeTruthy()
  })

  it('space on a name starts the rename', () => {
    render(() => (
      <StringListControl value={['Inter']} addLabel="Add font" ariaLabel="Fonts" onChange={vi.fn()} />
    ))
    fireEvent.keyDown(screen.getByRole('button', { name: 'Rename Inter' }), { key: ' ' })
    expect(screen.getByLabelText('Rename Fonts')).toBeTruthy()
  })

  it('alt+ArrowUp moves an entry towards the front', () => {
    const onChange = vi.fn()
    render(() => (
      <StringListControl value={['Inter', 'Roboto', 'Hack']} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))
    fireEvent.keyDown(screen.getByRole('button', { name: 'Rename Roboto' }), { key: 'ArrowUp', altKey: true })
    expect(onChange).toHaveBeenCalledWith(['Roboto', 'Inter', 'Hack'])
  })

  it('alt+ArrowDown moves an entry towards the back', () => {
    const onChange = vi.fn()
    render(() => (
      <StringListControl value={['Inter', 'Roboto', 'Hack']} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))
    fireEvent.keyDown(screen.getByRole('button', { name: 'Rename Inter' }), { key: 'ArrowDown', altKey: true })
    expect(onChange).toHaveBeenCalledWith(['Roboto', 'Inter', 'Hack'])
  })

  it('does nothing at either end of the list', () => {
    const onChange = vi.fn()
    render(() => (
      <StringListControl value={['Inter', 'Roboto']} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))
    fireEvent.keyDown(screen.getByRole('button', { name: 'Rename Inter' }), { key: 'ArrowUp', altKey: true })
    fireEvent.keyDown(screen.getByRole('button', { name: 'Rename Roboto' }), { key: 'ArrowDown', altKey: true })
    expect(onChange).not.toHaveBeenCalled()
  })

  it('leaves a bare arrow key to the browser', () => {
    const onChange = vi.fn()
    render(() => (
      <StringListControl value={['Inter', 'Roboto']} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))
    fireEvent.keyDown(screen.getByRole('button', { name: 'Rename Roboto' }), { key: 'ArrowUp' })
    expect(onChange).not.toHaveBeenCalled()
  })
})

/**
 * The old FontSettings disabled the add affordance for the whole round trip
 * and said when the write landed. Generalizing it into this control dropped
 * both, so a second name could be queued against a list the hub had not
 * accepted yet.
 */
describe('StringListControl busy state', () => {
  it('disables the add affordance while a write is in flight', async () => {
    const pending = deferred<void>()
    render(() => (
      <StringListControl
        value={['Inter']}
        addLabel="Add font"
        ariaLabel="Fonts"
        onChange={() => pending.promise}
      />
    ))
    const input = screen.getByPlaceholderText('Name') as HTMLInputElement
    const addButton = screen.getByRole('button', { name: 'Add font' }) as HTMLButtonElement

    fireEvent.input(input, {
      target: { value: 'Hack' },
    })
    expect(addButton.disabled).toBe(false)
    fireEvent.click(addButton)

    await waitFor(() => expect(input.disabled).toBe(true))
    expect(addButton.disabled).toBe(true)

    pending.resolve()
    await waitFor(() => expect(input.disabled).toBe(false))
  })

  // A write that settles while a LATER one is still in flight must not end
  // the busy state: the add control would re-enable under a list the
  // binding did not accept yet, and a dropped pending list would put the
  // pre-edit prop back on screen under the newer write.
  it('leaves the busy state to the newest write, not the first to settle', async () => {
    const first = deferred<void>()
    const second = deferred<void>()
    let call = 0
    render(() => (
      <StringListControl
        value={['Inter', 'Roboto']}
        addLabel="Add font"
        ariaLabel="Fonts"
        onChange={() => (++call === 1
          ? first.promise
          : second.promise)}
      />
    ))
    const input = screen.getByPlaceholderText('Name') as HTMLInputElement

    // Remove stays live while a write runs, so it is what starts the
    // second one — the add box is disabled by then.
    fireEvent.click(screen.getAllByRole('button', { name: 'Remove' })[0]!)
    await waitFor(() => expect(input.disabled).toBe(true))
    fireEvent.click(screen.getAllByRole('button', { name: 'Remove' })[0]!)
    expect(call).toBe(2)

    first.resolve()
    await new Promise(resolve => setTimeout(resolve, 0))

    expect(input.disabled).toBe(true)
    // The prop still holds both names. Seeing the empty list proves the
    // older reply did not drop the pending one.
    expect(screen.getByText('None configured')).toBeTruthy()

    second.resolve()
    await waitFor(() => expect(input.disabled).toBe(false))
  })

  /**
   * The cap at its boundary, through the ASYNC binding the hub scope uses.
   *
   * The boundary test above writes through a synchronous spy against a fixed
   * prop, so it never meets the pending list at all. Here the entry that
   * REACHES the cap is in flight while the prop still holds the pre-edit
   * list: the rows the control shows are the pending 32, and the add path is
   * closed over the whole round trip -- which is what keeps a second entry
   * from crossing the cap behind a list the hub has not accepted.
   *
   * That closed path is also why the cap's own read of `currentValue()`
   * cannot be reached with a pending list that differs from `props.value`:
   * `pending` is non-null for exactly as long as `busy` is true, and `busy`
   * disables both the name box and the add button. The cap reads the shown
   * list defensively; if the disabled state ever leaves, this boundary needs
   * a test that adds mid-flight.
   */
  it('closes the add path while the entry that reaches the cap is in flight, then refuses the next one', async () => {
    const atCapMinusOne = Array.from({ length: MAX_STRING_LIST_ITEMS - 1 }, (_, i) => `Face ${i}`)
    const [stored, setStored] = createSignal(atCapMinusOne)
    const write = deferred<void>()
    // The hub tier applies the accepted list BEFORE the write resolves
    // (settingsStore merges the reply, then returns), so the control's own
    // bookkeeping settles against a fresh prop.
    const onChange = vi.fn((next: string[]) => write.promise.then(() => setStored(next)))
    render(() => (
      <StringListControl value={stored()} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))
    const input = screen.getByPlaceholderText('Name') as HTMLInputElement
    const addButton = () => screen.getByRole('button', { name: 'Add font' }) as HTMLButtonElement

    fireEvent.input(input, {
      target: { value: 'Last' },
    })
    fireEvent.click(addButton())
    expect(onChange).toHaveBeenCalledWith([...atCapMinusOne, 'Last'])

    await waitFor(() => expect(input.disabled).toBe(true))
    expect(addButton().disabled).toBe(true)
    expect(screen.getAllByRole('button', { name: /^Rename / })).toHaveLength(MAX_STRING_LIST_ITEMS)

    write.resolve()
    await waitFor(() => expect(input.disabled).toBe(false))

    fireEvent.input(input, {
      target: { value: 'OneTooMany' },
    })
    fireEvent.click(addButton())
    expect(onChange).toHaveBeenCalledTimes(1)
    expect(screen.getByText(`Too many entries (max ${MAX_STRING_LIST_ITEMS})`)).toBeTruthy()
    expect(screen.getAllByRole('button', { name: /^Rename / })).toHaveLength(MAX_STRING_LIST_ITEMS)
  })

  // Both handlers recompute the whole list, so they must recompute it from
  // the SAME list -- the one the control shows. A hub-scope binding applies
  // nothing until the RPC returns, so `value` still holds the pre-edit list
  // while the write is in flight.
  it('computes the next edit from the list it is showing, not the stale prop', async () => {
    const onChange = vi.fn(() => deferred<void>().promise)
    render(() => (
      <StringListControl value={['Inter', 'Roboto', 'Hack']} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))
    fireEvent.keyDown(screen.getByRole('button', { name: 'Rename Hack' }), { key: 'ArrowUp', altKey: true })
    expect(onChange).toHaveBeenLastCalledWith(['Inter', 'Hack', 'Roboto'])

    await waitFor(() => expect(screen.getAllByRole('button', { name: /^Rename / })
      .map(el => el.textContent)).toEqual(['Inter', 'Hack', 'Roboto']))

    fireEvent.click(screen.getAllByRole('button', { name: 'Remove' })[2]!)
    expect(onChange).toHaveBeenLastCalledWith(['Inter', 'Hack'])
  })
})

describe('StringListControl touch action buttons', () => {
  it('moves items up and down and disables boundary buttons', () => {
    const onChange = vi.fn()
    render(() => (
      <StringListControl value={['Inter', 'Roboto', 'Hack']} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))

    const moveUpButtons = screen.getAllByRole('button', { name: 'Move Up' }) as HTMLButtonElement[]
    const moveDownButtons = screen.getAllByRole('button', { name: 'Move Down' }) as HTMLButtonElement[]

    expect(moveUpButtons[0]!.disabled).toBe(true)
    expect(moveUpButtons[1]!.disabled).toBe(false)
    expect(moveUpButtons[2]!.disabled).toBe(false)

    expect(moveDownButtons[0]!.disabled).toBe(false)
    expect(moveDownButtons[1]!.disabled).toBe(false)
    expect(moveDownButtons[2]!.disabled).toBe(true)

    fireEvent.click(moveUpButtons[1]!)
    expect(onChange).toHaveBeenCalledTimes(1)
    expect(onChange).toHaveBeenLastCalledWith(['Roboto', 'Inter', 'Hack'])

    fireEvent.click(moveDownButtons[1]!)
    expect(onChange).toHaveBeenCalledTimes(2)
    expect(onChange).toHaveBeenLastCalledWith(['Inter', 'Hack', 'Roboto'])
  })

  it('disables both move buttons for a single-item list', () => {
    const onChange = vi.fn()
    render(() => (
      <StringListControl value={['Inter']} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))

    const moveUp = screen.getByRole('button', { name: 'Move Up' }) as HTMLButtonElement
    const moveDown = screen.getByRole('button', { name: 'Move Down' }) as HTMLButtonElement
    expect(moveUp.disabled).toBe(true)
    expect(moveDown.disabled).toBe(true)
    expect(onChange).not.toHaveBeenCalled()
  })

  it('starts inline editing from the Edit button and hides row edit/move actions while editing', () => {
    const onChange = vi.fn()
    render(() => (
      <StringListControl value={['Inter', 'Roboto']} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))

    fireEvent.click(screen.getAllByRole('button', { name: 'Edit' })[0]!)

    const editor = screen.getByLabelText('Rename Fonts') as HTMLInputElement
    expect(editor.value).toBe('Inter')
    // Only the non-editing row keeps its Edit / Move buttons visible while row 0 is editing.
    expect(screen.getAllByRole('button', { name: 'Edit' })).toHaveLength(1)
    expect(screen.getAllByRole('button', { name: 'Move Up' })).toHaveLength(1)

    fireEvent.input(editor, {
      target: { value: 'IBM Plex Sans' },
    })
    fireEvent.keyDown(editor, { key: 'Enter' })

    expect(onChange).toHaveBeenCalledWith(['IBM Plex Sans', 'Roboto'])
    expect(screen.getAllByRole('button', { name: 'Edit' })).toHaveLength(2)
  })

  it('cancels an active inline edit when moving or removing another row', () => {
    const onChange = vi.fn()
    const { unmount } = render(() => (
      <StringListControl value={['Inter', 'Roboto']} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))

    // Start editing row 0 with an invalid blank draft so blur alone keeps editingIndex open.
    fireEvent.click(screen.getAllByRole('button', { name: 'Edit' })[0]!)
    const editor = screen.getByLabelText('Rename Fonts') as HTMLInputElement
    fireEvent.input(editor, {
      target: { value: '   ' },
    })
    fireEvent.blur(editor)
    expect(screen.getByText(/must not be empty/i)).toBeTruthy()

    // Moving row 1 up clears the failed edit instead of leaving row 0 stuck in edit mode.
    fireEvent.click(screen.getByRole('button', { name: 'Move Up' }))
    expect(onChange).toHaveBeenCalledWith(['Roboto', 'Inter'])
    expect(screen.queryByLabelText('Rename Fonts')).toBeNull()
    expect(screen.queryByText(/must not be empty/i)).toBeNull()
    unmount()

    const onRemove = vi.fn()
    render(() => (
      <StringListControl value={['Inter', 'Roboto']} addLabel="Add font" ariaLabel="Fonts" onChange={onRemove} />
    ))
    fireEvent.click(screen.getAllByRole('button', { name: 'Edit' })[0]!)
    const removeEditor = screen.getByLabelText('Rename Fonts') as HTMLInputElement
    fireEvent.input(removeEditor, {
      target: { value: '   ' },
    })
    fireEvent.blur(removeEditor)
    expect(screen.getByText(/must not be empty/i)).toBeTruthy()

    fireEvent.click(screen.getAllByRole('button', { name: 'Remove' })[1]!)
    expect(onRemove).toHaveBeenCalledWith(['Inter'])
    expect(screen.queryByLabelText('Rename Fonts')).toBeNull()
    expect(screen.queryByText(/must not be empty/i)).toBeNull()
  })

  it('updates row order and boundary disable state immediately during an async move', async () => {
    const pending = deferred<void>()
    const onChange = vi.fn(() => pending.promise)
    render(() => (
      <StringListControl value={['Inter', 'Roboto']} addLabel="Add font" ariaLabel="Fonts" onChange={onChange} />
    ))

    const moveUpButtons = () => screen.getAllByRole('button', { name: 'Move Up' }) as HTMLButtonElement[]
    const moveDownButtons = () => screen.getAllByRole('button', { name: 'Move Down' }) as HTMLButtonElement[]

    fireEvent.click(moveUpButtons()[1]!)
    expect(onChange).toHaveBeenCalledWith(['Roboto', 'Inter'])

    await waitFor(() => {
      expect(screen.getAllByRole('button', { name: /^Rename / }).map(el => el.textContent)).toEqual(['Roboto', 'Inter'])
    })
    expect(moveUpButtons()[0]!.disabled).toBe(true)
    expect(moveDownButtons()[1]!.disabled).toBe(true)

    pending.resolve()
  })
})
