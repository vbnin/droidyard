// Command droidyard runs DroidYard's server and drives it from the terminal.
//
// The CLI is a thin client of the HTTP API in docs/dev/api-contract.md. It
// keeps no state of its own and talks only to loopback addresses.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"droidyard"
)

// defaultAddr is where the server listens unless --addr or DROIDYARD_ADDR says
// otherwise. A variable only so tests that rely on the default can point it at a
// dead port and never reach a real server on 9001.
var defaultAddr = "http://127.0.0.1:9001"

// env holds one run's output streams and the global flags.
type env struct {
	out, errOut io.Writer
	in          io.Reader
	addr        string
	jsonOut     bool
	// addrGiven is true when --addr or DROIDYARD_ADDR was set explicitly.
	addrGiven bool
}

// command runs one subcommand. args are the words after the command name.
type command func(e *env, args []string) error

// usageError is a bad command line. The exit code is 2.
type usageError struct{ msg string }

func (u usageError) Error() string { return u.msg }

// codeError ends a command with a chosen exit code. An empty msg means the
// command has already printed what it needed to say.
type codeError struct {
	code int
	msg  string
}

func (c *codeError) Error() string { return c.msg }

var commands = map[string]command{
	"serve":          cmdServe,
	"start":          cmdStart,
	"stop":           cmdStop,
	"restart":        cmdRestart,
	"status":         cmdStatus,
	"open":           cmdOpen,
	"version":        cmdVersion,
	"prereq":         cmdPrereq,
	"images":         cmdImages,
	"profiles":       cmdProfiles,
	"create":         cmdCreate,
	"list":           cmdList,
	"run":            cmdRun,
	"delete":         cmdDelete,
	"tasks":          cmdTasks,
	"token":          cmdToken,
	"tls":            cmdTLS,
	"info":           cmdInfo,
	"packages":       cmdPackages,
	"install":        cmdInstall,
	"uninstall":      cmdUninstall,
	"start-app":      cmdStartApp,
	"open-url":       cmdOpenURL,
	"exec":           cmdExec,
	"push":           cmdPush,
	"pull":           cmdPull,
	"screenshot":     cmdScreenshot,
	"power":          cmdPower,
	"wipe":           cmdWipe,
	"args":           cmdArgs,
	"serial":         cmdSerial,
	"notes":          cmdNotes,
	"clone":          cmdClone,
	"mcp":            cmdMCP,
	"enroll":         cmdEnroll,
	"enroll-profile": cmdEnrollProfile,
}

