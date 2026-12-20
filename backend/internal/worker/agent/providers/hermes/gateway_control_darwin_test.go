package hermes

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGatewaySupervisor(t *testing.T) {
	t.Parallel()
	home := "/Users/test/.hermes"
	job := stockLaunchAgent(home)
	text := "gui/501/ai.hermes.gateway = {\npath = /Users/test/Library/LaunchAgents/ai.hermes.gateway.plist\nstate = running\nprogram = /usr/bin/osascript\narguments = {\n" + strings.Join(job, "\n") + "\n}\nenvironment = {\nHERMES_HOME => " + home + "\n}\npid = 125\nproperties = runatload | keepalive\nkeepalive = {\nsuccessful exit = false\n}\n}"
	pid, ok := matchLaunchAgent(text, "gui/501", home, job)
	require.True(t, ok)
	assert.Equal(t, 125, pid)
	for _, part := range []string{"successful exit = false", "HERMES_HOME =>", "--external-supervisor", "ai.hermes.gateway.plist", "state = running"} {
		_, ok := matchLaunchAgent(strings.ReplaceAll(text, part, "unknown"), "gui/501", home, job)
		assert.False(t, ok, part)
	}
}

func TestGatewaySupervisorAmbiguousJob(t *testing.T) {
	t.Parallel()
	home := "/Users/test/.hermes"
	args := stockLaunchAgent(home)
	text := "gui/501/ai.hermes.gateway = {\npath = " + launchAgentPath(home) + "\nstate = running\nprogram = /usr/bin/osascript\narguments = {\n" + strings.Join(args, "\n") + "\n}\nenvironment = {\nHERMES_HOME => " + home + "\n}\npid = 125\nkeepalive = {\nsuccessful exit = false\n}\n"
	for _, conflict := range []string{"program = /bin/sh", "state = stopped", "path = /different", "keepalive = {\nsuccessful exit = true\n}", "environment = {\nHERMES_HOME => /different\n}", "arguments = {\n--replace\n}"} {
		_, ok := matchLaunchAgent(text+conflict+"\n}", "gui/501", home, args)
		assert.False(t, ok, conflict)
	}
}
