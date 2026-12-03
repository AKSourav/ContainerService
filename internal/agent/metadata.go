package agent

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/aksourav/ecs/internal/model"
)

type Credentials struct {
	TenantID    string    `json:"tenantId"`
	TaskID      string    `json:"taskId"`
	AccessKeyID string    `json:"accessKeyId"`
	SecretKey   string    `json:"secretAccessKey"`
	Token       string    `json:"token"`
	Expiration  time.Time `json:"expiration"`
}

type credentialVendor struct {
	signing []byte
	ttl     time.Duration

	mu    sync.Mutex
	cache map[string]Credentials
}

func newCredentialVendor(signingKey []byte, ttl time.Duration) *credentialVendor {
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	return &credentialVendor{signing: signingKey, ttl: ttl, cache: map[string]Credentials{}}
}

func (v *credentialVendor) issue(task model.Task) Credentials {
	v.mu.Lock()
	defer v.mu.Unlock()

	if c, ok := v.cache[task.ID]; ok && time.Until(c.Expiration) > time.Minute {
		return c
	}

	nonce := make([]byte, 12)
	rand.Read(nonce)
	expiry := time.Now().Add(v.ttl).UTC()

	payload := strings.Join([]string{
		task.TenantID, task.ID, hex.EncodeToString(nonce), expiry.Format(time.RFC3339),
	}, "\n")

	mac := hmac.New(sha256.New, v.signing)
	mac.Write([]byte(payload))

	c := Credentials{
		TenantID:    task.TenantID,
		TaskID:      task.ID,
		AccessKeyID: "ECS" + strings.ToUpper(hex.EncodeToString(nonce[:8])),
		SecretKey:   base64.RawURLEncoding.EncodeToString(mac.Sum(nil)),
		Token:       base64.RawURLEncoding.EncodeToString([]byte(payload)),
		Expiration:  expiry,
	}
	v.cache[task.ID] = c
	return c
}

func (v *credentialVendor) forget(taskID string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.cache, taskID)
}

func (a *Agent) MetadataHandler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /v1/metadata", func(w http.ResponseWriter, r *http.Request) {
		task, ok := a.taskForRequest(r)
		if !ok {
			http.Error(w, `{"error":"caller is not a known task"}`, http.StatusForbidden)
			return
		}
		def, err := a.store.TaskDefinition(r.Context(), task.TenantID, task.TaskDefinitionID)
		if err != nil {
			http.Error(w, `{"error":"task definition unavailable"}`, http.StatusInternalServerError)
			return
		}
		names := make([]string, 0, len(def.Spec.Containers))
		for _, c := range def.Spec.Containers {
			names = append(names, c.Name)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"taskId":     task.ID,
			"tenantId":   task.TenantID,
			"family":     def.Family,
			"revision":   def.Revision,
			"nodeId":     task.NodeID,
			"launchType": def.Spec.LaunchType,
			"limits":     map[string]int{"cpu": def.Spec.CPU, "memory": def.Spec.Memory},
			"containers": names,
		})
	})

	mux.HandleFunc("GET /v1/credentials", func(w http.ResponseWriter, r *http.Request) {
		task, ok := a.taskForRequest(r)
		if !ok {
			http.Error(w, `{"error":"caller is not a known task"}`, http.StatusForbidden)
			return
		}
		writeJSON(w, http.StatusOK, a.creds.issue(task))
	})

	return mux
}

func (a *Agent) taskForRequest(r *http.Request) (model.Task, bool) {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	tasks, err := a.store.TasksForNode(r.Context(), a.nodeID)
	if err != nil {
		return model.Task{}, false
	}
	for _, t := range tasks {
		if t.IP != "" && t.IP == ip && t.State == model.TaskRunning {
			return t, true
		}
	}
	return model.Task{}, false
}

func decodeCredentialToken(token string) (map[string]string, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return nil, false
	}
	parts := strings.Split(string(raw), "\n")
	if len(parts) != 4 {
		return nil, false
	}
	return map[string]string{
		"tenantId": parts[0], "taskId": parts[1], "nonce": parts[2], "expires": parts[3],
	}, true
}
