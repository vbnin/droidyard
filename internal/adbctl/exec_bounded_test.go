package adbctl

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

// boundedRunner is a fake BoundedRunner. It serves stream as the full stdout,
// cut the way the real runner cuts it. When killed is set it reports a kill
// instead. It records the arguments Exec passed.
type boundedRunner struct {
	stream  string
	killed  bool
	headMax int
	tailMax int
	kill    int64
}

func (b *boundedRunner) Run(context.Context, string, ...string) (string, error) {
	return b.stream, nil
}

func (b *boundedRunner) RunBounded(_ context.Context, _ string, headMax, tailMax int, killAfter int64, _ ...string) (string, string, int64, bool, error) {
	b.headMax, b.tailMax, b.kill = headMax, tailMax, killAfter
	if b.killed {
		head, _ := SplitHeadTail(b.stream, headMax, tailMax)
		return head, "", int64(len(b.stream)), true, nil
	}
	head, tail := SplitHeadTail(b.stream, headMax, tailMax)
	return head, tail, int64(len(b.stream)), false, nil
}

func TestSplitHeadTail(t *testing.T) {
	cases := []struct {
		s                string
		headMax, tailMax int
		head, tail       string
	}{
		{"", 3, 4, "", ""},
		{"abc", 3, 4, "abc", ""},
		{"abcdef", 3, 4, "abc", "def"},      // no gap, no overlap
		{"abcdefgh", 3, 4, "abc", "efgh"},   // "d" dropped
		{"abcdefghij", 3, 4, "abc", "ghij"}, // "def" dropped
		{"abcdef", 10, 4, "abcdef", ""},     // head longer than s
	}
	for _, tc := range cases {
		head, tail := SplitHeadTail(tc.s, tc.headMax, tc.tailMax)
		if head != tc.head || tail != tc.tail {
			t.Errorf("SplitHeadTail(%q, %d, %d) = %q, %q; want %q, %q",
				tc.s, tc.headMax, tc.tailMax, head, tail, tc.head, tc.tail)
		}
	}
}

func TestExecBoundedKeepsExitCodeWhenMiddleIsDropped(t *testing.T) {
	// 3 MiB of output: the middle is dropped, the marker in the tail survives.
	stream := strings.Repeat("x", 3<<20) + "\n__DY_EXIT__7\n"
	b := &boundedRunner{stream: stream}
	res, err := New(b, "S").Exec(context.Background(), "cmd", 0)
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if res.ExitCode != 7 {
		t.Errorf("ExitCode = %d, want 7", res.ExitCode)
	}
	if !res.Truncated || len(res.Output) != maxOutputBytes {
		t.Errorf("Truncated = %v, len = %d; want true, %d", res.Truncated, len(res.Output), maxOutputBytes)
	}
	if b.headMax != maxOutputBytes+utf8.UTFMax || b.tailMax != 4096 {
		t.Errorf("RunBounded sizes = %d, %d", b.headMax, b.tailMax)
	}
	if b.kill != execKillAfter {
		t.Errorf("killAfter = %d, want %d", b.kill, execKillAfter)
	}
}

func TestExecBoundedSmallOutputIsWhole(t *testing.T) {
	b := &boundedRunner{stream: "ok\n__DY_EXIT__0\n"}
	res, err := New(b, "S").Exec(context.Background(), "cmd", 0)
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if res.Output != "ok\n" || res.ExitCode != 0 || res.Truncated {
		t.Errorf("result = %+v", res)
	}
}

func TestExecBoundedKilledIsAnErrorWithExitMinusOne(t *testing.T) {
	old := execKillAfter
	execKillAfter = 123
	t.Cleanup(func() { execKillAfter = old })
	b := &boundedRunner{stream: "partial output", killed: true}
	res, err := New(b, "S").Exec(context.Background(), "yes", 0)
	if err == nil || !strings.Contains(err.Error(), "output exceeded") || !strings.Contains(err.Error(), "the command was stopped") {
		t.Fatalf("Exec error = %v; want the output-exceeded error", err)
	}
	if res.ExitCode != -1 || !res.Truncated || res.Output != "partial output" {
		t.Errorf("result = %+v", res)
	}
	if b.kill != 123 {
		t.Errorf("killAfter = %d, want 123", b.kill)
	}
}
