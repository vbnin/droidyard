package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// TestAddrAfterSubcommand checks that an explicit address (--addr or
// DROIDYARD_ADDR) wins over the listen address saved in state.json, wherever
// --addr is written on the command line. The saved address is a dead port, so
// a request sent there fails. The fake server must receive the request.
//
// list takes no -root flag: its data folder is the default one under HOME, and
// HOME is a temp dir here.
func TestAddrAfterSubcommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DROIDYARD_ADDR", "")
	root := filepath.Join(home, "Library", "Application Support", "DroidYard")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	saved := `{"config":{"listen":"` + freePort(t) + `"}}`
	if err := os.WriteFile(filepath.Join(root, "state.json"), []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/api/devices" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"devices":[]}`))
	}))
	defer srv.Close()

	cases := []struct {
		name string
		args []string
		env  string // DROIDYARD_ADDR for this case, empty for none
	}{
		{"list --addr URL", []string{"list", "--addr", srv.URL}, ""},
		{"list --addr=URL", []string{"list", "--addr=" + srv.URL}, ""},
		{"--addr URL list", []string{"--addr", srv.URL, "list"}, ""},
		{"list with DROIDYARD_ADDR", []string{"list"}, srv.URL},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DROIDYARD_ADDR", tc.env)
			before := hits.Load()
			var out, errOut strings.Builder
			code := run(tc.args, &out, &errOut, strings.NewReader(""))
			if code != 0 {
				t.Errorf("exit %d, stderr %q", code, errOut.String())
			}
			if hits.Load() == before {
				t.Errorf("the explicit address %s got no request; the CLI used the saved address instead", srv.URL)
			}
		})
	}
}
