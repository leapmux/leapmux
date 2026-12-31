import type { Accessor, JSX, JSXElement } from 'solid-js'
import type { ContextMenuPress } from './contextMenuGesture'
import type { PopoverAnchor, PopoverPositionOptions } from '~/lib/popoverPosition'
import type { VisualViewportChange } from '~/lib/visualViewport'
import Check from 'lucide-solid/icons/check'
import { createEffect, createMemo, createSignal, createUniqueId, on, onCleanup, Show, useContext } from 'solid-js'
import { Dynamic } from 'solid-js/web'
import { createStableContext } from '~/lib/createStableContext'
import { calcPopoverPosition } from '~/lib/popoverPosition'
import { createRafCoalescer } from '~/lib/rafCoalesce'
import { subscribeVisualViewport } from '~/lib/visualViewport'
import { matchedPieces } from '~/lib/wordSearch'
import { DIALOG_HEIGHT_VAR, popoverCard, popoverFieldMenuClamp, popoverMenuClamp, popoverStructuredMenu, TRIGGER_WIDTH_VAR } from '~/styles/popover.css'
import { clippedText, menuItemContent, menuItemDetail, menuSectionHeader } from '~/styles/shared.css'
import { ClippedText } from './ClippedText'
import { attachContextMenuGesture, holdIsOverMenu, pressAnchorRect } from './contextMenuGesture'
import * as menuStyles from './DropdownMenu.css'
import { Icon } from './Icon'
import { dismissActiveTooltip, focusWithoutTooltip } from './Tooltip'

export const DropdownMenuOpen = createStableContext<Accessor<boolean> | undefined>('common/DropdownMenuOpen')
export const DropdownMenuClose = createStableContext<(() => void) | undefined>('common/DropdownMenuClose')

/** Ends the menu that encloses a nested one, after a command of the nested menu ran. */
const DropdownMenuEnd = createStableContext<(() => void) | undefined>('common/DropdownMenuEnd')

/**
 * Marks a dropdown's trigger element. An enclosing popover's dismiss handler
 * reads it to tell "the user opened a submenu" from "the user activated an
 * item", which are otherwise the same click on one of its own descendants.
 */
const TRIGGER_ATTR = 'data-dropdown-trigger'

/**
 * Marks non-menu header/footer chrome inside a structured popover so keyboard
 * roving focus skips header actions (such as RefreshButton) and footer buttons.
 */
const CHROME_ATTR = 'data-dropdown-chrome'

/**
 * Every focusable command inside a menu popover.
 *
 * The three menu item roles this component renders, plus a plain `<button>` for
 * the plain `DropdownMenuItem`. A disabled item is EXCLUDED: this menu disables
 * with the native attribute, so a disabled item is not focusable and arrowing
 * onto it would strand the focus.
 */
const MENU_ITEM_SELECTOR = [
  '[role="menuitem"]:not(:disabled)',
  '[role="menuitemradio"]:not(:disabled)',
  '[role="menuitemcheckbox"]:not(:disabled)',
  'button:not(:disabled):not([role])',
].join(',')

/**
 * How long a type-ahead buffer survives without a keystroke.
 *
 * The native `<select>` uses roughly this, and the shape matters more than the
 * exact number: typing `g`,`i`,`t` quickly means "git", and typing `g` twice
 * slowly means "the next thing starting with g".
 */
const TYPE_AHEAD_RESET_MS = 700

/**
 * Show the menu, as `manual` when a long press still holds a finger over it
 * and as the plain `auto` popover otherwise.
 *
 * A menu that opens under a pressing finger cannot be an `auto` popover: the
 * release still to come is what the HTML light-dismiss pass acts on, and it
 * hides every `auto` popover whose chain excludes that release. Which engine
 * hides what, and when, is not something to code around -- Chromium hides
 * before dispatching the release, WebKit after, and WebKit hit-tests the
 * release live, so whether the menu survived depended on where the finger
 * happened to be. `manual` is not light-dismissed at all, and
 * `armPressDismiss` replaces the one behavior that matters: it closes the menu
 * on a press outside. `Escape` needs nothing: `handleMenuKeyDown` calls
 * `hidePopover` itself.
 *
 * Asked at SHOW TIME, of the gesture rather than of the caller, because both
 * ways this component opens need it: the gesture it attaches itself, and a
 * controlled `open` driven by a singleton host -- which is how the chat list's
 * shared message menu opens, and why a fix to the first path alone left the
 * menu that a phone user actually presses to vanish on release.
 *
 * @returns whether the menu opened in manual mode, so the caller can arm the
 * dismissal that goes with it.
 */
let swappingHoldMode = false

function showMenuPopover(popover: HTMLElement, holdOpen?: boolean): boolean {
  dismissActiveTooltip()
  const touchHold = holdIsOverMenu()
  const manual = touchHold || Boolean(holdOpen)
  // The attribute can only be swapped while the popover is hidden -- changing
  // it on a showing one hides it -- so it brackets the show here and the close
  // in `handleToggle`. Every other way of opening this menu keeps `auto`.
  if (manual) {
    if (popover.matches(':popover-open') && popover.getAttribute('popover') !== 'manual') {
      // jsdom (and some engines) dispatch `toggle` synchronously from
      // hidePopover. That close must not wipe the press we are about to
      // re-open under, or the kebab's element-anchor wins the next paint.
      swappingHoldMode = true
      try {
        popover.hidePopover()
      }
      finally {
        swappingHoldMode = false
      }
    }
    popover.setAttribute('popover', 'manual')
    // Only touch long-press holds managed by `contextMenuGesture` set
    // `data-ctx-hold-inert`, because only that gesture clears it on lift.
    // Caller-driven `holdOpen` keeps rows immediately interactive.
    if (touchHold)
      popover.setAttribute('data-ctx-hold-inert', '')
  }
  popover.inert = false
  popover.showPopover()
  return manual
}

export interface DropdownTriggerProps {
  /** Whether the dropdown is currently open. */
  'aria-expanded': boolean
  /** Ref callback to capture the trigger element for positioning. */
  'ref': (el: HTMLElement) => void
  /** Pointerdown handler — must be spread onto the trigger element. */
  'onPointerDown': () => void
  /** Click handler — must be spread onto the trigger element. */
  'onClick': () => void
}

/**
 * The row-menu half of `DropdownMenuProps`, for the thin wrappers that own one
 * row's menu (`WorkspaceContextMenu`, `BranchContextMenu`, `WorkerContextMenu`,
 * `TunnelContextMenu`, `FileActionsMenu`, `TabContextMenu`). Each extends this
 * instead of redeclaring the prop, so the contract and its documentation stay in
 * one place.
 */
export interface ContextMenuTargetProps {
  /** See `DropdownMenuProps.contextMenuFor`. */
  contextMenuFor?: Accessor<HTMLElement | undefined>
  contextMenuKeyboardTarget?: Accessor<HTMLElement | undefined>
}

/**
 * The row element for a `contextMenuFor` menu, as a signal so the menu's attach
 * effect tracks it -- a plain `let` depends on an assignment to the ref before
 * effects flush. Pass the accessor to `contextMenuFor`, and use the setter
 * as the row's `ref`, or call it first inside a composed ref callback beside the
 * row's own directives (`sortable`, `draggable`, an imperative `let` for
 * scroll-into-view, ...).
 */
export function createContextMenuAnchor(): [Accessor<HTMLElement | undefined>, (el: HTMLElement) => void] {
  const [anchor, setAnchor] = createSignal<HTMLElement>()
  return [anchor, setAnchor]
}

export interface DropdownMenuProps {
  /**
   * The trigger element. Two forms:
   * 1. Render function receiving trigger props (aria-expanded,
   *    ref, onPointerDown, onClick) to spread onto a native `<button>`:
   *    `trigger={(p) => <button {...p}>Open</button>}`
   * 2. JSX element or component (wrapped in a `<div>` with click handler):
   *    `trigger={<button>Open</button>}` or `trigger={<IconButton .../>}`
   *    Solid accessor functions (wrapping component JSX) are resolved
   *    automatically — callers don't need to unwrap them.
   *
   * Omit when using `anchorRef` + `open` for programmatic control.
   */
  'trigger'?: JSX.Element | ((props: DropdownTriggerProps) => JSX.Element) | undefined

