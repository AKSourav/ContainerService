package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/aksourav/ecs/internal/auth"
	"github.com/aksourav/ecs/internal/controller"
	"github.com/aksourav/ecs/internal/model"
	"github.com/aksourav/ecs/internal/store"
)

type Server struct {
	store *store.Store
	auth  *auth.Authenticator
	log   *slog.Logger
	ctrl  *controller.Controller
	ui    http.Handler
}

func New(s *store.Store, a *auth.Authenticator, log *slog.Logger) *Server {
	return &Server{store: s, auth: a, log: log, ctrl: controller.New(s, log, 0)}
}

func (s *Server) SetUI(h http.Handler) { s.ui = h }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	})

	mux.HandleFunc("POST /auth/signup", s.signup)
	mux.HandleFunc("POST /auth/login", s.login)
	mux.HandleFunc("POST /auth/logout", s.logout)

	api := http.NewServeMux()
	api.HandleFunc("GET /v1/me", s.me)
	api.HandleFunc("POST /v1/api-key/rotate", s.rotateKey)

	api.HandleFunc("POST /v1/task-definitions", s.registerTaskDefinition)
	api.HandleFunc("GET /v1/task-definitions", s.listTaskDefinitions)
	api.HandleFunc("GET /v1/task-definitions/{id}", s.describeTaskDefinition)

	api.HandleFunc("POST /v1/services", s.createService)
	api.HandleFunc("GET /v1/services", s.listServices)
	api.HandleFunc("GET /v1/services/{id}", s.describeService)
	api.HandleFunc("PATCH /v1/services/{id}", s.updateService)
	api.HandleFunc("DELETE /v1/services/{id}", s.deleteService)
	api.HandleFunc("POST /v1/services/{id}/deploy", s.deployService)
	api.HandleFunc("GET /v1/services/{id}/deployments", s.listDeployments)
	api.HandleFunc("PUT /v1/services/{id}/scaling", s.putScalingPolicy)

	api.HandleFunc("POST /v1/tasks", s.runTask)
	api.HandleFunc("GET /v1/tasks", s.listTasks)
	api.HandleFunc("GET /v1/tasks/{id}", s.describeTask)
	api.HandleFunc("POST /v1/tasks/{id}/stop", s.stopTask)
	api.HandleFunc("GET /v1/tasks/{id}/metrics", s.taskMetrics)
	api.HandleFunc("POST /v1/tasks/{id}/exec", s.execTask)

	api.HandleFunc("GET /v1/logs", s.logs)
	api.HandleFunc("GET /v1/events", s.listEvents)
	api.HandleFunc("GET /v1/audit", s.listAudit)
	api.HandleFunc("GET /v1/usage", s.usage)
	api.HandleFunc("GET /v1/nodes", s.listNodes)

	api.HandleFunc("GET /v1/secrets", s.listSecrets)
	api.HandleFunc("PUT /v1/secrets", s.putSecret)
	api.HandleFunc("DELETE /v1/secrets/{name}", s.deleteSecret)

	api.HandleFunc("GET /v1/routes", s.listRoutes)
	api.HandleFunc("PUT /v1/routes", s.putRoute)
	api.HandleFunc("DELETE /v1/routes/{hostname}", s.deleteRoute)

	mux.Handle("/v1/", s.authenticate(s.audit(api)))

	if s.ui != nil {
		mux.Handle("/", s.ui)
	}
	return cors(mux)
}

func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token := sessionToken(r); token != "" {
			if acct, err := s.auth.AccountForSession(r.Context(), token); err == nil {
				next.ServeHTTP(w, r.WithContext(
					auth.WithIdentity(r.Context(), auth.Identity{TenantID: acct.TenantID, KeyID: acct.ID})))
				return
			}
		}
		keyID, secret, ok := parseBearer(r.Header.Get("Authorization"))
		if ok {
			if id, err := s.auth.Authenticate(r.Context(), keyID, secret); err == nil {
				next.ServeHTTP(w, r.WithContext(auth.WithIdentity(r.Context(), id)))
				return
			}
		}
		respond(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	})
}

func (s *Server) audit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		if r.Method == http.MethodGet {
			return
		}
		id, _ := auth.FromContext(r.Context())
		s.store.Audit(r.Context(), model.AuditEntry{
			TenantID: id.TenantID, KeyID: id.KeyID,
			Action: r.Method, Resource: r.URL.Path, Status: rec.status,
		})
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func parseBearer(header string) (keyID, secret string, ok bool) {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return "", "", false
	}
	keyID, secret, found := strings.Cut(strings.TrimPrefix(header, prefix), ":")
	if !found || keyID == "" || secret == "" {
		return "", "", false
	}
	return keyID, secret, true
}

