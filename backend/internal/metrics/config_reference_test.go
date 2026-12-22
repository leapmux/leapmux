package metrics

import (
	"regexp"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// descPattern reads the name and the labels of a metric from the text of its
// description. The Prometheus client exports neither of them in another way.
var descPattern = regexp.MustCompile(`^Desc\{fqName: "([^"]+)",.*variableLabels: \{([^}]*)\}\}$`)

// The configuration reference lists every metric of LeapMux with its labels,
// and no metric that LeapMux does not have.
func TestConfigReferenceListsEveryMetric(t *testing.T) {
	t.Parallel()
	documented := map[string]string{}
	for _, heading := range []string{
		"### HTTP and RPC metrics",
		"### Runtime and WebSocket activity metrics",
		"### User-event sync metrics",
		"### Outbound queue pool metrics",
		"### Connection and admission refusal metrics",
	} {
		for _, row := range testutil.ConfigReferenceTable(t, heading, "Metric", "Labels") {
			labels := strings.NewReplacer("`", "", " ", "", "—", "").Replace(row["Labels"])
			documented[testutil.FirstCodeSpan(row["Metric"])] = labels
		}
	}

	registry, ok := prometheus.DefaultRegisterer.(*prometheus.Registry)
	require.True(t, ok)
	descriptions := make(chan *prometheus.Desc)
	go func() {
		registry.Describe(descriptions)
		close(descriptions)
	}()
	defined := map[string]string{}
	for description := range descriptions {
		match := descPattern.FindStringSubmatch(description.String())
		require.NotNil(t, match, "%s", description)
		if strings.HasPrefix(match[1], "leapmux_") {
			defined[match[1]] = match[2]
		}
	}
	assert.Equal(t, defined, documented)
}
