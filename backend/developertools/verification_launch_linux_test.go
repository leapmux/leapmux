package developertools

import (
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLinuxVerificationBindsTheExecutableAcrossTheLastPathReplacement(t *testing.T) {
	_, account := newTestHost(t)
	path := filepath.Join(account.Home, "bash")
	testutil.WriteExecutable(t, path, "#!/bin/sh\nprintf 'approved executable'\n")
	evidence, err := executableEvidence(t.Context(), &inventory{}, path)
	require.NoError(t, err)
	target := shellVerification{
		executable: evidence,
		profile:    &shellProfile{installation: &pb.SetupShellInstallation{Shell: pb.SetupShell_SETUP_SHELL_BASH, Executable: path}},
		inputs:     []verificationProbeInput{{path: path, revision: evidence.revision, executable: true}},
	}
	cmd, file, err := prepareVerificationCommand(t.Context(), target, account, nil, nil)
	require.NoError(t, err)
	defer func() { _ = file.Close() }()
	require.NoError(t, target.recheck(t.Context()))
	require.NoError(t, os.Rename(path, path+".previous"))
	testutil.WriteExecutable(t, path, "#!/bin/sh\nprintf 'replacement executable'\n")

	output, err := cmd.Output()
	require.NoError(t, err)
	assert.Equal(t, "approved executable", string(output))
	assert.ErrorIs(t, target.recheck(t.Context()), ErrReviewChanged)
}
