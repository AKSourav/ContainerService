package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/aksourav/ecs/internal/runtime"
)

func (a *Agent) ExecHandler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	})

	mux.HandleFunc("POST /exec", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TaskID    string   `json:"taskId"`
			Container string   `json:"container"`
			Command   []string `json:"command"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if len(req.Command) == 0 {
			req.Command = []string{"/bin/sh", "-c", "echo no command given"}
		}

		ctx, cancel := contextWithTimeout(r, 25*time.Second)
		defer cancel()

		var stdout, stderr bytes.Buffer
		code, err := a.rt.Exec(ctx, req.TaskID, req.Container, req.Command, runtime.ExecIO{
			Stdout: &stdout, Stderr: &stderr,
		})
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"error": err.Error(), "stdout": stdout.String(), "stderr": stderr.String(),
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"exitCode": code, "stdout": stdout.String(), "stderr": stderr.String(),
		})
	})

	mux.Handle("/v1/metadata", a.MetadataHandler())
	mux.Handle("/v1/credentials", a.MetadataHandler())

	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func contextWithTimeout(r *http.Request, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), d)
}
