package hub

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/hubtransport"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/util/atomicfile"
)

type stubDurableStore struct {
	*workerconfig.Config
	onLoadState     func() (*workerconfig.State, error)
	onSaveState     func(*workerconfig.State) error
	onLoadPending   func() (*workerconfig.PendingRegistration, error)
	onSavePending   func(*workerconfig.PendingRegistration) error
	onRemovePending func() error
}

func (s *stubDurableStore) LoadState() (*workerconfig.State, error) {
	if s.onLoadState != nil {
		return s.onLoadState()
	}
	return s.Config.LoadState()
}

func (s *stubDurableStore) SaveState(st *workerconfig.State) error {
	if s.onSaveState != nil {
		return s.onSaveState(st)
	}
	return s.Config.SaveState(st)
}

func (s *stubDurableStore) LoadPendingRegistration() (*workerconfig.PendingRegistration, error) {
	if s.onLoadPending != nil {
		return s.onLoadPending()
	}
	return s.Config.LoadPendingRegistration()
}

func (s *stubDurableStore) SavePendingRegistration(p *workerconfig.PendingRegistration) error {
	if s.onSavePending != nil {
		return s.onSavePending(p)
	}
	return s.Config.SavePendingRegistration(p)
}

func (s *stubDurableStore) RemovePendingRegistration() error {
	if s.onRemovePending != nil {
		return s.onRemovePending()
	}
	return s.Config.RemovePendingRegistration()
}

func seedCompleteState(t *testing.T, cfg *workerconfig.Config, hubURL, workerID, authToken string) *workerconfig.State {
	t.Helper()
	st := &workerconfig.State{
		HubURL:    hubURL,
		WorkerID:  workerID,
		AuthToken: authToken,
	}
	_, err := st.GenerateKeypair()
	require.NoError(t, err)
	require.NoError(t, cfg.SaveState(st))
	return st
}

func seedPendingRecord(t *testing.T, cfg *workerconfig.Config, attemptID, hubURL, regKey string, material *workerconfig.KeyMaterial) *workerconfig.PendingRegistration {
	t.Helper()
	pending := &workerconfig.PendingRegistration{
		AttemptID: attemptID,
		HubURL:    hubURL,
		RegKey:    regKey,
	}
	if material != nil {
		pending.KeyMaterial = *material
	} else {
		_, err := pending.GenerateKeypair()
		require.NoError(t, err)
	}
	require.NoError(t, cfg.SavePendingRegistration(pending))
	return pending
}

func TestIsReplaceablePendingRefusal(t *testing.T) {
	t.Parallel()

	assert.False(t, IsReplaceablePendingRefusal(nil))
	assert.False(t, IsReplaceablePendingRefusal(errors.New("transient")))
	assert.False(t, IsReplaceablePendingRefusal(ErrRegistrationRefused))
	assert.False(t, IsReplaceablePendingRefusal(connect.NewError(connect.CodeUnauthenticated, "not wrapped")))
	assert.False(t, IsReplaceablePendingRefusal(fmt.Errorf("%w: %w", ErrRegistrationRefused, connect.NewError(connect.CodeResourceExhausted, "limit"))))
	assert.False(t, IsReplaceablePendingRefusal(fmt.Errorf("%w: %w", ErrRegistrationRefused, connect.NewError(connect.CodePermissionDenied, "denied"))))
	assert.True(t, IsReplaceablePendingRefusal(fmt.Errorf("%w: %w", ErrRegistrationRefused, connect.NewError(connect.CodeUnauthenticated, "expired"))))
	assert.True(t, IsReplaceablePendingRefusal(fmt.Errorf("%w: %w", ErrRegistrationRefused, connect.NewError(connect.CodeFailedPrecondition, "deleted"))))
}

