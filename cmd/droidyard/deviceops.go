package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Device control commands. Each one finds its device with resolveDevice, then
// calls one route in docs/dev/api-contract.md (parts A to C).

const (
	// streamTimeout covers uploads and downloads of up to 1 GiB.
	streamTimeout = 15 * time.Minute
	// execMargin is added to a command's own timeout, for adb and the reply.
	execMargin = 60 * time.Second
	// maxExecTimeout is the largest --timeout the server accepts.
	maxExecTimeout = 1800
)

// powerActions are the actions of POST /api/device/power.
var powerActions = []string{"screen-off", "wake", "home", "back", "recents", "reboot"}

// deviceFor makes the client and finds the one device named or identified by ref.
func (e *env) deviceFor(ref string) (*client, device, error) {
	c, err := e.client()
	if err != nil {
		return nil, device{}, err
	}
	d, err := resolveDevice(c, ref)
	if err != nil {
		return nil, device{}, err
	}
	return c, d, nil
}

// idQuery is the query string that names a device by id.
func idQuery(id string) string {
	return url.Values{"id": {id}}.Encode()
}

// reportOp prints the server's reply with --json, or text otherwise.
func (e *env) reportOp(raw []byte, text string) error {
	if e.jsonOut {
		if len(bytes.TrimSpace(raw)) == 0 {
			return e.emitJSON(map[string]bool{"ok": true})
		}
		return e.emitRaw(raw)
	}
	_, err := fmt.Fprintln(e.out, text)
	return err
}

// postOp sends one POST for device d. The device id is added to body.
func (e *env) postOp(c *client, d device, route string, body map[string]any, text string) error {
	body["id"] = d.ID
	raw, err := c.do(http.MethodPost, route, body, nil)
	if err != nil {
		return err
	}
	return e.reportOp(raw, text)
}

