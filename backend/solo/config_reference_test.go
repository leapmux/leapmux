package solo

import (
	"strings"
	"testing"

	hubconfig "github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
)

// The column "In solo and dev" of the Worker tables says "Yes" for exactly the
// options that the Worker of these modes takes.
func TestConfigReferenceStatesTheOptionsOfTheEmbeddedWorker(t *testing.T) {
	t.Parallel()
	documented := map[string]bool{}
	for _, heading := range []string{"### Worker options", "### Model catalog options", "### Browser options", "### Timeout and limit options", "### Worker SQLite options"} {
		for _, row := range testutil.ConfigReferenceTable(t, heading, "CLI flag", "In solo and dev") {
			if strings.HasPrefix(row["In solo and dev"], "Yes") {
				documented[testutil.FirstCodeSpan(row["CLI flag"])] = true
			}
		}
	}

	// The extra flags are the ones that the Hub alone does not register.
	flagsOf := func(opts hubconfig.LoadOptions) map[string]bool {
		set := pflag.NewFlagSet("test", pflag.ContinueOnError)
		hubconfig.NewFlags(opts).Register(set)
		names := map[string]bool{}
		set.VisitAll(func(flag *pflag.Flag) { names["--"+flag.Name] = true })
		return names
	}
	defined := flagsOf(hubconfig.LoadOptions{ExtraFlags: defaultExtraFlags()})
	for name := range flagsOf(hubconfig.LoadOptions{}) {
		delete(defined, name)
	}
	assert.Equal(t, defined, documented)
}