func TestEnsureDurableRegistration_ExistingStateReuse(t *testing.T) {
	t.Parallel()

	t.Run("reuses canonical-matching state, removes leftover pending, and skips AcquireKey", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		seedCompleteState(t, cfg, "https://hub.example.test", "wrk-1", "tok-1")
		seedPendingRecord(t, cfg, "0123456789abcdef0123456789abcdef", "https://hub.example.test", "stale-key", nil)

		res, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:               cfg,
			TargetHubURL:         "HTTPS://HUB.EXAMPLE.TEST:443/",
			RequireUsableKeypair: true,
			AcquireKey: func(context.Context) (string, error) {
				t.Fatal("AcquireKey must not be called when reusing existing state")
				return "", nil
			},
			Register: func(context.Context, *hubtransport.Endpoint, RegistrationOptions) (*RegistrationResult, error) {
				t.Fatal("Register must not be called when reusing existing state")
				return nil, nil
			},
		})
		require.NoError(t, err)
		assert.Equal(t, DurableOutcomeReusedState, res.Outcome)
		assert.True(t, res.UnusedSuppliedKey)
		assert.Equal(t, "wrk-1", res.State.WorkerID)
		assert.NotNil(t, res.CompositeKey)
		assert.NoFileExists(t, cfg.PendingPath())
	})

	t.Run("allows state without keypair when RequireUsableKeypair is false", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		require.NoError(t, cfg.SaveState(&workerconfig.State{
			HubURL:    "https://hub.example.test",
			WorkerID:  "wrk-nokey",
			AuthToken: "tok-nokey",
		}))

		res, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:       cfg,
			TargetHubURL: "https://hub.example.test",
		})
		require.NoError(t, err)
		assert.Equal(t, DurableOutcomeReusedState, res.Outcome)
		assert.True(t, res.UnusedSuppliedKey)
		assert.Equal(t, "wrk-nokey", res.State.WorkerID)
		assert.Nil(t, res.CompositeKey)
	})

	t.Run("RejectIncompleteState preserves files and makes zero network calls", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		require.NoError(t, atomicfile.WriteFileDurable(cfg.StatePath(), []byte(`{"hub_url":"https://hub.example.test"}`), 0o600))
		require.NoError(t, os.MkdirAll(filepath.Dir(cfg.PendingPath()), 0o700))
		require.NoError(t, atomicfile.WriteFileDurable(cfg.PendingPath(), []byte(`{malformed`), 0o600))

		_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:                cfg,
			TargetHubURL:          "https://hub.example.test",
			RejectIncompleteState: true,
			Register: func(context.Context, *hubtransport.Endpoint, RegistrationOptions) (*RegistrationResult, error) {
				t.Fatal("Register must not be called for incomplete saved state")
				return nil, nil
			},
		})
		require.ErrorIs(t, err, ErrIncompleteSavedState)
		assert.FileExists(t, cfg.StatePath())
		assert.FileExists(t, cfg.PendingPath())
	})

	t.Run("VerifyPendingAgreesWithState finishes interrupted cleanup with SaveState re-flush", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name            string
			withPending     bool
			withTempCopy    bool
			wantOutcome     DurableRegistrationOutcome
			wantSaveFlushes int
		}{
			{
				name:            "clean state with no pending material",
				wantOutcome:     DurableOutcomeReusedState,
				wantSaveFlushes: 0,
			},
			{
				name:            "agreeing pending file triggers re-flush and finishes cleanup",
				withPending:     true,
				wantOutcome:     DurableOutcomeFinishedCleanup,
				wantSaveFlushes: 1,
			},
			{
				name:            "orphaned temp copy alone triggers re-flush and finishes cleanup",
				withTempCopy:    true,
				wantOutcome:     DurableOutcomeFinishedCleanup,
				wantSaveFlushes: 1,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				cfg := &workerconfig.Config{DataDir: t.TempDir()}
				st := seedCompleteState(t, cfg, "https://hub.example.test", "wrk-1", "tok-1")
				if tc.withPending {
					seedPendingRecord(t, cfg, "0123456789abcdef0123456789abcdef", "https://HUB.EXAMPLE.TEST:443/", "k1", &st.KeyMaterial)
				}
				tempCopy := cfg.PendingPath() + ".tmp-interrupted"
				if tc.withTempCopy {
					require.NoError(t, os.MkdirAll(filepath.Dir(tempCopy), 0o700))
					require.NoError(t, os.WriteFile(tempCopy, []byte("partial"), 0o600))
				}

				var saveCalls int
				store := &stubDurableStore{
					Config: cfg,
					onSaveState: func(saved *workerconfig.State) error {
						saveCalls++
						return cfg.SaveState(saved)
					},
				}

				res, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
					Config:                       cfg,
					Store:                        store,
					TargetHubURL:                 "https://hub.example.test",
					VerifyPendingAgreesWithState: true,
					StrictPendingCleanup:         true,
				})
				require.NoError(t, err)
				assert.Equal(t, tc.wantOutcome, res.Outcome)
				assert.True(t, res.UnusedSuppliedKey)
				assert.Equal(t, tc.wantSaveFlushes, saveCalls)
				assert.NoFileExists(t, cfg.PendingPath())
				assert.NoFileExists(t, tempCopy)
			})
		}
	})

	t.Run("VerifyPendingAgreesWithState preserves pending on disagreement, malformed JSON, or SaveState re-flush error", func(t *testing.T) {
		t.Parallel()

		t.Run("mismatched Hub URL", func(t *testing.T) {
			t.Parallel()
			cfg := &workerconfig.Config{DataDir: t.TempDir()}
			st := seedCompleteState(t, cfg, "https://hub-a.example.test", "wrk-1", "tok-1")
			seedPendingRecord(t, cfg, "0123456789abcdef0123456789abcdef", "https://hub-b.example.test", "k1", &st.KeyMaterial)

			_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
				Config:                       cfg,
				TargetHubURL:                 "https://hub-a.example.test",
				VerifyPendingAgreesWithState: true,
			})
			require.ErrorContains(t, err, "identifies hub")
			assert.FileExists(t, cfg.PendingPath())
		})

		t.Run("mismatched keys", func(t *testing.T) {
			t.Parallel()
			cfg := &workerconfig.Config{DataDir: t.TempDir()}
			seedCompleteState(t, cfg, "https://hub.example.test", "wrk-1", "tok-1")
			seedPendingRecord(t, cfg, "0123456789abcdef0123456789abcdef", "https://hub.example.test", "k1", nil)

			_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
				Config:                       cfg,
				TargetHubURL:                 "https://hub.example.test",
				VerifyPendingAgreesWithState: true,
			})
			require.ErrorContains(t, err, "keys differ")
			assert.FileExists(t, cfg.PendingPath())
		})

		t.Run("malformed pending JSON", func(t *testing.T) {
			t.Parallel()
			cfg := &workerconfig.Config{DataDir: t.TempDir()}
			seedCompleteState(t, cfg, "https://hub.example.test", "wrk-1", "tok-1")
			require.NoError(t, os.MkdirAll(filepath.Dir(cfg.PendingPath()), 0o700))
			require.NoError(t, atomicfile.WriteFileDurable(cfg.PendingPath(), []byte("{broken"), 0o600))

			_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
				Config:                       cfg,
				TargetHubURL:                 "https://hub.example.test",
				VerifyPendingAgreesWithState: true,
			})
			require.ErrorContains(t, err, "parse the pending registration")
			assert.FileExists(t, cfg.PendingPath())
		})

		t.Run("re-flush SaveState error preserves pending", func(t *testing.T) {
			t.Parallel()
			cfg := &workerconfig.Config{DataDir: t.TempDir()}
			st := seedCompleteState(t, cfg, "https://hub.example.test", "wrk-1", "tok-1")
			seedPendingRecord(t, cfg, "0123456789abcdef0123456789abcdef", "https://hub.example.test", "k1", &st.KeyMaterial)
			flushErr := errors.New("fsync failed")

			_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
				Config: cfg,
				Store: &stubDurableStore{
					Config:      cfg,
					onSaveState: func(*workerconfig.State) error { return flushErr },
				},
				TargetHubURL:                 "https://hub.example.test",
				VerifyPendingAgreesWithState: true,
			})
			require.ErrorIs(t, err, flushErr)
			assert.FileExists(t, cfg.PendingPath())
		})
	})
}

