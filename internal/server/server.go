// Package server is DroidYard's core: the Manager that owns the device list,
// the config and the task list, persists them to a state file, and serves the
// HTTP API and the Server-Sent Events stream.
//
// The server binds to loopback unless a dashboard access token exists: New
// refuses a non-loopback listen address until then (see auth.go).
package server

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"droidyard/internal/adbctl"
	"droidyard/internal/auth"
	"droidyard/internal/emulator"
	"droidyard/internal/enrollprofiles"
	"droidyard/internal/perf"
	"droidyard/internal/sdk"
	"droidyard/internal/update"
)

const (
	defaultListen     = "127.0.0.1:9001"
	stateFileName     = "state.json"
	readHeaderTimeout = 15 * time.Second
	idleTimeout       = 120 * time.Second
	maxHeaderBytes    = 16 << 10
)

// shutdownGrace is how long the graceful HTTP shutdown may take. Tests shorten it.
var shutdownGrace = 5 * time.Second

// quiesceTimeout is how long a restart waits, in total, for the scheduler, the
// device batches and an in-flight create, run or delete before it execs anyway.
// Tests shorten it.
var quiesceTimeout = 10 * time.Second

// Options configures a Manager.
type Options struct {
	// Listen is host:port. Empty means the saved setting, then 127.0.0.1:9001.
	// A non-loopback address needs a dashboard access token.
	Listen string
	// Root is the data directory. It holds state.json. It is created with
	// mode 0700 if it does not exist.
	Root string
	// SDKRoot is the Android SDK folder DroidYard installs into and reads
	// from. Empty means the saved sdkPath, then Root/sdk. Point it at an
	// existing SDK (for example /Library/Android/SDK) to reuse that install.
	SDKRoot string
	// RepoBaseURL is the root of the SDK package repository. Empty means
	// Google's public repository. Tests point it at a local server.
	RepoBaseURL string
	// ADBPort is the adb server port every emulator and adb call uses. Zero
	// means emulator.DefaultADBPort (5038). Otherwise it must pass ParseADBPort's
	// rule: 1024 to 65535, and not 5037, Google's default.
	ADBPort int
}

// adbPortGoogle is adb's own default server port. DroidYard never uses it, so
// its adb server never shares or fights the one Android Studio or the user run.
const adbPortGoogle = 5037

// validADBPort reports whether port may be the adb server port.
func validADBPort(port int) bool {
	return port >= 1024 && port <= 65535 && port != adbPortGoogle
}

// ParseADBPort reads the text of DROIDYARD_ADB_PORT. It accepts a whole number
// from 1024 to 65535 other than 5037, and rejects everything else, empty text
// included.
func ParseADBPort(text string) (int, error) {
	n, err := strconv.Atoi(text)
	if err != nil || !validADBPort(n) {
		return 0, fmt.Errorf("DROIDYARD_ADB_PORT is %q: use a port number from 1024 to 65535, other than 5037 (Google's adb port)", text)
	}
	return n, nil
}

