package service

import (
	"context"
	"encoding/json"
	"errors"

	"connectrpc.com/connect/v2"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// AdminSettingsService implements the leapmux.v1.AdminSettingsService
// ConnectRPC handler: the authenticated, online face of the hub-settings
// registry (the offline break-glass path is `leapmux recover`, which
// never goes through here).
type AdminSettingsService struct {
	set *settings.Manager
	// cfg supplies the deployment shape this handler filters on: solo mode
	// takes a key out of the whole administration surface (see hidden). The
	// per-key read-time rules are NOT here -- they belong to their keys, on
	// the manager (settings.WithEffective).
	cfg *config.Config
	// store carries the elevation slide alone. Every write here is a
	// sensitive action, and the hub's standing rule is that a sensitive
	// action slides the window that admitted it; a restricted verb that does
	// not slide is a verb the window does not count as use. The settings rows
	// themselves are the manager's, not this service's.
	store       store.Store
	broadcaster syncbus.SyncBroadcaster

	// The clock this service reads. It compares the same elevation window
	// AdminUserService and UserService compare, so the three must answer one
	// instant or a test that moves the clock moves part of the surface.
	clockSeam
}

func NewAdminSettingsService(set *settings.Manager, cfg *config.Config, st store.Store) *AdminSettingsService {
	return &AdminSettingsService{set: set, cfg: cfg, store: st}
}

// WithBroadcaster attaches a post-commit sync broadcaster to the service.
func (s *AdminSettingsService) WithBroadcaster(b syncbus.SyncBroadcaster) *AdminSettingsService {
	s.broadcaster = b
	return s
}

// settingValueToProto assembles one hub setting's wire value from the
// snapshot. THREE documents, and they are not interchangeable:
//
//   - value_json is the STORED row, verbatim and empty when no row exists.
//     It is what "the operator changed this" looks like, and the client
//     reads it per field to decide which fields to offer a reset for.
//   - merged_json is that row merged onto the code default, redacted.
//     Always present.
//   - effective_json is what the hub actually uses right now, which
//     differs from merged_json whenever a read-time rule overrides the
//     stored state.
//
// Sending the merged document as value_json made every field of every key
// read as customized on a virgin hub, because Decode merges the default in
// and the defaults are non-zero.
//
// The read-time rules live on the KEYS, registered at the hub's wiring site
// (settings.WithEffective). This handler asks the manager which value is in
// effect; it holds no per-key knowledge of its own.
func (s *AdminSettingsService) settingValueToProto(snap *settings.Snapshot, desc settings.Descriptor) *leapmuxv1.SettingValue {
	current := snap.ValueOf(desc)
	v := &leapmuxv1.SettingValue{
		Key:           desc.Name(),
		ValueJson:     string(snap.StoredValue(desc)),
		MergedJson:    marshalSettingJSON(desc.Redacted(current)),
		EffectiveJson: marshalSettingJSON(desc.Redacted(s.set.Effective(snap, desc))),
		Customized:    snap.Customized(desc),
	}
	if t := snap.UpdatedAt(desc); !t.IsZero() {
		v.UpdatedAt = timestamppb.New(t)
	}
	if desc.HasSecret() {
		v.SecretSet = secretSetOf(desc, current)
	}
	return v
}

// secretSetOf reports which secret fields carry a stored value, by
// splitting the merged value the same way the write path does: a field
// present in the secret half is stored; omitempty dropped it otherwise.
func secretSetOf(desc settings.Descriptor, v any) map[string]bool {
	out := map[string]bool{}
	_, secret, err := desc.Split(v)
	if err != nil || len(secret) == 0 {
		return out
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(secret, &doc); err != nil {
		return out
	}
	for _, f := range desc.SecretFieldNames() {
		if _, ok := doc[f]; ok {
			out[f] = true
		}
	}
	return out
}

func (s *AdminSettingsService) ListSettings(ctx context.Context, _ *leapmuxv1.ListSettingsRequest) (*leapmuxv1.ListSettingsResponse, error) {
	snap := s.set.Snapshot(ctx)
	descrs := make([]*leapmuxv1.SettingDescriptor, 0)
	values := make([]*leapmuxv1.SettingValue, 0)
	for _, desc := range s.set.Registered() {
		if s.hidden(desc) {
			continue
		}
		descrs = append(descrs, settingDescriptorToProto(desc))
		values = append(values, s.settingValueToProto(snap, desc))
	}
	return &leapmuxv1.ListSettingsResponse{
		Descriptors: descrs,
		Values:      values,
	}, nil
}

// descriptorFor resolves one settings key for a write path, refusing an
// empty or unregistered key. Shared by the two write handlers so the
// argument validation and its wording cannot drift between them.
func (s *AdminSettingsService) descriptorFor(key string) (settings.Descriptor, error) {
	if key == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "key is required")
	}
	desc, ok := s.set.Descriptor(key)
	if !ok {
		return nil, connect.NewError(connect.CodeInvalidArgument, "unknown setting key "+key)
	}
	// The SAME test ListSettings applies. The doc comment on HiddenInSolo
	// says that it takes the key out of the whole administration surface, but
	// only the listing enforced it, so a key an operator could not read was
	// one the operator could still write -- and eleven keys are hidden in
	// solo.
	//
	// The message states THIS deployment rather than solo, because the
	// predicate now has two cases and telling a `leapmux hub` operator that a
	// key is unavailable "in solo mode" describes a hub they are not running.
	if s.hidden(desc) {
		return nil, connect.NewError(connect.CodeInvalidArgument,
			"setting key "+key+" is not administrable in "+s.deploymentName()+" mode")
	}
	return desc, nil
}