func TestEnsureDurableRegistration_ExistingStateHubMismatch(t *testing.T) {
	t.Parallel()

	t.Run("default rejects Hub URL mismatch", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		seedCompleteState(t, cfg, "https://old-hub.example", "wrk-old", "tok-old")

		_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:       cfg,
			TargetHubURL: "https://new-hub.example",
		})
		require.ErrorContains(t, err, "belongs to Hub")
	})

	t.Run("ExistingStateMismatchUpdateURL rewrites HubURL and reuses state", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		seedCompleteState(t, cfg, "unix:/tmp/old-bridge.sock", "wrk-remote", "tok-remote")

		res, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:       cfg,
			TargetHubURL: "https://direct-hub.example",
			OnExistingStateHubMismatch: func(existing *workerconfig.State) (ExistingStateMismatchAction, error) {
				assert.Equal(t, "unix:/tmp/old-bridge.sock", existing.HubURL)
				return ExistingStateMismatchUpdateURL, nil
			},
		})
		require.NoError(t, err)
		assert.Equal(t, DurableOutcomeReusedState, res.Outcome)
		assert.True(t, res.UnusedSuppliedKey)
		assert.Equal(t, "https://direct-hub.example", res.State.HubURL)

		reloaded, loadErr := cfg.LoadState()
		require.NoError(t, loadErr)
		assert.Equal(t, "https://direct-hub.example", reloaded.HubURL)
		assert.Equal(t, "wrk-remote", reloaded.WorkerID)
	})

	t.Run("ExistingStateMismatchReuse keeps original HubURL unchanged", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		seedCompleteState(t, cfg, "https://old-hub.example", "wrk-keep", "tok-keep")

		res, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:       cfg,
			TargetHubURL: "https://other-hub.example",
			OnExistingStateHubMismatch: func(*workerconfig.State) (ExistingStateMismatchAction, error) {
				return ExistingStateMismatchReuse, nil
			},
		})
		require.NoError(t, err)
		assert.Equal(t, DurableOutcomeReusedState, res.Outcome)
		assert.Equal(t, "https://old-hub.example", res.State.HubURL)
	})

	t.Run("ExistingStateMismatchReplace registers fresh for target Hub", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		seedCompleteState(t, cfg, "https://old-hub.example", "wrk-old", "tok-old")

		res, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:       cfg,
			TargetHubURL: "https://new-hub.example",
			OnExistingStateHubMismatch: func(*workerconfig.State) (ExistingStateMismatchAction, error) {
				return ExistingStateMismatchReplace, nil
			},
			AcquireKey: func(context.Context) (string, error) {
				return "fresh-replace-key", nil
			},
			Register: func(_ context.Context, _ *hubtransport.Endpoint, opts RegistrationOptions) (*RegistrationResult, error) {
				assert.Equal(t, "fresh-replace-key", opts.RegistrationKey)
				return &RegistrationResult{WorkerID: "wrk-new", AuthToken: "tok-new"}, nil
			},
		})
		require.NoError(t, err)
		assert.Equal(t, DurableOutcomeRegistered, res.Outcome)
		assert.False(t, res.UnusedSuppliedKey)
		assert.Equal(t, "wrk-new", res.State.WorkerID)
		assert.Equal(t, "https://new-hub.example", res.State.HubURL)
		assert.NoFileExists(t, cfg.PendingPath())
	})
}

