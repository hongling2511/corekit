// Package obs is corekit's observability capability: the request metrics
// the servers record, the tracer that exports their spans with OTLP, and
// the management server that exposes probes, metrics, pprof and the build
// information on a port of its own.
package obs

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics is a process's metrics, exposed on the management server's
// /metrics in the Prometheus text format. It holds its own registry, with
// the Go runtime and process metrics, the HTTP request metrics:
//
//   - http_server_requests_total{method, route, status}
//   - http_server_request_duration_seconds{method, route, status} (histogram)
//
// route is the route template, "" when no route matched; the gRPC call
// metrics:
//
//   - grpc_server_requests_total{method, code}
//   - grpc_server_request_duration_seconds{method, code} (histogram)
//
// method is the full method, such as /pkg.Service/Method, and code the
// gRPC status code's name, such as OK or NotFound; the task
// metrics of a task worker:
//
//   - worker_tasks_total{type, result}
//   - worker_task_duration_seconds{type, result} (histogram)
//
// type is the task type and result success or failure; a task that
// panicked is a failure. And the cron job metrics of a scheduler:
//
//   - cron_job_runs_total{job, result}
//   - cron_job_duration_seconds{job, result} (histogram)
//
// result is how a run ended, such as "ok" or "error". Create one per
// process and pass it to every server, worker and scheduler; it is safe for
// concurrent use.
type Metrics struct {
	reg          *prometheus.Registry
	requests     *prometheus.CounterVec
	duration     *prometheus.HistogramVec
	grpcCalls    *prometheus.CounterVec
	grpcDuration *prometheus.HistogramVec
	tasks        *prometheus.CounterVec
	taskDuration *prometheus.HistogramVec
	cronRuns     *prometheus.CounterVec
	cronDuration *prometheus.HistogramVec
}

// NewMetrics returns a process's metrics, with no request, call, task or job run recorded yet.
func NewMetrics() *Metrics {
	labels := []string{"method", "route", "status"}
	grpcLabels := []string{"method", "code"}
	taskLabels := []string{"type", "result"}
	cronLabels := []string{"job", "result"}
	m := &Metrics{
		reg: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "http_server_requests_total",
			Help: "HTTP requests served, by method, route template and status.",
		}, labels),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "http_server_request_duration_seconds",
			Help:    "Time to serve an HTTP request, by method, route template and status.",
			Buckets: prometheus.DefBuckets,
		}, labels),
		grpcCalls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "grpc_server_requests_total",
			Help: "gRPC calls served, by full method and status code.",
		}, grpcLabels),
		grpcDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "grpc_server_request_duration_seconds",
			Help:    "Time to serve a gRPC call, by full method and status code.",
			Buckets: prometheus.DefBuckets,
		}, grpcLabels),
		tasks: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "worker_tasks_total",
			Help: "Task runs, by task type and result (success or failure).",
		}, taskLabels),
		taskDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "worker_task_duration_seconds",
			Help:    "Time to run a task, by task type and result (success or failure).",
			Buckets: prometheus.DefBuckets,
		}, taskLabels),
		cronRuns: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "cron_job_runs_total",
			Help: "Runs of cron jobs, by job and result.",
		}, cronLabels),
		cronDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "cron_job_duration_seconds",
			Help:    "Time a run of a cron job took, by job and result.",
			Buckets: prometheus.DefBuckets,
		}, cronLabels),
	}
	m.reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.requests, m.duration, m.grpcCalls, m.grpcDuration, m.tasks, m.taskDuration, m.cronRuns, m.cronDuration)
	return m
}

// RecordTask adds one finished run of a task of type taskType, a failure
// when failed.
func (m *Metrics) RecordTask(_ context.Context, taskType string, failed bool, d time.Duration) {
	result := "success"
	if failed {
		result = "failure"
	}
	m.tasks.WithLabelValues(taskType, result).Inc()
	m.taskDuration.WithLabelValues(taskType, result).Observe(d.Seconds())
}

// RecordHTTPRequest adds one finished request.
func (m *Metrics) RecordHTTPRequest(_ context.Context, method, route string, status int, d time.Duration) {
	code := strconv.Itoa(status)
	m.requests.WithLabelValues(method, route, code).Inc()
	m.duration.WithLabelValues(method, route, code).Observe(d.Seconds())
}

// RecordGRPCCall adds one finished gRPC call of the full method method,
// which ended with the status code named code.
func (m *Metrics) RecordGRPCCall(_ context.Context, method, code string, d time.Duration) {
	m.grpcCalls.WithLabelValues(method, code).Inc()
	m.grpcDuration.WithLabelValues(method, code).Observe(d.Seconds())
}

// RecordCronRun adds one finished run of the cron job job, which ended with
// result.
func (m *Metrics) RecordCronRun(_ context.Context, job, result string, d time.Duration) {
	m.cronRuns.WithLabelValues(job, result).Inc()
	m.cronDuration.WithLabelValues(job, result).Observe(d.Seconds())
}

func (m *Metrics) handler() http.Handler {
	return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{})
}
