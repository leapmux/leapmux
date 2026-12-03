package developertools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/version"
	"google.golang.org/protobuf/proto"
)

type fileResource struct {
	skill    *installedSkill
	row      *pb.SetupResource
	file     observedFile
	observed bool
	shell    *shellProfile
	profiles []*shellProfile
	managed  *pb.SetupManagedFile
}

func (h *Host) inspectFiles(ctx context.Context, scan *inventory, state *pb.SetupAccountState) error {
	scan.files = make(map[string]*fileResource)
	owned := make(map[string]*pb.SetupManagedFile, len(state.GetManagedFiles()))
	for _, record := range state.GetManagedFiles() {
		owned[record.GetResourceId()] = record
	}
	paths := map[string]*fileResource{}
	add := func(row *pb.SetupResource, p *shellProfile, isProfile bool) error {
		if row.Path == "" {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		record := owned[row.Id]
		entry := &fileResource{row: row, shell: p, managed: record}
		scan.files[row.Id] = entry
		var o observedFile
		var err error
		if p == nil {
			o, err = observeCommand(ctx, row.Path)
		} else {
			o, err = observeRegular(ctx, row.Path, false)
		}
		entry.file, entry.observed = o, err == nil
		if err == nil {
			row.Revision = digestParts("resource-v1", row.Id, row.Path, o.revision(), record.GetInstalledDigest(), record.GetInstalledObjectId(), record.GetBundleVersion())
		} else {
			row.Revision = digestParts("unavailable", row.Id, row.Path, err.Error())
		}
		if p == nil {
			if err == nil && o.missing != "" && row.ResolvedPath != "" {
				external := true
				for _, managed := range owned {
					if samePath(managed.Path, row.ResolvedPath) && managed.InstalledObjectId != "" {
						external = false
						break
					}
				}
				if external {
					row.Owner = "External"
					winner, e := filepath.EvalSymlinks(row.ResolvedPath)
					actual, ae := os.Stat(row.ResolvedPath)
					source, se := os.Stat(h.config.CommandSource)
					if (ae == nil && se == nil && os.SameFile(actual, source)) || (e == nil && externalLeapMux(winner)) {
						row.State = pb.SetupState_SETUP_STATE_CURRENT
						row.Reason = "The reported PATH already provides this command at " + row.ResolvedPath + "."
					} else {
						row.State = pb.SetupState_SETUP_STATE_SHADOWED
						row.Reason = "Another executable already provides this command on the reported PATH. Review " + row.ResolvedPath + "."
					}
				}
			}

			if err == nil && o.missing == "" && record != nil {
				switch {
				case record.Path != row.Path || record.InstalledObjectId != o.identity.object:
					row.State = pb.SetupState_SETUP_STATE_UNMANAGED
					row.Reason = "A different directory entry occupies the recorded command path."
				case o.link == "":
					if record.InstalledDigest != o.digest {
						row.State = pb.SetupState_SETUP_STATE_MODIFIED
						row.Reason = "The installed command file was edited."
					} else {
						row.State = pb.SetupState_SETUP_STATE_CURRENT
						row.Reason = ""
						src, e := scan.executable(ctx, h.config.CommandSource)
						if e == nil && src.digest != "" && src.digest != o.digest {
							row.State = pb.SetupState_SETUP_STATE_OUTDATED
							row.Reason = "A new native CLI is available."
						}
					}
				case o.link == record.LinkTarget && !samePath(o.link, h.config.CommandSource) && h.config.CommandSource != "":
					row.State = pb.SetupState_SETUP_STATE_OUTDATED
					row.Reason = "The bundled CLI moved."
				}
			}
			return nil
		}

		// Profiles can share one entry. Link count distinguishes an actual
		// shared pathname from two hard links that a replacement would split.
		if isProfile {
			group := filepath.Clean(row.Path)
			if err == nil && o.missing == "" {
				group = digestParts(o.ancestor, o.identity.object)
			}
			if shared := paths[group]; shared != nil {
				delete(scan.files, row.Id)
				shared.profiles = append(shared.profiles, p)
				shared.row.Qualifiers = append(shared.row.Qualifiers, row.Key)
				return nil
			}
			paths[group] = entry
			entry.profiles = []*shellProfile{p}
		}
		switch {
		case err != nil:
			row.State = pb.SetupState_SETUP_STATE_NEEDS_REVIEW
			row.Reason = err.Error()
		case o.missing != "":
			row.State = pb.SetupState_SETUP_STATE_ABSENT
		case o.identity.links > 1:
			row.State = pb.SetupState_SETUP_STATE_NEEDS_REVIEW
			row.Reason = "Multiple directory entries refer to this file."
		case isProfile:
			row.State = pb.SetupState_SETUP_STATE_UNVERIFIED
		case record == nil || record.GetPath() != row.Path || record.GetInstalledObjectId() != o.identity.object:
			row.State = pb.SetupState_SETUP_STATE_UNMANAGED
		case record.InstalledDigest != o.digest:
			row.State = pb.SetupState_SETUP_STATE_MODIFIED
		case record.BundleVersion != version.Format():
			row.State = pb.SetupState_SETUP_STATE_OUTDATED
		default:
			row.State = pb.SetupState_SETUP_STATE_UNVERIFIED
		}
		scan.reply.Resources = append(scan.reply.Resources, row)
		return nil
	}
	for _, row := range scan.reply.Resources {
		if err := add(row, nil, false); err != nil {
			return err
		}
	}
	for i := range scan.profiles {
		p := &scan.profiles[i]
		for _, name := range completionFileNames(p.installation.Shell) {
			path := joinUnder(p.scriptDir, name)
			id := digestParts("completion", p.installation.Shell.String(), path)
			if scan.files[id] != nil {
				continue
			}
			row := &pb.SetupResource{Id: id, Name: name, Key: completionKey(p.installation.Shell), Path: path, Qualifiers: []*pb.SetupKey{toolKey(pb.SetupTool_SETUP_TOOL_COMPLETION)}}
			if err := add(row, p, false); err != nil {
				return err
			}
		}
		if p.installation.ProfileResolved {
			path := p.installation.InteractiveProfile
			id := digestParts("startup", path)
			row := &pb.SetupResource{Id: id, Name: "Startup file", Key: profileKey(p.installation.ProfileId), Path: path, Qualifiers: []*pb.SetupKey{completionKey(p.installation.Shell)}}
			if existing := scan.files[id]; existing != nil {
				existing.profiles = append(existing.profiles, p)
				existing.row.Qualifiers = append(existing.row.Qualifiers, row.Key)
			} else if err := add(row, p, true); err != nil {
				return err
			}
		}
	}
	for _, r := range scan.reply.Resources {
		if r.State == pb.SetupState_SETUP_STATE_ABSENT || r.State == pb.SetupState_SETUP_STATE_OWNED_BROKEN || r.State == pb.SetupState_SETUP_STATE_OUTDATED || r.State == pb.SetupState_SETUP_STATE_MODIFIED {
			if slices.ContainsFunc(scan.reply.Options, func(o *pb.SetupOption) bool { return o.Applicable && proto.Equal(o.Key, r.Key) }) {
				scan.reply.HasActionableSetup = true
				break
			}
		}
	}
	return nil
}

func (s *inventory) choices(intent *pb.SetupIntent) (map[string]bool, error) {
	fields := make(map[string]bool)
	set := func(k *pb.SetupKey, selected bool) { id, _ := keyID(k); fields[id] = selected }
	for _, o := range s.reply.Options {
		value := o.SelectedByDefault
		if o.SavedChoice != nil {
			value = o.GetSavedChoice()
		}
		set(o.Key, value)
	}
	explicit := map[string]bool{}
	familyUpdates := map[pb.SetupShell]bool{}
	for _, choice := range intent.Changes {
		k := choice.Key
		if family := k.GetStartupFile(); family != 0 {
			if !slices.ContainsFunc(s.profiles, func(p shellProfile) bool { return p.installation.Shell == family }) {
				return nil, errors.New("the selected shell is not installed")
			}
			familyUpdates[family] = choice.Selected
			continue
		}
		id, _ := keyID(k)
		if _, ok := fields[id]; !ok {
			if s.skills != nil && s.skills.problem != nil && (k.GetSkillName() != "" || k.GetSkillTarget() != "" || k.GetStartupUpdates() != nil) {
				continue
			}
			return nil, errors.New("a setup choice is unavailable on this destination")
		}
		fields[id] = choice.Selected
		explicit[id] = true
	}
	for _, p := range s.profiles {
		if value, ok := familyUpdates[p.installation.Shell]; ok {
			k, _ := keyID(profileKey(p.installation.ProfileId))
			if explicit[k] && fields[k] != value {
				return nil, errors.New("contradictory startup choices for the same shell profile")
			}
			fields[k] = value
		}
	}
	return fields, nil
}

func included(fields map[string]bool, key *pb.SetupKey) bool {
	id, _ := keyID(key)
	return fields[id]
}

func narrowDiff(previous, next string) string {
	var out strings.Builder
	for _, s := range []struct{ prefix, text string }{{"-", previous}, {"+", next}} {
		if s.text == "" {
			continue
		}
		for _, line := range strings.Split(strings.TrimSuffix(s.text, "\n"), "\n") {
			out.WriteString(s.prefix)
			out.WriteString(line)
			out.WriteByte('\n')
		}
	}
	return out.String()
}
