package server

import (
	"encoding/json"

	"droidyard"
)

// agentGuide is GET /api/agent/guide. It is written for an AI agent that has
// been given an agent token. Plain words, no marketing.
const agentGuide = `# DroidYard agent guide

## What DroidYard is

DroidYard runs Android emulators (Android virtual devices, AVDs) on one Mac.
Every device is a real Android emulator with its own data. You can create a
device from a template the owner has allowed you to use, run shell commands on
it, read its screen and log, and destroy it when you are done.

## Who you are

You hold an agent token. Your name is the token name. You see and change only
the devices you created yourself. Every other device is invisible to you.

## The flow

1. GET /api/agent/info
   Read your name, the templates you may use, the limits and the free slots.
2. POST /api/agent/devices
   Create a device from a template. Body: {"template","label","ttlMinutes",
   "headless","wait"}. With wait true (the default) the answer comes once the
   device is ready (201). With wait false you get 202 at once and the device
   boots in the background. 409 capacity means no free slot (see freeSlots).
   504 timeout means the device is still booting: it is kept, so check it.
3. GET /api/agent/devices/{name}/wait?timeoutSec=120
   Long poll until the device is ready or has failed. Answers the view.
4. POST /api/agent/devices/{name}/exec
   Run a shell command on the device. Body: {"command","timeoutSec","cwd",
   "env"}. timeoutSec is 1 to 1800, default 120. cwd is an absolute path on the
   device. env is a map of variable names to values. Every exec is a fresh
   adb shell on the Android emulator: nothing you set in one exec (a variable, a
   working directory) carries over to the next one. Pass cwd and env on each
   call. The answer is {"output","exitCode","timedOut","truncated","durationMs"}.
   A command that exits with a non-zero code is not an error: read exitCode.
5. GET /api/agent/devices/{name}/screenshot
   The screen as image/png.
6. GET /api/agent/devices/{name}/logcat?lines=200
   The last lines of the device log as plain text. lines is 1 to 2000,
   default 200.
7. POST /api/agent/devices/{name}/extend
   Body: {"ttlMinutes"}. Sets the lease to end that many minutes from now. See
   Leases below.
8. DELETE /api/agent/devices/{name}
   Stop the device if it runs, then delete it and its AVD files. The answer is
   {"deleted":true,"name"}. If the device does not stop within 60 seconds the
   answer is 504 timeout: the device is still there, with its lease, so try
   again later.

GET /api/agent/devices lists your devices. GET /api/agent/devices/{name} gives
one device. GET /api/agent/openapi.json describes every agent route in OpenAPI
form. GET /api/agent/guide gives this guide again. Each device view has phase (booting, ready, failed or stopped),
state, adbSerial, leaseExpires and secondsLeft.

## Leases

A device you create has a lease. The lease runs out after a set time (see
defaultLeaseMinutes and maxLeaseMinutes in /api/agent/info). When it runs out,
DroidYard stops and deletes the device. Only devices that have a lease are ever
deleted this way. Extend a lease before it ends if you still need the device.
A lease that has already ended cannot be extended: the answer is 409 conflict,
and the device is gone or on its way out. Deleting a device with DELETE ends its
lease with it.

A device that fails to start stays, with its lease, until the lease runs out.
Destroy it sooner if you do not need it.

## Limits

- maxRunning: how many devices may run at once on this Mac.
- freeSlots: how many more devices may start now. Creating a device needs a
  free slot. If there are none, wait or destroy one of yours.
- maxLeaseMinutes: the longest lease you can ask for. A longer ttlMinutes is
  cut to this value. A ttlMinutes of zero or less, or none, gives the default.
- execTimeoutDefaultSec (120) and execTimeoutMaxSec (1800): the time one exec
  may run.
- outputMaxBytes (1048576): the most output one exec returns. Longer output is
  cut and marked as truncated.
- A command is at most 64 KiB. The env has at most 32 variables.

## Errors

Every error answer is JSON: {"error": "text", "code": "code"}. The codes are:

- unauthorized: the agent token is missing, wrong or revoked, or too many
  wrong tokens came from this address. A locked address gets 429 with a
  Retry-After header. Wait, then try again.
- agent_api_disabled: the owner has switched agent access off in Configuration.
  Ask the owner. Do not retry in a loop.
- bad_request: the request is not valid. Read the error text.
- not_found: the device or template does not exist, or it is not yours.
- forbidden: the action is not allowed for you, for example a template the
  owner has not approved.
- conflict: the device is in a state that does not allow the action, or a
  lease has already ended.
- capacity: no free slot. See freeSlots.
- not_ready: the device is not running yet. Wait, then try again.
- timeout: the step took too long. The device may still be fine: check it.
- internal: DroidYard or adb failed. Read the error text.

## Good habits

- Check freeSlots before you create a device.
- Destroy the devices you no longer need. They use memory and disk on the Mac.
- Read the error code first, then the text.
- Do not guess tokens. Use only the token the owner gave you.
`