func TestEnsureDurableRegistration_PendingRecovery(t *testing.T) {
	t.Parallel()

	t.Run("recovers pending record without calling AcquireKey and marks supplied key unused", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		pending := seedPendingRecord(t, cfg, "abcdef0123456789abcdef0123456789", "https://HUB.EXAMPLE:443/", "pending-k1", nil)

		res, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:               cfg,
			TargetHubURL:         "https://hub.example",
			RegistrationDeadline: 42 * time.Second,
			AcquireKey: func(context.Context) (string, error) {
				t.Fatal("AcquireKey must not be called when pending recovery succeeds")
				return "", nil
			},
			Register: func(_ context.Context, _ *hubtransport.Endpoint, opts RegistrationOptions) (*RegistrationResult, error) {
				assert.Equal(t, pending.AttemptID, opts.AttemptID)
				assert.Equal(t, "pending-k1", opts.RegistrationKey)
				assert.Equal(t, 42*time.Second, opts.Deadline)
				assert.NotNil(t, opts.Keys)
				assert.NotNil(t, opts.Signer)
				return &RegistrationResult{WorkerID: "wrk-rec", AuthToken: "tok-rec"}, nil
			},
		})
		require.NoError(t, err)
		assert.Equal(t, DurableOutcomeRecoveredPending, res.Outcome)
		assert.True(t, res.UnusedSuppliedKey)
		assert.Equal(t, "wrk-rec", res.State.WorkerID)
		assert.Equal(t, "https://hub.example", res.State.HubURL)
		assert.Equal(t, pending.KeyMaterial, res.State.KeyMaterial)
		assert.NotNil(t, res.CompositeKey)
		assert.NoFileExists(t, cfg.PendingPath())
	})

	t.Run("transient error retains pending and does not call OnRefusedKey", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		seedPendingRecord(t, cfg, "abcdef0123456789abcdef0123456789", "https://hub.example", "pending-k1", nil)
		netErr := errors.New("connection reset by peer")

		_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:       cfg,
			TargetHubURL: "https://hub.example",
			OnRefusedKey: func(context.Context, string, error) {
				t.Fatal("OnRefusedKey must not run on transient error")
			},
			Register: func(context.Context, *hubtransport.Endpoint, RegistrationOptions) (*RegistrationResult, error) {
				return nil, netErr
			},
		})
		require.ErrorIs(t, err, netErr)
		loaded, loadErr := cfg.LoadPendingRegistration()
		require.NoError(t, loadErr)
		require.NotNil(t, loaded)
		assert.Equal(t, "pending-k1", loaded.RegKey)
	})

	for _, code := range []connect.Code{connect.CodeUnauthenticated, connect.CodeFailedPrecondition} {
		t.Run("replaceable refusal "+code.String()+" removes pending, notifies OnRefusedKey, and registers fresh", func(t *testing.T) {
			t.Parallel()
			cfg := &workerconfig.Config{DataDir: t.TempDir()}
			seedPendingRecord(t, cfg, "abcdef0123456789abcdef0123456789", "https://hub.example", "expired-k1", nil)

			var refusedKeys []string
			var mintCalls int
			res, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
				Config:       cfg,
				TargetHubURL: "https://hub.example",
				AcquireKey: func(context.Context) (string, error) {
					mintCalls++
					return "fresh-k2", nil
				},
				OnRefusedKey: func(_ context.Context, key string, err error) {
					require.ErrorIs(t, err, ErrRegistrationRefused)
					refusedKeys = append(refusedKeys, key)
				},
				Register: func(_ context.Context, _ *hubtransport.Endpoint, opts RegistrationOptions) (*RegistrationResult, error) {
					if opts.RegistrationKey == "expired-k1" {
						return nil, fmt.Errorf("%w: %w", ErrRegistrationRefused, connect.NewError(code, "refused"))
					}
					assert.Equal(t, "fresh-k2", opts.RegistrationKey)
					return &RegistrationResult{WorkerID: "wrk-fresh", AuthToken: "tok-fresh"}, nil
				},
			})
			require.NoError(t, err)
			assert.Equal(t, DurableOutcomeRegistered, res.Outcome)
			assert.False(t, res.UnusedSuppliedKey)
			assert.Equal(t, "wrk-fresh", res.State.WorkerID)
			assert.Equal(t, 1, mintCalls)
			assert.Equal(t, []string{"expired-k1"}, refusedKeys)
			assert.NoFileExists(t, cfg.PendingPath())
		})
	}

	t.Run("CodeResourceExhausted removes pending and notifies OnRefusedKey without re-minting under default policy", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		seedPendingRecord(t, cfg, "abcdef0123456789abcdef0123456789", "https://hub.example", "cap-k1", nil)

		var refusedKeys []string
		_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:       cfg,
			TargetHubURL: "https://hub.example",
			AcquireKey: func(context.Context) (string, error) {
				t.Fatal("AcquireKey must not be called on CodeResourceExhausted")
				return "", nil
			},
			OnRefusedKey: func(_ context.Context, key string, _ error) {
				refusedKeys = append(refusedKeys, key)
			},
			Register: func(context.Context, *hubtransport.Endpoint, RegistrationOptions) (*RegistrationResult, error) {
				return nil, fmt.Errorf("%w: %w", ErrRegistrationRefused, connect.NewError(connect.CodeResourceExhausted, "limit"))
			},
		})
		require.ErrorIs(t, err, ErrRegistrationRefused)
		assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
		assert.Equal(t, []string{"cap-k1"}, refusedKeys)
		assert.NoFileExists(t, cfg.PendingPath())
	})

	t.Run("RemovePendingOnRefusal predicate retains pending on non-matching refusal", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		seedPendingRecord(t, cfg, "abcdef0123456789abcdef0123456789", "https://hub.example", "cap-k1", nil)

		_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:                 cfg,
			TargetHubURL:           "https://hub.example",
			RemovePendingOnRefusal: IsReplaceablePendingRefusal,
			AcquireKey: func(context.Context) (string, error) {
				t.Fatal("AcquireKey must not be called when pending is retained")
				return "", nil
			},
			Register: func(context.Context, *hubtransport.Endpoint, RegistrationOptions) (*RegistrationResult, error) {
				return nil, fmt.Errorf("%w: %w", ErrRegistrationRefused, connect.NewError(connect.CodeResourceExhausted, "limit"))
			},
		})
		require.ErrorIs(t, err, ErrRegistrationRefused)
		assert.FileExists(t, cfg.PendingPath())
	})

	t.Run("a superseded pending record is only recovered, and its keys stay", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		pending := seedPendingRecord(t, cfg, "abcdef0123456789abcdef0123456789", "https://hub.example", "old-k1", nil)

		res, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:            cfg,
			TargetHubURL:      "https://hub.example",
			SupersedesPending: func(p *workerconfig.PendingRegistration) bool { return p.RegKey != "new-k2" },
			AcquireKey: func(context.Context) (string, error) {
				t.Fatal("AcquireKey must not be called when the Hub holds the earlier registration")
				return "", nil
			},
			Register: func(_ context.Context, _ *hubtransport.Endpoint, opts RegistrationOptions) (*RegistrationResult, error) {
				assert.True(t, opts.RecoverOnly)
				assert.Equal(t, "old-k1", opts.RegistrationKey)
				return &RegistrationResult{WorkerID: "wrk-old", AuthToken: "tok-old"}, nil
			},
		})
		require.NoError(t, err)
		assert.Equal(t, DurableOutcomeRecoveredPending, res.Outcome)
		assert.True(t, res.UnusedSuppliedKey)
		assert.Equal(t, pending.KeyMaterial, res.State.KeyMaterial)
	})

	t.Run("a superseded pending record that recovers nothing gives way to the new key", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		seedPendingRecord(t, cfg, "abcdef0123456789abcdef0123456789", "https://hub.example", "old-k1", nil)

		res, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:                  cfg,
			TargetHubURL:            "https://hub.example",
			SupersedesPending:       func(*workerconfig.PendingRegistration) bool { return true },
			ReplacePendingOnRefusal: func(error) bool { return false },
			AcquireKey:              func(context.Context) (string, error) { return "new-k2", nil },
			Register: func(_ context.Context, _ *hubtransport.Endpoint, opts RegistrationOptions) (*RegistrationResult, error) {
				if opts.RegistrationKey == "old-k1" {
					assert.True(t, opts.RecoverOnly)
					return nil, fmt.Errorf("%w: %w", ErrRegistrationRefused, connect.NewError(connect.CodeUnauthenticated, "unknown attempt"))
				}
				assert.False(t, opts.RecoverOnly, "the new attempt registers")
				return &RegistrationResult{WorkerID: "wrk-new", AuthToken: "tok-new"}, nil
			},
		})
		require.NoError(t, err)
		assert.Equal(t, DurableOutcomeRegistered, res.Outcome)
		assert.Equal(t, "wrk-new", res.State.WorkerID)
		assert.NoFileExists(t, cfg.PendingPath())
	})

	t.Run("a superseded pending record stays when the refusal does not remove it", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		seedPendingRecord(t, cfg, "abcdef0123456789abcdef0123456789", "https://hub.example", "old-k1", nil)

		_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:                 cfg,
			TargetHubURL:           "https://hub.example",
			SupersedesPending:      func(*workerconfig.PendingRegistration) bool { return true },
			RemovePendingOnRefusal: func(err error) bool { return errors.Is(err, ErrNothingToRecover) },
			AcquireKey: func(context.Context) (string, error) {
				t.Fatal("AcquireKey must not be called while the Hub can hold the earlier registration")
				return "", nil
			},
			Register: func(context.Context, *hubtransport.Endpoint, RegistrationOptions) (*RegistrationResult, error) {
				return nil, fmt.Errorf("%w: %w", ErrRegistrationRefused, connect.NewError(connect.CodeUnauthenticated, "sign in first"))
			},
		})
		require.ErrorIs(t, err, ErrRegistrationRefused)
		loaded, loadErr := cfg.LoadPendingRegistration()
		require.NoError(t, loadErr)
		require.NotNil(t, loaded)
		assert.Equal(t, "old-k1", loaded.RegKey)
	})

	t.Run("obsolete pending removal failure prevents minting a replacement key", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		seedPendingRecord(t, cfg, "abcdef0123456789abcdef0123456789", "https://hub.example", "old-k1", nil)
		rmFail := errors.New("unlink denied")
		var refusedKeys []string

		_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config: cfg,
			Store: &stubDurableStore{
				Config:          cfg,
				onRemovePending: func() error { return rmFail },
			},
			TargetHubURL: "https://hub.example",
			AcquireKey: func(context.Context) (string, error) {
				t.Fatal("AcquireKey must not be called when obsolete pending cannot be removed")
				return "", nil
			},
			OnRefusedKey: func(_ context.Context, key string, _ error) {
				refusedKeys = append(refusedKeys, key)
			},
			Register: func(context.Context, *hubtransport.Endpoint, RegistrationOptions) (*RegistrationResult, error) {
				return nil, fmt.Errorf("%w: %w", ErrRegistrationRefused, connect.NewError(connect.CodeUnauthenticated, "expired"))
			},
		})
		require.ErrorIs(t, err, ErrPendingCleanupFailed)
		require.ErrorIs(t, err, rmFail)
		assert.Equal(t, []string{"old-k1"}, refusedKeys)
	})

	t.Run("default ValidatePending rejects mismatched Hub URL and preserves pending", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		seedPendingRecord(t, cfg, "abcdef0123456789abcdef0123456789", "https://other-hub.example", "k1", nil)

		_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:       cfg,
			TargetHubURL: "https://hub.example",
			Register: func(context.Context, *hubtransport.Endpoint, RegistrationOptions) (*RegistrationResult, error) {
				t.Fatal("Register must not be called when pending Hub URL mismatches")
				return nil, nil
			},
		})
		require.ErrorContains(t, err, "belongs to Hub")
		assert.FileExists(t, cfg.PendingPath())
	})

	t.Run("custom ValidatePending rejects conflicting key and preserves pending", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		seedPendingRecord(t, cfg, "abcdef0123456789abcdef0123456789", "https://hub.example", "old-k1", nil)
		conflictErr := errors.New("conflicting pending registration")

		_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:       cfg,
			TargetHubURL: "https://hub.example",
			ValidatePending: func(p *workerconfig.PendingRegistration) error {
				if p.RegKey != "new-k2" {
					return conflictErr
				}
				return nil
			},
			Register: func(context.Context, *hubtransport.Endpoint, RegistrationOptions) (*RegistrationResult, error) {
				t.Fatal("Register must not be called when ValidatePending rejects")
				return nil, nil
			},
		})
		require.ErrorIs(t, err, conflictErr)
		assert.FileExists(t, cfg.PendingPath())
	})

	t.Run("custom ValidatePending allows cross-socket recovery", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		seedPendingRecord(t, cfg, "abcdef0123456789abcdef0123456789", "unix:/tmp/old.sock", "bridge-k1", nil)

		res, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:       cfg,
			TargetHubURL: "unix:/tmp/new.sock",
			ValidatePending: func(*workerconfig.PendingRegistration) error {
				return nil
			},
			Register: func(_ context.Context, _ *hubtransport.Endpoint, opts RegistrationOptions) (*RegistrationResult, error) {
				assert.Equal(t, "bridge-k1", opts.RegistrationKey)
				return &RegistrationResult{WorkerID: "wrk-bridge", AuthToken: "tok-bridge"}, nil
			},
		})
		require.NoError(t, err)
		assert.Equal(t, DurableOutcomeRecoveredPending, res.Outcome)
		assert.True(t, res.UnusedSuppliedKey)
		assert.Equal(t, "unix:/tmp/new.sock", res.State.HubURL)
	})
}

