package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"droidyard/internal/server"
)

const (
	logFileName    = "server.log"
	pollEvery      = 200 * time.Millisecond
	notRunningExit = 3
)

// The launcher, the opener and the waits are variables so tests can replace
// them. Tests never start the real server or open a browser.
var (
	launchServer = defaultLaunch
	openURL      = defaultOpenURL
	startTimeout = 10 * time.Second
	stopTimeout  = 10 * time.Second
)

// serveOpts are the flags that serve, start, restart and open share.
type serveOpts struct {
	listen, root, sdk string
}

func (o *serveOpts) bind(fs *flag.FlagSet, listenDefault string) {
	fs.StringVar(&o.listen, "listen", listenDefault, "host:port to bind (a non-loopback address needs an access token) (serve: default is --addr, DROIDYARD_ADDR, the saved setting, then 127.0.0.1:9001; start, restart, open: passed to serve only when given, else the server uses its saved setting)")
	fs.StringVar(&o.root, "root", defaultRoot(), "data folder: state.json, sdk, server.log")
	fs.StringVar(&o.sdk, "sdk", "", "Android SDK folder (default: the saved SDK folder, then root/sdk)")
}

// serverState is the JSON shape of the server commands.
type serverState struct {
	Running bool   `json:"running"`
	Version string `json:"version,omitempty"`
	Root    string `json:"root,omitempty"`
	URL     string `json:"url"`
}

func defaultRoot() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Library", "Application Support", "DroidYard")
}

// adbPortFromEnv reads DROIDYARD_ADB_PORT. It returns 0 when the variable is not
// set, which means the server's default adb port. A set value must pass
// server.ParseADBPort, and an empty one is refused.
func adbPortFromEnv() (int, error) {
	text, set := os.LookupEnv("DROIDYARD_ADB_PORT")
	if !set {
		return 0, nil
	}
	return server.ParseADBPort(text)
}

func cmdServe(e *env, args []string) error {
	var o serveOpts
	fs := newFlagSet("serve")
	o.bind(fs, "")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if err := expectArgs(pos, 0, "serve takes no arguments"); err != nil {
		return err
	}
	adbPort, err := adbPortFromEnv()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	m, err := server.New(server.Options{Listen: e.serveListen(o.listen), Root: o.root, SDKRoot: o.sdk, ADBPort: adbPort})
	if err != nil {
		return err
	}
	return m.ListenAndServe(ctx)
}

// serveListen returns the address serve asks the server to bind, in order:
// the -listen flag, then --addr or DROIDYARD_ADDR. Empty means the server
// uses the listen address saved in its config, then 127.0.0.1:9001.
func (e *env) serveListen(flagListen string) string {
	switch {
	case flagListen != "":
		return flagListen
	case e.addrGiven:
		return stripScheme(e.addr)
	}
	return ""
}

// serveCommand parses the server flags for name and returns them with a client
// for the server: --addr, or else the -listen address when one is given.
func (e *env) serveCommand(name, listenDefault string, args []string) (serveOpts, *client, error) {
	var o serveOpts
	fs := e.flags(name)
	o.bind(fs, listenDefault)
	pos, err := parseArgs(fs, args)
	if err != nil {
		return o, nil, err
	}
	if err := expectArgs(pos, 0, name+" takes no arguments"); err != nil {
		return o, nil, err
	}
	c, err := e.clientFor(fs, o)
	return o, c, err
}

// launchListen returns the -listen value to pass to serve: the one the user
// gave (flag, --addr or DROIDYARD_ADDR), or empty so the server uses the
// listen address saved in its config.
func (e *env) launchListen(o serveOpts, c *client) string {
	switch {
	case o.listen != "":
		return o.listen
	case e.addrGiven:
		return stripScheme(c.base)
	}
	return ""
}

