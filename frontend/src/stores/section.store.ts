import type { Section, SectionItem, Sidebar } from '~/generated/proto/leapmux/v1/section_pb'
import { create } from '@bufbuild/protobuf'
import { createMemo } from 'solid-js'
import { createStore } from 'solid-js/store'
import { SectionItemSchema, SectionType } from '~/generated/proto/leapmux/v1/section_pb'
import { cmpStr } from '~/lib/sync/id'

export function compareSectionItems(a: SectionItem, b: SectionItem) {
  return cmpStr(a.position, b.position) || cmpStr(a.workspaceId, b.workspaceId)
}

interface SectionStoreState {
  sections: Section[]
  items: SectionItem[]
  loading: boolean
  error: string | null
  /**
   * Whether a load has ever COMPLETED (successfully or not).
   *
   * Same reason as the workspace store's `loaded` bit: `loading` starts false
   * and only flips inside onMount, so the first render cannot tell "never
   * asked" from "asked and empty". AppShell's boot overlay waits on this.
   */
  loaded: boolean
}

export function createSectionStore() {
  const [state, setState] = createStore<SectionStoreState>({
    sections: [],
    items: [],
    loading: false,
    error: null,
    loaded: false,
  })

  // Sharing this index keeps an attention refresh from scanning the entire
  // item list once per workspace. The first assignment owns the visible row.
  const assignments = createMemo<ReadonlyMap<string, SectionItem>>(() => {
    const byWorkspace = new Map<string, SectionItem>()
    for (const item of state.items) {
      if (!byWorkspace.has(item.workspaceId))
        byWorkspace.set(item.workspaceId, item)
    }
    return byWorkspace
  })

  let account = 0
  let itemsRevision = 0

  return {
    state,
    assignments,

    captureSectionAccount() {
      const captured = account
      return () => captured === account
    },

    captureItemsRevision() {
      const captured = itemsRevision
      return () => captured === itemsRevision
    },

    /** Clear account-owned data before loading another account. */
    reset() {
      account++
      itemsRevision++
      setState({
        sections: [],
        items: [],
        loading: false,
        error: null,
        loaded: false,
      })
    },

    setSections(sections: Section[]) {
      setState('sections', sections)
    },

    setItems(items: SectionItem[]) {
      itemsRevision++
      setState('items', items)
    },

    setLoading(loading: boolean) {
      setState('loading', loading)
    },

    /** Marks that a load attempt has completed; reset clears it for the next account. */
    markLoaded() {
      setState('loaded', true)
    },

    setError(error: string | null) {
      setState('error', error)
    },

    moveWorkspace(workspaceId: string, sectionId: string, position: string) {
      const existing = state.items.find(i => i.workspaceId === workspaceId)
      if (existing) {
        setState('items', i => i.workspaceId === workspaceId, { sectionId, position })
      }
      else {
        setState('items', prev => [
          ...prev,
          create(SectionItemSchema, { workspaceId, sectionId, position }),
        ])
      }
    },

    /** Optimistically move a section to a new sidebar + position. */
    moveSection(sectionId: string, sidebar: Sidebar, position: string) {
      setState('sections', s => s.id === sectionId, { sidebar, position })
    },

    /** Get the section ID for a workspace. */
    getSectionForWorkspace(workspaceId: string): string | undefined {
      return assignments().get(workspaceId)?.sectionId
    },

    /** Get the Workspaces section. */
    getInProgressSection(): Section | undefined {
      return state.sections.find(s => s.sectionType === SectionType.WORKSPACES_IN_PROGRESS)
    },

    /** Get the "Archived" section. */
    getArchivedSection(): Section | undefined {
      return state.sections.find(s => s.sectionType === SectionType.WORKSPACES_ARCHIVED)
    },

    /** Get sections for a specific sidebar, sorted by position. */
    getSectionsForSidebar(sidebar: Sidebar): Section[] {
      return state.sections
        .filter(s => s.sidebar === sidebar)
        .sort((a, b) => cmpStr(a.position, b.position))
    },

    /**
     * Get items for a specific section, sorted by (position,
     * workspaceId). The workspaceId tiebreaker mirrors the backend SQL
     * ORDER BY clause: `position` is a lexorank string with no
     * uniqueness constraint, so two items can legitimately end up at
     * the same rank (e.g. each was the first item dragged into a
     * different section that was later collapsed into this one).
     * Array.sort is stable only when the comparator returns 0 for
     * genuinely-equal items — leaving the upstream insertion order to
     * leak through on ties would reintroduce the sidebar shuffle the
     * SQL fix already addresses on the server.
     */
    getItemsForSection(sectionId: string): SectionItem[] {
      return [
        ...assignments().values(),
      ]
        .filter(i => i.sectionId === sectionId)
        .sort(compareSectionItems)
    },
  }
}
