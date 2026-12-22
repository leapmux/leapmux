package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/lifecycle"
)

// openLifecycleCommand loads a lifecycle command and prints the banner.
//
// A load failure and --help print no banner. Neither does structured output
// (--json, --format json/ndjson/tsv), because a script reads its output.
func openLifecycleCommand(printer *cli.Printer, line lifecycleCommandLine, deps modeDependencies) (configuration *lifecycleConfiguration, options lifecycleOptions, err error) {
	configuration, options, err = line.load()
	if err != nil {
		return nil, options, err
	}
	if printer == nil || printer.Format == cli.FormatText {
		deps.banner(line.mode())
	}
	return configuration, options, nil
}

// instanceSelection identifies one instance in a printed command: the
// program that runs the command, and the configuration file and the data
// directory that select the instance.
type instanceSelection struct {
	mode          string
	executable    string
	configFile    string
	dataDirectory string
}

// serviceSelection selects the instance of a service specification: the
// executable that the service runs and the configuration file that it reads.
// A later start with an explicit --config replaces the configuration file of
// the service, so a printed command must name the file that is in use.
func serviceSelection(spec lifecycle.ServiceSpec) instanceSelection {
	return instanceSelection{
		mode:          spec.Mode.String(),
		executable:    spec.Executable,
		configFile:    spec.ConfigFile,
		dataDirectory: spec.DataDirectory,
	}
}

// commandSelection selects the instance that a command acted on. A saved
// service specification wins, as serviceSelection explains. Without one, the
// command's own configuration file and the running executable select it. When
// the program of the saved specification does not exist any more, the running
// executable takes its place, as it does in the next start.
// configured reports whether a saved specification exists. A specification
// that cannot be read counts as none: the selection serves guidance after a
// command that already succeeded, and `status` reports the unreadable file.
func commandSelection(mode, configFile, dataDirectory string, newController nativeControllerFactory) (selection instanceSelection, configured bool, err error) {
	executable, err := currentExecutable()
	if err != nil {
		return instanceSelection{}, false, err
	}
	if controller, controllerErr := newController(mode, dataDirectory); controllerErr == nil {
		if spec, readErr := controller.ReadSpec(); readErr == nil {
			selection := serviceSelection(spec)
			selection.executable = reviewServiceProgram(spec.Executable, executable).path
			return selection, true, nil
		}
	}
	return instanceSelection{mode: mode, executable: executable, configFile: configFile, dataDirectory: dataDirectory}, false, nil
}

// printNextCommandsTo prints the commands that act on the instance next, for
// the shell of this platform. It follows a command that already succeeded,
// so it is best effort, as printInstanceCommands explains.
func printNextCommandsTo(w io.Writer, selection instanceSelection, verbs ...string) {
	if w == io.Discard {
		return
	}
	printInstanceCommands(w, selection, shellquote.ForOS(runtime.GOOS), exec.LookPath, verbs...)
}

// selectedNextCommands resolves the instance selection and the verbs to print
// next. A saved service adds the verbs in serviceVerbs. A failed lookup of the
// executable returns nil, because the command already succeeded.
func selectedNextCommands(mode, configFile, dataDirectory string, newController nativeControllerFactory, verbs, serviceVerbs []string) (*instanceSelection, []string) {
	selection, configured, err := commandSelection(mode, configFile, dataDirectory, newController)
	if err != nil {
		return nil, nil
	}
	outVerbs := append([]string(nil), verbs...)
	if configured {
		outVerbs = append(outVerbs, serviceVerbs...)
	}
	return &selection, outVerbs
}

// printSelectedNextCommandsTo prints the next commands for the instance that a
// command selected. A saved service adds the verbs in serviceVerbs. A failed
// lookup of the executable prints nothing, because the command already
// succeeded.
func printSelectedNextCommandsTo(w io.Writer, mode, configFile, dataDirectory string, newController nativeControllerFactory, verbs, serviceVerbs []string) {
	if w == io.Discard {
		return
	}
	selection, allVerbs := selectedNextCommands(mode, configFile, dataDirectory, newController, verbs, serviceVerbs)
	if selection == nil {
		return
	}
	printNextCommandsTo(w, *selection, allVerbs...)
}

// printInstanceCommands prints the exact commands that act on one instance,
// one for each verb. Each selects the instance by its configuration file and
// its data directory, so it acts on this instance whatever the working
// directory, the defaults, or the environment of the shell that runs it
// later. The commands go through LeapMux, not through the native service
// manager, so they keep its validation and its readiness wait. The command
// that prints them already succeeded, so a failed write is no failure of it.
func printInstanceCommands(w io.Writer, selection instanceSelection, shell shellquote.Shell, lookPath func(string) (string, error), verbs ...string) {
	if len(verbs) == 0 {
		return
	}
	width := 0
	for _, verb := range verbs {
		width = max(width, len(verb)+1)
	}
	var b strings.Builder
	b.WriteString("\nCommands for this instance:\n")
	for _, verb := range verbs {
		fmt.Fprintf(&b, "  %-*s %s\n", width, capitalize(verb)+":", instanceCommand(selection, shell, lookPath, verb))
	}
	_, _ = io.WriteString(w, b.String())
}

// instanceCommand is the exact command that runs verb on one instance.
func instanceCommand(selection instanceSelection, shell shellquote.Shell, lookPath func(string) (string, error), verb string) string {
	return shell.Command(instanceCommandProgram(selection.executable, lookPath), "daemon", selection.mode, verb,
		"--config", selection.configFile, "--data-dir", selection.dataDirectory)
}

// instanceCommandProgram names the program in a printed command: `leapmux`
// when that name on PATH runs the same executable, and the executable's path
// otherwise, so the command never runs another copy of LeapMux.
func instanceCommandProgram(executable string, lookPath func(string) (string, error)) string {
	found, err := lookPath("leapmux")
	if err != nil {
		return executable
	}
	foundInfo, err := os.Stat(found)
	if err != nil {
		return executable
	}
	executableInfo, err := os.Stat(executable)
	if err != nil || !os.SameFile(foundInfo, executableInfo) {
		return executable
	}
	return "leapmux"
}

// statusNextCommands suggests what to run after a status report: start for
// an instance that does not run, and stop or restart for one that runs or
// changes state. serviceVerbs adds disable when a service exists.
func statusNextCommands(status lifecycle.Status) (verbs, serviceVerbs []string) {
	switch status.Process.State {
	case lifecycle.ProcessStopped, lifecycle.ProcessFailed:
		return []string{"start"}, []string{"disable"}
	default:
		return []string{"stop", "restart"}, nil
	}
}
