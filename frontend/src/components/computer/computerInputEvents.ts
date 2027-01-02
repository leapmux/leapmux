import type { Point } from '~/components/browser/browserGeometry'
import type { ModifierState, TouchGestureOptions, TouchPoint } from '~/components/browser/browserInputEvents'
import { createTouchGestures } from '~/components/browser/browserInputEvents'
import { ComputerModifier, ComputerMouseButton } from '~/generated/proto/leapmux/v1/computer_pb'

/** Maps the DOM events of a Computer viewport to the events of `ComputerInput`. */

export type PointerButton = Exclude<ComputerMouseButton, ComputerMouseButton.UNSPECIFIED>

/** A point in the desktop space, which the viewport takes from its picture. */
interface DesktopTarget {
  target: { case: 'desktop', value: Point }
}

/** The events of `ComputerInput` that a viewer sends. The page gives no other target than a point of the desktop. */
export type ComputerInputEvent
  = | { case: 'move', value: DesktopTarget }
    | { case: 'mouseDown' | 'mouseUp', value: { target: DesktopTarget, button: PointerButton, modifiers: ComputerModifier[] } }
    | { case: 'scroll', value: { target: DesktopTarget, deltaX: number, deltaY: number, modifiers: ComputerModifier[] } }
    | { case: 'press', value: { key: string, modifiers: ComputerModifier[] } }
    | { case: 'type', value: string }

/** The bit of each button in `MouseEvent.buttons`. */
export const MOUSE_BUTTON_BIT: Readonly<Record<PointerButton, number>> = {
  [ComputerMouseButton.LEFT]: 1,
  [ComputerMouseButton.RIGHT]: 2,
  [ComputerMouseButton.MIDDLE]: 4,
}

/**
 * The button of a DOM `MouseEvent.button`. Undefined for every other button: Back
 * and Forward belong to the history of LeapMux, and the desktop would act on a
 * left click that the user did not make.
 */
export function mouseButtonOf(domButton: number): PointerButton | undefined {
  switch (domButton) {
    case 0:
      return ComputerMouseButton.LEFT
    case 1:
      return ComputerMouseButton.MIDDLE
    case 2:
      return ComputerMouseButton.RIGHT
    default:
      return undefined
  }
}

/** The modifier keys that a DOM event reports, always in the same order. */
export function modifiersOf(e: ModifierState): ComputerModifier[] {
  const modifiers: ComputerModifier[] = []
  if (e.ctrlKey)
    modifiers.push(ComputerModifier.CONTROL)
  if (e.altKey)
    modifiers.push(ComputerModifier.ALT)
  if (e.shiftKey)
    modifiers.push(ComputerModifier.SHIFT)
  if (e.metaKey)
    modifiers.push(ComputerModifier.META)
  return modifiers
}

function desktopTarget({ x, y }: Point): DesktopTarget {
  return { target: { case: 'desktop', value: { x, y } } }
}

/** A press or a release of `button` at `point`. */
export function buttonInput(event: 'mouseDown' | 'mouseUp', point: Point, button: PointerButton, modifiers: ComputerModifier[]): ComputerInputEvent {
  return { case: event, value: { target: desktopTarget(point), button, modifiers } }
}

/** A move to `point`. The desktop knows which buttons are down. */
export function moveInput(point: Point): ComputerInputEvent {
  return { case: 'move', value: desktopTarget(point) }
}

/** A scroll by `delta` units of the desktop at `point`. */
export function scrollInput(point: Point, delta: Point, modifiers: ComputerModifier[]): ComputerInputEvent {
  return { case: 'scroll', value: { target: desktopTarget(point), deltaX: delta.x, deltaY: delta.y, modifiers } }
}

/**
 * Keys that state no input of their own. A press already carries its modifiers,
 * the desktop has its own lock keys, and the other values belong to an input
 * method or to a key that the browser does not know.
 */
const KEYS_WITHOUT_INPUT: ReadonlySet<string> = new Set([
  'Alt',
  'AltGraph',
  'CapsLock',
  'Control',
  'Dead',
  'Fn',
  'FnLock',
  'Hyper',
  'Meta',
  'NumLock',
  'Process',
  'ScrollLock',
  'Shift',
  'Super',
  'Symbol',
  'SymbolLock',
  'Unidentified',
])

/** The character of each punctuation key by its `keyCode`. Firefox has its own number for three of them. */
const PUNCTUATION_BY_KEY_CODE: ReadonlyMap<number, string> = new Map([
  [59, ';'],
  [61, '='],
  [173, '-'],
  [186, ';'],
  [187, '='],
  [188, ','],
  [189, '-'],
  [190, '.'],
  [191, '/'],
  [192, '`'],
  [219, '['],
  [220, '\\'],
  [221, ']'],
  [222, '\''],
])

export type KeyPress = ModifierState & Pick<KeyboardEvent, 'key' | 'code' | 'keyCode'>

/**
 * The letter, the digit or the punctuation of a key without its modifiers; undefined
 * for every other key.
 *
 * - `key` is no help, because it is the character that Option types.
 * - `code` is the position of the key on a US keyboard, and another layout can have
 *   another letter there. The digits have the same position in nearly every layout.
 * - The deprecated `keyCode` follows the layout of the user, and no newer property does.
 *   It knows only the punctuation of a US keyboard, so a key that only another layout
 *   has gives an approximation.
 */
