package main

import (
	"fmt"
	"net/http"
	"strings"
)

// maxCloneCount is the most copies one clone command may ask for. The server
// enforces the same 1 to 20 limit and answers 400 outside it.
const maxCloneCount = 20

// cloneBatchReply is the 202 answer of POST /api/device/batch.
type cloneBatchReply struct {
	Batch string   `json:"batch"`
	Names []string `json:"names"`
	Count int      `json:"count"`
}

// cmdClone copies a stopped device, once or several times:
//
//	droidyard clone <source> [--name TEMPLATE] [--count N]
//
// The template may use $AUTONUM and $RAND8. Single-quote it in the shell so
// the shell does not expand them. A blank template means $RAND8 on the server.
func cmdClone(e *env, args []string) error {
	fs := e.flags("clone")
	nameTemplate := fs.String("name", "", "name template for the copies, may use $AUTONUM and $RAND8 (single-quote it)")
	count := fs.Int("count", 1, "how many copies to make, 1 to 20")
	keepSerial := fs.Bool("keep-serial", false, "give the copies the template's serial number (default: a new random one)")
	autoEnroll := fs.String("auto-enroll", "", "enrollment profile (id or Server Name) each copy runs at its first boot; the source needs a Google Play image")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if err := expectArgs(pos, 1, "clone needs one source device name or id"); err != nil {
		return err
	}
	if *count < 1 || *count > maxCloneCount {
		return usageError{fmt.Sprintf("clone --count must be from 1 to %d, got %d", maxCloneCount, *count)}
	}
	c, err := e.client()
	if err != nil {
		return err
	}
	body := map[string]any{
		"mode":         "clone",
		"source":       pos[0],
		"nameTemplate": *nameTemplate,
		"count":        *count,
		"randomSerial": !*keepSerial,
	}
	if *autoEnroll != "" {
		body["autoEnroll"] = *autoEnroll
	}
	var reply cloneBatchReply
	raw, err := c.do(http.MethodPost, "/api/device/batch", body, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	fmt.Fprintf(e.out, "Cloning %d device(s) from %s: %s. Check progress with: droidyard list\n",
		len(reply.Names), pos[0], strings.Join(reply.Names, ", "))
	return nil
}
