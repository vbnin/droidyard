package main

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// The enrollment commands manage the BYOD enrollment profiles and start the
// enrollment of a Google Play device. The server keeps the tokens. No answer
// shows a token, and a token comes in on stdin or in DROIDYARD_ENROLL_TOKEN,
// never as an argument, so it stays out of shell history and the process list.

const (
	enrollProfileUsage = "usage: droidyard enroll-profile list | add <name> | delete <name|id> [--yes]"
	enrollUsage        = "usage: droidyard enroll <name|id> --profile <name|id>"
	// enrollTokenEnv names the environment variable that holds a token or link.
	enrollTokenEnv = "DROIDYARD_ENROLL_TOKEN"
	// maxEnrollTokenBytes caps what is read from stdin. A token or a link is far shorter.
	maxEnrollTokenBytes = 4096
	// signInNeededText is part of the server's error when the tenant needs a
	// Google account sign-in that the run cannot finish. It exits with code 2.
	signInNeededText = "needs a managed Google account sign-in"
)

// enrollProfile is one entry of GET /api/enroll-profiles. It never has a token.
type enrollProfile struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt string `json:"createdAt"`
}

// enrollTask is the task that POST /api/device/enroll returns, and the same
// task as GET /api/tasks lists it. Step is the text the enrollment shows while
// it runs.
type enrollTask struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	State string `json:"state"`
	Step  string `json:"step"`
	Error string `json:"error"`
}

// cmdEnrollProfile runs droidyard enroll-profile list|add|delete.
func cmdEnrollProfile(e *env, args []string) error {
	if len(args) == 0 {
		return usageError{enrollProfileUsage}
	}
	switch args[0] {
	case "list":
		if err := e.parseNone("enroll-profile list", args[1:]); err != nil {
			return err
		}
		c, err := e.client()
		if err != nil {
			return err
		}
		return e.enrollProfileList(c)
	case "add":
		pos, err := parseArgs(e.flags("enroll-profile add"), args[1:])
		if err != nil {
			return err
		}
		if err := expectArgs(pos, 1, "usage: droidyard enroll-profile add <name>  (the token or link goes on stdin, or in DROIDYARD_ENROLL_TOKEN)"); err != nil {
			return err
		}
		token, err := e.enrollTokenInput()
		if err != nil {
			return err
		}
		c, err := e.client()
		if err != nil {
			return err
		}
		return e.enrollProfileAdd(c, pos[0], token)
	case "delete":
		fs := e.flags("enroll-profile delete")
		yes := fs.Bool("yes", false, "delete without asking")
		pos, err := parseArgs(fs, args[1:])
		if err != nil {
			return err
		}
		if err := expectArgs(pos, 1, "usage: droidyard enroll-profile delete <name|id> [--yes]"); err != nil {
			return err
		}
		if e.jsonOut && !*yes {
			return usageError{"--json needs --yes: the confirmation prompt would mix into the output"}
		}
		c, err := e.client()
		if err != nil {
			return err
		}
		p, err := findEnrollProfile(c, pos[0])
		if err != nil {
			return err
		}
		if !*yes && !e.confirmAnswer(fmt.Sprintf("Delete enrollment profile %s (%s)? Type y to confirm: ", p.Name, p.ID)) {
			return &codeError{code: 1, msg: "not deleted"}
		}
		if _, err := c.do(http.MethodPost, "/api/enroll-profiles/delete", map[string]string{"id": p.ID}, nil); err != nil {
			return err
		}
		if e.jsonOut {
			return e.emitJSON(map[string]any{"action": "delete", "id": p.ID, "name": p.Name})
		}
		fmt.Fprintf(e.out, "Deleted enrollment profile %s.\n", p.Name)
		return nil
	}
	return usageError{fmt.Sprintf("unknown enroll-profile command %q (use list, add or delete)", args[0])}
}

// enrollTokenInput returns the token or link the user gave. DROIDYARD_ENROLL_TOKEN
// wins when it is set and non-blank, and stdin is then never read: a pipe that
// stays open would block the command forever. Without it, stdin is read if it
// is not a terminal, because a terminal cannot show what is typed. Otherwise
// the command returns a usage error. Nothing here echoes the value.
func (e *env) enrollTokenInput() (string, error) {
	if s := strings.TrimSpace(os.Getenv(enrollTokenEnv)); s != "" {
		return s, nil
	}
	if e.in != nil && !isTerminal(e.in) {
		raw, err := io.ReadAll(io.LimitReader(e.in, maxEnrollTokenBytes))
		if err != nil {
			return "", fmt.Errorf("could not read the token from stdin: %w", err)
		}
		if s := strings.TrimSpace(string(raw)); s != "" {
			return s, nil
		}
	}
	return "", usageError{"no token given: pipe the token or link on stdin, or set " + enrollTokenEnv}
}

