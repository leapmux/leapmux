import type { Component } from 'solid-js'
import type { BrowserDevServer } from '~/generated/proto/leapmux/v1/browser_pb'
import type { AgentTab } from '~/stores/tab.types'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import { createMemo, For, Show } from 'solid-js'
import { DisabledReasonMenuItem } from '~/components/common/DisabledReasonMenuItem'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { isSteerableAgentTab } from '~/stores/tab.helpers'
import { menuSectionHeader } from '~/styles/shared.css'
import { browserActorLabel } from './BrowserControlBanner'
import * as styles from './BrowserPane.css'

/** The branch that an agent tab is on, as the To: menu groups the agents. */
export interface BrowserAgentBranch {
  /** Equal for two agents on one branch of one checkout, and different otherwise. */
  key: string
  /** The branch's name, or "(no branch)". */
  label: string
}

/**
 * The agents that a Browser tab can send its picks to, which the shell knows
 * and the pane does not.
 */
export interface BrowserAgentDirectory {
  /**
   * The agent tabs that the To: menu lists, most recently used first: the
   * steerable agents of the browser tab's workspace that run on its Worker.
   * The Worker binds only an agent of its own, and only such an agent can act
   * on the tab with `leapmux browser`.
   */
  agents: () => readonly AgentTab[]
  /** The branch of an agent tab. */
  branchOf: (agent: AgentTab) => BrowserAgentBranch
  /**
   * Whether the agent works now: a turn runs, a prompt holds the turn, or a
   * background task runs. A pick that the input queue receives meanwhile waits
   * until the turn ends, unless a steer takes it into the turn.
   */
  isWorking: (agentId: string) => boolean
  /** Whether a steer can join the agent's running turn now. */
  canSteer: (agentId: string) => boolean
  /**
   * Open a new agent on the browser tab's branch, as the new-tab menu opens
   * one, beside the browser tab: the browser tab stays on screen. Resolves
   * with the id of the new agent tab, or undefined when no agent opened.
   */
  openAgentOnBranch: () => Promise<string | undefined>
}

/** An agent that the To: menu suggests, and why. */
export interface BrowserBindSuggestion {
  agent: AgentTab
  /** "owner", "serves :5173", or "most recent". */
  reason: string
}

export interface BrowserBindSuggestionInput {
  /** The agents that the menu lists; see `BrowserAgentDirectory.agents`. */
  agents: readonly AgentTab[]
  /** The tab that opened the browser tab: an agent, a terminal, or `''` for the user. */
  ownerTabId: string | undefined
  /** The agent whose processes listen on the page's port, and that port. */
  server: { agentId: string, port: number } | undefined
}

/** Whether a URL's host is the Worker's own machine, where its dev servers listen. */
function isLoopbackHost(hostname: string): boolean {
  const host = hostname.toLowerCase()
  return host === 'localhost'
    || host.endsWith('.localhost')
    || host === '[::1]'
    || host === '0.0.0.0'
    || /^127(?:\.\d{1,3}){3}$/.test(host)
}

/**
 * The agent whose processes listen on the port of a page that the Worker's
 * own machine serves, and that port. Undefined for a page elsewhere, and for
 * a port that no agent's process serves.
 */
export function servingAgent(servers: readonly BrowserDevServer[], pageUrl: string | undefined): { agentId: string, port: number } | undefined {
  let url: URL
  try {
    url = new URL(pageUrl ?? '')
  }
  catch {
    return undefined
  }
  if ((url.protocol !== 'http:' && url.protocol !== 'https:') || !isLoopbackHost(url.hostname))
    return undefined
  const port = url.port
    ? Number(url.port)
    : url.protocol === 'https:'
      ? 443
      : 80
  const server = servers.find(candidate => candidate.port === port && candidate.agentId !== '')
  return server
    ? { agentId: server.agentId, port }
    : undefined
}

/**
 * The agents that the To: menu suggests for a tab with no binding, in their
 * order, each agent once:
 *
 * 1. The owner, when the owner is an agent that the menu lists. A terminal
 *    that opened the tab cannot read a pick.
 * 2. The agent whose process tree listens on the page's port.
 * 3. The most recently used agent.
 *
 * Suggestions only: nothing goes to an agent until the user chooses one.
 */
export function browserBindSuggestions(input: BrowserBindSuggestionInput): BrowserBindSuggestion[] {
  const byId = new Map(input.agents.map(agent => [agent.id, agent]))
  const suggestions: BrowserBindSuggestion[] = []
  const suggest = (agentId: string | undefined, reason: string) => {
    const agent = agentId
      ? byId.get(agentId)
      : undefined
    if (agent && !suggestions.some(suggestion => suggestion.agent.id === agent.id))
      suggestions.push({ agent, reason })
  }
  suggest(input.ownerTabId, 'owner')
  if (input.server)
    suggest(input.server.agentId, `serves :${input.server.port}`)
  suggest(input.agents.find(isSteerableAgentTab)?.id, 'most recent')
  return suggestions
}