  /**
   * Anchor for positioning in place of the trigger. A programmatic popover
   * without a trigger needs one (e.g. CodeLanguagePopover). The menu of a split
   * button gives the whole button, because its trigger is only the chevron. The
   * trigger still gets `aria-expanded` and the focus after the menu closes.
   */
  'anchorRef'?: Accessor<PopoverAnchor | undefined> | undefined

  /**
   * Programmatic open/close control. When provided without a trigger,
   * the component calls showPopover()/hidePopover() reactively.
   */
  'open'?: Accessor<boolean> | undefined

  /**
   * Open in `popover="manual"` with outside-press dismissal so a popover opened
   * during a primary press-and-hold does not light-dismiss on `pointerup`.
   */
  'holdOpen'?: boolean | undefined

  /**
   * The element whose RIGHT-CLICK or touch LONG-PRESS opens this menu -- normally
   * the row the menu belongs to. The menu then opens at the press point rather
   * than at `trigger`; see `pressAnchorRect`.
   *
   * The kebab `trigger` keeps working unchanged. This is a second way in, for the
   * two inputs that have no hover: a mouse's secondary button, and a finger.
   *
   * Rows whose text must stay selectable attach the gesture directly with
   * `selectableText` instead (see ~/components/common/contextMenuGesture.ts) --
   * the chat message rows, whose menu is a singleton host and not this component.
   */
  'contextMenuFor'?: Accessor<HTMLElement | undefined>
  'contextMenuKeyboardTarget'?: Accessor<HTMLElement | undefined>

  /** Popover content. */
  'children': JSX.Element

  /**
   * What the popover IS. This sets both its element and its dismiss rule:
   *
   * - `menu` (default) renders a `<menu>` of commands. Every click inside it
   *   activates an item, so the popover closes behind the click.
   * - `div` renders a `<div>` of content. A click inside it reads a row, selects
   *   text, or fills in a control, so the popover STAYS OPEN. Content that is a
   *   real action closes the popover from its own handler -- through the element
   *   `popoverRef` captured, or through the `open` accessor -- because only that
   *   handler knows the action ran.
   * - `card` is a `div` whose content is a CARD -- labelled rows, a list, a
   *   panel. It supplies the `popoverCard` class ITSELF, so a call site cannot
   *   apply the element without the class or the class without the element.
   *   That pair is exactly what drifted apart before: the `[+]` menu's agent-info
   *   card carried the class but stayed a `<menu>`, so it dismissed on every
   *   click, and the chip popovers carried `as="div"` with a bare `card`, so
   *   they had no positioning reset and no viewport clamp.
   *
   * The element and the dismiss rule are one decision, so they are one prop: a
   * popover that closes on every click cannot hold selectable text, and a
   * popover that never closes cannot be a menu.
   */
  'as'?: 'menu' | 'div' | 'card'

  /**
   * Whether an ordinary click inside the popover dismisses it.
   * Defaults to `true` when `as` is `'menu'` (or omitted) and `false` for `'div'` or `'card'`.
   */
  'dismissOnClick'?: boolean | undefined

  /** Positioning options. Default: { placement: 'auto' }. */
  'placement'?: PopoverPositionOptions | undefined

  /** Optional popover ID (auto-generated if omitted). */
  'id'?: string | undefined

  /** Ref callback for programmatic hidePopover(). */
  'popoverRef'?: ((el: HTMLElement) => void) | undefined

  /** CSS class on the popover element. */
  'class'?: string | undefined

  /**
   * When true on a menu/div popover, removes outer menu padding and sets
   * `overflow: hidden` so a sticky `DropdownMenuHeader` and scrollable
   * `DropdownMenuList` compose edge-to-edge without double scrollbars.
   */
  'structured'?: boolean | undefined

  /**
   * The trigger is a FIELD, so the menu is capped at its width.
   *
   * A field's menu is the open form of the control the user clicked: the two
   * read as one control when their edges line up, and a row longer than the
   * field clips instead of pushing the box out over the page.
   *
   * Opt-in, because a trigger is not always a field. A kebab is a 24px icon
   * button, and a menu capped at that leaves a column too narrow to read a
   * single row. Only a caller that knows the shape of its own trigger asks --
   * `SelectMenu` does, and nothing else should without being one.
   *
   * Height follows the enclosing dialog or inline menu container.
   */
  'matchTriggerWidth'?: boolean | undefined

  /** data-testid on the popover element. */
  'data-testid'?: string | undefined

  /**
   * Accessible name for the popover element.
   *
   * A `<menu>` of `menuitemradio` items carries no name of its own, so assistive
   * technology announces the options with nothing that says which axis they
   * belong to. Set this whenever the items are one named group.
   */
  'aria-label'?: string | undefined

  /** Callback when the popover opens or closes. */
  'onToggle'?: ((open: boolean) => void) | undefined
  /**
   * Callback before the popover opens or closes, from its `beforetoggle` event.
   *
   * The browser shows the popover before it fires `toggle`, so content that a
   * caller mounts in `onToggle` paints a frame after the popover does. Content
   * mounted here is in place before the first paint.
   */
  'onBeforeToggle'?: ((opening: boolean) => void) | undefined
}

export interface DropdownMenuItemContentProps {
  label: JSX.Element
  /**
   * A short note at the RIGHT end of the row, which the row keeps whole while
   * the label beside it clips.
   *
   * Named for the SLOT, not for one of its contents -- the same reason the
   * `menuItemDetail` class it renders into carries that name. It holds a
   * keyboard shortcut on the titlebar items and the remembered git mode on the
   * section menu's repository rows, and a prop called `shortcut` on the second
   * of those would be a lie.
   *
   * A plain string, unlike `DropdownMenuCheckableItem.detail`, which is an
   * accessor because its callers build a LIVE element (a ticking clock) and a
   * presence test plus a draw would build two. Nothing here needs that.
   */
  detail?: string
}

export function DropdownMenuItemContent(props: DropdownMenuItemContentProps) {
  return (
    <span class={menuItemContent}>
      {/* The raw style, not `ClippedText`: `label` is arbitrary JSX, and
          `ClippedText` renders a plain string. Every live caller passes one
          today, so narrowing `label` to `string` would let this take the
          component -- that changes a shared prop contract, so it is the
          author's decision, not a mechanical swap. */}
      <span class={clippedText}>{props.label}</span>
      <Show when={props.detail}>
        {detail => <span class={menuItemDetail}>{detail()}</span>}
      </Show>
    </span>
  )
}

/** Highlight the parts of `text` that `query` matches, without regard to case. */
function highlightMatchText(text: string, query: string): string | JSX.Element {
  const pieces = matchedPieces(text, query)
  if (!pieces.some(piece => piece.matched))
    return text
  return pieces.map(piece => (piece.matched
    ? <strong>{piece.text}</strong>
    : piece.text))
}

