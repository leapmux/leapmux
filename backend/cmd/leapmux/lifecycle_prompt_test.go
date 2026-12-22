package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/servicelaunch"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type failedSetupOutput struct {
	cause error
	limit int
}

func (w failedSetupOutput) Write(p []byte) (int, error) { return min(len(p), w.limit), w.cause }

func TestSetupPromptsRejectFailedOutputBeforeReadingConsent(t *testing.T) {
	t.Parallel()
	for name, output := range map[string]failedSetupOutput{
		"write failure":         {cause: assert.AnError},
		"partial write failure": {cause: assert.AnError, limit: 1},
		"short write":           {},
		"partial short write":   {limit: 1},
	} {
		t.Run(name, func(t *testing.T) {
			answer := strings.NewReader("yes\n")
			accepted, err := promptApply(t.Context(), output, answer)
			require.Error(t, err)
			assert.False(t, accepted)
			assert.Equal(t, 4, answer.Len(), "do not consume an answer to an undisplayed prompt")
			choice := strings.NewReader("1\n")
			_, err = promptStartupChoice(t.Context(), output, choice, true)
			require.Error(t, err)
			assert.Equal(t, 2, choice.Len())
			if output.cause != nil {
				assert.ErrorIs(t, err, output.cause)
			} else {
				assert.ErrorIs(t, err, io.ErrShortWrite)
			}
		})
	}
}

func TestNativeConfigurationRejectsUndisplayedPreview(t *testing.T) {
	for _, verb := range []string{"enable", "start", "restart"} {
		t.Run(verb, func(t *testing.T) {
			root := mustCanonicalDir(t, t.TempDir())
			manager := &nativeStartRecorder{t: t}
			factory := nativeRecorderController(manager)
			output, err := os.CreateTemp(t.TempDir(), "closed-output-")
			require.NoError(t, err)
			require.NoError(t, output.Close())
			original := os.Stderr
			os.Stderr = output
			defer func() { os.Stderr = original }()
			args := []string{"--data-dir", root, "--startup=boot", "--yes"}
			err = runLifecycleWithController("hub", verb, factory, args...)
			require.Error(t, err)
			assert.ErrorIs(t, err, os.ErrClosed)
			assert.Empty(t, manager.installs)
			assert.Empty(t, manager.starts)
			assert.NoFileExists(t, lifecycle.PathsOf(root).ServiceSpec)
		})
	}
}

type interruptedPromptAnswer struct {
	text  string
	cause error
}

func (r interruptedPromptAnswer) Read(p []byte) (int, error) { return copy(p, r.text), r.cause }

func TestIncompletePromptAnswersNeverAuthorize(t *testing.T) {
	t.Parallel()
	for _, cause := range []error{io.EOF, context.Canceled, io.ErrUnexpectedEOF} {
		t.Run(cause.Error(), func(t *testing.T) {
			accepted, err := promptApply(t.Context(), &bytes.Buffer{}, interruptedPromptAnswer{"yes", cause})
			require.NoError(t, err)
			assert.False(t, accepted, "a partial answer with an input failure cannot authorize setup")
			_, err = promptStartupChoice(t.Context(), &bytes.Buffer{}, interruptedPromptAnswer{"1", cause}, true)
			require.Error(t, err)
		})
	}
}

type signalingBlockingReader struct {
	entered chan struct{}
	once    sync.Once
	unblock chan struct{}
}

func (r *signalingBlockingReader) Read([]byte) (int, error) {
	r.once.Do(func() { close(r.entered) })
	<-r.unblock
	return 0, io.EOF
}

// An interrupt ends a prompt that waits for a person. It is no answer: the
// prompt returns the cause, so the command stops instead of reporting a
// declined configuration.
func TestPromptsEndOnAnInterrupt(t *testing.T) {
	t.Parallel()
	for name, prompt := range map[string]func(context.Context, io.Reader) error{
		"apply": func(ctx context.Context, in io.Reader) error {
			accepted, err := promptApply(ctx, &bytes.Buffer{}, in)
			assert.False(t, accepted, "an interrupt never authorizes setup")
			return err
		},
		"startup": func(ctx context.Context, in io.Reader) error {
			choice, err := promptStartupChoice(ctx, &bytes.Buffer{}, in, true)
			assert.Empty(t, choice)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			reader := &signalingBlockingReader{
				entered: make(chan struct{}),
				unblock: make(chan struct{}),
			}
			t.Cleanup(func() { close(reader.unblock) })
			ctx, cancel := context.WithCancelCause(t.Context())
			done := make(chan error, 1)
			go func() { done <- prompt(ctx, reader) }()
			select {
			case <-reader.entered:
			case <-time.After(30 * time.Second):
				t.Fatal("prompt did not enter Read")
			}
			cancel(cli.ErrInterrupted)
			select {
			case err := <-done:
				require.ErrorIs(t, err, cli.ErrInterrupted)
			case <-time.After(30 * time.Second):
				t.Fatal("prompt did not return after interrupt")
			}
		})
	}
}

