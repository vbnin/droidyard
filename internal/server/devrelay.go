package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"

	"droidyard/internal/adbctl"
	"droidyard/internal/relay"
)

// The IPv4 relay. Emulator guests have an IPv6 address but no IPv6 route, and
// Android Device Policy fails when it reaches for an IPv6 address. A device with
// the relay on gets its guest system proxy set to 10.0.2.2:<port>, which is the
// Mac as the guest sees it. The Manager owns one relay on 127.0.0.1, started
// when the first device turns it on and stopped when the last one turns it off
// (or the server stops). See docs/dev/api-contract.md, "IPv4 relay".

const (
	defaultRelayPort = 18899
	relayListenHost  = "127.0.0.1"
	relayGuestHost   = "10.0.2.2"
	envRelayPort     = "DROIDYARD_RELAY_PORT"
)

// relayControl is the part of relay.Relay the Manager uses. Tests put a fake
// behind Manager.newRelay.
type relayControl interface {
	Start(addr string) error
	Close() error
	Addr() string
	Stats() relay.Stats
}

// relayPortFromEnv reads DROIDYARD_RELAY_PORT. Unset or empty means 18899.
func relayPortFromEnv() (int, error) {
	text := os.Getenv(envRelayPort)
	if text == "" {
		return defaultRelayPort, nil
	}
	return parseRelayPort(text)
}

// parseRelayPort accepts a whole number from 1024 to 65535. The message names
// the environment variable, so a bad value is easy to find at startup.
func parseRelayPort(text string) (int, error) {
	n, err := strconv.Atoi(text)
	if err != nil || n < 1024 || n > 65535 {
		return 0, fmt.Errorf("%s is %q: use a port number from 1024 to 65535", envRelayPort, text)
	}
	return n, nil
}

// relayProxy is the guest proxy value for the relay: 10.0.2.2 and the port.
func (m *Manager) relayProxy() string {
	return relayGuestHost + ":" + strconv.Itoa(m.relayPort)
}

// newRelayCtl returns a relay that is not started. Nil newRelay means the real one.
func (m *Manager) newRelayCtl() relayControl {
	if m.newRelay != nil {
		return m.newRelay()
	}
	return relay.New()
}

// relayRunning returns the running relay, or nil.
func (m *Manager) relayRunning() relayControl {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rl
}

// ensureRelayLocked starts the relay when it is not running. The caller holds
// relayMu. A failed start leaves nothing running.
func (m *Manager) ensureRelayLocked() error {
	if m.relayRunning() != nil {
		return nil
	}
	rl := m.newRelayCtl()
	if err := rl.Start(net.JoinHostPort(relayListenHost, strconv.Itoa(m.relayPort))); err != nil {
		_ = rl.Close()
		return err
	}
	m.mu.Lock()
	m.rl = rl
	m.mu.Unlock()
	return nil
}

// releaseRelayLocked stops the relay when no device has the relay on. The
// caller holds relayMu.
func (m *Manager) releaseRelayLocked() {
	m.mu.Lock()
	inUse := false
	for _, d := range m.devices {
		if d.IPv4Relay {
			inUse = true
			break
		}
	}
	var rl relayControl
	if !inUse {
		rl, m.rl = m.rl, nil
	}
	m.mu.Unlock()
	if rl != nil {
		if err := rl.Close(); err != nil {
			log.Printf("stop the IPv4 relay: %v", err)
		}
	}
}

// closeRelay stops the relay when the server stops. It is safe to call more
// than once. Devices that still have the relay on keep the proxy setting; that
// is the documented cost of stopping DroidYard.
func (m *Manager) closeRelay() {
	m.relayMu.Lock()
	defer m.relayMu.Unlock()
	m.mu.Lock()
	rl := m.rl
	m.rl = nil
	m.mu.Unlock()
	if rl != nil {
		if err := rl.Close(); err != nil {
			log.Printf("stop the IPv4 relay: %v", err)
		}
	}
}

