package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const mcpTestToken = "da_CLITESTTOKEN_0123456789abcdefghijk"

func TestMCPWithoutTokenExits2(t *testing.T) {
	for _, tok := range []string{"", "   "} {
		t.Setenv("DROIDYARD_TOKEN", tok)
		var out, errOut bytes.Buffer
		code := run([]string{"mcp"}, &out, &errOut, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"))
		if code != 2 {
			t.Errorf("token %q: exit code = %d, want 2", tok, code)
		}
		if out.Len() != 0 {
			t.Errorf("token %q: stdout = %q, want nothing", tok, out.String())
		}
		if !strings.Contains(errOut.String(), "DROIDYARD_TOKEN") {
			t.Errorf("token %q: stderr = %q, want a message about DROIDYARD_TOKEN", tok, errOut.String())
		}
	}
}

func TestMCPRejectsArguments(t *testing.T) {
	t.Setenv("DROIDYARD_TOKEN", mcpTestToken)
	var out, errOut bytes.Buffer
	if code := run([]string{"mcp", "extra"}, &out, &errOut, strings.NewReader("")); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if out.Len() != 0 {
		t.Fatalf("stdout = %q, want nothing", out.String())
	}
}

func TestUsageListsMCP(t *testing.T) {
	found := false
	for _, line := range strings.Split(usageText, "\n") {
		if strings.HasPrefix(line, "  mcp ") && strings.Contains(line, "serve the agent API as MCP tools over stdio") {
			found = true
		}
	}
	if !found {
		t.Fatalf("usage text has no mcp line:\n%s", usageText)
	}
}

func TestMCPURLValidation(t *testing.T) {
	good := map[string]string{
		"https://mac.example:9443": "https://mac.example:9443",
		"http://127.0.0.1:9001/":   "http://127.0.0.1:9001/",
		"https://mac.example":      "https://mac.example",
	}
	for raw := range good {
		u, err := mcpURL(raw)
		if err != nil {
			t.Errorf("%q: unexpected error %v", raw, err)
			continue
		}
		if u.Host == "" {
			t.Errorf("%q: no host", raw)
		}
	}
	for _, raw := range []string{"", "ftp://x:1", "http://", "https://h/path", "https://h?x=1", "https://user@h", "mac.example:9443"} {
		if _, err := mcpURL(raw); err == nil {
			t.Errorf("%q: accepted, want an error", raw)
		}
	}
}

// TestMCPServesCustomURL runs the whole command over stdin and stdout against
// a fake server at a custom DROIDYARD_URL, and checks the token reaches it.
func TestMCPServesCustomURL(t *testing.T) {
	var (
		mu      sync.Mutex
		gotAuth string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = r.Header.Get("Authorization")
		mu.Unlock()
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"you":"ci","templates":[]}`)
	}))
	defer srv.Close()
	t.Setenv("DROIDYARD_TOKEN", mcpTestToken)
	t.Setenv("DROIDYARD_URL", srv.URL)
	t.Setenv("DROIDYARD_INSECURE", "")

	in := strings.NewReader(strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"droidyard_info","arguments":{}}}`,
	}, "\n") + "\n")
	var out, errOut bytes.Buffer
	if code := run([]string{"mcp"}, &out, &errOut, in); code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, errOut.String())
	}
	mu.Lock()
	auth := gotAuth
	mu.Unlock()
	if auth != "Bearer "+mcpTestToken {
		t.Fatalf("Authorization = %q", auth)
	}
	replies := map[string]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("stdout line is not JSON: %q", line)
		}
		replies[strings.TrimSpace(string(mustJSON(m["id"])))] = m
	}
	if len(replies) != 2 {
		t.Fatalf("got %d replies, want 2: %s", len(replies), out.String())
	}
	if strings.Contains(out.String(), mcpTestToken) || strings.Contains(errOut.String(), mcpTestToken) {
		t.Fatal("the token appears in the output")
	}
}

// TestMCPLocalServerClientBuilds starts the command without DROIDYARD_URL. It
// only pings, so nothing is sent to the default address, which TestMain points
// at a dead port.
func TestMCPLocalServerClientBuilds(t *testing.T) {
	t.Setenv("DROIDYARD_TOKEN", mcpTestToken)
	t.Setenv("DROIDYARD_URL", "")
	var out, errOut bytes.Buffer
	code := run([]string{"mcp"}, &out, &errOut, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"))
	if code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, errOut.String())
	}
	var reply struct {
		ID     int             `json:"id"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &reply); err != nil || reply.ID != 1 || string(reply.Result) != "{}" {
		t.Fatalf("stdout = %q, want one ping reply", out.String())
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