func (s *Server) registerTaskDefinition(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	var spec model.TaskDefinitionSpec
	if !decode(w, r, &spec) {
		return
	}
	if err := model.ValidateTaskDefinition(spec); err != nil {
		badRequest(w, err)
		return
	}
	def, err := s.store.RegisterTaskDefinition(r.Context(), id.TenantID, newID("td"), spec)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	respond(w, http.StatusCreated, def)
}

func (s *Server) listTaskDefinitions(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	defs, err := s.store.ListTaskDefinitions(r.Context(), id.TenantID)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"taskDefinitions": orEmpty(defs)})
}

func (s *Server) describeTaskDefinition(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	def, err := s.store.TaskDefinition(r.Context(), id.TenantID, r.PathValue("id"))
	if err != nil {
		storeError(w, s.log, err)
		return
	}
	respond(w, http.StatusOK, def)
}

type createServiceRequest struct {
	Name             string                  `json:"name"`
	TaskDefinitionID string                  `json:"taskDefinitionId"`
	DesiredCount     int                     `json:"desiredCount"`
	Deployment       *model.DeploymentConfig `json:"deployment,omitempty"`
}

func (s *Server) createService(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	var req createServiceRequest
	if !decode(w, r, &req) {
		return
	}
	if err := model.ValidateServiceName(req.Name); err != nil {
		badRequest(w, err)
		return
	}
	if req.DesiredCount < 0 {
		badRequest(w, errors.New("desiredCount must not be negative"))
		return
	}
	deployment := model.DefaultDeploymentConfig()
	if req.Deployment != nil {
		deployment = *req.Deployment
	}
	if err := model.ValidateDeploymentConfig(deployment); err != nil {
		badRequest(w, err)
		return
	}
	if _, err := s.store.TaskDefinition(r.Context(), id.TenantID, req.TaskDefinitionID); err != nil {
		storeError(w, s.log, err)
		return
	}

	svc, err := s.store.CreateService(r.Context(), model.Service{
		ID: newID("svc"), TenantID: id.TenantID, Name: req.Name,
		TaskDefinitionID: req.TaskDefinitionID, DesiredCount: req.DesiredCount,
		Deployment: deployment,
	})
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			respond(w, http.StatusConflict, map[string]string{"error": "a service with that name already exists"})
			return
		}
		internal(w, s.log, err)
		return
	}
	s.store.Notify(r.Context(), "ecs_reconcile")
	respond(w, http.StatusCreated, svc)
}

type updateServiceRequest struct {
	DesiredCount     *int    `json:"desiredCount,omitempty"`
	TaskDefinitionID *string `json:"taskDefinitionId,omitempty"`
}

func (s *Server) updateService(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	var req updateServiceRequest
	if !decode(w, r, &req) {
		return
	}
	current, err := s.store.Service(r.Context(), id.TenantID, r.PathValue("id"))
	if err != nil {
		storeError(w, s.log, err)
		return
	}

	desired := current.DesiredCount
	if req.DesiredCount != nil {
		if *req.DesiredCount < 0 {
			badRequest(w, errors.New("desiredCount must not be negative"))
			return
		}
		desired = *req.DesiredCount
	}
	defID := current.TaskDefinitionID
	if req.TaskDefinitionID != nil {
		if _, err := s.store.TaskDefinition(r.Context(), id.TenantID, *req.TaskDefinitionID); err != nil {
			storeError(w, s.log, err)
			return
		}
		defID = *req.TaskDefinitionID
	}

	svc, err := s.store.UpdateService(r.Context(), id.TenantID, current.ID, desired, defID)
	if err != nil {
		storeError(w, s.log, err)
		return
	}
	s.store.Notify(r.Context(), "ecs_reconcile")
	respond(w, http.StatusOK, svc)
}

func (s *Server) deployService(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	var req struct {
		TaskDefinitionID string `json:"taskDefinitionId"`
	}
	if !decode(w, r, &req) {
		return
	}
	svc, err := s.store.Service(r.Context(), id.TenantID, r.PathValue("id"))
	if err != nil {
		storeError(w, s.log, err)
		return
	}
	if _, err := s.store.TaskDefinition(r.Context(), id.TenantID, req.TaskDefinitionID); err != nil {
		storeError(w, s.log, err)
		return
	}

	d, err := s.ctrl.StartDeployment(r.Context(), svc, req.TaskDefinitionID)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	s.store.Notify(r.Context(), "ecs_reconcile")
	respond(w, http.StatusAccepted, d)
}

