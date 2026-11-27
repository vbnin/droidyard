package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// pollInterval is how often install progress is read. Tests shorten it.
var pollInterval = time.Second

// The JSON shapes the CLI reads: a subset of docs/dev/api-contract.md.

type device struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Image   string `json:"image"`
	Profile string `json:"profile"`
	RAMMB   int    `json:"ramMB"`
	DiskGB  int    `json:"diskGB"`
	Port    int    `json:"port"`
	Window  bool   `json:"window"`
	State   string `json:"state"`
	Error   string `json:"error"`
}

type image struct {
	ID             string `json:"id"`
	APILevel       int    `json:"apiLevel"`
	AndroidVersion string `json:"androidVersion"`
	Variant        string `json:"variant"`
	ABI            string `json:"abi"`
	SizeMB         int64  `json:"sizeMB"`
	Installed      bool   `json:"installed"`
}

type profile struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Density int    `json:"density"`
}

type task struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Label   string `json:"label"`
	State   string `json:"state"` // running, done, error or cancelled
	Percent int    `json:"percent"`
	Error   string `json:"error"`
}

type pkgStatus struct {
	Installed bool   `json:"installed"`
	Version   string `json:"version"`
}

func cmdPrereq(e *env, args []string) error {
	pos, err := parseArgs(e.flags("prereq"), args)
	if err != nil {
		return err
	}
	c, err := e.client()
	if err != nil {
		return err
	}
	switch {
	case len(pos) == 0:
		return e.showPrereq(c)
	case len(pos) == 1 && pos[0] == "install":
		return e.installPrereq(c)
	default:
		return usageError{"usage: droidyard prereq [install]"}
	}
}

func (e *env) showPrereq(c *client) error {
	var p struct {
		SDKRoot       string    `json:"sdkRoot"`
		Emulator      pkgStatus `json:"emulator"`
		PlatformTools pkgStatus `json:"platformTools"`
		FreeGB        int       `json:"freeGB"`
	}
	raw, err := c.do(http.MethodGet, "/api/prereq", nil, &p)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	e.table(nil, [][]string{
		{"SDK root", p.SDKRoot},
		{"emulator", pkgText(p.Emulator)},
		{"platform-tools", pkgText(p.PlatformTools)},
		{"free disk", fmt.Sprintf("%d GB", p.FreeGB)},
	})
	return nil
}

func pkgText(p pkgStatus) string {
	switch {
	case !p.Installed:
		return "not installed"
	case p.Version == "":
		return "installed"
	default:
		return "installed " + p.Version
	}
}

func (e *env) installPrereq(c *client) error {
	var reply struct {
		Tasks []task `json:"tasks"`
	}
	if _, err := c.do(http.MethodPost, "/api/prereq/install", map[string]any{}, &reply); err != nil {
		return err
	}
	ids := make([]string, 0, len(reply.Tasks))
	for _, t := range reply.Tasks {
		ids = append(ids, t.ID)
	}
	if len(ids) == 0 {
		if e.jsonOut {
			return e.emitJSON(map[string][]task{"tasks": {}})
		}
		fmt.Fprintln(e.out, "Nothing to install: the emulator and platform-tools are already present.")
		return nil
	}
	finals, err := e.waitForTasks(c, ids)
	if e.jsonOut {
		if jerr := e.emitJSON(map[string][]task{"tasks": finals}); jerr != nil {
			return jerr
		}
	}
	return err
}

func cmdImages(e *env, args []string) error {
	pos, err := parseArgs(e.flags("images"), args)
	if err != nil {
		return err
	}
	c, err := e.client()
	if err != nil {
		return err
	}
	switch {
	case len(pos) == 0 || (len(pos) == 1 && pos[0] == "list"):
		return e.listImages(c)
	case len(pos) == 2 && pos[0] == "install":
		return e.installImage(c, pos[1])
	default:
		return usageError{"usage: droidyard images [install <image-id>]"}
	}
}