// Manager owns the device list, the config and the task list. Every change to
// them is saved to Root/state.json before the lock is released.
type Manager struct {
	root    string
	sdkRoot string
	listen  string
	// listenSaved is true when listen came from the saved config, not from
	// Options.Listen. Only then may ListenAndServe fall back to fallbackListen.
	listenSaved bool
	// listenExplicit is true when listen came from Options.Listen. An explicit
	// address is never moved: ListenAndServe only moves an address that was not
	// requested, and only off a port held by another program.
	listenExplicit bool
	fallbackListen string
	statePath      string
	repoBaseURL    string
	hub            *hub
	// freeBytes and enoughSpace are sdk.FreeBytes and sdk.EnoughSpace. Tests
	// replace them to simulate a full disk.
	freeBytes   func(path string) (int64, error)
	enoughSpace func(path string, need int64) (bool, error)
	imgs        imageCache // remote image list, guarded by its own mutex
	// emu is the environment for every emulator and adb call. Tests replace it.
	emu emulator.Env
	// adbRunner, when set, gives the adb runner for a device in place of emu.
	// Tests use it to put a fake adb behind the device operation routes.
	adbRunner func(Device) adbctl.Runner
	// consoleDial opens the emulator console of a device. Nil means the real
	// console. Tests put a fake behind it.
	consoleDial func(ctx context.Context, d Device) (consoleConn, error)
	// hostMem returns host RAM in bytes. Tests replace it.
	hostMem func() uint64
	// sampler holds the host CPU, RAM and pressure for GET /api/performance.
	// ListenAndServe starts it and stops it on shutdown.
	sampler *perf.Sampler
	// perfHistory holds the 60 s samples for the Performance tab. ListenAndServe
	// starts it with the sampler. Tests replace it.
	perfHistory *perf.History
	// bootTimeout is how long a started emulator may take to boot. adoptPoll
	// is how often an adopted emulator's pid is checked. Tests shorten both.
	bootTimeout time.Duration
	adoptPoll   time.Duration
	// now is the clock for run history. Tests replace it.
	now func() time.Time
	// allocMu serializes create, run and delete. It covers file and process
	// work but never a wait. Lock order: allocMu, then mu.
	allocMu sync.Mutex
	// batchWG counts the background device batches (batch.go). Tests wait on it.
	batchWG sync.WaitGroup
	// reservedNames holds the lowercase names that batches planned and have not
	// yet created or given up (batch.go). resMu guards it. Lock order: allocMu,
	// then mu, then resMu.
	resMu         sync.Mutex
	reservedNames map[string]bool

	// avdIgnoredPath and avdIgnoredErr are set by New when the saved AVD folder
	// could not be used at startup, so the server runs on Root/avd. The error is
	// the reason, such as "not a directory". Only New writes them.
	avdIgnoredPath string
	avdIgnoredErr  string

	mu      sync.Mutex // guards cfg, devices, tasks, queue and runs
	cfg     Config
	devices []Device
	history []RunEvent // run log, oldest first, pruned to cfg.HistoryDays
	tasks   []Task
	queue   taskQueue
	runs    map[string]runHandle // boot waits of starting devices, by device id
	// taskTimes holds the queue and finish times of the tasks in tasks, by id.
	taskTimes map[string]taskSpan
	// activity is the device action log for GET /api/activity. It has its own mutex.
	activity activityLog
	// statuses holds the last Internet and Management probe of each device, by
	// id (devstatus.go). statusMu guards it. It is never saved.
	statusMu sync.Mutex
	statuses map[string]deviceStatus
	// statusSeq numbers the enrollment starts and ends of all devices. enrollMark
	// holds, by device id, the statusSeq of the last one. A probe keeps the statusSeq
	// it started with, so a probe that an enrollment outran is recognised (devstatus.go).
	// Both are guarded by statusMu.
	statusSeq  uint64
	enrollMark map[string]uint64
	// statusEvery is the tick period of the status loop. statusMaxAge is how old
	// a cached status may be before the loop probes the device again. Tests
	// shorten both.
	statusEvery  time.Duration
	statusMaxAge time.Duration

	// The update check (updatecheck.go). updateLatest is the newest release tag
	// seen and updateDismissed the tag the user dismissed. updateMu guards both.
	// updateBusy is true while a check is fetching, so two checks never overlap.
	// releaseFetcher is nil in production, which means defaultReleaseFetcher.
	updateMu        sync.Mutex
	updateLatest    string
	updateDismissed string
	updateBusy      atomic.Bool
	releaseFetcher  update.ReleaseFetcher

	stopOnce sync.Once
	stopCh   chan struct{} // closed to ask ListenAndServe to shut down
	// restart is set by POST /api/server/restart before stopCh closes. After
	// the graceful shutdown ListenAndServe then calls reexec. Tests replace
	// reexec so they never exec.
	restart atomic.Bool
	reexec  func() error

	// sched is the scheduler's saved state, guarded by mu. schedEvery is the
	// tick period, schedRand picks a random device (n > 0) and schedKick wakes
	// the loop. Tests replace the first two.
	sched      schedState
	schedEvery time.Duration
	schedRand  func(n int) int
	schedKick  chan struct{}

	// authSt is the access token, the sessions and the login lockouts.
	authSt *authState
	// agentMu guards agentToks and agentLastUsed. agentToks holds the agent
	// tokens as stored (hashes only, agenttokens.go). agentLastUsed is the
	// last successful use of each token, in memory only.
	agentMu       sync.Mutex
	agentToks     []auth.AgentToken
	agentLastUsed map[string]time.Time
	// agentLoadErr is set when agent-tokens.json could not be read at startup
	// and was not moved aside. Creating and revoking tokens are refused while
	// it is set, so the file is never overwritten without the old tokens.
	agentLoadErr error
	// profMu guards profiles and profLoadErr. profiles holds the BYOD enrollment
	// profiles as stored, tokens included (enrollprofiles.go). The dashboard
	// profile routes return the token (the user wants it visible, 2026-11-27); no
	// log line, error, task or event carries one.
	profMu   sync.Mutex
	profiles []enrollprofiles.Profile
	// profLoadErr is set when enroll-profiles.json could not be read at startup
	// and was not moved aside. Saves are refused while it is set, so the file is
	// never overwritten.
	profLoadErr error
	// agentCreateMu serialises the agent create path from the quota and capacity
	// checks through the start (agentdevices.go), so two creates cannot both see
	// a free slot. It is taken before mu, never after.
	agentCreateMu sync.Mutex
	// agentFlightMu guards agentFlight: the exec, screenshot, logcat and wait
	// requests in flight per token ID (agentapi.go, agentAcquire).
	agentFlightMu sync.Mutex
	agentFlight   map[string]int
	// hosts is the list of non-loopback Host values to accept (guard.go).
	hosts hostRule
	// tlsActive is true while the listener serves HTTPS. tlsMu serializes
	// changes to the managed certificate files.
	tlsActive atomic.Bool
	tlsMu     sync.Mutex
	// servedCert is the hex SHA-256 of the certificate the listener actually
	// serves (a string, empty without TLS). The disk copy can change under a
	// running server, so this is what the challenge reports.
	servedCert atomic.Value
	// policyMu makes the token revoke and the config listen check one step.
	// Lock order: policyMu, then mu.
	policyMu sync.Mutex

	// launchctl runs launchctl with the given arguments and returns its output.
	// Nil means the real one. Tests replace it, so they never run launchctl.
	launchctl func(args ...string) (string, error)
	// agentsDir is the LaunchAgents folder. Empty means ~/Library/LaunchAgents.
	// Tests point it at a temp dir.
	agentsDir string
	// executable returns the path of this program. Nil means os.Executable.
	executable func() (string, error)
	// relayPort is the loopback port of the IPv4 relay (devrelay.go). It is
	// 18899 unless DROIDYARD_RELAY_PORT says otherwise.
	relayPort int
	// newRelay makes the relay. Nil means relay.New. Tests put a fake behind it.
	newRelay func() relayControl
	// relayMu serializes the relay's start and stop and every change of a
	// device's relay proxy. Lock order: relayMu, then mu. rl is the running
	// relay, or nil; it is written under both locks.
	relayMu sync.Mutex
	rl      relayControl
}

