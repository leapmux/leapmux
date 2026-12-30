package cmd

import (
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/worker/repoidentity"
)

// ---------------------------------------------------------------------------
// Instructions, links, and settings
// ---------------------------------------------------------------------------

// memoryInstructions are the instructions of one level.
type memoryInstructions struct {
	Level    memoryLevelRef `json:"level"`
	Text     string         `json:"text"`
	Revision uint64         `json:"revision,omitempty"`
	ChangeID string         `json:"change_id,omitempty"`
	// level is the level that Level shows, for a change of the same one.
	level *leapmuxv1.MemoryLevel
}

func (i memoryInstructions) QuietLines() []string { return []string{i.Level.ref} }

func (m *memoryCall) instructionsOf(view *leapmuxv1.MemoryInstructionsView) memoryInstructions {
	level := view.GetInstructions().GetLevel()
	return memoryInstructions{Level: m.levelRef(level), Text: view.GetInstructions().GetText(), Revision: view.GetRevision(), ChangeID: view.GetChangeId(), level: level}
}

// instructions reads the instructions of a level. The ones of a role belong to the role. For a path, the
// result has the main key of its repository, which only the Worker knows.
func (m *memoryCall) instructions(level *leapmuxv1.MemoryLevel) (memoryInstructions, error) {
	if roleID := level.GetRoleId(); roleID != "" {
		dir := ""
		if memory.RepositoryRoleName(roleID) != "" {
			dir = m.defaultRoleDir()
		}
		roles, file, err := m.rolesInDir(dir)
		if err != nil {
			return memoryInstructions{}, err
		}
		role, err := findMemoryRole(roles, file, "id:"+roleID)
		return memoryInstructions{Level: m.levelRef(level), Text: role.GetRole().GetInstructions(), Revision: role.GetRevision(), ChangeID: role.GetChangeId()}, err
	}
	resp := &leapmuxv1.ListMemoryResponse{}
	if err := m.call(leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{Levels: []*leapmuxv1.MemoryLevel{level}}, resp); err != nil {
		return memoryInstructions{}, err
	}
	if found := resp.GetLevels(); len(found) == 1 {
		level = found[0]
	}
	// The answer also has the instructions of the linked repositories, and of each other remote of a clone.
	for _, view := range resp.GetInstructions() {
		if proto.Equal(view.GetInstructions().GetLevel(), level) {
			return m.instructionsOf(view), nil
		}
	}
	return memoryInstructions{Level: m.levelRef(level), level: level}, nil
}

func runMemoryInstructionsGet(inv *cli.Invocation) (any, error) {
	stated, err := readMemoryLevel(inv.Arg("level"))
	if err != nil {
		return nil, err
	}
	var result memoryInstructions
	err = withMemory(inv, func(m *memoryCall) error {
		level, err := m.level(stated, false)
		if err != nil {
			return err
		}
		result, err = m.instructions(level)
		if err == nil {
			m.noteOldCopy()
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if result.Text == "" {
		_ = inv.Printer.Notice("This level has no instructions.")
	}
	return result, nil
}

func runMemoryInstructionsEdit(inv *cli.Invocation) (any, error) {
	stated, err := readMemoryLevel(inv.Arg("level"))
	if err != nil {
		return nil, err
	}
	if stated.kind == levelRole {
		return nil, cli.Usagef("the instructions of a role belong to the role").WithHint("change them with: leapmux role edit <role> --instructions <text>")
	}
	hasText, clears := inv.HasArg("text") || inv.Changed("file"), boolFlag(inv, "clear")
	var text string
	var editor *cli.Editor
	switch {
	case hasText && clears:
		return nil, cli.Usagef("give a text or --clear, not both")
	case hasText:
		if text, err = inputText(inv, "text"); err != nil {
			return nil, err
		}
	case !clears:
		if !cli.Interactive(inv) {
			return nil, cli.Usagef("missing [text]").WithHint(`give the text, "-" to read stdin, --file, or --clear`)
		}
		if editor, err = cli.FindEditor(); err != nil {
			return nil, err
		}
	}
	var result any
	err = withMemory(inv, func(m *memoryCall) error {
		level, err := m.level(stated, true)
		if err != nil {
			return err
		}
		present, err := m.instructions(level)
		var offErr error
		if err != nil {
			if connect.CodeOf(err) == connect.CodeFailedPrecondition && m.inTab() && editor == nil {
				offErr = err
				present = memoryInstructions{Level: m.levelRef(level), level: level}
			} else {
				return err
			}
		}
		if editor != nil {
			if text, err = m.editText(editor, "leapmux-instructions.md", strings.TrimRight(present.Text+"\n", "\n")+"\n"); err != nil {
				return err
			}
			if strings.TrimSpace(text) == strings.TrimSpace(present.Text) {
				_ = inv.Printer.Notice("The text is the same, so nothing changed.")
				result = present
				return nil
			}
		}
		trimmed := strings.TrimSpace(text)
		resp := &leapmuxv1.SetMemoryInstructionsResponse{}
		if err := m.call(leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
			Level: present.level, ExpectedChangeId: present.ChangeID, Text: trimmed, ChangeId: newChangeID(),
		}, resp); err != nil {
			if offErr != nil && connect.CodeOf(err) == connect.CodeAborted {
				return offErr
			}
			if editor != nil {
				showUnsavedText(inv, trimmed)
			}
			return err
		}
		if resp.GetInstructions() == nil {
			result = memoryInstructions{Level: m.levelRef(present.level), Text: trimmed, level: present.level}
			return nil
		}
		result = m.instructionsOf(resp.GetInstructions())
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func validateRepositoryArgSyntax(inv *cli.Invocation, raw string) error {
	value := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), levelRepository+":"))
	if value == "" {
		return cli.Usagef("a repository is empty")
	}
	if !isRepositoryPath(value) {
		if key, _ := repoidentity.StatedKey(inv.Context, value); key == "" {
			return cli.Usagef("%q is neither a path nor the key of a repository", repoidentity.WithoutCredentials(value)).
				WithHint(`give a path, such as "repository:.", a key, such as "repository:github.com/acme/app", or the URL of the repository`)
		}
	}
	return nil
}

func (m *memoryCall) repositoryArgument(value string, store bool) (*leapmuxv1.MemoryLevel, error) {
	value = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(value), levelRepository+":"))
	if value == "" {
		return nil, cli.Usagef("a repository is empty")
	}
	return m.repositoryLevel(value, store)
}

