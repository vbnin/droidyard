// Package mcp is a Model Context Protocol server (stdio transport) that exposes
// DroidYard's agent API as tools. It speaks newline-delimited JSON-RPC 2.0 and
// keeps no state of its own: every tool is one HTTP call to a running DroidYard
// server, made with an agent token. Only protocol messages are written to the
// output, and the token is never written anywhere.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// protocolVersions are the MCP revisions this server speaks, newest first.
var protocolVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

const instructions = `DroidYard gives you disposable Android emulators. Call droidyard_info first, then create_device to get a ready device cloned from an approved template, exec to run adb shell commands, screenshot to see the screen, and destroy_device as soon as you are done. A device is deleted automatically when its lease ends. Each exec is a fresh shell.`

const (
	maxReplyBytes      = 8 << 20         // the largest reply read from the server
	maxScreenshotBytes = 8 << 20         // a larger screenshot is refused, not cut
	maxRequestBytes    = 16 << 20        // the largest request line accepted
	callTimeout        = 2 * time.Minute // ordinary calls
	createTimeout      = 4 * time.Minute // create_device may wait about 3 minutes
	execSlack          = 30 * time.Second
	defaultExecSec     = 120
	defaultLogLines    = 200
	maxLogLines        = 2000
)

// errTooLarge means a reply was longer than the limit the caller allowed.
var errTooLarge = errors.New("the reply is larger than 8 MiB")

// Client calls a DroidYard server's agent API.
type Client struct {
	BaseURL string       // e.g. http://127.0.0.1:9001 or https://mac.example:9443
	Token   string       // agent token, sent as a bearer token
	HTTP    *http.Client // nil means http.DefaultClient
}

// result is what a tool returns. Text goes to the model, unless Image is set:
// then the result is one PNG image block.
type result struct {
	Text    string
	IsError bool
	Image   []byte
}

// noRedirect is a CheckRedirect that stops at the first redirect and returns
// that answer as it is.
func noRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// do sends one request and reads the whole reply. A reply longer than limit is
// errTooLarge, never a silently cut answer. The timeout covers the request and
// the reply.
func (c *Client) do(ctx context.Context, method, path string, body any, limit int64, timeout time.Duration) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, rd)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	// The token rides on every request, and Go would send it on to a redirect
	// target (even another host, or plain http). So redirects are never followed:
	// a 3xx is the answer, and it becomes a tool error below.
	hc := &http.Client{}
	if c.HTTP != nil {
		hc = c.HTTP
	}
	noFollow := *hc
	noFollow.CheckRedirect = noRedirect
	resp, err := noFollow.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("cannot reach DroidYard at %s: %w", c.BaseURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		to := resp.Header.Get("Location")
		if to == "" {
			to = "(no Location header)"
		}
		return resp.StatusCode, nil, fmt.Errorf("the server answered with a redirect (HTTP %d) to %s; check DROIDYARD_URL", resp.StatusCode, to)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("reading the reply: %w", err)
	}
	if int64(len(raw)) > limit {
		return resp.StatusCode, nil, errTooLarge
	}
	return resp.StatusCode, raw, nil
}

// call performs one JSON request and turns the answer into a tool result.
func (c *Client) call(ctx context.Context, method, path string, body any) result {
	status, raw, err := c.do(ctx, method, path, body, maxReplyBytes, callTimeout)
	if err != nil {
		return result{Text: err.Error(), IsError: true}
	}
	if status >= 400 {
		return apiFailure(status, raw)
	}
	return answer(raw)
}

// answer is the text of a successful JSON reply, indented.
func answer(raw []byte) result {
	if len(bytes.TrimSpace(raw)) == 0 {
		return result{Text: "done (the server sent no body)"}
	}
	return result{Text: prettyJSON(raw)}
}

// apiFailure turns an HTTP error into a tool error. The server's {error, code}
// envelope gives the first line. Other fields, such as a device view on a 504,
// follow as indented JSON.
func apiFailure(status int, raw []byte) result {
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		text := strings.TrimSpace(string(raw))
		if text == "" {
			text = "no details"
		}
		return result{Text: fmt.Sprintf("DroidYard answered HTTP %d: %s", status, text), IsError: true}
	}
	msg, _ := fields["error"].(string)
	code, _ := fields["code"].(string)
	head := msg
	if head == "" {
		head = fmt.Sprintf("DroidYard answered HTTP %d", status)
	}
	if code != "" {
		head += " (code: " + code + ")"
	}
	if len(fields) > 2 {
		head += "\n" + prettyJSON(raw)
	}
	return result{Text: head, IsError: true}
}

