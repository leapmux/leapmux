package developertools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"google.golang.org/protobuf/proto"
)

func toolKey(tool leapmuxv1.SetupTool) *leapmuxv1.SetupKey {
	return &leapmuxv1.SetupKey{Option: &leapmuxv1.SetupKey_Tool{Tool: tool}}
}

func directoryKey(dir leapmuxv1.SetupDirectory) *leapmuxv1.SetupKey {
	return &leapmuxv1.SetupKey{Option: &leapmuxv1.SetupKey_CliDirectory{CliDirectory: dir}}
}

func completionKey(shell leapmuxv1.SetupShell) *leapmuxv1.SetupKey {
	return &leapmuxv1.SetupKey{Option: &leapmuxv1.SetupKey_Completion{Completion: shell}}
}

func profileKey(id string) *leapmuxv1.SetupKey {
	return &leapmuxv1.SetupKey{Option: &leapmuxv1.SetupKey_StartupProfileId{StartupProfileId: id}}
}

type inventory struct {
	path        accountSearchPath
	executables map[string]observedFile
	skills      *skillInventory
	account     Account
	reply       *leapmuxv1.InspectSetupResponse
	profiles    []shellProfile
	directories []commandDirectory
	files       map[string]*fileResource
}

const unrepresentableSetupPath = "This path contains bytes that cannot be displayed as UTF-8. Choose another path for setup."

func (h *Host) inspectCommands(scan *inventory, state *leapmuxv1.SetupAccountState) {
	reply := scan.reply
	runtimeDir := tabDirectory(h.config.Getenv)
	dirs := scan.path.directories
	scan.directories = commandDirectories(scan.account, h.config.Getenv, dirs)
	source := h.config.CommandSource
	trusted := utf8.ValidString(source) && filepath.IsAbs(source) && !sameDirectory(filepath.Dir(source), runtimeDir)
	if trusted {
		info, err := os.Stat(source)
		trusted = err == nil && info.Mode().IsRegular()
	}
	managed := make(map[string]*leapmuxv1.SetupManagedFile)
	for _, item := range state.GetManagedFiles() {
		managed[item.GetResourceId()] = item
	}
	candidates := make(map[string]string)
	winners := make(map[string]string)
	for _, spelling := range []string{"leapmux", "lmx"} {
		candidates[spelling] = scan.path.winningCommand(spelling, scan.path.discovery, nil)
		winners[spelling] = scan.path.winningCommand(spelling, dirs, nil)
	}
	for _, dir := range scan.directories {
		if !utf8.ValidString(dir.path) {
			reply.Options = append(reply.Options, &leapmuxv1.SetupOption{Key: directoryKey(dir.kind), Reason: unrepresentableSetupPath})
			continue
		}
		opt := &leapmuxv1.SetupOption{Key: directoryKey(dir.kind), Applicable: trusted && dir.path != "", ResolvedPaths: []string{dir.path}}
		switch {
		case !opt.Applicable:
			opt.Reason = "This installation has no persistent CLI source for this directory."
		case dir.kind == leapmuxv1.SetupDirectory_SETUP_DIRECTORY_SYSTEM && !systemSourceTrusted(source):
			opt.Applicable = false
			opt.Reason = "Other users could replace the source CLI or one of its parent directories."
		case scan.path.precedenceKnown && scan.path.extensions != nil && !slices.Contains(scan.path.extensions, ".exe"):
			opt.Applicable = false
			opt.Reason = "The account’s PATHEXT does not include .exe."
		case !dir.onPath:
			opt.Reason = "Add this directory to your interactive PATH to use commands installed here."
			if !scan.path.precedenceKnown {
				opt.Reason += " " + unknownPATHPrecedence
			}
		case !scan.path.precedenceKnown:
			opt.Reason = unknownPATHPrecedence
		}
		opt.SelectedByDefault = opt.Applicable && dir.kind == leapmuxv1.SetupDirectory_SETUP_DIRECTORY_USER
		reply.Options = append(reply.Options, opt)
		for _, spelling := range []string{"leapmux", "lmx"} {
			path := joinUnder(dir.path, commandFilename(spelling))
			winner := winners[spelling]
			id := digestParts("command", dir.kind.String(), spelling)
			status, reason := commandObservation(path, managed[id])
			if scan.commandShadowsDestination(winner, path, spelling) {
				status = leapmuxv1.SetupState_SETUP_STATE_SHADOWED
				reason = "The command resolves to " + winner + " before it can use this file."
			} else if candidates[spelling] != "" && reason == "" {
				switch {
				case !scan.path.precedenceKnown:
					reason = "Setup found a command candidate but could not confirm interactive PATH precedence."
				case winner == "":
					reason = "Setup found a command candidate outside the account's configured PATH."
				}
			}
			candidate := candidates[spelling]
			if !utf8.ValidString(candidate) || !utf8.ValidString(winner) || !utf8.ValidString(reason) {
				status, reason, candidate = leapmuxv1.SetupState_SETUP_STATE_NEEDS_REVIEW, unrepresentableSetupPath, ""
			}
			pathWinner := ""
			if scan.path.precedenceKnown && utf8.ValidString(winner) {
				pathWinner = winner
			}
			reply.Resources = append(reply.Resources, &leapmuxv1.SetupResource{
				Id: id, Key: opt.Key, Qualifiers: []*leapmuxv1.SetupKey{toolKey(leapmuxv1.SetupTool_SETUP_TOOL_COMMANDS)},
				Name: spelling, Path: path, ResolvedPath: candidate, State: status, Reason: reason, PathWinner: pathWinner,
			})
		}
	}
}

