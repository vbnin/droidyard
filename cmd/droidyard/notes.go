package main

import (
	"flag"
	"fmt"
	"net/http"
	"strings"
)

// notesDevice is one entry of GET /api/devices, as the notes command reads it.
// Notes and tags are left out of the JSON when empty, so both may be zero.
type notesDevice struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Notes string   `json:"notes"`
	Tags  []string `json:"tags"`
}

// findNotesDevice reads the device list and returns the device named or
// identified by ref. It matches resolveDevice's rules and messages.
func findNotesDevice(c *client, ref string) (notesDevice, error) {
	var reply struct {
		Devices []notesDevice `json:"devices"`
	}
	if _, err := c.do(http.MethodGet, "/api/devices", nil, &reply); err != nil {
		return notesDevice{}, err
	}
	var matches []notesDevice
	for _, d := range reply.Devices {
		if d.ID == ref || strings.EqualFold(d.Name, ref) {
			matches = append(matches, d)
		}
	}
	switch len(matches) {
	case 0:
		return notesDevice{}, fmt.Errorf("no device named or with id %q (see: droidyard list)", ref)
	case 1:
		return matches[0], nil
	default:
		return notesDevice{}, fmt.Errorf("%q matches %d devices; use the device id", ref, len(matches))
	}
}

// cmdNotes shows or sets a device's tags and notes:
//
//	droidyard notes <device>                            show the tags and notes
//	droidyard notes <device> --tags a,b,c               replace the tags
//	droidyard notes <device> --set TEXT                 replace the notes
//	droidyard notes <device> --clear-tags --clear-notes remove them
//
// Only the fields given are sent, so --tags alone leaves the notes as they are.
func cmdNotes(e *env, args []string) error {
	fset := e.flags("notes")
	tags := fset.String("tags", "", "comma-separated tags to set")
	text := fset.String("set", "", "notes to set")
	clearTags := fset.Bool("clear-tags", false, "remove all tags")
	clearNotes := fset.Bool("clear-notes", false, "remove the notes")
	pos, err := parseArgs(fset, args)
	if err != nil {
		return err
	}
	given := map[string]bool{}
	fset.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if len(pos) != 1 {
		return usageError{"notes needs one device name or id, and optionally --tags, --set, --clear-tags or --clear-notes"}
	}
	if given["tags"] && *clearTags {
		return usageError{"notes takes either --tags or --clear-tags, not both"}
	}
	if given["set"] && *clearNotes {
		return usageError{"notes takes either --set or --clear-notes, not both"}
	}
	setTags := given["tags"] || *clearTags
	setNotes := given["set"] || *clearNotes
	c, err := e.client()
	if err != nil {
		return err
	}
	d, err := findNotesDevice(c, pos[0])
	if err != nil {
		return err
	}
	if !setTags && !setNotes {
		return e.showNotes(d)
	}
	body := map[string]any{"id": d.ID}
	if given["tags"] {
		body["tags"] = parseTags(*tags)
	} else if *clearTags {
		body["tags"] = []string{}
	}
	if given["set"] {
		body["notes"] = *text
	} else if *clearNotes {
		body["notes"] = ""
	}
	var reply notesDevice
	raw, err := c.do(http.MethodPost, "/api/device/notes", body, &reply)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return e.emitRaw(raw)
	}
	printNotes(e, reply)
	return nil
}

// parseTags splits a comma-separated list, trims each tag and drops empty ones.
// It never returns nil: the server needs a list, so an empty one clears the tags.
func parseTags(s string) []string {
	out := []string{}
	for _, part := range strings.Split(s, ",") {
		if t := strings.TrimSpace(part); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// showNotes prints the saved tags and notes of a device, without a request.
func (e *env) showNotes(d notesDevice) error {
	if e.jsonOut {
		tags := d.Tags
		if tags == nil {
			tags = []string{}
		}
		return e.emitJSON(map[string]any{"id": d.ID, "name": d.Name, "tags": tags, "notes": d.Notes})
	}
	printNotes(e, d)
	return nil
}

// printNotes writes the tags and notes lines. "-" stands for an empty field.
func printNotes(e *env, d notesDevice) {
	tags := "-"
	if len(d.Tags) > 0 {
		tags = strings.Join(d.Tags, ", ")
	}
	notes := d.Notes
	if notes == "" {
		notes = "-"
	}
	fmt.Fprintf(e.out, "Tags: %s\nNotes: %s\n", tags, notes)
}