func (e *env) listImages(c *client) error {
	var reply struct {
		Images  []image `json:"images"`
		Warning string  `json:"warning"`
	}
	raw, err := c.do(http.MethodGet, "/api/images", nil, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	rows := make([][]string, 0, len(reply.Images))
	for _, img := range reply.Images {
		rows = append(rows, []string{
			img.ID,
			strconv.Itoa(img.APILevel),
			img.AndroidVersion,
			img.ABI,
			fmt.Sprintf("%d MB", img.SizeMB),
			yesNo(img.Installed),
		})
	}
	e.table([]string{"ID", "API", "ANDROID", "ABI", "SIZE", "INSTALLED"}, rows)
	if reply.Warning != "" {
		fmt.Fprintln(e.out, "\nNote: "+reply.Warning)
	}
	return nil
}

func (e *env) installImage(c *client, id string) error {
	var t task
	if _, err := c.do(http.MethodPost, "/api/images/install", map[string]string{"id": id}, &t); err != nil {
		return err
	}
	if t.ID == "" {
		return errors.New("unexpected reply from server: no task id")
	}
	finals, err := e.waitForTasks(c, []string{t.ID})
	if e.jsonOut && len(finals) == 1 {
		if jerr := e.emitJSON(finals[0]); jerr != nil {
			return jerr
		}
	}
	return err
}

// waitForTasks polls GET /api/tasks until every task in ids has ended. In
// human mode it prints each progress change. It returns the last state of
// each task. Ctrl-C stops this command only; the server keeps working.
func (e *env) waitForTasks(c *client, ids []string) ([]task, error) {
	if !e.jsonOut {
		fmt.Fprintln(e.out, "Working on the server. Ctrl-C stops this command only; the server keeps going.")
	}
	shown := make(map[string]string, len(ids))
	for {
		var reply struct {
			Tasks []task `json:"tasks"`
		}
		if _, err := c.do(http.MethodGet, "/api/tasks", nil, &reply); err != nil {
			return nil, err
		}
		byID := make(map[string]task, len(reply.Tasks))
		for _, t := range reply.Tasks {
			byID[t.ID] = t
		}
		finals := make([]task, 0, len(ids))
		busy := false
		for _, id := range ids {
			t, ok := byID[id]
			if !ok {
				return finals, fmt.Errorf("task %s is no longer listed by the server", id)
			}
			finals = append(finals, t)
			if taskEnded(t) {
				continue
			}
			busy = true
			if now := fmt.Sprintf("%s %d", t.Label, t.Percent); now != shown[id] && !e.jsonOut {
				fmt.Fprintf(e.out, "  %s: %d%%\n", t.Label, t.Percent)
				shown[id] = now
			}
		}
		if !busy {
			return finals, e.reportTasks(finals)
		}
		time.Sleep(pollInterval)
	}
}

func taskEnded(t task) bool {
	switch t.State {
	case "done", "error", "cancelled":
		return true
	}
	return false
}

// reportTasks prints the outcome of finished tasks and returns the first failure.
func (e *env) reportTasks(finals []task) error {
	var first error
	for _, t := range finals {
		switch t.State {
		case "done":
			if !e.jsonOut {
				fmt.Fprintf(e.out, "Done: %s\n", t.Label)
			}
		case "cancelled":
			if first == nil {
				first = fmt.Errorf("%s was cancelled", t.Label)
			}
		case "error":
			if first == nil {
				if t.Error != "" {
					first = fmt.Errorf("%s failed: %s", t.Label, t.Error)
				} else {
					first = fmt.Errorf("%s failed", t.Label)
				}
			}
		}
	}
	return first
}

func cmdProfiles(e *env, args []string) error {
	if err := e.parseNone("profiles", args); err != nil {
		return err
	}
	c, err := e.client()
	if err != nil {
		return err
	}
	var reply struct {
		Profiles []profile `json:"profiles"`
	}
	raw, err := c.do(http.MethodGet, "/api/profiles", nil, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	rows := make([][]string, 0, len(reply.Profiles))
	for _, p := range reply.Profiles {
		rows = append(rows, []string{p.ID, p.Name, strconv.Itoa(p.Width), strconv.Itoa(p.Height), strconv.Itoa(p.Density)})
	}
	e.table([]string{"ID", "NAME", "WIDTH", "HEIGHT", "DENSITY"}, rows)
	return nil
}

func cmdCreate(e *env, args []string) error {
	fs := e.flags("create")
	imageRef := fs.String("image", "", "image id, or an installed API level such as 35")
	profileID := fs.String("profile", "pixel_6", "hardware profile id")
	ram := fs.Int("ram", 2048, "RAM in MB")
	disk := fs.Int("disk", 6, "disk size in GB")
	autoEnroll := fs.String("auto-enroll", "", "enrollment profile (id or Server Name) to run at the first boot; needs a Google Play image")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if err := expectArgs(pos, 1, "create needs one device name"); err != nil {
		return err
	}
	if *imageRef == "" {
		return usageError{"create needs --image: an image id, or an installed API level such as 35"}
	}
	c, err := e.client()
	if err != nil {
		return err
	}
	imageID, note, err := resolveImage(c, *imageRef)
	if err != nil {
		return err
	}
	if note != "" && !e.jsonOut {
		fmt.Fprintln(e.out, note)
	}
	body := map[string]any{
		"name":    pos[0],
		"image":   imageID,
		"profile": *profileID,
		"ramMB":   *ram,
		"diskGB":  *disk,
	}
	if *autoEnroll != "" {
		body["autoEnroll"] = *autoEnroll
	}
	var d device
	raw, err := c.do(http.MethodPost, "/api/device/create", body, &d)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	fmt.Fprintf(e.out, "Created %s (%s). Start it with: droidyard run %s\n", pos[0], d.ID, pos[0])
	return nil
}

// resolveImage turns --image into an image id. A bare API level such as 35
// must match one installed image. When that level has a Google Play image and
// a Google APIs image installed, the Google Play one is chosen, and note says
// which one. A full image id is returned as it is.
func resolveImage(c *client, ref string) (id, note string, err error) {
	if !isAllDigits(ref) {
		return ref, "", nil
	}
	level, err := strconv.Atoi(ref)
	if err != nil {
		return "", "", usageError{fmt.Sprintf("--image %q is not an API level", ref)}
	}
	var reply struct {
		Images []image `json:"images"`
	}
	if _, err := c.do(http.MethodGet, "/api/images", nil, &reply); err != nil {
		return "", "", err
	}
	var installed, missing []image
	for _, img := range reply.Images {
		if img.APILevel != level {
			continue
		}
		if img.Installed {
			installed = append(installed, img)
		} else {
			missing = append(missing, img)
		}
	}
	switch {
	case len(installed) == 1:
		return installed[0].ID, "", nil
	case len(installed) > 1:
		if play, ok := onlyVariant(installed, "google_apis_playstore"); ok {
			if _, ok := onlyVariant(installed, "google_apis"); ok {
				return play.ID, fmt.Sprintf("API level %d has a Google Play and a Google APIs image installed; using %s. Pass the full image id to use the other one.", level, play.ID), nil
			}
		}
		ids := make([]string, 0, len(installed))
		for _, img := range installed {
			ids = append(ids, img.ID)
		}
		return "", "", fmt.Errorf("API level %d has %d installed images (%s); pass the full image id to --image", level, len(installed), strings.Join(ids, ", "))
	case len(missing) > 0:
		return "", "", fmt.Errorf("no installed image for API level %d. Install one with: droidyard images install %s", level, missing[0].ID)
	default:
		return "", "", fmt.Errorf("no image for API level %d (see: droidyard images)", level)
	}
}

// onlyVariant returns the one image of the given variant, and false when there
// are none or more than one.
func onlyVariant(imgs []image, variant string) (image, bool) {
	var found []image
	for _, img := range imgs {
		if img.Variant == variant {
			found = append(found, img)
		}
	}
	if len(found) != 1 {
		return image{}, false
	}
	return found[0], true
}

func cmdList(e *env, args []string) error {
	if err := e.parseNone("list", args); err != nil {
		return err
	}
	c, err := e.client()
	if err != nil {
		return err
	}
	var reply struct {
		Devices []device `json:"devices"`
	}
	raw, err := c.do(http.MethodGet, "/api/devices", nil, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	if len(reply.Devices) == 0 {
		fmt.Fprintln(e.out, "No devices. Create one with: droidyard create <name> --image 35")
		return nil
	}
	rows := make([][]string, 0, len(reply.Devices))
	for _, d := range reply.Devices {
		port := "-"
		if d.Port != 0 {
			port = strconv.Itoa(d.Port)
		}
		rows = append(rows, []string{
			d.Name, d.ID, d.State, modeText(d.Window), port, d.Profile,
			fmt.Sprintf("%d MB", d.RAMMB), fmt.Sprintf("%d GB", d.DiskGB), d.Image,
		})
	}
	e.table([]string{"NAME", "ID", "STATE", "MODE", "PORT", "PROFILE", "RAM", "DISK", "IMAGE"}, rows)
	for _, d := range reply.Devices {
		if d.Error != "" {
			fmt.Fprintf(e.out, "\n%s: %s\n", d.Name, d.Error)
		}
	}
	return nil
}

func cmdRun(e *env, args []string) error {
	fs := e.flags("run")
	// --window is the default now. It stays accepted so old scripts keep working.
	fs.Bool("window", false, "show the emulator window (the default; kept for old scripts)")
	headless := fs.Bool("headless", false, "start without an emulator window")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if given["window"] && *headless {
		return usageError{"--window and --headless cannot be used together"}
	}
	if err := expectArgs(pos, 1, "run needs one device name or id"); err != nil {
		return err
	}
	return e.deviceAction("run", pos[0], !*headless)
}

// modeText names the mode of a device for the MODE column.
func modeText(window bool) string {
	if window {
		return "window"
	}
	return "headless"
}

// deviceAction runs POST /api/device/<action> on the device named or identified
// by ref. run and restart send the window choice; stop ignores it.
func (e *env) deviceAction(action, ref string, window bool) error {
	c, err := e.client()
	if err != nil {
		return err
	}
	d, err := resolveDevice(c, ref)
	if err != nil {
		return err
	}
	body := map[string]any{"id": d.ID}
	if action == "run" || action == "restart" {
		body["window"] = window
	}
	if _, err := c.do(http.MethodPost, "/api/device/"+action, body, nil); err != nil {
		return err
	}
	return e.reportAction(action, d, window)
}

func cmdDelete(e *env, args []string) error {
	fs := e.flags("delete")
	yes := fs.Bool("yes", false, "delete without asking")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if err := expectArgs(pos, 1, "delete needs one device name or id"); err != nil {
		return err
	}
	if e.jsonOut && !*yes {
		return usageError{"--json needs --yes: the confirmation prompt would mix into the output"}
	}
	c, err := e.client()
	if err != nil {
		return err
	}
	d, err := resolveDevice(c, pos[0])
	if err != nil {
		return err
	}
	if !*yes && !e.confirm(d) {
		return &codeError{code: 1, msg: "not deleted"}
	}
	if _, err := c.do(http.MethodPost, "/api/device/delete", map[string]string{"id": d.ID}, nil); err != nil {
		return err
	}
	return e.reportAction("delete", d, false)
}

// confirm asks the user to type y. Without input it answers no.
func (e *env) confirm(d device) bool {
	fmt.Fprintf(e.out, "Delete %s (%s)? Type y to confirm: ", d.Name, d.ID)
	if e.in == nil {
		return false
	}
	line, _ := bufio.NewReader(e.in).ReadString('\n')
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}

func (e *env) reportAction(action string, d device, window bool) error {
	if e.jsonOut {
		out := map[string]any{"action": action, "id": d.ID, "name": d.Name}
		if action == "run" || action == "restart" {
			out["window"] = window
		}
		return e.emitJSON(out)
	}
	switch action {
	case "run":
		where := "headless mode"
		if window {
			where = "a window"
		}
		fmt.Fprintf(e.out, "Starting %s (%s) in %s. Check progress with: droidyard list\n", d.Name, d.ID, where)
	case "restart":
		fmt.Fprintf(e.out, "Restarting %s (%s) in %s mode. Check progress with: droidyard list\n", d.Name, d.ID, modeText(window))
	case "stop":
		fmt.Fprintf(e.out, "Stopping %s (%s)\n", d.Name, d.ID)
	case "delete":
		fmt.Fprintf(e.out, "Deleted %s (%s)\n", d.Name, d.ID)
	}
	return nil
}

// resolveDevice finds the one device whose id equals ref or whose name equals
// ref without regard to case.
func resolveDevice(c *client, ref string) (device, error) {
	var reply struct {
		Devices []device `json:"devices"`
	}
	if _, err := c.do(http.MethodGet, "/api/devices", nil, &reply); err != nil {
		return device{}, err
	}
	var matches []device
	for _, d := range reply.Devices {
		if d.ID == ref || strings.EqualFold(d.Name, ref) {
			matches = append(matches, d)
		}
	}
	switch len(matches) {
	case 0:
		return device{}, fmt.Errorf("no device named or with id %q (see: droidyard list)", ref)
	case 1:
		return matches[0], nil
	default:
		return device{}, fmt.Errorf("%q matches %d devices; use the device id", ref, len(matches))
	}
}

func cmdTasks(e *env, args []string) error {
	if err := e.parseNone("tasks", args); err != nil {
		return err
	}
	c, err := e.client()
	if err != nil {
		return err
	}
	var reply struct {
		Tasks []task `json:"tasks"`
	}
	raw, err := c.do(http.MethodGet, "/api/tasks", nil, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	if len(reply.Tasks) == 0 {
		fmt.Fprintln(e.out, "No tasks.")
		return nil
	}
	rows := make([][]string, 0, len(reply.Tasks))
	for _, t := range reply.Tasks {
		rows = append(rows, []string{t.ID, t.Kind, t.State, fmt.Sprintf("%d%%", t.Percent), t.Label, t.Error})
	}
	e.table([]string{"ID", "KIND", "STATE", "PERCENT", "LABEL", "ERROR"}, rows)
	return nil
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func isAllDigits(s string) bool {
	return s != "" && strings.TrimLeft(s, "0123456789") == ""
}