func TestEnsureDurableRegistration_FreshRegistration(t *testing.T) {
	t.Parallel()

	t.Run("publishes pending before network, saves state, cleans pending, marks supplied key used", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}

		res, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:               cfg,
			TargetHubURL:         "https://hub.example",
			RegistrationDeadline: 15 * time.Second,
			AcquireKey: func(context.Context) (string, error) {
				return "  fresh-key-1  ", nil
			},
			Register: func(_ context.Context, _ *hubtransport.Endpoint, opts RegistrationOptions) (*RegistrationResult, error) {
				assert.Equal(t, "fresh-key-1", opts.RegistrationKey)
				assert.Equal(t, 15*time.Second, opts.Deadline)
				// Pending record must already exist on disk before any network call.
				pendingOnDisk, loadErr := cfg.LoadPendingRegistration()
				require.NoError(t, loadErr)
				require.NotNil(t, pendingOnDisk)
				assert.Equal(t, opts.AttemptID, pendingOnDisk.AttemptID)
				assert.Equal(t, "fresh-key-1", pendingOnDisk.RegKey)
				return &RegistrationResult{WorkerID: "wrk-1", AuthToken: "tok-1"}, nil
			},
		})
		require.NoError(t, err)
		assert.Equal(t, DurableOutcomeRegistered, res.Outcome)
		assert.False(t, res.UnusedSuppliedKey)
		assert.Equal(t, "wrk-1", res.State.WorkerID)
		assert.Equal(t, "tok-1", res.State.AuthToken)
		assert.NotNil(t, res.CompositeKey)
		assert.FileExists(t, cfg.StatePath())
		assert.NoFileExists(t, cfg.PendingPath())
	})

	t.Run("SavePendingRegistration failure sends no network call and notifies OnRefusedKey", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		diskErr := errors.New("disk full")
		var abandoned []string

		_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config: cfg,
			Store: &stubDurableStore{
				Config:        cfg,
				onSavePending: func(*workerconfig.PendingRegistration) error { return diskErr },
			},
			TargetHubURL: "https://hub.example",
			AcquireKey: func(context.Context) (string, error) {
				return "unsaved-key", nil
			},
			OnRefusedKey: func(_ context.Context, key string, cause error) {
				require.ErrorIs(t, cause, diskErr)
				abandoned = append(abandoned, key)
			},
			Register: func(context.Context, *hubtransport.Endpoint, RegistrationOptions) (*RegistrationResult, error) {
				t.Fatal("Register must not be called if pending publication fails")
				return nil, nil
			},
		})
		require.ErrorIs(t, err, diskErr)
		assert.Equal(t, []string{"unsaved-key"}, abandoned)
		assert.NoFileExists(t, cfg.PendingPath())
		assert.NoFileExists(t, cfg.StatePath())
	})

	t.Run("refusal removes pending by default and notifies OnRefusedKey", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		var refused []string

		_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:       cfg,
			TargetHubURL: "https://hub.example",
			AcquireKey:   func(context.Context) (string, error) { return "bad-key", nil },
			OnRefusedKey: func(_ context.Context, key string, _ error) { refused = append(refused, key) },
			Register: func(context.Context, *hubtransport.Endpoint, RegistrationOptions) (*RegistrationResult, error) {
				return nil, fmt.Errorf("%w: %w", ErrRegistrationRefused, connect.NewError(connect.CodeUnauthenticated, "invalid key"))
			},
		})
		require.ErrorIs(t, err, ErrRegistrationRefused)
		assert.Equal(t, []string{"bad-key"}, refused)
		assert.NoFileExists(t, cfg.PendingPath())
	})

	t.Run("RemovePendingOnRefusal decides whether a fresh refusal keeps pending", func(t *testing.T) {
		t.Parallel()
		for name, tc := range map[string]struct {
			refusal error
			keeps   bool
		}{
			"the Hub holds nothing":        {nothingToRecoverError{refusal: connect.NewError(connect.CodeUnauthenticated, "invalid key")}, false},
			"the refusal leaves this open": {connect.NewError(connect.CodeUnauthenticated, "sign in first"), true},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				cfg := &workerconfig.Config{DataDir: t.TempDir()}

				_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
					Config:                 cfg,
					TargetHubURL:           "https://hub.example",
					RemovePendingOnRefusal: func(err error) bool { return errors.Is(err, ErrNothingToRecover) },
					AcquireKey:             func(context.Context) (string, error) { return "cli-bad-key", nil },
					Register: func(context.Context, *hubtransport.Endpoint, RegistrationOptions) (*RegistrationResult, error) {
						return nil, fmt.Errorf("%w: %w", ErrRegistrationRefused, tc.refusal)
					},
				})
				require.ErrorIs(t, err, ErrRegistrationRefused)
				if tc.keeps {
					assert.FileExists(t, cfg.PendingPath())
				} else {
					assert.NoFileExists(t, cfg.PendingPath())
				}
			})
		}
	})

	t.Run("transient error retains pending and does not notify OnRefusedKey", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		netErr := errors.New("dial timeout")

		_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config:       cfg,
			TargetHubURL: "https://hub.example",
			AcquireKey:   func(context.Context) (string, error) { return "transient-key", nil },
			OnRefusedKey: func(context.Context, string, error) {
				t.Fatal("OnRefusedKey must not run on transient error")
			},
			Register: func(context.Context, *hubtransport.Endpoint, RegistrationOptions) (*RegistrationResult, error) {
				return nil, netErr
			},
		})
		require.ErrorIs(t, err, netErr)
		loaded, loadErr := cfg.LoadPendingRegistration()
		require.NoError(t, loadErr)
		require.NotNil(t, loaded)
		assert.Equal(t, "transient-key", loaded.RegKey)
	})

	t.Run("SaveState failure retains pending for recovery", func(t *testing.T) {
		t.Parallel()
		cfg := &workerconfig.Config{DataDir: t.TempDir()}
		saveErr := errors.New("save state failed")

		_, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
			Config: cfg,
			Store: &stubDurableStore{
				Config:      cfg,
				onSaveState: func(*workerconfig.State) error { return saveErr },
			},
			TargetHubURL: "https://hub.example",
			AcquireKey:   func(context.Context) (string, error) { return "committed-key", nil },
			Register: func(context.Context, *hubtransport.Endpoint, RegistrationOptions) (*RegistrationResult, error) {
				return &RegistrationResult{WorkerID: "wrk-1", AuthToken: "tok-1"}, nil
			},
		})
		require.ErrorIs(t, err, saveErr)
		assert.FileExists(t, cfg.PendingPath())
		assert.NoFileExists(t, cfg.StatePath())
	})

	t.Run("StrictPendingCleanup controls post-save pending removal error", func(t *testing.T) {
		t.Parallel()

		rmErr := errors.New("cannot remove pending")
		for _, strict := range []bool{false, true} {
			t.Run(fmt.Sprintf("strict=%v", strict), func(t *testing.T) {
				t.Parallel()
				cfg := &workerconfig.Config{DataDir: t.TempDir()}

				res, err := EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
					Config: cfg,
					Store: &stubDurableStore{
						Config:          cfg,
						onRemovePending: func() error { return rmErr },
					},
					TargetHubURL:         "https://hub.example",
					StrictPendingCleanup: strict,
					AcquireKey:           func(context.Context) (string, error) { return "k1", nil },
					Register: func(context.Context, *hubtransport.Endpoint, RegistrationOptions) (*RegistrationResult, error) {
						return &RegistrationResult{WorkerID: "wrk-1", AuthToken: "tok-1"}, nil
					},
				})
				if strict {
					require.ErrorIs(t, err, ErrPendingCleanupFailed)
					require.ErrorIs(t, err, rmErr)
					assert.Nil(t, res)
				} else {
					require.NoError(t, err)
					assert.Equal(t, DurableOutcomeRegistered, res.Outcome)
				}
				assert.FileExists(t, cfg.StatePath())
			})
		}
	})
}