// New creates a Manager and loads Root/state.json if it exists. It returns an
// error if the file exists but cannot be read or parsed. A corrupt state file
// is left untouched, so the operator can move it aside.
//
// The listen address is Options.Listen, else the saved Config.Listen, else
// 127.0.0.1:9001. An explicit Options.Listen that is not loopback is an error
// when no token exists;
// a saved one that is not usable is ignored with a log line. A non-loopback
// address is usable only while a dashboard access token exists.
func New(opts Options) (*Manager, error) {
	listen, err := checkListen(opts.Listen)
	if err != nil {
		return nil, err
	}
	adbPort := opts.ADBPort
	if adbPort == 0 {
		adbPort = emulator.DefaultADBPort
	}
	if !validADBPort(adbPort) {
		return nil, fmt.Errorf("adb server port %d is not allowed: use 1024 to 65535, other than 5037", adbPort)
	}
	relayPort, err := relayPortFromEnv()
	if err != nil {
		return nil, err
	}
	if opts.Root == "" {
		return nil, errors.New("root directory is required")
	}
	root, err := filepath.Abs(opts.Root)
	if err != nil {
		return nil, fmt.Errorf("root directory: %w", err)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("create root directory: %w", err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		log.Printf("WARNING: cannot set %s to mode 0700 (%v); other users may be able to list it", root, err)
	}
	tokenSet := hasToken(root)
	if listenExposed(listen) && !tokenSet {
		return nil, fmt.Errorf("listen address %q is not loopback: network access needs an access token (run: droidyard token generate)", listen)
	}
	controlKey, err := auth.EnsureControlKey(root)
	if err != nil {
		return nil, fmt.Errorf("create the control key: %w", err)
	}
	sdkRoot := opts.SDKRoot
	if sdkRoot == "" {
		sdkRoot = filepath.Join(root, "sdk")
	}
	if sdkRoot, err = filepath.Abs(sdkRoot); err != nil {
		return nil, fmt.Errorf("sdk directory: %w", err)
	}
	m := &Manager{
		reservedNames:  map[string]bool{},
		sdkRoot:        sdkRoot,
		root:           root,
		listen:         listen,
		listenExplicit: opts.Listen != "",
		fallbackListen: defaultListen,
		statePath:      filepath.Join(root, stateFileName),
		repoBaseURL:    opts.RepoBaseURL,
		hub:            newHub(),
		freeBytes:      sdk.FreeBytes,
		enoughSpace:    sdk.EnoughSpace,
		emu: emulator.Env{
			SDKRoot: sdkRoot,
			Home:    filepath.Join(root, "android-home"),
			AVDHome: filepath.Join(root, "avd"),
			ADBPort: adbPort,
		},
		hostMem:     hostMemoryBytes,
		now:         time.Now,
		sampler:     perf.NewSampler(nil),
		bootTimeout: defaultBootTimeout,
		adoptPoll:   defaultAdoptPoll,
		runs:        make(map[string]runHandle),
		statuses:    make(map[string]deviceStatus),
		enrollMark:  make(map[string]uint64),
		stopCh:      make(chan struct{}),
		relayPort:   relayPort,
		reexec:      reexecSelf,
		schedEvery:  defaultSchedulerEvery,
		schedRand:   rand.IntN,
		schedKick:   make(chan struct{}, 1),

		statusEvery:  defaultStatusEvery,
		statusMaxAge: defaultStatusMaxAge,
	}
	m.authSt = newAuthState(root, controlKey)
	m.agentLastUsed = map[string]time.Time{}
	agentToks, agentErr := auth.LoadAgentTokens(root)
	if agentErr != nil {
		log.Printf("WARNING: agent tokens not loaded, no agent can sign in: %v", agentErr)
		moved, err := quarantineDamagedAgentTokens(root, agentErr)
		if err != nil {
			log.Printf("WARNING: agent tokens not moved aside: %v", err)
		}
		// A file moved to .damaged leaves a usable store. Anything else, such as
		// a read error or a failed move, keeps the file in place and blocks saves.
		if moved == "" {
			m.agentLoadErr = agentErr
		}
	}
	m.agentToks = agentToks
	m.loadEnrollProfiles(root)
	m.perfHistory = newPerfHistory(root)
	if err := m.load(); err != nil {
		return nil, err
	}
	// The SDK folder precedence is -sdk, then the saved sdkPath, then Root/sdk.
	// A saved folder that cannot be created or read is logged and skipped.
	if opts.SDKRoot == "" && m.cfg.SDKPath != "" {
		if err := usableSDKDir(m.cfg.SDKPath); err != nil {
			log.Printf("ignoring the saved SDK folder %s (%v); using %s", m.cfg.SDKPath, err, sdkRoot)
		} else {
			m.sdkRoot = m.cfg.SDKPath
			m.emu.SDKRoot = m.sdkRoot
		}
	}
	// The AVD folder is the saved avdPath, or Root/avd. A saved folder that
	// cannot be created or read is logged and skipped, as the SDK folder is.
	if m.cfg.AVDPath != "" {
		if err := usableSDKDir(m.cfg.AVDPath); err != nil {
			log.Printf("ignoring the saved AVD folder %s (%v); using %s", m.cfg.AVDPath, err, m.emu.AVDHome)
			m.avdIgnoredPath = m.cfg.AVDPath
			m.avdIgnoredErr = folderErrReason(err)
		} else {
			m.emu.AVDHome = m.cfg.AVDPath
		}
	}
	if opts.Listen == "" && m.cfg.Listen != "" {
		saved, err := checkSavedListen(m.cfg.Listen)
		if err == nil && listenExposed(saved) && !tokenSet {
			err = errors.New("network access needs an access token")
		}
		if err != nil {
			log.Printf("ignoring the saved listen address: %v", err)
		} else {
			m.listen = saved
			m.listenSaved = true
		}
	}
	return m, nil
}

// Handler returns the full request chain: the Host guard, the Origin guard,
// the access-token guard, then the routes.
func (m *Manager) Handler() http.Handler {
	return m.hostGuard(originGuard(m.authGuard(m.routes())))
}

// ListenAndServe serves the API on the listen address until ctx is cancelled,
// a client calls POST /api/server/stop, or the listener fails. It returns nil
// after a graceful shutdown.
func (m *Manager) ListenAndServe(ctx context.Context) error {
	// TLS is prepared before the port is taken: a failure there must not leave
	// a listener behind. With HTTPS on, the server never serves plain HTTP.
	tlsConfig, err := m.startupTLS()
	if err != nil {
		return fmt.Errorf("https: %w", err)
	}
	ln, err := net.Listen("tcp", m.listen)
	// A busy port that was not requested on the command line moves to the next
	// free port, unless a DroidYard holds it: that server is never moved, and the
	// error stands.
	droidYardBusy := false
	if err != nil && !m.listenExplicit && errors.Is(err, syscall.EADDRINUSE) {
		if isDroidYard(m.listen) {
			droidYardBusy = true
		} else if next, nextAddr := m.listenNextPort(); next != nil {
			if saveErr := m.saveMovedListen(nextAddr); saveErr != nil {
				_ = next.Close()
				return fmt.Errorf("save the listen address %s: %w", nextAddr, saveErr)
			}
			ln, err = next, nil
		}
	}
	if err != nil && m.listenSaved && !droidYardBusy && m.listen != m.fallbackListen {
		// A bad saved address must not leave the server unable to start, with
		// no way to repair it from the UI.
		log.Printf("cannot listen on the saved address %s (%v); using %s instead. Change the listen address in Config.", m.listen, err, m.fallbackListen)
		m.listen = m.fallbackListen
		ln, err = net.Listen("tcp", m.listen)
	}
	if err != nil {
		return fmt.Errorf("listen on %s: %w", m.listen, err)
	}
	m.refreshHosts()
	// The relay starts before the devices are adopted, so an adopted device
	// that has it on finds it running. closeRelay stops it on the way out.
	m.startRelayAtStartup()
	defer m.closeRelay()
	scheme := "http"
	if tlsConfig != nil {
		ln = tls.NewListener(ln, tlsConfig)
		sum := sha256.Sum256(tlsConfig.Certificates[0].Certificate[0])
		m.servedCert.Store(hex.EncodeToString(sum[:]))
		m.tlsActive.Store(true)
		scheme = "https"
	}
	// A copy interrupted by a crash leaves a clone temp folder behind. Remove
	// them before any request can use the AVD folder. A failure is logged only.
	removed, cleanErr := emulator.CleanCloneTemp(m.emu)
	if removed > 0 {
		log.Printf("removed %d leftover clone folders", removed)
	}
	if cleanErr != nil {
		log.Printf("clone cleanup: %v", cleanErr)
	}
	// Emulators outlive DroidYard, so adopt the ones an earlier run started
	// before any request can change their devices.
	m.reconcile()
	// The first sample is taken here, before the listener answers, so the
	// first GET /api/performance has data. The sampler stops with this call.
	samplerCtx, stopSampler := context.WithCancel(ctx)
	defer stopSampler()
	m.sampler.Start(samplerCtx)
	m.perfHistory.Start(samplerCtx)
	// loopsDone closes when the scheduler, the status loop, the lease checker
	// and the update check have all returned.
	var loops sync.WaitGroup
	loops.Add(4)
	go func() {
		defer loops.Done()
		m.schedulerLoop(samplerCtx)
	}()
	go func() {
		defer loops.Done()
		m.statusLoop(samplerCtx)
	}()
	go func() {
		defer loops.Done()
		m.leaseLoop(samplerCtx)
	}()
	go func() {
		defer loops.Done()
		m.updateLoop(samplerCtx)
	}()
	loopsDone := make(chan struct{})
	go func() {
		loops.Wait()
		close(loopsDone)
	}()
	srv := m.newHTTPServer()
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	log.Printf("listening on %s://%s (adb server port %d)", scheme, m.listen, m.emu.ADBPort)

	select {
	case <-ctx.Done():
		m.requestStop()
	case <-m.stopCh:
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}

	// Event streams end when stopCh closes, so Shutdown does not wait on them.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close()
		if !m.restart.Load() {
			return fmt.Errorf("shutdown: %w", err)
		}
		log.Printf("shutdown: %v; restarting anyway", err)
	}
	if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	if m.restart.Load() {
		// Emulators are separate processes and keep running; the new process
		// adopts them in reconcile.
		stopSampler()
		m.quiesce(loopsDone)
		// exec does not run deferred calls, so the relay is closed here.
		m.closeRelay()
		log.Printf("restarting")
		if err := m.reexec(); err != nil {
			return fmt.Errorf("restart: %w", err)
		}
	}
	return nil
}