export interface DropdownMenuCheckableItemProps {
  /** `checkbox` for an independent toggle, `radio` for one choice of a set. */
  'kind': 'checkbox' | 'radio'
  'label': string
  'checked': boolean
  'disabled'?: boolean | undefined
  'aria-description'?: string | undefined
  'data-testid'?: string | undefined
  /** Optional DOM id used by `aria-activedescendant` in searchable combobox menus. */
  'id'?: string | undefined
  'class'?: string | undefined
  /** Optional inline muted monospace tag shown right after the label (e.g. `default`). */
  'tag'?: string | undefined
  /** Optional search query to highlight inside the label and plain-text detail: the whole query, or each of its words. */
  'highlight'?: string | undefined
  /** Render the trailing detail in monospace font (e.g. language ids, `SSH` badges). */
  'detailMono'?: boolean | undefined
  /** Mark this row as the active keyboard-highlighted option while focus stays in a search input. */
  'highlighted'?: boolean | undefined
  /** Optional mouse-enter handler to sync keyboard highlight with pointer hover. */
  'onMouseEnter'?: (() => void) | undefined
  /** The same for a pointer that moves. A row that appears below a pointer that rests gets `mouseenter`, but no `mousemove`. */
  'onMouseMove'?: (() => void) | undefined
  /** Optional focus handler to sync keyboard highlight when DOM focus moves onto this row. */
  'onFocus'?: (() => void) | undefined
  /**
   * Rendered inside the button immediately before the label (and after the
   * checkbox indicator when `kind="checkbox"`; `kind="radio"` places its check
   * icon at the trailing right cluster).
   *
   * For an option whose identity is not fully carried by its name -- a theme's
   * colour swatch. It goes through this component rather than around it because
   * the button, its role and its `aria-checked` all belong to the item; a caller
   * that wrapped its own markup in a `role="menuitemradio"` would announce the
   * option with no on/off state, which is what owning the button prevents.
   *
   * Decorative by contract: the label carries the accessible name, so a swatch
   * passed here sets `aria-hidden`.
   */
  'leading'?: JSXElement | undefined
  /**
   * A short note at the RIGHT end of the row -- the age of a session, the
   * shortcut of a command.
   *
   * It never shrinks and never wraps, so it stays readable while a long `label`
   * clips beside it. That is the whole reason it is a slot of its own rather
   * than text a caller appends to `label`: text inside the label is inside the
   * ellipsis, so the row that most needs its timestamp is the row that loses it.
   *
   * Content, not decoration, so it is NOT `aria-hidden`: a screen reader reads
   * it as part of the item, which is what `leading` deliberately withholds for
   * a colour swatch.
   *
   * An ACCESSOR, not an element. A JSX prop compiles to a getter, so a caller
   * whose detail is an expression rebuilds it on every read -- and a presence
   * test plus a draw is two reads, which produced one element to test and a
   * different one on screen. A function reference is free to read, so presence
   * is `!== undefined` and the element is built exactly once, where it is drawn.
   * That also lets a detail be a legitimately falsy `0` or `''`, which a
   * truthiness gate would have dropped.
   */
  'detail'?: (() => JSXElement) | undefined
  /**
   * Show the whole `label` in a tooltip once the row clips it.
   *
   * OFF by default, and the default is not caution about the cost. An item
   * whose CALLER wraps it in a `Tooltip` -- `~/components/common/SelectMenu`
   * puts the option's description, or the reason the group is read-only, on the
   * whole button -- can hold only one open tooltip at a time, so a second one
   * that repeats the label verbatim would dismiss the description that explains
   * the option. A caller that wraps no tooltip of its own sets this, and its
   * clipped labels keep a route back.
   */
  'revealClippedLabel'?: boolean | undefined
  /** Invoked on activation. Not called while `disabled`. */
  'onSelect': () => void
}

/**
 * A menu item carrying a checked state:
 *
 * - `kind="radio"` renders a full-bleed selectable row (`data-selected`,
 *   `var(--secondary)` fill, medium weight) with a trailing teal check icon,
 *   never a native radio circle.
 * - `kind="checkbox"` renders a compact display-only checkbox beside the label
 *   so independent boolean toggles stay distinct from one-of-N pickers.
 *
 * The component owns the `<button>`, its ARIA role, and `aria-checked`.
 */
export function DropdownMenuCheckableItem(props: DropdownMenuCheckableItemProps) {
  // Derived from the item's own test id, so a test can address the LABEL rather
  // than the whole row -- whose text now also holds the detail, and whose detail
  // may be a clock that ticks while the test reads it.
  const labelTestId = () => {
    const testId = props['data-testid']
    return testId === undefined
      ? undefined
      : `${testId}-label`
  }

  const isRadio = () => props.kind === 'radio'
  const labelClass = () => props.tag ? menuStyles.taggedLabel : undefined
  const showRightCluster = () => props.detail !== undefined || (isRadio() && props.checked)
  const renderedLabel = () => (props.highlight
    ? highlightMatchText(props.label, props.highlight)
    : props.label)
  const renderedDetail = () => {
    const content = props.detail?.()
    if (typeof content === 'string' && props.highlight)
      return highlightMatchText(content, props.highlight)
    return content
  }

  return (
    <button
      // A <button> defaults to type="submit". This item toggles a preference, so
      // inside a <form> the default would also submit it. The code this replaced
      // called preventDefault() for that reason; declaring the type removes the
      // default action instead of cancelling it at every call site.
      type="button"
      id={props.id}
      class={props.class}
      role={isRadio()
        ? 'menuitemradio'
        : 'menuitemcheckbox'}
      aria-checked={props.checked}
      aria-description={props['aria-description']}
      disabled={props.disabled}
      data-testid={props['data-testid']}
      data-selected={isRadio() && props.checked
        ? 'true'
        : undefined}
      data-highlighted={props.highlighted
        ? 'true'
        : undefined}
      onMouseEnter={() => props.onMouseEnter?.()}
      onMouseMove={() => props.onMouseMove?.()}
      onFocus={() => props.onFocus?.()}
      // The guard is unreachable while the button carries the native `disabled`
      // attribute above -- no engine dispatches a click on a disabled element,
      // and Solid's delegated handler skips disabled nodes as well. It stays
      // because it becomes load-bearing the moment this item moves to
      // `aria-disabled` (which menus do, to keep a disabled item focusable), and
      // a silent switch from "does nothing" to "dispatches a settings change"
      // is the failure it prevents. No test can cover it; see DropdownMenu.test.
      onClick={() => {
        if (!props.disabled)
          props.onSelect()
      }}
    >
      <span class={menuItemContent}>
        <Show when={!isRadio()}>
          <input
            type="checkbox"
            class={menuStyles.checkboxInput}
            checked={props.checked}
            disabled
            aria-hidden="true"
            style={{ 'pointer-events': 'none' }}
          />
        </Show>
        {/* `aria-hidden` HERE, not at each caller. `leading` is decorative by
            contract, and a contract each caller restates is one a caller can
            forget -- the same reason this component owns the button rather than
            letting a caller supply one. `display: contents` keeps the wrapper
            out of the flex layout, so the swatch sits exactly where it did. */}
        <span aria-hidden="true" style={{ display: 'contents' }}>{props.leading}</span>
        {/* Two spellings of one label, and the caller picks. `ClippedText`
            pairs the ellipsis with the tooltip that reads the rest, which is
            what a row of unbounded titles needs. Passing `renderedLabel()` as
            children keeps `<Tooltip showWhen="clipped">` mounted across filter
            keystrokes instead of tearing it down when a highlight starts. */}
        <Show
          when={props.revealClippedLabel}
          fallback={(
            <span class={clippedText} classList={{ [menuStyles.taggedLabel]: !!props.tag }} data-testid={labelTestId()}>
              {renderedLabel()}
            </span>
          )}
        >
          <ClippedText text={props.label} class={labelClass()} testId={labelTestId()}>
            {renderedLabel()}
          </ClippedText>
        </Show>
        <Show when={props.tag}>
          {tag => (
            <span class={`badge compact ${menuStyles.itemTag}`} data-variant="secondary">
              <ClippedText text={tag()} />
            </span>
          )}
        </Show>
        <Show when={showRightCluster()}>
          <span class={menuStyles.itemRight}>
            {/* `props.detail` is a renderer accessor (`() => JSX.Element`) passed
                only when the row has a detail. Checking `!== undefined` mounts one
                reactive slot and invokes the accessor once inside the `<span>`. */}
            <Show when={props.detail !== undefined}>
              <span class={props.detailMono ? menuStyles.itemDetailMono : menuItemDetail}>
                {renderedDetail()}
              </span>
            </Show>
            <Show when={isRadio() && props.checked}>
              <Icon icon={Check} size="xs" class={menuStyles.checkIcon} aria-hidden="true" />
            </Show>
          </span>
        </Show>
      </span>
    </button>
  )
}

