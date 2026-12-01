package main

import (
	"encoding/json"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hongling2511/corekit/errx"
	"github.com/hongling2511/corekit/httpx"
	"github.com/hongling2511/corekit/worker"
)

// taskHandler queues the sample's tasks and lists the dead ones; gin.Context
// stops here.
type taskHandler struct {
	users *userService
	queue *worker.Client
}

// deadTasksLimit bounds the dead tasks GET /tasks/dead lists.
const deadTasksLimit = 100

func (h *taskHandler) routes(r gin.IRouter) {
	r.POST("/users/:id/welcome", h.welcome)
	r.GET("/tasks/dead", h.dead)
}

type queuedTask struct {
	TaskID string `json:"task_id"`
}

// welcome queues the welcome message of the user with id and answers at
// once; a worker sends it.
func (h *taskHandler) welcome(c *gin.Context) {
	ctx := c.Request.Context()
	u, err := h.users.Get(ctx, c.Param("id"))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	payload, err := json.Marshal(welcomePayload(u))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	id, err := h.queue.Enqueue(ctx, welcomeTask, payload)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, queuedTask{TaskID: id})
}

type deadTask struct {
	ID       string          `json:"id"`
	Type     string          `json:"type"`
	Payload  json.RawMessage `json:"payload"` // the sample's payloads are JSON
	Retried  int             `json:"retried"`
	Error    string          `json:"error"`
	FailedAt time.Time       `json:"failed_at"`
}

// dead lists the dead tasks, the most recent failure first. It is an
// operator's view: put it behind authentication in a real service.
func (h *taskHandler) dead(c *gin.Context) {
	tasks, err := h.queue.DeadTasks(c.Request.Context(), deadTasksLimit)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	items := make([]deadTask, 0, len(tasks))
	for _, t := range tasks {
		items = append(items, deadTask{ID: t.ID, Type: t.Type, Payload: t.Payload, Retried: t.Retried, Error: t.Error, FailedAt: t.FailedAt})
	}
	httpx.List(c, items, len(items))
}

// demoTaskRequest queues a demo task: its payload, and how it is queued.
type demoTaskRequest struct {
	demoPayload
	Delay   string `json:"delay"`   // wait before the run, such as 1s
	Timeout string `json:"timeout"` // the run's deadline, instead of worker.timeout
}

// addDemoTaskRoute adds POST /demo/tasks, which queues a demo task.
func (h *taskHandler) addDemoTaskRoute(r gin.IRouter) {
	r.POST("/demo/tasks", func(c *gin.Context) {
		var req demoTaskRequest
		if err := httpx.BindJSON(c, &req); err != nil {
			httpx.Fail(c, err)
			return
		}
		var opts []worker.EnqueueOption
		for _, d := range []struct {
			name, value string
			option      func(time.Duration) worker.EnqueueOption
		}{{"delay", req.Delay, worker.Delay}, {"timeout", req.Timeout, worker.Timeout}} {
			if d.value == "" {
				continue
			}
			v, err := time.ParseDuration(d.value)
			if err != nil {
				httpx.Fail(c, errx.ErrBind.Wrap(err, d.name))
				return
			}
			opts = append(opts, d.option(v))
		}
		payload, err := json.Marshal(req.demoPayload)
		if err != nil {
			httpx.Fail(c, err)
			return
		}
		id, err := h.queue.Enqueue(c.Request.Context(), demoTask, payload, opts...)
		if err != nil {
			httpx.Fail(c, err)
			return
		}
		httpx.OK(c, queuedTask{TaskID: id})
	})
}