func runMemoryLink(inv *cli.Invocation) (any, error) {
	for _, name := range []string{"repository-a", "repository-b"} {
		if err := validateRepositoryArgSyntax(inv, inv.Arg(name)); err != nil {
			return nil, err
		}
	}
	result := struct {
		Repositories []string `json:"repositories"`
	}{}
	err := withMemory(inv, func(m *memoryCall) error {
		request := &leapmuxv1.LinkMemoryRepositoriesRequest{ChangeId: newChangeID()}
		for _, name := range []string{"repository-a", "repository-b"} {
			level, err := m.repositoryArgument(inv.Arg(name), true)
			if err != nil {
				return err
			}
			request.Repositories = append(request.Repositories, level)
		}
		resp := &leapmuxv1.LinkMemoryRepositoriesResponse{}
		err := m.decide(leapmuxv1connect.WorkerMemoryServiceLinkMemoryRepositoriesProcedure, request, resp)
		result.Repositories = resp.GetRepositoryKeys()
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func runMemoryUnlink(inv *cli.Invocation) (any, error) {
	if err := validateRepositoryArgSyntax(inv, inv.Arg("repository")); err != nil {
		return nil, err
	}
	result := struct {
		Repository string `json:"repository"`
		Unlinked   bool   `json:"unlinked"`
	}{Unlinked: true}
	err := withMemory(inv, func(m *memoryCall) error {
		level, err := m.repositoryArgument(inv.Arg("repository"), false)
		if err != nil {
			return err
		}
		result.Repository = strings.TrimPrefix(m.levelRef(level).ref, levelRepository+":")
		return m.decide(leapmuxv1connect.WorkerMemoryServiceUnlinkMemoryRepositoryProcedure, &leapmuxv1.UnlinkMemoryRepositoryRequest{Repository: level, ChangeId: newChangeID()}, &leapmuxv1.UnlinkMemoryRepositoryResponse{})
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// memoryStatus is the result of `memory status`.
type memoryStatus struct {
	// Enabled is absent while the machine waits for its first copy, because it does not know the setting.
	Enabled *bool `json:"enabled,omitempty"`
	// AnsweredBy is the machine that gave this answer.
	AnsweredBy string               `json:"answered_by,omitempty"`
	Machines   []memoryMachineState `json:"machines"`
}

// memoryMachineState is where the copy of one machine stands.
type memoryMachineState struct {
	ID string `json:"id" table:"ID,short"`
	// Name is absent for an offline machine, because only the machine itself knows it.
	Name string `json:"name,omitempty" table:"NAME"`
	// State is "up_to_date", "gets_changes", "offline", "waits_for_copy", or "key_changed".
	State memoryMachineToken `json:"state" table:"MEMORY"`
	// OnlyCopy says that no other machine has the memory.
	OnlyCopy      bool   `json:"only_copy,omitempty"`
	LastContactAt string `json:"last_contact_at,omitempty"`
}

type memoryMachineToken struct {
	token, sentence string
}

func (t memoryMachineToken) MarshalJSON() ([]byte, error) { return []byte(strconv.Quote(t.token)), nil }

func (t memoryMachineToken) TextValue() string { return t.sentence }

// memoryKeepsChanges is how long the Hub keeps the changes for an offline machine. Later, the machine
// gets a full copy.
const memoryKeepsChanges = contracts.MemoryLimitsRecoverDays * 24 * time.Hour

func memoryMachineStateOf(machine *leapmuxv1.AccountStoreMachine, online bool, now time.Time) memoryMachineToken {
	switch {
	case machine.GetKeyChanged():
		return memoryMachineToken{"key_changed", "Its key changed, so it gets nothing"}
	case online && !machine.GetHasCopy():
		return memoryMachineToken{"waits_for_copy", "Waits for a copy"}
	case online && machine.GetUpToDate():
		return memoryMachineToken{"up_to_date", "Up to date"}
	case online:
		return memoryMachineToken{"gets_changes", "Gets the last changes…"}
	}
	away := "Offline"
	if machine.GetLastContactAt() == nil {
		return memoryMachineToken{"offline", away}
	}
	absence := now.Sub(machine.GetLastContactAt().AsTime())
	if days := int(absence / (24 * time.Hour)); days > 0 {
		away += " for " + pluralize(days, "day")
	}
	if absence > memoryKeepsChanges || !machine.GetHasCopy() {
		return memoryMachineToken{"offline", away + ". It gets a full copy when it is back."}
	}
	return memoryMachineToken{"offline", away + ". It gets the changes when it is back."}
}

func runMemoryStatus(inv *cli.Invocation) (any, error) {
	result := memoryStatus{Machines: []memoryMachineState{}}
	err := withMemory(inv, func(m *memoryCall) error {
		resp := &leapmuxv1.GetMemoryStateResponse{}
		if err := m.call(leapmuxv1connect.WorkerMemoryServiceGetMemoryStateProcedure, &leapmuxv1.GetMemoryStateRequest{}, resp); err != nil {
			return err
		}
		result.Enabled = m.knownEnabled(resp.GetState())
		result.AnsweredBy = m.ownName()
		workers, err := m.s.listAllWorkersCached(m.s.ctx)
		if err != nil {
			return err
		}
		var onlineIDs []string
		for _, worker := range workers {
			if worker.GetOnline() {
				onlineIDs = append(onlineIDs, worker.GetId())
			}
		}
		names := fetchWorkerNames(m.s.ctx, m.s.c, onlineIDs)
		for _, machine := range m.machine.store.GetMachines() {
			id := machine.GetWorkerId()
			result.Machines = append(result.Machines, memoryMachineState{
				ID: id, Name: names[id], State: memoryMachineStateOf(machine, slices.Contains(onlineIDs, id), time.Now()),
				OnlyCopy: machine.GetOnlyCopy(), LastContactAt: formatTime(machine.GetLastContactAt()),
			})
		}
		m.noteOldCopy()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// memorySettings is the result of a command that changes the settings.
type memorySettings struct {
	Enabled bool `json:"enabled"`
	// AgentsAtNextStart counts the running agents whose own memory changes at their next start.
	AgentsAtNextStart uint32 `json:"agents_at_next_start,omitempty"`
}

func (s memorySettings) RenderText(w io.Writer) error {
	lines := []string{"The shared memory is off."}
	if s.Enabled {
		lines[0] = "The shared memory is on."
		lines = append(lines, contracts.MemorySwitchText)
	}
	if text := countedAgents(s.AgentsAtNextStart, "The own memory of 1 running agent changes at its next start.", "The own memories of %d running agents change at their next start."); text != "" {
		lines = append(lines, text)
	}
	return writeMemoryLines(w, lines, 0, "")
}

func switchMemory(inv *cli.Invocation, enabled bool) (any, error) {
	var result memorySettings
	err := withMemory(inv, func(m *memoryCall) error {
		resp := &leapmuxv1.SetMemorySettingsResponse{}
		if err := m.call(leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, &leapmuxv1.SetMemorySettingsRequest{
			Enabled:  &enabled,
			ChangeId: newChangeID(),
		}, resp); err != nil {
			return err
		}
		result = memorySettings{
			Enabled:           resp.GetState().GetEnabled(),
			AgentsAtNextStart: m.agentsAtNextStart(resp.GetState()),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
