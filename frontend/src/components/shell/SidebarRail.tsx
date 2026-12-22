import type { Component } from 'solid-js'
import type { SidebarSectionDef } from './CollapsibleSidebar'
import { createMemo, For, Show } from 'solid-js'
import { IconButton } from '~/components/common/IconButton'
import * as styles from './CollapsibleSidebar.css'

// ---------------------------------------------------------------------------
// Types
// ---------------------------------------------------------------------------

export interface SidebarRailProps {
  /** Section definitions. */
  sections: SidebarSectionDef[]
  /** Which side the sidebar is on (determines expand icon direction). */
  side: 'left' | 'right'
  /** Expand the outer Resizable panel. */
  onExpand: () => void
  /** Open a section and expand the sidebar. */
  onExpandSection: (sectionId: string) => void
}

// ---------------------------------------------------------------------------
// Component
// ---------------------------------------------------------------------------

export const SidebarRail: Component<SidebarRailProps> = (props) => {
  const railVariant = () => props.side === 'left'
    ? styles.sidebarRailLeft
    : styles.sidebarRailRight

  const sectionById = createMemo(() => {
    const map = new Map<string, SidebarSectionDef>()
    for (const s of props.sections)
      map.set(s.id, s)
    return map
  })

  // Iterate over stable string IDs so <For> preserves mounted rail elements
  // across reactive section-list rebuilds (for example live quota updates).
  const topSectionIds = createMemo(() =>
    props.sections
      .filter(s => s.visible !== false && (s.railPosition ?? 'top') === 'top' && !s.railOnly)
      .map(s => s.id),
  )
  const railOnlyTopIds = createMemo(() =>
    props.sections
      .filter(s => s.visible !== false && s.railOnly && (s.railPosition ?? 'top') === 'top')
      .map(s => s.id),
  )
  const bottomSectionIds = createMemo(() =>
    props.sections
      .filter(s => s.visible !== false && s.railPosition === 'bottom')
      .map(s => s.id),
  )

  return (
    <div class={`${styles.sidebarRail} ${railVariant()}`}>
      {/* Top-positioned section icons + badges (or custom railElement factories) */}
      <For each={topSectionIds()}>
        {(id) => {
          const section = () => sectionById().get(id)!
          const renderedRailElement = section().railElement?.()
          return (
            <Show
              when={renderedRailElement}
              fallback={(
                <>
                  <IconButton
                    icon={section().railIcon}
                    iconSize="lg"
                    size="lg"
                    title={section().railTitle ?? section().title}
                    onClick={() => {
                      props.onExpandSection(id)
                      props.onExpand()
                    }}
                  />
                  <Show when={section().railBadge}>
                    {section().railBadge?.()}
                  </Show>
                </>
              )}
            >
              {renderedRailElement}
            </Show>
          )
        }}
      </For>

      {/* Rail-only top sections */}
      <For each={railOnlyTopIds()}>
        {(id) => {
          const section = () => sectionById().get(id)!
          const renderedRailElement = section().railElement?.()
          return (
            <Show
              when={renderedRailElement}
              fallback={<IconButton icon={section().railIcon} iconSize="lg" size="lg" title={section().railTitle ?? section().title} />}
            >
              {renderedRailElement}
            </Show>
          )
        }}
      </For>

      {/* Bottom-positioned sections (pushed to bottom) */}
      <Show when={bottomSectionIds().length > 0}>
        <div class={styles.marginTopAuto}>
          <For each={bottomSectionIds()}>
            {(id) => {
              const section = () => sectionById().get(id)!
              const renderedRailElement = section().railElement?.()
              return (
                <Show
                  when={renderedRailElement}
                  fallback={(
                    <IconButton
                      icon={section().railIcon}
                      iconSize="lg"
                      size="lg"
                      title={section().railTitle ?? section().title}
                      onClick={() => {
                        if (!section().railOnly) {
                          props.onExpandSection(id)
                        }
                        props.onExpand()
                      }}
                    />
                  )}
                >
                  {renderedRailElement}
                </Show>
              )
            }}
          </For>
        </div>
      </Show>
    </div>
  )
}