func TestNoninteractiveSetupRefusesMissingFlagsWithoutPrompting(t *testing.T) {
	for _, verb := range []string{"enable", "start", "restart"} {
		for _, startup := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/startup=%t", verb, startup), func(t *testing.T) {
				reader, writer, err := os.Pipe()
				require.NoError(t, err)
				original := os.Stdin
				os.Stdin = reader
				t.Cleanup(func() { os.Stdin = original; _ = reader.Close(); _ = writer.Close() })
				root := t.TempDir()
				manager := &nativeStartRecorder{t: t}
				factory := nativeRecorderController(manager)
				args := []string{"--data-dir", root}
				if startup {
					args = append(args, "--startup=boot")
				}
				output := testutil.CaptureStdout(t, func() {
					done := make(chan struct{})
					go func() {
						defer close(done)
						err = runLifecycleWithController("hub", verb, factory, args...)
					}()
					ctx := testutil.DeadlineContext(t)
					select {
					case <-done:
					case <-ctx.Done():
						_ = writer.Close()
						<-done
						t.Fatal("noninteractive setup tried to read an open input pipe")
					}
				})
				require.Error(t, err)
				assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code, "a missing flag is a usage error")
				assert.Contains(t, err.Error(), "--yes")
				if !startup {
					assert.Contains(t, err.Error(), "--startup")
				}
				assert.NotContains(t, output, "Choose [1]")
				assert.NotContains(t, output, "Apply this configuration?")
				assert.Empty(t, manager.installs)
				assert.Empty(t, manager.starts)
			})
		}
	}
}

