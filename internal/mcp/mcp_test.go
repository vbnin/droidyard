package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const testToken = "da_TESTTOKEN_0123456789abcdefghijklmnop"

// hit is one request the fake server received.
type hit struct {
	Method, EscPath, Query, Auth, Body string
}

type recorder struct {
	mu   sync.Mutex
	hits []hit
}

func (r *recorder) add(h hit) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hits = append(r.hits, h)
}

func (r *recorder) all() []hit {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]hit(nil), r.hits...)
}

// fakeServer starts an httptest server that records each request and answers
// with handler. The returned client carries testToken.
func fakeServer(t *testing.T, rec *recorder, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.add(hit{Method: r.Method, EscPath: r.URL.EscapedPath(), Query: r.URL.RawQuery,
			Auth: r.Header.Get("Authorization"), Body: string(body)})
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL, Token: testToken, HTTP: srv.Client()}
}

func jsonReply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

// session feeds the lines to Serve, then returns each reply line parsed. It
// fails the test if any output line is not one JSON message.
func session(t *testing.T, c *Client, lines ...string) []map[string]any {
	t.Helper()
	raw := sessionRaw(t, c, lines...)
	var replies []map[string]any
	for _, l := range bytes.Split(raw, []byte("\n")) {
		if len(l) == 0 {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(l, &m); err != nil {
			t.Fatalf("output line is not one JSON message: %q", l)
		}
		replies = append(replies, m)
	}
	return replies
}

func sessionRaw(t *testing.T, c *Client, lines ...string) []byte {
	t.Helper()
	in := strings.NewReader(strings.Join(lines, "\n") + "\n")
	var out bytes.Buffer
	if err := Serve(context.Background(), in, &out, c, "9.9.9-test"); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	return out.Bytes()
}

// callLine is a tools/call request. args must be a JSON object.
func callLine(id int, name, args string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, name, args)
}

// byID indexes replies by their id.
func byID(replies []map[string]any) map[string]map[string]any {
	m := make(map[string]map[string]any)
	for _, r := range replies {
		m[fmt.Sprint(r["id"])] = r
	}
	return m
}

// resultOf returns the result of a reply, failing on a JSON-RPC error.
func resultOf(t *testing.T, reply map[string]any) map[string]any {
	t.Helper()
	if e, ok := reply["error"]; ok {
		t.Fatalf("unexpected JSON-RPC error: %v", e)
	}
	res, ok := reply["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result in reply %v", reply)
	}
	return res
}

func firstBlock(t *testing.T, res map[string]any) map[string]any {
	t.Helper()
	blocks, _ := res["content"].([]any)
	if len(blocks) == 0 {
		t.Fatalf("no content blocks in %v", res)
	}
	b, _ := blocks[0].(map[string]any)
	return b
}

func sameJSON(t *testing.T, got, want string) bool {
	t.Helper()
	if got == "" || want == "" {
		return got == want
	}
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("body is not JSON: %q", got)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("bad expectation: %v", err)
	}
	return reflect.DeepEqual(g, w)
}

func TestInitializeNegotiatesVersion(t *testing.T) {
	cases := map[string]string{
		`{"protocolVersion":"2024-11-05"}`: "2024-11-05",
		`{"protocolVersion":"2025-03-26"}`: "2025-03-26",
		`{"protocolVersion":"2025-06-18"}`: "2025-06-18",
		`{"protocolVersion":"1999-01-01"}`: "2025-06-18",
		``:                                 "2025-06-18",
	}
	for params, want := range cases {
		line := `{"jsonrpc":"2.0","id":1,"method":"initialize"`
		if params != "" {
			line += `,"params":` + params
		}
		line += `}`
		replies := session(t, &Client{}, line)
		res := resultOf(t, replies[0])
		if res["protocolVersion"] != want {
			t.Errorf("params %s: protocolVersion = %v, want %s", params, res["protocolVersion"], want)
		}
		if _, ok := res["capabilities"].(map[string]any)["tools"]; !ok {
			t.Errorf("no tools capability in %v", res)
		}
		info := res["serverInfo"].(map[string]any)
		if info["name"] != "droidyard" || info["version"] != "9.9.9-test" {
			t.Errorf("serverInfo = %v", info)
		}
		if !strings.HasPrefix(res["instructions"].(string), "DroidYard gives you disposable Android emulators.") {
			t.Errorf("instructions = %v", res["instructions"])
		}
	}
}