func (h *Host) inspectShells(scan *inventory, state *leapmuxv1.SetupAccountState, resolveProfile func(*shellProfile)) {
	var shells shelldiscovery.Inventory
	if h.config.Shells != nil {
		shells = h.config.Shells()
	} else {
		shells = shelldiscovery.DiscoverAccount(h.config.Getenv, scan.path.discovery, scan.account.LoginShell)
	}
	reply := scan.reply
	families := make(map[leapmuxv1.SetupShell]*leapmuxv1.SetupOption)
	var installed []shellProfile
	for _, path := range shells.Paths {
		if !utf8.ValidString(path) {
			reply.OtherDetectedShells = append(reply.OtherDetectedShells, "Shell with an executable path that cannot be displayed as UTF-8")
			continue
		}
		first := resolveShellProfile(scan.account, h.config.Getenv, path, shells.Default)
		if resolveProfile != nil {
			resolveProfile(&first)
		}
		installed = append(installed, first)
		if first.installation.Shell == leapmuxv1.SetupShell_SETUP_SHELL_BASH {
			if login, ok := bashLoginScope(scan.account, first); ok {
				installed = append(installed, login)
			}
		}
	}
	for _, p := range installed {
		path := p.installation.Executable
		p.contextRevision = digestParts("interactive-profile-v1", p.installation.ProfileId, p.scriptDir, p.installation.InteractiveProfile)

		for _, b := range state.GetConfirmedProfiles() {
			if b.GetProfileId() != p.installation.ProfileId || b.GetShell() != p.installation.Shell || b.GetExecutable() != path || b.GetProfileScope() != p.installation.ProfileScope {
				continue
			}
			executable, err := observedExecutableID(path)
			if err == nil && b.GetExecutableIdentity() == executable && b.GetContextRevision() == p.contextRevision && profileBindingMatches(b, nil) {
				p.useConfirmedProfile(b)
			} else {
				p.installation.ProfileResolved = false
				p.reason = "Confirm the startup file again because its path, protections or shell context changed."
			}
			break
		}
		inst := p.installation
		invalidPath := !utf8.ValidString(p.scriptDir) || !utf8.ValidString(inst.InteractiveProfile) || !utf8.ValidString(p.loginFile)
		if invalidPath {
			inst.ProfileResolved = false
			inst.InteractiveProfile = ""
			p.scriptDir, p.loginFile, p.loader, p.reason = "", "", "", unrepresentableSetupPath
		}
		if inst.Shell == leapmuxv1.SetupShell_SETUP_SHELL_UNSPECIFIED {
			reply.OtherDetectedShells = append(reply.OtherDetectedShells, path)
			continue
		}
		reply.InstalledShells = append(reply.InstalledShells, inst)
		scan.profiles = append(scan.profiles, p)
		opt := families[inst.Shell]
		if opt == nil {
			opt = &leapmuxv1.SetupOption{Key: completionKey(inst.Shell)}
			families[inst.Shell] = opt
			reply.Options = append(reply.Options, opt)
		}
		if invalidPath && !opt.Applicable {
			opt.Reason = unrepresentableSetupPath
		}
		if p.scriptDir != "" && filepath.IsAbs(h.config.Generator) && utf8.ValidString(h.config.Generator) {
			opt.Reason = ""
			opt.Applicable = true
			opt.SelectedByDefault = opt.SelectedByDefault || inst.IsDefault
		}
		for _, name := range completionFileNames(inst.Shell) {
			dst := joinUnder(p.scriptDir, name)
			if dst != "" && !slices.Contains(opt.ResolvedPaths, dst) {
				opt.ResolvedPaths = append(opt.ResolvedPaths, dst)
			}
		}
		if inst.Shell == leapmuxv1.SetupShell_SETUP_SHELL_FISH {
			continue
		}
		startup := &leapmuxv1.SetupOption{Key: profileKey(inst.ProfileId), Applicable: inst.ProfileResolved && p.scriptDir != "", Reason: p.reason}
		startup.SelectedByDefault = startup.Applicable
		if slices.Contains(state.GetDeclinedProfileIds(), inst.ProfileId) {
			startup.SavedChoice = proto.Bool(false)
		}
		if inst.ProfileResolved {
			startup.ResolvedPaths = []string{inst.InteractiveProfile}
		}
		reply.Options = append(reply.Options, startup)
	}
}

func revision(msg proto.Message) (string, error) {
	data, err := (proto.MarshalOptions{Deterministic: true}).Marshal(msg)
	if err != nil {
		return "", err
	}
	return digestParts(string(data)), nil
}