function plainKeyOf(e: KeyPress): string | undefined {
  // First the digits: Option+5 types a bracket on a German layout, and Safari then gives
  // the `keyCode` of the bracket.
  const digit = /^Digit(\d)$/.exec(e.code)?.[1]
  if (digit !== undefined)
    return digit
  // oxlint-disable-next-line typescript/no-deprecated -- see above: no newer property gives the key without Option
  const { keyCode } = e
  return keyCode >= 65 && keyCode <= 90
    ? String.fromCharCode(keyCode).toLowerCase()
    : PUNCTUATION_BY_KEY_CODE.get(keyCode)
}

/**
 * The event of a key press, or undefined for a key without input.
 *
 * A key that types a character goes as text, so that the layout of the user
 * decides the character and not the layout of the desktop. That includes a
 * character that the user typed with AltGr, which the browser reports without Ctrl
 * and Alt, and on macOS a character that the user typed with Option.
 */
export function keyInput(e: KeyPress, isMac: boolean): ComputerInputEvent | undefined {
  const isChord = e.ctrlKey || e.metaKey || (e.altKey && !isMac)
  // Option replaces the character of a chord on macOS, such as `ƒ` for Cmd+Option+F.
  // The desktop knows no key of that name, so the chord carries the key itself.
  const key = isMac && isChord && e.altKey
    ? plainKeyOf(e) ?? e.key
    : e.key
  if (KEYS_WITHOUT_INPUT.has(key))
    return undefined
  return !isChord && Array.from(key).length === 1
    ? { case: 'type', value: key }
    : { case: 'press', value: { key, modifiers: modifiersOf(e) } }
}

export interface ComputerTouchOptions {
  push: (event: ComputerInputEvent) => void
  /** Map a pane point to the desktop; null beside the picture. */
  toDesktop: (point: Point) => Point | null
  /** Units of the desktop for one pane pixel. */
  unitsPerPanePx: () => number
  /** A tap landed, before its click goes to the desktop. */
  onTap: () => void
}

/**
 * Turn one finger on the pane into clicks and scrolls, with the gesture rules of
 * the Browser pane: a tap clicks when the finger lifts, a swipe scrolls at the
 * point where it started, and a second finger ends the gesture.
 */
export function createComputerTouch(opts: ComputerTouchOptions): ReturnType<typeof createTouchGestures> {
  const push: TouchGestureOptions['push'] = ({ event }) => {
    // `onTap` takes each tap, so a swipe is the only event that arrives here.
    if (event.case === 'wheel')
      opts.push(scrollInput({ x: event.value.x, y: event.value.y }, { x: event.value.deltaX, y: event.value.deltaY }, []))
  }
  return createTouchGestures({
    push,
    toPage: opts.toDesktop,
    pagePxPerPanePx: opts.unitsPerPanePx,
    onTap: (tap) => {
      opts.onTap()
      opts.push(buttonInput('mouseDown', tap.page, ComputerMouseButton.LEFT, []))
      opts.push(buttonInput('mouseUp', tap.page, ComputerMouseButton.LEFT, []))
      return true
    },
  })
}

export interface TwoFingerScrollOptions {
  /** How far the content is scrolled now. */
  position: () => Point
  scrollTo: (position: Point) => void
}

/**
 * Scrolls content with two fingers, for an element that keeps the touches from the
 * browser. The content follows the middle of the two fingers.
 */
export function createTwoFingerScroll(opts: TwoFingerScrollOptions) {
  const fingers = new Map<number, Point>()
  // The place of the gesture when its second finger came down. Each position follows from
  // it, because a browser can round a scroll position, and small steps then add up to less.
  let start: { middle: Point, position: Point } | undefined

  const middle = (): Point => {
    const points = [...fingers.values()]
    return {
      x: points.reduce((sum, point) => sum + point.x, 0) / points.length,
      y: points.reduce((sum, point) => sum + point.y, 0) / points.length,
    }
  }

  const fingersChanged = () => {
    start = fingers.size === 2
      ? { middle: middle(), position: opts.position() }
      : undefined
  }

  return {
    /** A finger came down. Returns whether another finger is down too, so that no finger taps or swipes. */
    down({ pointerId, x, y }: TouchPoint): boolean {
      fingers.set(pointerId, { x, y })
      fingersChanged()
      return fingers.size > 1
    },

    /** A finger moved. Returns whether the move belongs to this gesture. */
    move({ pointerId, x, y }: TouchPoint): boolean {
      if (!fingers.has(pointerId))
        return false
      fingers.set(pointerId, { x, y })
      if (!start)
        return false
      const now = middle()
      opts.scrollTo({
        x: start.position.x + start.middle.x - now.x,
        y: start.position.y + start.middle.y - now.y,
      })
      return true
    },

    /** A finger lifted, or the browser took it away. */
    up(pointerId: number): void {
      if (fingers.delete(pointerId))
        fingersChanged()
    },
  }
}
