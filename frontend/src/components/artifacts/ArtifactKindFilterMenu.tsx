import type { JSX } from 'solid-js'
import type { ArtifactCatalogWorkerTarget } from './artifactCatalog'
import { createMemo } from 'solid-js'
import { SelectMenu } from '~/components/common/SelectMenu'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ARTIFACT_FILTER_KINDS, artifactKindLabel } from './artifactCatalog'

interface ArtifactFilterOption<T> {
  value: T
  label: string
}

function ArtifactFilterMenu<T>(props: {
  ariaLabel: string
  currentLabel: string
  allLabel: string
  allValue: T
  options: readonly ArtifactFilterOption<T>[]
  value: T
  onChange: (value: T) => void
}): JSX.Element {
  const menuOptions = createMemo(() => [
    {
      value: String(props.allValue),
      label: props.allLabel,
    },
    ...props.options.map(option => ({
      value: String(option.value),
      label: option.label,
    })),
  ])

  const handleChange = (raw: string) => {
    if (raw === String(props.allValue)) {
      props.onChange(props.allValue)
      return
    }
    const match = props.options.find(option => String(option.value) === raw)
    if (match)
      props.onChange(match.value)
  }

  return (
    <SelectMenu
      variant="chip"
      ariaLabel={props.ariaLabel}
      triggerLabel={props.currentLabel}
      value={String(props.value)}
      options={menuOptions()}
      emptyLabel={props.allLabel}
      filter={false}
      customized={props.value !== props.allValue}
      onChange={handleChange}
    />
  )
}

const KIND_OPTIONS: readonly ArtifactFilterOption<ArtifactKind>[] = ARTIFACT_FILTER_KINDS.map(kind => ({
  value: kind,
  label: artifactKindLabel(kind),
}))

export interface ArtifactKindFilterMenuProps {
  value: ArtifactKind
  onChange: (kind: ArtifactKind) => void
}

export function ArtifactKindFilterMenu(props: ArtifactKindFilterMenuProps): JSX.Element {
  const currentLabel = () => props.value === ArtifactKind.UNSPECIFIED
    ? 'All kinds'
    : artifactKindLabel(props.value)

  return (
    <ArtifactFilterMenu
      ariaLabel="Filter by kind"
      currentLabel={currentLabel()}
      allLabel="All kinds"
      allValue={ArtifactKind.UNSPECIFIED}
      options={KIND_OPTIONS}
      value={props.value}
      onChange={props.onChange}
    />
  )
}

export interface ArtifactWorkerFilterMenuProps {
  workers: readonly ArtifactCatalogWorkerTarget[]
  value: string
  onChange: (workerId: string) => void
}

export function ArtifactWorkerFilterMenu(props: ArtifactWorkerFilterMenuProps): JSX.Element {
  const currentLabel = () => {
    if (!props.value)
      return 'All workers'
    const match = props.workers.find(w => w.workerId === props.value)
    return match?.workerName || props.value
  }
  const options = () => props.workers.map(worker => ({
    value: worker.workerId,
    label: worker.workerName || worker.workerId,
  }))

  return (
    <ArtifactFilterMenu
      ariaLabel="Filter by worker"
      currentLabel={currentLabel()}
      allLabel="All workers"
      allValue=""
      options={options()}
      value={props.value}
      onChange={props.onChange}
    />
  )
}