func (h *Host) newInventory(ctx context.Context, account Account, state *leapmuxv1.SetupAccountState) (*inventory, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host, err := os.Hostname()
	if err != nil {
		return nil, err
	}
	scan := &inventory{account: account, path: h.searchPath(account), reply: &leapmuxv1.InspectSetupResponse{
		DestinationId: account.destinationID(), WorkerId: h.config.WorkerID,
		Hostname: strings.ToValidUTF8(host, "�"), Account: strings.ToValidUTF8(account.Name, "�"), Home: account.Home, Os: runtime.GOOS,
		Suggestions: state.GetSuggestions(),
	}}
	h.inspectCommands(scan, state)
	h.inspectShells(scan, state, func(p *shellProfile) { h.discoverRuntimeProfile(ctx, account, p) })
	if err := h.inspectFiles(ctx, scan, state); err != nil {
		return nil, err
	}
	scan.updateCommandEligibility()
	for _, group := range []struct {
		tool    leapmuxv1.SetupTool
		applies func(*leapmuxv1.SetupKey) bool
	}{
		{leapmuxv1.SetupTool_SETUP_TOOL_COMMANDS, func(k *leapmuxv1.SetupKey) bool { return k.GetCliDirectory() != 0 }},
		{leapmuxv1.SetupTool_SETUP_TOOL_COMPLETION, func(k *leapmuxv1.SetupKey) bool { return k.GetCompletion() != 0 }},
	} {
		enabled := slices.ContainsFunc(scan.reply.Options, func(opt *leapmuxv1.SetupOption) bool {
			return opt.Applicable && group.applies(opt.Key)
		})
		scan.reply.Options = append(scan.reply.Options, &leapmuxv1.SetupOption{Key: toolKey(group.tool), Applicable: enabled, SelectedByDefault: enabled})
	}
	optionCount, resourceCount := len(scan.reply.Options), len(scan.reply.Resources)
	if err := h.inspectSkills(ctx, scan, state); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		for _, r := range scan.reply.Resources[resourceCount:] {
			delete(scan.files, r.Id)
		}
		scan.reply.Resources = scan.reply.Resources[:resourceCount]
		scan.reply.Options = append(scan.reply.Options[:optionCount], &leapmuxv1.SetupOption{Key: toolKey(leapmuxv1.SetupTool_SETUP_TOOL_SKILLS), Reason: "The Worker’s saved skill settings are unavailable."})
		scan.skills = &skillInventory{problem: err}
	}
	scan.reply.Revision, err = revision(scan.reply)
	return scan, err
}

func checkAccount(a Account) bool {
	return a.ID != "" && utf8.ValidString(a.Home) && utf8.ValidString(a.InstallationID) && utf8.ValidString(a.ID) && filepath.IsAbs(a.Home) && a.InstallationID != "" && !strings.ContainsAny(a.InstallationID, `/\`) && filepath.IsLocal(a.InstallationID) && a.InstallationID != "."
}

// Inspect reads the account and its saved settings. It may run trusted Nushell
// or PowerShell profile-path probes with startup configuration disabled.
func (h *Host) Inspect(ctx context.Context, _ *leapmuxv1.InspectSetupRequest) (*leapmuxv1.InspectSetupResponse, error) {
	account, principal, err := h.destination(ctx)
	if err != nil {
		return nil, err
	}
	state, err := readAccountState(account)
	if err != nil {
		return nil, err
	}
	scan, err := h.newInventory(ctx, account, state)
	if err != nil {
		return nil, err
	}
	s := journalStore{account, principal}
	scan.reply.RecoveryScopeId = s.recoveryScope()
	history, err := s.all(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range scan.profiles {
		v, e := h.verificationTarget(ctx, scan, p.installation.ProfileId, nil)
		if e != nil {
			continue
		}
		state := leapmuxv1.SetupState_SETUP_STATE_UNVERIFIED
		for _, old := range history {
			vr := old.GetVerification()
			if vr == nil || !verificationSucceeded(old, vr.ResourceId, v.revision) {
				continue
			}
			if vr.ResourceId == p.installation.ProfileId || scan.files[vr.ResourceId] != nil && scan.files[vr.ResourceId].shell != nil && scan.files[vr.ResourceId].shell.installation.ProfileId == p.installation.ProfileId {
				state = leapmuxv1.SetupState_SETUP_STATE_VERIFIED
				break
			}
		}
		scan.reply.Resources = append(scan.reply.Resources, &leapmuxv1.SetupResource{Id: p.installation.ProfileId, Name: "Verify " + p.installation.Edition, Key: profileKey(p.installation.ProfileId), Path: p.installation.Executable, State: state, Revision: v.revision})
	}
	if h.config.EphemeralRegistration {
		scan.reply.HasActionableSetup = false
		for _, option := range scan.reply.Options {
			option.Applicable = false
			option.Reason = errPersistentWorker.Error()
		}
	}
	return scan.reply, nil
}
