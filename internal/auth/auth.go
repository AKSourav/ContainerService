package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrUnauthorized = errors.New("unauthorized")

type Identity struct {
	TenantID string
	KeyID    string
}

type ctxKey struct{}

func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

func FromContext(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(ctxKey{}).(Identity)
	return id, ok
}

type Authenticator struct {
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) *Authenticator { return &Authenticator{pool: pool} }

func Hash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

func GenerateKey() (keyID, secret string) {
	idBytes := make([]byte, 8)
	secretBytes := make([]byte, 24)
	rand.Read(idBytes)
	rand.Read(secretBytes)
	return "key-" + hex.EncodeToString(idBytes), hex.EncodeToString(secretBytes)
}

func (a *Authenticator) IssueKey(ctx context.Context, tenantID string) (keyID, secret string, err error) {
	keyID, secret = GenerateKey()
	_, err = a.pool.Exec(ctx,
		`INSERT INTO api_keys (id, tenant_id, secret_hash) VALUES ($1, $2, $3)`,
		keyID, tenantID, Hash(secret))
	if err != nil {
		return "", "", err
	}
	return keyID, secret, nil
}

func (a *Authenticator) Authenticate(ctx context.Context, keyID, secret string) (Identity, error) {
	var tenantID string
	var hash []byte
	err := a.pool.QueryRow(ctx,
		`SELECT tenant_id, secret_hash FROM api_keys WHERE id = $1 AND revoked_at IS NULL`, keyID).
		Scan(&tenantID, &hash)
	if err != nil {
		return Identity{}, ErrUnauthorized
	}
	if subtle.ConstantTimeCompare(hash, Hash(secret)) != 1 {
		return Identity{}, ErrUnauthorized
	}
	return Identity{TenantID: tenantID, KeyID: keyID}, nil
}

func (a *Authenticator) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keyID, secret, ok := parseBearer(r.Header.Get("Authorization"))
		if !ok {
			unauthorized(w)
			return
		}
		id, err := a.Authenticate(r.Context(), keyID, secret)
		if err != nil {
			unauthorized(w)
			return
		}
		next.ServeHTTP(w, r.WithContext(WithIdentity(r.Context(), id)))
	})
}

func parseBearer(header string) (keyID, secret string, ok bool) {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return "", "", false
	}
	token := strings.TrimPrefix(header, prefix)
	keyID, secret, found := strings.Cut(token, ":")
	if !found || keyID == "" || secret == "" {
		return "", "", false
	}
	return keyID, secret, true
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="ecs"`)
	http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
}