// startRelayAtStartup starts the relay before the saved devices are adopted,
// when any saved device has it on. If the relay cannot start, those devices lose
// the flag and are marked stale: their next boot clears the proxy, so no device
// is left pointing at a relay that is not there.
func (m *Manager) startRelayAtStartup() {
	m.mu.Lock()
	users := 0
	for _, d := range m.devices {
		if d.IPv4Relay {
			users++
		}
	}
	m.mu.Unlock()
	if users == 0 {
		return
	}
	m.relayMu.Lock()
	defer m.relayMu.Unlock()
	err := m.ensureRelayLocked()
	if err == nil {
		log.Printf("IPv4 relay listening on %s:%d for %d device(s)", relayListenHost, m.relayPort, users)
		return
	}
	log.Printf("IPv4 relay could not start on %s:%d, so %d device(s) lose the relay: %v", relayListenHost, m.relayPort, users, err)
	if cerr := m.commit(func(devs *[]Device) error {
		for i := range *devs {
			if (*devs)[i].IPv4Relay {
				(*devs)[i].IPv4Relay = false
				(*devs)[i].ProxyStale = true
			}
		}
		return nil
	}); cerr != nil {
		log.Printf("IPv4 relay: save the change: %v", cerr)
	}
}

// applyRelayProxy runs when a device finishes booting (run, restart, wipe or
// adoption). A device with the relay on gets its proxy set again, because a
// wipe clears the guest's settings. A device marked stale has its proxy cleared.
// Failures are logged, not returned: the boot has already happened.
func (m *Manager) applyRelayProxy(id string) {
	m.relayMu.Lock()
	defer m.relayMu.Unlock()
	m.mu.Lock()
	i := indexOf(m.devices, id)
	var d Device
	if i >= 0 {
		d = m.devices[i]
	}
	m.mu.Unlock()
	if i < 0 || d.State != DeviceRunning || (!d.IPv4Relay && !d.ProxyStale) {
		return
	}
	c, _, err := m.adbClient(id)
	if err != nil {
		log.Printf("device %s: relay proxy not applied: %v", d.Name, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), opShortTimeout)
	defer cancel()
	if !d.IPv4Relay {
		if err := c.ClearProxy(ctx); err != nil {
			log.Printf("device %s: clear stale proxy: %v", d.Name, err)
			return
		}
		m.updateLogged(id, func(x *Device) { x.ProxyStale = false })
		return
	}
	if err := m.ensureRelayLocked(); err != nil {
		// Without a relay the proxy must go, or the device loses its network.
		log.Printf("device %s: IPv4 relay could not start, so the relay is off for this device: %v", d.Name, err)
		cerr := c.ClearProxy(ctx)
		if cerr != nil {
			log.Printf("device %s: clear proxy: %v", d.Name, cerr)
		}
		m.updateLogged(id, func(x *Device) {
			x.IPv4Relay = false
			x.ProxyStale = cerr != nil
		})
		return
	}
	if err := c.SetProxy(ctx, m.relayProxy()); err != nil {
		log.Printf("device %s: set the relay proxy after boot: %v", d.Name, err)
	}
}

// relayRequest is the body of POST /api/device/relay.
type relayRequest struct {
	ID      string `json:"id"`
	Enabled *bool  `json:"enabled"`
}

// relayAnswer is the answer of POST /api/device/relay.
type relayAnswer struct {
	OK      bool `json:"ok"`
	Enabled bool `json:"enabled"`
	Port    int  `json:"port"`
}

// relayInfoJSON is the relay part of GET /api/device/info. Enabled is the
// device's flag. The counters come from the relay and are zero when it is not
// running.
type relayInfoJSON struct {
	Enabled   bool   `json:"enabled"`
	Running   bool   `json:"running"`
	Port      int    `json:"port"`
	Active    int    `json:"active"`
	Total     int    `json:"total"`
	Refused   int    `json:"refused"`
	LastError string `json:"lastError"`
}

