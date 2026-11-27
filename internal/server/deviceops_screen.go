package server

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"droidyard/internal/adbctl"
)

// screenRequest is the JSON body of the power, input and setting routes. Each
// route reads only the fields it needs. Coordinates and durations are pointers,
// so a missing one is refused instead of being read as 0.
type screenRequest struct {
	ID         string `json:"id"`
	Action     string `json:"action"`     // power
	Type       string `json:"type"`       // input: text, tap, swipe or key
	Text       string `json:"text"`       // input text
	X          *int   `json:"x"`          // tap, swipe
	Y          *int   `json:"y"`          // tap, swipe
	X2         *int   `json:"x2"`         // swipe
	Y2         *int   `json:"y2"`         // swipe
	DurationMs *int   `json:"durationMs"` // swipe
	Key        string `json:"key"`        // input key, and the setting key
	Op         string `json:"op"`         // setting: put, get or delete
	Namespace  string `json:"namespace"`  // setting: global, secure or system
	Value      string `json:"value"`      // setting put
}

// configRequest is the JSON body of POST /api/device/config. Every field is a
// pointer, so a field that is not sent is left alone.
type configRequest struct {
	ID         string  `json:"id"`
	Wifi       *bool   `json:"wifi"`
	MobileData *bool   `json:"mobileData"`
	Airplane   *bool   `json:"airplane"`
	Proxy      *string `json:"proxy"`
	Timezone   *string `json:"timezone"`
	DeviceName *string `json:"deviceName"`
}

