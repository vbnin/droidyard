package main

import (
	"fmt"
	"net/http"
	"strings"
)

// serialDevice is one entry of GET /api/devices, as the serial command reads it.
type serialDevice struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	State  string `json:"state"`
	Serial string `json:"serial"`
}

// findSerialDevice reads the device list and returns the device named or
// identified by ref. It matches resolveDevice's rules and messages.
func findSerialDevice(c *client, ref string) (serialDevice, error) {
	var reply struct {
		Devices []serialDevice `json:"devices"`
	}
	if _, err := c.do(http.MethodGet, "/api/devices", nil, &reply); err != nil {
		return serialDevice{}, err
	}
	var matches []serialDevice
	for _, d := range reply.Devices {
		if d.ID == ref || strings.EqualFold(d.Name, ref) {
			matches = append(matches, d)
		}
	}
	switch len(matches) {
	case 0:
		return serialDevice{}, fmt.Errorf("no device named or with id %q (see: droidyard list)", ref)
	case 1:
		return matches[0], nil
	default:
		return serialDevice{}, fmt.Errorf("%q matches %d devices; use the device id", ref, len(matches))
	}
}

// cmdSerial shows or sets a device's hardware serial number:
//
//	droidyard serial <device>            show the saved serial (and the reported one when running)
//	droidyard serial <device> <value>    set it; value is 6 to 20 letters or digits
//	droidyard serial <device> random     set a new random one
//
// Each emulator gets its own serial number, because all emulators of one
// version report the same default. The serial survives Wipe. A new serial
// applies at the next start.
func cmdSerial(e *env, args []string) error {
	pos, err := parseArgs(e.flags("serial"), args)
	if err != nil {
		return err
	}
	if len(pos) < 1 || len(pos) > 2 {
		return usageError{"serial needs one device name or id, and optionally a serial or random"}
	}
	if len(pos) == 2 && pos[1] == "" {
		return usageError{"serial value must not be empty: give a serial, or random"}
	}
	c, err := e.client()
	if err != nil {
		return err
	}
	d, err := findSerialDevice(c, pos[0])
	if err != nil {
		return err
	}
	if len(pos) == 1 {
		return e.showSerial(c, d)
	}
	return e.setSerial(c, d, pos[1])
}

// showSerial prints the saved serial of a device, and for a running device the
// serial the emulator reports.
func (e *env) showSerial(c *client, d serialDevice) error {
	reported := ""
	if d.State == "running" {
		var info struct {
			ReportedSerial string `json:"reportedSerial"`
		}
		if _, err := c.do(http.MethodGet, "/api/device/info?"+idQuery(d.ID), nil, &info); err != nil {
			return err
		}
		reported = info.ReportedSerial
	}
	if e.jsonOut {
		return e.emitJSON(map[string]string{"id": d.ID, "name": d.Name, "serial": d.Serial, "reportedSerial": reported})
	}
	saved := d.Serial
	if saved == "" {
		saved = "none yet: the device gets one at its next start"
	}
	fmt.Fprintf(e.out, "Serial for %s: %s\n", d.Name, saved)
	if d.State == "running" {
		if reported == "" {
			reported = "unknown: adb could not read ro.serialno"
		}
		fmt.Fprintf(e.out, "Reported by the running device: %s\n", reported)
	}
	return nil
}

// setSerial sends the new serial, or "random", to the server.
func (e *env) setSerial(c *client, d serialDevice, value string) error {
	var reply struct {
		Serial  string `json:"serial"`
		Message string `json:"message"`
	}
	raw, err := c.do(http.MethodPost, "/api/device/serial", map[string]any{"id": d.ID, "serial": value}, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	fmt.Fprintf(e.out, "Serial for %s: %s. %s\n", d.Name, reply.Serial, reply.Message)
	return nil
}