// agentOpenAPI describes the agent routes as an OpenAPI 3.0 document. It is
// built at request time so it carries the server version.
func agentOpenAPI() []byte {
	ref := func(name string) map[string]any {
		return map[string]any{"$ref": "#/components/schemas/" + name}
	}
	jsonOf := func(schema map[string]any) map[string]any {
		return map[string]any{"application/json": map[string]any{"schema": schema}}
	}
	prop := func(typ string) map[string]any { return map[string]any{"type": typ} }
	obj := func(props map[string]any, required ...string) map[string]any {
		s := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			s["required"] = required
		}
		return s
	}
	deviceSchema := obj(map[string]any{
		"name":         prop("string"),
		"id":           prop("string"),
		"phase":        map[string]any{"type": "string", "enum": []string{"booting", "ready", "failed", "stopped"}},
		"state":        prop("string"),
		"serial":       prop("string"),
		"adbSerial":    map[string]any{"type": "string", "description": "emulator-<port> while the device runs or starts, else empty"},
		"leaseExpires": map[string]any{"type": "string", "format": "date-time"},
		"secondsLeft":  map[string]any{"type": "integer", "minimum": 0},
		"template":     prop("string"),
		"image":        prop("string"),
		"error":        prop("string"),
	})
	errorSchema := obj(map[string]any{
		"error": prop("string"),
		"code": map[string]any{
			"type": "string",
			"enum": []string{
				"unauthorized", "agent_api_disabled", "bad_request", "not_found",
				"forbidden", "conflict", "capacity", "not_ready", "timeout", "internal",
			},
		},
	}, "error", "code")
	schemas := map[string]any{
		"Error":  errorSchema,
		"Device": deviceSchema,
		"DeviceList": obj(map[string]any{
			"devices": map[string]any{"type": "array", "items": ref("Device")},
		}, "devices"),
		"Info": obj(map[string]any{
			"you":       prop("string"),
			"templates": map[string]any{"type": "array", "items": obj(map[string]any{"name": prop("string"), "image": prop("string"), "imageLabel": prop("string"), "ramMB": prop("integer"), "diskGB": prop("integer"), "state": prop("string")})},
			"limits":    obj(map[string]any{"maxLeaseMinutes": prop("integer"), "defaultLeaseMinutes": prop("integer"), "maxRunning": prop("integer"), "freeSlots": prop("integer"), "execTimeoutDefaultSec": prop("integer"), "execTimeoutMaxSec": prop("integer"), "outputMaxBytes": prop("integer")}),
			"guide":     prop("string"),
			"openapi":   prop("string"),
		}),
		"CreateRequest": obj(map[string]any{
			"template":   prop("string"),
			"label":      map[string]any{"type": "string", "maxLength": agentLabelMax, "description": "letters, digits, dash and underscore are kept"},
			"ttlMinutes": map[string]any{"type": "integer", "description": "lease length; a missing or zero value gives the default, a value above the max is cut to the max"},
			"headless":   prop("boolean"),
			"wait":       map[string]any{"type": "boolean", "default": true},
		}, "template"),
		"ExecRequest": obj(map[string]any{
			"command":    map[string]any{"type": "string", "maxLength": agentCommandMax},
			"timeoutSec": map[string]any{"type": "integer", "minimum": 1, "maximum": agentExecTimeoutMaxSec, "default": agentExecTimeoutDefaultSec},
			"cwd":        map[string]any{"type": "string", "description": "absolute path on the device"},
			"env":        map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "maxProperties": agentEnvMaxVars},
		}, "command"),
		"ExecResult": obj(map[string]any{
			"output":     prop("string"),
			"exitCode":   prop("integer"),
			"timedOut":   prop("boolean"),
			"truncated":  prop("boolean"),
			"durationMs": prop("integer"),
		}),
		"ExtendRequest": obj(map[string]any{
			"ttlMinutes": prop("integer"),
		}),
		"Deleted": obj(map[string]any{
			"deleted": prop("boolean"),
			"name":    prop("string"),
		}, "deleted", "name"),
	}

	secured := []map[string][]string{{"agentToken": {}}}
	name := map[string]any{"name": "name", "in": "path", "required": true, "schema": prop("string")}
	failure := func(desc string) map[string]any {
		return map[string]any{"description": desc, "content": jsonOf(ref("Error"))}
	}
	// withErrors adds the answers every agent route can give, plus the ones the
	// route lists in extra (code to description).
	withErrors := func(ok map[string]any, extra map[string]string) map[string]any {
		out := map[string]any{}
		for code, v := range ok {
			out[code] = v
		}
		common := map[string]string{
			"401": "The agent token is missing, wrong or revoked (code unauthorized).",
			"403": "Agent access is switched off (code agent_api_disabled), or the template is not approved (code forbidden).",
			"429": "Too many wrong tokens from this address (code unauthorized). See Retry-After.",
		}
		for code, desc := range common {
			out[code] = failure(desc)
		}
		for code, desc := range extra {
			out[code] = failure(desc)
		}
		return out
	}
	notFound := map[string]string{"404": "No device of yours has this name (code not_found)."}
	merge := func(maps ...map[string]string) map[string]string {
		out := map[string]string{}
		for _, m := range maps {
			for k, v := range m {
				out[k] = v
			}
		}
		return out
	}
	op := func(summary string, params []any, body map[string]any, responses map[string]any) map[string]any {
		o := map[string]any{"summary": summary, "security": secured, "responses": responses}
		if len(params) > 0 {
			o["parameters"] = params
		}
		if body != nil {
			o["requestBody"] = map[string]any{"required": true, "content": jsonOf(body)}
		}
		return o
	}
	okJSON := func(desc string, schema map[string]any) map[string]any {
		return map[string]any{"description": desc, "content": jsonOf(schema)}
	}
	paths := map[string]any{
		"/api/agent/info": map[string]any{
			"get": op("Your name, the templates you may use, the limits and the free slots", nil, nil,
				withErrors(map[string]any{"200": okJSON("The agent info.", ref("Info"))}, nil)),
		},
		"/api/agent/guide": map[string]any{
			"get": op("The agent guide, as markdown", nil, nil,
				withErrors(map[string]any{"200": map[string]any{"description": "The guide.", "content": map[string]any{"text/markdown": map[string]any{"schema": prop("string")}}}}, nil)),
		},
		"/api/agent/openapi.json": map[string]any{
			"get": op("This document", nil, nil,
				withErrors(map[string]any{"200": map[string]any{"description": "The OpenAPI document.", "content": map[string]any{"application/json": map[string]any{"schema": prop("object")}}}}, nil)),
		},
		"/api/agent/devices": map[string]any{
			"get": op("The devices you lease", nil, nil,
				withErrors(map[string]any{"200": okJSON("Your devices.", ref("DeviceList"))}, nil)),
			"post": op("Clone an approved template, lease the clone and start it", nil, ref("CreateRequest"),
				withErrors(map[string]any{
					"201": okJSON("The device is ready (wait true).", ref("Device")),
					"202": okJSON("The device is booting (wait false).", ref("Device")),
				}, merge(map[string]string{
					"400": "Bad input (code bad_request).",
					"404": "No device with the template's name (code not_found).",
					"409": "The template is not stopped (code conflict), or no free slot (code capacity).",
					"500": "The device failed to start, or the lease could not be saved (code internal). A failed start keeps the device; a failed lease save deletes the clone.",
					"504": "The device is not ready within 180 s (code timeout). The device is kept.",
				}))),
		},
		"/api/agent/devices/{name}": map[string]any{
			"get": op("One device you lease", []any{name}, nil,
				withErrors(map[string]any{"200": okJSON("The device.", ref("Device"))}, notFound)),
			"delete": op("Stop the device if it runs, then delete it and its AVD", []any{name}, nil,
				withErrors(map[string]any{"200": okJSON("Deleted.", ref("Deleted"))}, merge(notFound, map[string]string{
					"409": "The device is busy (code conflict).",
					"500": "Stop or delete failed (code internal).",
					"504": "The device did not stop within 60 s (code timeout). It is kept, with its lease.",
				}))),
		},
		"/api/agent/devices/{name}/wait": map[string]any{
			"get": op("Long poll until the device is ready or failed", []any{
				name,
				map[string]any{"name": "timeoutSec", "in": "query", "required": false, "schema": map[string]any{"type": "integer", "minimum": 1, "maximum": agentWaitMaxSec, "default": agentWaitDefaultSec}},
			}, nil, withErrors(map[string]any{"200": okJSON("The device as last seen (ready, failed or the timeout).", ref("Device"))}, merge(notFound, map[string]string{
				"400": "timeoutSec is not a whole number from 1 to 300 (code bad_request).",
			}))),
		},
		"/api/agent/devices/{name}/exec": map[string]any{
			"post": op("Run a shell command on a running device (a fresh adb shell)", []any{name}, ref("ExecRequest"),
				withErrors(map[string]any{"200": okJSON("The result. A non-zero exitCode is not an error.", ref("ExecResult"))}, merge(notFound, map[string]string{
					"400": "Bad input: command, timeoutSec, cwd or env (code bad_request).",
					"409": "The device is not running yet (code not_ready).",
					"502": "adb failed (code internal).",
				}))),
		},
		"/api/agent/devices/{name}/extend": map[string]any{
			"post": op("Set the lease to end ttlMinutes from now", []any{name}, ref("ExtendRequest"),
				withErrors(map[string]any{"200": okJSON("The device.", ref("Device"))}, merge(notFound, map[string]string{
					"409": "The lease has already ended (code conflict).",
				}))),
		},
		"/api/agent/devices/{name}/screenshot": map[string]any{
			"get": op("The screen as PNG", []any{name}, nil,
				withErrors(map[string]any{"200": map[string]any{"description": "The screen.", "content": map[string]any{"image/png": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}}}}, merge(notFound, map[string]string{
					"409": "The device is not running yet (code not_ready).",
					"502": "adb failed (code internal).",
				}))),
		},
		"/api/agent/devices/{name}/logcat": map[string]any{
			"get": op("The last lines of the device log", []any{
				name,
				map[string]any{"name": "lines", "in": "query", "required": false, "schema": map[string]any{"type": "integer", "minimum": 1, "maximum": agentLogcatMax, "default": agentLogcatDefault}},
			}, nil, withErrors(map[string]any{"200": map[string]any{"description": "The log.", "content": map[string]any{"text/plain": map[string]any{"schema": prop("string")}}}}, merge(notFound, map[string]string{
				"400": "lines is not a whole number from 1 to 2000 (code bad_request).",
				"409": "The device is not running yet (code not_ready).",
				"502": "logcat failed (code internal).",
				"504": "logcat did not finish within 20 s (code timeout).",
			}))),
		},
	}

	doc := map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title":       "DroidYard agent API",
			"version":     droidyard.Version,
			"description": "Routes for AI agents. Send the agent token as a Bearer header. The guide is at /api/agent/guide.",
		},
		"paths": paths,
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"agentToken": map[string]any{
					"type":        "http",
					"scheme":      "bearer",
					"description": "An agent token (da_...) from the owner. The dashboard token is not accepted.",
				},
			},
			"schemas": schemas,
		},
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		// Only maps of strings and numbers are marshalled: this cannot fail.
		panic(err)
	}
	return out
}
