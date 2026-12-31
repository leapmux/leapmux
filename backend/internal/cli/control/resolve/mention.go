package resolve

import (
	"context"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/mentions"
)

func (l Listing) byMentionURI(ctx context.Context, kind Kind, raw string) (Target, error) {
	parsed, err := mentions.Parse(raw)
	if err != nil {
		return Target{}, cli.Usagef("invalid mention URI %q: %v", raw, err)
	}
	if !mentionKindMatches(kind, parsed) {
		return Target{}, cli.Usagef("mention URI %q has kind %q, which cannot select a %s", raw, parsed.Kind, kind)
	}
	workerHint := parsed.Params["worker"]
	if isCompleteTargetID(kind, parsed.ID) {
		return Target{ID: parsed.ID, WorkerID: workerHint}, nil
	}
	got, err := l.byIDOnly(ctx, kind, parsed.ID)
	if err != nil {
		return Target{}, err
	}
	if got.WorkerID == "" && workerHint != "" {
		got.WorkerID = workerHint
	}
	return got, nil
}

func mentionKindMatches(kind Kind, m mentions.Mention) bool {
	switch kind {
	case KindTab:
		return m.Kind == "tab" || m.Kind == "agent" || m.Kind == "terminal" || m.Kind == "browser"
	case KindAgent:
		return m.Kind == "agent" || (m.Kind == "tab" && m.Params["kind"] == "agent")
	case KindTerminal:
		return m.Kind == "terminal" || (m.Kind == "tab" && m.Params["kind"] == "terminal")
	case KindWorkspace:
		return m.Kind == "workspace"
	case KindWorker:
		return m.Kind == "worker"
	default:
		return false
	}
}