// relayInfo builds the relay part of the device info.
func (m *Manager) relayInfo(enabled bool) relayInfoJSON {
	out := relayInfoJSON{Enabled: enabled, Port: m.relayPort}
	rl := m.relayRunning()
	if rl == nil {
		return out
	}
	st := rl.Stats()
	out.Running = true
	out.Active = st.Active
	out.Total = st.Total
	out.Refused = st.Refused
	out.LastError = st.LastError
	return out
}

// handleDeviceRelay serves POST /api/device/relay {"id","enabled"}. The device
// must be running. Turning the relay on starts it if needed, then sets the
// guest proxy. A bind failure is 502 and changes nothing. Turning it off clears
// the proxy and stops the relay when no other device uses it. Both are logged in
// the Activity list.
func (m *Manager) handleDeviceRelay(w http.ResponseWriter, r *http.Request) {
	var in relayRequest
	if !readOpJSON(w, r, &in) {
		return
	}
	if in.ID == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	if in.Enabled == nil {
		writeError(w, http.StatusBadRequest, "enabled is required")
		return
	}
	m.relayMu.Lock()
	defer m.relayMu.Unlock()
	c, d, err := m.adbClient(in.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), opShortTimeout)
	defer cancel()
	act := m.beginActivity(actDeviceRelay, d.Name, "")
	var status int
	if *in.Enabled {
		status, err = m.enableRelayLocked(ctx, c, in.ID)
	} else {
		status, err = m.disableRelayLocked(ctx, c, in.ID)
	}
	if err != nil {
		m.finishActivity(act, err, "")
		writeError(w, status, err.Error())
		return
	}
	word := "relay off"
	if *in.Enabled {
		word = "relay on"
	}
	m.finishActivity(act, nil, word)
	writeJSON(w, http.StatusOK, relayAnswer{OK: true, Enabled: *in.Enabled, Port: m.relayPort})
}

// enableRelayLocked turns the relay on for one device. The caller holds relayMu.
// It returns the HTTP status for the error it gives back.
func (m *Manager) enableRelayLocked(ctx context.Context, c *adbctl.Client, id string) (int, error) {
	wasRunning := m.relayRunning() != nil
	if err := m.ensureRelayLocked(); err != nil {
		return http.StatusBadGateway, fmt.Errorf("could not start the IPv4 relay on %s:%d (is the port in use?). Nothing changed.", relayListenHost, m.relayPort)
	}
	if err := c.SetProxy(ctx, m.relayProxy()); err != nil {
		if !wasRunning {
			m.releaseRelayLocked()
		}
		return http.StatusBadGateway, err
	}
	if _, err := m.update(id, func(d *Device) {
		d.IPv4Relay = true
		d.ProxyStale = false
	}); err != nil {
		// The flag was not saved, so take the proxy back off to match the state.
		if cerr := c.ClearProxy(ctx); cerr != nil {
			log.Printf("relay: undo the proxy after a failed save: %v", cerr)
		}
		if !wasRunning {
			m.releaseRelayLocked()
		}
		return statusOf(err), err
	}
	return http.StatusOK, nil
}

// disableRelayLocked turns the relay off for one device. The caller holds
// relayMu. If the proxy cannot be cleared, the flag stays on and nothing else
// changes.
func (m *Manager) disableRelayLocked(ctx context.Context, c *adbctl.Client, id string) (int, error) {
	if err := c.ClearProxy(ctx); err != nil {
		return http.StatusBadGateway, err
	}
	if _, err := m.update(id, func(d *Device) {
		d.IPv4Relay = false
		d.ProxyStale = false
	}); err != nil {
		// The state was not saved, so put the proxy back to match the flag.
		if serr := c.SetProxy(ctx, m.relayProxy()); serr != nil {
			log.Printf("relay: restore the proxy after a failed save: %v", serr)
		}
		return statusOf(err), err
	}
	m.releaseRelayLocked()
	return http.StatusOK, nil
}

// statusOf returns the HTTP status of an apiError, and 500 for any other error.
func statusOf(err error) int {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.status
	}
	return http.StatusInternalServerError
}
