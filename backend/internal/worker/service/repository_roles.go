package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/rolefile"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/util/yamlfile"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/repoidentity"
	"github.com/leapmux/leapmux/util/repopaths"
)

// maxRepositoryRolesFileBytes is the largest .leapmux/conf/roles.yaml file that the Worker reads.
const maxRepositoryRolesFileBytes = 256 << 10

var errFirstCopyForRole = &memory.Refusal{
	Code: codes.FailedPrecondition,
	Text: "This machine waits for its first copy of the shared memory, so it does not know this role yet.",
}

func errUnknownRepositoryRole(name string) error {
	return &memory.Refusal{
		Code: codes.NotFound,
		Text: fmt.Sprintf("The role %q is not in .leapmux/conf/roles.yaml.", name),
	}
}

func (svc *Service) isScratchDir(dir string) bool {
	_, _, _, inScratch := svc.scratchFolderOf(dir)
	return inScratch
}

// roleDirectoryForLaunch returns the working directory whose repository supplies roles for launch,
// before Git setup creates or switches a worktree. Scratch returns "".
func (svc *Service) roleDirectoryForLaunch(ctx context.Context, userID userid.UserID, launch *leapmuxv1.AgentLaunch) string {
	if launch == nil || launch.GetScratch() {
		return ""
	}
	raw := launch.GetWorkingDir()
	if strings.TrimSpace(raw) == "" {
		if wtPath := launch.GetGitSetup().GetUseWorktree().GetPath(); strings.TrimSpace(wtPath) != "" {
			raw = wtPath
		} else if pinID := launch.GetCheckoutPinId(); pinID != "" && !userID.IsZero() {
			if pin, err := svc.verifyCheckoutPin(ctx, userID, pinID, ""); err == nil && pin != nil {
				raw = pin.Path
			}
		}
	}
	dir, err := svc.openGitWorkingDir(raw, nil, channel.Caller{})
	if err != nil || svc.isScratchDir(dir) {
		return ""
	}
	return dir
}

