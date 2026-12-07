package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// What the installer puts on this Mac. scripts/uninstall-droidyard.sh removes
// the same things.
const (
	agentLabel = "com.droidyard.agent"
	receiptID  = "com.droidyard.pkg"
	appFolder  = "/Library/Application Support/DroidYard"
	appBinary  = appFolder + "/droidyard"
	appLink    = "/usr/local/bin/droidyard"

	// stopChecks is how many times a stopping device is looked up before the
	// uninstall gives up on it.
	stopChecks = 60
)

const noUserMsg = "No logged-in user found. Run this with sudo from the user's Terminal."

// uninstallTarget says which uninstall the arguments ask for. No arguments
// removes DroidYard from this Mac. Two arguments remove one app from a device.
// It has no side effects, so the dispatch can be tested on its own.
func uninstallTarget(pos []string, all, yes bool) (self bool, err error) {
	switch len(pos) {
	case 0:
		return true, nil
	case 2:
		if all || yes {
			return false, usageError{"--all and --yes apply only when removing DroidYard: droidyard uninstall [--all] [--yes]"}
		}
		return false, nil
	default:
		return false, usageError{"uninstall takes <name|id> <package> to remove an app from a device, or no arguments to remove DroidYard from this Mac: sudo droidyard uninstall [--all] [--yes]"}
	}
}

// cmdSelfUninstall removes DroidYard from this Mac. It is the no-argument form
// of uninstall. Every step is in selfUninstall.uninstall.
func cmdSelfUninstall(e *env, all, yes bool) error {
	u := &selfUninstall{
		all:         all,
		yes:         yes,
		euid:        os.Geteuid(),
		sudoUser:    os.Getenv("SUDO_USER"),
		terminal:    isTerminal(e.in),
		in:          e.in,
		out:         e.out,
		consoleUser: consoleOwner,
		lookupUser:  lookupMacUser,
		run:         runQuiet,
		devices:     e.uninstallDevices,
		stopDevice:  e.uninstallStopDevice,
		stopServer:  e.uninstallStopServer,
		pause:       func() { time.Sleep(time.Second) },
	}
	return u.uninstall()
}

// selfUninstall removes DroidYard from this Mac. Everything it does to the
// outside world goes through a field, so the tests run in a temp folder with a
// fake runner and never reach launchctl, pkgutil, the real server or the real
// data folder.
type selfUninstall struct {
	prefix   string // "" on a Mac; a temp folder in tests. Installer paths are joined under it.
	all      bool   // also delete the virtual devices, the data folder and a custom AVD folder
	yes      bool   // do not ask first
	terminal bool   // a terminal is attached, so the question can be asked
	in       io.Reader
	out      io.Writer

	euid     int
	sudoUser string // SUDO_USER, "" when not run through sudo

	consoleUser func() (string, error)
	lookupUser  func(name string) (uid int, home string, err error)
	run         func(name string, args ...string) error

	// removeAsUser deletes a path as the user, not as root. Nil means
	// uninstall sets it to userRemover once it knows the user's group.
	removeAsUser func(path string) error

	// The server at the saved address of the data folder root. reachable is
	// false when nothing answers, and then no device is running.
	devices    func(root string) (running []device, reachable bool, err error)
	stopDevice func(root, id string) error
	stopServer func(root string) error
	pause      func() // waits between two looks at a stopping device
}