// newHTTPServer is the listener's http.Server. There is no write timeout: the
// event stream is open for as long as the browser stays. JSON POST handlers set
// their own read deadline (limitRead).
func (m *Manager) newHTTPServer() *http.Server {
	return &http.Server{
		Handler:           m.Handler(),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}
}

// quiesce waits for the scheduler loop to exit, then for every device batch
// (batch.go) to finish its current device, then takes allocMu, so no create,
// run or delete is in flight when the process is replaced. The waits share one
// timer of quiesceTimeout; on a timeout it logs and goes on. allocMu is kept on
// purpose: the process is about to be replaced.
func (m *Manager) quiesce(loopsDone <-chan struct{}) {
	timeout := time.NewTimer(quiesceTimeout)
	defer timeout.Stop()
	// expired is set once the shared timer has fired. A channel delivers that
	// value only once, so after it is set no step selects on timeout.C again:
	// each later step only polls and then goes on.
	expired := false
	select {
	case <-loopsDone:
	case <-timeout.C:
		expired = true
		log.Printf("restart: the background loops did not stop within %s; restarting anyway", quiesceTimeout)
	}
	batchesDone := make(chan struct{})
	go func() {
		m.batchWG.Wait()
		close(batchesDone)
	}()
	if expired {
		select {
		case <-batchesDone:
		default:
			log.Printf("restart: a device batch was still running; restarting anyway")
		}
	} else {
		select {
		case <-batchesDone:
		case <-timeout.C:
			expired = true
			log.Printf("restart: a device batch did not finish within %s; restarting anyway", quiesceTimeout)
		}
	}
	if expired {
		// Take allocMu only if it is free now. Never wait for it.
		if !m.allocMu.TryLock() {
			log.Printf("restart: a device create, run or delete was still running; restarting anyway")
		}
		return
	}
	locked := make(chan struct{})
	go func() {
		m.allocMu.Lock()
		close(locked)
	}()
	select {
	case <-locked:
	case <-timeout.C:
		log.Printf("restart: a device create, run or delete did not finish within %s; restarting anyway", quiesceTimeout)
	}
}

