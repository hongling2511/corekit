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

func (h *taskHandler) routes(r gin.IRouter) {
	r.POST("/users/:id/welcome", h.welcome)
	r.GET("/tasks/dead", h.dead)
}

type queuedTask struct {
	TaskID string `json:"task_id"`
} //	@name	QueuedTask

// welcome queues the welcome message of the user with id and answers at
// once; a worker sends it.
//
//	@Summary		Queue a welcome message to a user
//	@Description	Answers once the task is queued; a worker sends the message.
//	@ID				welcomeUser
//	@Tags			tasks
//	@Produce		json
//	@Param			id	path	string	true	"user ID"
//	@Security		Bearer
//	@Success		200		{object}	Envelope{data=queuedTask}
//	@Failure		401		{object}	Failure	"100003 unauthenticated"
//	@Failure		403		{object}	Failure	"100004 permission denied"
//	@Failure		404		{object}	Failure	"110001 user not found"
//	@Failure		default	{object}	Failure	"any other failure"
//	@Router			/users/{id}/welcome [post]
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

// deadTask is what the anonymous listing shows of a dead task: never its
// payload or its last error, which may hold personal or internal details.
type deadTask struct {
	ID       string    `json:"id"`
	Type     string    `json:"type"`
	Retried  int       `json:"retried"`
	FailedAt time.Time `json:"failed_at" format:"date-time"`
} //	@name	DeadTask

// dead lists a page of the dead tasks, the most recent failure first.
//
//	@Summary		List the dead tasks
//	@Description	A page of them, the most recent failure first.
//	@ID				listDeadTasks
//	@Tags			tasks
//	@Produce		json
//	@Param			page		query	int	false	"counts from 1"				minimum(1)	default(1)
//	@Param			page_size	query	int	false	"the most items in a page"	minimum(1)	maximum(100)	default(20)
//	@Security		Bearer
//	@Success		200		{object}	Envelope{data=object{items=[]deadTask,total=int}}
//	@Failure		400		{object}	Failure	"100002 invalid request parameters"
//	@Failure		401		{object}	Failure	"100003 unauthenticated"
//	@Failure		403		{object}	Failure	"100004 permission denied"
//	@Failure		default	{object}	Failure	"any other failure"
//	@Router			/tasks/dead [get]
func (h *taskHandler) dead(c *gin.Context) {
	page, err := httpx.BindPage(c)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	tasks, total, err := h.queue.DeadTaskPage(c.Request.Context(), page.Number, page.Size)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	items := make([]deadTask, 0, len(tasks))
	for _, t := range tasks {
		items = append(items, deadTask{ID: t.ID, Type: t.Type, Retried: t.Retried, FailedAt: t.FailedAt})
	}
	httpx.List(c, items, total)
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
