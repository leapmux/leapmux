import type { Component } from 'solid-js'
import type { LevelKey } from './levelKeys'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import { createMemo, createSignal, Show } from 'solid-js'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { SelectMenuPanel } from '~/components/common/SelectMenu'
import { Tooltip } from '~/components/common/Tooltip'
import { LEVEL_ICONS } from './levelIcons'
import { LEVEL_GROUPS } from './memoryNames'
import { useMemoryView } from './memoryView'

/** The levels that entries can move to. It mounts with the open menu, so a closed one reads nothing. */
export const MoveTargets: Component<{
  /** The present level, which is no target. */
  except: LevelKey | undefined
  title: string
  onMove: (to: LevelKey) => void
}> = (props) => {
  const view = useMemoryView()
  const options = createMemo(() => view.names.targets(props.except).map(({ key, kind, name }) => {
    const group = LEVEL_GROUPS[kind]
    return {
      value: key,
      label: name,
      ...(group !== undefined && { group }),
      leading: () => <Icon icon={LEVEL_ICONS[kind]} size="xs" />,
    }
  }))
  return (
    <SelectMenuPanel
      options={options()}
      value=""
      onSelect={key => props.onMove(key as LevelKey)}
      ariaLabel={props.title}
      headerTitle={props.title}
      filterPlaceholder="Filter the levels"
      optionTestIdPrefix="memory-move-to"
      emptyLabel="There is no other level."
      revealClippedLabel
      autoFocus
    />
  )
}

/** The button that opens the levels for a move. */
export const MoveMenu: Component<{
  except: LevelKey | undefined
  title: string
  /** The look of the button. Without one, it is the main button. */
  buttonClass?: string
  disabled?: boolean
  onMove: (to: LevelKey) => void
}> = (props) => {
  const view = useMemoryView()
  const [open, setOpen] = createSignal(false)
  let popover: HTMLElement | undefined
  return (
    <DropdownMenu
      as="div"
      aria-label={props.title}
      popoverRef={(el) => { popover = el }}
      onToggle={setOpen}
      trigger={trigger => (
        <Tooltip text={view.block()}>
          <button {...trigger} type="button" class={props.buttonClass} disabled={props.disabled || Boolean(view.block())}>
            Move to
            <Icon icon={ChevronDown} size="xs" />
          </button>
        </Tooltip>
      )}
    >
      <Show when={open()}>
        <MoveTargets
          except={props.except}
          title={props.title}
          onMove={(to) => {
            popover?.hidePopover()
            props.onMove(to)
          }}
        />
      </Show>
    </DropdownMenu>
  )
}
