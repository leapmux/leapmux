package pathutil

import "strings"

// WindowsPathExtensions parses a Windows PATHEXT value into deduplicated,
// lowercase extensions (each starting with "." and free of invalid Windows
// filename characters) in precedence order. Empty or invalid-only input
// falls back to the standard Windows defaults (.com, .exe, .bat, .cmd).
func WindowsPathExtensions(raw string) []string {
	var exts []string
	seen := make(map[string]struct{})
	for part := range strings.SplitSeq(raw, ";") {
		ext := strings.TrimSpace(part)
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		if len(ext) <= 1 || strings.ContainsAny(ext, `/\:*?"<>|`) {
			continue
		}
		lower := strings.ToLower(ext)
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		exts = append(exts, lower)
	}
	if len(exts) == 0 {
		return []string{".com", ".exe", ".bat", ".cmd"}
	}
	return exts
}
