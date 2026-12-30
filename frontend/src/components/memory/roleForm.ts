import type { DragEvent } from '@thisbeyond/solid-dnd'
import type { RoleAgentDraft } from '~/components/shell/agentChoices'
import type { MemoryRole } from '~/generated/proto/leapmux/v1/memory_pb'
import { create, equals } from '@bufbuild/protobuf'
import { createMemo, createSignal } from 'solid-js'
import { BYPASS, isRoleAgentDraftEmpty, roleAgentDraftOf, roleAgentFromDraft } from '~/components/shell/agentChoices'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { AgentProvider, RoleAgentSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { MemoryRoleSchema } from '~/generated/proto/leapmux/v1/memory_pb'
import { utf8ByteLength } from '~/lib/validate'

let nextRowKey = 0
const newRowKey = () => `role-agent-${++nextRowKey}`

function initialDraftRows(role: MemoryRole | undefined): RoleAgentDraft[] {
  const initialAgents = role?.agents ?? []
  return initialAgents.length > 0
    ? initialAgents.map(agent => roleAgentDraftOf(agent, newRowKey()))
    : [roleAgentDraftOf(undefined, newRowKey())]
}

/** Shared reactive form state and validation for creating or editing a role. */
export function createRoleForm(initial: MemoryRole | undefined) {
  const [name, setName] = createSignal(initial?.name ?? '')
  const [whenToUse, setWhenToUse] = createSignal(initial?.whenToUse ?? '')
  const [instructions, setInstructions] = createSignal(initial?.instructions ?? '')
  const [rows, setRows] = createSignal<RoleAgentDraft[]>(initialDraftRows(initial))
  const [start, setStart] = createSignal({
    name: initial?.name ?? '',
    whenToUse: initial?.whenToUse ?? '',
    instructions: initial?.instructions ?? '',
    agents: (initial?.agents ?? []).map(agent => roleAgentFromDraft(roleAgentDraftOf(agent, ''))),
  })

  const nonEmptyRows = createMemo(() => rows().filter(row => !isRoleAgentDraftEmpty(row)))
  const currentAgents = createMemo(() => nonEmptyRows().map(roleAgentFromDraft))
  const rowKeys = createMemo(() => rows().map(row => row.key))
  const rowByKey = createMemo(() => new Map(rows().map(row => [row.key, row])))

  const nameTooLong = () => utf8ByteLength(name().trim()) > MEMORY_LIMITS.roleNameMaxBytes
  const whenTooLong = () => utf8ByteLength(whenToUse().trim()) > MEMORY_LIMITS.roleWhenToUseMaxBytes
  const instructionsBytes = () => utf8ByteLength(instructions())
  const instructionsTooLong = () => instructionsBytes() > MEMORY_LIMITS.instructionsMaxBytes

  const missingProgramReason = (): string | undefined => {
    const filled = nonEmptyRows()
    if (filled.length >= 2 && filled.some(row => row.provider === AgentProvider.UNSPECIFIED))
      return 'Choose a program for each agent.'
    if (filled.length === 1 && filled[0]!.provider === AgentProvider.UNSPECIFIED && (filled[0]!.permissions.startsWith('mode:') || Object.keys(filled[0]!.options).length > 0))
      return 'Choose a program for each agent.'
    return undefined
  }

  const validationError = (): string | undefined => {
    if (name().trim() === '')
      return 'Give the role a name.'
    if (nameTooLong())
      return `The name is longer than ${MEMORY_LIMITS.roleNameMaxBytes} bytes.`
    if (whenTooLong())
      return `This text is longer than ${MEMORY_LIMITS.roleWhenToUseMaxBytes} bytes.`
    if (instructionsTooLong())
      return `The instructions are longer than ${MEMORY_LIMITS.instructionsMaxBytes} bytes.`
    return missingProgramReason()
  }

  const sameAgents = () => {
    const now = currentAgents()
    const baseline = start().agents
    if (now.length !== baseline.length)
      return false
    return now.every((agent, index) => equals(RoleAgentSchema, agent, baseline[index]!))
  }

  const isChanged = () => {
    const baseline = start()
    return name() !== baseline.name
      || whenToUse() !== baseline.whenToUse
      || instructions() !== baseline.instructions
      || !sameAgents()
  }

  const atAgentLimit = () => rows().length >= MEMORY_LIMITS.roleAgentsMax
  const hasBypass = () => rows().some(row => row.permissions === BYPASS)
  const hasCustomPermissions = () => rows().some(row => row.permissions.startsWith('mode:') || Object.keys(row.options).length > 0)

  const updateRow = (key: string, next: RoleAgentDraft) => {
    setRows(prev => prev.map(row => (row.key === key ? next : row)))
  }

  const removeRow = (key: string) => {
    setRows((prev) => {
      if (prev.length <= 1)
        return [roleAgentDraftOf(undefined, key)]
      return prev.filter(row => row.key !== key)
    })
  }

  const moveRow = (fromIndex: number, toIndex: number) => {
    setRows((prev) => {
      if (toIndex < 0 || toIndex >= prev.length || fromIndex === toIndex)
        return prev
      const next = [...prev]
      const [moved] = next.splice(fromIndex, 1)
      next.splice(toIndex, 0, moved!)
      return next
    })
  }

  const addRow = (disabled = false) => {
    if (atAgentLimit() || disabled)
      return
    setRows(prev => [...prev, roleAgentDraftOf(undefined, newRowKey())])
  }

  const handleDragEnd = ({ draggable, droppable }: DragEvent) => {
    if (!draggable || !droppable || draggable.id === droppable.id)
      return
    const list = rows()
    const fromIndex = list.findIndex(row => row.key === String(draggable.id))
    const toIndex = list.findIndex(row => row.key === String(droppable.id))
    if (fromIndex !== -1 && toIndex !== -1)
      moveRow(fromIndex, toIndex)
  }

  const buildRole = (): MemoryRole => create(MemoryRoleSchema, {
    name: name().trim(),
    whenToUse: whenToUse().trim(),
    instructions: instructions(),
    agents: currentAgents(),
  })

  const reset = (next: MemoryRole | undefined) => {
    const nextName = next?.name ?? ''
    const nextWhen = next?.whenToUse ?? ''
    const nextInstr = next?.instructions ?? ''
    setName(nextName)
    setWhenToUse(nextWhen)
    setInstructions(nextInstr)
    setRows(initialDraftRows(next))
    setStart({
      name: nextName,
      whenToUse: nextWhen,
      instructions: nextInstr,
      agents: (next?.agents ?? []).map(agent => roleAgentFromDraft(roleAgentDraftOf(agent, ''))),
    })
  }

  return {
    name,
    setName,
    whenToUse,
    setWhenToUse,
    instructions,
    setInstructions,
    rows,
    rowKeys,
    rowByKey,
    nonEmptyRows,
    currentAgents,
    start,
    nameTooLong,
    whenTooLong,
    instructionsBytes,
    instructionsTooLong,
    missingProgramReason,
    validationError,
    isChanged,
    atAgentLimit,
    hasBypass,
    hasCustomPermissions,
    updateRow,
    removeRow,
    moveRow,
    addRow,
    handleDragEnd,
    buildRole,
    reset,
  }
}

export type RoleForm = ReturnType<typeof createRoleForm>
