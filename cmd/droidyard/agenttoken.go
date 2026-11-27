package main

import (
	"fmt"
	"net/http"
	"time"
)

// The token agent commands manage the agent tokens that AI agents send to
// /api/agent/*. The server keeps only hashes, so create is the one place the
// token is ever printed. These commands need the running server.

const agentTokenUsage = "usage: droidyard token agent create <name> | list | revoke <name>"

// agentTokenInfo is one entry of GET /api/agent-tokens.
type agentTokenInfo struct {
	Name      string `json:"name"`
	CreatedAt string `json:"createdAt"`
	LastUsed  string `json:"lastUsed"`
}

// tokenAgent runs droidyard token agent create|list|revoke. args are the
// words after "agent".
func (e *env) tokenAgent(c *client, args []string) error {
	if len(args) == 0 {
		return usageError{agentTokenUsage}
	}
	switch args[0] {
	case "create":
		if len(args) != 2 {
			return usageError{"usage: droidyard token agent create <name>"}
		}
		return e.agentTokenCreate(c, args[1])
	case "list":
		if len(args) != 1 {
			return usageError{"usage: droidyard token agent list"}
		}
		return e.agentTokenList(c)
	case "revoke":
		if len(args) != 2 {
			return usageError{"usage: droidyard token agent revoke <name>"}
		}
		return e.agentTokenRevoke(c, args[1])
	}
	return usageError{fmt.Sprintf("unknown token agent command %q (use create, list or revoke)", args[0])}
}

func (e *env) agentTokenCreate(c *client, name string) error {
	var reply struct {
		Name      string `json:"name"`
		Token     string `json:"token"`
		CreatedAt string `json:"createdAt"`
	}
	raw, err := c.do(http.MethodPost, "/api/agent-tokens", map[string]string{"name": name}, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	if reply.Token == "" {
		return fmt.Errorf("unexpected reply from server: no token in it")
	}
	fmt.Fprintf(e.out, "Agent token %q created:\n\n  %s\n\n", name, reply.Token)
	fmt.Fprintln(e.out, "Keep it safe: it is not shown again.")
	fmt.Fprintf(e.out, "Give it to the agent as: DROIDYARD_TOKEN=%s\n", reply.Token)
	return nil
}

func (e *env) agentTokenList(c *client) error {
	var reply struct {
		Tokens []agentTokenInfo `json:"tokens"`
	}
	raw, err := c.do(http.MethodGet, "/api/agent-tokens", nil, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	if len(reply.Tokens) == 0 {
		fmt.Fprintln(e.out, "No agent tokens. Make one with: droidyard token agent create <name>")
		return nil
	}
	rows := make([][]string, 0, len(reply.Tokens))
	for _, t := range reply.Tokens {
		rows = append(rows, []string{t.Name, shortTime(t.CreatedAt), shortTime(t.LastUsed)})
	}
	e.table([]string{"NAME", "CREATED", "LAST USED"}, rows)
	return nil
}

func (e *env) agentTokenRevoke(c *client, name string) error {
	var reply struct {
		Revoked bool `json:"revoked"`
	}
	raw, err := c.do(http.MethodPost, "/api/agent-tokens/revoke", map[string]string{"name": name}, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	fmt.Fprintf(e.out, "Agent token %q revoked. Devices it leased are not deleted now; they go when their lease runs out.\n", name)
	return nil
}

// shortTime shows an RFC 3339 time in local time, minute precision. An empty
// value (never used) or anything unparsable is shown as "never" or as it is.
func shortTime(s string) string {
	if s == "" {
		return "never"
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return s
	}
	return t.Local().Format("2006-01-02 15:04")
}
