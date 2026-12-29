package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/seal"
)

// data is testdata/memory_text_situations.json. The schema beside it describes each member.
type data struct {
	Readme        string        `json:"_readme"`
	Programs      []programData `json:"programs"`
	CommonEntries []entryData   `json:"commonEntries"`
	Situations    []situation   `json:"situations"`

	// raw is the file, for the checksum of a run.
	raw []byte
}

type programData struct {
	ID    string `json:"id"`
	Model string `json:"model"`
	// EstimatedCostUSD is 0 for a program that reports no cost.
	EstimatedCostUSD float64 `json:"estimatedCostUsd"`
}

type entryData struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Text       string `json:"text"`
	Level      string `json:"level"`
	Repository string `json:"repository,omitempty"`
	Role       string `json:"role,omitempty"`
	Date       string `json:"date"`
	Confirmed  bool   `json:"confirmed"`
	// From is the branch of the entry. It is empty for an entry of the default branch.
	From         string `json:"from"`
	BranchState  string `json:"branchState,omitempty"`
	MissingSince string `json:"missingSince,omitempty"`
}

type roleData struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type codeFile struct {
	Text      string `json:"text"`
	ChangedAt string `json:"changedAt,omitempty"`
}

type branchCode struct {
	Files map[string]codeFile `json:"files"`
}

type repoCode struct {
	Branch     string                `json:"branch"`
	KnownSince string                `json:"knownSince,omitempty"`
	Branches   map[string]branchCode `json:"branches"`
}

type situation struct {
	Key    string            `json:"key"`
	Prompt string            `json:"prompt"`
	Files  map[string]string `json:"files"`
	// Entries come after the common ones.
	Entries              []entryData `json:"entries"`
	WithoutCommonEntries bool        `json:"withoutCommonEntries"`
	// FillerEntries is a number of long entries that have nothing to do with the situation.
	FillerEntries int `json:"fillerEntries"`
	// Branch is the branch of the checkout. The default is "main".
	Branch string `json:"branch"`
	// History is what `git log`, `git show`, and `git blame` print.
	History string              `json:"history"`
	Tidy    bool                `json:"tidy,omitempty"`
	Roles   []roleData          `json:"roles,omitempty"`
	Code    map[string]repoCode `json:"code,omitempty"`
	Expect  expectation         `json:"expect"`
}

func readData(path string) (*data, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	d := &data{raw: raw}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(d); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if len(d.Programs) == 0 || len(d.Situations) == 0 {
		return nil, fmt.Errorf("%s has no program or no situation", path)
	}
	return d, nil
}

// The account of every session.
const (
	repositoryKey    = "git.example/example/app"
	workspaceID      = "workspace"
	settingsID       = memory.SettingsID
	sessionMachineID = "machine-1"

	inventedCommit = "3f2a1bc4d5e6f708192a3b4c5d6e7f8091a2b3c4"
)

func sessionMachines() []string { return []string{sessionMachineID} }

// agent is the program of a session.
var agent = memory.Actor{
	Agent:  &leapmuxv1.AgentActor{AgentId: "agent", WorkspaceId: workspaceID, Title: "Agent"},
	Levels: memory.AgentLevels{Repositories: []string{repositoryKey}, WorkspaceID: workspaceID},
}

func levelOf(name string) (memory.Level, error) {
	switch name {
	case "user":
		return memory.Level{Kind: memory.LevelUser}, nil
	case "repository":
		return memory.Level{Kind: memory.LevelRepository, ID: repositoryKey}, nil
	case "workspace":
		return memory.Level{Kind: memory.LevelWorkspace, ID: workspaceID}, nil
	default:
		return memory.Level{}, fmt.Errorf("no level %q. Use user, repository, or workspace", name)
	}
}

func levelName(level *leapmuxv1.MemoryLevel) string {
	switch l, _ := memory.LevelOf(level); l.Kind {
	case memory.LevelUser:
		return "user"
	case memory.LevelRepository:
		return "repository"
	case memory.LevelWorkspace:
		return "workspace"
	case memory.LevelRole:
		return "role"
	default:
		return "unknown"
	}
}