func (u *selfUninstall) uninstall() error {
	if u.euid != 0 {
		return errors.New("run: sudo droidyard uninstall")
	}
	name, err := u.userName()
	if err != nil {
		return err
	}
	uid, home, err := u.lookupUser(name)
	if err != nil {
		return fmt.Errorf("find user %s: %w", name, err)
	}
	if u.removeAsUser == nil {
		gid, err := lookupMacGroup(name)
		if err != nil {
			return err
		}
		u.removeAsUser = userRemover(uid, gid)
	}

	data := filepath.Join(home, "Library", "Application Support", "DroidYard")
	if pathExists(data) && viaSymlink(data) {
		return fmt.Errorf("refusing: %s is a symlink or sits behind one. Nothing was removed", data)
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", agentLabel+".plist")
	logFile := filepath.Join(home, "Library", "Logs", "DroidYard.log")
	sdkDir := filepath.Join(data, "sdk")
	app := u.at(appFolder)
	bin := u.at(appBinary)
	link := u.at(appLink)

	running, reachable, err := u.devices(data)
	// A saved address the CLI cannot use (a specific non-loopback IP) does not
	// stop the uninstall. The devices cannot be checked, so the plan says so and
	// the server is not asked to stop. A server that answers with an error does stop it.
	var unknown string
	switch {
	case err != nil && !reachable:
		unknown = err.Error()
	case err != nil:
		return fmt.Errorf("ask the server for its devices: %w", err)
	}
	if len(running) > 0 && !u.all {
		return fmt.Errorf("devices are running (%s). Stop them first, or run: sudo droidyard uninstall --all to stop them and delete every device", deviceNames(running))
	}

	// Decide what happens to the data folder before anything is changed.
	sdkSaved, avdSaved, cfgErr := savedFolders(data)
	keepSDK := ""
	switch {
	case cfgErr != nil:
		keepSDK = "state.json cannot be read, so the SDK is kept"
	case sdkSaved != "" && filepath.Clean(sdkSaved) != sdkDir && within(sdkDir, filepath.Clean(sdkSaved)):
		keepSDK = "the saved SDK folder " + sdkSaved + " is inside it, so the SDK is kept"
	case avdSaved != "" && within(sdkDir, filepath.Clean(avdSaved)):
		keepSDK = "the virtual devices folder is inside it, so the SDK is kept"
	}
	customAVD, avdKeep := "", ""
	switch {
	case !u.all:
	case cfgErr != nil:
		avdKeep = "Keeps any custom AVD folder: state.json cannot be read"
	case avdSaved != "":
		clean := filepath.Clean(avdSaved)
		why := avdFolderProblem(clean, home)
		switch {
		case within(data, clean):
			// Deleted with the data folder.
		case why != "":
			avdKeep = fmt.Sprintf("Keeps the AVD folder %s: %s", clean, why)
		case !pathExists(clean):
			// Nothing to delete.
		case viaSymlink(clean):
			avdKeep = fmt.Sprintf("Keeps the AVD folder %s: it is a symlink or sits behind one", clean)
		default:
			customAVD = clean
		}
	}

	// Plan.
	fmt.Fprintf(u.out, "DroidYard uninstall (user: %s)\n\n", name)
	fmt.Fprintln(u.out, "  Will stop the server and remove:")
	fmt.Fprintf(u.out, "    %s\n", plist)
	fmt.Fprintf(u.out, "    %s   (only if it links to the app)\n", link)
	fmt.Fprintf(u.out, "    %s\n", app)
	fmt.Fprintf(u.out, "    %s\n", logFile)
	fmt.Fprintf(u.out, "    the installer receipt %s\n", receiptID)
	if len(running) > 0 {
		fmt.Fprintf(u.out, "  Will stop the running devices first: %s\n", deviceNames(running))
	}
	if unknown != "" {
		fmt.Fprintf(u.out, "  Could not reach the server at its saved address (%s). Running devices cannot be checked: stop them yourself if any run.\n", unknown)
	}
	if u.all {
		fmt.Fprintf(u.out, "  Will also delete the data folder, with its devices, settings, SDK and system images:\n    %s\n", data)
		if customAVD != "" {
			fmt.Fprintf(u.out, "  Will also delete the virtual devices in the AVD folder set in settings, and the folder if it ends up empty:\n    %s\n", customAVD)
		}
	} else {
		fmt.Fprintf(u.out, "  Keeps the data folder, with devices, settings and system images:\n    %s\n", data)
		switch {
		case keepSDK != "":
			fmt.Fprintf(u.out, "  %s\n", keepSDK)
		case pathExists(sdkDir):
			fmt.Fprintf(u.out, "  Will delete the downloaded SDK:\n    %s\n", sdkDir)
		}
	}
	if avdKeep != "" {
		fmt.Fprintf(u.out, "  %s\n", avdKeep)
	}
	fmt.Fprintln(u.out)

	if !u.yes {
		if !u.terminal || u.in == nil {
			return errors.New("nothing removed: there is no terminal to ask on. Run again with --yes to remove without the question")
		}
		fmt.Fprint(u.out, "Continue? [y/N] ")
		line, _ := bufio.NewReader(u.in).ReadString('\n')
		if answer := strings.ToLower(strings.TrimSpace(line)); answer != "y" && answer != "yes" {
			fmt.Fprintln(u.out, "Nothing done.")
			return nil
		}
	}

	// Do.
	if len(running) > 0 {
		if err := u.stopRunning(data, running); err != nil {
			return err
		}
	}
	// Unload the agent before the server is stopped, so launchd does not start
	// the server again. A missing agent is not an error.
	_ = u.run("launchctl", "bootout", fmt.Sprintf("gui/%d/%s", uid, agentLabel))
	if unknown == "" {
		if err := u.stopServer(data); err != nil {
			return fmt.Errorf("the server did not stop (%v). Nothing else was removed; stop it with: droidyard stop, then run this again", err)
		}
	}

	if err := u.removeUser(plist); err != nil {
		return err
	}
	if err := u.removeLink(link); err != nil {
		return err
	}
	if err := u.removeAppFolder(app, bin); err != nil {
		return err
	}
	if err := u.removeUser(logFile); err != nil {
		return err
	}
	if err := u.run("pkgutil", "--forget", receiptID); err == nil {
		fmt.Fprintf(u.out, "Forgot installer receipt: %s\n", receiptID)
	}

	if u.all {
		if customAVD != "" {
			if err := u.removeAVDFolder(customAVD, home); err != nil {
				return err
			}
		}
		if err := u.removeUser(data); err != nil {
			return err
		}
	} else if keepSDK == "" {
		if err := u.removeUser(sdkDir); err != nil {
			return err
		}
	}
	fmt.Fprintln(u.out, "Done.")
	return nil
}

// userName is the user whose agent and folders are removed: SUDO_USER, else
// the owner of /dev/console.
func (u *selfUninstall) userName() (string, error) {
	name := u.sudoUser
	if name == "" && u.consoleUser != nil {
		name, _ = u.consoleUser()
	}
	switch {
	case name == "", name == "root", name == "loginwindow", name == "_mbsetupuser":
		return "", errors.New(noUserMsg)
	case strings.ContainsAny(name, "/\\\x00"), name == ".", name == "..":
		return "", fmt.Errorf("bad user name %q", name)
	}
	return name, nil
}

// at puts an installer path under the test prefix. In production it is empty.
func (u *selfUninstall) at(p string) string {
	return u.prefix + p
}

// stopRunning stops the running devices and waits until the server reports
// none running. Stopping is asynchronous on the server, so the data folder is
// not deleted while an emulator still writes to it.
func (u *selfUninstall) stopRunning(root string, running []device) error {
	for _, d := range running {
		if d.State == "stopping" {
			// The server already stops it, and answers a second stop with 409.
			// The wait below sees it through.
			fmt.Fprintf(u.out, "Waiting for %s to stop\n", d.Name)
			continue
		}
		fmt.Fprintf(u.out, "Stopping %s\n", d.Name)
		if err := u.stopDevice(root, d.ID); err != nil {
			return fmt.Errorf("stop %s: %w. Nothing else was removed", d.Name, err)
		}
	}
	for i := 1; ; i++ {
		left, _, err := u.devices(root)
		if err != nil {
			return fmt.Errorf("check the devices: %w. Nothing else was removed", err)
		}
		if len(left) == 0 {
			return nil
		}
		if i >= stopChecks {
			return fmt.Errorf("the devices did not stop (%s). Nothing else was removed", deviceNames(left))
		}
		u.pause()
	}
}

// removeLink deletes the command-line link, but only when it points at the
// app. A link to another file stays.
func (u *selfUninstall) removeLink(link string) error {
	fi, err := os.Lstat(link)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return nil
	}
	target, err := os.Readlink(link)
	if err != nil || target != appBinary {
		return nil
	}
	return u.remove(link)
}

