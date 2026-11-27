package main

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"droidyard/internal/auth"
)

// The token and tls commands. When the server runs they ask it (the control key
// in the data folder proves this is a local program of the same user), so the
// server's own rules apply. When it does not run, token generate, revoke and
// status work on auth.json in the data folder directly.

const networkAccessOnMsg = "Network access is on. Set the listen address to 127.0.0.1:9001, save, and restart the server before removing the token."

// exposedListen reports whether a saved listen address accepts network clients.
func exposedListen(listen string) bool {
	if listen == "" {
		return false
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return true
	}
	return !isLoopback(host)
}

// rootAndClient parses -root and the global flags of a token or tls command
// and returns the positional arguments, the data folder and a client for it.
func (e *env) rootAndClient(name string, args []string) ([]string, string, *client, error) {
	fs := e.flags(name)
	root := fs.String("root", defaultRoot(), "data folder")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return nil, "", nil, err
	}
	if *root == "" {
		return nil, "", nil, errors.New("no data folder: pass -root")
	}
	c, err := e.clientFor(fs, serveOpts{root: *root})
	if err != nil {
		return nil, "", nil, err
	}
	return pos, *root, c, nil
}

func cmdToken(e *env, args []string) error {
	pos, root, c, err := e.rootAndClient("token", args)
	if err != nil {
		return err
	}
	if len(pos) > 0 && pos[0] == "agent" {
		return e.tokenAgent(c, pos[1:])
	}
	if len(pos) != 1 {
		return usageError{"usage: droidyard token generate|revoke|status|agent"}
	}
	switch pos[0] {
	case "generate":
		return e.tokenGenerate(c, root)
	case "revoke":
		return e.tokenRevoke(c, root)
	case "status":
		return e.tokenStatus(c, root)
	}
	return usageError{fmt.Sprintf("unknown token command %q (use generate, revoke, status or agent)", pos[0])}
}

func (e *env) tokenGenerate(c *client, root string) error {
	var token string
	if _, running := c.info(); running {
		var reply struct {
			Token string `json:"token"`
		}
		if _, err := c.do(http.MethodPost, "/api/auth/token", nil, &reply); err != nil {
			return err
		}
		token = reply.Token
	} else {
		if err := os.MkdirAll(root, 0o700); err != nil {
			return fmt.Errorf("create %s: %w", root, err)
		}
		t, err := auth.NewToken()
		if err != nil {
			return err
		}
		if err := auth.Save(root, auth.Hash(t)); err != nil {
			return fmt.Errorf("save the token: %w", err)
		}
		token = t
	}
	if e.jsonOut {
		return e.emitJSON(map[string]string{"token": token})
	}
	fmt.Fprintf(e.out, "New dashboard access token. It is shown once and cannot be shown again:\n\n  %s\n\n", token)
	fmt.Fprintln(e.out, "Store it safely. Any earlier token and every signed-in browser stop working.")
	return nil
}

func (e *env) tokenRevoke(c *client, root string) error {
	if _, running := c.info(); running {
		if _, err := c.do(http.MethodPost, "/api/auth/revoke", nil, nil); err != nil {
			return err
		}
	} else {
		if exposedListen(readSavedConfig(root).Listen) {
			return errors.New(networkAccessOnMsg)
		}
		if err := auth.Remove(root); err != nil {
			return fmt.Errorf("remove the token: %w", err)
		}
	}
	if e.jsonOut {
		return e.emitJSON(map[string]bool{"enabled": false})
	}
	fmt.Fprintln(e.out, "Access token removed. The dashboard no longer asks for a login.")
	return nil
}

func (e *env) tokenStatus(c *client, root string) error {
	hash, err := auth.Load(root)
	damaged := err != nil
	enabled := damaged || hash != ""
	exposed := exposedListen(readSavedConfig(root).Listen)
	if e.jsonOut {
		return e.emitJSON(map[string]bool{"enabled": enabled, "damaged": damaged, "exposed": exposed})
	}
	switch {
	case damaged:
		fmt.Fprintln(e.out, "Access token: damaged. The dashboard is locked. Run: droidyard token generate")
	case enabled:
		fmt.Fprintln(e.out, "Access token: set")
	default:
		fmt.Fprintln(e.out, "Access token: not set. The dashboard needs no login.")
	}
	if exposed {
		fmt.Fprintln(e.out, "Network access: on (saved listen address)")
	}
	return nil
}

func cmdTLS(e *env, args []string) error {
	pos, root, c, err := e.rootAndClient("tls", args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageError{"usage: droidyard tls status|self-signed"}
	}
	switch pos[0] {
	case "status":
		return e.tlsStatus(c, root)
	case "self-signed":
		return e.tlsSelfSigned(c)
	}
	return usageError{fmt.Sprintf("unknown tls command %q (use status or self-signed)", pos[0])}
}

// tlsReply is the reply of GET /api/tls and POST /api/tls/self-signed.
type tlsReply struct {
	Active          bool `json:"active"`
	Enabled         bool `json:"enabled"`
	Managed         bool `json:"managed"`
	RestartRequired bool `json:"restartRequired"`
	Cert            *struct {
		Subject    string    `json:"subject"`
		NotAfter   time.Time `json:"notAfter"`
		SANs       []string  `json:"sans"`
		SelfSigned bool      `json:"selfSigned"`
	} `json:"cert"`
}

func (e *env) printTLS(t tlsReply) {
	switch {
	case t.Active && t.RestartRequired:
		fmt.Fprintln(e.out, "HTTPS: on, serving the previous certificate. Run: droidyard restart")
	case t.Active:
		fmt.Fprintln(e.out, "HTTPS: on")
	case t.Enabled:
		fmt.Fprintln(e.out, "HTTPS: saved as on, not active yet. Run: droidyard restart")
	default:
		fmt.Fprintln(e.out, "HTTPS: off")
	}
	if t.Managed {
		fmt.Fprintln(e.out, "Certificate: managed self-signed")
	} else {
		fmt.Fprintln(e.out, "Certificate: your own files")
	}
	if t.Cert != nil {
		fmt.Fprintf(e.out, "  Subject: %s\n  Expires: %s\n  Names:   %s\n", t.Cert.Subject, t.Cert.NotAfter.Format("2006-01-02"), strings.Join(t.Cert.SANs, ", "))
	}
}

func (e *env) tlsStatus(c *client, root string) error {
	if _, running := c.info(); !running {
		saved := readSavedConfig(root)
		if e.jsonOut {
			return e.emitJSON(map[string]any{"active": false, "enabled": saved.TLSEnabled, "managed": saved.TLSCertPath == ""})
		}
		fmt.Fprintf(e.out, "DroidYard is not running. Saved setting: HTTPS %s\n", map[bool]string{true: "on", false: "off"}[saved.TLSEnabled])
		return nil
	}
	var reply tlsReply
	raw, err := c.do(http.MethodGet, "/api/tls", nil, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	e.printTLS(reply)
	return nil
}

func (e *env) tlsSelfSigned(c *client) error {
	if _, running := c.info(); !running {
		return errors.New("the server is not running: start it first (droidyard start)")
	}
	var reply tlsReply
	raw, err := c.do(http.MethodPost, "/api/tls/self-signed", nil, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	fmt.Fprintln(e.out, "Created a self-signed certificate and turned HTTPS on.")
	e.printTLS(reply)
	if !reply.Active || reply.RestartRequired {
		fmt.Fprintln(e.out, "It applies after a restart: droidyard restart")
	}
	return nil
}