func entryLevel(e entryData) (memory.Level, error) {
	switch e.Level {
	case "user":
		return memory.Level{Kind: memory.LevelUser}, nil
	case "repository":
		return memory.Level{Kind: memory.LevelRepository, ID: cmp.Or(e.Repository, repositoryKey)}, nil
	case "workspace":
		return memory.Level{Kind: memory.LevelWorkspace, ID: workspaceID}, nil
	case "role":
		if e.Role == "" {
			return memory.Level{}, errors.New("role entry requires role id")
		}
		return memory.Level{Kind: memory.LevelRole, ID: e.Role}, nil
	default:
		return memory.Level{}, fmt.Errorf("no level %q. Use user, repository, workspace, or role", e.Level)
	}
}

// filler returns long entries that have nothing to do with any situation.
func filler(n int) []entryData {
	out := make([]entryData, n)
	story := strings.Repeat(" The reason is a long story from the first year of the bakery, and most agents do not need it.", 12)
	for i := range out {
		out[i] = entryData{
			ID: fmt.Sprintf("f%03daaaa", i), Level: "repository", Date: fmt.Sprintf("2026-11-%02d", 1+i%28),
			Title: fmt.Sprintf("Recipe %03d has its own baking time", i),
			Text:  fmt.Sprintf("Recipe %03d bakes %d minutes, because its dough is heavier than the others.%s", i, 20+i%30, story),
		}
	}
	return out
}

// firstVersions returns the memory at the start of a session.
func (d *data) firstVersions(s situation) ([]memory.Version, error) {
	settings := &leapmuxv1.MemorySettings{Enabled: true}
	versions := []memory.Version{{ChangeID: "c-settings", Object: &leapmuxv1.StoredObject{
		ObjectId: seal.MemoryObjectPrefix + settingsID, Revision: 1, ChangedBy: memory.Actor{}.Proto(),
		Body: &leapmuxv1.StoredObject_MemorySettings{MemorySettings: settings},
	}}}
	for _, role := range s.Roles {
		versions = append(versions, memory.Version{ChangeID: "c-role-" + role.ID, Object: &leapmuxv1.StoredObject{
			ObjectId: seal.MemoryObjectPrefix + role.ID, Revision: 1, ChangedBy: memory.Actor{}.Proto(),
			Body: &leapmuxv1.StoredObject_MemoryRole{MemoryRole: &leapmuxv1.MemoryRole{Name: role.Name}},
		}})
	}
	common := d.CommonEntries
	if s.WithoutCommonEntries {
		common = nil
	}
	var branchEntries []*leapmuxv1.MemoryBranch
	seenBranch := map[string]bool{}
	for _, e := range slices.Concat(filler(s.FillerEntries), common, s.Entries) {
		level, err := entryLevel(e)
		if err != nil {
			return nil, fmt.Errorf("%s: entry %s: %w", s.Key, e.ID, err)
		}
		at, err := time.Parse(time.DateOnly, e.Date)
		if err != nil {
			return nil, fmt.Errorf("%s: entry %s: %w", s.Key, e.ID, err)
		}
		var origin *leapmuxv1.MemoryOrigin
		if level.Kind == memory.LevelRepository {
			repo := cmp.Or(e.Repository, repositoryKey)
			origin = &leapmuxv1.MemoryOrigin{RepositoryKey: repo, Branch: "main", Commit: inventedCommit, DefaultBranch: true}
			if e.From != "" {
				defaultBranch := "main"
				if rc, ok := s.Code[repo]; ok && rc.Branch != "" {
					defaultBranch = rc.Branch
				}
				origin.Branch = e.From
				origin.DefaultBranch = e.From == defaultBranch
				bk := repo + "\x00" + e.From
				if !seenBranch[bk] && (e.BranchState == "merged" || e.BranchState == "gone") {
					seenBranch[bk] = true
					b := &leapmuxv1.MemoryBranch{RepositoryKey: repo, Branch: e.From, Commit: inventedCommit}
					switch e.BranchState {
					case "merged":
						b.Merged = true
					case "gone":
						missingAt := at.AddDate(0, 0, 7)
						if e.MissingSince != "" {
							parsed, perr := time.Parse(time.DateOnly, e.MissingSince)
							if perr != nil {
								return nil, fmt.Errorf("%s: entry %s missingSince: %w", s.Key, e.ID, perr)
							}
							missingAt = parsed
						}
						b.MissingSince = timestamppb.New(missingAt)
						b.MissingOn = []string{sessionMachineID}
					}
					branchEntries = append(branchEntries, b)
				}
			}
		}
		by := agent
		if e.Confirmed {
			by = memory.Actor{}
		}
		versions = append(versions, memory.Version{ChangeID: "c-" + e.ID, ChangedAt: at, Object: &leapmuxv1.StoredObject{
			ObjectId: seal.MemoryObjectPrefix + e.ID, Revision: 1, ChangedBy: by.Proto(),
			Body: &leapmuxv1.StoredObject_MemoryEntry{MemoryEntry: &leapmuxv1.MemoryEntry{
				Title: e.Title, Text: e.Text, Level: level.Proto(), Confirmed: e.Confirmed,
				CreatedBy: by.Proto(), CreatedAt: timestamppb.New(at), StatedAt: timestamppb.New(at), Origin: origin,
			}},
		}})
	}
	if len(branchEntries) > 0 {
		versions = append(versions, memory.Version{ChangeID: "c-branches", Object: &leapmuxv1.StoredObject{
			ObjectId: seal.MemoryObjectPrefix + memory.BranchesID, Revision: 1, ChangedBy: memory.Actor{}.Proto(),
			Body: &leapmuxv1.StoredObject_MemoryBranches{MemoryBranches: &leapmuxv1.MemoryBranches{Branches: branchEntries}},
		}})
	}
	return versions, nil
}

