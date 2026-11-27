package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"droidyard"
	"droidyard/internal/mcp"
)

// cmdMCP serves the agent API as MCP tools over stdin and stdout, for an AI
// client that starts `droidyard mcp` as a subprocess. Nothing but protocol
// messages may reach stdout; messages for a person go to stderr.
//
// DROIDYARD_TOKEN (required) is an agent token from `droidyard token agent
// create`. DROIDYARD_URL names the server; without it the local server is used,
// reached the way the CLI reaches it. DROIDYARD_INSECURE=1 accepts a
// self-signed certificate at a custom DROIDYARD_URL.
func cmdMCP(e *env, args []string) error {
	if len(args) > 0 {
		return usageError{"mcp takes no arguments (it reads DROIDYARD_TOKEN and DROIDYARD_URL)"}
	}
	token := strings.TrimSpace(os.Getenv("DROIDYARD_TOKEN"))
	if token == "" {
		fmt.Fprintln(e.errOut, "droidyard mcp: DROIDYARD_TOKEN is not set. Make an agent token with: droidyard token agent create <name>, then set DROIDYARD_TOKEN to the token it prints.")
		return &codeError{code: 2}
	}
	client, err := e.mcpClient(token)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := mcp.Serve(ctx, e.in, e.out, client, droidyard.Version); err != nil {
		fmt.Fprintln(e.errOut, "droidyard mcp:", err)
		return &codeError{code: 1}
	}
	return nil
}

// mcpClient returns the client for the agent API. A custom DROIDYARD_URL is
// dialled with the system proxy settings. Without one, the local server is
// reached exactly as the CLI reaches it: its saved address and HTTPS setting,
// and only the certificates the CLI trusts. Verification is never switched off
// for the local server.
func (e *env) mcpClient(token string) (*mcp.Client, error) {
	if raw := strings.TrimSpace(os.Getenv("DROIDYARD_URL")); raw != "" {
		u, err := mcpURL(raw)
		if err != nil {
			return nil, usageError{err.Error()}
		}
		base := u.Scheme + "://" + u.Host
		if u.Scheme == "http" && !isLoopback(u.Hostname()) {
			fmt.Fprintln(e.errOut, "droidyard mcp: warning: DROIDYARD_URL is plain http to another host, so the agent token is sent unencrypted")
		}
		tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
		if u.Scheme == "https" && os.Getenv("DROIDYARD_INSECURE") == "1" {
			tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // asked for, for a custom URL only
		}
		return &mcp.Client{BaseURL: base, Token: token, HTTP: noRedirectClient(tr)}, nil
	}
	c, err := e.clientAt(defaultRoot())
	if err != nil {
		return nil, err
	}
	scheme := "http"
	if strings.HasPrefix(c.base, "https://") {
		scheme = "https"
	}
	tr := c.transport(scheme, &connState{})
	return &mcp.Client{BaseURL: c.base, Token: token, HTTP: noRedirectClient(tr)}, nil
}

// noRedirectClient is an HTTP client that never follows a redirect. The agent
// token is sent on every request, and Go would carry it to a redirect target.
func noRedirectClient(tr *http.Transport) *http.Client {
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// mcpURL checks a DROIDYARD_URL value. It must be an http or https address with
// a host, and nothing but scheme, host and port.
func mcpURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, fmt.Errorf("DROIDYARD_URL %q must be an http:// or https:// address with a host, for example https://mac.example:9443", raw)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("DROIDYARD_URL %q: give only scheme, host and port", raw)
	}
	return u, nil
}
