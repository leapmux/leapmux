import type { Component } from 'solid-js'
import type { FrameMetrics, PaneRect } from './browserGeometry'
import type { BrowserRect, BrowserSelectOption, BrowserSelectPopup as BrowserSelectPopupState } from '~/generated/proto/leapmux/v1/browser_pb'
import type { PopoverAnchorRect } from '~/lib/popoverPosition'
import { createSignal, For, Show } from 'solid-js'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { menuSectionHeader } from '~/styles/shared.css'
import { pageToPane } from './browserGeometry'

/**
 * Where a box of the page sits on screen, for a popover anchored at it: the
 * page box mapped into the pane, then moved by the pane's own place on screen.
 * Undefined while no frame is drawn.
 */
export function popoverAnchorForPageRect(
  rect: BrowserRect,
  paneOnScreen: { left: number, top: number },
  drawn: PaneRect | null,
  metrics: FrameMetrics | undefined,
): PopoverAnchorRect | undefined {
  if (!metrics)
    return undefined
  const box = pageToPane(rect, drawn, metrics)
  if (!box)
    return undefined
  return {
    left: paneOnScreen.left + box.x,
    right: paneOnScreen.left + box.x + box.width,
    top: paneOnScreen.top + box.y,
    bottom: paneOnScreen.top + box.y + box.height,
  }
}

/** The options of a popup, split into runs that share an `<optgroup>`. */
function groupOptions(options: readonly BrowserSelectOption[]): Array<{ label: string, options: BrowserSelectOption[] }> {
  const groups: Array<{ label: string, options: BrowserSelectOption[] }> = []
  for (const option of options) {
    const last = groups.at(-1)
    if (last && last.label === option.group) {
      last.options.push(option)
    }
    else {
      groups.push({
        label: option.group,
        options: [option],
      })
    }
  }
  return groups
}

export interface BrowserSelectPopupProps {
  /** The `<select>` that the user opened in the page. */
  popup: BrowserSelectPopupState
  /** Map the popup's box, in page CSS px, to a place on screen; see `popoverAnchorForPageRect`. */
  anchorFor: (rect: BrowserRect) => PopoverAnchorRect | undefined
  /**
   * Answer the popup with the 0-based DOM option indices to select. When
   * `dismissed` is true, the popup closes without changing the `<select>`
   * selection; an empty `indices` with `dismissed = false` clears the
   * selection of a `<select multiple>`.
   */
  onAnswer: (popupId: string, indices: number[], dismissed: boolean) => void
}

/**
 * The popup of a `<select>` that the user opened in the page.
 *
 * Headless Chromium draws no native popup, so the Worker reports the opening
 * and the pane draws it -- a `DropdownMenu` at the `<select>`'s box -- and the
 * answer sets the value through the same path as `leapmux browser select`.
 *
 * Every close answers once: a choice sends its values with `dismissed = false`,
 * and Escape or a click outside sends `dismissed = true`, which leaves the
 * `<select>` as it was. A `<select multiple>` sends its new set at each
 * toggle (including an empty set when the final option is toggled off), because
 * the Worker closes the popup at each answer; Chromium shows such a list inline
 * anyway, so a popup of it is rare.
 */
export const BrowserSelectPopup: Component<BrowserSelectPopupProps> = (props) => {
  const [open, setOpen] = createSignal(true)
  let answered = false

  const answer = (indices: number[], dismissed: boolean) => {
    if (answered)
      return
    answered = true
    props.onAnswer(props.popup.popupId, indices, dismissed)
    setOpen(false)
  }

  // By DOM option index, not by value: two options of one <select> may share a value.
  const toggled = (optionIndex: number) => props.popup.options
    .filter(o => o.index === optionIndex
      ? !o.selected
      : o.selected)
    .map(o => o.index)

  return (
    <DropdownMenu
      open={open}
      anchorRef={() => props.anchorFor(props.popup.anchor ?? { x: 0, y: 0, width: 0, height: 0 } as BrowserRect)}
      aria-label="Options"
      data-testid="browser-select-popup"
      onToggle={(isOpen) => {
        if (!isOpen)
          answer([], true)
      }}
    >
      <For each={groupOptions(props.popup.options)}>
        {group => (
          <>
            <Show when={group.label}>
              <li class={menuSectionHeader}>{group.label}</li>
            </Show>
            <For each={group.options}>
              {option => (
                <DropdownMenuCheckableItem
                  kind={props.popup.multiple ? 'checkbox' : 'radio'}
                  label={option.label || option.value}
                  checked={option.selected}
                  disabled={option.disabled}
                  revealClippedLabel
                  data-testid="browser-select-option"
                  onSelect={() => answer(
                    props.popup.multiple
                      ? toggled(option.index)
                      : [option.index],
                    false,
                  )}
                />
              )}
            </For>
          </>
        )}
      </For>
    </DropdownMenu>
  )
}
