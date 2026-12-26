import type { ToolKindRenderer } from './renderer'
import ChartColumn from 'lucide-solid/icons/chart-column'
import { ArtifactOccurrence } from '~/components/artifacts/ArtifactOccurrence'
import { chartCopyableText, ChartResultBody } from '../chartResult'

export const chartRenderer: ToolKindRenderer<'chart'> = {
  icon: ChartColumn,
  label: 'Chart',
  title(call) {
    // The chart's own heading leads -- the tool asks the model for it, and the result
    // carries the one the drawing actually used. Then the call's own title, then the
    // label: the tail `renderer.ts` states for every kind.
    return call.result?.title ?? call.request.title ?? call.title ?? 'Chart'
  },
  result(call, view) {
    return (
      <ArtifactOccurrence context={view.context?.artifact} locator="chart:v1:0" measure={view.context?.premeasureMode}>
        <ChartResultBody
          source={call.result}
          premeasureMode={view.context?.premeasureMode}
          visible={view.context?.artifact ? view.context.artifact.visible() : true}
          readiness={view.context?.readiness}
          animationKey={view.context?.artifact
            ? `${view.context.artifact.workerId}:${view.context.artifact.messageId}:${call.id}`
            : undefined}
        />
      </ArtifactOccurrence>
    )
  },
  resultMeta(call) {
    return {
      collapsible: false,
      hasDiff: false,
      copyableContent: () => chartCopyableText(call.result),
    }
  },
}
