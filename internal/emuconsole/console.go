// Package emuconsole is a small client for the Android emulator's telnet
// console on 127.0.0.1. The console is line based: each command is one line,
// and each reply is zero or more lines followed by "OK" or "KO: <reason>".
//
// Callers use the typed wrappers in commands.go. Do is the raw line sender
// and is unexported for command building; it validates every line it sends.
package emuconsole

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	minPort       = 5554
	maxPort       = 5682
	maxCommandLen = 300
	maxReplyBytes = 1 << 20
	okLine        = "OK"
)

// commandTimeout bounds Dial as a whole and each Do call. Tests shorten it.
var commandTimeout = 10 * time.Second

// Conn is an authenticated connection to one emulator console. Do is safe for
// concurrent use. Close may be called at any time, including during a Do.
type Conn struct {
	mu   sync.Mutex // serialises Do and guards dead
	nc   net.Conn
	r    *bufio.Reader
	dead bool // set after an I/O failure: the reply stream is out of step
}

// Dial connects to the console of the emulator on the given port and
// authenticates with the token in tokenFile (normally
// $HOME/.emulator_console_auth_token). The port must be even and in
// 5554..5682.
func Dial(ctx context.Context, port int, tokenFile string) (*Conn, error) {
	if port%2 != 0 || port < minPort || port > maxPort {
		return nil, fmt.Errorf("emuconsole: port %d is not an emulator console port (even, %d to %d)", port, minPort, maxPort)
	}
	raw, err := os.ReadFile(tokenFile)
	if err != nil {
		return nil, fmt.Errorf("emuconsole: read console token: %w", err)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return nil, fmt.Errorf("emuconsole: console token file %s is empty", tokenFile)
	}
	return dialAddr(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), token)
}

// dialAddr connects to addr, reads the banner and authenticates. Tests point
// it at a fake console on a random port.
func dialAddr(ctx context.Context, addr, token string) (*Conn, error) {
	if err := checkLine(token); err != nil {
		return nil, fmt.Errorf("emuconsole: console token: %w", err)
	}
	deadline := time.Now().Add(commandTimeout)
	dctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	var d net.Dialer
	nc, err := d.DialContext(dctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("emuconsole: connect %s: %w", addr, err)
	}
	c := &Conn{nc: nc, r: bufio.NewReader(nc)}
	// Cancelling ctx during the handshake makes the pending reads fail.
	stop := context.AfterFunc(ctx, func() { _ = nc.SetDeadline(time.Now()) })
	if err := c.handshake(token, deadline); err != nil {
		stop()
		nc.Close()
		return nil, err
	}
	stop()
	return c, nil
}

// handshake reads the banner up to "OK", then sends the auth line and waits
// for "OK" or "KO". It never includes the token in an error.
func (c *Conn) handshake(token string, deadline time.Time) error {
	if err := c.nc.SetDeadline(deadline); err != nil {
		return fmt.Errorf("emuconsole: set deadline: %w", err)
	}
	for {
		line, err := c.readLine()
		if err != nil {
			return fmt.Errorf("emuconsole: read banner: %w", err)
		}
		if line == okLine {
			break
		}
	}
	if _, err := io.WriteString(c.nc, "auth "+token+"\r\n"); err != nil {
		return fmt.Errorf("emuconsole: send auth: %w", err)
	}
	for {
		line, err := c.readLine()
		if err != nil {
			return fmt.Errorf("emuconsole: read auth reply: %w", err)
		}
		if line == okLine {
			return nil
		}
		if strings.HasPrefix(line, "KO") {
			return fmt.Errorf("emuconsole: authentication failed: %s", line)
		}
	}
}

// Close closes the connection. It does not wait for a Do in progress.
func (c *Conn) Close() error {
	return c.nc.Close()
}

// Do sends one command line and returns the reply lines before "OK", joined
// by "\n" and trimmed. A "KO" reply becomes an error that contains its text.
// The command is checked before anything is written. Each call has a
// commandTimeout deadline; after an I/O failure the connection is closed.
func (c *Conn) Do(cmd string) (string, error) {
	if err := checkCommand(cmd); err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dead {
		return "", errors.New("emuconsole: connection is closed")
	}
	if err := c.nc.SetDeadline(time.Now().Add(commandTimeout)); err != nil {
		c.fail()
		return "", fmt.Errorf("emuconsole: set deadline: %w", err)
	}
	if _, err := io.WriteString(c.nc, cmd+"\r\n"); err != nil {
		c.fail()
		return "", fmt.Errorf("emuconsole: write command: %w", err)
	}
	var lines []string
	size := 0
	for {
		line, err := c.readLine()
		if err != nil {
			c.fail()
			return "", fmt.Errorf("emuconsole: read reply: %w", err)
		}
		if line == okLine {
			return strings.TrimSpace(strings.Join(lines, "\n")), nil
		}
		if strings.HasPrefix(line, "KO") {
			return "", fmt.Errorf("emuconsole: %s", line)
		}
		size += len(line) + 1
		if size > maxReplyBytes {
			c.fail()
			return "", errors.New("emuconsole: reply is too large")
		}
		lines = append(lines, line)
	}
}

// fail marks the connection unusable and closes it. The caller holds c.mu.
func (c *Conn) fail() {
	c.dead = true
	_ = c.nc.Close()
}

func (c *Conn) readLine() (string, error) {
	s, err := c.r.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(s, "\r\n"), nil
}

// checkLine rejects control characters (below 0x20 and 0x7f), which would
// break the line protocol. It covers \r and \n.
func checkLine(s string) error {
	for i := 0; i < len(s); i++ {
		if b := s[i]; b < 0x20 || b == 0x7f {
			return fmt.Errorf("contains control character 0x%02x", b)
		}
	}
	return nil
}

// checkCommand applies checkLine and the length limit to one command line.
func checkCommand(cmd string) error {
	if len(cmd) > maxCommandLen {
		return fmt.Errorf("emuconsole: command is longer than %d bytes", maxCommandLen)
	}
	if err := checkLine(cmd); err != nil {
		return fmt.Errorf("emuconsole: command %w", err)
	}
	return nil
}
