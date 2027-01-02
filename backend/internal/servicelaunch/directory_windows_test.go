//go:build windows

package servicelaunch

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/leapmux/leapmux/lifecycle"
)

func TestDirectoryHeldDuringApproval(t *testing.T) {
	t.Parallel()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("the in-process helper needs an elevated account")
	}
	spec := windowsSpec(t, lifecycle.StartupBoot)
	dir := spec.DataDirectory
	replacement := dir + "-moved"
	op, err := prepareNativeOperation(t.Context(), spec.Executable, nativeOperationRequest{
		Spec: spec, Operation: nativeInstallService, Password: []byte("fixture"),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = op.Close() })
	if err := os.Rename(dir, replacement); err == nil {
		require.NoError(t, os.Rename(replacement, dir))
		t.Fatal("the approved directory could be replaced")
	}
	require.NoError(t, op.Close())
	require.NoError(t, os.Rename(dir, replacement))
	require.NoError(t, os.Rename(replacement, dir))
}

func TestServicePathSurvivesApproval(t *testing.T) {
	spec := windowsSpec(t, lifecycle.StartupBoot)
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "selected user"))
	expected := lifecycle.PathsOf(spec.DataDirectory).ServiceSpec
	request := nativeOperationRequest{Operation: nativeInstallService, Spec: spec}
	request.setSpecification()
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "approving user"))
	args := windowsServiceArgumentsAt(request.Spec, request.Specification)
	require.Equal(t, expected, args[len(args)-1])
}

func TestDirectoryHandleRejectsJunctionAndFile(t *testing.T) {
	t.Parallel()
	spec := windowsSpec(t, lifecycle.StartupBoot)
	dir := spec.DataDirectory
	link := filepath.Join(t.TempDir(), "link")
	cmd := exec.CommandContext(t.Context(), "cmd.exe", "/d", "/c", "mklink", "/J", link, dir)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))
	held, err := holdDataDirectory(link)
	if held != nil {
		_ = held.Close()
	}
	require.Error(t, err)
	file, err := os.CreateTemp(dir, "regular")
	require.NoError(t, err)
	defer func() { _ = file.Close() }()
	require.ErrorIs(t, verifyDataDirectory(windows.Handle(file.Fd()), file.Name()), errChangedData)
}

func TestPrepareRemovalWithMissingData(t *testing.T) {
	t.Parallel()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("the in-process helper needs an elevated account")
	}
	for _, operation := range []nativeOperation{nativeRemoveTask, nativeRemoveService} {
		t.Run(string(operation), func(t *testing.T) {
			kind := lifecycle.StartupBoot
			if operation == nativeRemoveTask {
				kind = lifecycle.StartupLogin
			}
			spec := windowsSpec(t, kind)
			spec.DataDirectory = filepath.Join(spec.DataDirectory, "missing", "data")
			spec.InstanceID = lifecycle.NewInstanceID(spec.AccountID, spec.Mode, spec.DataDirectory).String()
			request := nativeOperationRequest{Operation: operation, Spec: spec}
			prepared, err := prepareNativeOperation(t.Context(), spec.Executable, request)
			require.NoError(t, err)
			require.NoError(t, prepared.check())
			require.NoError(t, prepared.Close())
			require.NoDirExists(t, spec.DataDirectory)
		})
	}
}

func TestTaskPathSurvivesApproval(t *testing.T) {
	spec := windowsSpec(t, lifecycle.StartupLogin)
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "selected user"))
	expected := spec.RunArguments()
	for _, operation := range []nativeOperation{nativeInstallTask, nativePreparedInstallTask} {
		t.Run(string(operation), func(t *testing.T) {
			request := nativeOperationRequest{Operation: operation, Spec: spec}
			request.setSpecification()
			t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "approving user"))
			arguments := request.Spec.runArgumentsAt(request.Specification)
			require.Equal(t, expected, arguments)
			data, err := taskDefinitionXML(spec, windows.ComposeCommandLine(taskArguments(spec, arguments)))
			require.NoError(t, err)
			definition, err := parseWindowsTaskDefinition(string(data))
			require.NoError(t, err)
			identity := windowsTaskIdentity{Arguments: taskArguments(spec, arguments), PrincipalSID: spec.AccountID, TriggerSID: spec.AccountID}
			require.True(t, definition.matchesArguments(spec, identity, expected))
			require.False(t, definition.matches(spec, identity))
		})
	}
}

func TestHelperUsesOnlyLocalExecutableText(t *testing.T) {
	t.Parallel()
	local := filepath.Join(t.TempDir(), "leapmux.exe")
	for _, path := range []string{`\\server\share\leapmux.exe`, `\\?\C:\leapmux.exe`, `\\.\pipe\leapmux`, `C:relative.exe`, `C:\a\..\leapmux.exe`} {
		require.False(t, sameWindowsFile(path, path))
	}
	require.True(t, sameWindowsFile(local, local), "the helper must compare text without accessing the path")
}

func TestRemovalDoesNotNeedAMappedDataDrive(t *testing.T) {
	t.Parallel()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("only an elevated command uses the in-process helper")
	}
	dir := t.TempDir()
	if os.Getenv("LEAPMUX_TEST_SUBST") != "1" {
		t.Skip("only create a temporary drive in the disposable Windows guest")
	}
	const drive = "Y:"
	out, err := exec.CommandContext(t.Context(), "subst.exe", drive, dir).CombinedOutput()
	require.NoError(t, err, string(out))
	defer func() { require.NoError(t, exec.Command("subst.exe", drive, "/D").Run()) }()
	spec := windowsSpec(t, lifecycle.StartupBoot)
	spec.DataDirectory = filepath.Join(drive+"\\", "data")
	require.NoError(t, os.Mkdir(spec.DataDirectory, 0700))
	spec.InstanceID = lifecycle.NewInstanceID(spec.AccountID, spec.Mode, spec.DataDirectory).String()
	_, err = holdDataDirectory(spec.DataDirectory)
	require.ErrorIs(t, err, errDrive)
	request := nativeOperationRequest{Operation: nativeRemoveService, Spec: spec}
	prepared, err := prepareNativeOperation(t.Context(), spec.Executable, request)
	require.NoError(t, err)
	require.NoError(t, prepared.Close())
}

func TestWindowsServiceNeedsOnlyTraversal(t *testing.T) {
	t.Parallel()
	list := servicePrivileges()
	require.Equal(t, "SeChangeNotifyPrivilege", windows.UTF16ToString(list))
	require.Equal(t, []uint16{0, 0}, list[len(list)-2:])
	require.Len(t, list, len("SeChangeNotifyPrivilege")+2)
}

func TestRemovalNeverHoldsTheDataDirectory(t *testing.T) {
	t.Parallel()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("only an elevated command uses the in-process helper")
	}
	spec := windowsSpec(t, lifecycle.StartupBoot)
	op, err := prepareNativeOperation(t.Context(), spec.Executable, nativeOperationRequest{Operation: nativeRemoveService, Spec: spec})
	require.NoError(t, err)
	t.Cleanup(func() { _ = op.Close() })
	require.Nil(t, op.directory)
}
