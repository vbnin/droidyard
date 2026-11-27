package sdk

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func payloadAndSum() ([]byte, string) {
	data := bytes.Repeat([]byte("droidyard-sdk-"), 20000) // about 280 KB, several copy chunks
	sum := sha1.Sum(data)
	return data, hex.EncodeToString(sum[:])
}

func serveBytes(t *testing.T, data []byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(data)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestDownloadSuccess(t *testing.T) {
	data, sum := payloadAndSum()
	srv := serveBytes(t, data)
	dest := filepath.Join(t.TempDir(), "sub", "pkg.zip")

	var lastDone, lastTotal int64
	err := Download(context.Background(), srv.URL+"/pkg.zip", dest, int64(len(data)), sum, func(done, total int64) {
		lastDone, lastTotal = done, total
	})
	if err != nil {
		t.Fatal(err)
	}
	if lastDone != int64(len(data)) || lastTotal != int64(len(data)) {
		t.Errorf("last progress = %d/%d, want %d/%d", lastDone, lastTotal, len(data), len(data))
	}
	got := mustReadFile(t, dest)
	if !bytes.Equal(got, data) {
		t.Fatal("downloaded bytes differ")
	}
	mustNotExist(t, dest+".part")
}

func TestDownloadBadChecksumLeavesNothing(t *testing.T) {
	data, _ := payloadAndSum()
	srv := serveBytes(t, data)
	dest := filepath.Join(t.TempDir(), "pkg.zip")

	err := Download(context.Background(), srv.URL+"/pkg.zip", dest, int64(len(data)), strings.Repeat("0", 40), nil)
	if err == nil || !strings.Contains(err.Error(), "sha1") {
		t.Fatalf("error = %v, want a sha1 mismatch", err)
	}
	mustNotExist(t, dest)
	mustNotExist(t, dest+".part")
}

func TestDownloadWrongSizeLeavesNothing(t *testing.T) {
	data, sum := payloadAndSum()
	srv := serveBytes(t, data)
	dest := filepath.Join(t.TempDir(), "pkg.zip")

	if err := Download(context.Background(), srv.URL+"/pkg.zip", dest, int64(len(data))-1, sum, nil); err == nil {
		t.Fatal("expected a size error")
	}
	mustNotExist(t, dest)
	mustNotExist(t, dest+".part")
}

func TestDownloadHTTPErrorLeavesNothing(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	dest := filepath.Join(t.TempDir(), "pkg.zip")

	err := Download(context.Background(), srv.URL+"/missing.zip", dest, 10, strings.Repeat("a", 40), nil)
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("error = %v, want a 404", err)
	}
	mustNotExist(t, dest)
	mustNotExist(t, dest+".part")
}

func TestDownloadRejectsMissingExpectations(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "pkg.zip")
	if err := Download(context.Background(), "http://127.0.0.1:1/x", dest, 0, "abc", nil); err == nil {
		t.Error("size 0 must be rejected before any request")
	}
	if err := Download(context.Background(), "http://127.0.0.1:1/x", dest, 10, "", nil); err == nil {
		t.Error("empty sha1 must be rejected before any request")
	}
	mustNotExist(t, dest+".part")
}

func TestDownloadCancelledBeforeStart(t *testing.T) {
	data, sum := payloadAndSum()
	srv := serveBytes(t, data)
	dest := filepath.Join(t.TempDir(), "pkg.zip")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := Download(ctx, srv.URL+"/pkg.zip", dest, int64(len(data)), sum, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	mustNotExist(t, dest)
	mustNotExist(t, dest+".part")
}

func TestDownloadCancelledMidStream(t *testing.T) {
	data, sum := payloadAndSum()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "280000")
		w.Write(data[:1024])
		w.(http.Flusher).Flush()
		// Stall until the client gives up, so the transfer can only end by cancellation.
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(srv.Close)
	dest := filepath.Join(t.TempDir(), "pkg.zip")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := Download(ctx, srv.URL+"/pkg.zip", dest, int64(len(data)), sum, func(done, total int64) {
		if done > 0 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	mustNotExist(t, dest)
	mustNotExist(t, dest+".part")
}

func TestEnoughSpace(t *testing.T) {
	dir := t.TempDir()
	free, err := FreeBytes(dir)
	if err != nil {
		t.Fatal(err)
	}
	if free <= 0 {
		t.Fatalf("FreeBytes = %d, want > 0", free)
	}
	// A path that does not exist yet is measured on its nearest parent.
	if _, err := FreeBytes(filepath.Join(dir, "not", "yet")); err != nil {
		t.Fatalf("FreeBytes on missing path: %v", err)
	}
	ok, err := EnoughSpace(dir, 1)
	if err != nil || !ok {
		t.Errorf("EnoughSpace(1) = %v, %v; want true", ok, err)
	}
	ok, err = EnoughSpace(dir, math.MaxInt64/2)
	if err != nil || ok {
		t.Errorf("EnoughSpace(huge) = %v, %v; want false", ok, err)
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
