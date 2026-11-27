package server

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// readSSE returns the next complete event (name and data) from an event stream.
// Comment lines are skipped.
func readSSE(t *testing.T, sc *bufio.Scanner) (name, data string) {
	t.Helper()
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		case line == "" && (name != "" || data != ""):
			return name, data
		}
	}
	t.Fatalf("event stream ended: %v", sc.Err())
	return "", ""
}

func openEvents(t *testing.T, base string, ctx context.Context) (*http.Response, *bufio.Scanner) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /events: %v", err)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("content type: got %q", ct)
	}
	return resp, bufio.NewScanner(resp.Body)
}

func TestSSEOpensWithStateAndDeliversPublishedEvents(t *testing.T) {
	m := newTestManager(t)
	ts := httptest.NewServer(m.Handler())
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, sc := openEvents(t, ts.URL, ctx)
	defer resp.Body.Close()

	name, data := readSSE(t, sc)
	if name != "state" || data != "{}" {
		t.Fatalf("first event: got %s %s, want state {}", name, data)
	}

	m.hub.Publish("task", Task{ID: "t-1", Kind: "install-emulator", Label: "Downloading emulator", State: "running", Percent: 42})
	name, data = readSSE(t, sc)
	if name != "task" {
		t.Fatalf("event name: got %q, want task", name)
	}
	if !strings.Contains(data, `"id":"t-1"`) || !strings.Contains(data, `"percent":42`) {
		t.Errorf("task payload: %s", data)
	}
}

func TestSSESendsKeepalive(t *testing.T) {
	orig := sseKeepalive
	sseKeepalive = 10 * time.Millisecond
	defer func() { sseKeepalive = orig }()

	m := newTestManager(t)
	ts := httptest.NewServer(m.Handler())
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, sc := openEvents(t, ts.URL, ctx)
	defer resp.Body.Close()

	for sc.Scan() {
		if sc.Text() == ": keepalive" {
			return
		}
	}
	t.Fatalf("no keepalive comment: %v", sc.Err())
}

func TestSSEEndsWhenServerStops(t *testing.T) {
	m := newTestManager(t)
	ts := httptest.NewServer(m.Handler())
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, sc := openEvents(t, ts.URL, ctx)
	defer resp.Body.Close()
	readSSE(t, sc) // initial state event

	m.requestStop()
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, resp.Body)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("stream ended with error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("event stream stayed open after the server was asked to stop")
	}
}

func TestHubDropsForSlowSubscriberWithoutBlocking(t *testing.T) {
	h := newHub()
	ch := h.subscribe()
	defer h.unsubscribe(ch)
	done := make(chan struct{})
	go func() {
		for i := 0; i < subscriberBuffer*3; i++ {
			h.Publish("state", struct{}{})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Publish blocked on a subscriber that never reads")
	}
	if got := len(ch); got != subscriberBuffer {
		t.Errorf("buffered events: got %d, want %d", got, subscriberBuffer)
	}
}
