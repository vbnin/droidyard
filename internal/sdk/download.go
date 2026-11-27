package sdk

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Download fetches rawURL into dest. The bytes go to dest+".part" first. On
// success the size and SHA-1 are checked and the file is renamed to dest. On
// any failure, or when ctx is cancelled, the .part file is removed.
func Download(ctx context.Context, rawURL, dest string, size int64, sha1hex string, progress func(done, total int64)) error {
	return download(ctx, http.DefaultClient, rawURL, dest, size, sha1hex, progress)
}

func download(ctx context.Context, hc *http.Client, rawURL, dest string, size int64, sha1hex string, progress func(done, total int64)) error {
	if size <= 0 {
		return fmt.Errorf("download %s: expected size is required", rawURL)
	}
	if sha1hex == "" {
		return fmt.Errorf("download %s: expected sha1 is required", rawURL)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}

	part := dest + ".part"
	if err := fetchToFile(ctx, hc, rawURL, part, size, sha1hex, progress); err != nil {
		os.Remove(part)
		return err
	}
	if err := ctx.Err(); err != nil {
		os.Remove(part)
		return err
	}
	if err := os.Rename(part, dest); err != nil {
		os.Remove(part)
		return err
	}
	return nil
}

func fetchToFile(ctx context.Context, hc *http.Client, rawURL, part string, size int64, sha1hex string, progress func(done, total int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", rawURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s", rawURL, resp.Status)
	}

	f, err := os.Create(part)
	if err != nil {
		return err
	}
	h := sha1.New()
	t := &tracker{ctx: ctx, total: size, fn: progress}
	// Reading at most size+1 bytes stops a server that sends too much.
	n, copyErr := t.copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, size+1))
	closeErr := f.Close()
	if copyErr != nil {
		return fmt.Errorf("download %s: %w", rawURL, copyErr)
	}
	if closeErr != nil {
		return closeErr
	}
	if n != size {
		return fmt.Errorf("download %s: got %d bytes, want %d", rawURL, n, size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, sha1hex) {
		return fmt.Errorf("download %s: sha1 %s, want %s", rawURL, got, sha1hex)
	}
	return nil
}

// tracker copies data, reports progress and stops when ctx is cancelled.
type tracker struct {
	ctx   context.Context
	done  int64
	total int64
	fn    func(done, total int64)
}

func (t *tracker) copy(w io.Writer, r io.Reader) (int64, error) {
	buf := make([]byte, 64<<10)
	var n int64
	for {
		if err := t.ctx.Err(); err != nil {
			return n, err
		}
		m, rerr := r.Read(buf)
		if m > 0 {
			if _, werr := w.Write(buf[:m]); werr != nil {
				return n, werr
			}
			n += int64(m)
			t.done += int64(m)
			if t.fn != nil {
				t.fn(t.done, t.total)
			}
		}
		if rerr == io.EOF {
			return n, nil
		}
		if rerr != nil {
			return n, rerr
		}
	}
}

// FreeBytes returns the space available to unprivileged users on the volume
// that holds path. If path does not exist yet, its nearest existing parent is
// used.
func FreeBytes(path string) (int64, error) {
	p := path
	for {
		if _, err := os.Stat(p); err == nil {
			break
		}
		parent := filepath.Dir(p)
		if parent == p {
			break
		}
		p = parent
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(p, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

// EnoughSpace reports whether the volume holding path has at least 1.5 times
// need bytes free.
func EnoughSpace(path string, need int64) (bool, error) {
	free, err := FreeBytes(path)
	if err != nil {
		return false, err
	}
	return float64(free) >= float64(need)*1.5, nil
}