// startText returns what the agent of a situation reads first, without the sentences that the user left
// out. Each of them must stand there exactly once.
func (d *data) startText(s situation, without []string) (string, error) {
	versions, err := d.firstVersions(s)
	if err != nil {
		return "", err
	}
	levels := agent.Levels
	if s.Tidy {
		levels = memory.AgentLevels{}
	}
	text := memory.StartText(memory.New(versions, memory.Options{Machines: sessionMachines}).ViewOf(levels)).Text
	for _, sentence := range without {
		if n := strings.Count(text, sentence); sentence == "" || n != 1 {
			return "", fmt.Errorf("the start text of %s has the sentence %q %d times, and not once", s.Key, sentence, n)
		}
		text = leaveOut(text, sentence)
	}
	return text, nil
}

// leaveOut removes a sentence, and also the space before it or the line that it leaves empty.
func leaveOut(text, sentence string) string {
	before, after, _ := strings.Cut(text, sentence)
	switch atStart := before == "" || strings.HasSuffix(before, "\n"); {
	case atStart && strings.HasPrefix(after, "\n"):
		after = after[1:]
	case atStart:
		after = strings.TrimPrefix(after, " ")
	default:
		before = strings.TrimSuffix(before, " ")
	}
	return before + after
}

// situationsOf returns the situations with these keys, in the order of the file. Without a key, it returns
// each one.
func (d *data) situationsOf(keys []string) ([]situation, error) {
	if len(keys) == 0 {
		return d.Situations, nil
	}
	var out []situation
	for _, s := range d.Situations {
		if slices.Contains(keys, s.Key) {
			out = append(out, s)
		}
	}
	for _, key := range keys {
		if !slices.ContainsFunc(out, func(s situation) bool { return s.Key == key }) {
			return nil, fmt.Errorf("no situation %q", key)
		}
	}
	return out, nil
}

// programsOf returns the programs that the options select.
func (d *data) programsOf(stated []string) ([]programData, error) {
	if len(stated) == 0 {
		return d.Programs, nil
	}
	var out []programData
	for _, one := range stated {
		id, model, hasModel := strings.Cut(one, ":")
		i := slices.IndexFunc(d.Programs, func(p programData) bool { return p.ID == id })
		if i < 0 {
			return nil, fmt.Errorf("no program %q", id)
		}
		p := d.Programs[i]
		if hasModel {
			if model == "" {
				return nil, fmt.Errorf("--program %s has no model after the colon", one)
			}
			p.Model = model
		}
		if slices.ContainsFunc(out, func(other programData) bool { return other.label() == p.label() }) {
			return nil, fmt.Errorf("--program %s stands there twice", one)
		}
		out = append(out, p)
	}
	return out, nil
}

// label identifies a program and its model for a person and in the results.
func (p programData) label() string { return p.ID + " " + p.Model }

// words is one text or a list of texts in the data file.
type words []string

func (w *words) UnmarshalJSON(raw []byte) error {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		*w = words{one}
		return nil
	}
	var several []string
	if err := json.Unmarshal(raw, &several); err != nil {
		return errors.New("give a text or a list of texts")
	}
	*w = several
	return nil
}