// clientFor returns the client for a server command. Without --addr, it talks
// to the address the server is asked to bind, else to the listen address saved
// in the data folder's state.json, else to the default.
func (e *env) clientFor(fs *flag.FlagSet, o serveOpts) (*client, error) {
	if !e.addrGiven && o.listen != "" {
		addr, err := loopbackFor(o.listen)
		if err != nil {
			return nil, err
		}
		return newClientAt(addr, o.root)
	}
	return e.clientAt(o.root)
}

func cmdStart(e *env, args []string) error {
	o, c, err := e.serveCommand("start", "", args)
	if err != nil {
		return err
	}
	info, started, err := startServer(c, o, e.launchListen(o, c))
	if err != nil {
		return err
	}
	return e.reportRunning(c, info, started)
}

// cmdRestart restarts a device when one is named, and the server otherwise.
func cmdRestart(e *env, args []string) error {
	fs := e.flags("restart")
	// --window is the default now. It stays accepted so old scripts keep working.
	fs.Bool("window", false, "with a device: the default, kept for old scripts")
	headless := fs.Bool("headless", false, "with a device: restart it without an emulator window")
	var o serveOpts
	o.bind(fs, "")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if given["window"] && *headless {
		return usageError{"--window and --headless cannot be used together"}
	}
	switch len(pos) {
	case 0:
	case 1:
		serverFlags := false
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "listen", "root", "sdk":
				serverFlags = true
			}
		})
		if serverFlags {
			return usageError{"restart with a device takes no -listen, -root or -sdk"}
		}
		return e.deviceAction("restart", pos[0], !*headless)
	default:
		return usageError{"restart takes one device name or id, or nothing to restart the server"}
	}
	if given["window"] || *headless {
		return usageError{"--window and --headless need a device: droidyard restart <name|id> [--headless]"}
	}
	c, err := e.clientFor(fs, o)
	if err != nil {
		return err
	}
	listen := e.launchListen(o, c)
	if _, err := stopServer(c); err != nil {
		return err
	}
	// Start again from the saved settings: the server may have saved a new
	// address or switched HTTPS before it stopped, and the old client may have
	// switched scheme to reach the old server.
	if listen == "" {
		if c, err = e.clientAt(o.root); err != nil {
			return err
		}
	} else if c, err = newClientAt(c.orig, o.root); err != nil {
		return err
	}
	info, started, err := startServer(c, o, listen)
	if err != nil {
		return err
	}
	return e.reportRunning(c, info, started)
}

func cmdStop(e *env, args []string) error {
	pos, err := parseArgs(e.flags("stop"), args)
	if err != nil {
		return err
	}
	switch len(pos) {
	case 0:
		return e.stopServerCommand()
	case 1:
		return e.deviceAction("stop", pos[0], false)
	default:
		return usageError{"stop takes one device name or id, or nothing to stop the server"}
	}
}

func (e *env) stopServerCommand() error {
	c, err := e.client()
	if err != nil {
		return err
	}
	was, err := stopServer(c)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitJSON(serverState{Running: false, URL: c.base})
	}
	if !was {
		fmt.Fprintln(e.out, "DroidYard is not running")
		return nil
	}
	fmt.Fprintln(e.out, "DroidYard is stopped")
	return nil
}

func cmdStatus(e *env, args []string) error {
	if err := e.parseNone("status", args); err != nil {
		return err
	}
	c, err := e.client()
	if err != nil {
		return err
	}
	info, ok := c.info()
	switch {
	case e.jsonOut:
		state := serverState{Running: ok, URL: c.base}
		if ok {
			state.Version, state.Root = info.Version, info.Root
		}
		if err := e.emitJSON(state); err != nil {
			return err
		}
	case ok:
		fmt.Fprintf(e.out, "DroidYard %s is running at %s\nRoot: %s\n", info.Version, c.base, info.Root)
	default:
		fmt.Fprintf(e.out, "DroidYard is not running (expected at %s)\n", c.base)
	}
	if !ok {
		return &codeError{code: notRunningExit}
	}
	return nil
}

