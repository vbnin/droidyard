package main

import (
	"strings"
	"testing"
)

const testAgentToken = "da_TESTONLYTOKENVALUE0123456789abcdefghijklmn"

func TestAgentTokenCreatePrintsTokenOnce(t *testing.T) {
	f := newFakeAPI(t, map[string]route{
		"POST /api/agent-tokens": reply(200, map[string]string{
			"name":      "bot",
			"token":     testAgentToken,
			"createdAt": "2026-11-25T10:00:00Z",
		}),
	})
	code, out, errOut := api(t, f, "token", "agent", "create", "bot")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/agent-tokens", "name"); got != "bot" {
		t.Errorf("sent name %v, want bot", got)
	}
	if !strings.Contains(out, "Keep it safe: it is not shown again.") {
		t.Errorf("no one-time warning in %q", out)
	}
	if !strings.Contains(out, "DROIDYARD_TOKEN="+testAgentToken) {
		t.Errorf("no DROIDYARD_TOKEN hint in %q", out)
	}
	// The token appears in the answer twice: the block and the hint. Nowhere else.
	if n := strings.Count(out, testAgentToken); n != 2 {
		t.Errorf("token printed %d times, want 2: %q", n, out)
	}
	if strings.Contains(errOut, testAgentToken) {
		t.Errorf("token leaked to stderr: %q", errOut)
	}
}

func TestAgentTokenListPrintsNamesNeverHash(t *testing.T) {
	f := newFakeAPI(t, map[string]route{
		"GET /api/agent-tokens": reply(200, map[string]any{"tokens": []map[string]string{
			{"name": "bot", "createdAt": "2026-11-25T10:00:00Z", "lastUsed": ""},
			{"name": "ci-runner", "createdAt": "2026-11-25T10:00:00Z", "lastUsed": "2026-11-25T11:00:00Z"},
		}}),
	})
	code, out, errOut := api(t, f, "token", "agent", "list")
	expectCode(t, code, 0, errOut)
	for _, want := range []string{"NAME", "CREATED", "LAST USED", "bot", "ci-runner", "never"} {
		if !strings.Contains(out, want) {
			t.Errorf("list output lacks %q: %q", want, out)
		}
	}
	if strings.Contains(strings.ToLower(out), "hash") {
		t.Errorf("list output mentions a hash: %q", out)
	}
}

func TestAgentTokenListEmpty(t *testing.T) {
	f := newFakeAPI(t, map[string]route{
		"GET /api/agent-tokens": reply(200, map[string]any{"tokens": []string{}}),
	})
	code, out, errOut := api(t, f, "token", "agent", "list")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "No agent tokens") {
		t.Errorf("empty list output %q", out)
	}
}

func TestAgentTokenRevokeSendsName(t *testing.T) {
	f := newFakeAPI(t, map[string]route{
		"POST /api/agent-tokens/revoke": reply(200, map[string]bool{"revoked": true}),
	})
	code, out, errOut := api(t, f, "token", "agent", "revoke", "bot")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/agent-tokens/revoke", "name"); got != "bot" {
		t.Errorf("sent name %v, want bot", got)
	}
	if !strings.Contains(out, `"bot" revoked`) {
		t.Errorf("revoke output %q", out)
	}
}

func TestAgentTokenUsageNeedsNoRequest(t *testing.T) {
	f := newFakeAPI(t, map[string]route{})
	for _, args := range [][]string{
		{"token", "agent"},
		{"token", "agent", "bogus"},
		{"token", "agent", "create"},
		{"token", "agent", "create", "a", "b"},
		{"token", "agent", "list", "extra"},
		{"token", "agent", "revoke"},
	} {
		code, _, _ := api(t, f, args...)
		if code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != 0 {
		t.Errorf("usage errors sent requests: %v", f.calls)
	}
}

func TestAgentTokenServerErrorIsPrinted(t *testing.T) {
	f := newFakeAPI(t, map[string]route{
		"POST /api/agent-tokens": reply(409, map[string]string{"error": "an agent token named bot already exists"}),
	})
	code, _, errOut := api(t, f, "token", "agent", "create", "bot")
	if code != 1 || !strings.Contains(errOut, "already exists") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}