// readRepositoryRoles reads .leapmux/conf/roles.yaml from the Git checkout containing directory.
// It returns (nil, nil) when directory is empty, outside Git, a Scratch folder, or has no roles file.
// When the file exists but cannot be read or parsed (including symlinks, directories, >256 KB, or
// YAML/schema faults), it returns (nil, &RoleFile{Path, Repository, Fault}).
func (svc *Service) readRepositoryRoles(ctx context.Context, directory string) ([]*leapmuxv1.MemoryRole, *leapmuxv1.RoleFile) {
	if strings.TrimSpace(directory) == "" {
		return nil, nil
	}
	resolved, err := svc.openGitWorkingDir(directory, nil, channel.Caller{})
	if err != nil || svc.isScratchDir(resolved) {
		return nil, nil
	}
	toplevel, ok := repopaths.GitToplevel(resolved)
	if !ok {
		return nil, nil
	}
	filePath, ok := repopaths.RolesFile(toplevel)
	if !ok {
		return nil, nil
	}
	makeFile := func(fault string) *leapmuxv1.RoleFile {
		key, _ := repoidentity.MainKey(ctx, gitutil.RepositorySource, toplevel)
		return &leapmuxv1.RoleFile{Path: filePath, Repository: key, Fault: fault}
	}

	root, err := os.OpenRoot(toplevel)
	if err != nil {
		return nil, nil
	}
	defer func() { _ = root.Close() }()

	// Refuse symbolic links at every segment of .leapmux/conf/roles.yaml so a repository
	// cannot point the Worker at a file outside its checkout or at a special file.
	lfi, err := root.Lstat(".leapmux")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, makeFile(fmt.Sprintf("cannot inspect .leapmux: %s", err))
	}
	if lfi.Mode()&os.ModeSymlink != 0 {
		return nil, makeFile(".leapmux must be a directory, not a symbolic link")
	}
	if !lfi.IsDir() {
		return nil, nil
	}
	leapmuxRoot, err := root.OpenRoot(".leapmux")
	if err != nil {
		return nil, makeFile(fmt.Sprintf("cannot open .leapmux: %s", err))
	}
	defer func() { _ = leapmuxRoot.Close() }()

	cfi, err := leapmuxRoot.Lstat("conf")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, makeFile(fmt.Sprintf("cannot inspect .leapmux/conf: %s", err))
	}
	if cfi.Mode()&os.ModeSymlink != 0 {
		return nil, makeFile(".leapmux/conf must be a directory, not a symbolic link")
	}
	if !cfi.IsDir() {
		return nil, nil
	}
	confRoot, err := leapmuxRoot.OpenRoot("conf")
	if err != nil {
		return nil, makeFile(fmt.Sprintf("cannot open .leapmux/conf: %s", err))
	}
	defer func() { _ = confRoot.Close() }()

	rfi, err := confRoot.Lstat("roles.yaml")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, makeFile(fmt.Sprintf("cannot inspect .leapmux/conf/roles.yaml: %s", err))
	}
	switch {
	case rfi.Mode()&os.ModeSymlink != 0:
		return nil, makeFile(".leapmux/conf/roles.yaml must be a regular file, not a symbolic link")
	case rfi.IsDir():
		return nil, makeFile(".leapmux/conf/roles.yaml must be a regular file, not a directory")
	case !rfi.Mode().IsRegular():
		return nil, makeFile(".leapmux/conf/roles.yaml must be a regular file")
	}

	f, ffi, err := regularfile.OpenIn(confRoot, "roles.yaml")
	if err != nil {
		return nil, makeFile(fmt.Sprintf("cannot open .leapmux/conf/roles.yaml: %s", err))
	}
	defer func() { _ = f.Close() }()
	if !os.SameFile(rfi, ffi) {
		return nil, makeFile(".leapmux/conf/roles.yaml changed while reading")
	}

	data, err := regularfile.ReadAll(f, maxRepositoryRolesFileBytes)
	if err != nil {
		if errors.Is(err, regularfile.ErrTooLarge) {
			return nil, makeFile(".leapmux/conf/roles.yaml is larger than 256 KB")
		}
		return nil, makeFile(fmt.Sprintf("cannot read .leapmux/conf/roles.yaml: %s", err))
	}

	roles, err := rolefile.ReadRoles(data)
	if err != nil {
		if errors.Is(err, yamlfile.ErrEmpty) {
			return nil, makeFile(".leapmux/conf/roles.yaml is empty")
		}
		return nil, makeFile(err.Error())
	}
	return roles, makeFile("")
}

// rolesOf returns the user roles (sorted by name) followed by the repository roles of directory.
// A fault in .leapmux/conf/roles.yaml leaves the user roles intact and sets file.Fault.
func (svc *Service) rolesOf(ctx context.Context, m memoryView, running map[string]uint32, directory string) ([]*leapmuxv1.MemoryRoleView, *leapmuxv1.RoleFile) {
	entryCounts := roleEntryCounts(m)
	var views []*leapmuxv1.MemoryRoleView
	for _, v := range m.Roles() {
		views = append(views, svc.roleView(m, v, running, entryCounts))
	}
	slices.SortStableFunc(views, func(a, b *leapmuxv1.MemoryRoleView) int {
		return strings.Compare(strings.ToLower(a.GetRole().GetName()), strings.ToLower(b.GetRole().GetName()))
	})
	if strings.TrimSpace(directory) == "" {
		return views, nil
	}
	repoRoles, file := svc.readRepositoryRoles(ctx, directory)
	if file == nil || file.GetFault() != "" {
		return views, file
	}
	here := svc.roleMachine()
	for _, role := range repoRoles {
		allowed := make([]bool, len(role.GetAgents()))
		for i, a := range role.GetAgents() {
			allowed[i] = allowedHere(a, here)
		}
		// A repository role has no revision, no entries, no running agents, no change_id, and no only_worker.
		views = append(views, &leapmuxv1.MemoryRoleView{
			RoleId:      memory.RepositoryRoleID(role.GetName()),
			Role:        role,
			AllowedHere: allowed,
		})
	}
	return views, file
}