const usageText = `Usage: droidyard <command> [flags]

Server
  serve                 run the server in the foreground (what a LaunchAgent runs)
  start                 start the server in the background
  stop                  stop the server; with a device name or id, stop that device
  restart [<name|id>]   stop the server and start it again; with a device, restart it (--headless: no window)
  status                show whether the server runs (exit 3 when it does not)
  open                  start the server if needed, then open the dashboard
  serve, start, restart and open take -listen, -root and -sdk.

SDK and images
  prereq [install]      show the SDK tools, or install the emulator and platform-tools
  images [install <id>] list system images, or install one
  profiles              list hardware profiles

Devices
  create <name>         create a device: --image <id or API level> [--profile P] [--ram MB] [--disk GB]
                        [--auto-enroll <profile>]: enroll the new device when it first boots, uses a saved enrollment profile
  clone <name|id>       copy a stopped device: [--name TEMPLATE] [--count N, 1 to 20]; the template may
                        use $AUTONUM and $RAND8, single-quote it: --name 'pixel-$AUTONUM'
                        [--auto-enroll <profile>]: enroll each copy when it first boots, uses a saved enrollment profile
  list                  list devices
  run <name|id>         start a device with its emulator window (--headless: no window)
  stop <name|id>        stop a device
  delete <name|id>      delete a device (--yes skips the confirmation)
  serial <name|id> [value|random]  show or set the hardware serial (applies at next start)
  notes <name|id> [--tags a,b] [--set TEXT] [--clear-tags] [--clear-notes]  show or set tags and notes

Device control (the device must be running)
  info <name|id>       model, Android, ABI, boot state, Play services and owners
  packages <name|id>   third-party packages (--all for every package)
  install <name|id> <file.apk>
  uninstall <name|id> <package>
  start-app <name|id> <package>
  open-url <name|id> <url>
  exec <name|id> -- <command...>   run a shell command; one quoted argument is sent as a shell line, several words are each quoted (--timeout SEC, default 120)
  push <name|id> <file> <device path>
  pull <name|id> <device path>     copy a file off the device (-o FILE)
  screenshot <name|id>             save the screen as a PNG (-o FILE)
  power <name|id> <action>         screen-off, wake, home, back, recents or reboot
  wipe <name|id> --yes [--headless]  erase all data on the device and start it again
  args <name|id> [--clear] [flag...]   emulator flags for the next start, e.g. -gpu host

Enrollment (Google Play devices, BYOD)
  enroll-profile list                 list profiles: names and ids, never tokens
  enroll-profile add <name>           add a profile; the token or link goes on stdin, or in
                                      DROIDYARD_ENROLL_TOKEN (never as an argument)
  enroll-profile delete <name|id> [--yes]  delete a profile (--yes skips the confirmation)
  enroll <name|id> --profile <name|id>     enroll a running Play device; prints each step.
                                      Exit 2: the tenant needs a sign-in on the device

Access and HTTPS
  token generate        make the dashboard access token; it is printed once
  token revoke          remove the token (refused while network access is on)
  token status          show whether a token is set
  token agent create <name>  make a token for one AI agent; it is printed once
  token agent list      list agent tokens: created, last used
  token agent revoke <name>  remove an agent token
  mcp                   serve the agent API as MCP tools over stdio (for AI clients; needs DROIDYARD_TOKEN)
  tls status            show the HTTPS setting and the certificate
  tls self-signed       make a self-signed certificate and turn HTTPS on (restart to apply)
  token and tls take -root, the data folder. They use the control key in it, so
  they work against a server that asks for a token.

Other
  tasks                 list background tasks
  version               print the version (also -v)
  help                  show this help

Remove DroidYard (run with sudo)
  uninstall                     remove DroidYard from this Mac: the agent, the app and the log.
                                Keeps the devices; deletes only the downloaded SDK. A running
                                device stops the uninstall. --yes: no question. --all: also
                                stop the running devices and delete every device, the data
                                folder and a custom AVD folder.

Global flags, before or after the command:
  --addr URL            server address (default http://127.0.0.1:9001, or DROIDYARD_ADDR).
                        Loopback addresses only. The CLI finds out by itself whether
                        the server uses HTTPS.
  --json                machine-readable output on stdout
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Stdin))
}

// run executes one command line and returns the exit code.
func run(args []string, out, errOut io.Writer, in io.Reader) int {
	e := &env{out: out, errOut: errOut, in: in, addr: addrFromEnv(), addrGiven: os.Getenv("DROIDYARD_ADDR") != ""}
	root := newFlagSet("droidyard")
	e.addGlobalFlags(root)
	var showVersion bool
	root.BoolVar(&showVersion, "v", false, "print the version")
	root.BoolVar(&showVersion, "version", false, "print the version")
	if err := root.Parse(args); err != nil {
		return exitWith(badFlags(err), out, errOut)
	}
	if showVersion {
		return exitWith(e.printVersion(), out, errOut)
	}
	rest := root.Args()
	if len(rest) == 0 {
		fmt.Fprint(errOut, usageText)
		return 2
	}
	name := rest[0]
	if name == "help" {
		fmt.Fprint(out, usageText)
		return 0
	}
	cmd, ok := commands[name]
	if !ok {
		return exitWith(usageError{fmt.Sprintf("unknown command %q", name)}, out, errOut)
	}
	return exitWith(cmd(e, rest[1:]), out, errOut)
}

// exitWith prints the error, if any, and returns the exit code for it.
func exitWith(err error, out, errOut io.Writer) int {
	var ce *codeError
	var ue usageError
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(out, usageText)
		return 0
	case errors.As(err, &ce):
		if ce.msg != "" {
			fmt.Fprintln(errOut, "droidyard:", ce.msg)
		}
		return ce.code
	case errors.As(err, &ue):
		fmt.Fprintf(errOut, "droidyard: %s\nRun 'droidyard help' for the commands.\n", ue.msg)
		return 2
	default:
		fmt.Fprintln(errOut, "droidyard:", err)
		return 1
	}
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// flags returns a flag set for a subcommand. It accepts the global flags too,
// so `droidyard list --json` and `droidyard --json list` both work.
func (e *env) flags(name string) *flag.FlagSet {
	fs := newFlagSet(name)
	e.addGlobalFlags(fs)
	return fs
}

func (e *env) addGlobalFlags(fs *flag.FlagSet) {
	fs.Var(addrFlag{e}, "addr", "server address, loopback only")
	fs.BoolVar(&e.jsonOut, "json", e.jsonOut, "machine-readable output")
}

// addrFlag is the --addr flag. Setting it marks the address as given in every
// flag set that parses it, root or subcommand, so a saved listen address never
// overrides an address the user typed.
type addrFlag struct{ e *env }

func (a addrFlag) String() string {
	if a.e == nil {
		return ""
	}
	return a.e.addr
}

func (a addrFlag) Set(v string) error {
	a.e.addr = v
	a.e.addrGiven = true
	return nil
}

// parseArgs parses flags that may appear before, between or after the
// positional arguments, and returns the positional arguments.
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, badFlags(err)
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

// badFlags turns a flag parse error into a usage error. -h stays a help request.
func badFlags(err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return err
	}
	return usageError{err.Error()}
}

// expectArgs checks the number of positional arguments.
func expectArgs(pos []string, n int, msg string) error {
	if len(pos) != n {
		return usageError{msg}
	}
	return nil
}

// parseNone parses the flags of a command that takes no arguments.
func (e *env) parseNone(name string, args []string) error {
	pos, err := parseArgs(e.flags(name), args)
	if err != nil {
		return err
	}
	return expectArgs(pos, 0, name+" takes no arguments")
}

func addrFromEnv() string {
	if v := os.Getenv("DROIDYARD_ADDR"); v != "" {
		return v
	}
	return defaultAddr
}

func cmdVersion(e *env, args []string) error {
	if err := e.parseNone("version", args); err != nil {
		return err
	}
	return e.printVersion()
}

func (e *env) printVersion() error {
	if e.jsonOut {
		return e.emitJSON(map[string]string{"version": droidyard.Version})
	}
	_, err := fmt.Fprintln(e.out, droidyard.Version)
	return err
}

// stripScheme returns host:port from an http:// base URL.
func stripScheme(base string) string {
	return strings.TrimPrefix(strings.TrimPrefix(base, "https://"), "http://")
}
