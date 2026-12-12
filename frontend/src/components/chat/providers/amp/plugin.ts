import type { ProviderPlugin } from '../capabilities'
import { AMP_OPTION } from '~/generated/contracts/amp-protocol'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { registerProvider } from '../registry'
import { classifyAmpMessage } from './classification'
import { ampResultDivider } from './extractors/resultDivider'
import { ampExtractRow } from './extractors/row'
import { ampNeedsRequest, ampSpanRole } from './spanRole'

const ampPlugin: ProviderPlugin = {
  transcript: {
    spanRole: ampSpanRole,
    needsRequest: ampNeedsRequest,
    classify: classifyAmpMessage,
    extractRow: ampExtractRow,
    extractDivider: ampResultDivider,
  },
  configuration: {
    // The native input accepts text and images. The Worker includes PDF paths in the text.
    attachments: {
      text: true,
      image: true,
      pdf: true,
      audio: false,
      binary: false,
    },
    // Amp's one mode axis is its agent mode, which chooses the model and the effort.
    triggerModeGroupKey: AMP_OPTION.AgentMode,
  },
}

registerProvider(AgentProvider.AMP, ampPlugin)
