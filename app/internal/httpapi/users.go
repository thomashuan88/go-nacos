package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"user-api/internal/store"
)

var usernamePattern = regexp.MustCompile(`^[a-z0-9_.-]{3,64}$`)

var validRoles = map[string]struct{}{
	"user":   {},
	"editor": {},
	"admin":  {},
}

// rejectIfReadOnly enforces the hot-reloadable features.read_only flag from
// Nacos config on all mutating endpoints. It returns true if it wrote a response.
func (s *Server) rejectIfReadOnly(w http.ResponseWriter) bool {
	if s.cfg.Current().Features.ReadOnly {
		writeError(w, http.StatusServiceUnavailable, "service is in read-only mode (features.read_only=true in Nacos config)")
		return true
	}
	return false
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()

	users, err := s.store.List(ctx)
	if err != nil {
		s.log.Error("list users failed", "err", err)
		writeError(w, http.StatusInternalServerError, "failed to list users")
		return
	}
	writeJSON(w, http.StatusOK, listResponse{Total: len(users), Items: users})
}

func (s *Server) handleGetUser(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()

	user, err := s.store.Get(ctx, id)
	if err != nil {
		s.writeStoreError(w, err, "get user")
		return
	}
	writeJSON(w, http.StatusOK, user)
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	if s.rejectIfReadOnly(w) {
		return
	}
	var in store.UserInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	in, err := normalizeUserInput(in)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()

	user, err := s.store.Create(ctx, in)
	if err != nil {
		s.writeStoreError(w, err, "create user")
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/v1/users/%d", user.ID))
	writeJSON(w, http.StatusCreated, user)
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	if s.rejectIfReadOnly(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var in store.UserInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	in, err := normalizeUserInput(in)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()

	user, err := s.store.Update(ctx, id, in)
	if err != nil {
		s.writeStoreError(w, err, "update user")
		return
	}
	writeJSON(w, http.StatusOK, user)
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	if s.rejectIfReadOnly(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()

	if err := s.store.Delete(ctx, id); err != nil {
		s.writeStoreError(w, err, "delete user")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func parseID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "id must be a positive integer")
		return 0, false
	}
	return id, true
}

func normalizeUserInput(in store.UserInput) (store.UserInput, error) {
	in.Username = strings.ToLower(strings.TrimSpace(in.Username))
	in.Email = strings.ToLower(strings.TrimSpace(in.Email))
	in.FullName = strings.TrimSpace(in.FullName)
	in.Role = strings.ToLower(strings.TrimSpace(in.Role))
	if in.Role == "" {
		in.Role = "user"
	}

	if !usernamePattern.MatchString(in.Username) {
		return in, errors.New("username must be 3-64 characters and contain only letters, digits, '.', '_' or '-'")
	}
	if len(in.Email) > 128 {
		return in, errors.New("email must be at most 128 characters")
	}
	addr, err := mail.ParseAddress(in.Email)
	if err != nil || addr.Address != in.Email {
		return in, errors.New("email must be a valid email address")
	}
	if in.FullName == "" || utf8.RuneCountInString(in.FullName) > 128 {
		return in, errors.New("full_name is required and must be at most 128 characters")
	}
	if _, ok := validRoles[in.Role]; !ok {
		return in, errors.New("role must be one of: user, editor, admin")
	}
	return in, nil
}

func (s *Server) writeStoreError(w http.ResponseWriter, err error, action string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "user not found")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	default:
		s.log.Error("store operation failed", "action", action, "err", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}
