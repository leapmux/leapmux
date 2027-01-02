package cmd

import (
	"fmt"
	"io"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/termsanitize"
)

type computerChanges struct {
	Appeared    []computerElementView `json:"appeared,omitempty"`
	Disappeared []computerElementView `json:"disappeared,omitempty"`
	Changed     []computerElementView `json:"changed,omitempty"`
	Notice      string                `json:"notice,omitempty"`
}

func (c *computerCall) diffSnapshot(gen uint64, preserve bool) (*leapmuxv1.InspectComputerResponse, error) {
	resp, err := c.inspect(&leapmuxv1.InspectComputerRequest{ExpectedSessionGeneration: gen, Query: &leapmuxv1.InspectComputerRequest_Snapshot{Snapshot: &leapmuxv1.ComputerRefsQuery{PreserveRefs: preserve}}})
	if err == nil && resp.GetSnapshot() == nil {
		return nil, missingComputerResult("the snapshot")
	}
	return resp, err
}

// Ignore changing refs. Match equal controls first so that inserting a duplicate label
// does not turn all its neighbors into changes.
func compareComputerSnapshots(before, after *leapmuxv1.ComputerSnapshot) *computerChanges {
	diff := &computerChanges{}
	partial := before.GetTruncated() || after.GetTruncated() || before.GetNotice() != "" || after.GetNotice() != ""
	if partial {
		diff.Notice = "The comparison is incomplete. A missing control can be outside the snapshot."
	}
	old := computerViews(before.GetElements(), computerElementViewOf)
	current := computerViews(after.GetElements(), computerElementViewOf)
	type identity struct{ app, role, label string }
	key := func(el computerElementView) identity { return identity{el.AppID, el.Role, el.Name} }
	counts := map[computerElementView]int{}
	groups := map[identity][]computerElementView{}
	for _, el := range old {
		el.RefID = ""
		counts[el]++
	}
	var pending []computerElementView
	for _, el := range current {
		noRef := el
		noRef.RefID = ""
		if counts[noRef] > 0 {
			counts[noRef]--
			continue
		}
		pending = append(pending, el)
	}
	for _, el := range old {
		el.RefID = ""
		if counts[el] > 0 {
			counts[el]--
			groups[key(el)] = append(groups[key(el)], el)
		}
	}
	for _, el := range pending {
		prior := groups[key(el)]
		if len(prior) == 0 {
			diff.Appeared = append(diff.Appeared, el)
			continue
		}
		groups[key(el)] = prior[1:]
		diff.Changed = append(diff.Changed, el)
	}
	for _, el := range old {
		k := key(el)
		if left := groups[k]; len(left) > 0 {
			diff.Disappeared = append(diff.Disappeared, left[0])
			groups[k] = left[1:]
		}
	}
	return diff
}

func (d *computerChanges) RenderText(w io.Writer) error {
	if err := writeComputerNotice(w, d.Notice); err != nil {
		return err
	}
	for _, group := range []struct {
		mark     string
		elements []computerElementView
	}{{"+", d.Appeared}, {"-", d.Disappeared}, {"~", d.Changed}} {
		for _, el := range group.elements {
			if _, err := fmt.Fprintf(w, "%s %s %s %q value=%q (%.0f,%.0f %.0fx%.0f)\n", group.mark, termsanitize.SingleLine(el.RefID), termsanitize.SingleLine(el.Role), el.Name, el.Value, el.Bounds.X, el.Bounds.Y, el.Bounds.Width, el.Bounds.Height); err != nil {
				return err
			}
		}
	}
	return nil
}