func TestToolsListHasNineToolsWithRequiredFields(t *testing.T) {
	replies := session(t, &Client{}, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	tl := resultOf(t, replies[0])["tools"].([]any)
	want := map[string][]string{
		"droidyard_info": nil,
		"create_device":  {"template"},
		"device_status":  {"name"},
		"list_devices":   nil,
		"exec":           {"name", "command"},
		"extend_device":  {"name"},
		"destroy_device": {"name"},
		"screenshot":     {"name"},
		"logcat":         {"name"},
	}
	if len(tl) != len(want) {
		t.Fatalf("got %d tools, want %d", len(tl), len(want))
	}
	for _, raw := range tl {
		tt := raw.(map[string]any)
		name := tt["name"].(string)
		req, ok := want[name]
		if !ok {
			t.Errorf("unexpected tool %q", name)
			continue
		}
		if tt["description"] == "" {
			t.Errorf("%s has no description", name)
		}
		schema := tt["inputSchema"].(map[string]any)
		if schema["type"] != "object" {
			t.Errorf("%s: schema type = %v", name, schema["type"])
		}
		// obj leaves "required" out when nothing is required.
		var got []string
		if list, ok := schema["required"].([]any); ok {
			for _, r := range list {
				got = append(got, r.(string))
			}
		}
		if !reflect.DeepEqual(got, req) {
			t.Errorf("%s: required = %v, want %v", name, got, req)
		}
	}
}

// TestToolRoutes checks that each tool makes the right request, with the bearer
// token, and returns the server's answer.
func TestToolRoutes(t *testing.T) {
	cases := []struct {
		name, tool, args string
		method, path     string
		query, body      string // body "" means no body is sent
		status           int
		reply            string
	}{
		{"info", "droidyard_info", `{}`, "GET", "/api/agent/info", "", "", 200, `{"you":"ci"}`},
		{"create defaults", "create_device", `{"template":"pixel-api34"}`, "POST", "/api/agent/devices", "",
			`{"template":"pixel-api34","headless":true,"wait":true}`, 201, `{"name":"agent-dev-AB12"}`},
		{"create all fields", "create_device", `{"template":"pixel-api34","label":"ci","ttl_minutes":30,"headless":false,"wait":false}`,
			"POST", "/api/agent/devices", "", `{"template":"pixel-api34","label":"ci","ttlMinutes":30,"headless":false,"wait":false}`, 202, `{"phase":"booting"}`},
		{"status", "device_status", `{"name":"agent-ci-AB12"}`, "GET", "/api/agent/devices/agent-ci-AB12", "", "", 200, `{"phase":"ready"}`},
		{"list", "list_devices", `{}`, "GET", "/api/agent/devices", "", "", 200, `[]`},
		{"exec", "exec", `{"name":"agent-ci-AB12","command":"getprop ro.build.version.release","timeout_sec":60,"cwd":"/data","env":{"A":"1"}}`,
			"POST", "/api/agent/devices/agent-ci-AB12/exec", "",
			`{"command":"getprop ro.build.version.release","timeoutSec":60,"cwd":"/data","env":{"A":"1"}}`, 200, `{"output":"14","exitCode":0}`},
		{"exec minimal", "exec", `{"name":"agent-ci-AB12","command":"id"}`, "POST", "/api/agent/devices/agent-ci-AB12/exec", "",
			`{"command":"id"}`, 200, `{"output":"","exitCode":0}`},
		{"extend", "extend_device", `{"name":"agent-ci-AB12","ttl_minutes":45}`, "POST", "/api/agent/devices/agent-ci-AB12/extend", "",
			`{"ttlMinutes":45}`, 200, `{"secondsLeft":2700}`},
		{"destroy", "destroy_device", `{"name":"agent-ci-AB12"}`, "DELETE", "/api/agent/devices/agent-ci-AB12", "", "", 204, ``},
		{"logcat default", "logcat", `{"name":"agent-ci-AB12"}`, "GET", "/api/agent/devices/agent-ci-AB12/logcat", "lines=200", "", 200, "line one\n"},
		{"logcat capped", "logcat", `{"name":"agent-ci-AB12","lines":9999}`, "GET", "/api/agent/devices/agent-ci-AB12/logcat", "lines=2000", "", 200, "x\n"},
		{"logcat 50", "logcat", `{"name":"agent-ci-AB12","lines":50}`, "GET", "/api/agent/devices/agent-ci-AB12/logcat", "lines=50", "", 200, "x\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recorder{}
			c := fakeServer(t, rec, func(w http.ResponseWriter, r *http.Request) {
				if tc.status == 204 {
					w.WriteHeader(204)
					return
				}
				if tc.tool == "logcat" { // logcat answers plain text, not JSON
					io.WriteString(w, tc.reply)
					return
				}
				jsonReply(tc.status, tc.reply)(w, r)
			})
			replies := session(t, c, callLine(1, tc.tool, tc.args))
			res := resultOf(t, replies[0])
			if res["isError"] != false {
				t.Fatalf("isError = %v, text %q", res["isError"], firstBlock(t, res)["text"])
			}
			hits := rec.all()
			if len(hits) != 1 {
				t.Fatalf("got %d requests, want 1", len(hits))
			}
			h := hits[0]
			if h.Method != tc.method || h.EscPath != tc.path || h.Query != tc.query {
				t.Errorf("request = %s %s?%s, want %s %s?%s", h.Method, h.EscPath, h.Query, tc.method, tc.path, tc.query)
			}
			if h.Auth != "Bearer "+testToken {
				t.Errorf("Authorization = %q", h.Auth)
			}
			if !sameJSON(t, h.Body, tc.body) {
				t.Errorf("body = %s, want %s", h.Body, tc.body)
			}
		})
	}
}