func TestEnsureDurableRegistration_InputValidation(t *testing.T) {
	t.Parallel()

	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := EnsureDurableRegistration(canceledCtx, DurableRegistrationOptions{
		Config:       &workerconfig.Config{DataDir: t.TempDir()},
		TargetHubURL: "https://hub.example",
	})
	require.ErrorIs(t, err, context.Canceled)

	_, err = EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
		TargetHubURL: "https://hub.example",
	})
	require.ErrorContains(t, err, "worker config")

	_, err = EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
		Config: &workerconfig.Config{DataDir: t.TempDir()},
	})
	require.ErrorContains(t, err, "target Hub URL")

	_, err = EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
		Config:       &workerconfig.Config{DataDir: t.TempDir()},
		TargetHubURL: "https://hub.example",
	})
	require.ErrorContains(t, err, "Hub endpoint")

	ep, epErr := hubtransport.New("https://hub.example")
	require.NoError(t, epErr)
	t.Cleanup(ep.CloseIdleConnections)

	_, err = EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
		Config:   &workerconfig.Config{DataDir: t.TempDir()},
		Endpoint: ep,
	})
	require.ErrorContains(t, err, "registration key provider")

	_, err = EnsureDurableRegistration(t.Context(), DurableRegistrationOptions{
		Config:   &workerconfig.Config{DataDir: t.TempDir()},
		Endpoint: ep,
		AcquireKey: func(context.Context) (string, error) {
			return "   ", nil
		},
	})
	require.ErrorContains(t, err, "empty key")
}

