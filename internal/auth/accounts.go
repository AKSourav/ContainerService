package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/pbkdf2"
)

var (
	ErrEmailTaken   = errors.New("that email is already registered")
	ErrBadLogin     = errors.New("incorrect email or password")
	ErrWeakPassword = errors.New("password must be at least 8 characters")
)

type Account struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"tenantId"`
	Email     string    `json:"email"`
	Org       string    `json:"org"`
	CreatedAt time.Time `json:"createdAt"`
}

type Session struct {
	Token     string    `json:"token"`
	Account   Account   `json:"account"`
	ExpiresAt time.Time `json:"expiresAt"`
}

const (
	pbkdf2Iterations = 120_000
	pbkdf2KeyLen     = 32
	sessionLifetime  = 24 * time.Hour
)

func HashPassword(password string) (salt, hash []byte) {
	salt = make([]byte, 16)
	rand.Read(salt)
	return salt, pbkdf2.Key([]byte(password), salt, pbkdf2Iterations, pbkdf2KeyLen, sha256.New)
}

func VerifyPassword(password string, salt, hash []byte) bool {
	got := pbkdf2.Key([]byte(password), salt, pbkdf2Iterations, pbkdf2KeyLen, sha256.New)
	return subtle.ConstantTimeCompare(got, hash) == 1
}

func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func ValidateSignup(email, password, org string) error {
	if !strings.Contains(email, "@") || len(email) < 5 {
		return errors.New("enter a valid email address")
	}
	if len(password) < 8 {
		return ErrWeakPassword
	}
	if strings.TrimSpace(org) == "" {
		return errors.New("organization name is required")
	}
	return nil
}

func NewSessionToken() (token string, hash []byte) {
	raw := make([]byte, 32)
	rand.Read(raw)
	token = hex.EncodeToString(raw)
	sum := sha256.Sum256([]byte(token))
	return token, sum[:]
}

func HashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func SessionExpiry() time.Time { return time.Now().Add(sessionLifetime) }

func (a *Authenticator) Signup(ctx context.Context, email, password, org string) (Account, error) {
	email = NormalizeEmail(email)
	if err := ValidateSignup(email, password, org); err != nil {
		return Account{}, err
	}

	var exists bool
	err := a.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM accounts WHERE email = $1)`, email).Scan(&exists)
	if err != nil {
		return Account{}, err
	}
	if exists {
		return Account{}, ErrEmailTaken
	}

	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return Account{}, err
	}
	defer tx.Rollback(ctx)

	tenantID := newID("tenant")
	if _, err := tx.Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)`, tenantID, uniqueOrg(org, tenantID)); err != nil {
		return Account{}, fmt.Errorf("create tenant: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO quotas (tenant_id, max_cpu, max_memory, max_tasks, max_volume_gib)
		 VALUES ($1, 8000, 16384, 20, 500)`, tenantID); err != nil {
		return Account{}, fmt.Errorf("create quota: %w", err)
	}

	salt, hash := HashPassword(password)
	acct := Account{ID: newID("acct"), TenantID: tenantID, Email: email, Org: org}
	err = tx.QueryRow(ctx,
		`INSERT INTO accounts (id, tenant_id, email, org, salt, password_hash)
		 VALUES ($1, $2, $3, $4, $5, $6) RETURNING created_at`,
		acct.ID, tenantID, email, org, salt, hash).Scan(&acct.CreatedAt)
	if err != nil {
		return Account{}, fmt.Errorf("create account: %w", err)
	}

	keyID, secret := GenerateKey()
	if _, err := tx.Exec(ctx,
		`INSERT INTO api_keys (id, tenant_id, secret_hash) VALUES ($1, $2, $3)`,
		keyID, tenantID, Hash(secret)); err != nil {
		return Account{}, fmt.Errorf("issue api key: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Account{}, err
	}
	return acct, nil
}

func uniqueOrg(org, tenantID string) string {
	return org + " (" + tenantID[len(tenantID)-6:] + ")"
}

func (a *Authenticator) Login(ctx context.Context, email, password string) (Session, error) {
	email = NormalizeEmail(email)

	var acct Account
	var salt, hash []byte
	err := a.pool.QueryRow(ctx,
		`SELECT id, tenant_id, email, org, salt, password_hash, created_at
		 FROM accounts WHERE email = $1`, email).
		Scan(&acct.ID, &acct.TenantID, &acct.Email, &acct.Org, &salt, &hash, &acct.CreatedAt)
	if err != nil {
		return Session{}, ErrBadLogin
	}
	if !VerifyPassword(password, salt, hash) {
		return Session{}, ErrBadLogin
	}

	token, tokenHash := NewSessionToken()
	expires := SessionExpiry()
	if _, err := a.pool.Exec(ctx,
		`INSERT INTO sessions (token_hash, account_id, expires_at) VALUES ($1, $2, $3)`,
		tokenHash, acct.ID, expires); err != nil {
		return Session{}, err
	}
	return Session{Token: token, Account: acct, ExpiresAt: expires}, nil
}

func (a *Authenticator) Logout(ctx context.Context, token string) error {
	_, err := a.pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, HashToken(token))
	return err
}

func (a *Authenticator) AccountForSession(ctx context.Context, token string) (Account, error) {
	var acct Account
	err := a.pool.QueryRow(ctx,
		`SELECT a.id, a.tenant_id, a.email, a.org, a.created_at
		 FROM sessions s JOIN accounts a ON a.id = s.account_id
		 WHERE s.token_hash = $1 AND s.expires_at > now()`, HashToken(token)).
		Scan(&acct.ID, &acct.TenantID, &acct.Email, &acct.Org, &acct.CreatedAt)
	if err != nil {
		return Account{}, ErrUnauthorized
	}
	return acct, nil
}

func (a *Authenticator) APIKeyFor(ctx context.Context, tenantID string) (string, error) {
	var keyID string
	err := a.pool.QueryRow(ctx,
		`SELECT id FROM api_keys WHERE tenant_id = $1 AND revoked_at IS NULL
		 ORDER BY created_at LIMIT 1`, tenantID).Scan(&keyID)
	return keyID, err
}

func (a *Authenticator) RotateAPIKey(ctx context.Context, tenantID string) (string, string, error) {
	if _, err := a.pool.Exec(ctx,
		`UPDATE api_keys SET revoked_at = now() WHERE tenant_id = $1 AND revoked_at IS NULL`,
		tenantID); err != nil {
		return "", "", err
	}
	return a.IssueKey(ctx, tenantID)
}

func newID(prefix string) string {
	b := make([]byte, 8)
	rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}