func (s *Server) listDeployments(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	svc, err := s.store.Service(r.Context(), id.TenantID, r.PathValue("id"))
	if err != nil {
		storeError(w, s.log, err)
		return
	}
	ds, err := s.store.DeploymentsForService(r.Context(), svc.ID)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"deployments": orEmpty(ds)})
}

func (s *Server) putScalingPolicy(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	var p model.ScalingPolicy
	if !decode(w, r, &p) {
		return
	}
	svc, err := s.store.Service(r.Context(), id.TenantID, r.PathValue("id"))
	if err != nil {
		storeError(w, s.log, err)
		return
	}
	if p.Metric != model.MetricCPU && p.Metric != model.MetricMemory {
		badRequest(w, errors.New("metric must be cpu or memory"))
		return
	}
	if p.Target <= 0 || p.MinCount < 1 || p.MaxCount < p.MinCount {
		badRequest(w, errors.New("target must be positive and minCount <= maxCount"))
		return
	}
	p.ID = newID("pol")
	p.TenantID = id.TenantID
	p.ServiceID = svc.ID
	if p.CooldownSeconds <= 0 {
		p.CooldownSeconds = 60
	}
	if err := s.store.PutScalingPolicy(r.Context(), p); err != nil {
		internal(w, s.log, err)
		return
	}
	respond(w, http.StatusOK, p)
}

func (s *Server) listServices(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	svcs, err := s.store.ListServices(r.Context(), id.TenantID)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	tasks, err := s.store.ListTasks(r.Context(), id.TenantID)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	running := map[string]int{}
	for _, t := range tasks {
		if t.State == model.TaskRunning {
			running[t.ServiceID]++
		}
	}
	out := make([]map[string]any, 0, len(svcs))
	for _, svc := range svcs {
		out = append(out, map[string]any{"service": svc, "runningCount": running[svc.ID]})
	}
	respond(w, http.StatusOK, map[string]any{"services": out})
}

func (s *Server) describeService(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	svc, err := s.store.Service(r.Context(), id.TenantID, r.PathValue("id"))
	if err != nil {
		storeError(w, s.log, err)
		return
	}
	tasks, err := s.store.TasksForService(r.Context(), svc.ID)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	deployments, err := s.store.DeploymentsForService(r.Context(), svc.ID)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	def, _ := s.store.TaskDefinition(r.Context(), id.TenantID, svc.TaskDefinitionID)
	respond(w, http.StatusOK, map[string]any{
		"service":        svc,
		"taskDefinition": def,
		"tasks":          orEmpty(tasks),
		"deployments":    orEmpty(deployments),
	})
}

func (s *Server) deleteService(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteService(r.Context(), id.TenantID, r.PathValue("id")); err != nil {
		storeError(w, s.log, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) runTask(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	var req struct {
		TaskDefinitionID string `json:"taskDefinitionId"`
	}
	if !decode(w, r, &req) {
		return
	}
	def, err := s.store.TaskDefinition(r.Context(), id.TenantID, req.TaskDefinitionID)
	if err != nil {
		storeError(w, s.log, err)
		return
	}
	task, err := s.ctrl.RunTask(r.Context(), id.TenantID, def)
	if err != nil {
		badRequest(w, err)
		return
	}
	respond(w, http.StatusCreated, task)
}

func (s *Server) listTasks(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	tasks, err := s.store.ListTasks(r.Context(), id.TenantID)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"tasks": orEmpty(tasks)})
}

func (s *Server) describeTask(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	task, err := s.store.Task(r.Context(), id.TenantID, r.PathValue("id"))
	if err != nil {
		storeError(w, s.log, err)
		return
	}
	def, _ := s.store.TaskDefinition(r.Context(), id.TenantID, task.TaskDefinitionID)
	metrics, _ := s.store.TaskMetrics(r.Context(), id.TenantID, task.ID)
	respond(w, http.StatusOK, map[string]any{
		"task": task, "taskDefinition": def, "metrics": metrics,
	})
}

