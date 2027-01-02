import type { ComputerInputEvent } from '~/components/computer/computerInputEvents'
import { ComputerMouseButton } from '~/generated/proto/leapmux/v1/computer_pb'

/** The point where `event` acts; undefined for a key and a text. */
function pointOf(event: ComputerInputEvent) {
  switch (event.case) {
    case 'move':
      return event.value.target.value
    case 'mouseDown':
    case 'mouseUp':
    case 'scroll':
      return event.value.target.target.value
    case 'press':
    case 'type':
      return undefined
  }
}

/** An input event of the pointer as `[event, x, y, button]`, such as `['mouseDown', 10, 20, 'left']`. */
export function flatInput(event: ComputerInputEvent): [string, number | undefined, number | undefined, string | undefined] {
  const point = pointOf(event)
  const button = event.case === 'mouseDown' || event.case === 'mouseUp'
    ? ComputerMouseButton[event.value.button].toLowerCase()
    : undefined
  return [event.case, point?.x, point?.y, button]
}
