package server

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
)

const (
	maxTaskNameRunes           = 200
	maxTaskMetadataRequestSize = 16 << 10
)

// updateTaskMetadata changes list-only task metadata. It intentionally does not
// touch lifecycle state, scheduling, or the task's immutable description/goal.
func (s *Server) updateTaskMetadata(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	if _, ok := s.m.Task(taskID); !ok {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxTaskMetadataRequestSize)
	var request struct {
		Name          *string `json:"name"`
		Pinned        *bool   `json:"pinned"`
		PlanQuietMode *bool   `json:"plan_quiet_mode"`
		TargetGate    *bool   `json:"target_gate"`
		Turbo         *bool   `json:"turbo"`
	}
	if err := decode(w, r, &request); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "request body too large")
		} else {
			writeErr(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	if request.Name == nil && request.Pinned == nil && request.PlanQuietMode == nil && request.TargetGate == nil && request.Turbo == nil {
		writeErr(w, http.StatusBadRequest, "at least one of name, pinned, plan_quiet_mode, target_gate or turbo must be provided")
		return
	}
	if request.Name != nil {
		name := strings.TrimSpace(*request.Name)
		if name == "" {
			writeErr(w, http.StatusBadRequest, "task name cannot be empty")
			return
		}
		if utf8.RuneCountInString(name) > maxTaskNameRunes {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("task name must be at most %d characters", maxTaskNameRunes))
			return
		}
		request.Name = &name
	}
	patch := db.TaskPatch{Name: request.Name, Pinned: request.Pinned, PlanQuietMode: request.PlanQuietMode, TargetGate: request.TargetGate, Turbo: request.Turbo}
	if patch.TargetGate != nil || patch.Turbo != nil {
		patch.ChangedBy = s.approver(r)
		patch.ClientIP = clientIP(r, s.trustedProxies)
	}
	task, err := s.m.UpdateTaskMetadata(taskID, patch)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if task == nil {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	writeJSON(w, http.StatusOK, taskDTO(task, s.resolvedTaskStatus(task)))
}

// taskWorkersPayload is the shape of both the GET and PUT /api/tasks/{id}/workers
// responses: the effective worker count, whether it is a per-task override, the
// global default for reference, and the allowed maximum.
func (s *Server) taskWorkersPayload(taskID string) map[string]any {
	override, overridden := s.m.TaskWorkerOverride(taskID)
	effective := override
	if !overridden {
		effective = s.m.Workers()
	}
	return map[string]any{
		"workers":    effective,
		"overridden": overridden,
		"default":    s.m.Workers(),
		"max":        maxTaskWorkers,
	}
}

// taskWorkers reports a task's effective concurrent worker count.
func (s *Server) taskWorkers(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	if _, ok := s.m.Task(taskID); !ok {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	writeJSON(w, http.StatusOK, s.taskWorkersPayload(taskID))
}

// setTaskWorkers sets or clears a task's per-task worker count and immediately
// reconciles the running worker pool, so the change takes effect without waiting
// for the next claim sweep. A null or <=0 "workers" clears the override (the task
// falls back to the global setting). The value is clamped to maxTaskWorkers.
func (s *Server) setTaskWorkers(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	t, ok := s.m.Task(taskID)
	if !ok {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	var req struct {
		Workers *int `json:"workers"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	n := 0
	if req.Workers != nil {
		n = *req.Workers
	}
	if n > maxTaskWorkers {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("workers must be at most %d", maxTaskWorkers))
		return
	}
	if err := s.m.SetTaskWorkerOverride(taskID, n); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Apply to the live pool at once (a no-op when the task is not running).
	s.engine.reconcileTaskWorkers(t)
	writeJSON(w, http.StatusOK, s.taskWorkersPayload(taskID))
}