// isTerminal reports whether r is a terminal, not a pipe or a file.
func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func (e *env) enrollProfileList(c *client) error {
	var reply struct {
		Profiles []enrollProfile `json:"profiles"`
	}
	raw, err := c.do(http.MethodGet, "/api/enroll-profiles", nil, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	if len(reply.Profiles) == 0 {
		fmt.Fprintln(e.out, "No enrollment profiles. Add one with: droidyard enroll-profile add <name>, token on stdin")
		return nil
	}
	rows := make([][]string, 0, len(reply.Profiles))
	for _, p := range reply.Profiles {
		rows = append(rows, []string{p.Name, p.ID, shortTime(p.CreatedAt)})
	}
	e.table([]string{"NAME", "ID", "CREATED"}, rows)
	return nil
}

func (e *env) enrollProfileAdd(c *client, name, token string) error {
	var reply enrollProfile
	raw, err := c.do(http.MethodPost, "/api/enroll-profiles", map[string]string{"name": name, "token": token}, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	if reply.Name == "" {
		reply.Name = name
	}
	fmt.Fprintf(e.out, "Added enrollment profile %s (%s). The token is saved and is not shown again.\n", reply.Name, reply.ID)
	return nil
}

// findEnrollProfile finds the one profile whose id equals ref, or else whose
// name equals ref without regard to case.
func findEnrollProfile(c *client, ref string) (enrollProfile, error) {
	var reply struct {
		Profiles []enrollProfile `json:"profiles"`
	}
	if _, err := c.do(http.MethodGet, "/api/enroll-profiles", nil, &reply); err != nil {
		return enrollProfile{}, err
	}
	for _, p := range reply.Profiles {
		if p.ID == ref {
			return p, nil
		}
	}
	var matches []enrollProfile
	for _, p := range reply.Profiles {
		if strings.EqualFold(p.Name, ref) {
			matches = append(matches, p)
		}
	}
	switch len(matches) {
	case 0:
		return enrollProfile{}, fmt.Errorf("no enrollment profile named or with id %q (see: droidyard enroll-profile list)", ref)
	case 1:
		return matches[0], nil
	default:
		return enrollProfile{}, fmt.Errorf("%q matches %d profiles; use the profile id", ref, len(matches))
	}
}

// confirmAnswer shows prompt and reads one line. Only y or yes counts. Without
// input it answers no.
func (e *env) confirmAnswer(prompt string) bool {
	fmt.Fprint(e.out, prompt)
	if e.in == nil {
		return false
	}
	line, _ := bufio.NewReader(e.in).ReadString('\n')
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}

// cmdEnroll runs droidyard enroll <name|id> --profile <name|id>.
func cmdEnroll(e *env, args []string) error {
	fs := e.flags("enroll")
	profile := fs.String("profile", "", "enrollment profile name or id")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if err := expectArgs(pos, 1, enrollUsage); err != nil {
		return err
	}
	if strings.TrimSpace(*profile) == "" {
		return usageError{"enroll needs --profile <name or id> (see: droidyard enroll-profile list)"}
	}
	c, d, err := e.deviceFor(pos[0])
	if err != nil {
		return err
	}
	var start enrollTask
	if _, err := c.do(http.MethodPost, "/api/device/enroll", map[string]string{"id": d.ID, "profile": *profile}, &start); err != nil {
		return err
	}
	if start.ID == "" {
		return fmt.Errorf("unexpected reply from server: no task in it")
	}
	if !e.jsonOut {
		fmt.Fprintf(e.out, "Enrolling %s with profile %s. Ctrl-C stops this command only; the server keeps going.\n", d.Name, *profile)
	}
	final, err := e.waitEnroll(c, start.ID)
	if err != nil {
		return err
	}
	if e.jsonOut {
		if jerr := e.emitJSON(final); jerr != nil {
			return jerr
		}
	}
	switch final.State {
	case "done":
		if !e.jsonOut {
			fmt.Fprintf(e.out, "Done: %s\n", final.Label)
		}
		return nil
	case "cancelled":
		return fmt.Errorf("%s was cancelled", final.Label)
	case "error":
		if strings.Contains(final.Error, signInNeededText) {
			return &codeError{code: 2, msg: final.Error}
		}
		if final.Error == "" {
			return fmt.Errorf("%s failed", final.Label)
		}
		return fmt.Errorf("%s failed: %s", final.Label, final.Error)
	}
	return nil
}

// waitEnroll polls GET /api/tasks until the task with id ends. In human mode it
// prints each new step once. It returns the task as last seen. Ctrl-C stops
// this command only.
func (e *env) waitEnroll(c *client, id string) (enrollTask, error) {
	if !e.jsonOut {
		fmt.Fprintln(e.out, "Working on the server.")
	}
	last := ""
	for {
		var reply struct {
			Tasks []enrollTask `json:"tasks"`
		}
		if _, err := c.do(http.MethodGet, "/api/tasks", nil, &reply); err != nil {
			return enrollTask{}, err
		}
		var cur *enrollTask
		for i := range reply.Tasks {
			if reply.Tasks[i].ID == id {
				cur = &reply.Tasks[i]
				break
			}
		}
		if cur == nil {
			return enrollTask{}, fmt.Errorf("task %s is no longer listed by the server", id)
		}
		if cur.Step != "" && cur.Step != last && !e.jsonOut {
			fmt.Fprintf(e.out, "  %s\n", cur.Step)
			last = cur.Step
		}
		if taskEnded(task{State: cur.State}) {
			return *cur, nil
		}
		time.Sleep(pollInterval)
	}
}
