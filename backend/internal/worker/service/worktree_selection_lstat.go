package service

import "os"

func verifyWorktreeDirectory(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errSelectedWorktreeNotDirectory
	}
	return info, nil
}

func knownDirectory(path string) (worktreeDirectoryID, error) {
	dir, err := worktreeDirectoryIdentity(path)
	if err == nil && !dir.known() {
		err = errSelectedWorktreeUnproved
	}
	return dir, err
}
