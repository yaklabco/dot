package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	_ "net/http/pprof" // #nosec G108 -- pprof is intentionally exposed for diagnostics
	"os"
	"os/signal"
	"runtime"
	"runtime/pprof"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/fang"
	"github.com/spf13/cobra"
)

// Version information (set via ldflags at build time)
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// cleanupGracePeriod is the time allowed for operations to complete
// gracefully after receiving the first shutdown signal (SIGINT/SIGTERM).
// This gives atomic operations time to finish their current transaction
// before a forced exit on the second signal.
const cleanupGracePeriod = 100 * time.Millisecond

func main() {
	exitCode := run()
	os.Exit(exitCode)
}

func run() int {
	// Setup signal handling for graceful shutdown
	ctx := setupSignalHandler()

	// Create a result holder for doctor command exit code determination
	doctorResult := &DoctorResultHolder{}
	ctx = WithDoctorResultHolder(ctx, doctorResult)

	resolvedVersion := resolveVersion(version)
	rootCmd := NewRootCommand(resolvedVersion, commit, date)
	cliFlags.process = true
	var cleanup func() error
	prepare := rootCmd.PersistentPreRunE
	rootCmd.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		if err := prepare(cmd, args); err != nil {
			return err
		}
		var err error
		cleanup, err = setupProfilingWithFlags(&cliFlags)
		return err
	}

	// Execute command with fang for enhanced output. Fang derives its own
	// --version from build info and ignores cobra's Version field, so the
	// resolved version must be passed explicitly (issue #85).
	err := fang.Execute(ctx, rootCmd, fang.WithVersion(resolvedVersion), fang.WithErrorHandler(func(io.Writer, fang.Styles, error) {}))
	if cleanup != nil {
		err = errors.Join(err, cleanup())
	}
	if ctx.Err() != nil {
		if err == nil {
			err = ctx.Err()
		}
		reportFailure(rootCmd.ErrOrStderr(), err)
		return 130
	}
	if err != nil {
		reportFailure(rootCmd.ErrOrStderr(), err)
		return 1
	}

	// Check for doctor command result (exit codes based on health status)
	if doctorResult.Executed {
		return DoctorExitCode(doctorResult.Status)
	}

	return 0
}

// setupSignalHandler creates a context that is canceled on interrupt signals.
// It supports graceful shutdown on first signal and forced exit on second signal.
// The first signal cancels the context, which stops plan execution; the
// executor then rolls back already-executed operations on a context detached
// from this cancellation (context.WithoutCancel), so a single Ctrl-C mid-plan
// still restores the filesystem. Only a second signal forces an exit that can
// interrupt rollback.
func setupSignalHandler() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	go func() {
		<-sigChan
		cancel()

		// Give atomic operations time to complete their current transaction
		// before allowing forced exit on second signal
		time.Sleep(cleanupGracePeriod)

		// Force exit if second signal received
		<-sigChan
		// Only force exit if not in test mode
		if !isTestMode() {
			os.Exit(130) // 128 + SIGINT(2)
		}
	}()

	return ctx
}

// isTestMode detects if we're running in test mode
func isTestMode() bool {
	// Check if any test flags are present or if we're being run by go test
	for _, arg := range os.Args {
		if arg == "-test.v" || arg == "-test.run" || strings.HasPrefix(arg, "-test.") {
			return true
		}
	}
	return false
}

// executeCommand executes the root command with the given context and returns the executed command and any error.
func executeCommand(ctx context.Context, rootCmd *cobra.Command) (*cobra.Command, error) {
	var executedCmd *cobra.Command

	// Set context on root command
	rootCmd.SetContext(ctx)

	// Use PreRun hook to capture the executed command
	originalPreRun := rootCmd.PersistentPreRunE
	rootCmd.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		executedCmd = cmd
		if originalPreRun != nil {
			return originalPreRun(cmd, args)
		}
		return nil
	}

	err := rootCmd.Execute()
	return executedCmd, err
}

// isArgValidationError determines if an error is from argument validation.
func isArgValidationError(err error) bool {
	if err == nil {
		return false
	}

	errMsg := err.Error()

	// Common argument validation error patterns from Cobra
	argPatterns := []string{
		"accepts",
		"requires",
		"requires at least",
		"requires at most",
		"accepts at most",
		"too many arguments",
		"unknown command",
	}

	for _, pattern := range argPatterns {
		if strings.Contains(errMsg, pattern) {
			return true
		}
	}

	return false
}

// setupProfilingWithFlags acquires all requested outputs before the command
// starts. Both failed initialization and failed commands release resources.
func setupProfilingWithFlags(flags *CLIFlags) (func() error, error) {
	var finish []func() error
	cleanup := func() error {
		var err error
		for i := len(finish) - 1; i >= 0; i-- {
			err = errors.Join(err, finish[i]())
		}
		return err
	}
	fail := func(option string, cause error) (func() error, error) {
		return nil, errors.Join(fmt.Errorf("initialize %s: %w", option, cause), cleanup())
	}
	if flags.pprofAddr != "" {
		listener, err := net.Listen("tcp", flags.pprofAddr)
		if err != nil {
			return fail("--pprof", err)
		}
		server := &http.Server{ReadHeaderTimeout: 10 * time.Second}
		done := make(chan error, 1)
		go func() { done <- server.Serve(listener) }()
		finish = append(finish, func() error {
			err := server.Close()
			if serveErr := <-done; !errors.Is(serveErr, http.ErrServerClosed) {
				return errors.Join(err, serveErr)
			}
			return err
		})
	}
	if flags.memProfile != "" {
		f, err := os.Create(flags.memProfile)
		if err != nil {
			return fail("--mem-profile", err)
		}
		finish = append(finish, func() error {
			runtime.GC()
			return errors.Join(pprof.WriteHeapProfile(f), f.Close())
		})
	}
	if flags.cpuProfile != "" {
		f, err := os.Create(flags.cpuProfile)
		if err != nil {
			return fail("--cpu-profile", err)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			_ = f.Close()
			return fail("--cpu-profile", err)
		}
		finish = append(finish, func() error {
			pprof.StopCPUProfile()
			return f.Close()
		})
	}
	return cleanup, nil
}

// jsonDiagnostics handles human-oriented diagnostics written directly by a
// command. The logger and process-level error handler use the original stream.
type jsonDiagnostics struct {
	logger *slog.Logger
}

func (d jsonDiagnostics) Write(p []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimSpace(string(p)), "\n") {
		if message, warning := strings.CutPrefix(line, "Warning:"); warning {
			d.logger.Warn(strings.TrimSpace(message))
		} else if line != "" {
			d.logger.Info(line)
		}
	}
	return len(p), nil
}

func reportFailure(out io.Writer, err error) {
	message := withRemediation(err).Error()
	if GetCLIFlags().logJSON || slices.Contains(os.Args, "--log-json") || slices.Contains(os.Args, "--log-json=true") {
		slog.New(slog.NewJSONHandler(out, nil)).Error(message)
		return
	}
	fmt.Fprintf(out, "Error: %s\n", message)
}
