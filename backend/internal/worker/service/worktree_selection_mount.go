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
