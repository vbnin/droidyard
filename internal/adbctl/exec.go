package adbctl

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// BoundedRunner is an optional extension of Runner. A runner that implements it
// keeps memory bounded for a command that prints without limit: it keeps only
// the first headMax bytes of stdout as head and the last tailMax bytes as tail.
// When total > headMax+tailMax the two do not overlap and the bytes between
// them are dropped. When total <= headMax+tailMax, head+tail is the whole
// stdout. total counts every byte seen. killed is true when the process was
// stopped because total went over killAfter. err is nil in that case, because
// the stop is the answer, not a failure. A killAfter below zero never stops
// the process. Exec uses this path when it can; other runners keep the plain
// Run path.
type BoundedRunner interface {
	RunBounded(ctx context.Context, serial string, headMax, tailMax int, killAfter int64, args ...string) (head, tail string, total int64, killed bool, err error)
}

// execKillAfter is the stdout size at which Exec stops a command. It is a var
// so tests can shrink it. Above it the command is not a normal shell output.
var execKillAfter int64 = 256 << 20

// execHeadMax is how much of the head Exec keeps. It is the output cap plus
// utf8.UTFMax bytes of slack, so truncate can always step back to a rune
// boundary inside the kept head.
const execHeadMax = maxOutputBytes + utf8.UTFMax

// execTailMax keeps enough of the end of the output for the exit marker and
// the newline after it.
const execTailMax = 4096

// SplitHeadTail cuts s the way RunBounded reports it: the first headMax bytes
// and the last tailMax bytes. The two never overlap, and bytes between them
// are dropped only when s is longer than headMax+tailMax.
func SplitHeadTail(s string, headMax, tailMax int) (head, tail string) {
	n := len(s)
	hi := min(headMax, n)
	ti := max(hi, n-tailMax)
	return s[:hi], s[ti:]
}

const (
	// exitMarker is echoed after the user's command so the remote exit code
	// can be read back from adb's stdout.
	exitMarker      = "__DY_EXIT__"
	maxCommandBytes = 64 << 10
	maxOutputBytes  = 1 << 20
	defaultTimeout  = 120 * time.Second
	maxTimeout      = 1800 * time.Second
)

// ExecResult is the outcome of one remote shell command.
type ExecResult struct {
	Output     string
	ExitCode   int
	TimedOut   bool
	Truncated  bool
	DurationMs int64
}

// Exec runs command in the device shell with adb shell. A non-zero remote exit
// code is reported in ExitCode and is not an error. When the timeout expires,
// TimedOut is set, ExitCode is -1 and the error is nil. A timeout of zero or
// less means 120 s, and anything above 30 minutes is cut to 30 minutes.
func (c *Client) Exec(ctx context.Context, command string, timeout time.Duration) (ExecResult, error) {
	if c.R == nil {
		return ExecResult{ExitCode: -1}, errors.New("adbctl: no runner")
	}
	if strings.TrimSpace(command) == "" {
		return ExecResult{ExitCode: -1}, errors.New("adbctl: empty command")
	}
	if len(command) > maxCommandBytes {
		return ExecResult{ExitCode: -1}, fmt.Errorf("adbctl: command is %d bytes, limit is %d", len(command), maxCommandBytes)
	}
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	timeout = min(timeout, maxTimeout)

	start := time.Now()
	res, err := c.exec(ctx, command, timeout)
	res.DurationMs = time.Since(start).Milliseconds()
	return res, err
}

// exec runs the already validated command. The timeout is applied here.
func (c *Client) exec(ctx context.Context, command string, timeout time.Duration) (ExecResult, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// The command runs in a subshell so that an `exit N` inside it ends only the
	// subshell. The marker is then echoed by the outer shell, which still runs.
	res := ExecResult{ExitCode: -1}
	var raw string
	var dropped int64 // bytes of stdout not kept in raw
	var err error
	if br, ok := c.R.(BoundedRunner); ok {
		var head, tail string
		var total int64
		var killed bool
		head, tail, total, killed, err = br.RunBounded(cctx, c.Serial, execHeadMax, execTailMax,
			execKillAfter, "shell", wrapCommand(command))
		if killed {
			res.Output, _ = truncate(head)
			res.Truncated = true
			return res, fmt.Errorf("adbctl: output exceeded %d MiB; the command was stopped", execKillAfter>>20)
		}
		// head+tail is the whole output unless bytes were dropped between them.
		// The exit marker is the last thing adb prints, so it is in the tail.
		raw = head + tail
		dropped = total - int64(len(head)) - int64(len(tail))
	} else {
		raw, err = c.R.Run(cctx, c.Serial, "shell", wrapCommand(command))
	}

	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
		body, _, _, _ := splitMarker(raw)
		res.Output, res.Truncated = truncate(body)
		res.Truncated = res.Truncated || dropped > 0
		return res, nil
	}

	// Bytes dropped from the middle are output the caller never sees, so the
	// result is truncated even when the kept part is short.
	droppedOutput := dropped > 0
	body, code, found, perr := splitMarker(raw)
	if perr != nil {
		res.Output, res.Truncated = truncate(raw)
		res.Truncated = res.Truncated || droppedOutput
		return res, perr
	}
	if !found {
		res.Output, res.Truncated = truncate(raw)
		res.Truncated = res.Truncated || droppedOutput
		if err != nil {
			return res, fmt.Errorf("adbctl: adb shell: %w", err)
		}
		return res, errors.New("adbctl: exit marker missing from adb output")
	}
	// The marker was read from the full output before truncation, so the exit
	// code survives even when the output is capped or the middle was dropped.
	res.Output, res.Truncated = truncate(body)
	res.Truncated = res.Truncated || droppedOutput
	res.ExitCode = code
	return res, nil
}

// wrapCommand builds the single shell argument sent to adb shell: the user's
// command inside a subshell, then the exit marker with the subshell's status.
func wrapCommand(command string) string {
	return "(\n" + command + "\n)\necho " + exitMarker + "$?"
}

// splitMarker returns the output before the last exit marker and the exit code
// that follows it. found is false when there is no marker. The last marker is
// used so that command output containing the marker text does not confuse the
// parse.
func splitMarker(raw string) (body string, code int, found bool, err error) {
	i := strings.LastIndex(raw, exitMarker)
	if i < 0 {
		return raw, -1, false, nil
	}
	digits := raw[i+len(exitMarker):]
	n := 0
	for n < len(digits) && digits[n] >= '0' && digits[n] <= '9' {
		n++
	}
	code, err = strconv.Atoi(digits[:n])
	if err != nil {
		return raw[:i], -1, false, fmt.Errorf("adbctl: no exit code after %s", exitMarker)
	}
	return raw[:i], code, true, nil
}

// truncate caps s at maxOutputBytes without splitting a UTF-8 sequence.
func truncate(s string) (string, bool) {
	if len(s) <= maxOutputBytes {
		return s, false
	}
	cut := maxOutputBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}
