import type { MessageInitShape } from '@bufbuild/protobuf'
import type { BrowserRect } from '~/generated/proto/leapmux/v1/browser_pb'
import type { PopoverAnchorRect } from '~/lib/popoverPosition'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { BrowserSelectPopupSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import { menuSectionHeader } from '~/styles/shared.css'
import { fitFrame } from './browserGeometry'
import { BrowserSelectPopup, popoverAnchorForPageRect } from './BrowserSelectPopup'

function renderPopup(popup: MessageInitShape<typeof BrowserSelectPopupSchema>, anchor: PopoverAnchorRect | undefined = { left: 100, right: 180, top: 200, bottom: 230 }) {
  const onAnswer = vi.fn<(popupId: string, indices: number[], dismissed: boolean) => void>()
  const anchorFor = vi.fn((_rect: BrowserRect) => anchor)
  const message = create(BrowserSelectPopupSchema, popup)
  render(() => <BrowserSelectPopup popup={message} anchorFor={anchorFor} onAnswer={onAnswer} />)
  return { onAnswer, anchorFor }
}

const THEME = {
  popupId: 'pop-1',
  anchor: {
    x: 400,
    y: 300,
    width: 160,
    height: 32,
  },
  options: [
    {
      index: 0,
      value: 'dark',
      label: 'Dark',
      selected: true,
    },
    { index: 1, value: 'light', label: 'Light' },
    {
      index: 2,
      value: 'system',
      label: 'System',
      disabled: true,
    },
  ],
}

describe('popoverAnchorForPageRect', () => {
  // A 1280x800 page drawn at half size in a 640x800 pane, the pane at (50, 70)
  // on screen: the page box lands at half its size, below the letterbox.
  it('maps the page box into the drawn frame, then onto the screen', () => {
    const drawn = fitFrame({ width: 640, height: 800 }, { width: 1280, height: 800 })
    const metrics = {
      deviceWidth: 1280,
      deviceHeight: 800,
      pageScaleFactor: 1,
      offsetTop: 0,
    }
    const rect = create(BrowserSelectPopupSchema, THEME).anchor!
    expect(popoverAnchorForPageRect(rect, { left: 50, top: 70 }, drawn, metrics)).toEqual({
      left: 50 + 200,
      right: 50 + 200 + 80,
      top: 70 + 200 + 150,
      bottom: 70 + 200 + 150 + 16,
    })
  })

  it('answers nothing before a frame is drawn', () => {
    const rect = create(BrowserSelectPopupSchema, THEME).anchor!
    expect(popoverAnchorForPageRect(rect, { left: 0, top: 0 }, null, undefined)).toBeUndefined()
  })

  it('answers nothing while no frame is drawn, even with the frame\'s metrics', () => {
    const rect = create(BrowserSelectPopupSchema, THEME).anchor!
    const metrics = {
      deviceWidth: 1280,
      deviceHeight: 800,
      pageScaleFactor: 1,
      offsetTop: 0,
    }
    expect(popoverAnchorForPageRect(rect, { left: 0, top: 0 }, null, metrics)).toBeUndefined()
  })

  it('answers nothing for a drawn frame with no metrics yet', () => {
    const rect = create(BrowserSelectPopupSchema, THEME).anchor!
    const drawn = fitFrame({ width: 640, height: 800 }, { width: 1280, height: 800 })
    expect(popoverAnchorForPageRect(rect, { left: 0, top: 0 }, drawn, undefined)).toBeUndefined()
  })
})

describe('BrowserSelectPopup', () => {
  it('anchors the menu at the <select>\'s box', () => {
    const { anchorFor } = renderPopup(THEME)
    expect(anchorFor).toHaveBeenCalledWith(expect.objectContaining({
      x: 400,
      y: 300,
      width: 160,
      height: 32,
    }))
  })

  it('lists the options, checks the selected one, and disables a disabled one', () => {
    renderPopup(THEME)
    const options = screen.getAllByTestId('browser-select-option')
    expect(screen.getAllByTestId('browser-select-option-label').map(label => label.textContent)).toEqual(['Dark', 'Light', 'System'])
    expect(options[0]).toHaveAttribute('aria-checked', 'true')
    expect(options[1]).toHaveAttribute('aria-checked', 'false')
    expect(options[2]).toBeDisabled()
  })

  it('answers with the chosen option index, once', () => {
    const { onAnswer } = renderPopup(THEME)
    fireEvent.click(screen.getAllByTestId('browser-select-option')[1]!)
    expect(onAnswer).toHaveBeenCalledOnce()
    expect(onAnswer).toHaveBeenCalledWith('pop-1', [1], false)
  })

  it('submits the exact chosen option index when multiple options share a value', () => {
    const { onAnswer } = renderPopup({
      popupId: 'pop-dup',
      options: [
        {
          index: 0,
          value: 'same',
          label: 'First',
          selected: true,
        },
        { index: 1, value: 'same', label: 'Second' },
        { index: 4, value: 'same', label: 'Fifth (non-contiguous DOM index)' },
      ],
    })
    fireEvent.click(screen.getAllByTestId('browser-select-option')[2]!)
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith('pop-dup', [4], false)
  })

  it('dismisses with no value when the menu closes without a choice', () => {
    const { onAnswer } = renderPopup(THEME)
    fireEvent.keyDown(screen.getByTestId('browser-select-popup'), { key: 'Escape' })
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith('pop-1', [], true)
  })

  it('answers nothing more after the menu closed without a choice', () => {
    const { onAnswer } = renderPopup(THEME)
    fireEvent.keyDown(screen.getByTestId('browser-select-popup'), { key: 'Escape' })
    fireEvent.click(screen.getAllByTestId('browser-select-option')[1]!)
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith('pop-1', [], true)
  })

  it('labels an option that has no label by its value', () => {
    renderPopup({
      popupId: 'pop-4',
      options: [
        { value: 'raw-value' },
      ],
    })
    expect(screen.getByTestId('browser-select-option-label')).toHaveTextContent(/^raw-value$/)
  })

  it('anchors a popup that states no box at the page\'s origin', () => {
    const { anchorFor } = renderPopup({
      popupId: 'pop-5',
      options: [
        { value: 'a', label: 'A' },
      ],
    })
    expect(anchorFor).toHaveBeenCalledWith(expect.objectContaining({
      x: 0,
      y: 0,
      width: 0,
      height: 0,
    }))
  })

  it('heads each <optgroup> run with its label, and the options outside a group with none', () => {
    renderPopup({
      popupId: 'pop-2',
      options: [
        { value: 'a', label: 'Apple', group: 'Fruit' },
        { value: 'b', label: 'Banana', group: 'Fruit' },
        { value: 'c', label: 'Carrot', group: 'Vegetable' },
        { value: 'n', label: 'None' },
      ],
    })
    const menu = screen.getByTestId('browser-select-popup')
    // The headers and the options, in the order that the menu shows them.
    const shown = [
      ...menu.querySelectorAll(`.${menuSectionHeader}, [data-testid="browser-select-option-label"]`),
    ]
      .map(el => el.textContent)
    expect(shown).toEqual([
      'Fruit',
      'Apple',
      'Banana',
      'Vegetable',
      'Carrot',
      'None',
    ])
  })

  // A group heads a run of options that share it: a group that comes back
  // after another heads its second run too.
  it('heads a group again when its options come back after another group', () => {
    renderPopup({
      popupId: 'pop-6',
      options: [
        { value: 'a', label: 'Apple', group: 'Fruit' },
        { value: 'c', label: 'Carrot', group: 'Vegetable' },
        { value: 'b', label: 'Banana', group: 'Fruit' },
      ],
    })
    expect(screen.getAllByText('Fruit')).toHaveLength(2)
    expect(screen.getAllByText('Vegetable')).toHaveLength(1)
  })

  it('answers the option that the user chose among groups', () => {
    const { onAnswer } = renderPopup({
      popupId: 'pop-7',
      options: [
        {
          index: 0,
          value: 'a',
          label: 'Apple',
          group: 'Fruit',
        },
        {
          index: 1,
          value: 'c',
          label: 'Carrot',
          group: 'Vegetable',
        },
      ],
    })
    fireEvent.click(screen.getAllByTestId('browser-select-option')[1]!)
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith('pop-7', [1], false)
  })

  // A <select multiple> answers its whole new set at each toggle.
  it('answers a multiple select with the set that the toggle leaves', () => {
    const { onAnswer } = renderPopup({
      popupId: 'pop-3',
      multiple: true,
      options: [
        {
          index: 0,
          value: 'a',
          label: 'A',
          selected: true,
        },
        { index: 1, value: 'b', label: 'B' },
      ],
    })
    expect(screen.getAllByTestId('browser-select-option')[0]).toHaveAttribute('role', 'menuitemcheckbox')
    fireEvent.click(screen.getAllByTestId('browser-select-option')[1]!)
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith('pop-3', [0, 1], false)
  })

  it('answers a multiple select without the option that the user toggled off', () => {
    const { onAnswer } = renderPopup({
      popupId: 'pop-8',
      multiple: true,
      options: [
        {
          index: 0,
          value: 'a',
          label: 'A',
          selected: true,
        },
        {
          index: 1,
          value: 'b',
          label: 'B',
          selected: true,
        },
        { index: 2, value: 'c', label: 'C' },
      ],
    })
    fireEvent.click(screen.getAllByTestId('browser-select-option')[0]!)
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith('pop-8', [1], false)
  })

  // Two options of one <select> may share a value; the toggle acts on the
  // option that the user clicked, not on every option with its value.
  it('toggles an option by its DOM index when two options share a value', () => {
    const { onAnswer } = renderPopup({
      popupId: 'pop-9',
      multiple: true,
      options: [
        {
          index: 0,
          value: 'x',
          label: 'First',
          selected: true,
        },
        { index: 1, value: 'x', label: 'Second' },
      ],
    })
    fireEvent.click(screen.getAllByTestId('browser-select-option')[1]!)
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith('pop-9', [0, 1], false)
  })

  it('distinguishes clearing the final option of a multiple select from dismissing without change', () => {
    const { onAnswer } = renderPopup({
      popupId: 'pop-10',
      multiple: true,
      options: [
        {
          index: 0,
          value: 'a',
          label: 'A',
          selected: true,
        },
        { index: 1, value: 'b', label: 'B' },
      ],
    })
    fireEvent.click(screen.getAllByTestId('browser-select-option')[0]!)
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith('pop-10', [], false)
  })
})
