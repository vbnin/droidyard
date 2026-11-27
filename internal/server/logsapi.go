package server

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	defaultLogLines = 200
	maxLogLines     = 2000
	// maxLogBytes bounds how much of a log file is read. The tail is taken
	// from the last maxLogBytes, so a huge log costs the same as a small one.
	// Very long lines can make fewer than the requested lines fit.
	maxLogBytes = 1 << 20
	// serverLogName is the file that `droidyard start` writes. cmd/droidyard
	// uses the same name.
	serverLogName = "server.log"
)

// logLines reads the optional lines query value. Missing means the default.
// A value that is not a whole number of 1 or more is an error. A value above
// maxLogLines is clamped to it.
func logLines(r *http.Request) (int, error) {
	v := r.URL.Query().Get("lines")
	if v == "" {
		return defaultLogLines, nil
	}
	n, err := strconv.Atoi(v)
	if errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(v, "-") {
		n, err = maxLogLines, nil // too large to parse: clamp
	}
	if err != nil || n < 1 {
		return 0, errors.New("lines must be a whole number of 1 or more")
	}
	return min(n, maxLogLines), nil
}

// handleDeviceLog serves the tail of one device's emulator log. The id is
// looked up in the device list, and the file path comes from the stored name,
// never from the query. A device that never ran has no log: the body is empty.
func (m *Manager) handleDeviceLog(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	lines, err := logLines(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	m.mu.Lock()
	i := indexOf(m.devices, id)
	var name string
	if i >= 0 {
		name = m.devices[i].Name
	}
	m.mu.Unlock()
	if i < 0 {
		writeError(w, http.StatusNotFound, "unknown device")
		return
	}
	serveLogTail(w, m.logPath(name), lines)
}

// handleServerLog serves the tail of Root/server.log. The file exists only
// when the server was started by `droidyard start`; otherwise the body is empty.
func (m *Manager) handleServerLog(w http.ResponseWriter, r *http.Request) {
	lines, err := logLines(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	serveLogTail(w, filepath.Join(m.root, serverLogName), lines)
}

// serveLogTail writes the last lines of a log as plain text. The browser is
// told not to sniff the type, so log content is never rendered as HTML.
func serveLogTail(w http.ResponseWriter, path string, lines int) {
	body, err := tailFile(path, lines)
	if err != nil {
		log.Printf("read log %s: %v", path, err)
		writeError(w, http.StatusInternalServerError, "could not read the log")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// tailFile returns the last n lines of the file at path, with their newlines.
// It reads at most maxLogBytes from the end. A missing file gives no output
// and no error. NUL bytes are removed and invalid UTF-8 is replaced, so the
// result is safe as text.
func tailFile(path string, n int) ([]byte, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	var off int64
	if fi.Size() > maxLogBytes {
		off = fi.Size() - maxLogBytes
	}
	buf := make([]byte, fi.Size()-off)
	got, err := f.ReadAt(buf, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	buf = buf[:got]
	if off > 0 {
		// The window starts in the middle of a line. Drop that partial line.
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			return nil, nil
		}
		buf = buf[i+1:]
	}
	out := bytes.ReplaceAll(lastLines(buf, n), []byte{0}, nil)
	return []byte(strings.ToValidUTF8(string(out), "\uFFFD")), nil
}

// lastLines returns the last n lines of b, including b's final newline if it
// has one. If b has fewer than n lines, it returns all of b.
func lastLines(b []byte, n int) []byte {
	body := b
	if len(body) > 0 && body[len(body)-1] == '\n' {
		body = body[:len(body)-1] // the final newline ends the last line
	}
	start := 0
	rest := body
	for range n {
		i := bytes.LastIndexByte(rest, '\n')
		if i < 0 {
			start = 0
			break
		}
		start = i + 1
		rest = rest[:i]
	}
	return b[start:]
}
