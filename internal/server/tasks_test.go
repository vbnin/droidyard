package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// drainTaskEvents returns the task events waiting on ch, without blocking.
func drainTaskEvents(ch chan event) []Task {
	var out []Task
	for {
		select {
		case ev := <-ch:
			if ev.name != "task" {
				continue
			}
			var tk Task
			if err := json.Unmarshal(ev.data, &tk); err == nil {
				out = append(out, tk)
			}
		default:
			return out
		}
	}
}

func TestProgressEventsAreThrottled(t *testing.T) {
	m := newSDKManager(t, "")
	ch := subscribe(t, m)
	m.mu.Lock()
	m.tasks = append(m.tasks, Task{ID: "t-1", Kind: kindInstallImage, State: taskRunning})
	m.mu.Unlock()

	report := m.progressFor(&taskRun{id: "t-1"})
	start := time.Now()
	for i := 0; i <= 100; i++ {
		report("download", int64(i), 100)
	}
	elapsed := time.Since(start)

	events := drainTaskEvents(ch)
	// The first change is sent at once. The rest wait for progressInterval,
	// so a fast loop sends one event, and a slow one may send a few more.
	limit := 1 + int(elapsed/progressInterval) + 1
	if len(events) == 0 || len(events) > limit {
		t.Fatalf("got %d progress events in %v, want between 1 and %d", len(events), elapsed, limit)
	}

	m.mu.Lock()
	pct := m.tasks[0].Percent
	m.mu.Unlock()
	if pct != progressDownloadShare {
		t.Fatalf("stored percent after a full download = %d, want %d", pct, progressDownloadShare)
	}

	report("extract", 50, 100)
	report("extract", 200, 100) // over the total: clamped to 100
	m.mu.Lock()
	pct = m.tasks[0].Percent
	m.mu.Unlock()
	if pct != 100 {
		t.Fatalf("stored percent after extract overflow = %d, want 100", pct)
	}
}

func TestProgressIgnoresUnknownTotal(t *testing.T) {
	m := newSDKManager(t, "")
	m.mu.Lock()
	m.tasks = append(m.tasks, Task{ID: "t-1", State: taskRunning})
	m.mu.Unlock()

	m.progressFor(&taskRun{id: "t-1"})("download", 10, 0)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tasks[0].Percent != 0 {
		t.Fatalf("percent = %d with total 0, want unchanged 0", m.tasks[0].Percent)
	}
}

func TestFinishedTasksKeepTheLastTwenty(t *testing.T) {
	m := newSDKManager(t, "")
	m.mu.Lock()
	for i := 1; i <= 25; i++ {
		m.tasks = append(m.tasks, Task{ID: fmt.Sprintf("t-%d", i), State: taskDone})
	}
	m.tasks = append(m.tasks, Task{ID: "t-26", State: taskQueued})
	m.trimFinishedLocked()
	ids := make([]string, 0, len(m.tasks))
	for _, tk := range m.tasks {
		ids = append(ids, tk.ID)
	}
	m.mu.Unlock()

	if len(ids) != 21 || ids[0] != "t-6" || ids[len(ids)-1] != "t-26" {
		t.Fatalf("kept %v, want t-6..t-25 and the queued t-26", ids)
	}
}

func TestTasksListIsArrayWhenEmpty(t *testing.T) {
	m := newSDKManager(t, "")
	rec := call(t, m, http.MethodGet, "/api/tasks", "", nil)
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `{"tasks":[]}`) {
		t.Fatalf("body = %s, want {\"tasks\":[]}", rec.Body.String())
	}
}