// removeAppFolder deletes everything in the app folder except the binary, then
// the binary, then the folder itself. The binary goes last.
func (u *selfUninstall) removeAppFolder(app, bin string) error {
	entries, err := os.ReadDir(app)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		p := filepath.Join(app, e.Name())
		if p == bin {
			continue
		}
		if err := u.remove(p); err != nil {
			return err
		}
	}
	if err := u.remove(bin); err != nil {
		return err
	}
	if err := os.Remove(app); err == nil {
		fmt.Fprintf(u.out, "Removed: %s\n", app)
	}
	return nil
}

// removeAVDFolder deletes the virtual devices in a custom AVD folder after
// checking the folder again. Only its *.ini and *.avd entries are deleted, as
// the user. A symlink entry is skipped and its target is not touched. The folder
// itself is removed only when nothing else is left in it, so a folder that
// holds other files is kept.
func (u *selfUninstall) removeAVDFolder(dir, home string) error {
	if why := avdFolderProblem(dir, home); why != "" {
		return fmt.Errorf("refusing to delete AVD folder %s: %s", dir, why)
	}
	if viaSymlink(dir) {
		return fmt.Errorf("refusing to delete AVD folder %s: it is a symlink or sits behind one", dir)
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// The names come from ReadDir, so each one is a direct child of dir.
	for _, e := range entries {
		n := e.Name()
		if !strings.HasSuffix(n, ".ini") && !strings.HasSuffix(n, ".avd") {
			continue
		}
		p := filepath.Join(dir, n)
		fi, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			fmt.Fprintf(u.out, "Skipped symlink, its target is not touched: %s\n", p)
			continue
		}
		if err := u.removeUser(p); err != nil {
			return err
		}
	}
	left, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(left) > 0 {
		fmt.Fprintf(u.out, "Kept %s: it holds other files\n", dir)
		return nil
	}
	return u.removeUser(dir)
}