func cmdInfo(e *env, args []string) error {
	pos, err := parseArgs(e.flags("info"), args)
	if err != nil {
		return err
	}
	if err := expectArgs(pos, 1, "info needs one device name or id"); err != nil {
		return err
	}
	c, d, err := e.deviceFor(pos[0])
	if err != nil {
		return err
	}
	var reply struct {
		Device struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"device"`
		Info struct {
			Model         string   `json:"model"`
			Release       string   `json:"release"`
			SDK           string   `json:"sdk"`
			ABI           string   `json:"abi"`
			Manufacturer  string   `json:"manufacturer"`
			BootCompleted bool     `json:"bootCompleted"`
			GMS           bool     `json:"gms"`
			Owners        []string `json:"owners"`
		} `json:"info"`
	}
	raw, err := c.do(http.MethodGet, "/api/device/info?"+idQuery(d.ID), nil, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	in := reply.Info
	owners := "none"
	if len(in.Owners) > 0 {
		owners = strings.Join(in.Owners, "; ")
	}
	e.table(nil, [][]string{
		{"Name", d.Name},
		{"ID", d.ID},
		{"State", reply.Device.State},
		{"Model", in.Model},
		{"Manufacturer", in.Manufacturer},
		{"Android", in.Release},
		{"SDK", in.SDK},
		{"ABI", in.ABI},
		{"Boot completed", yesNo(in.BootCompleted)},
		{"Google Play services", yesNo(in.GMS)},
		{"Owners", owners},
	})
	return nil
}

func cmdPackages(e *env, args []string) error {
	fset := e.flags("packages")
	all := fset.Bool("all", false, "list every package, not only the third-party ones")
	pos, err := parseArgs(fset, args)
	if err != nil {
		return err
	}
	if err := expectArgs(pos, 1, "packages needs one device name or id"); err != nil {
		return err
	}
	c, d, err := e.deviceFor(pos[0])
	if err != nil {
		return err
	}
	q := url.Values{"id": {d.ID}, "thirdParty": {"1"}}
	if *all {
		q.Set("thirdParty", "0")
	}
	var reply struct {
		Packages []string `json:"packages"`
	}
	raw, err := c.do(http.MethodGet, "/api/device/packages?"+q.Encode(), nil, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	if len(reply.Packages) == 0 {
		if *all {
			fmt.Fprintf(e.out, "No packages on %s.\n", d.Name)
		} else {
			fmt.Fprintf(e.out, "No third-party packages on %s. Use --all to list every package.\n", d.Name)
		}
		return nil
	}
	for _, p := range reply.Packages {
		fmt.Fprintln(e.out, p)
	}
	return nil
}

func cmdInstall(e *env, args []string) error {
	pos, err := parseArgs(e.flags("install"), args)
	if err != nil {
		return err
	}
	if err := expectArgs(pos, 2, "install needs a device and an .apk file"); err != nil {
		return err
	}
	file := pos[1]
	if !strings.HasSuffix(strings.ToLower(file), ".apk") {
		return usageError{"install needs a file that ends in .apk"}
	}
	if err := checkLocalFile(file); err != nil {
		return err
	}
	c, d, err := e.deviceFor(pos[0])
	if err != nil {
		return err
	}
	var reply struct {
		Output string `json:"output"`
	}
	raw, err := c.typed(http.MethodPost, "/api/device/install",
		formUpload(file, []formPart{{"id", d.ID}}, nil), streamTimeout, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	fmt.Fprintf(e.out, "Installed %s on %s\n", filepath.Base(file), d.Name)
	if out := strings.TrimSpace(reply.Output); out != "" {
		fmt.Fprintln(e.out, out)
	}
	return nil
}

// cmdUninstall removes an app from a device (uninstall <name|id> <package>),
// or with no arguments removes DroidYard from this Mac (see selfuninstall.go).
func cmdUninstall(e *env, args []string) error {
	fs := e.flags("uninstall")
	var all, yes bool
	fs.BoolVar(&all, "all", false, "with no arguments: also delete the virtual devices and their folder")
	fs.BoolVar(&yes, "yes", false, "with no arguments: remove DroidYard without asking")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	self, err := uninstallTarget(pos, all, yes)
	if err != nil {
		return err
	}
	if self {
		return cmdSelfUninstall(e, all, yes)
	}
	c, d, err := e.deviceFor(pos[0])
	if err != nil {
		return err
	}
	return e.postOp(c, d, "/api/device/uninstall", map[string]any{"package": pos[1]},
		fmt.Sprintf("Uninstalled %s from %s", pos[1], d.Name))
}

func cmdStartApp(e *env, args []string) error {
	pos, err := parseArgs(e.flags("start-app"), args)
	if err != nil {
		return err
	}
	if err := expectArgs(pos, 2, "start-app needs a device and a package name"); err != nil {
		return err
	}
	c, d, err := e.deviceFor(pos[0])
	if err != nil {
		return err
	}
	return e.postOp(c, d, "/api/device/start-app", map[string]any{"package": pos[1]},
		fmt.Sprintf("Started %s on %s", pos[1], d.Name))
}

func cmdOpenURL(e *env, args []string) error {
	pos, err := parseArgs(e.flags("open-url"), args)
	if err != nil {
		return err
	}
	if err := expectArgs(pos, 2, "open-url needs a device and a URL"); err != nil {
		return err
	}
	c, d, err := e.deviceFor(pos[0])
	if err != nil {
		return err
	}
	return e.postOp(c, d, "/api/device/open-url", map[string]any{"url": pos[1]},
		fmt.Sprintf("Opened %s on %s", pos[1], d.Name))
}

func cmdPush(e *env, args []string) error {
	pos, err := parseArgs(e.flags("push"), args)
	if err != nil {
		return err
	}
	if err := expectArgs(pos, 3, "push needs a device, a local file and a path on the device"); err != nil {
		return err
	}
	local, devicePath := pos[1], pos[2]
	if err := checkLocalFile(local); err != nil {
		return err
	}
	c, d, err := e.deviceFor(pos[0])
	if err != nil {
		return err
	}
	raw, err := c.typed(http.MethodPost, "/api/device/push",
		formUpload(local, []formPart{{"id", d.ID}}, []formPart{{"devicePath", devicePath}}), streamTimeout, nil)
	if err != nil {
		return err
	}
	return e.reportOp(raw, fmt.Sprintf("Pushed %s to %s on %s", filepath.Base(local), devicePath, d.Name))
}

func cmdPull(e *env, args []string) error {
	fset := e.flags("pull")
	out := fset.String("o", "", "local file to write (default: the base name of the device file, in the current folder)")
	pos, err := parseArgs(fset, args)
	if err != nil {
		return err
	}
	if err := expectArgs(pos, 2, "pull needs a device and a path on the device"); err != nil {
		return err
	}
	devicePath := pos[1]
	target := *out
	if target == "" {
		target = path.Base(devicePath)
		if target == "." || target == ".." || target == "/" {
			return usageError{"pull needs a file path on the device; use -o to name the local file"}
		}
	}
	c, d, err := e.deviceFor(pos[0])
	if err != nil {
		return err
	}
	q := url.Values{"id": {d.ID}, "path": {devicePath}}
	n, err := writeNewFile(target, func(w io.Writer) (int64, error) {
		resp, err := c.stream("/api/device/pull?"+q.Encode(), streamTimeout)
		if err != nil {
			return 0, err
		}
		defer resp.Body.Close()
		return io.Copy(w, resp.Body)
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(e.out, "Pulled %s from %s to %s (%d bytes)\n", devicePath, d.Name, target, n)
	return nil
}

func cmdScreenshot(e *env, args []string) error {
	fset := e.flags("screenshot")
	out := fset.String("o", "", "PNG file to write (default: droidyard-<device>-<time>.png in the current folder)")
	pos, err := parseArgs(fset, args)
	if err != nil {
		return err
	}
	if err := expectArgs(pos, 1, "screenshot needs one device name or id"); err != nil {
		return err
	}
	c, d, err := e.deviceFor(pos[0])
	if err != nil {
		return err
	}
	target := *out
	if target == "" {
		target = fmt.Sprintf("droidyard-%s-%s.png", fileSafe(d.Name), time.Now().Format("20060102-150405"))
	}
	n, err := writeNewFile(target, func(w io.Writer) (int64, error) {
		resp, err := c.stream("/api/device/screenshot?"+idQuery(d.ID), streamTimeout)
		if err != nil {
			return 0, err
		}
		defer resp.Body.Close()
		return io.Copy(w, resp.Body)
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(e.out, "Saved screenshot of %s to %s (%d bytes)\n", d.Name, target, n)
	return nil
}

func cmdPower(e *env, args []string) error {
	pos, err := parseArgs(e.flags("power"), args)
	if err != nil {
		return err
	}
	if err := expectArgs(pos, 2, "power needs a device and an action: "+strings.Join(powerActions, ", ")); err != nil {
		return err
	}
	action := pos[1]
	if !slices.Contains(powerActions, action) {
		return usageError{fmt.Sprintf("power action %q is not one of: %s", action, strings.Join(powerActions, ", "))}
	}
	c, d, err := e.deviceFor(pos[0])
	if err != nil {
		return err
	}
	return e.postOp(c, d, "/api/device/power", map[string]any{"action": action},
		fmt.Sprintf("Sent %s to %s", action, d.Name))
}

func cmdWipe(e *env, args []string) error {
	fset := e.flags("wipe")
	yes := fset.Bool("yes", false, "erase the device without asking")
	// --window is the default, as for run. It stays accepted for old scripts.
	fset.Bool("window", false, "start with the emulator window (the default; kept for old scripts)")
	headless := fset.Bool("headless", false, "start without an emulator window after the wipe")
	pos, err := parseArgs(fset, args)
	if err != nil {
		return err
	}
	given := map[string]bool{}
	fset.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if given["window"] && *headless {
		return usageError{"--window and --headless cannot be used together"}
	}
	if err := expectArgs(pos, 1, "wipe needs one device name or id"); err != nil {
		return err
	}
	if !*yes {
		// Refused before any request is sent. The text goes to stderr, so
		// --json output on stdout stays clean.
		fmt.Fprintf(e.errOut, "wipe %s erases all of its user data (apps, accounts, files and settings),\n"+
			"then starts it again with the data gone. Run again with --yes to do it. Nothing was sent.\n", pos[0])
		return &codeError{code: 2}
	}
	c, d, err := e.deviceFor(pos[0])
	if err != nil {
		return err
	}
	var reply device
	body := map[string]any{"id": d.ID, "confirm": true, "window": !*headless}
	raw, err := c.do(http.MethodPost, "/api/device/wipe", body, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	fmt.Fprintf(e.out, "Wiping %s (state: %s). Its data is erased on the next start. Check progress with: droidyard list\n", d.Name, reply.State)
	return nil
}

func cmdArgs(e *env, args []string) error {
	// Emulator flags start with one dash, so this command reads its own
	// options: --clear, --json and --addr. Everything else is a word. A "--"
	// ends the options, for a flag that starts with two dashes.
	var clearArgs bool
	var words []string
	for i := 0; i < len(args); i++ {
		tok := args[i]
		switch {
		case tok == "--":
			words = append(words, args[i+1:]...)
			i = len(args)
		case tok == "--clear":
			clearArgs = true
		case tok == "--json":
			e.jsonOut = true
		case tok == "--addr":
			if i+1 >= len(args) {
				return usageError{"--addr needs a value"}
			}
			i++
			e.addr, e.addrGiven = args[i], true
		case strings.HasPrefix(tok, "--addr="):
			e.addr, e.addrGiven = strings.TrimPrefix(tok, "--addr="), true
		default:
			words = append(words, tok)
		}
	}
	if len(words) == 0 {
		return usageError{"args needs one device name or id"}
	}
	ref, flags := words[0], words[1:]
	if clearArgs && len(flags) > 0 {
		return usageError{"args takes either --clear or emulator flags, not both"}
	}
	if !clearArgs && len(flags) == 0 {
		return usageError{"args needs emulator flags to store, or --clear to remove the stored ones"}
	}
	tokens := make([]string, 0, len(flags)) // never nil: the server needs a list
	tokens = append(tokens, flags...)
	c, d, err := e.deviceFor(ref)
	if err != nil {
		return err
	}
	var reply struct {
		Message string `json:"message"`
	}
	raw, err := c.do(http.MethodPost, "/api/device/args", map[string]any{"id": d.ID, "args": tokens}, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	shown := "none"
	if len(tokens) > 0 {
		shown = strings.Join(tokens, " ")
	}
	fmt.Fprintf(e.out, "Emulator args for %s: %s. %s\n", d.Name, shown, reply.Message)
	return nil
}

func cmdExec(e *env, args []string) error {
	fset := e.flags("exec")
	timeout := fset.Int("timeout", 120, "seconds before the command is stopped (0 to 1800)")
	before, command, ok := splitAtDashDash(args)
	if !ok {
		return usageError{"exec needs -- before the command: droidyard exec <device> -- <command...>"}
	}
	pos, err := parseArgs(fset, before)
	if err != nil {
		return err
	}
	if err := expectArgs(pos, 1, "exec needs one device name or id before --"); err != nil {
		return err
	}
	if len(command) == 0 {
		return usageError{"exec needs a command after --"}
	}
	if *timeout < 0 || *timeout > maxExecTimeout {
		return usageError{fmt.Sprintf("--timeout must be 0 to %d seconds", maxExecTimeout)}
	}
	c, d, err := e.deviceFor(pos[0])
	if err != nil {
		return err
	}
	// One argument is already a shell command line ("echo hi; id"), so it goes
	// as it is. Two or more words are separate arguments, so each one is quoted.
	line := shellJoin(command)
	if len(command) == 1 {
		line = command[0]
	}
	body, err := jsonBody(map[string]any{"id": d.ID, "command": line, "timeoutSec": *timeout})
	if err != nil {
		return err
	}
	var reply struct {
		Output    string `json:"output"`
		ExitCode  int    `json:"exitCode"`
		TimedOut  bool   `json:"timedOut"`
		Truncated bool   `json:"truncated"`
	}
	raw, err := c.typed(http.MethodPost, "/api/device/exec", body,
		time.Duration(*timeout)*time.Second+execMargin, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		if err := e.emitRaw(raw); err != nil {
			return err
		}
	} else {
		fmt.Fprint(e.out, reply.Output)
	}
	if reply.Truncated {
		fmt.Fprintln(e.errOut, "droidyard: the output was longer than 1 MiB and was cut off")
	}
	if reply.TimedOut {
		// 124 is the exit code of timeout(1). The device gave no exit code.
		return &codeError{code: 124, msg: fmt.Sprintf("the command was stopped after %d s (timeout)", *timeout)}
	}
	return remoteExit(reply.ExitCode)
}

// remoteExit turns the remote exit code into the CLI's. Codes above 125 are
// capped at 125, because 126 and up have shell meanings of their own.
func remoteExit(code int) error {
	switch {
	case code == 0:
		return nil
	case code < 0:
		return &codeError{code: 1}
	case code > 125:
		return &codeError{code: 125}
	}
	return &codeError{code: code}
}

// splitAtDashDash splits args at the first "--". ok is false when there is none.
func splitAtDashDash(args []string) (before, after []string, ok bool) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:], true
		}
	}
	return args, nil, false
}

// shellJoin quotes each word for the device's shell, so that the words arrive
// as they were typed: `sh -c "echo a b"` stays three words. Words made only of
// safe characters are not quoted.
func shellJoin(words []string) string {
	out := make([]string, 0, len(words))
	for _, w := range words {
		out = append(out, shellQuote(w))
	}
	return strings.Join(out, " ")
}

func shellQuote(w string) string {
	safe := w != ""
	for _, r := range w {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("@%+=:,./-_", r)
		if !ok {
			safe = false
			break
		}
	}
	if safe {
		return w
	}
	return "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
}

// fileSafe keeps letters, digits, '-' and '_' and turns anything else into '_'.
func fileSafe(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	if b.Len() == 0 {
		return "device"
	}
	return b.String()
}

// checkLocalFile refuses a path that is not a regular file, before any request is sent.
func checkLocalFile(p string) error {
	info, err := os.Stat(p)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return usageError{fmt.Sprintf("%s is not a regular file", p)}
	}
	return nil
}

// writeNewFile creates target and fills it. It never overwrites: an existing
// file is an error. On failure the new file is removed again.
func writeNewFile(target string, fill func(io.Writer) (int64, error)) (int64, error) {
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return 0, fmt.Errorf("%s already exists; nothing was written (pick another name with -o)", target)
	}
	if err != nil {
		return 0, err
	}
	n, err := fill(f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(target)
		return 0, err
	}
	return n, nil
}

// The request helpers below are for the routes that need more than client.do
// gives: a multipart body (client.once always sends application/json), or a
// timeout longer than 60 s. They use the same connection rules as client.go:
// the same control-key proof, the same certificate pin and the same scheme
// fallback. They are written here so client.go stays unchanged.

// bodyFunc makes a request body and returns its content type. It is called
// again when the other scheme is tried, so an upload opens its file afresh.
type bodyFunc func() (io.Reader, string, error)

// jsonBody makes a JSON request body.
func jsonBody(v any) (bodyFunc, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return func() (io.Reader, string, error) {
		return bytes.NewReader(b), "application/json", nil
	}, nil
}

// formPart is one plain field of a multipart body.
type formPart struct{ name, value string }

// formUpload makes a multipart/form-data body: the fields before, then the
// file as "file" (its name is the base name of local), then the fields after.
// The file is streamed, not read into memory.
func formUpload(local string, before, after []formPart) bodyFunc {
	return func() (io.Reader, string, error) {
		f, err := os.Open(local)
		if err != nil {
			return nil, "", err
		}
		pr, pw := io.Pipe()
		mw := multipart.NewWriter(pw)
		go func() {
			defer f.Close()
			pw.CloseWithError(writeForm(mw, f, filepath.Base(local), before, after))
		}()
		return pr, mw.FormDataContentType(), nil
	}
}

func writeForm(mw *multipart.Writer, f io.Reader, name string, before, after []formPart) error {
	for _, p := range before {
		if err := mw.WriteField(p.name, p.value); err != nil {
			return err
		}
	}
	part, err := mw.CreateFormFile("file", name)
	if err != nil {
		return err
	}
	if _, err := io.Copy(part, f); err != nil {
		return err
	}
	for _, p := range after {
		if err := mw.WriteField(p.name, p.value); err != nil {
			return err
		}
	}
	return mw.Close()
}

// typed sends one request with its own body and timeout. A JSON reply is
// decoded into reply when reply is not nil, and the raw reply is returned.
func (c *client) typed(method, route string, body bodyFunc, timeout time.Duration, reply any) ([]byte, error) {
	resp, err := c.sendTyped(method, route, body, timeout)
	if err != nil {
		return nil, c.unreachable(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes))
	if err != nil {
		return nil, err
	}
	if err := c.checkStatus(resp.StatusCode, raw); err != nil {
		return nil, err
	}
	if reply != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, reply); err != nil {
			return nil, fmt.Errorf("unexpected reply from server: %w", err)
		}
	}
	return raw, nil
}

// stream sends a GET and returns a 2xx reply for the caller to read and close.
// Any other answer becomes an error with the server's text.
func (c *client) stream(route string, timeout time.Duration) (*http.Response, error) {
	resp, err := c.sendTyped(http.MethodGet, route, nil, timeout)
	if err != nil {
		return nil, c.unreachable(err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes))
		return nil, c.checkStatus(resp.StatusCode, raw)
	}
	return resp, nil
}

// checkStatus turns a non-2xx answer into an error, with the same wording as client.do.
func (c *client) checkStatus(code int, raw []byte) error {
	switch {
	case code == http.StatusUnauthorized && c.keyBad:
		return errors.New("the server wants a login; control key ignored: bad permissions (control.key in the data folder must be a regular file you own, mode 600)")
	case code == http.StatusUnauthorized:
		return errors.New("the server wants a login and did not accept this machine's control key, or could not prove it holds it (is the data folder the same one the server uses? try: -root)")
	case code < 200 || code > 299:
		return serverError(code, raw)
	}
	return nil
}

// unreachable turns a connection error into the message client.do gives.
func (c *client) unreachable(err error) error {
	if strings.Contains(err.Error(), "not the one in the DroidYard data folder") {
		return fmt.Errorf("the server at %s uses a certificate this data folder does not know, and it did not prove that it holds the control key (is -root the folder the server uses?)", c.base)
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return fmt.Errorf("the server at %s did not answer in time: %w", c.base, err)
	}
	return fmt.Errorf("no DroidYard server answers at %s (start one with: droidyard start)", c.base)
}

// sendTyped is client.send with a body of its own type. It tries the other
// scheme once when the first one fails, as client.send does.
func (c *client) sendTyped(method, route string, body bodyFunc, timeout time.Duration) (*http.Response, error) {
	resp, err := c.onceTyped(method, route, body, timeout)
	if c.switched || (err == nil && !wrongScheme(resp)) {
		return resp, err
	}
	if resp != nil {
		resp.Body.Close()
	}
	orig := c.base
	if strings.HasPrefix(orig, "https://") {
		c.base = "http://" + strings.TrimPrefix(orig, "https://")
	} else {
		c.base = "https://" + strings.TrimPrefix(orig, "http://")
	}
	resp2, err2 := c.onceTyped(method, route, body, timeout)
	if err2 == nil && wrongScheme(resp2) {
		resp2.Body.Close()
		err2 = errors.New("the server answered as the wrong scheme")
	}
	if err2 != nil {
		c.base = orig
		if err == nil {
			err = err2
		}
		return nil, err
	}
	c.switched = true
	return resp2, nil
}

// onceTyped sends one request to c.base, with the control key when the server
// proves it holds it. It mirrors client.once.
func (c *client) onceTyped(method, route string, body bodyFunc, timeout time.Duration) (*http.Response, error) {
	var rd io.Reader
	var contentType string
	if body != nil {
		r, ct, err := body()
		if err != nil {
			return nil, err
		}
		rd, contentType = r, ct
	}
	req, err := http.NewRequest(method, c.base+route, rd)
	if err != nil {
		if closer, ok := rd.(io.Closer); ok {
			closer.Close()
		}
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	scheme := "http"
	if strings.HasPrefix(c.base, "https://") {
		scheme = "https"
	}
	st := &connState{}
	tr := c.transport(scheme, st)
	hc := &http.Client{Timeout: timeout, Transport: tr}
	if key := c.controlKey(); key != "" {
		if c.prove(hc, st, key) {
			req.Header.Set("Authorization", "Bearer "+key)
		} else {
			tr.CloseIdleConnections()
		}
	}
	resp, err := hc.Do(req)
	if err != nil {
		tr.CloseIdleConnections()
		return nil, err
	}
	resp.Body = idleCloser{resp.Body, tr}
	return resp, nil
}
