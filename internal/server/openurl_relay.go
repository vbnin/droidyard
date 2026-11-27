package server

import (
	"context"
	"log"
	"net/url"
	"strings"

	"droidyard/internal/adbctl"
)

// isEnrollmentLink reports whether raw is an Android Enterprise enrollment link:
// https, the host enterprise.google.com, the path /android/enroll and a non-empty
// et value. It is the same test adbctl uses to pick the Play services intent,
// so the relay is turned on for every link that goes to enrollment.
func isEnrollmentLink(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return u.Scheme == "https" && strings.EqualFold(u.Host, "enterprise.google.com") &&
		strings.HasPrefix(u.Path, "/android/enroll") && u.Query().Get("et") != ""
}

// relayForEnrollmentLink turns the IPv4 relay on before an enrollment link is
// opened on the device. It reuses enrollRelayStep, so the relay is left alone
// when it is already on and a failure is only logged. The URL and its token are
// never logged. The caller does not hold relayMu.
func (m *Manager) relayForEnrollmentLink(ctx context.Context, c *adbctl.Client, deviceID string) {
	m.mu.Lock()
	name := ""
	if i := indexOf(m.devices, deviceID); i >= 0 {
		name = m.devices[i].Name
	}
	m.mu.Unlock()
	m.enrollRelayStep(ctx, c, deviceID, name, func(step string) {
		log.Printf("open enrollment link on %s: %s", name, step)
	})
}
