import type { JSX } from 'solid-js'
import ChevronLeft from 'lucide-solid/icons/chevron-left'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import Maximize2 from 'lucide-solid/icons/maximize-2'
import Search from 'lucide-solid/icons/search'
import { createMemo, createSignal, Index, onMount, Show, untrack } from 'solid-js'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { Tooltip } from '~/components/common/Tooltip'
import { ViewerActions } from '~/components/common/viewerActions'
import * as styles from './CarouselBlock.css'
import * as cardStyles from './richMarkdownCard.css'

const MAX_DOT_INDICATORS = 12
type CarouselNoun = 'Slide' | 'Item'

export function positionLabel(index: number, count: number) {
  return `${count ? index + 1 : 0} / ${count}`
}

function CarouselSearch(props: {
  noun: CarouselNoun
  texts: readonly string[]
  activeIndex: number
  onSelect: (index: number) => void
  onClose: () => void
}): JSX.Element {
  let input!: HTMLInputElement
  onMount(() => input.focus())
  const [query, setQuery] = createSignal('')
  const texts = createMemo(() => props.texts.map(text => text.toLowerCase()))
  const matches = createMemo(() => {
    const term = query().trim().toLowerCase()
    return texts().flatMap((text, index) => text.includes(term) ? [index] : [])
  })
  const matchActionState = () => matches().length === 0 ? IconButtonState.Disabled : IconButtonState.Enabled
  const find = (backward: boolean) => {
    const indices = matches()
    const current = props.activeIndex
    const target = backward
      ? indices.findLast(index => index < current) ?? indices.at(-1)
      : indices.find(index => index > current) ?? indices[0]
    if (target !== undefined)
      props.onSelect(target)
  }

  return (
    <div class={styles.searchBar}>
      <input
        ref={input}
        type="search"
        class={styles.searchInput}
        placeholder={props.noun === 'Slide' ? 'Search all slides…' : 'Search file names…'}
        aria-label={props.noun === 'Slide' ? 'Search all slides' : 'Search file names'}
        value={query()}
        onInput={(event) => {
          setQuery(event.currentTarget.value)
          if (!matches().includes(props.activeIndex))
            find(false)
        }}
        onKeyDown={(event) => {
          if (event.isComposing)
            return
          if (event.key === 'Enter') {
            event.preventDefault()
            find(event.shiftKey)
          }
          else if (event.key === 'Escape') {
            event.preventDefault()
            props.onClose()
          }
        }}
      />
      <span class={styles.searchCount} aria-live="polite">
        {`${matches().length} of ${props.texts.length} ${props.noun.toLowerCase()}s`}
      </span>
      <IconButton icon={ChevronLeft} size="md" title="Previous Match" state={matchActionState()} onClick={() => find(true)} />
      <IconButton icon={ChevronRight} size="md" title="Next Match" state={matchActionState()} onClick={() => find(false)} />
    </div>
  )
}

export function CarouselNavigation(props: {
  noun: CarouselNoun
  count: number
  activeIndex: number
  onSelect: (index: number) => void
  searchTexts: readonly string[]
  navigationRef?: ((el: HTMLDivElement) => void) | undefined
  onExpand?: (() => void) | undefined
  children?: JSX.Element
}): JSX.Element {
  const [searching, setSearching] = createSignal(false)
  let searchButton: HTMLButtonElement | undefined
  let navigationEl!: HTMLDivElement
  const expanded = untrack(() => props.navigationRef !== undefined)
  const select = (index: number) => {
    // A disabled button loses focus. Keep the navigation keys available at both ends.
    if (expanded && (index <= 0 || index >= props.count - 1))
      navigationEl.focus({ preventScroll: true })
    props.onSelect(index)
  }

  const handleChromeKeyDown = (event: KeyboardEvent) => {
    if (event.defaultPrevented || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey)
      return
    const count = props.count
    if (count === 0)
      return
    if (event.key === 'ArrowLeft') {
      event.preventDefault()
      select(props.activeIndex - 1)
    }
    else if (event.key === 'ArrowRight') {
      event.preventDefault()
      select(props.activeIndex + 1)
    }
    else if (event.key === 'Home') {
      event.preventDefault()
      select(0)
    }
    else if (event.key === 'End') {
      event.preventDefault()
      select(count - 1)
    }
  }

  const navigation = () => (
    <div
      class={expanded ? styles.dialogNavigation : cardStyles.header}
      ref={(el) => {
        navigationEl = el
        props.navigationRef?.(el)
      }}
      tabIndex={expanded ? -1 : undefined}
      data-selection-skip=""
      onKeyDown={handleChromeKeyDown}
    >
      <div class={cardStyles.headerLeft}>
        <span class={styles.counter} aria-live="polite">{positionLabel(props.activeIndex, props.count)}</span>
        <Show when={props.count > 0 && props.count <= MAX_DOT_INDICATORS}>
          <div class={styles.dots} role="group" aria-label={`${props.noun} navigation`}>
            <Index each={Array.from({ length: props.count })}>
              {(_, index) => (
                <Tooltip text={`${props.noun} ${index + 1} of ${props.count}`}>
                  <button
                    type="button"
                    class={styles.dot}
                    classList={{ [styles.dotActive]: index === props.activeIndex }}
                    aria-label={`Go to ${props.noun} ${index + 1}`}
                    aria-current={index === props.activeIndex
                      ? 'true'
                      : undefined}
                    onClick={() => select(index)}
                  />
                </Tooltip>
              )}
            </Index>
          </div>
        </Show>
      </div>
      <div class={cardStyles.headerRight}>
        <IconButton
          icon={ChevronLeft}
          size={expanded ? 'lg' : 'sm'}
          title={`Previous ${props.noun}`}
          state={props.count === 0 || props.activeIndex <= 0
            ? IconButtonState.Disabled
            : IconButtonState.Enabled}
          onClick={() => select(props.activeIndex - 1)}
        />
        <IconButton
          icon={ChevronRight}
          size={expanded ? 'lg' : 'sm'}
          title={`Next ${props.noun}`}
          state={props.count === 0 || props.activeIndex >= props.count - 1
            ? IconButtonState.Disabled
            : IconButtonState.Enabled}
          onClick={() => select(props.activeIndex + 1)}
        />
        <Show
          when={expanded}
          fallback={(
            <IconButton
              icon={Maximize2}
              size="sm"
              title="Expand Slides"
              state={props.count === 0 ? IconButtonState.Disabled : IconButtonState.Enabled}
              onClick={() => props.onExpand?.()}
            />
          )}
        >
          <IconButton
            ref={el => searchButton = el}
            icon={Search}
            size="lg"
            title={`Search ${props.noun}s`}
            aria-expanded={searching()}
            state={searching() ? IconButtonState.Active : IconButtonState.Enabled}
            onClick={() => setSearching(value => !value)}
          />
        </Show>
      </div>
    </div>
  )

  return (
    <>
      <Show when={expanded} fallback={navigation()}>
        <ViewerActions>
          <Show when={props.count > 0}>{navigation()}</Show>
          {props.children}
        </ViewerActions>
      </Show>
      <Show when={searching() && props.count > 0}>
        <CarouselSearch
          noun={props.noun}
          texts={props.searchTexts}
          activeIndex={props.activeIndex}
          onSelect={props.onSelect}
          onClose={() => {
            setSearching(false)
            searchButton?.focus()
          }}
        />
      </Show>
    </>
  )
}
