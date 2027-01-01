package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/artifact"
)

// groupInput collects the content of one batch from paths or from a manifest.
type groupInput struct {
	// title and summary come from a manifest.
	title, summary string
	// directoryName is the name of the only path, when that is a directory. It is a
	// title for a new group, and no new title for a group that exists.
	directoryName string
	subgroups     []*leapmuxv1.ArtifactGroupSubgroupInput
	items         []*leapmuxv1.ArtifactGroupItemInput
	// bytes counts the content, so that a large directory fails before all of it is
	// in memory.
	bytes int64
}

func (g *groupInput) apply(batch *leapmuxv1.ArtifactGroupBatch) {
	batch.Title, batch.Summary, batch.Subgroups, batch.Items = g.title, g.summary, g.subgroups, g.items
}

func collectGroupInput(inv *cli.Invocation, paths []string) (*groupInput, error) {
	excludes, _ := inv.Command.Flags().GetStringSlice("exclude")
	for _, pattern := range excludes {
		if _, err := path.Match(pattern, ""); err != nil {
			return nil, cli.Usagef("--exclude %q is not a valid pattern", pattern)
		}
	}
	input := &groupInput{}
	switch {
	case inv.Changed("manifest") && len(paths) > 0:
		return nil, cli.Usagef("specify either paths or --manifest, not both")
	case inv.Changed("manifest") && inv.Changed("exclude"):
		return nil, cli.Usagef("--exclude applies to paths, not to --manifest")
	case inv.Changed("manifest") && inv.Changed("artifact"):
		return nil, cli.Usagef("specify either --artifact or --manifest, which has \"existingArtifactId\" for the same purpose")
	case inv.Changed("manifest"):
		if err := input.readManifest(inv.Stdin, stringFlag(inv, "manifest")); err != nil {
			return nil, err
		}
	case len(paths) == 0 && !inv.Changed("artifact"):
		return nil, cli.Usagef("specify the paths to publish, --manifest, or --artifact")
	default:
		if err := input.readPaths(paths, excludes); err != nil {
			return nil, err
		}
		if err := input.addExistingArtifacts(inv); err != nil {
			return nil, err
		}
	}
	if len(input.items) == 0 && len(input.subgroups) == 0 {
		return nil, cli.Usagef("the input holds no file to publish")
	}
	return input, nil
}

func (g *groupInput) readPaths(paths, excludes []string) error {
	for _, raw := range paths {
		if strings.TrimSpace(raw) == "" {
			return cli.Usagef("specify a non-empty path")
		}
		info, err := os.Stat(raw)
		if err != nil {
			return fmt.Errorf("read group input: %w", err)
		}
		absolute, err := filepath.Abs(raw)
		if err != nil {
			return fmt.Errorf("read group input: %w", err)
		}
		name := filepath.Base(absolute)
		if !info.IsDir() {
			if err := g.addFile(name, raw); err != nil {
				return err
			}
			continue
		}
		prefix := name
		if len(paths) == 1 {
			prefix, g.directoryName = "", name
		}
		root, err := filepath.EvalSymlinks(absolute)
		if err != nil {
			return fmt.Errorf("read group input: %w", err)
		}
		walker := groupDirectoryWalker{input: g, root: root, prefix: prefix, excludes: excludes}
		if err := walker.walk(""); err != nil {
			return err
		}
	}
	return nil
}

// addExistingArtifacts adds the artifacts of --artifact. An artifact without a path takes the
// file name of its newest version.
func (g *groupInput) addExistingArtifacts(inv *cli.Invocation) error {
	values, _ := inv.Command.Flags().GetStringArray("artifact")
	if len(values) == 0 {
		return nil
	}
	taken := make(map[string]string, len(values))
	for _, item := range g.items {
		taken[item.GetRelativePath()] = "a file"
	}
	peer, err := openLocalArtifactPublisher(inv)
	if err != nil {
		return err
	}
	call := localArtifactCall(inv, peer)
	for _, value := range values {
		id, groupPath, hasPath := strings.Cut(value, "=")
		id = strings.TrimSpace(id)
		if id == "" || (hasPath && groupPath == "") {
			return cli.Usagef("--artifact %q needs an artifact ID, or <id>=<path in the group>", value)
		}
		if !hasPath {
			head, err := resolveArtifactHeadRevision(call, artifactLibraryAddress(id))
			if err != nil {
				return artifactHintError(inv, err)
			}
			if groupPath = head.GetFileName(); groupPath == "" {
				return cli.Usagef("the artifact %s has no file name; give its path in the group with --artifact %s=<path>", id, id)
			}
		}
		if other, exists := taken[groupPath]; exists {
			return cli.Usagef("%s and the artifact %s have the same path %q; give another one with --artifact %s=<path>", other, id, groupPath, id)
		}
		taken[groupPath] = "the artifact " + id
		if err := g.addItem(&leapmuxv1.ArtifactGroupItemInput{RelativePath: groupPath, ExistingArtifactId: id}); err != nil {
			return err
		}
	}
	return nil
}

