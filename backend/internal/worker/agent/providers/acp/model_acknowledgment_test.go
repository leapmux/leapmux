package acp

import (
	"encoding/json"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelAcknowledgmentStoresTheCanonicalIDAndPreservesFailures(t *testing.T) {
	t.Parallel()
	for name, reply := range map[string]agenttest.RPCReply{
		"accepted":   {Result: json.RawMessage(`{}`)},
		"refused":    {Error: json.RawMessage(`{"code":-32602,"message":"unsupported model"}`)},
		"non-object": {Result: json.RawMessage(`[]`)},
		"null":       {Result: json.RawMessage(`null`)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, requests := acptest.NewAgentForRPCWithResponder(t, func() *Base { return &Base{} }, func(b *Base) *Base { return b }, func(string) agenttest.RPCReply { return reply })
			b.SetCurrentModel("previous")
			err := b.SetModelViaConfigOption("default", "canonical-model")
			if name == "accepted" {
				require.NoError(t, err)
				assert.Equal(t, "canonical-model", b.CurrentModel())
			} else {
				require.Error(t, err)
				assert.Equal(t, "previous", b.CurrentModel())
			}
			require.Len(t, requests(), 1)
			assert.Equal(t, "default", requests()[0].Params["value"])
		})
	}
}