func TestEnsureDurableRegistration_BeforePendingCleanupRetriesIdempotently(t *testing.T) {
	t.Parallel()

	cfg := &workerconfig.Config{DataDir: t.TempDir()}
	ep, err := hubtransport.New("https://hub.example")
	require.NoError(t, err)
	t.Cleanup(ep.CloseIdleConnections)

	registerCalls := 0
	hookCalls := 0
	hookErr := errors.New("db busy")

	opts := DurableRegistrationOptions{
		Config:                       cfg,
		Endpoint:                     ep,
		TargetHubURL:                 "https://hub.example",
		VerifyPendingAgreesWithState: true,
		AcquireKey: func(context.Context) (string, error) {
			return "rk-test", nil
		},
		Register: func(_ context.Context, _ *hubtransport.Endpoint, _ RegistrationOptions) (*RegistrationResult, error) {
			registerCalls++
			return &RegistrationResult{
				WorkerID:       "wrk-hook",
				AuthToken:      "tok-hook",
				HubAuthorityID: "hub-auth",
			}, nil
		},
		BeforePendingCleanup: func(_ context.Context, st *workerconfig.State, outcome DurableRegistrationOutcome) error {
			hookCalls++
			assert.Equal(t, "wrk-hook", st.WorkerID)
			if hookCalls == 1 {
				assert.Equal(t, DurableOutcomeRegistered, outcome)
				return hookErr
			}
			assert.Equal(t, DurableOutcomeFinishedCleanup, outcome)
			return nil
		},
	}

	// First run saves credentials, fails in BeforePendingCleanup, and keeps pending-registration.json.
	_, err = EnsureDurableRegistration(t.Context(), opts)
	require.ErrorIs(t, err, hookErr)
	assert.FileExists(t, cfg.StatePath())
	assert.FileExists(t, cfg.PendingPath())
	assert.Equal(t, 1, registerCalls)

	// Retry finishes cleanup idempotently without re-registering against the Hub.
	res, err := EnsureDurableRegistration(t.Context(), opts)
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, DurableOutcomeFinishedCleanup, res.Outcome)
	assert.Equal(t, 1, registerCalls)
	assert.Equal(t, 2, hookCalls)
	assert.NoFileExists(t, cfg.PendingPath())
}
