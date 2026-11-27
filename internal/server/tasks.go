package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Task states. "queued" is reported only before a task starts.
const (
	taskQueued    = "queued"
	taskRunning   = "running"
	taskDone      = "done"
	taskError     = "error"
	taskCancelled = "cancelled"
)

// keepFinishedTasks is how many finished tasks GET /api/tasks keeps.
const keepFinishedTasks = 20

// progressInterval is the shortest gap between two progress events of one
// task, which caps them at 5 a second. The stored percent still updates.
const progressInterval = 200 * time.Millisecond

// progressDownloadShare is the share of the bar given to the download step.
// The rest goes to extraction.
const progressDownloadShare = 90

// maxJSONBody caps the size of a small JSON request body.
const maxJSONBody = 4 << 10

var (
	errTaskNotFound = errors.New("no such task")
	errTaskFinished = errors.New("task already finished")
)

// taskFunc does the work of one task. It reports progress with the same
// callback shape as sdk.Install.
type taskFunc func(ctx context.Context, progress func(step string, done, total int64)) error

// taskQueue is guarded by Manager.mu. Tasks run one at a time, in the order
// they were queued. The task list itself is Manager.tasks, and it is not saved.
type taskQueue struct {
	nextID  int
	busy    bool                // the drain goroutine is running
	pending []*taskRun          // queued, not yet started
	active  map[string]*taskRun // queued or running, by task id
}

// taskSpan is when a task was queued and when it finished. The Activity list
// reads it. Task itself carries no times. Guarded by Manager.mu.
type taskSpan struct {
	start time.Time
	end   time.Time // zero until the task finishes
}

// taskRun is the runner's private state for one task.
type taskRun struct {
	id       string
	key      string // tasks with the same key are not queued twice while active
	ctx      context.Context
	cancel   context.CancelFunc
	run      taskFunc
	lastSent time.Time // time of the last progress event sent
}

// enqueue adds a task and starts the queue if it is idle. If a queued or running
// task has the same key, that task is returned and nothing new is queued.
// The task event is published while Manager.mu is held, so events arrive in order.
func (m *Manager) enqueue(kind, label, key string, run taskFunc) Task {
	m.mu.Lock()
	defer m.mu.Unlock()

	q := &m.queue
	if q.active == nil {
		q.active = make(map[string]*taskRun)
	}
	for id, r := range q.active {
		if r.key == key {
			return m.tasks[m.taskIndexLocked(id)]
		}
	}

	q.nextID++
	id := fmt.Sprintf("t-%d", q.nextID)
	ctx, cancel := context.WithCancel(context.Background())
	r := &taskRun{id: id, key: key, ctx: ctx, cancel: cancel, run: run}
	t := Task{ID: id, Kind: kind, Label: label, State: taskQueued}
	m.tasks = append(m.tasks, t)
	if m.taskTimes == nil {
		m.taskTimes = make(map[string]taskSpan)
	}
	m.taskTimes[id] = taskSpan{start: m.now()}
	q.active[id] = r
	q.pending = append(q.pending, r)
	m.hub.Publish("task", t)

	if !q.busy {
		q.busy = true
		go m.drain()
	}
	return t
}

// drain runs queued tasks one after another until the queue is empty.
func (m *Manager) drain() {
	for {
		m.mu.Lock()
		q := &m.queue
		if len(q.pending) == 0 {
			q.busy = false
			m.mu.Unlock()
			return
		}
		r := q.pending[0]
		q.pending = q.pending[1:]
		i := m.taskIndexLocked(r.id)
		m.tasks[i].State = taskRunning
		m.hub.Publish("task", m.tasks[i])
		m.mu.Unlock()

		err := r.run(r.ctx, m.progressFor(r))
		m.finish(r, err)
	}
}

// finish records how a task ended, publishes it, and then publishes a state
// event, so clients refetch devices and prereq.
func (m *Manager) finish(r *taskRun, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	i := m.taskIndexLocked(r.id)
	t := &m.tasks[i]
	switch {
	case err == nil:
		t.State, t.Percent = taskDone, 100
	case r.ctx.Err() != nil:
		t.State = taskCancelled
	default:
		t.State, t.Error = taskError, err.Error()
	}
	r.cancel()
	delete(m.queue.active, r.id)
	m.markTaskEndLocked(r.id)

	snap := *t
	m.trimFinishedLocked()
	m.hub.Publish("task", snap)
	m.hub.Publish("state", struct{}{})
}