// TestConsentAndNoninteractiveSetup drives the interactive prompts and
// the noninteractive refusals: y/yes/mixed case accept; empty input,
// EOF, and a cancelled read decline; a noninteractive caller missing
// the startup choice fails without mutating anything.
func TestConsentAndNoninteractiveSetup(t *testing.T) {
	t.Run("y and yes accept, case-insensitively", func(t *testing.T) {
		for _, answer := range []string{"y\n", "yes\n", "Y\n", "YES\n", "Yes\n"} {
			accepted, err := promptApply(t.Context(), &bytes.Buffer{}, strings.NewReader(answer))
			require.NoError(t, err)
			assert.True(t, accepted, "answer %q accepts", strings.TrimSpace(answer))
		}
	})

	t.Run("empty input declines", func(t *testing.T) {
		accepted, err := promptApply(t.Context(), &bytes.Buffer{}, strings.NewReader("\n"))
		require.NoError(t, err)
		assert.False(t, accepted)
	})

	t.Run("end of input declines", func(t *testing.T) {
		accepted, err := promptApply(t.Context(), &bytes.Buffer{}, strings.NewReader(""))
		require.NoError(t, err, "EOF declines rather than failing")
		assert.False(t, accepted)
	})

	t.Run("anything else declines", func(t *testing.T) {
		accepted, err := promptApply(t.Context(), &bytes.Buffer{}, strings.NewReader("no\n"))
		require.NoError(t, err)
		assert.False(t, accepted)
	})

	t.Run("the startup choice defaults to login", func(t *testing.T) {
		var out bytes.Buffer
		choice, err := promptStartupChoice(t.Context(), &out, strings.NewReader("\n"), true)
		require.NoError(t, err)
		assert.Equal(t, "login", string(choice))
		assert.Contains(t, out.String(), "When you log in")
		assert.Contains(t, out.String(), "When the computer starts")
		assert.Contains(t, out.String(), "Choose [1]: ")
		assert.NotContains(t, out.String(), "desktop session")
	})

	t.Run("without a desktop session, the startup choice defaults to boot and says why", func(t *testing.T) {
		var out bytes.Buffer
		choice, err := promptStartupChoice(t.Context(), &out, strings.NewReader("\n"), false)
		require.NoError(t, err)
		assert.Equal(t, "boot", string(choice))
		assert.Contains(t, out.String(), "\nYour account has no active desktop session, so choice 1 does not work here now.\nChoose [2]: ")
		choice, err = promptStartupChoice(t.Context(), &bytes.Buffer{}, strings.NewReader("1\n"), false)
		require.NoError(t, err)
		assert.Equal(t, "login", string(choice), "the answer of the person stays, and the check refuses it")
	})

	t.Run("choice 2 selects boot", func(t *testing.T) {
		choice, err := promptStartupChoice(t.Context(), &bytes.Buffer{}, strings.NewReader("2\n"), true)
		require.NoError(t, err)
		assert.Equal(t, "boot", string(choice))
	})

	t.Run("an unknown choice refuses", func(t *testing.T) {
		_, err := promptStartupChoice(t.Context(), &bytes.Buffer{}, strings.NewReader("7\n"), true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "1 or 2")
	})

	t.Run("end of input on the startup choice identifies the flags", func(t *testing.T) {
		_, err := promptStartupChoice(t.Context(), &bytes.Buffer{}, strings.NewReader(""), true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--startup")
	})

	t.Run("a noninteractive enable with no saved choice fails without mutation", func(t *testing.T) {
		// --yes must not select a startup mode when none is configured:
		// the verb fails with the exact options needed and writes no
		// specification.
		dataDir := t.TempDir()
		err := runModeCommand("worker", []string{"enable", "--yes", "--data-dir", dataDir})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--startup")
		paths, pathErr := lifecycle.PathsFor(dataDir)
		require.NoError(t, pathErr)
		assert.NoFileExists(t, paths.ServiceSpec,
			"the refusal changed nothing")
	})
}

func TestNoPromptEnvRefusesInteractiveSetup(t *testing.T) {
	interactive := func() bool { return true }

	t.Run("empty env allows interactive input", func(t *testing.T) {
		cli.ClearNonInteractiveEnv(t)
		require.NoError(t, requireInteractiveInput(interactive, "--startup=login or --startup=boot", "--yes"))
	})

	t.Run("human terminal tab and CI=false allow interactive input", func(t *testing.T) {
		cli.ClearNonInteractiveEnv(t)
		t.Setenv("LEAPMUX_CONTROL_TAB_TYPE", "terminal")
		t.Setenv("CI", "false")
		require.NoError(t, requireInteractiveInput(interactive, "--startup=login or --startup=boot", "--yes"))
	})

	for _, val := range []string{"1", "true", "0"} {
		t.Run("non-empty env value "+val+" refuses interactive prompting", func(t *testing.T) {
			cli.ClearNonInteractiveEnv(t)
			t.Setenv(lifecycleNoPromptEnv, val)
			err := requireInteractiveInput(interactive, "--startup=login or --startup=boot", "--yes")
			require.Error(t, err)
			assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
			assert.Contains(t, err.Error(), lifecycleNoPromptEnv)
			assert.Contains(t, err.Error(), "--startup")
			assert.Contains(t, err.Error(), "--yes")
		})
	}

	for _, tc := range []struct {
		name  string
		key   string
		value string
		want  string
	}{
		{name: "CI", key: "CI", value: "true", want: "CI"},
		{name: "agent tab", key: "LEAPMUX_CONTROL_TAB_TYPE", value: "agent", want: "LEAPMUX_CONTROL_TAB_TYPE=agent"},
		{name: "coding agent marker", key: "CLAUDECODE", value: "1", want: "CLAUDECODE"},
	} {
		t.Run(tc.name+" refuses interactive prompting", func(t *testing.T) {
			cli.ClearNonInteractiveEnv(t)
			t.Setenv(tc.key, tc.value)
			err := requireInteractiveInput(interactive, "--startup=login or --startup=boot", "--yes")
			require.Error(t, err)
			assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
			assert.Contains(t, err.Error(), tc.want)
			assert.Contains(t, err.Error(), "--startup")
			assert.Contains(t, err.Error(), "--yes")
		})
	}

	for _, verb := range []string{"enable", "start", "restart"} {
		t.Run(verb+" refuses without reading stdin or mutating", func(t *testing.T) {
			cli.ClearNonInteractiveEnv(t)
			t.Setenv(lifecycleNoPromptEnv, "1")
			root := t.TempDir()
			manager := &nativeStartRecorder{t: t}
			runners := testCLIRunners(t)
			runners.modes.controller = nativeRecorderController(manager)
			runners.modes.isInteractive = interactive
			var stdout, stderr bytes.Buffer
			code := runCLI(
				t.Context(),
				[]string{"daemon", "hub", verb, "--data-dir", root},
				strings.NewReader("1\ny\n"),
				&stdout,
				&stderr,
				runners,
			)
			assert.Equal(t, cli.ExitUsage, code)
			assert.Contains(t, stderr.String(), lifecycleNoPromptEnv)
			assert.Contains(t, stderr.String(), "--startup")
			assert.Contains(t, stderr.String(), "--yes")
			assert.Empty(t, stdout.String())
			assert.Empty(t, manager.installs)
			assert.Empty(t, manager.starts)
		})
	}
}

// hintedLoginRefusal is the refusal of a Linux server without a desktop: an
// error with a hint, as servicelaunch returns it.
type hintedLoginRefusal struct{}

func (hintedLoginRefusal) Error() string {
	return "login startup requires an active desktop session, and graphical-session.target is not active"
}
func (hintedLoginRefusal) Is(target error) bool {
	return target == servicelaunch.ErrLoginStartupUnavailable
}
func (hintedLoginRefusal) CLIHints() []string { return []string{"add --startup=boot"} }

// On a server without a desktop, the default answers of a first start must work.
func TestDefaultStartupOnAMachineWithoutADesktop(t *testing.T) {
	for _, command := range [][]string{{"up"}, {"daemon", "hub", "start"}} {
		t.Run(strings.Join(command, " ")+" starts at boot", func(t *testing.T) {
			manager := &nativeStartRecorder{t: t, loginStartupErr: hintedLoginRefusal{}}
			got := runWithRecorder(t, manager, "\ny\n", append(command, "--data-dir", t.TempDir())...)
			require.Equal(t, 0, got.code, got.stderr)
			assert.Contains(t, got.stderr, "Choose [2]: ")
			require.Len(t, manager.starts, 1)
			assert.Equal(t, lifecycle.StartupBoot, manager.starts[0].Startup)
		})
	}
	for _, verb := range []string{"start", "restart", "enable"} {
		for name, answers := range map[string]string{"--startup=login": "y\n", "the answer 1": "1\ny\n"} {
			t.Run(verb+" refuses "+name, func(t *testing.T) {
				root := mustCanonicalDir(t, t.TempDir())
				manager := &nativeStartRecorder{t: t, loginStartupErr: hintedLoginRefusal{}, inspect: func(context.Context, servicelaunch.LaunchSpec) (servicelaunch.NativeStatus, error) {
					t.Error("the refusal must come before the native inspection, which fails without a login")
					return servicelaunch.NativeStatus{}, assert.AnError
				}}
				args := []string{"daemon", "hub", verb, "--data-dir", root}
				if name == "--startup=login" {
					args = append(args, name)
				}
				got := runWithRecorder(t, manager, answers, args...)
				assert.Equal(t, cli.ExitFailure, got.code)
				assert.Contains(t, got.stderr, "graphical-session.target is not active")
				assert.Contains(t, got.stderr, "hint: add --startup=boot")
				assert.NotContains(t, got.stderr, "LeapMux will configure", "refuse before the preview")
				assert.Empty(t, manager.installs)
				assert.Empty(t, manager.starts)
				assert.NoFileExists(t, lifecycle.PathsOf(root).ServiceSpec, "a refused choice must not stay for the next start")
			})
		}
	}
	t.Run("a saved login service needs no new installation", func(t *testing.T) {
		spec := managedTestSpec(t)
		spec.Startup = lifecycle.StartupLogin
		saveManagedTestSpec(t, spec)
		manager := &nativeStartRecorder{t: t, installed: true, loginStartupErr: hintedLoginRefusal{}}
		require.NoError(t, runLifecycleWithController("hub", "start", nativeRecorderController(manager), "--data-dir", spec.DataDirectory, "--startup=login", "--yes"))
		assert.Len(t, manager.starts, 1)
	})
	t.Run("a platform without services keeps its own error", func(t *testing.T) {
		manager := &nativeStartRecorder{t: t, loginStartupErr: servicelaunch.ErrUnsupportedPlatform}
		got := runWithRecorder(t, manager, "\ny\n", "daemon", "hub", "start", "--data-dir", t.TempDir())
		assert.Equal(t, cli.ExitFailure, got.code)
		assert.Contains(t, got.stderr, "no native startup adapter")
		assert.NotContains(t, got.stderr, "Choose")
	})
}
