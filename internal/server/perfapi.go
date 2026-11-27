package server

import (
	"log"
	"net/http"
	"os"
	"time"

	"droidyard/internal/perf"
)

// historyIntervalEnv shortens the history sample interval, for sandbox
// renders only (for example "2s"). It is not a setting. Unset means 60 s.
const historyIntervalEnv = "DROIDYARD_PERF_HISTORY_INTERVAL"

// newPerfHistory returns the 60 s history sampler. "Android storage" is the
// volume that holds root (the SDK and the devices).
func newPerfHistory(root string) *perf.History {
	h := perf.NewHistory(perf.SystemSource{}, func() string { return root }, nil)
	if v := os.Getenv(historyIntervalEnv); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			h.Interval = d
		} else {
			log.Printf("perf: ignoring %s=%q", historyIntervalEnv, v)
		}
	}
	return h
}

// performanceView is the header part of the GET /api/performance body. The
// JSON shape is in docs/dev/api-contract.md.
type performanceView struct {
	CPUPercent float64  `json:"cpuPercent"`
	RAMUsedGB  float64  `json:"ramUsedGB"`
	RAMTotalGB float64  `json:"ramTotalGB"`
	Pressure   string   `json:"pressure"`
	Host       hostView `json:"host"`
}

// performanceFullView adds the Performance tab data: the newest 60 s sample
// and the whole history.
type performanceFullView struct {
	performanceView
	Latest  perf.Sample   `json:"latest"`
	History []perf.Sample `json:"history"`
}

type hostView struct {
	Name  string `json:"name"`
	Model string `json:"model"`
}

// handlePerformance answers with the sampler's latest sample and the sample
// history. It never runs a shell command, so a slow tool cannot hold up the
// request. The header polls every 3 s and only needs the first five fields,
// so ?history=0 leaves out latest and history (a full history is large).
func (m *Manager) handlePerformance(w http.ResponseWriter, r *http.Request) {
	s := m.sampler.Latest()
	head := performanceView{
		CPUPercent: s.CPUPercent,
		RAMUsedGB:  s.RAMUsedGB,
		RAMTotalGB: s.RAMTotalGB,
		Pressure:   s.Pressure,
		Host:       hostView{Name: s.HostName, Model: s.HostModel},
	}
	if r.URL.Query().Get("history") == "0" {
		writeJSON(w, http.StatusOK, head)
		return
	}
	latest, history := m.perfHistory.Snapshot()
	writeJSON(w, http.StatusOK, performanceFullView{performanceView: head, Latest: latest, History: history})
}