// configResult is the outcome of one field of POST /api/device/config.
type configResult struct {
	Field string `json:"field"`
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

// configAnswer is the answer of POST /api/device/config.
type configAnswer struct {
	Results []configResult `json:"results"`
}

// configStep is one field of POST /api/device/config, ready to apply.
type configStep struct {
	field string
	apply func(ctx context.Context) error
}

// okOf turns a call that only succeeds or fails into a route run that answers
// {"ok":true}.
func okOf(run func(ctx context.Context, c *adbctl.Client) error) func(ctx context.Context, c *adbctl.Client) (any, error) {
	return func(ctx context.Context, c *adbctl.Client) (any, error) {
		if err := run(ctx, c); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	}
}

// runOnDevice is the common part of the routes in this file. It checks the id,
// finds the running device (404 or 409), runs the adb calls under timeout and
// writes the answer as JSON. An error goes through adbError: 400 when no adb
// call ran, 502 when one did.
func (m *Manager) runOnDevice(w http.ResponseWriter, r *http.Request, id string, timeout time.Duration,
	run func(ctx context.Context, c *adbctl.Client) (any, error)) {
	if id == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	c, _, err := m.adbClient(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	out, err := run(ctx, c)
	if err != nil {
		adbError(w, c, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// needInt returns the value of a coordinate or duration the route requires.
func needInt(name string, v *int) (int, error) {
	if v == nil {
		return 0, fmt.Errorf("%s is required", name)
	}
	return *v, nil
}

// handleDeviceScreenshot serves GET /api/device/screenshot?id=. The answer is the
// screen as PNG bytes. It is never cached.
func (m *Manager) handleDeviceScreenshot(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	c, _, err := m.adbClient(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), opShortTimeout)
	defer cancel()
	image, err := c.Screenshot(ctx)
	if err != nil {
		adbError(w, c, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(image)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(image)
}

// handleDevicePower serves POST /api/device/power {"id","action"}. The action is
// one of screen-off, wake, home, back, recents or reboot (adbctl.Power checks it).
func (m *Manager) handleDevicePower(w http.ResponseWriter, r *http.Request) {
	var in screenRequest
	if !readOpJSON(w, r, &in) {
		return
	}
	m.runOnDevice(w, r, in.ID, opShortTimeout, okOf(func(ctx context.Context, c *adbctl.Client) error {
		return c.Power(ctx, in.Action)
	}))
}

// handleDeviceInput serves POST /api/device/input. The type selects the call:
// "text" {text}, "tap" {x,y}, "swipe" {x,y,x2,y2,durationMs} or "key" {key}.
// Missing coordinates are refused; adbctl checks the ranges.
func (m *Manager) handleDeviceInput(w http.ResponseWriter, r *http.Request) {
	var in screenRequest
	if !readOpJSON(w, r, &in) {
		return
	}
	m.runOnDevice(w, r, in.ID, opShortTimeout, okOf(func(ctx context.Context, c *adbctl.Client) error {
		switch in.Type {
		case "text":
			return c.SendText(ctx, in.Text)
		case "tap":
			x, err := needInt("x", in.X)
			if err != nil {
				return err
			}
			y, err := needInt("y", in.Y)
			if err != nil {
				return err
			}
			return c.Tap(ctx, x, y)
		case "swipe":
			x1, err := needInt("x", in.X)
			if err != nil {
				return err
			}
			y1, err := needInt("y", in.Y)
			if err != nil {
				return err
			}
			x2, err := needInt("x2", in.X2)
			if err != nil {
				return err
			}
			y2, err := needInt("y2", in.Y2)
			if err != nil {
				return err
			}
			ms, err := needInt("durationMs", in.DurationMs)
			if err != nil {
				return err
			}
			return c.Swipe(ctx, x1, y1, x2, y2, ms)
		case "key":
			return c.Key(ctx, in.Key)
		}
		return fmt.Errorf("type must be text, tap, swipe or key, not %q", in.Type)
	}))
}

// handleDeviceSetting serves POST /api/device/setting {"id","op","namespace",
// "key","value"}. op is put ({"ok":true}), get ({"value":"..."}, "" when the
// setting is unset) or delete ({"ok":true}).
func (m *Manager) handleDeviceSetting(w http.ResponseWriter, r *http.Request) {
	var in screenRequest
	if !readOpJSON(w, r, &in) {
		return
	}
	m.runOnDevice(w, r, in.ID, opShortTimeout, func(ctx context.Context, c *adbctl.Client) (any, error) {
		switch in.Op {
		case "put":
			if err := c.PutSetting(ctx, in.Namespace, in.Key, in.Value); err != nil {
				return nil, err
			}
			return map[string]bool{"ok": true}, nil
		case "get":
			value, err := c.GetSetting(ctx, in.Namespace, in.Key)
			if err != nil {
				return nil, err
			}
			return map[string]string{"value": value}, nil
		case "delete":
			if err := c.DeleteSetting(ctx, in.Namespace, in.Key); err != nil {
				return nil, err
			}
			return map[string]bool{"ok": true}, nil
		}
		return nil, fmt.Errorf("op must be put, get or delete, not %q", in.Op)
	})
}

// handleDeviceConfig serves POST /api/device/config. It applies each field that
// is sent, in the order wifi, mobileData, airplane, proxy, timezone, deviceName.
// A failing field does not stop the others. The answer is {"results":[{field,
// ok, error}]}: 200 when at least one field was applied. When none was applied,
// it is 400 if every failure was refused before adb ran, and 502 otherwise. A
// body with no field is 400, and nothing is sent to adb.
func (m *Manager) handleDeviceConfig(w http.ResponseWriter, r *http.Request) {
	var in configRequest
	if !readOpJSON(w, r, &in) {
		return
	}
	if in.ID == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	if in.Wifi == nil && in.MobileData == nil && in.Airplane == nil &&
		in.Proxy == nil && in.Timezone == nil && in.DeviceName == nil {
		writeError(w, http.StatusBadRequest, "send at least one of wifi, mobileData, airplane, proxy, timezone, deviceName")
		return
	}
	c, _, err := m.adbClient(in.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	var steps []configStep
	if in.Wifi != nil {
		on := *in.Wifi
		steps = append(steps, configStep{"wifi", func(ctx context.Context) error { return c.SetWiFi(ctx, on) }})
	}
	if in.MobileData != nil {
		on := *in.MobileData
		steps = append(steps, configStep{"mobileData", func(ctx context.Context) error { return c.SetMobileData(ctx, on) }})
	}
	if in.Airplane != nil {
		on := *in.Airplane
		steps = append(steps, configStep{"airplane", func(ctx context.Context) error { return c.SetAirplane(ctx, on) }})
	}
	if in.Proxy != nil {
		hostPort := *in.Proxy
		steps = append(steps, configStep{"proxy", func(ctx context.Context) error {
			if hostPort == "" {
				return c.ClearProxy(ctx)
			}
			return c.SetProxy(ctx, hostPort)
		}})
	}
	if in.Timezone != nil {
		tz := *in.Timezone
		steps = append(steps, configStep{"timezone", func(ctx context.Context) error { return c.SetTimeZone(ctx, tz) }})
	}
	if in.DeviceName != nil {
		name := *in.DeviceName
		steps = append(steps, configStep{"deviceName", func(ctx context.Context) error { return c.SetDeviceName(ctx, name) }})
	}

	cr, _ := c.R.(*countingRunner)
	answer := configAnswer{Results: make([]configResult, 0, len(steps))}
	applied := 0
	adbRan := false
	for _, s := range steps {
		before := adbCalls(cr)
		ctx, cancel := context.WithTimeout(r.Context(), opShortTimeout)
		err := s.apply(ctx)
		cancel()
		res := configResult{Field: s.field, OK: err == nil}
		if err != nil {
			res.Error = err.Error()
			if adbCalls(cr) > before {
				adbRan = true
			}
		} else {
			applied++
		}
		answer.Results = append(answer.Results, res)
	}
	status := http.StatusOK
	if applied == 0 {
		status = http.StatusBadRequest
		if adbRan {
			status = http.StatusBadGateway
		}
	}
	writeJSON(w, status, answer)
}

// adbCalls is the number of adb calls counted so far. A nil counter counts 0.
func adbCalls(cr *countingRunner) int {
	if cr == nil {
		return 0
	}
	return cr.calls
}
