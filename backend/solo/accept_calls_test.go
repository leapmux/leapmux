package solo

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/worker"
)

// The Worker inside a solo Hub gets its options from solo.Start, and not from the runner
// of a standalone Worker. So the option needs a test of its own here.
func TestSoloStart_EmbeddedWorkerGetsAcceptWorkerCalls(t *testing.T) {
	for name, tc := range map[string]struct {
		args   []string
		refuse bool
	}{
		"by default": {},
		"turned off": {args: []string{"--accept-worker-calls=false"}, refuse: true},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := soloStartEnv(t, false)
			cfg.Args = append(cfg.Args, tc.args...)
			d := newTestDeps()
			kill := serveUntilKilled(t, d, nil)
			t.Cleanup(kill)
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			got := make(chan worker.RunConfig, 1)
			d.runWorker = func(ctx context.Context, rc worker.RunConfig) error {
				defer func() { _ = rc.Directory.Close() }()
				rc.OnReady()
				got <- rc
				rc.OnConnectionState(worker.ConnectionState{Connected: true})
				<-ctx.Done()
				return nil
			}
			inst, err := startForTest(ctx, cfg, d.deps)
			require.NoError(t, err)
			select {
			case rc := <-got:
				assert.Equal(t, tc.refuse, rc.RefuseWorkerCalls)
			case <-time.After(soloTestTimeout):
				t.Fatal("no worker")
			}
			require.NoError(t, inst.Stop())
		})
	}
}
