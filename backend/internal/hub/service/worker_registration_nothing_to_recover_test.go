package service_test

import (
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// A Worker deletes the private keys of its attempt when a refusal carries
// channelwire.NothingToRecoverHeader. The Hub must therefore set it on each
// refusal that proves that it holds nothing for the attempt, and on no other
// answer. A refusal without it, for an attempt that the Hub registered, is the
// case that loses a Worker for good.
func TestRegistrationRefusalsStateWhetherTheHubHoldsTheAttempt(t *testing.T) {
	t.Parallel()
	type call func(t *testing.T, env *regKeyEnv, key string, attempt registerAttempt) (*connect.CallInfo, error)
	register := func(t *testing.T, env *regKeyEnv, key string, attempt registerAttempt) (*connect.CallInfo, error) {
		t.Helper()
		ctx, info := connect.NewClientContext(t.Context())
		info.RequestHeader().Set("Authorization", "Bearer "+key)
		_, err := env.connectorClient.Register(ctx, &leapmuxv1.RegisterRequest{Keys: attempt.keys, AttemptId: attempt.attemptID})
		return info, err
	}
	challenge := func(t *testing.T, env *regKeyEnv, key string, attempt registerAttempt) (*connect.CallInfo, error) {
		t.Helper()
		ctx, info := connect.NewClientContext(t.Context())
		info.RequestHeader().Set("Authorization", "Bearer "+key)
		_, err := env.connectorClient.GetRegistrationChallenge(ctx, &leapmuxv1.GetRegistrationChallengeRequest{AttemptId: attempt.attemptID})
		return info, err
	}
	recoverWith := func(t *testing.T, env *regKeyEnv, key string, attempt registerAttempt) (*connect.CallInfo, error) {
		t.Helper()
		ctx, info := connect.NewClientContext(t.Context())
		info.RequestHeader().Set("Authorization", "Bearer "+key)
		_, err := env.connectorClient.RecoverRegistration(ctx, &leapmuxv1.RecoverRegistrationRequest{
			AttemptId: attempt.attemptID, ChallengeId: attempt.attemptID, Signature: []byte("no signature"),
		})
		return info, err
	}
	commit := func(t *testing.T, env *regKeyEnv, key string, attempt registerAttempt) {
		t.Helper()
		_, err := register(t, env, key, attempt)
		require.NoError(t, err)
	}

	for name, tc := range map[string]struct {
		prepare func(t *testing.T, env *regKeyEnv, key string, attempt registerAttempt) (string, registerAttempt)
		call    call
		code    connect.Code
		marked  bool
	}{
		"Register: an unknown key": {
			prepare: func(_ *testing.T, _ *regKeyEnv, _ string, attempt registerAttempt) (string, registerAttempt) {
				return "not-a-key", attempt
			},
			call: register, code: connect.CodeUnauthenticated, marked: true,
		},
		"Register: a key that another attempt used": {
			prepare: func(t *testing.T, env *regKeyEnv, key string, attempt registerAttempt) (string, registerAttempt) {
				commit(t, env, key, attempt)
				return key, newRegisterAttempt(t)
			},
			call: register, code: connect.CodeUnauthenticated, marked: true,
		},
		"Register: a full account": {
			prepare: func(t *testing.T, env *regKeyEnv, key string, attempt registerAttempt) (string, registerAttempt) {
				commit(t, env, createRegistrationKey(t, env), newRegisterAttempt(t))
				return key, attempt
			},
			call: register, code: connect.CodeResourceExhausted, marked: true,
		},
		"Register: a committed attempt": {
			prepare: func(t *testing.T, env *regKeyEnv, key string, attempt registerAttempt) (string, registerAttempt) {
				commit(t, env, key, attempt)
				return key, attempt
			},
			call: register, code: connect.CodeAlreadyExists,
		},
		"Register: a committed attempt with other keys": {
			prepare: func(t *testing.T, env *regKeyEnv, key string, attempt registerAttempt) (string, registerAttempt) {
				commit(t, env, key, attempt)
				other := newRegisterAttempt(t)
				other.attemptID = attempt.attemptID
				return key, other
			},
			call: register, code: connect.CodeUnauthenticated,
		},
		"GetRegistrationChallenge: an unknown attempt": {
			call: challenge, code: connect.CodeUnauthenticated, marked: true,
		},
		"GetRegistrationChallenge: a committed attempt with another key": {
			prepare: func(t *testing.T, env *regKeyEnv, key string, attempt registerAttempt) (string, registerAttempt) {
				commit(t, env, key, attempt)
				return "another-key", attempt
			},
			call: challenge, code: connect.CodeUnauthenticated,
		},
		"GetRegistrationChallenge: a removed Worker": {
			prepare: func(t *testing.T, env *regKeyEnv, key string, attempt registerAttempt) (string, registerAttempt) {
				commit(t, env, key, attempt)
				worker, err := env.store.Workers().GetByRegistrationAttemptID(t.Context(), attempt.attemptID)
				require.NoError(t, err)
				require.NoError(t, env.store.Workers().MarkDeleted(t.Context(), worker.ID))
				return key, attempt
			},
			call: challenge, code: connect.CodeFailedPrecondition, marked: true,
		},
		"RecoverRegistration: an unknown attempt": {
			call: recoverWith, code: connect.CodeUnauthenticated, marked: true,
		},
		"RecoverRegistration: a stale challenge of a committed attempt": {
			prepare: func(t *testing.T, env *regKeyEnv, key string, attempt registerAttempt) (string, registerAttempt) {
				commit(t, env, key, attempt)
				return key, attempt
			},
			call: recoverWith, code: connect.CodeAborted,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := newRegKeyEnv(t, testConfig(), maxWorkersPerUser(1), regKeyEnvOptions{})
			key, attempt := createRegistrationKey(t, env), newRegisterAttempt(t)
			if tc.prepare != nil {
				key, attempt = tc.prepare(t, env, key, attempt)
			}
			info, err := tc.call(t, env, key, attempt)
			require.Error(t, err)
			assert.Equal(t, tc.code, connect.CodeOf(err), err)
			assert.Equal(t, tc.marked, info.ResponseHeader().Get(channelwire.NothingToRecoverHeader) != "", err)
		})
	}
}

func createRegistrationKey(t *testing.T, env *regKeyEnv) string {
	t.Helper()
	key := id.Generate()
	require.NoError(t, env.store.RegistrationKeys().Create(t.Context(), store.CreateRegistrationKeyParams{
		KeyHash: hubtestutil.TestSecretHasher().Hash(key), ID: id.Generate(),
		CreatedBy: userid.MustNew(env.adminID(t)), ExpiresAt: time.Now().Add(time.Hour),
	}))
	return key
}
