package httpapi

import (
	"crypto/rand"
	"errors"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/lilya/practice/internal/auth"
	"github.com/lilya/practice/internal/store"
)

// inviteTTL is how long an unopened invite link stays valid.
const inviteTTL = 7 * 24 * time.Hour

// adminCreateInvite creates a one-time sign-up link for an email. The link's
// token is returned only here; the database keeps its hash, so a lost link
// is replaced by inviting the same email again (which revokes the old one).
func (s *Server) adminCreateInvite(w http.ResponseWriter, r *http.Request) {
	admin, _ := userFrom(r.Context())
	var in struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	email := normalizeEmail(in.Email)
	if !validEmail(email) {
		writeError(w, http.StatusBadRequest, "invalid_email", "please enter a valid email")
		return
	}
	role := in.Role
	if role == "" {
		role = store.RoleMember
	}
	if role != store.RoleMember && role != store.RoleAdmin {
		writeError(w, http.StatusBadRequest, "invalid_role", "role must be member or admin")
		return
	}
	if _, err := s.Store.UserByEmail(r.Context(), email); err == nil {
		writeError(w, http.StatusConflict, "email_taken", "an account with this email already exists")
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		s.internalError(w, r, err)
		return
	}
	token, hash, err := auth.NewToken()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	inv, err := s.Store.CreateInvite(r.Context(), email, role, hash, admin.ID, time.Now().Add(inviteTTL))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// The token goes in the fragment: browsers never send it to the server,
	// so it stays out of access logs. The web app reads it and POSTs it.
	writeJSON(w, http.StatusCreated, map[string]any{"invite": inv, "url": s.Cfg.PublicURL + "/invite#" + token})
}

func (s *Server) adminListInvites(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.ListInvites(r.Context(), 200)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) adminRevokeInvite(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r, "id")
	if !ok {
		return
	}
	if err := s.Store.RevokeInvite(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "no pending invite with this id")
		return
	} else if err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// acceptInvite spends an invite link: it creates the account with a random
// password, signs the browser in and returns that password once, so the
// person can keep it or change it (PATCH /me) along with their email.
// It is a POST made by the web app, not a GET on the link itself, so mail
// scanners that prefetch links cannot spend the invite.
func (s *Server) acceptInvite(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	ipKey, ok := s.checkInviteToken(w, r, &in.Token)
	if !ok {
		return
	}
	password, err := randomPassword(16)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	user, err := s.Store.AcceptInvite(r.Context(), auth.HashToken(in.Token), hash)
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.loginLimiter.Hit(ipKey)
		writeError(w, http.StatusNotFound, "invite_invalid", "this invite link is not valid")
		return
	case errors.Is(err, store.ErrInviteUsed):
		writeError(w, http.StatusGone, "invite_used", "this invite link has already been used")
		return
	case errors.Is(err, store.ErrInviteExpired):
		writeError(w, http.StatusGone, "invite_expired", "this invite link has expired")
		return
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "email_taken", "an account with this email already exists, please sign in")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	// Whoever was signed in in this browser before is signed out: the
	// session cookie now belongs to the new account.
	if sess, ok := sessionFrom(r.Context()); ok {
		if err := s.Store.DeleteSession(r.Context(), sess.ID); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	resp, ok := s.newSession(w, r, user, "web")
	if !ok {
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		authResponse
		Password string `json:"password"`
	}{resp, password})
}

// checkInviteToken rate-limits invite lookups by IP (only bad tokens count,
// to slow down guessing) and rejects malformed tokens.
func (s *Server) checkInviteToken(w http.ResponseWriter, r *http.Request, token *string) (ipKey string, ok bool) {
	ipKey = "invite-ip:" + s.clientIP(r)
	if s.loginLimiter.Blocked(ipKey) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many attempts, try again later")
		return ipKey, false
	}
	*token = strings.TrimSpace(*token)
	if *token == "" || len(*token) > 200 {
		s.loginLimiter.Hit(ipKey)
		writeError(w, http.StatusNotFound, "invite_invalid", "this invite link is not valid")
		return ipKey, false
	}
	return ipKey, true
}

// inviteStatus reports an invite's state without spending it, so the web app
// can tell a signed-in visitor that their link is already used before
// offering to switch accounts.
func (s *Server) inviteStatus(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	ipKey, ok := s.checkInviteToken(w, r, &in.Token)
	if !ok {
		return
	}
	inv, err := s.Store.InviteByTokenHash(r.Context(), auth.HashToken(in.Token))
	if errors.Is(err, store.ErrNotFound) {
		s.loginLimiter.Hit(ipKey)
		writeError(w, http.StatusNotFound, "invite_invalid", "this invite link is not valid")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"email": inv.Email, "status": inv.Status})
}

// updateMe changes the signed-in user's email and/or password. It needs the
// current password (for invited users, the generated one they were shown).
func (s *Server) updateMe(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r.Context())
	sess, _ := sessionFrom(r.Context())
	var in struct {
		CurrentPassword string  `json:"current_password"`
		Email           *string `json:"email"`
		NewPassword     *string `json:"new_password"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if !s.loginLimiter.Allow("pwchange-user:" + u.Email) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many attempts, try again later")
		return
	}
	ok, err := auth.VerifyPassword(in.CurrentPassword, u.PasswordHash)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_credentials", "current password is wrong")
		return
	}
	var email, hash *string
	if in.Email != nil {
		e := normalizeEmail(*in.Email)
		if !validEmail(e) {
			writeError(w, http.StatusBadRequest, "invalid_email", "please enter a valid email")
			return
		}
		if !strings.EqualFold(e, u.Email) {
			email = &e
		}
	}
	if in.NewPassword != nil && *in.NewPassword != in.CurrentPassword {
		if err := auth.ValidatePassword(*in.NewPassword); err != nil {
			writeError(w, http.StatusBadRequest, "weak_password", err.Error())
			return
		}
		h, err := auth.HashPassword(*in.NewPassword)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		hash = &h
	}
	if email == nil && hash == nil {
		writeJSON(w, http.StatusOK, map[string]any{"user": u})
		return
	}
	user, err := s.Store.UpdateCredentials(r.Context(), u.ID, email, hash)
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "email_taken", "an account with this email already exists")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if hash != nil {
		// Same as changePassword: sign out every other device and the bot.
		if err := s.Store.DeleteUserSessions(r.Context(), u.ID, sess.ID); err != nil {
			s.internalError(w, r, err)
			return
		}
		if err := s.Store.UnlinkUserTelegram(r.Context(), u.ID); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": user})
}

// passwordAlphabet leaves out look-alike characters (0/O, 1/l/I), since the
// generated password is shown to a person who may type it elsewhere.
const passwordAlphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func randomPassword(n int) (string, error) {
	max := big.NewInt(int64(len(passwordAlphabet)))
	b := make([]byte, n)
	for i := range b {
		k, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b[i] = passwordAlphabet[k.Int64()]
	}
	return string(b), nil
}