func (s *Server) stopTask(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	task, err := s.store.Task(r.Context(), id.TenantID, r.PathValue("id"))
	if err != nil {
		storeError(w, s.log, err)
		return
	}
	if err := s.store.SetDesiredState(r.Context(), task.ID, model.TaskStopped); err != nil {
		internal(w, s.log, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) taskMetrics(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	m, err := s.store.TaskMetrics(r.Context(), id.TenantID, r.PathValue("id"))
	if err != nil {
		storeError(w, s.log, err)
		return
	}
	respond(w, http.StatusOK, m)
}

func (s *Server) execTask(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	var req struct {
		Container string   `json:"container"`
		Command   []string `json:"command"`
	}
	if !decode(w, r, &req) {
		return
	}
	task, err := s.store.Task(r.Context(), id.TenantID, r.PathValue("id"))
	if err != nil {
		storeError(w, s.log, err)
		return
	}
	addr, err := s.store.NodeAddress(r.Context(), task.NodeID)
	if err != nil || addr == "" {
		respond(w, http.StatusServiceUnavailable, map[string]string{
			"error": "the node running this task is not reachable for exec",
		})
		return
	}

	body, _ := json.Marshal(map[string]any{
		"taskId": task.ID, "container": req.Container, "command": req.Command,
	})
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Post(
		"http://"+addr+"/exec", "application/json", strings.NewReader(string(body)))
	if err != nil {
		respond(w, http.StatusBadGateway, map[string]string{"error": "agent unreachable: " + err.Error()})
		return
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	w.Write(out)
}

func (s *Server) logs(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	since, _ := strconv.ParseInt(q.Get("sinceId"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))

	lines, err := s.store.QueryLogs(r.Context(), id.TenantID, q.Get("taskId"), q.Get("container"), since, limit)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"lines": orEmpty(lines)})
}

func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	events, err := s.store.ListEvents(r.Context(), id.TenantID, limit)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"events": orEmpty(events)})
}

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	entries, err := s.store.ListAudit(r.Context(), id.TenantID, limit)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"entries": orEmpty(entries)})
}

func (s *Server) usage(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	rollups, err := s.store.Usage(r.Context(), id.TenantID, days)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"usage": orEmpty(rollups)})
}

func (s *Server) listNodes(w http.ResponseWriter, r *http.Request) {
	if _, ok := identity(w, r); !ok {
		return
	}
	nodes, err := s.store.AllNodes(r.Context())
	if err != nil {
		internal(w, s.log, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"nodes": orEmpty(nodes)})
}

func (s *Server) listSecrets(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	secrets, err := s.store.ListSecrets(r.Context(), id.TenantID)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"secrets": orEmpty(secrets)})
}

func (s *Server) putSecret(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	var req struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Name == "" || req.Value == "" {
		badRequest(w, errors.New("name and value are required"))
		return
	}
	if err := s.store.PutSecret(r.Context(), id.TenantID, newID("sec"), req.Name, req.Value); err != nil {
		internal(w, s.log, err)
		return
	}
	respond(w, http.StatusOK, map[string]string{"name": req.Name})
}

func (s *Server) deleteSecret(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteSecret(r.Context(), id.TenantID, r.PathValue("name")); err != nil {
		storeError(w, s.log, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listRoutes(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	routes, err := s.store.ListRoutes(r.Context(), id.TenantID)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"routes": orEmpty(routes)})
}

func (s *Server) putRoute(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	var route model.Route
	if !decode(w, r, &route) {
		return
	}
	if route.Hostname == "" || route.ContainerPort <= 0 {
		badRequest(w, errors.New("hostname and containerPort are required"))
		return
	}
	if _, err := s.store.Service(r.Context(), id.TenantID, route.ServiceID); err != nil {
		storeError(w, s.log, err)
		return
	}
	route.ID = newID("rt")
	route.TenantID = id.TenantID
	if route.PathPrefix == "" {
		route.PathPrefix = "/"
	}
	if err := s.store.PutRoute(r.Context(), route); err != nil {
		internal(w, s.log, err)
		return
	}
	respond(w, http.StatusOK, route)
}

func (s *Server) deleteRoute(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteRoute(r.Context(), id.TenantID, r.PathValue("hostname")); err != nil {
		storeError(w, s.log, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func identity(w http.ResponseWriter, r *http.Request) (auth.Identity, bool) {
	id, ok := auth.FromContext(r.Context())
	if !ok {
		respond(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	return id, ok
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		badRequest(w, err)
		return false
	}
	return true
}

func respond(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func badRequest(w http.ResponseWriter, err error) {
	respond(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
}

func storeError(w http.ResponseWriter, log *slog.Logger, err error) {
	if errors.Is(err, store.ErrNotFound) {
		respond(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	internal(w, log, err)
}

func internal(w http.ResponseWriter, log *slog.Logger, err error) {
	log.Error("request failed", "err", err)
	respond(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
}

func orEmpty[T any](in []T) []T {
	if in == nil {
		return []T{}
	}
	return in
}

func newID(prefix string) string {
	b := make([]byte, 8)
	rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}
