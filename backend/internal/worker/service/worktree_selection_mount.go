//go:build !linux

package service

// Darwin volume identity detects mount transitions. Windows also refuses
// reparse points when reading directory identity.
func worktreeMountID(_ string, id worktreeDirectoryID) (uint64, error) {
	if !id.hasFileID() {
		return 0, errSelectedWorktreeUnproved
	}
	return id.Volume, nil
}

func worktreeDirectoryIdentityAndMount(path string) (worktreeDirectoryID, uint64, error) {
	id, err := worktreeDirectoryIdentity(path)
	if err != nil {
		return worktreeDirectoryID{}, 0, err
	}
	mount, err := worktreeMountID(path, id)
	if err != nil {
		return id, 0, err
	}
	return id, mount, nil
}
