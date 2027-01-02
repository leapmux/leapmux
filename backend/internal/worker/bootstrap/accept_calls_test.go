package bootstrap

import (
	"testing"

	"github.com/stretchr/testify/assert"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// Wire turns the option of the Worker into the rule of its channel manager. The caller of
// this channel is another Worker of the same owner.
func TestWire_RefusesTheCallsOfOtherWorkersOnlyWhenTurnedOff(t *testing.T) {
	t.Parallel()
	for _, refuse := range []bool{false, true} {
		w, _ := wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
			p.RefuseWorkerCalls = refuse
		})
		resp := w.Service.Channels.HandleOpen(&leapmuxv1.ChannelOpenRequest{
			ChannelId: "c", UserId: "user-1", GrantedScopes: testChannelGrant,
			MaxMessageSize: 1 << 20, RelayWorkerId: "another-worker",
			ChannelClass: leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL,
		})
		assert.Equal(t, refuse, resp.GetErrorCode() == leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_RELAY_REFUSED, resp.GetError())
	}
}
