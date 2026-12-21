//go:build windows

package servicelaunch

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/lifecycle"
)

func TestPreparedNativeOperation(t *testing.T) {
	t.Parallel()
	for _, op := range []nativeOperation{nativePreparedInstallTask, nativePreparedInstallService, nativeGrantBatchRight, nativeGrantServiceRight} {
		t.Run(string(op), func(t *testing.T) {
			t.Parallel()
			startup := lifecycle.StartupLogin
			if op == nativePreparedInstallService || op == nativeGrantServiceRight {
				startup = lifecycle.StartupBoot
			}
			spec := windowsSpec(t, startup)
			req := nativeOperationRequest{Operation: op, Spec: spec}
			if op.install() {
				req.Password = []byte("private")
			}
			require.NoError(t, validateNativeOperation(req, spec.AccountID))
			require.Error(t, validateNativeOperation(req, "other"))
			if startup == lifecycle.StartupBoot {
				req.Spec.Startup = lifecycle.StartupLogin
			} else {
				req.Spec.Startup = lifecycle.StartupBoot
			}
			require.Error(t, validateNativeOperation(req, spec.AccountID))
			req.Spec = spec
			if op.install() {
				req.Password = nil
			} else {
				req.Password = []byte("private")
			}
			require.Error(t, validateNativeOperation(req, spec.AccountID))
			require.False(t, sameWindowsExecutable(spec.ConfigFile))
		})
	}
	_, err := nativeParentAccount(uint32(os.Getpid()), 1)
	require.Error(t, err)
	for _, input := range []string{"", "{", "{\"commit\":1}\n", "{\"commit\":true}\n{\"commit\":true}\n", "{\"unexpected\":true}\n", strings.Repeat(" ", 65536) + "{}\n"} {
		var decision nativeDecision
		require.Error(t, readNativeMessage(bufio.NewReaderSize(strings.NewReader(input), 65536), &decision))
	}
	for _, cancelled := range []bool{true, false} {
		client, helper := net.Pipe()
		p := &preparedNativeOperation{connection: client, reader: bufio.NewReader(client)}
		result := make(chan error, 1)
		go func() {
			defer func() { _ = helper.Close() }()
			var request nativeOperationRequest
			if err := json.NewDecoder(helper).Decode(&request); err != nil {
				result <- err
				return
			}
			if cancelled {
				result <- nil
				return
			}
			if err := json.NewEncoder(helper).Encode(nativeOperationReply{}); err != nil {
				result <- err
				return
			}
			var decision nativeDecision
			err := json.NewDecoder(helper).Decode(&decision)
			assert.False(t, decision.Commit)
			result <- err
		}()
		err := p.exchange(t.Context(), nativeOperationRequest{Operation: nativeRemoveTask})
		if cancelled {
			require.Error(t, err)
			_ = p.Close()
		} else {
			require.NoError(t, err)
			require.NoError(t, p.Close())
		}
		require.NoError(t, <-result)
	}
	var mutations int
	op := &preparedNativeOperation{local: func(context.Context) error { mutations++; return nil }}
	require.NoError(t, op.Commit(t.Context()))
	require.Error(t, op.Commit(t.Context()))
	require.NoError(t, op.Close())
	assert.Equal(t, 1, mutations)
}
