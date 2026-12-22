package providerkit

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// PlanReadLimit is the longest plan file that ReadPlanFile reads, in bytes.
const PlanReadLimit = 1 << 20

// SavePlan saves plan as the current plan of the agent of sink: its file, and its title. A provider
// calls this before it publishes the request for the approval of plan. The Worker ends the link to a
// saved plan that is not the plan of the request (agent.RequestedPlan). So a blank plan, which saves
// nothing here, does not leave an older plan as the current one.
func SavePlan(sink agent.PlanServices, plan string) {
	if strings.TrimSpace(plan) == "" {
		return
	}
	compressed, compression := msgcodec.Compress([]byte(plan))
	sink.UpdatePlan(compressed, compression, ExtractPlanTitle(plan))
}

// ReadPlanFile reads the plan file that a runtime states for its approval request.
func ReadPlanFile(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("the request states no plan file")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("the plan file is no regular file")
	}
	plan, err := io.ReadAll(io.LimitReader(file, PlanReadLimit+1))
	if err != nil {
		return "", err
	}
	if len(plan) > PlanReadLimit {
		return "", errors.New("the plan file is too long")
	}
	return string(plan), nil
}