// addFile reads one file into an item. It leaves the kind to the Worker, which also
// checks that the content fits the extension.
func (g *groupInput) addFile(groupPath, file string) error {
	data, err := g.readFile(file)
	if err != nil {
		return err
	}
	return g.addItem(&leapmuxv1.ArtifactGroupItemInput{RelativePath: groupPath, Source: data, SourcePath: absolutePath(file)})
}

func absolutePath(file string) string {
	absolute, err := filepath.Abs(file)
	if err != nil {
		return ""
	}
	return absolute
}

func (g *groupInput) addItem(item *leapmuxv1.ArtifactGroupItemInput) error {
	if err := artifact.ValidateGroupPath(item.GetRelativePath()); err != nil {
		return cli.Usagef("%v", err)
	}
	g.items = append(g.items, item)
	if len(g.items) > contracts.MaxArtifactGroupItems {
		return cli.Usagef("an artifact group holds at most %d artifacts; exclude files or publish several groups", contracts.MaxArtifactGroupItems)
	}
	return nil
}

func (g *groupInput) readFile(file string) ([]byte, error) {
	data, err := regularfile.Read(file, contracts.MaxArtifactSourceBytes)
	switch {
	case errors.Is(err, regularfile.ErrNotRegular):
		return nil, cli.Usagef("%s is not a regular file", file)
	case errors.Is(err, regularfile.ErrTooLarge):
		return nil, cli.Usagef("%s exceeds the size limit of %d bytes for one artifact", file, contracts.MaxArtifactSourceBytes)
	case err != nil:
		return nil, fmt.Errorf("read group input: %w", err)
	case len(data) == 0:
		return nil, cli.Usagef("%s is empty, and an artifact needs content; leave it out with --exclude", file)
	}
	g.bytes += int64(len(data))
	if g.bytes > contracts.MaxArtifactGroupBatchBytes {
		return nil, groupBatchTooLarge()
	}
	return data, nil
}

func groupBatchTooLarge() error {
	return cli.Usagef("one publication holds at most %d bytes; publish some of the files first, and add the others with \"leapmux artifact group revise\"", contracts.MaxArtifactGroupBatchBytes)
}

// groupDirectoryWalker adds the content of one directory in a fixed order: in each
// directory the files first, then the directories, each sorted by name.
type groupDirectoryWalker struct {
	input    *groupInput
	root     string
	prefix   string
	excludes []string
}

func (w *groupDirectoryWalker) walk(relative string) error {
	entries, err := os.ReadDir(filepath.Join(w.root, filepath.FromSlash(relative)))
	if err != nil {
		return fmt.Errorf("read group input: %w", err)
	}
	var directories []string
	added := false
	for _, entry := range entries {
		child := path.Join(relative, entry.Name())
		if w.excluded(child) {
			continue
		}
		file := filepath.Join(w.root, filepath.FromSlash(child))
		if entry.Type()&fs.ModeSymlink != 0 {
			if file, err = w.resolveLink(file); err != nil {
				return err
			}
		} else if entry.IsDir() {
			directories = append(directories, child)
			continue
		}
		added = true
		if err := w.input.addFile(path.Join(w.prefix, child), file); err != nil {
			return err
		}
	}
	groupPath := path.Join(w.prefix, relative)
	if !added && len(directories) == 0 && groupPath != "" {
		if err := w.input.addSubgroup(&leapmuxv1.ArtifactGroupSubgroupInput{RelativePath: groupPath}); err != nil {
			return err
		}
	}
	for _, directory := range directories {
		if err := w.walk(directory); err != nil {
			return err
		}
	}
	return nil
}

func (g *groupInput) addSubgroup(subgroup *leapmuxv1.ArtifactGroupSubgroupInput) error {
	if err := artifact.ValidateGroupPath(subgroup.GetRelativePath()); err != nil {
		return cli.Usagef("%v", err)
	}
	g.subgroups = append(g.subgroups, subgroup)
	return nil
}

// resolveLink returns the file that a link refers to. A link that leaves the
// directory could publish a file that the user did not select, and a link to a
// directory could repeat content without end.
func (w *groupDirectoryWalker) resolveLink(link string) (string, error) {
	target, err := filepath.EvalSymlinks(link)
	if err != nil {
		return "", fmt.Errorf("read group input: %w", err)
	}
	relative, err := filepath.Rel(w.root, target)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", cli.Usagef("the symbolic link %s leaves %s; leave it out with --exclude", link, w.root)
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", fmt.Errorf("read group input: %w", err)
	}
	if info.IsDir() {
		return "", cli.Usagef("the symbolic link %s points at a directory; leave it out with --exclude", link)
	}
	return target, nil
}