func TestCapacityConflictIsToolError(t *testing.T) {
	rec := &recorder{}
	c := fakeServer(t, rec, jsonReply(409, `{"error":"all 2 device slots are in use","code":"capacity"}`))
	replies := session(t, c, callLine(1, "create_device", `{"template":"pixel-api34"}`))
	res := resultOf(t, replies[0])
	text := firstBlock(t, res)["text"].(string)
	if res["isError"] != true {
		t.Fatalf("isError = %v, want true", res["isError"])
	}
	if !strings.Contains(text, "all 2 device slots are in use") || !strings.Contains(text, "(code: capacity)") {
		t.Fatalf("text = %q, want the error and the code", text)
	}
}

func TestExecNonZeroExitIsNotAToolError(t *testing.T) {
	rec := &recorder{}
	c := fakeServer(t, rec, jsonReply(200, `{"output":"boom","exitCode":2,"timedOut":false,"truncated":false,"durationMs":5}`))
	replies := session(t, c, callLine(1, "exec", `{"name":"d1","command":"false"}`))
	res := resultOf(t, replies[0])
	if res["isError"] != false {
		t.Fatalf("exit code 2 made isError = %v", res["isError"])
	}
	if text := firstBlock(t, res)["text"].(string); !strings.Contains(text, `"exitCode": 2`) {
		t.Fatalf("text does not carry the exit code: %q", text)
	}
}

