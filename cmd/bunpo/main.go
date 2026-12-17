// Command bunpo splits a test suite across parallel CI machines using
// recorded timings, and verifies that every test file was assigned once.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/nuggocto/bunpo/internal/ci"
)

const usage = `usage: bunpo <command> [flags]
       bunpo --queue URL --build ID [flags] < tests.txt -- command args...

Commands:
  split    print this machine's share of the test files
  plan     split once for every machine and write plan.json
  record   turn this machine's test report into a run report
  merge    fold every machine's run report into timings.json
  verify   check that every test file was assigned exactly once
  summary  print slowest files from timings.json
  estimate compare finish and runner times across machine counts
  --queue  run tests from a live queue server (or query --status)
  version  print the version

Run "bunpo <command> -h" or "bunpo --queue -h" for flags.

Exit status: 0 on success, 1 when a check fails, 2 for bad usage or input.
`

type command func(args []string, stdin io.Reader, stdout io.Writer, con *console, getenv func(string) string) error

var commands = map[string]command{
	"split":    cmdSplit,
	"plan":     cmdPlan,
	"record":   cmdRecord,
	"merge":    cmdMerge,
	"verify":   cmdVerify,
	"summary":  cmdSummary,
	"estimate": cmdEstimate,
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

// run executes one command and returns the exit status. Tests call it
// directly, with their own streams and environment.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	con := newConsole(stderr, getenv)

	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}

	if queueURL, rest, ok := isQueueInvocation(args); ok {
		err := cmdQueue(queueURL, rest, stdin, stdout, con, getenv)
		return exitCode("queue", err, con)
	}

	name := args[0]
	switch name {
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
		return 0

	case "version", "-version", "--version":
		fmt.Fprintln(stdout, "bunpo", version())
		return 0
	}

	cmd, ok := commands[name]
	if !ok {
		con.fail("", fmt.Errorf("unknown command %q", name))
		fmt.Fprint(stderr, "\n"+usage)
		return 2
	}

	err := cmd(args[1:], stdin, stdout, con, getenv)
	return exitCode(name, err, con)
}

func exitCode(name string, err error, con *console) int {
	var exit *exitError

	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0

	case errors.As(err, &exit):
		if exit.err != nil {
			con.fail(name, exit.err)
		}

		return exit.code

	default:
		con.fail(name, err)
		return 2
	}
}

// exitError carries an exit status other than the default 2. A nil err means
// the message was already printed.
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string {
	if e.err == nil {
		return fmt.Sprintf("exit status %d", e.code)
	}

	return e.err.Error()
}

// checkFailed reports a failed check, which exits with status 1.
func checkFailed(format string, a ...any) error {
	return &exitError{code: 1, err: fmt.Errorf(format, a...)}
}

// flags is a command's flag set, with the console its mistakes go to.
type flags struct {
	*flag.FlagSet
	con *console
}

func newFlags(name, synopsis string, con *console) *flags {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(con.w)

	fs.Usage = func() {
		fmt.Fprintf(con.w, "usage: bunpo %s\n\nFlags:\n", synopsis)
		fs.PrintDefaults()
	}

	return &flags{fs, con}
}

// decimal accepts the same syntax as the corresponding CI variable. flag.Int
// would interpret a zero-padded machine number as octal.
func (fs *flags) decimal(name, usage string) *int {
	var value int
	fs.Func(name, usage, func(raw string) error {
		if !ci.IsPlainDecimal(raw) {
			return errors.New("expected decimal digits without a sign or leading zero")
		}
		n, err := strconv.Atoi(raw)
		if err != nil {
			return err
		}
		value = n
		return nil
	})
	return &value
}

// canClean guards cleanup after a syntax error. Parse stops at the bad
// flag, so the remaining arguments can still change which files we own.
// Include the failing flag itself, even if it consumed a separate value.
func (fs *flags) canClean(args []string, err error) bool {
	if err == nil {
		return true
	}
	if errors.Is(err, flag.ErrHelp) {
		return false
	}
	consumed := len(args) - fs.NArg()
	if consumed >= 2 && (args[consumed-2] == "--index" || args[consumed-2] == "-index") {
		return false
	}
	for _, arg := range args[max(0, consumed-1):] {
		key, _, _ := strings.Cut(arg, "=")
		switch key {
		case "--dir", "-dir", "--index", "-index", "--status", "-status":
			return false
		}
	}
	return true
}

// parse parses args. The flag package prints its own error, so a mistake
// only needs exit status 2.
func (fs *flags) parse(args []string) error {
	err := fs.Parse(args)

	switch {
	case err == nil:
		return nil

	case errors.Is(err, flag.ErrHelp):
		return err

	default:
		return &exitError{code: 2}
	}
}

// fail prints a command-line mistake and the usage, and exits with 2.
func (fs *flags) fail(format string, a ...any) error {
	fs.con.fail(fs.Name(), fmt.Errorf(format, a...))
	fs.Usage()
	return &exitError{code: 2}
}

func version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" {
		return "(devel)"
	}

	return info.Main.Version
}
