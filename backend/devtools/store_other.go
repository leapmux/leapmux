//go:build !windows

package devtools

import "os"

func supportedSkillLink(_ string, info os.FileInfo) bool        { return info.Mode()&os.ModeSymlink != 0 }
func restoreSkillLink(target, path string, _ os.FileInfo) error { return os.Symlink(target, path) }