func prettyJSON(raw []byte) string {
	var buf bytes.Buffer
	if json.Indent(&buf, raw, "", "  ") == nil {
		return buf.String()
	}
	return strings.TrimSpace(string(raw))
}

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	run         func(ctx context.Context, c *Client, args map[string]any) result
}

func obj(required []string, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func argString(a map[string]any, k string) string {
	s, _ := a[k].(string)
	return s
}

// argInt returns an integer argument. ok is false when it is absent or not a
// number.
func argInt(a map[string]any, k string) (int, bool) {
	switch v := a[k].(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	}
	return 0, false
}

func argBool(a map[string]any, k string, def bool) bool {
	if v, ok := a[k].(bool); ok {
		return v
	}
	return def
}

// devicePath is the route of one device, with suffix appended. The name is
// path-escaped, so a slash in it cannot reach another route.
func devicePath(a map[string]any, suffix string) (string, bool) {
	name := argString(a, "name")
	if strings.TrimSpace(name) == "" {
		return "", false
	}
	return "/api/agent/devices/" + url.PathEscape(name) + suffix, true
}

var needName = result{Text: "name is required (the device name from create_device or list_devices)", IsError: true}

func tools() []tool {
	return []tool{
		{
			Name:        "droidyard_info",
			Description: "Show who you are, the device templates you may clone, and the limits that apply: how many devices may run at once, how many slots are free, and the lease and exec limits. Call this first.",
			InputSchema: obj(nil, map[string]any{}),
			run: func(ctx context.Context, c *Client, _ map[string]any) result {
				return c.call(ctx, http.MethodGet, "/api/agent/info", nil)
			},
		},
		{
			Name:        "create_device",
			Description: "Clone an approved template into a new device and start it. By default it waits until the device is ready for exec, which can take up to about 3 minutes. The device is leased: it is stopped and deleted when the lease ends, or when you call destroy_device. Fails with code 'capacity' when no device slot is free.",
			InputSchema: obj([]string{"template"}, map[string]any{
				"template":    strProp("Name of an approved template, from droidyard_info."),
				"label":       strProp("Short label used in the device name, e.g. 'ci'. It is cleaned to letters, digits, '-' and '_' and cut to 12 characters."),
				"ttl_minutes": intProp("Lease length in minutes. The server's default applies when omitted; the server caps it."),
				"headless":    boolProp("Run without an emulator window (default true)."),
				"wait":        boolProp("Wait until the device is ready (default true). Set false to return at once and poll with device_status."),
			}),
			run: createDevice,
		},
		{
			Name:        "device_status",
			Description: "Show one of your devices: its phase (cloning, booting, ready, failed or stopped), its state, the time left on its lease and its error if any.",
			InputSchema: obj([]string{"name"}, map[string]any{"name": strProp("Device name, from create_device or list_devices.")}),
			run: func(ctx context.Context, c *Client, a map[string]any) result {
				p, ok := devicePath(a, "")
				if !ok {
					return needName
				}
				return c.call(ctx, http.MethodGet, p, nil)
			},
		},
		{
			Name:        "list_devices",
			Description: "List the devices you lease.",
			InputSchema: obj(nil, map[string]any{}),
			run: func(ctx context.Context, c *Client, _ map[string]any) result {
				return c.call(ctx, http.MethodGet, "/api/agent/devices", nil)
			},
		},
		{
			Name: "exec",
			Description: "Run a shell command on a ready device (adb shell) and return its output, exit code and whether it timed out. " +
				"A non-zero exit code is a normal answer, not a tool error. Every call is a fresh shell: use cwd and env, or chain with &&. " +
				"The server caps the output and says so when it cuts it.",
			InputSchema: obj([]string{"name", "command"}, map[string]any{
				"name":        strProp("Device name."),
				"command":     strProp("Shell command, run by the device's shell."),
				"timeout_sec": intProp("Seconds before the command is abandoned (default 120; the server caps it)."),
				"cwd":         strProp("Working directory on the device."),
				"env":         map[string]any{"type": "object", "description": "Environment variables to set.", "additionalProperties": map[string]any{"type": "string"}},
			}),
			run: execTool,
		},
		{
			Name:        "extend_device",
			Description: "Set a device's lease to end this many minutes from now.",
			InputSchema: obj([]string{"name"}, map[string]any{
				"name":        strProp("Device name."),
				"ttl_minutes": intProp("Minutes from now. The server's default applies when omitted; the server caps it."),
			}),
			run: func(ctx context.Context, c *Client, a map[string]any) result {
				p, ok := devicePath(a, "/extend")
				if !ok {
					return needName
				}
				body := map[string]any{}
				if n, ok := argInt(a, "ttl_minutes"); ok {
					body["ttlMinutes"] = n
				}
				return c.call(ctx, http.MethodPost, p, body)
			},
		},
		{
			Name:        "destroy_device",
			Description: "Stop and delete a device. Call this as soon as you are finished, and copy out anything you need first.",
			InputSchema: obj([]string{"name"}, map[string]any{"name": strProp("Device name.")}),
			run: func(ctx context.Context, c *Client, a map[string]any) result {
				p, ok := devicePath(a, "")
				if !ok {
					return needName
				}
				return c.call(ctx, http.MethodDelete, p, nil)
			},
		},
		{
			Name:        "screenshot",
			Description: "Return a PNG of the device screen so you can see what is on it. Screenshots over 8 MiB are refused.",
			InputSchema: obj([]string{"name"}, map[string]any{"name": strProp("Device name.")}),
			run:         screenshot,
		},
		{
			Name:        "logcat",
			Description: "Return the device's recent log lines as text (logcat).",
			InputSchema: obj([]string{"name"}, map[string]any{
				"name":  strProp("Device name."),
				"lines": intProp("Number of lines (default 200, at most 2000)."),
			}),
			run: logcat,
		},
	}
}

func createDevice(ctx context.Context, c *Client, a map[string]any) result {
	template := strings.TrimSpace(argString(a, "template"))
	if template == "" {
		return result{Text: "template is required (an approved template name from droidyard_info)", IsError: true}
	}
	body := map[string]any{
		"template": template,
		"headless": argBool(a, "headless", true),
		"wait":     argBool(a, "wait", true),
	}
	if label := argString(a, "label"); label != "" {
		body["label"] = label
	}
	if n, ok := argInt(a, "ttl_minutes"); ok {
		body["ttlMinutes"] = n
	}
	status, raw, err := c.do(ctx, http.MethodPost, "/api/agent/devices", body, maxReplyBytes, createTimeout)
	if err != nil {
		return result{Text: err.Error(), IsError: true}
	}
	if status >= 400 {
		res := apiFailure(status, raw)
		var view struct {
			Name string `json:"name"`
			Code string `json:"code"`
		}
		if json.Unmarshal(raw, &view) == nil && view.Code == "timeout" && view.Name != "" {
			res.Text += fmt.Sprintf("\nThe device %s is kept, with its lease. Check it with device_status, or remove it with destroy_device.", view.Name)
		}
		return res
	}
	return answer(raw)
}

func execTool(ctx context.Context, c *Client, a map[string]any) result {
	p, ok := devicePath(a, "/exec")
	if !ok {
		return needName
	}
	command := argString(a, "command")
	if command == "" {
		return result{Text: "command is required", IsError: true}
	}
	body := map[string]any{"command": command}
	secs, given := argInt(a, "timeout_sec")
	if given && secs > 0 {
		body["timeoutSec"] = secs
	} else {
		secs = defaultExecSec
	}
	if cwd := argString(a, "cwd"); cwd != "" {
		body["cwd"] = cwd
	}
	if env, ok := a["env"]; ok && env != nil {
		body["env"] = env
	}
	// The server gives the command its own timeout; the HTTP call waits a little
	// longer than that, so the server's answer is the one that arrives.
	timeout := time.Duration(secs)*time.Second + execSlack
	status, raw, err := c.do(ctx, http.MethodPost, p, body, maxReplyBytes, timeout)
	if err != nil {
		return result{Text: err.Error(), IsError: true}
	}
	if status >= 400 {
		return apiFailure(status, raw)
	}
	return answer(raw)
}

func screenshot(ctx context.Context, c *Client, a map[string]any) result {
	p, ok := devicePath(a, "/screenshot")
	if !ok {
		return needName
	}
	status, raw, err := c.do(ctx, http.MethodGet, p, nil, maxScreenshotBytes, callTimeout)
	switch {
	case errors.Is(err, errTooLarge):
		return result{Text: "the screenshot is larger than 8 MiB, so it was not returned", IsError: true}
	case err != nil:
		return result{Text: err.Error(), IsError: true}
	case status >= 400:
		return apiFailure(status, raw)
	case len(raw) == 0:
		return result{Text: "the server sent no image", IsError: true}
	}
	return result{Image: raw}
}

func logcat(ctx context.Context, c *Client, a map[string]any) result {
	p, ok := devicePath(a, "/logcat")
	if !ok {
		return needName
	}
	lines, given := argInt(a, "lines")
	if !given || lines <= 0 {
		lines = defaultLogLines
	}
	if lines > maxLogLines {
		lines = maxLogLines
	}
	status, raw, err := c.do(ctx, http.MethodGet, p+"?lines="+strconv.Itoa(lines), nil, maxReplyBytes, callTimeout)
	if err != nil {
		return result{Text: err.Error(), IsError: true}
	}
	if status >= 400 {
		return apiFailure(status, raw)
	}
	return result{Text: string(raw)}
}

// ---------------------------------------------------------------------------
// JSON-RPC over stdio
// ---------------------------------------------------------------------------

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Serve reads requests from in and answers on out until in closes or ctx is
// done. Tool calls run concurrently, so a long exec never blocks a ping. When
// ctx ends, Serve returns nil once the running calls have finished. A read that
// is blocked on in is not interrupted; the caller's process exit ends it.
// Notifications (requests without an id) are never answered.
func Serve(ctx context.Context, in io.Reader, out io.Writer, c *Client, version string) error {
	var (
		wmu  sync.Mutex
		wg   sync.WaitGroup
		werr error
	)
	write := func(r response) {
		r.JSONRPC = "2.0"
		b, err := json.Marshal(r)
		if err != nil {
			b, _ = json.Marshal(response{JSONRPC: "2.0", ID: r.ID, Error: &rpcError{-32603, "internal error"}})
		}
		wmu.Lock()
		defer wmu.Unlock()
		if _, err := out.Write(append(b, '\n')); err != nil && werr == nil {
			werr = err
		}
	}
	writeErr := func() error {
		wmu.Lock()
		defer wmu.Unlock()
		return werr
	}

	list := tools()
	byName := make(map[string]tool, len(list))
	for _, t := range list {
		byName[t.Name] = t
	}

	// The scanner has its own goroutine so that ctx can end the loop while stdin
	// is idle.
	lines := make(chan []byte)
	scanErr := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(in)
		sc.Buffer(make([]byte, 0, 64*1024), maxRequestBytes)
		for sc.Scan() {
			line := append([]byte(nil), sc.Bytes()...)
			select {
			case lines <- line:
			case <-ctx.Done():
				scanErr <- nil
				return
			}
		}
		close(lines)
		scanErr <- sc.Err()
	}()

	handle := func(line []byte) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			return
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			write(response{ID: json.RawMessage("null"), Error: &rpcError{-32700, "parse error"}})
			return
		}
		notification := len(req.ID) == 0
		reply := func(r response) {
			if !notification {
				write(r)
			}
		}
		switch req.Method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			json.Unmarshal(req.Params, &p)
			ver := protocolVersions[0]
			for _, v := range protocolVersions {
				if v == p.ProtocolVersion {
					ver = v
				}
			}
			reply(response{ID: req.ID, Result: map[string]any{
				"protocolVersion": ver,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "droidyard", "version": version},
				"instructions":    instructions,
			}})
		case "ping":
			reply(response{ID: req.ID, Result: map[string]any{}})
		case "tools/list":
			reply(response{ID: req.ID, Result: map[string]any{"tools": list}})
		case "tools/call":
			if notification {
				return // no id, so no answer is possible: do not run the tool either
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				write(callTool(ctx, c, byName, req))
			}()
		default:
			reply(response{ID: req.ID, Error: &rpcError{-32601, "method not found: " + req.Method}})
		}
	}

	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			return nil
		case line, ok := <-lines:
			if !ok {
				wg.Wait()
				if err := <-scanErr; err != nil {
					return err
				}
				return writeErr()
			}
			handle(line)
		}
	}
}

// callTool runs one tools/call request and returns its response.
func callTool(ctx context.Context, c *Client, byName map[string]tool, req request) response {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return response{ID: req.ID, Error: &rpcError{-32602, "invalid params"}}
	}
	t, ok := byName[p.Name]
	if !ok {
		return response{ID: req.ID, Error: &rpcError{-32602, "unknown tool " + p.Name}}
	}
	if p.Arguments == nil {
		p.Arguments = map[string]any{}
	}
	res := t.run(ctx, c, p.Arguments)
	return response{ID: req.ID, Result: map[string]any{
		"content": []map[string]any{contentBlock(res)},
		"isError": res.IsError,
	}}
}

// contentBlock is the MCP content block for a result: an image or text.
func contentBlock(res result) map[string]any {
	if res.Image != nil {
		return map[string]any{
			"type":     "image",
			"data":     base64.StdEncoding.EncodeToString(res.Image),
			"mimeType": "image/png",
		}
	}
	return map[string]any{"type": "text", "text": res.Text}
}