func TestScreenshotIsImageBlock(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 255, 1, 2}
	rec := &recorder{}
	c := fakeServer(t, rec, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(png)
	})
	replies := session(t, c, callLine(1, "screenshot", `{"name":"d1"}`))
	res := resultOf(t, replies[0])
	if res["isError"] != false {
		t.Fatalf("isError = %v", res["isError"])
	}
	blocks := res["content"].([]any)
	if len(blocks) != 1 {
		t.Fatalf("got %d blocks, want one image block", len(blocks))
	}
	b := blocks[0].(map[string]any)
	if b["type"] != "image" || b["mimeType"] != "image/png" {
		t.Errorf("block = %v", b)
	}
	if b["data"] != base64.StdEncoding.EncodeToString(png) {
		t.Errorf("data = %v, want base64 of the PNG bytes", b["data"])
	}
}

func TestScreenshotOver8MiBIsRefused(t *testing.T) {
	rec := &recorder{}
	c := fakeServer(t, rec, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(make([]byte, 8<<20+1))
	})
	replies := session(t, c, callLine(1, "screenshot", `{"name":"d1"}`))
	res := resultOf(t, replies[0])
	b := firstBlock(t, res)
	if res["isError"] != true || b["type"] != "text" || !strings.Contains(b["text"].(string), "larger than 8 MiB") {
		t.Fatalf("result = %v, want a text error about the size", res)
	}
}

func TestNamesArePathEscaped(t *testing.T) {
	rec := &recorder{}
	c := fakeServer(t, rec, jsonReply(200, `{}`))
	session(t, c, callLine(1, "device_status", `{"name":"a/b"}`))
	if got := rec.all()[0].EscPath; got != "/api/agent/devices/a%2Fb" {
		t.Fatalf("path = %q, want the slash escaped", got)
	}
}

func TestMissingNameIsToolError(t *testing.T) {
	rec := &recorder{}
	c := fakeServer(t, rec, jsonReply(200, `{}`))
	for _, args := range []string{`{}`, `{"name":"   "}`} {
		replies := session(t, c, callLine(1, "destroy_device", args))
		res := resultOf(t, replies[0])
		if res["isError"] != true {
			t.Errorf("args %s: isError = %v", args, res["isError"])
		}
	}
	if n := len(rec.all()); n != 0 {
		t.Fatalf("%d requests were sent for a call without a name", n)
	}
}

func TestPing(t *testing.T) {
	replies := session(t, &Client{}, `{"jsonrpc":"2.0","id":7,"method":"ping"}`)
	if len(replies) != 1 || fmt.Sprint(replies[0]["id"]) != "7" {
		t.Fatalf("replies = %v", replies)
	}
	if res, ok := replies[0]["result"].(map[string]any); !ok || len(res) != 0 {
		t.Fatalf("ping result = %v, want {}", replies[0]["result"])
	}
}

func TestUnknownMethodIsMethodNotFound(t *testing.T) {
	replies := session(t, &Client{}, `{"jsonrpc":"2.0","id":3,"method":"resources/list"}`)
	e, ok := replies[0]["error"].(map[string]any)
	if !ok || e["code"] != float64(-32601) {
		t.Fatalf("reply = %v, want error -32601", replies[0])
	}
}

func TestUnknownToolIsInvalidParams(t *testing.T) {
	replies := session(t, &Client{}, callLine(4, "nope", `{}`))
	e, ok := replies[0]["error"].(map[string]any)
	if !ok || e["code"] != float64(-32602) {
		t.Fatalf("reply = %v, want error -32602", replies[0])
	}
}

func TestParseErrorHasNullID(t *testing.T) {
	replies := session(t, &Client{}, `{"jsonrpc":"2.0",`)
	e, ok := replies[0]["error"].(map[string]any)
	if !ok || e["code"] != float64(-32700) {
		t.Fatalf("reply = %v, want error -32700", replies[0])
	}
	if replies[0]["id"] != nil {
		t.Fatalf("id = %v, want null", replies[0]["id"])
	}
}