func cmdOpen(e *env, args []string) error {
	o, c, err := e.serveCommand("open", "", args)
	if err != nil {
		return err
	}
	info, started, err := startServer(c, o, e.launchListen(o, c))
	if err != nil {
		return err
	}
	if err := openURL(c.base + "/"); err != nil {
		return fmt.Errorf("open %s: %w", c.base, err)
	}
	if e.jsonOut {
		return e.emitJSON(serverState{Running: true, Version: info.Version, Root: info.Root, URL: c.base})
	}
	if started {
		fmt.Fprintf(e.out, "DroidYard %s started at %s\n", info.Version, c.base)
	}
	fmt.Fprintf(e.out, "Opened %s\n", c.base)
	return nil
}

func (e *env) reportRunning(c *client, info serverInfo, started bool) error {
	if e.jsonOut {
		return e.emitJSON(serverState{Running: true, Version: info.Version, Root: info.Root, URL: c.base})
	}
	verb := "is already running"
	if started {
		verb = "is running"
	}
	_, err := fmt.Fprintf(e.out, "DroidYard %s %s at %s\n", info.Version, verb, c.base)
	return err
}

// startServer starts the server in the background unless one already answers,
// then waits until it does. started is false when a server was already running.
// listen is passed to serve as -listen; empty means the server picks its own
// address from its saved config.
func startServer(c *client, o serveOpts, listen string) (serverInfo, bool, error) {
	if info, ok := c.info(); ok {
		return info, false, nil
	}
	// serve reads DROIDYARD_ADB_PORT itself: the child inherits this process's
	// environment (defaultLaunch sets no Env). Checking here fails at once,
	// instead of after the start timeout.
	if _, err := adbPortFromEnv(); err != nil {
		return serverInfo{}, false, err
	}
	if o.root == "" {
		return serverInfo{}, false, errors.New("no data folder: pass -root")
	}
	root, err := filepath.Abs(o.root)
	if err != nil {
		return serverInfo{}, false, fmt.Errorf("data folder: %w", err)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return serverInfo{}, false, fmt.Errorf("create %s: %w", root, err)
	}
	logPath := filepath.Join(root, logFileName)
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return serverInfo{}, false, fmt.Errorf("open log: %w", err)
	}
	defer logFile.Close()
	if err := logFile.Chmod(0o600); err != nil {
		return serverInfo{}, false, fmt.Errorf("log mode: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return serverInfo{}, false, fmt.Errorf("find this program: %w", err)
	}
	args := []string{"serve"}
	if listen != "" {
		args = append(args, "-listen", listen)
	}
	args = append(args, "-root", root)
	if o.sdk != "" {
		args = append(args, "-sdk", o.sdk)
	}
	if err := launchServer(exe, args, logFile); err != nil {
		return serverInfo{}, false, fmt.Errorf("start the server: %w", err)
	}
	deadline := time.Now().Add(startTimeout)
	for {
		if info, ok := c.info(); ok {
			return info, true, nil
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(pollEvery)
	}
	return serverInfo{}, true, fmt.Errorf("started, but nothing answers at %s after %s; read %s", c.base, startTimeout, logPath)
}

// stopServer asks a running server to stop and waits until it stops answering.
// was is false when no server was running.
func stopServer(c *client) (bool, error) {
	if _, ok := c.info(); !ok {
		return false, nil
	}
	if _, err := c.do(http.MethodPost, "/api/server/stop", nil, nil); err != nil {
		return true, err
	}
	deadline := time.Now().Add(stopTimeout)
	for {
		if _, ok := c.info(); !ok {
			return true, nil
		}
		if time.Now().After(deadline) {
			return true, fmt.Errorf("the server still answers at %s after a stop request", c.base)
		}
		time.Sleep(pollEvery)
	}
}

// defaultLaunch starts exe in its own session with its output going to logFile.
func defaultLaunch(exe string, args []string, logFile *os.File) error {
	cmd := exec.Command(exe, args...)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func defaultOpenURL(u string) error {
	return exec.Command("open", u).Run()
}