export interface DropdownMenuHeaderProps {
  /** Optional title rendered when no search input is shown. */
  title?: string | undefined
  /** Optional search input configuration pinned at the top of the menu. */
  search?: {
    'value': string | Accessor<string>
    'placeholder'?: string | undefined
    'ariaLabel': string
    'role'?: 'combobox' | undefined
    'aria-controls'?: string | undefined
    'aria-activedescendant'?: (() => string | undefined) | string | undefined
    'aria-autocomplete'?: 'list' | undefined
    'aria-expanded'?: boolean | undefined
    'onInput': (value: string) => void
    'onKeyDown'?: ((e: KeyboardEvent) => void) | undefined
    'inputRef'?: ((el: HTMLInputElement) => void) | undefined
    'data-testid'?: string | undefined
  } | undefined
  /** Optional mark before the search input, such as a search icon. */
  leading?: JSXElement | undefined
  /** Optional trailing header actions (such as a RefreshButton). */
  actions?: JSXElement | undefined
  class?: string | undefined
}

export function DropdownMenuHeader(props: DropdownMenuHeaderProps) {
  const resolveSearchValue = (value: string | Accessor<string>) => (typeof value === 'function'
    ? value()
    : value)
  const resolveActiveDescendant = (value: (() => string | undefined) | string | undefined) => (typeof value === 'function'
    ? value()
    : value)
  return (
    <div
      data-dropdown-chrome=""
      class={props.class
        ? `${menuStyles.menuHeader} ${props.class}`
        : menuStyles.menuHeader}
      onClick={e => e.stopPropagation()}
    >
      {props.leading}
      <Show
        when={props.search}
        fallback={(
          <Show when={props.title}>
            {title => <span class={menuStyles.menuHeaderTitle}>{title()}</span>}
          </Show>
        )}
      >
        {search => (
          <input
            type="text"
            class={menuStyles.menuSearchInput}
            role={search().role}
            aria-controls={search()['aria-controls']}
            aria-activedescendant={resolveActiveDescendant(search()['aria-activedescendant'])}
            aria-autocomplete={search()['aria-autocomplete']}
            aria-expanded={search()['aria-expanded']}
            placeholder={search().placeholder ?? 'Filter…'}
            aria-label={search().ariaLabel}
            data-testid={search()['data-testid']}
            value={resolveSearchValue(search().value)}
            ref={el => search().inputRef?.(el)}
            onInput={e => search().onInput(e.currentTarget.value)}
            onKeyDown={e => search().onKeyDown?.(e)}
          />
        )}
      </Show>
      {props.actions}
    </div>
  )
}

export function DropdownMenuList(props: {
  'id'?: string | undefined
  'children': JSX.Element
  'class'?: string | undefined
  'style'?: JSX.CSSProperties | undefined
  'role'?: 'menu' | undefined
  'aria-label'?: string | undefined
  'aria-busy'?: boolean | undefined
  'listRef'?: ((el: HTMLDivElement) => void) | undefined
}) {
  return (
    <div
      id={props.id}
      ref={el => props.listRef?.(el)}
      role={props.role}
      aria-label={props['aria-label']}
      aria-busy={props['aria-busy']}
      style={props.style}
      class={props.class
        ? `${menuStyles.menuList} ${props.class}`
        : menuStyles.menuList}
    >
      {props.children}
    </div>
  )
}

export function DropdownMenuSectionHeader(props: {
  'children': JSX.Element
  'class'?: string | undefined
  'aria-hidden'?: 'true' | 'false' | undefined
  'data-testid'?: string | undefined
}) {
  return (
    <div
      class={props.class
        ? `${menuSectionHeader} ${props.class}`
        : menuSectionHeader}
      aria-hidden={props['aria-hidden']}
      data-testid={props['data-testid']}
    >
      {props.children}
    </div>
  )
}

export function DropdownMenuDivider() {
  return <div class={menuStyles.menuDivider} role="separator" />
}

export function DropdownMenuEmpty(props: {
  'children': JSX.Element
  'role'?: 'status' | undefined
  'data-testid'?: string | undefined
}) {
  return (
    <div class={menuStyles.menuEmpty} role={props.role} data-testid={props['data-testid']}>
      {props.children}
    </div>
  )
}

export function DropdownMenuFooter(props: {
  children: JSX.Element
  class?: string | undefined
}) {
  return (
    <div
      data-dropdown-chrome=""
      class={props.class
        ? `${menuStyles.menuFooter} ${props.class}`
        : menuStyles.menuFooter}
      onClick={e => e.stopPropagation()}
    >
      {props.children}
    </div>
  )
}