// remove deletes target and everything in it, but only under the test prefix
// (when one is set), so a wrong path cannot reach the rest of the disk.
func (u *selfUninstall) remove(target string) error {
	clean := filepath.Clean(target)
	if clean == "/" {
		return errors.New("refusing to remove /")
	}
	if u.prefix != "" && (!within(u.prefix, clean) || clean == filepath.Clean(u.prefix)) {
		return fmt.Errorf("refusing to remove %s: it is outside %s", target, u.prefix)
	}
	return u.delete(clean)
}

// removeUser deletes target as the user, through removeAsUser, never as root.
// Root follows symlinks in a path it removes itself, so anything under the
// user's home, and the custom AVD folder, is removed by the user's own rm.
func (u *selfUninstall) removeUser(target string) error {
	clean := filepath.Clean(target)
	if !filepath.IsAbs(clean) || clean == "/" {
		return fmt.Errorf("refusing to remove %s as the user: it must be an absolute path other than /", target)
	}
	if !pathExists(clean) {
		return nil
	}
	if u.removeAsUser == nil {
		return fmt.Errorf("refusing to remove %s: there is no way to remove it as the user", clean)
	}
	if err := u.removeAsUser(clean); err != nil {
		return fmt.Errorf("remove %s as the user: %w", clean, err)
	}
	fmt.Fprintf(u.out, "Removed: %s\n", clean)
	return nil
}

func (u *selfUninstall) delete(target string) error {
	if !pathExists(target) {
		return nil
	}
	if err := os.RemoveAll(target); err != nil {
		return err
	}
	fmt.Fprintf(u.out, "Removed: %s\n", target)
	return nil
}

// avdFolderProblem says why a custom AVD folder must be left alone. It returns
// "" when the folder may be deleted, and also when it does not exist, since
// there is then nothing to delete. The folder must be an absolute path that is
// not the root, not the home folder and not a folder above home. It must be
// empty or hold *.ini or *.avd entries, as a virtual devices folder does.
func avdFolderProblem(dir, home string) string {
	if !filepath.IsAbs(dir) {
		return "the path is not absolute"
	}
	clean := filepath.Clean(dir)
	if clean == "/" {
		return "it is the root folder"
	}
	if home != "" {
		h := filepath.Clean(home)
		if clean == h || strings.HasPrefix(h, clean+"/") {
			return "it is the home folder or holds it"
		}
	}
	entries, err := os.ReadDir(clean)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		return fmt.Sprintf("it cannot be read: %v", err)
	}
	if len(entries) == 0 {
		return ""
	}
	for _, e := range entries {
		if n := e.Name(); strings.HasSuffix(n, ".ini") || strings.HasSuffix(n, ".avd") {
			return ""
		}
	}
	return "it holds no .ini or .avd entries, so it does not look like an AVD folder"
}