// hidden reports whether this deployment omits the key from the whole
// administration surface. One predicate, so the read filter and the write
// filter cannot disagree.
//
// The two flags are mirrors and both are read HERE, because a key hidden by
// either one is hidden the same way: absent from the listing, and refused by
// every write. `leapmux dev` carries SoloMode false, so it sees exactly what
// `leapmux hub` sees.
func (s *AdminSettingsService) hidden(desc settings.Descriptor) bool {
	ui := desc.UI()
	return (ui.HiddenInSolo && s.cfg.SoloMode) || (ui.HiddenInHub && !s.cfg.SoloMode)
}

// deploymentName is what an operator called the thing they are running, for a
// refusal that has to say which deployment refused. `leapmux dev` reports
// "hub": it is not solo, and the keys it hides are the ones a hub hides.
func (s *AdminSettingsService) deploymentName() string {
	if s.cfg.SoloMode {
		return "solo"
	}
	return "hub"
}

// writeUnderElevation admits a write to the hub's configuration, runs it, and
// records that the window was used.
//
// It delegates to the free function of the same name, which states the rule.
// The method exists so the settings handlers read as they did.
func (s *AdminSettingsService) writeUnderElevation(ctx context.Context, write func(tx store.Store) error) error {
	return writeUnderElevation(ctx, s.store, s.now, write)
}

