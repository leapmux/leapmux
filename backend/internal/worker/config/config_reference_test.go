package config

import (
	"fmt"
	"testing"
	"time"

	internalconfig "github.com/leapmux/leapmux/internal/config"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
)

// The configuration reference lists every option of the Worker with its flag
// and its default, and no option that the Worker does not have.
func TestConfigReferenceListsEveryWorkerOption(t *testing.T) {
	t.Parallel()
	type option struct{ flag, fallback string }
	documented := map[string]option{}
	for _, heading := range []string{"### Worker options", "### Model catalog options", "### Browser options", "### Timeout and limit options", "### Worker SQLite options"} {
		for _, row := range testutil.ConfigReferenceTable(t, heading, "Config key", "CLI flag", "Default") {
			key := testutil.FirstCodeSpan(row["Config key"])
			documented[key] = option{testutil.FirstCodeSpan(row["CLI flag"]), testutil.FirstCodeSpan(row["Default"])}
		}
	}

	defined := map[string]option{}
	for _, fd := range workerFlagDefs(func(string) string { return "" }) {
		if fd.koanfKey == "" {
			continue
		}
		fallback := fmt.Sprint(fd.value)
		if duration, ok := fd.value.(time.Duration); ok {
			fallback = internalconfig.FormatDuration(duration)
		}
		if fd.koanfKey == "data_dir" {
			// The directory differs on Windows. The page gives the Unix default.
			fallback = documented[fd.koanfKey].fallback
			assert.NotEmpty(t, fallback)
		}
		defined[fd.koanfKey] = option{"--" + fd.name, fallback}
	}
	assert.Equal(t, defined, documented)
}