// reexecSelf replaces this process with a new run of the same binary, with the
// same arguments and environment. It returns only on failure.
func reexecSelf() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find this program: %w", err)
	}
	return syscall.Exec(exe, os.Args, os.Environ())
}

// requestRestart asks ListenAndServe to shut down and then start the same
// program again. It is safe to call more than once.
// A stop that came first wins: once stopCh is closed a restart is ignored.
func (m *Manager) requestRestart() {
	m.stopOnce.Do(func() {
		m.restart.Store(true)
		close(m.stopCh)
	})
}

// requestStop asks ListenAndServe to shut down. It is safe to call more than once.
func (m *Manager) requestStop() {
	m.stopOnce.Do(func() { close(m.stopCh) })
}

// usableSDKDir creates dir if it is missing, then checks that it can be read.
// A path that is a file, or that cannot be created, is an error.
func usableSDKDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	_, err := os.ReadDir(dir)
	return err
}

// folderErrReason is the short reason in a folder error from usableSDKDir, such
// as "not a directory" or "permission denied", without the path.
func folderErrReason(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// checkSavedListen is checkListen for an address read from the saved config,
// which must also name a real port: port 0 would bind a random one.
func checkSavedListen(addr string) (string, error) {
	addr, err := checkListen(addr)
	if err != nil {
		return "", err
	}
	if err := validHostPort(addr); err != nil {
		return "", fmt.Errorf("listen address %q: %v", addr, err)
	}
	return addr, nil
}

// checkListen returns the listen address to use, or an error if it is not a
// host:port with a valid port. Whether a non-loopback host is allowed depends
// on the access token, which the caller checks.
func checkListen(addr string) (string, error) {
	if addr == "" {
		return defaultListen, nil
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("listen address %q: %w", addr, err)
	}
	if !validListenHost(host) {
		return "", fmt.Errorf("listen address %q: the host must be an IP address or a plain host name", addr)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 0 || n > 65535 {
		return "", fmt.Errorf("listen address %q: port must be 0 to 65535", addr)
	}
	return addr, nil
}

// portFallbackSpan is how many ports above a busy one listenNextPort tries.
const portFallbackSpan = 50

// portProbeTimeout bounds each request of the DroidYard probe.
const portProbeTimeout = 1500 * time.Millisecond

// listenNextPort tries the ports above m.listen's busy port on the same host,
// up to portFallbackSpan, and returns the first listener it gets with its
// address. It returns nil when no port in that range is free. The caller has
// already checked that the occupant is not DroidYard.
func (m *Manager) listenNextPort() (net.Listener, string) {
	host, portText, err := net.SplitHostPort(m.listen)
	if err != nil {
		return nil, ""
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 {
		return nil, ""
	}
	for next := port + 1; next <= port+portFallbackSpan && next <= 65535; next++ {
		addr := net.JoinHostPort(host, strconv.Itoa(next))
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			continue
		}
		log.Printf("port %d is used by another program; using port %d", port, next)
		return ln, addr
	}
	return nil, ""
}

// saveMovedListen makes addr the listen address and saves it to the config, so
// the CLI, which reads the saved address from state.json, finds the server. On a
// failed save the config keeps its old address.
func (m *Manager) saveMovedListen(addr string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	prev := m.cfg.Listen
	m.cfg.Listen = addr
	if err := m.saveLocked(); err != nil {
		m.cfg.Listen = prev
		return err
	}
	m.listen = addr
	m.listenSaved = true
	return nil
}

// probeRetries is how many more HTTP-only probes isDroidYard makes after the
// first pass finds no DroidYard. A DroidYard that holds the port but is not
// serving yet (between net.Listen and Serve) answers within this window.
const probeRetries = 2

// probeRetryTimeout bounds each retry request. Shorter than portProbeTimeout,
// so a silent port holder costs little time on each retry.
const probeRetryTimeout = 700 * time.Millisecond

// probeRetryDelay is the wait before each retry. A package var so tests can cut it.
var probeRetryDelay = 500 * time.Millisecond

// isDroidYard reports whether a DroidYard server answers at addr. The first pass
// asks over plain HTTP, then over HTTPS. The HTTPS probe skips certificate
// checks, because a DroidYard with TLS on uses a self-signed certificate and the
// probe only asks who is answering. If that pass finds nothing, probeRetries
// HTTP-only retries follow. It is called only when the port is busy, so the
// retries cost time only in the conflict case. A silent holder costs about 5.4 s.
func isDroidYard(addr string) bool {
	addr = probeAddr(addr)
	if probeDroidYardSchemes(addr, portProbeTimeout, "http", "https") {
		return true
	}
	for attempt := 0; attempt < probeRetries; attempt++ {
		time.Sleep(probeRetryDelay)
		if probeDroidYardSchemes(addr, probeRetryTimeout, "http") {
			return true
		}
	}
	return false
}

// probeDroidYardSchemes probes addr over each scheme in turn, with timeout for
// each request, and reports whether any of them answers like DroidYard.
func probeDroidYardSchemes(addr string, timeout time.Duration, schemes ...string) bool {
	for _, scheme := range schemes {
		tr := &http.Transport{DisableKeepAlives: true}
		if scheme == "https" {
			tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
		}
		client := &http.Client{Timeout: timeout, Transport: tr}
		found := probeDroidYard(client, scheme+"://"+addr)
		tr.CloseIdleConnections()
		if found {
			return true
		}
	}
	return false
}

// probeAddr maps a listen address whose host is empty or a wildcard (":9001",
// "0.0.0.0:9001", "[::]:9001") to the loopback address on the same port. A
// wildcard is a valid listen address but not a usable URL host. An address
// that does not split is returned unchanged.
func probeAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	switch host {
	case "", "0.0.0.0", "::":
		return net.JoinHostPort("127.0.0.1", port)
	}
	return addr
}

// probeDroidYard reports whether the server at base answers like DroidYard. A
// JSON /api/info with version and root is DroidYard. A 401 is a login wall, so
// /api/health decides instead, as cmd/droidyard's client.info does.
func probeDroidYard(client *http.Client, base string) bool {
	resp, err := client.Get(base + "/api/info")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return probeDroidYardHealth(client, base)
	}
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var info struct {
		Version string `json:"version"`
		Root    string `json:"root"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&info) != nil {
		return false
	}
	return info.Version != "" && info.Root != ""
}

// probeDroidYardHealth asks GET /api/health, which needs no login.
func probeDroidYardHealth(client *http.Client, base string) bool {
	resp, err := client.Get(base + "/api/health")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var h struct {
		OK      bool   `json:"ok"`
		Version string `json:"version"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&h) != nil {
		return false
	}
	return h.OK && h.Version != ""
}