func TestNotificationsGetNoReplyAndNoCall(t *testing.T) {
	rec := &recorder{}
	c := fakeServer(t, rec, jsonReply(200, `{}`))
	raw := sessionRaw(t, c,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"resources/list"}`,
		`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"destroy_device","arguments":{"name":"d1"}}}`,
	)
	if len(bytes.TrimSpace(raw)) != 0 {
		t.Fatalf("notifications were answered: %s", raw)
	}
	if n := len(rec.all()); n != 0 {
		t.Fatalf("a notification made %d server requests", n)
	}
}

// TestBigReplyKeepsFraming sends a 3 MiB answer and a request after it: each
// message must stay one JSON line.
func TestBigReplyKeepsFraming(t *testing.T) {
	big := strings.Repeat("x", 3<<20)
	rec := &recorder{}
	c := fakeServer(t, rec, jsonReply(200, `{"output":"`+big+`","exitCode":0}`))
	replies := session(t, c,
		callLine(1, "exec", `{"name":"d1","command":"yes | head -c 3000000"}`),
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	got := byID(replies)
	text := firstBlock(t, resultOf(t, got["1"]))["text"].(string)
	if !strings.Contains(text, big) {
		t.Fatalf("the 3 MiB output did not come through whole (%d bytes)", len(text))
	}
	if _, ok := got["2"]; !ok {
		t.Fatal("the ping after the big reply was not answered")
	}
}

// TestTokenNeverInOutput runs answers that echo nothing secret, errors, and an
// unreachable server, and checks that the token is not in any output line.
func TestTokenNeverInOutput(t *testing.T) {
	rec := &recorder{}
	c := fakeServer(t, rec, jsonReply(401, `{"error":"bad token","code":"unauthorized"}`))
	raw := sessionRaw(t, c,
		callLine(1, "droidyard_info", `{}`),
		callLine(2, "exec", `{"name":"d1","command":"id"}`),
	)
	dead := &Client{BaseURL: deadURL(t), Token: testToken}
	raw = append(raw, sessionRaw(t, dead, callLine(3, "list_devices", `{}`))...)
	if bytes.Contains(raw, []byte(testToken)) {
		t.Fatalf("the token appears in the output: %s", raw)
	}
	if !bytes.Contains(raw, []byte("unauthorized")) || !bytes.Contains(raw, []byte("cannot reach DroidYard")) {
		t.Fatalf("expected the error texts in the output: %s", raw)
	}
}

func TestUnreachableServerIsToolError(t *testing.T) {
	replies := session(t, &Client{BaseURL: deadURL(t), Token: testToken}, callLine(1, "list_devices", `{}`))
	res := resultOf(t, replies[0])
	if res["isError"] != true || !strings.Contains(firstBlock(t, res)["text"].(string), "cannot reach DroidYard") {
		t.Fatalf("result = %v", res)
	}
}

// TestCancelEndsTheLoop checks that a cancelled context ends Serve cleanly even
// while stdin is idle.
func TestCancelEndsTheLoop(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, pr, io.Discard, &Client{}, "x") }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve after cancel: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after the context was cancelled")
	}
}

func deadURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return "http://" + addr
}

// TestRedirectIsNotFollowed: the agent token must never reach a redirect
// target. The target records requests; it must receive none, and the tool
// answer must be an error that names the redirect.
func TestRedirectIsNotFollowed(t *testing.T) {
	var targetHits int
	var mu sync.Mutex
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		targetHits++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(front.Close)

	clients := map[string]*http.Client{
		"test server client": front.Client(),
		"default client":     nil,
	}
	for name, hc := range clients {
		c := &Client{BaseURL: front.URL, Token: testToken, HTTP: hc}
		replies := session(t, c, callLine(1, "list_devices", `{}`))
		res := resultOf(t, replies[0])
		text := firstBlock(t, res)["text"].(string)
		if res["isError"] != true {
			t.Fatalf("%s: isError = %v, want true", name, res["isError"])
		}
		want := "the server answered with a redirect (HTTP 302) to " + target.URL + "/api/agent/devices; check DROIDYARD_URL"
		if text != want {
			t.Fatalf("%s: text = %q, want %q", name, text, want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if targetHits != 0 {
		t.Fatalf("the redirect target received %d requests, want 0", targetHits)
	}
}