export function DropdownMenu(props: DropdownMenuProps) {
  // oxlint-disable-next-line solid/reactivity -- read once for a stable element ID
  const menuId = props.id ?? createUniqueId()
  const [isOpen, setIsOpen] = createSignal(false)

  let triggerEl: HTMLElement | undefined
  let popoverEl: HTMLElement | undefined
  // Reposition when the popover's content grows/shrinks while open. The initial
  // reposition runs in one rAF, but content that populates or relayouts after
  // that (e.g. a long, slowly-rendered language list, or the list shrinking as
  // the filter narrows it) would otherwise leave the popover mispositioned --
  // measured at the wrong height, so anchored/clamped against a stale size.
  let resizeObserver: ResizeObserver | undefined

  // Whether the popover was open when the current pointer interaction started.
  // Captured on pointerdown so that the click handler knows whether the user
  // intended to close (toggle off) vs open (toggle on) the popover.
  let wasOpenOnPointerDown = false
  let clearPointerDownReset: (() => void) | undefined

  // Where a right-click or long-press that opened this menu landed. Cleared when
  // the popover closes, so the next kebab click re-anchors to the kebab.
  const [pressAnchor, setPressAnchor] = createSignal<ContextMenuPress>()

  const setTriggerRef = (el: HTMLElement) => {
    triggerEl = el
    // Mark the trigger so an ancestor popover's dismiss handler can recognize
    // it. A nested dropdown's trigger is a DOM child of the parent popover, so
    // without this the parent hides itself on the very click that opens the
    // submenu — and hiding a popover hides its descendants too.
    el.setAttribute(TRIGGER_ATTR, '')
  }

  // For the JSX-element trigger path, triggerEl is the display:contents wrapper
  // whose bounding rect is zero. Fall back to its first visible child element.
  const getTriggerElement = (): HTMLElement | undefined => {
    if (!triggerEl)
      return undefined
    const rect = triggerEl.getBoundingClientRect()
    if (rect.width === 0 && rect.height === 0 && triggerEl.firstElementChild)
      return triggerEl.firstElementChild as HTMLElement
    return triggerEl
  }

  // Resolve the positioning anchor. A press anchor wins while it is set, because
  // the menu the user just opened by right-click or long-press must point at that
  // press and not at the kebab they never touched.
  const getAnchor = (): PopoverAnchor | undefined => {
    const press = pressAnchor()
    if (press)
      return pressAnchorRect(press)
    return props.anchorRef?.() ?? getTriggerElement()
  }

  const getAnchorElement = (): Element | undefined => {
    const anchor = getAnchor()
    return anchor instanceof Element
      ? anchor
      : undefined
  }

  // The trigger carries `aria-expanded`, and the anchor does it for a menu without
  // a trigger. A press anchor is a bare rect and has no attributes to carry it.
  const setAriaExpanded = (expanded: boolean) => {
    if (!pressAnchor())
      (getTriggerElement() ?? getAnchorElement())?.setAttribute('aria-expanded', String(expanded))
  }

  /**
   * Whether this popover is MENU-shaped: a list of rows, sized to follow the
   * control it opens from.
   *
   * A card popover is not. It carries its own content and its own width, so
   * capping it at the trigger would squeeze an agent-info card into a kebab.
   */
  const isMenuShaped = () => props.as === undefined || props.as === 'menu' || props.as === 'div'

  const menuContainer = () => getAnchorElement()?.closest('dialog, [data-menu-container]')

  /**
   * Measure the trigger width and the height of its enclosing dialog or
   * inline menu container. See `popoverMenuClamp`.
   *
   * Measured rather than inherited, because the popover is in the top layer: it
   * is positioned against the viewport and its size answers to nothing in the
   * form that holds the trigger. Without a container, the stylesheet limits
   * the menu to the viewport.
   */
  const applyCaps = () => {
    if (!popoverEl || !isMenuShaped())
      return
    const anchor = getAnchorElement()
    if (!anchor)
      return
    // Read all geometry before writing custom properties so updating one var
    // does not force a synchronous reflow before measuring the dialog.
    // The width applies only where the caller marks its trigger as field-shaped
    // (`matchTriggerWidth`); capping a 24px kebab menu to its trigger width
    // would make every row unreadable.
    const nextTriggerWidth = props.matchTriggerWidth
      ? `${anchor.getBoundingClientRect().width}px`
      : undefined
    const container = menuContainer()
    const nextDialogHeight = container
      ? `${container.getBoundingClientRect().height}px`
      : undefined
    if (nextTriggerWidth !== undefined && popoverEl.style.getPropertyValue(TRIGGER_WIDTH_VAR) !== nextTriggerWidth)
      popoverEl.style.setProperty(TRIGGER_WIDTH_VAR, nextTriggerWidth)
    if (nextDialogHeight !== undefined && popoverEl.style.getPropertyValue(DIALOG_HEIGHT_VAR) !== nextDialogHeight)
      popoverEl.style.setProperty(DIALOG_HEIGHT_VAR, nextDialogHeight)
  }

  const reposition = () => {
    const anchor = getAnchor()
    if (!anchor || !popoverEl || !popoverEl.isConnected || !popoverEl.matches(':popover-open'))
      return

    const opts = props.placement ?? { placement: 'auto' }
    const { top, left, flipped } = calcPopoverPosition(anchor, popoverEl, opts)
    const nextTop = `${top}px`
    const nextLeft = `${left}px`
    if (popoverEl.style.top !== nextTop)
      popoverEl.style.top = nextTop
    if (popoverEl.style.left !== nextLeft)
      popoverEl.style.left = nextLeft

    const wasFlipped = popoverEl.hasAttribute('data-flipped')
    if (flipped && !wasFlipped) {
      popoverEl.setAttribute('data-flipped', '')
    }
    else if (!flipped && wasFlipped) {
      popoverEl.removeAttribute('data-flipped')
    }
  }

  // The gesture depends on the row ELEMENT alone, so a memo holds it. A row
  // passes `contextMenuFor` among optional spread props, and a read of a merged
  // prop also reads each reactive source that the row spreads beside it, such
  // as the tab or the pop action. Without the memo, each update of the row's
  // item runs the attach effect again. The detach then cancels a hold that is
  // in flight, and the menu never opens under the finger.
  const contextMenuEl = createMemo(() => props.contextMenuFor?.())

  // Reposition only when the scroll originates outside the popover itself.
  // This prevents the popover from jumping when the user selects text
  // inside the popover content by dragging.
  const repositionOnExternalScroll = (e: Event) => {
    if (!popoverEl?.matches(':popover-open')) {
      detachOpenListeners()
      return
    }
    if (e.target instanceof Node && popoverEl.contains(e.target)) {
      return
    }
    // A press menu stays at the position where the user pressed. Close it
    // if the row's scroll container moves. A scroll in a sibling pane, such
    // as an agent transcript following a reply, leaves that position valid.
    if (pressAnchor()) {
      const row = contextMenuEl()
      const target = e.target
      if (target === window || (row && target instanceof Node && target.contains(row)))
        popoverEl.hidePopover()
      return
    }
    // A caller-supplied point has no element to reposition against.
    if (!(getAnchor() instanceof Element)) {
      popoverEl.hidePopover()
      return
    }
    reposition()
  }

  // Single rAF coalescer shared by `ResizeObserver` and the post-open layout
  // refinement. Visual-viewport events and `--vvh`/`--vv-shift` updates arrive
  // through `subscribeVisualViewport` in phase 2 of the hub's animation frame
  // (guaranteed to run after `useVisualViewportInset` writes `--vvh` and
  // `--vv-shift` onto `document.documentElement`), aborting any redundant
  // pending `relayoutCoalescer` frame so at most one measure-and-position pass
  // runs per frame.
  let pendingCaps = false
  const flushRelayout = (withCaps: boolean) => {
    if (!popoverEl?.matches(':popover-open')) {
      detachOpenListeners()
      return
    }
    const shouldApplyCaps = withCaps || pendingCaps
    pendingCaps = false
    if (shouldApplyCaps)
      applyCaps()
    reposition()
  }
  const relayoutCoalescer = createRafCoalescer<void>(() => {
    flushRelayout(false)
  })
  const scheduleRelayout = (withCaps: boolean) => {
    if (!popoverEl?.matches(':popover-open')) {
      detachOpenListeners()
      return
    }
    if (withCaps)
      pendingCaps = true
    relayoutCoalescer.push()
  }
  const handleViewportChange = ({ resized }: VisualViewportChange) => {
    if (!popoverEl?.matches(':popover-open')) {
      detachOpenListeners()
      return
    }
    // Frozen point anchors (right-click, touch long press, or rect anchorRef)
    // cannot follow a shifted page; dismiss them rather than moving onto a
    // different underlying row.
    if (pressAnchor() || !(getAnchor() instanceof Element)) {
      popoverEl.hidePopover()
      return
    }
    relayoutCoalescer.abort()
    flushRelayout(resized)
  }
  let unsubscribeViewport: (() => void) | undefined

  // A transition elsewhere on the page can move the anchor without a resize or a
  // scroll, as the composer does when it expands. No event reports such a move, so
  // the menu reads the position again when the transition stops. A transition inside
  // the menu moves no anchor.
  const repositionAfterExternalTransition = (e: Event) => {
    if (e.target instanceof Node && popoverEl?.contains(e.target))
      return
    scheduleRelayout(false)
  }

  function detachOpenListeners() {
    window.removeEventListener('scroll', repositionOnExternalScroll, true)
    window.removeEventListener('transitionend', repositionAfterExternalTransition, true)
    window.removeEventListener('transitioncancel', repositionAfterExternalTransition, true)
    unsubscribeViewport?.()
    unsubscribeViewport = undefined
    resizeObserver?.disconnect()
    resizeObserver = undefined
    pendingCaps = false
    relayoutCoalescer.abort()
  }

  function attachOpenListeners() {
    detachOpenListeners()
    window.addEventListener('scroll', repositionOnExternalScroll, true)
    window.addEventListener('transitionend', repositionAfterExternalTransition, true)
    window.addEventListener('transitioncancel', repositionAfterExternalTransition, true)
    unsubscribeViewport = subscribeVisualViewport(handleViewportChange)

    // Re-anchor whenever the popover, its trigger, or its enclosing container
    // changes size. Routing deliveries into `relayoutCoalescer` defers DOM
    // writes to the next animation frame (avoiding ResizeObserver loop errors)
    // and coalesces with concurrent viewport hub notifications.
    if (popoverEl && typeof ResizeObserver !== 'undefined') {
      resizeObserver = new ResizeObserver(() => scheduleRelayout(true))
      resizeObserver.observe(popoverEl)
      const anchor = getAnchorElement()
      if (anchor)
        resizeObserver.observe(anchor)
      const container = menuContainer()
      if (container)
        resizeObserver.observe(container)
    }
  }

  // --- keyboard navigation -------------------------------------------------
  //
  // A native `<select>` supplied all of this for free, and its removal took all
  // of it: arrow keys, Home/End, and type-ahead. A keyboard user had to Tab
  // through every option, which on a twelve-shell machine is twelve presses to
  // reach the last one. It lives HERE rather than in `SelectMenu` because
  // every menu popover has items, not just the ones that wrap a list.
  //
  // OAT's own `ot-dropdown` roving-focus code cannot serve: it stops when there
  // is no `[popovertarget]` (this component deliberately renders none), and it
  // queries `[role="menuitem"]` while these items carry `menuitemradio`.

  /**
   * Whether `el` sits inside a nested popover that is CLOSED.
   *
   * A nested menu renders inline, so its items are descendants of this popover
   * whether or not it is open -- and a `popover` that is not showing is
   * `display: none`. Arrowing onto such an item calls `.focus()` on a hidden
   * element, which is a silent no-op: the roving focus stalls at that index,
   * and type-ahead matches text nobody can see.
   *
   * The walk stops at THIS popover, so an item of this menu is never excluded
   * by this menu's own open state.
   */
  const insideClosedSubPopover = (el: HTMLElement): boolean => {
    for (let node = el.parentElement; node && node !== popoverEl; node = node.parentElement) {
      if (node.hasAttribute('popover') && !node.matches(':popover-open'))
        return true
    }
    return false
  }

  const menuItems = (): HTMLElement[] =>
    popoverEl
      ? [
          ...popoverEl.querySelectorAll<HTMLElement>(MENU_ITEM_SELECTOR),
        ]
          .filter(el => !insideClosedSubPopover(el) && !el.closest(`[${CHROME_ATTR}]`))
      : []

  /**
   * Move focus to `index`, wrapping at both ends.
   *
   * Wrapping is what the native control does, and it is what makes End reachable
   * from the top with one press.
   */
  const focusItemAt = (index: number) => {
    const items = menuItems()
    if (items.length === 0)
      return
    const wrapped = ((index % items.length) + items.length) % items.length
    items[wrapped]?.focus()
  }

  /** The item focus sits on now, or -1 when focus is elsewhere in the popover. */
  const focusedItemIndex = (): number => {
    const active = document.activeElement as HTMLElement | null
    return active
      ? menuItems().indexOf(active)
      : -1
  }

  let typeAheadBuffer = ''
  let typeAheadTimer: ReturnType<typeof setTimeout> | undefined

  /**
   * Focus the first item whose label starts with the buffered keystrokes.
   *
   * Searches from the item AFTER the focused one and wraps, so typing the same
   * letter repeatedly cycles through the items that share it -- which is what a
   * `<select>` does, and the reason this code does not simply reset the buffer
   * per key.
   */
  const typeAhead = (key: string) => {
    clearTimeout(typeAheadTimer)
    typeAheadBuffer += key.toLowerCase()
    typeAheadTimer = setTimeout(() => (typeAheadBuffer = ''), TYPE_AHEAD_RESET_MS)

    const items = menuItems()
    if (items.length === 0)
      return
    // A repeat of one letter cycles; a longer buffer re-searches from the
    // current item so the match that the user extends stays a candidate.
    const repeated = typeAheadBuffer.length > 1
      && [...typeAheadBuffer].every(c => c === typeAheadBuffer[0])
    const from = focusedItemIndex()
    const start = typeAheadBuffer.length === 1 || repeated
      ? from + 1
      : from
    const needle = repeated ? typeAheadBuffer[0]! : typeAheadBuffer
    for (let i = 0; i < items.length; i++) {
      const item = items[(((start + i) % items.length) + items.length) % items.length]!
      if ((item.textContent ?? '').trim().toLowerCase().startsWith(needle)) {
        item.focus()
        return
      }
    }
  }

  const handleMenuKeyDown = (e: KeyboardEvent) => {
    // Ignore keys once this popover is already closed: during Oat's 250ms
    // `display allow-discrete` close transition, focus can remain on a clicked
    // row inside a closed nested submenu. Swallowing Escape or arrow keys here
    // would stop them from bubbling to the still-open parent menu.
    if (e.defaultPrevented || !popoverEl?.matches(':popover-open'))
      return
    if (e.key === 'Escape') {
      e.preventDefault()
      e.stopPropagation()
      popoverEl.hidePopover()
      return
    }
    // A panel of content is not a set of commands, so it takes no roving focus
    // -- its own controls Tab in the ordinary way. `as="div"` alone does NOT
    // opt out, because that is also how a FILTERED menu renders.
    if (props.as === 'card')
      return

    const active = document.activeElement as HTMLElement | null
    const typingIntoAField = active instanceof HTMLInputElement || active instanceof HTMLTextAreaElement

    switch (e.key) {
      case 'ArrowDown':
        if (typingIntoAField)
          return
        e.preventDefault()
        e.stopPropagation()
        focusItemAt(focusedItemIndex() + 1)
        return
      case 'ArrowUp':
        if (typingIntoAField)
          return
        e.preventDefault()
        e.stopPropagation()
        focusItemAt(focusedItemIndex() - 1)
        return
      case 'Home':
        if (typingIntoAField)
          return
        e.preventDefault()
        e.stopPropagation()
        focusItemAt(0)
        return
      case 'End':
        if (typingIntoAField)
          return
        e.preventDefault()
        e.stopPropagation()
        focusItemAt(menuItems().length - 1)
        return
    }

    // Type-ahead. A single printable character with no modifier -- Ctrl/Meta
    // combinations are shortcuts, and a filter box (which reads its own keys)
    // is where the character belongs when one has focus.
    if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey && e.key !== ' ') {
      if (typingIntoAField)
        return
      e.preventDefault()
      e.stopPropagation()
      typeAhead(e.key)
    }
  }

  /**
   * The outside-press dismissal a `manual` popover has to supply itself.
   *
   * Armed only for a menu that a long press opened (see `showMenuPopover`), and
   * disarmed the moment it closes, so no listener remains while the app is
   * idle. On `pointerdown`, which is where the native pass acts too, and in the
   * CAPTURE phase so a row that swallows its own presses cannot hide one.
   *
   * The finger that OPENED the menu never reaches this: its `pointerdown`
   * happened before the menu existed, and its release is a `pointerup`.
   */
  let openFocusRafId: number | undefined
  let repositionTimerId: ReturnType<typeof setTimeout> | undefined

  const cancelOpenTimers = () => {
    if (openFocusRafId !== undefined) {
      cancelAnimationFrame(openFocusRafId)
      openFocusRafId = undefined
    }
    if (repositionTimerId !== undefined) {
      clearTimeout(repositionTimerId)
      repositionTimerId = undefined
    }
  }

  let disarmPressDismiss: (() => void) | undefined

  const armPressDismiss = () => {
    disarmPressDismiss?.()
    const onOutsidePress = (e: Event) => {
      if (holdIsOverMenu())
        return
      if (!popoverEl?.matches(':popover-open'))
        return
      if (e.composedPath().includes(popoverEl))
        return
      popoverEl.hidePopover()
    }
    document.addEventListener('pointerdown', onOutsidePress, true)
    disarmPressDismiss = () => {
      document.removeEventListener('pointerdown', onOutsidePress, true)
      disarmPressDismiss = undefined
    }
  }

  const resolveTriggerFocusTarget = (): HTMLElement | undefined => {
    const keyboardTarget = props.contextMenuKeyboardTarget?.()
    if (keyboardTarget?.isConnected)
      return keyboardTarget
    if (!(triggerEl instanceof HTMLElement))
      return undefined
    if (triggerEl.style.display === 'contents') {
      return triggerEl.querySelector<HTMLElement>(
        'button:not(:disabled), [href], input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"])',
      ) ?? undefined
    }
    return triggerEl
  }

  // Whether `beforetoggle` said that the popover closes. The `toggle` event then
  // follows, and it runs `finishClose`.
  let closeReported = false

  /**
   * The closing half of the menu. `focusLost` says that the browser already took
   * the focus out of the popover, so that the trigger must get it back.
   */
  const finishClose = (focusLost: boolean) => {
    setIsOpen(false)
    // Drop a half-typed type-ahead buffer, so reopening the menu does not
    // resume a search the user abandoned.
    clearTimeout(typeAheadTimer)
    typeAheadBuffer = ''
    cancelOpenTimers()
    detachOpenListeners()

    setAriaExpanded(false)
    // Drop the press so the next kebab click anchors to the kebab again. A menu
    // opened by a press has no element anchor to clear `aria-expanded` on -- the
    // trigger's own copy is reactive on `isOpen()` and falls with it.
    setPressAnchor(undefined)
    // Hand the popover back to the platform. A long press opened it as
    // `manual` and dismissed it by hand (see `showMenuPopover`); every other way
    // of opening this menu wants the native light dismiss, and the attribute
    // can only be swapped while it is closed -- which it now is.
    disarmPressDismiss?.()
    popoverEl?.removeAttribute('data-ctx-hold-inert')
    popoverEl?.setAttribute('popover', 'auto')
    // Make the closing popover inert and exit focus immediately so Oat's
    // 250ms `display allow-discrete` transition cannot retain focus or
    // intercept keyboard input meant for the parent menu or page.
    if (popoverEl) {
      const active = document.activeElement
      const hadFocusInside = active instanceof HTMLElement && popoverEl.contains(active)
      popoverEl.inert = true
      if (hadFocusInside)
        active.blur()
      if (hadFocusInside || focusLost) {
        const focusTarget = resolveTriggerFocusTarget()
        if (
          focusTarget
          && focusTarget.isConnected
          && !focusTarget.hasAttribute('disabled')
          && !focusTarget.closest('[inert]')
          && !focusTarget.closest('[popover]:not(:popover-open)')
        ) {
          focusWithoutTooltip(focusTarget, { preventScroll: true })
        }
      }
    }
    props.onToggle?.(false)
  }

  const close = () => {
    if (popoverEl?.matches(':popover-open')) {
      popoverEl.hidePopover()
      return
    }
    // The item's handler can move the row that holds this menu, as Pin Tab does.
    // The browser hides a popover that leaves the document and sends no event, so
    // the closing half runs here. After `hidePopover`, the `toggle` event runs it.
    // An unmounted menu is not connected and needs nothing.
    if (popoverEl?.isConnected && isOpen() && !closeReported)
      finishClose(document.activeElement === document.body)
  }

  const endEnclosing = useContext(DropdownMenuEnd)
  const dismissesOnClick = () => props.dismissOnClick ?? (props.as === undefined || props.as === 'menu')
  const end = () => {
    // A card, or a menu that stays open after a click, also stays open around a menu inside it.
    if (!dismissesOnClick())
      return
    close()
    endEnclosing?.()
  }

  const handleToggle = (_e: Event) => {
    // Read the post-transition state from the popover element rather than
    // ToggleEvent.newState. Spec-wise both are equivalent (the toggle event
    // fires after the state change), but the jsdom popover stub dispatches
    // a plain Event without the ToggleEvent shape — checking `:popover-open`
    // works in both environments.
    const opening = popoverEl?.matches(':popover-open') ?? false
    // A hold that finds an already-open kebab menu hides it only to swap
    // `popover="auto"` to `manual`. That hide is not a user close.
    if (!opening) {
      if (!swappingHoldMode)
        finishClose(false)
      return
    }
    setIsOpen(true)
    if (popoverEl)
      popoverEl.inert = false
    attachOpenListeners()
    applyCaps()

    // Position BEFORE the browser paints. `showPopover` already made this
    // popover `:popover-open`, so it is laid out and measurable here, and the
    // caps above have settled its width and height.
    //
    // This used to happen in a `requestAnimationFrame` ALONE, under a comment
    // about waiting for Oat's own positioning. Oat never positions it: its
    // `ot-dropdown` returns early without a `[popovertarget]`, and this
    // component deliberately renders none (see the keyboard navigation note
    // above and `renderTrigger` below).
    // So the popover painted one whole frame at the UA default for
    // `position: fixed; margin: 0` -- the viewport's top-left corner -- and
    // then jumped to its anchor. A user sees that as a flash. A test that
    // re-clicks the trigger finds the popover sitting on top of it, and the
    // click lands on a menu item instead.
    reposition()
    // Again on the next frame, for content that lays out over more than one:
    // a long list, or a filter box that shrinks it once it renders.
    scheduleRelayout(false)

    setAriaExpanded(true)

    // Put focus INSIDE the popover, so the keys below reach it.
    //
    // `popover="auto"` moves focus nowhere, so without this the trigger keeps
    // it and every arrow key and every typed character goes to the document
    // -- the type-ahead a `<select>` gave for free would need the user to
    // Tab in first, which is the thing it exists to avoid.
    //
    // The POPOVER, not the first item: focusing an item would announce it as
    // selected and, in a radio menu, read as a change the user did not make.
    // A caller that wants a specific element focused (SelectMenu's filter
    // box) does it in its own `onToggle`, which runs after this.
    //
    // Deferred one frame, because the popover is not yet visible when
    // `toggle` fires and `focus()` on a hidden element does nothing.
    cancelOpenTimers()
    // Card popovers carry no tabIndex and let their own form controls manage
    // focus; calling `.focus()` on a card container is a no-op in browsers
    // and wrongly focuses the unfocusable `<div>` in happy-dom.
    if (props.as !== 'card') {
      const focusPopover = () => {
        if (holdIsOverMenu())
          return
        if (popoverEl?.matches(':popover-open') && !popoverEl.contains(document.activeElement))
          popoverEl.focus({ preventScroll: true })
      }
      // Focus synchronously so fast keystrokes right after open are not dropped,
      // and retry on the next frame in case the browser ignores focus before layout.
      focusPopover()
      if (popoverEl && !popoverEl.contains(document.activeElement)) {
        openFocusRafId = requestAnimationFrame(() => {
          openFocusRafId = undefined
          focusPopover()
        })
      }
    }

    props.onToggle?.(true)
  }

  const handleBeforeToggle = (e: ToggleEvent) => {
    closeReported = e.newState !== 'open'
    if (e.newState === 'open' && popoverEl)
      popoverEl.inert = false
    props.onBeforeToggle?.(e.newState === 'open')
  }

  const popoverRefCallback = (el: HTMLElement) => {
    if (popoverEl && popoverEl !== el) {
      popoverEl.removeEventListener('beforetoggle', handleBeforeToggle)
      popoverEl.removeEventListener('toggle', handleToggle)
    }
    popoverEl = el
    props.popoverRef?.(el)

    // Use native addEventListener for the toggle event to avoid any
    // framework-level event handling differences.
    el.addEventListener('beforetoggle', handleBeforeToggle)
    el.addEventListener('toggle', handleToggle)
  }

  // Programmatic open/close when `open` accessor is provided
  // oxlint-disable-next-line solid/reactivity -- guards presence of accessor; on() tracks it reactively
  if (props.open) {
    // Track the ANCHOR, not just the boolean: an already-open menu whose anchor
    // changed (a singleton host serving a second row's press) repositions IN
    // PLACE, so no host has to close and reopen just to re-trigger this effect.
    // A caller whose anchor is a stable element gains no new subscription -- the
    // anchor read was already part of every reposition.
    createEffect(on(() => [
      props.open?.(),
      props.anchorRef?.(),
      props.holdOpen,
    ], ([shouldOpen]) => {
      if (!popoverEl)
        return
      // Guard against redundant show/hide: showPopover() on an already-open popover
      // (or hidePopover() on a closed one) throws InvalidStateError, which would
      // abort this effect and desync the `open` signal from the native popover
      // state (re-clicks then reopen instead of closing). Read the native state
      // directly (`:popover-open`) rather than the `isOpen()` signal mirror, which a
      // dialog-driven auto-dismiss can leave stale.
      const nativeOpen = popoverEl.matches(':popover-open')
      if (shouldOpen && !nativeOpen) {
        // The same choice the gesture path makes, because a singleton host
        // opens THROUGH here: the chat list's shared message menu is driven by
        // this `open` accessor, and its opens come from a long press whose
        // finger is still down. See `showMenuPopover`.
        if (showMenuPopover(popoverEl, props.holdOpen))
          armPressDismiss()
        // Position synchronously, before the browser paints this frame, so the
        // popover never appears at the UA-default position and then jumps. The
        // content is already in the DOM (rendered before this effect), so it
        // measures at its real size here. The rAF reposition in handleToggle + the
        // ResizeObserver then refine it for any late layout.
        applyCaps()
        reposition()
      }
      else if (shouldOpen && nativeOpen) {
        if ((holdIsOverMenu() || props.holdOpen) && popoverEl.getAttribute('popover') !== 'manual') {
          if (showMenuPopover(popoverEl, props.holdOpen))
            armPressDismiss()
        }
        // Open the whole time, anchor moved: re-anchor with no teardown. The
        // ResizeObserver from the first open re-refines once swapped content
        // settles its size, same as it does after a scroll.
        applyCaps()
        reposition()
      }
      else if (!shouldOpen && nativeOpen) {
        popoverEl.hidePopover()
      }
    }))
  }

  // Right-click / long-press on the owning row. See `scheduleOpen` in
  // ~/components/common/contextMenuGesture.ts for the two calls a touch hold
  // makes and why.
  //
  createEffect(() => {
    const el = contextMenuEl()
    if (!el)
      return
    const detach = attachContextMenuGesture(el, {
      keyboardTarget: () => props.contextMenuKeyboardTarget?.(),
      onOpen: (press) => {
        setPressAnchor(press)
        if (!popoverEl)
          return
        if (popoverEl.matches(':popover-open') && !holdIsOverMenu()) {
          reposition()
          return
        }
        if (showMenuPopover(popoverEl))
          armPressDismiss()
        applyCaps()
        reposition()
        cancelOpenTimers()
        repositionTimerId = setTimeout(() => {
          repositionTimerId = undefined
          reposition()
        }, 0)
      },
      onCancel: () => {
        popoverEl?.hidePopover()
      },
    })
    onCleanup(detach)
  })

  onCleanup(() => {
    popoverEl?.removeEventListener('beforetoggle', handleBeforeToggle)
    popoverEl?.removeEventListener('toggle', handleToggle)
    clearTimeout(typeAheadTimer)
    cancelOpenTimers()
    clearPointerDownReset?.()
    detachOpenListeners()
    // A menu unmounted while open never fires its closing `toggle`, so this
    // cleanup drops the document listener that dismisses a press-opened one too.
    disarmPressDismiss?.()
  })

  const handleTriggerPointerDown = () => {
    // Capture the popover's open state before light-dismiss has a chance
    // to close it. The browser records the pointerdown target and runs
    // the light-dismiss algorithm just before dispatching the click event.
    //
    // Read the actual DOM state via :popover-open instead of the isOpen
    // signal, because showModal() on a <dialog> auto-dismisses
    // popover="auto" elements WITHOUT firing a toggle event, leaving
    // isOpen stale.
    clearPointerDownReset?.()
    const actuallyOpen = popoverEl?.matches(':popover-open') ?? false
    if (isOpen() !== actuallyOpen) {
      if (actuallyOpen)
        setIsOpen(true)
      else
        finishClose(false)
    }
    wasOpenOnPointerDown = actuallyOpen
    if (actuallyOpen) {
      // If the user drags off the trigger before releasing, no click fires on
      // the trigger to consume `wasOpenOnPointerDown`. Reset it after the
      // pointer gesture finishes so a later keyboard Enter/Space still opens.
      let resetTimer: ReturnType<typeof setTimeout> | undefined
      const cleanup = () => {
        window.removeEventListener('pointerup', onRelease, true)
        window.removeEventListener('pointercancel', onCancel, true)
        if (resetTimer !== undefined)
          clearTimeout(resetTimer)
        clearPointerDownReset = undefined
      }
      function onRelease() {
        resetTimer = setTimeout(() => {
          wasOpenOnPointerDown = false
          cleanup()
        }, 0)
      }
      function onCancel() {
        wasOpenOnPointerDown = false
        cleanup()
      }
      window.addEventListener('pointerup', onRelease, true)
      window.addEventListener('pointercancel', onCancel, true)
      clearPointerDownReset = cleanup
    }
  }

  const handleTriggerClick = () => {
    // If the popover was open when the pointer went down, light-dismiss
    // already closed it — don't reopen it with togglePopover().
    clearPointerDownReset?.()
    if (wasOpenOnPointerDown) {
      wasOpenOnPointerDown = false
      return
    }
    if (popoverEl && !popoverEl.matches(':popover-open'))
      popoverEl.inert = false
    popoverEl?.togglePopover()
  }

  const triggerProps: DropdownTriggerProps = {
    get 'aria-expanded'() { return isOpen() },
    'ref': setTriggerRef,
    'onPointerDown': handleTriggerPointerDown,
    'onClick': handleTriggerClick,
  }

  // Determine whether the trigger is a render-prop function (takes
  // DropdownTriggerProps) or a Solid accessor / JSX element. Render-props
  // have length >= 1 (they declare a parameter), while Solid accessors
  // wrapping component JSX are zero-arg thunks.
  const isRenderProp = () => {
    const t = props.trigger
    return typeof t === 'function' && t.length > 0
  }

  const renderTrigger = () => {
    if (isRenderProp()) {
      return (props.trigger as (p: DropdownTriggerProps) => JSX.Element)(triggerProps)
    }
    // Resolve the trigger value: if it's a Solid accessor (zero-arg
    // function wrapping component JSX), call it to get the DOM node.
    const resolved = typeof props.trigger === 'function'
      ? (props.trigger as () => JSX.Element)()
      : props.trigger
    if (resolved != null) {
      // Wrap JSX element trigger in a <div> with a click handler.
      // We use onClick + togglePopover() instead of popovertarget because
      // popovertarget only works on <button> and <input> elements.
      return (
        <div
          ref={setTriggerRef}
          onPointerDown={handleTriggerPointerDown}
          onClick={handleTriggerClick}
          style={{ display: 'contents' }}
        >
          {resolved}
        </div>
      )
    }
    return null
  }

  const popoverClass = () => {
    const shape = props.as === 'card'
      ? popoverCard
      : (props.matchTriggerWidth ? popoverFieldMenuClamp : popoverMenuClamp)
    const parts = [shape]
    if (props.structured && props.as !== 'card')
      parts.push(popoverStructuredMenu)
    if (props.class)
      parts.push(props.class)
    return parts.join(' ')
  }

  // The host adds NO box of its own, with a trigger or without one: every
  // `ot-dropdown` is `display: contents`. See ~/styles/popover.css.ts, which
  // states what the UA default costs each way.
  return (
    <ot-dropdown>
      {renderTrigger()}
      {/* `menu` (default) and `div` popovers differ ONLY by tag; everything else (the
          popover attr, id, ref, class, testid, and the Escape/outside-click dismiss
          handlers) is identical, so render via Dynamic instead of two byte-identical
          branches that could drift. */}
      <Dynamic
        component={props.as === undefined || props.as === 'menu'
          ? 'menu'
          : 'div'}
        popover="auto"
        id={menuId}
        ref={popoverRefCallback}
        // A card takes `popoverCard`; every other shape is a MENU and takes the
        // menu clamp, which is what stops a long list running off the bottom of
        // the screen with the rows past the edge unreachable. Before it, only
        // the card branch was clamped at all.
        class={popoverClass()}
        data-testid={props['data-testid']}
        aria-label={props.as === 'div' && props.structured
          ? undefined
          : props['aria-label']}
        // `tabIndex` so the popover itself can hold focus. That is what makes
        // arrow keys and type-ahead work WITHOUT the user first Tabbing into
        // the list: `popover="auto"` moves focus nowhere on its own, so on open
        // the focus stays on the trigger and every key went to the document.
        // A menu takes it; a card is a panel whose own controls Tab normally.
        tabIndex={props.as === 'card'
          ? undefined
          : -1}
        onKeyDown={handleMenuKeyDown}
        onClick={(e: MouseEvent) => {
          e.stopPropagation()
          if (!dismissesOnClick())
            return
          // A click on a nested dropdown's trigger opens that submenu; it must
          // not also dismiss this popover, which would close the submenu with
          // it. Every other click inside a menu is an activation, so it closes
          // the menu as usual.
          const target = e.target as Element | null
          if (target?.closest?.(`[${TRIGGER_ATTR}]`))
            return
          // The item's own handler runs first and may have closed this popover
          // already. `hidePopover()` on a popover that is not showing throws
          // InvalidStateError, so read the native state before the call.
          close()
          // A command ends the whole menu. A choice, such as a radio item, keeps the
          // enclosing menu open, so the user can change another setting there.
          if (target?.closest?.('[role="menuitem"]'))
            endEnclosing?.()
        }}
      >
        <DropdownMenuOpen.Provider value={isOpen}>
          <DropdownMenuClose.Provider value={close}>
            <DropdownMenuEnd.Provider value={end}>
              {props.children}
            </DropdownMenuEnd.Provider>
          </DropdownMenuClose.Provider>
        </DropdownMenuOpen.Provider>
      </Dynamic>
    </ot-dropdown>
  )
}