/** The agents of one branch, in the To: menu. */
interface AgentGroup {
  branch: BrowserAgentBranch
  agents: AgentTab[]
}

/**
 * The agents grouped by their branch. The groups and the agents in each keep
 * the order of `agents`, so the branch of the most recent agent comes first.
 */
export function groupAgentsByBranch(agents: readonly AgentTab[], branchOf: (agent: AgentTab) => BrowserAgentBranch): AgentGroup[] {
  const groups = new Map<string, AgentGroup>()
  for (const agent of agents) {
    const branch = branchOf(agent)
    const group = groups.get(branch.key)
    if (group) {
      group.agents.push(agent)
    }
    else {
      groups.set(branch.key, {
        branch,
        agents: [
          agent,
        ],
      })
    }
  }
  return [
    ...groups.values(),
  ]
}

export interface BrowserBindMenuProps {
  /** The agent that the menu shows as chosen; `''` for none. */
  selectedAgentId: string
  directory: BrowserAgentDirectory
  /** What the menu lists first; empty when the tab has a binding. */
  suggestions: readonly BrowserBindSuggestion[]
  /** Why nothing in the menu can act, such as an archived workspace; undefined while it can. */
  disabledReason?: string | undefined
  /** The menu opens: the pane refreshes what its suggestions read. */
  onOpen?: () => void
  onSelect: (agentId: string) => void
  /** The prefix of each test id, so the toolbar's menu and the popover's differ. */
  testId: string
}

/**
 * The `To:` menu: the agent that receives the picks of a Browser tab.
 *
 * It lists the steerable agents on the tab's Worker, grouped by branch, and
 * **New agent on this branch**. With no binding it first lists the
 * suggestions, each with its reason. UI focus never chooses: the menu shows
 * "Choose agent" until the user picks one. **New agent on this branch** is
 * such a pick: once the new agent opened, the menu chooses it.
 */
export const BrowserBindMenu: Component<BrowserBindMenuProps> = (props) => {
  const selected = createMemo(() => props.directory.agents().find(agent => agent.id === props.selectedAgentId))
  const label = () => browserActorLabel(selected()) ?? 'Choose agent'
  const groups = createMemo(() => groupAgentsByBranch(props.directory.agents(), props.directory.branchOf))

  // The new agent is chosen as an agent from the list is. A choice that the
  // user made while it opened is newer, so it stays.
  const openAgentOnBranch = async () => {
    const before = props.selectedAgentId
    const opened = await props.directory.openAgentOnBranch()
    if (opened && props.selectedAgentId === before)
      props.onSelect(opened)
  }

  return (
    <DropdownMenu
      aria-label="Agent that receives the picks"
      data-testid={`${props.testId}-menu`}
      onBeforeToggle={(opening) => {
        if (opening)
          props.onOpen?.()
      }}
      trigger={triggerProps => (
        <Tooltip text={props.disabledReason ?? `Picks go to: ${label()}`}>
          <button
            type="button"
            class={`ghost ${styles.menuTrigger} ${styles.bindTrigger}`}
            data-testid={`${props.testId}-trigger`}
            data-agent-id={props.selectedAgentId}
            disabled={props.disabledReason !== undefined}
            {...triggerProps}
          >
            <span class={styles.bindLabel}>{`To: ${label()}`}</span>
            <Icon icon={ChevronDown} size="xs" />
          </button>
        </Tooltip>
      )}
    >
      <Show when={props.suggestions.length > 0}>
        <li class={menuSectionHeader}>Suggested</li>
        <For each={props.suggestions}>
          {suggestion => (
            <DropdownMenuCheckableItem
              kind="radio"
              label={browserActorLabel(suggestion.agent) ?? suggestion.agent.id}
              checked={suggestion.agent.id === props.selectedAgentId}
              detail={() => suggestion.reason}
              revealClippedLabel
              data-testid={`${props.testId}-suggestion-${suggestion.agent.id}`}
              onSelect={() => props.onSelect(suggestion.agent.id)}
            />
          )}
        </For>
        <hr />
      </Show>
      <For each={groups()}>
        {group => (
          <>
            <li class={styles.branchHeading} data-testid={`${props.testId}-branch`}>{group.branch.label}</li>
            <For each={group.agents}>
              {agent => (
                <DropdownMenuCheckableItem
                  kind="radio"
                  label={browserActorLabel(agent) ?? agent.id}
                  checked={agent.id === props.selectedAgentId}
                  revealClippedLabel
                  data-testid={`${props.testId}-agent-${agent.id}`}
                  onSelect={() => props.onSelect(agent.id)}
                />
              )}
            </For>
          </>
        )}
      </For>
      <Show when={groups().length === 0}>
        <li class={styles.menuNote} data-testid={`${props.testId}-empty`}>No agent on this Worker can receive a pick.</li>
      </Show>
      <hr />
      <DisabledReasonMenuItem
        reason={props.disabledReason}
        data-testid={`${props.testId}-new-agent`}
        onClick={() => void openAgentOnBranch()}
      >
        New agent on this branch
      </DisabledReasonMenuItem>
    </DropdownMenu>
  )
}