// excluded matches a pattern without a slash against the name of the entry, and a
// pattern with a slash against its path below the directory.
func (w *groupDirectoryWalker) excluded(relative string) bool {
	name := path.Base(relative)
	if name == ".git" {
		return true
	}
	return slices.ContainsFunc(w.excludes, func(pattern string) bool {
		subject := name
		pattern = strings.TrimSuffix(pattern, "/")
		if strings.Contains(pattern, "/") {
			subject = relative
		}
		matched, _ := path.Match(pattern, subject)
		return matched
	})
}

type groupManifest struct {
	Title     string                  `json:"title"`
	Summary   string                  `json:"summary"`
	Items     []groupManifestItem     `json:"items"`
	Subgroups []groupManifestSubgroup `json:"subgroups"`
}

type groupManifestSubgroup struct {
	Path      string                  `json:"path"`
	Title     string                  `json:"title"`
	Summary   string                  `json:"summary"`
	Items     []groupManifestItem     `json:"items"`
	Subgroups []groupManifestSubgroup `json:"subgroups"`
}

type groupManifestItem struct {
	Path               string `json:"path"`
	File               string `json:"file"`
	Kind               string `json:"kind"`
	Title              string `json:"title"`
	Summary            string `json:"summary"`
	MediaType          string `json:"mediaType"`
	FileName           string `json:"fileName"`
	ExistingArtifactID string `json:"existingArtifactId"`
}

// maxGroupManifestBytes is far above the size of a manifest with the maximum number
// of artifacts, and keeps a wrong path from filling the memory.
const maxGroupManifestBytes = 4 * 1024 * 1024

func (g *groupInput) readManifest(stdin io.Reader, file string) error {
	var data []byte
	var err error
	directory := "."
	if file == "-" {
		data, err = regularfile.ReadAll(stdin, maxGroupManifestBytes)
	} else {
		data, err = regularfile.Read(file, maxGroupManifestBytes)
		directory = filepath.Dir(file)
	}
	if err != nil {
		return fmt.Errorf("read manifest: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var manifest groupManifest
	if err := decoder.Decode(&manifest); err != nil {
		return cli.Usagef("invalid manifest: %v", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return cli.Usagef("invalid manifest: it must hold one JSON object")
	}
	g.title, g.summary = manifest.Title, manifest.Summary
	return g.addManifestLevel(directory, "", manifest.Items, manifest.Subgroups)
}

func (g *groupInput) addManifestLevel(directory, prefix string, items []groupManifestItem, subgroups []groupManifestSubgroup) error {
	for _, item := range items {
		if err := g.addManifestItem(directory, prefix, item); err != nil {
			return err
		}
	}
	for _, subgroup := range subgroups {
		if subgroup.Path == "" {
			return cli.Usagef("invalid manifest: a subgroup needs a \"path\"")
		}
		if err := artifact.ValidateGroupPath(subgroup.Path); err != nil {
			return cli.Usagef("invalid manifest: %v", err)
		}
		groupPath := path.Join(prefix, subgroup.Path)
		if err := g.addSubgroup(&leapmuxv1.ArtifactGroupSubgroupInput{RelativePath: groupPath, Title: subgroup.Title, Summary: subgroup.Summary}); err != nil {
			return err
		}
		if err := g.addManifestLevel(directory, groupPath, subgroup.Items, subgroup.Subgroups); err != nil {
			return err
		}
	}
	return nil
}

func (g *groupInput) addManifestItem(directory, prefix string, item groupManifestItem) error {
	if (item.File == "") == (item.ExistingArtifactID == "") {
		return cli.Usagef("invalid manifest: an item needs either \"file\" or \"existingArtifactId\"")
	}
	name := item.Path
	if name == "" {
		if item.File == "" {
			return cli.Usagef("invalid manifest: an item with \"existingArtifactId\" needs a \"path\"")
		}
		name = filepath.Base(item.File)
	}
	// Validate before the join, which would remove a ".." without a message.
	if err := artifact.ValidateGroupPath(name); err != nil {
		return cli.Usagef("invalid manifest: %v", err)
	}
	input := &leapmuxv1.ArtifactGroupItemInput{
		RelativePath: path.Join(prefix, name), Title: item.Title, Summary: item.Summary,
		MediaType: item.MediaType, FileName: item.FileName, ExistingArtifactId: item.ExistingArtifactID,
	}
	if item.Kind != "" {
		kind, err := parseArtifactKindToken(item.Kind)
		if err != nil {
			return err
		}
		input.Kind = kind
	}
	if item.File != "" {
		file := item.File
		if !filepath.IsAbs(file) {
			file = filepath.Join(directory, file)
		}
		data, err := g.readFile(file)
		if err != nil {
			return err
		}
		input.Source, input.SourcePath = data, absolutePath(file)
	}
	return g.addItem(input)
}
