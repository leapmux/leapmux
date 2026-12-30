package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// The two files of a run.
const (
	infoFile    = "run.json"
	resultsFile = "results.jsonl"
)

// runInfo is the content of run.json. It proves that a later call measures the same texts.
type runInfo struct {
	Checksum string   `json:"checksum"`
	Without  []string `json:"without,omitempty"`
}

// The two kinds of a record.
const (
	eventStart = "start"
	eventEnd   = "end"
)

// record is a line of results.jsonl. A session has one before it starts and one at its end, so a crash
// loses no cost.
type record struct {
	Event   string `json:"event"`
	Session string `json:"session"`
	// EstimateUSD belongs to a start.
	EstimateUSD float64 `json:"estimate_usd,omitempty"`

	// The others belong to an end. CostUSD is absent when nobody knows the cost.
	CostUSD *float64 `json:"cost_usd,omitempty"`
	Seconds int      `json:"seconds,omitempty"`
	// Failure says why the session gave no result. The next call repeats such a session.
	Failure string `json:"failure,omitempty"`
	// Wrong has a reason for each expectation that the program did not meet.
	Wrong []string `json:"wrong,omitempty"`
}

// journal is results.jsonl of one run.
type journal struct {
	mu      sync.Mutex
	path    string
	records []record
}

// openJournal reads the records of a run. The file can be absent.
func openJournal(folder string) (*journal, error) {
	j := &journal{path: filepath.Join(folder, resultsFile)}
	raw, err := os.ReadFile(j.path)
	if errors.Is(err, fs.ErrNotExist) {
		return j, nil
	}
	if err != nil {
		return nil, err
	}
	for line := range bytes.Lines(raw) {
		if line = bytes.TrimSpace(line); len(line) == 0 {
			continue
		}
		var r record
		if json.Unmarshal(line, &r) != nil {
			// A crash cut the line. The start of a session still counts. After a cut end, the start stands
			// there without an end, and that counts already.
			if bytes.HasPrefix(line, []byte(`{"event":"`+eventEnd)) {
				continue
			}
			r = record{Event: eventStart}
		}
		j.records = append(j.records, r)
	}
	return j, nil
}

// add writes a record to the file before it counts.
func (j *journal) add(r record) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(j.path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if info, err := file.Stat(); err == nil && info.Size() > 0 {
		last := make([]byte, 1)
		if _, err := file.ReadAt(last, info.Size()-1); err == nil && last[0] != '\n' {
			line = append([]byte{'\n'}, line...) // A crash cut the last line.
		}
	}
	_, err = file.Write(append(line, '\n'))
	if err := errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("write %s: %w", j.path, err)
	}
	j.records = append(j.records, r)
	return nil
}

// spent is what sessions used.
type spent struct {
	sessions int
	costUSD  float64
}

// spent counts each session that started. One without an end, or without a cost at its end, counts with
// its estimate.
func (j *journal) spent() spent {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out spent
	open := map[string]float64{}
	for _, r := range j.records {
		switch r.Event {
		case eventStart:
			out.sessions++
			out.costUSD += r.EstimateUSD
			open[r.Session] = r.EstimateUSD
		case eventEnd:
			if r.CostUSD != nil {
				out.costUSD += *r.CostUSD - open[r.Session]
			}
		}
	}
	return out
}

// results returns the last end of each session that gave a result.
func (j *journal) results() map[string]record {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := map[string]record{}
	for _, r := range j.records {
		if r.Event == eventEnd && r.Failure == "" {
			out[r.Session] = r
		}
	}
	return out
}

// estimate returns the expected cost of the next session of a program: the mean cost of the finished ones,
// and before the first one the number of the data file.
func (j *journal) estimate(p programData) float64 {
	sum, n := 0.0, 0
	for session, r := range j.results() {
		if strings.HasPrefix(session, p.label()+"/") && r.CostUSD != nil {
			sum, n = sum+*r.CostUSD, n+1
		}
	}
	if n == 0 {
		return p.EstimatedCostUSD
	}
	return sum / float64(n)
}

// journalsOf returns the journal of each run in a folder, by the name of the run.
func journalsOf(folder string) (map[string]*journal, error) {
	entries, err := os.ReadDir(folder)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	out := map[string]*journal{}
	for _, entry := range entries {
		// Another folder can stand there also, and it is no run.
		if _, err := os.Stat(filepath.Join(folder, entry.Name(), infoFile)); err != nil {
			continue
		}
		if out[entry.Name()], err = openJournal(filepath.Join(folder, entry.Name())); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func readInfo(folder string) (*runInfo, error) {
	raw, err := os.ReadFile(filepath.Join(folder, infoFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	info := &runInfo{}
	if err := json.Unmarshal(raw, info); err != nil {
		return nil, fmt.Errorf("read %s of %s: %w", infoFile, folder, err)
	}
	return info, nil
}