// TestInstallPublishesTaskEvents checks the SSE side: a task goes queued,
// running, done, and then a state event tells clients to refetch.
func TestInstallPublishesTaskEvents(t *testing.T) {
	m := newSDKManager(t, newPrereqRepo(t, false).URL())
	writeMarker(t, m.sdkRoot, "emulator", "36.5.11")
	ch := subscribe(t, m)

	var out taskList
	decode(t, postJSON(t, m, "/api/prereq/install", `{}`, http.StatusOK), &out)
	if len(out.Tasks) != 1 {
		t.Fatalf("tasks = %+v, want only platform-tools", out.Tasks)
	}
	id := out.Tasks[0].ID

	var seen []string // states of this task, in arrival order
	deadline := time.After(10 * time.Second)
	for {
		select {
		case ev := <-ch:
			switch ev.name {
			case "task":
				var tk Task
				if err := json.Unmarshal(ev.data, &tk); err != nil {
					t.Fatal(err)
				}
				if tk.ID == id {
					seen = append(seen, tk.State)
				}
			case "state":
				if !inOrder(seen, taskQueued, taskRunning, taskDone) {
					t.Fatalf("state event came before the task went queued, running, done: %v", seen)
				}
				return
			}
		case <-deadline:
			t.Fatalf("no state event after the install; saw %v", seen)
		}
	}
}

// inOrder reports whether want appears in seen as a subsequence, in that order.
func inOrder(seen []string, want ...string) bool {
	i := 0
	for _, s := range seen {
		if i < len(want) && s == want[i] {
			i++
		}
	}
	return i == len(want)
}

// taskStepOf reads the task with this id from GET /api/tasks.
func taskStepOf(t *testing.T, m *Manager, id string) Task {
	t.Helper()
	var out taskList
	decode(t, call(t, m, http.MethodGet, "/api/tasks", "", nil), &out)
	for _, tk := range out.Tasks {
		if tk.ID == id {
			return tk
		}
	}
	t.Fatalf("task %s is not in GET /api/tasks", id)
	return Task{}
}

// TestTaskStepShowsWhileRunningAndSticks checks that a zero-total progress call
// sets the Step seen in the task list while the task runs, that a download
// progress call (total above zero) leaves the Step alone, and that the finished
// task keeps its last Step.
func TestTaskStepShowsWhileRunningAndSticks(t *testing.T) {
	m := newTestManager(t)
	ready := make(chan struct{})
	next := make(chan struct{})
	const step = "Opened the enrollment link"
	tk := m.enqueue("test", "step test", "test:step", func(ctx context.Context, progress func(string, int64, int64)) error {
		progress(step, 0, 0)
		ready <- struct{}{}
		<-next
		progress("download", 50, 100)
		ready <- struct{}{}
		<-next
		return nil
	})

	<-ready
	if got := taskStepOf(t, m, tk.ID); got.State != taskRunning || got.Step != step {
		t.Fatalf("while running: state %q step %q, want running and %q", got.State, got.Step, step)
	}
	next <- struct{}{}

	<-ready
	got := taskStepOf(t, m, tk.ID)
	if got.Step != step {
		t.Errorf("download progress changed the step to %q, want %q", got.Step, step)
	}
	if got.Percent != 45 {
		t.Errorf("download progress percent %d, want 45", got.Percent)
	}
	next <- struct{}{}

	done := waitForTask(t, m, tk.ID, taskDone)
	if done.Step != step {
		t.Errorf("finished task step %q, want it kept as %q", done.Step, step)
	}
}

// TestTaskStepIgnoresEmptyText checks that an empty step text does not clear
// the Step that was set before.
func TestTaskStepIgnoresEmptyText(t *testing.T) {
	m := newTestManager(t)
	ready := make(chan struct{})
	next := make(chan struct{})
	tk := m.enqueue("test", "empty step", "test:empty", func(ctx context.Context, progress func(string, int64, int64)) error {
		progress("first", 0, 0)
		ready <- struct{}{}
		<-next
		progress("", 0, 0)
		ready <- struct{}{}
		<-next
		return nil
	})

	<-ready
	next <- struct{}{}
	<-ready
	if got := taskStepOf(t, m, tk.ID); got.Step != "first" {
		t.Errorf("empty step text changed the step to %q, want %q", got.Step, "first")
	}
	next <- struct{}{}
	waitForTask(t, m, tk.ID, taskDone)
}