// savedFolders reads the SDK and AVD folders that the server saved in the data
// folder's state.json. Both are "" when none is saved or the file is missing.
func savedFolders(data string) (sdk, avd string, err error) {
	raw, err := os.ReadFile(filepath.Join(data, "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	var st struct {
		Config struct {
			SDKPath string `json:"sdkPath"`
			AVDPath string `json:"avdPath"`
		} `json:"config"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return "", "", err
	}
	return st.Config.SDKPath, st.Config.AVDPath, nil
}

// within reports whether target is base or a path under it.
func within(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../") && !filepath.IsAbs(rel)
}

func pathExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func deviceNames(devs []device) string {
	names := make([]string, 0, len(devs))
	for _, d := range devs {
		names = append(names, d.Name)
	}
	return strings.Join(names, ", ")
}

// uninstallDevices returns the devices that are running, starting or stopping.
// reachable is false when no server answers at root's saved address.
func (e *env) uninstallDevices(root string) ([]device, bool, error) {
	c, err := e.clientAt(root)
	if err != nil {
		return nil, false, err
	}
	if _, ok := c.info(); !ok {
		return nil, false, nil
	}
	var reply struct {
		Devices []device `json:"devices"`
	}
	if _, err := c.do(http.MethodGet, "/api/devices", nil, &reply); err != nil {
		return nil, true, err
	}
	var running []device
	for _, d := range reply.Devices {
		switch d.State {
		case "running", "starting", "stopping":
			running = append(running, d)
		}
	}
	return running, true, nil
}

func (e *env) uninstallStopDevice(root, id string) error {
	c, err := e.clientAt(root)
	if err != nil {
		return err
	}
	_, err = c.do(http.MethodPost, "/api/device/stop", map[string]string{"id": id}, nil)
	return err
}

func (e *env) uninstallStopServer(root string) error {
	c, err := e.clientAt(root)
	if err != nil {
		return err
	}
	_, err = stopServer(c)
	return err
}

// consoleOwner is the name of the user who owns /dev/console.
func consoleOwner() (string, error) {
	out, err := exec.Command("stat", "-f%Su", "/dev/console").Output()
	return strings.TrimSpace(string(out)), err
}

// lookupMacUser returns the user's id and home folder. Directory services
// hold the home folder, so dscl is asked, as the uninstall script does.
func lookupMacUser(name string) (int, string, error) {
	out, err := exec.Command("id", "-u", name).Output()
	if err != nil {
		return 0, "", fmt.Errorf("no such user %s", name)
	}
	uid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0, "", err
	}
	home := "/Users/" + name
	if out, err := exec.Command("dscl", ".", "-read", "/Users/"+name, "NFSHomeDirectory").Output(); err == nil {
		if h := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(out)), "NFSHomeDirectory:")); h != "" {
			home = h
		}
	}
	return uid, home, nil
}

// lookupMacGroup returns the primary group id of a user, from directory services.
func lookupMacGroup(name string) (int, error) {
	account, err := user.Lookup(name)
	if err != nil {
		return 0, fmt.Errorf("find the group of user %s: %w", name, err)
	}
	gid, err := strconv.Atoi(account.Gid)
	if err != nil {
		return 0, fmt.Errorf("find the group of user %s: bad group id %q", name, account.Gid)
	}
	return gid, nil
}

// userRemover returns a remover that runs /bin/rm -rf as the user uid:gid. The
// user's own rights then limit what can be deleted, and rm does not follow
// symlinks inside the path, so a link is removed and its target is kept.
func userRemover(uid, gid int) func(path string) error {
	return func(path string) error {
		cmd := exec.Command("/bin/rm", "-rf", "--", path)
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{
			Uid: uint32(uid),
			Gid: uint32(gid),
			// Only root may change supplementary groups. A caller that is not
			// root already has just its own, so there is nothing to drop.
			NoSetGroups: os.Geteuid() != 0,
		}}
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
}

// viaSymlink reports whether dir is a symlink, or a path that goes through one.
// Such a folder may point at something root must not delete, so it is left alone.
func viaSymlink(dir string) bool {
	resolved, err := filepath.EvalSymlinks(dir)
	return err != nil || resolved != filepath.Clean(dir)
}

// runQuiet runs a command and discards its output.
func runQuiet(name string, args ...string) error {
	return exec.Command(name, args...).Run()
}