// progressFor returns the progress callback for a running task. It maps the
// step and byte counts to a percent: download fills 0 to 90, extract fills the
// rest. Events are throttled, but the stored percent is always current.
func (m *Manager) progressFor(r *taskRun) func(step string, done, total int64) {
	return func(step string, done, total int64) {
		if total <= 0 {
			if step != "" {
				m.setTaskStep(r, step)
			}
			return
		}
		frac := min(max(float64(done)/float64(total), 0), 1)
		pct := int(frac * progressDownloadShare)
		if step == "extract" {
			pct = progressDownloadShare + int(frac*float64(100-progressDownloadShare))
		}

		m.mu.Lock()
		defer m.mu.Unlock()
		i := m.taskIndexLocked(r.id)
		if i < 0 || m.tasks[i].State != taskRunning || m.tasks[i].Percent == pct {
			return
		}
		m.tasks[i].Percent = pct
		if !r.lastSent.IsZero() && time.Since(r.lastSent) < progressInterval {
			return
		}
		r.lastSent = time.Now()
		m.hub.Publish("task", m.tasks[i])
	}
}

// setTaskStep stores the step text of a running task and publishes the change
// at once. Steps are rare, so they skip the progress throttle. A task that is
// not running keeps the step it had.
func (m *Manager) setTaskStep(r *taskRun, step string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	i := m.taskIndexLocked(r.id)
	if i < 0 || m.tasks[i].State != taskRunning || m.tasks[i].Step == step {
		return
	}
	m.tasks[i].Step = step
	m.hub.Publish("task", m.tasks[i])
}

// cancelTask stops a task. A queued task is removed and never starts, so it
// is cancelled at once. A running task is asked to stop, and it reports
// cancelled when its work has stopped. A finished task returns errTaskFinished.
func (m *Manager) cancelTask(id string) (Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	i := m.taskIndexLocked(id)
	if i < 0 {
		return Task{}, errTaskNotFound
	}
	r, active := m.queue.active[id]
	if !active {
		return m.tasks[i], errTaskFinished
	}
	if m.tasks[i].State == taskRunning {
		r.cancel()
		return m.tasks[i], nil
	}

	// Still queued: take it out of the queue and mark it cancelled.
	m.queue.pending = removeRun(m.queue.pending, r)
	r.cancel()
	delete(m.queue.active, id)
	m.tasks[i].State = taskCancelled
	m.markTaskEndLocked(id)
	snap := m.tasks[i]
	m.trimFinishedLocked()
	m.hub.Publish("task", snap)
	m.hub.Publish("state", struct{}{})
	return snap, nil
}

// trimFinishedLocked drops the oldest finished tasks beyond keepFinishedTasks.
// The caller must hold m.mu.
func (m *Manager) trimFinishedLocked() {
	finished := 0
	for _, t := range m.tasks {
		if isFinished(t.State) {
			finished++
		}
	}
	drop := finished - keepFinishedTasks
	if drop <= 0 {
		return
	}
	kept := m.tasks[:0]
	for _, t := range m.tasks {
		if drop > 0 && isFinished(t.State) {
			drop--
			continue
		}
		kept = append(kept, t)
	}
	m.tasks = kept
	for id := range m.taskTimes {
		if m.taskIndexLocked(id) < 0 {
			delete(m.taskTimes, id)
		}
	}
}

// markTaskEndLocked records when a task finished. The caller must hold m.mu.
func (m *Manager) markTaskEndLocked(id string) {
	sp := m.taskTimes[id]
	sp.end = m.now()
	m.taskTimes[id] = sp
}

// taskIndexLocked returns the index of the task with this id, or -1.
// The caller must hold m.mu.
func (m *Manager) taskIndexLocked(id string) int {
	for i := range m.tasks {
		if m.tasks[i].ID == id {
			return i
		}
	}
	return -1
}

func isFinished(state string) bool {
	return state != taskQueued && state != taskRunning
}

func removeRun(list []*taskRun, r *taskRun) []*taskRun {
	out := list[:0]
	for _, x := range list {
		if x != r {
			out = append(out, x)
		}
	}
	return out
}

// decodeSmallJSON reads a small JSON body into v. An empty body is accepted
// and leaves v as it is.
func decodeSmallJSON(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	err := json.NewDecoder(r.Body).Decode(v)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// handleTasks serves GET /api/tasks, oldest first.
func (m *Manager) handleTasks(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	tasks := append([]Task{}, m.tasks...)
	m.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string][]Task{"tasks": tasks})
}

// handleTaskCancel serves POST /api/task/cancel {"id"}. It answers 404 for an
// unknown id and 409 for a task that has already finished.
func (m *Manager) handleTaskCancel(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if err := decodeSmallJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if in.ID == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	t, err := m.cancelTask(in.ID)
	switch {
	case errors.Is(err, errTaskNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, errTaskFinished):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeJSON(w, http.StatusOK, t)
	}
}
