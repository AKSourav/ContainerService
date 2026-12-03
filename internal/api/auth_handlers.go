package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/aksourav/ecs/internal/auth"
)

type signupRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Org      string `json:"org"`
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (s *Server) signup(w http.ResponseWriter, r *http.Request) {
	var req signupRequest
	if !decode(w, r, &req) {
		return
	}
	if _, err := s.auth.Signup(r.Context(), req.Email, req.Password, req.Org); err != nil {
		if errors.Is(err, auth.ErrEmailTaken) {
			respond(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		if isUserError(err) {
			badRequest(w, err)
			return
		}
		internal(w, s.log, err)
		return
	}

	session, err := s.auth.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	s.setSessionCookie(w, session.Token, session.ExpiresAt)
	respond(w, http.StatusCreated, session)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if !decode(w, r, &req) {
		return
	}
	session, err := s.auth.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		respond(w, http.StatusUnauthorized, map[string]string{"error": auth.ErrBadLogin.Error()})
		return
	}
	s.setSessionCookie(w, session.Token, session.ExpiresAt)
	respond(w, http.StatusOK, session)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if token := sessionToken(r); token != "" {
		s.auth.Logout(r.Context(), token)
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	acct, err := s.auth.AccountForSession(r.Context(), sessionToken(r))
	if err != nil {
		acct = auth.Account{TenantID: id.TenantID}
	}
	quota, err := s.store.Quota(r.Context(), id.TenantID)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	cpu, memory, tasks, err := s.store.RunningTaskSpend(r.Context(), id.TenantID)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	keyID, _ := s.auth.APIKeyFor(r.Context(), id.TenantID)

	respond(w, http.StatusOK, map[string]any{
		"account": acct,
		"quota":   quota,
		"usage":   map[string]int{"cpu": cpu, "memory": memory, "tasks": tasks},
		"apiKeyId": keyID,
	})
}

func (s *Server) rotateKey(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	keyID, secret, err := s.auth.RotateAPIKey(r.Context(), id.TenantID)
	if err != nil {
		internal(w, s.log, err)
		return
	}
	respond(w, http.StatusOK, map[string]string{
		"keyId": keyID, "secret": secret, "token": keyID + ":" + secret,
	})
}

const sessionCookie = "ecs_session"

func (s *Server) setSessionCookie(w http.ResponseWriter, token string, expires any) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int((24 * 60 * 60)),
	})
}

func sessionToken(r *http.Request) string {
	if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
		return c.Value
	}
	header := r.Header.Get("Authorization")
	if strings.HasPrefix(header, "Session ") {
		return strings.TrimPrefix(header, "Session ")
	}
	return ""
}

func isUserError(err error) bool {
	return errors.Is(err, auth.ErrWeakPassword) ||
		strings.Contains(err.Error(), "required") ||
		strings.Contains(err.Error(), "valid email")
}