// UpdateSettings applies one or more keys' edits atomically.
func (s *AdminSettingsService) UpdateSettings(ctx context.Context, req *leapmuxv1.UpdateSettingsRequest) (*leapmuxv1.UpdateSettingsResponse, error) {
	msgs := req.GetWrites()
	if len(msgs) == 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, "writes is required")
	}
	writes := make([]settings.KeyWrite, 0, len(msgs))
	for _, w := range msgs {
		desc, err := s.descriptorFor(w.GetKey())
		if err != nil {
			return nil, err
		}
		// A write that carries neither half, an inert document, a secret half
		// for a key with no secret fields, and a secret half that specifies
		// no secret field are all Manager.UpdateMany's refusals. Restating one
		// of them here gave the same rule two messages, and the handler is not
		// the layer that knows which fields a key declares.
		writes = append(writes, settings.KeyWrite{
			Desc:   desc,
			Public: json.RawMessage(w.GetPartialJson()),
			Secret: json.RawMessage(w.GetSecretPartialJson()),
		})
	}
	if err := s.writeUnderElevation(ctx, func(tx store.Store) error {
		if err := s.set.UpdateManyInTransaction(ctx, tx, writes); err != nil {
			return settingWriteConnectError(err)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	s.set.PublishCommittedWrite(ctx)
	if s.broadcaster != nil {
		s.broadcaster.PublishAdmins(syncbus.Notification{
			AccountDomains: syncbus.AccountDomainAdminSettings,
		})
	}
	descs := make([]settings.Descriptor, 0, len(writes))
	for _, w := range writes {
		descs = append(descs, w.Desc)
	}
	return &leapmuxv1.UpdateSettingsResponse{
		Values:      s.settingValuesToProto(ctx, descs),
		RestartKeys: restartKeysOf(descs),
	}, nil
}

// ResetSettings clears one or more keys in ONE transaction.
func (s *AdminSettingsService) ResetSettings(ctx context.Context, req *leapmuxv1.ResetSettingsRequest) (*leapmuxv1.ResetSettingsResponse, error) {
	keys := req.GetKeys()
	if len(keys) == 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, "keys is required")
	}
	descs := make([]settings.Descriptor, 0, len(keys))
	for _, key := range keys {
		desc, err := s.descriptorFor(key)
		if err != nil {
			return nil, err
		}
		descs = append(descs, desc)
	}
	if err := s.writeUnderElevation(ctx, func(tx store.Store) error {
		if err := s.set.ResetManyInTransaction(ctx, tx, descs); err != nil {
			return settingWriteConnectError(err)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	s.set.PublishCommittedWrite(ctx)
	if err := s.runAfterReset(ctx, descs); err != nil {
		return nil, err
	}
	if s.broadcaster != nil {
		s.broadcaster.PublishAdmins(syncbus.Notification{
			AccountDomains: syncbus.AccountDomainAdminSettings,
		})
	}
	return &leapmuxv1.ResetSettingsResponse{
		Values:      s.settingValuesToProto(ctx, descs),
		RestartKeys: restartKeysOf(descs),
	}, nil
}

// settingValuesToProto answers the resulting value of every written key, in
// request order. One snapshot serves the whole reply, so two keys of one
// transaction cannot be reported from different moments.
func (s *AdminSettingsService) settingValuesToProto(ctx context.Context, descs []settings.Descriptor) []*leapmuxv1.SettingValue {
	snap := s.set.Snapshot(ctx)
	values := make([]*leapmuxv1.SettingValue, 0, len(descs))
	for _, desc := range descs {
		values = append(values, s.settingValueToProto(snap, desc))
	}
	return values
}

// restartKeysOf lists the written keys that are restart-class. The manager
// stores such a write, but this process keeps the previous value until it
// restarts, so both write verbs report it rather than leave the caller to
// look each descriptor up again.
func restartKeysOf(descs []settings.Descriptor) []string {
	var keys []string
	for _, desc := range descs {
		if desc.Propagation() == settings.PropagationRestart {
			keys = append(keys, desc.Name())
		}
	}
	return keys
}

// runAfterReset runs each reset key's post-reset step. ResetSettings is its
// one caller, and it runs the step inside the elevated write: the post-reset
// step is PART of the write, because a reset is not complete until it ran, so
// a failure there must not count as use of the elevation window either.
//
// The steps belong to the KEYS, registered at the hub's wiring site
// (settings.WithAfterReset). The ALTCHA signing key is the one that has a
// step today: a reset removes the secret every outstanding challenge carries,
// and the hub's standing rule is that the request path never writes settings,
// so the reset re-provisions before it answers rather than leaving the next
// unauthenticated login to write hub_settings from its own handler.
//
// It runs AFTER the reset commits, which is why the manager does not fire it
// from inside ResetMany: the step writes settings itself.
func (s *AdminSettingsService) runAfterReset(ctx context.Context, descs []settings.Descriptor) error {
	for _, desc := range descs {
		if err := s.set.AfterReset(ctx, desc); err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
	}
	return nil
}

// settingWriteConnectError maps the manager's real error modes onto
// Connect codes, because the admin surface shows them verbatim:
// a validation or unknown-field refusal is the caller's to fix
// (InvalidArgument); a stored setting the keystore cannot decrypt must stop
// the write rather than destroy it (FailedPrecondition, message passed
// through — it contains the reencrypt instructions); anything else is a
// store fault (Internal).
//
// The classification reads TYPES, never message text. Matching on a
// substring made every one of these error strings load-bearing: rewording
// one silently downgraded an actionable InvalidArgument to a 500, with no
// compiler or test signal at the edit site.
func settingWriteConnectError(err error) error {
	var undecryptable *settings.SettingUndecryptableError
	if errors.As(err, &undecryptable) {
		return wrappedConnectError(connect.CodeFailedPrecondition, err)
	}
	var invalid *settings.InvalidError
	if errors.As(err, &invalid) {
		return wrappedConnectError(connect.CodeInvalidArgument, err)
	}
	return wrappedConnectError(connect.CodeInternal, err)
}
