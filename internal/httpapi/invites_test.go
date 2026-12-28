package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lilya/practice/internal/auth"
	"github.com/lilya/practice/internal/config"
	"github.com/lilya/practice/internal/db"
	"github.com/lilya/practice/internal/pipeline"
	"github.com/lilya/practice/internal/store"
)

func TestRandomPassword(t *testing.T) {
	a, err := randomPassword(16)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := randomPassword(16)
	if len(a) != 16 || a == b {
		t.Fatalf("got %q and %q", a, b)
	}
	if auth.ValidatePassword(a) != nil {
		t.Fatalf("generated password %q fails the password policy", a)
	}
	for _, c := range a {
		if !strings.ContainsRune(passwordAlphabet, c) {
			t.Fatalf("unexpected character %q", c)
		}
	}
}

// client is a browser-like API client with its own cookie jar.
type client struct {
	t    *testing.T
	base string
	http *http.Client
}

func newClient(t *testing.T, base string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: t, base: base, http: &http.Client{Jar: jar}}
}

func (c *client) do(method, path string, body any, out any) int {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+"/api/v1"+path, rd)
	req.Header.Set("X-Requested-With", "test")
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		_ = json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode
}

type apiErr struct {
	Error apiError `json:"error"`
}

// Requires TEST_DATABASE_URL (an empty, disposable database).
func TestInviteFlow(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool, err := db.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool, log); err != nil {
		t.Fatal(err)
	}
	st := store.New(pool)
	srv := &Server{
		Cfg:      config.Config{PublicURL: "https://practice.test", SessionTTL: time.Hour},
		Store:    st,
		Pipeline: &pipeline.Pipeline{},
		Log:      log,
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	hash, _ := auth.HashPassword("admin-password")
	if _, err := st.CreateUser(ctx, "invite-admin@example.com", "", store.RoleAdmin, hash); err != nil {
		t.Fatal(err)
	}
	admin := newClient(t, ts.URL)
	if code := admin.do("POST", "/auth/login", map[string]string{"email": "invite-admin@example.com", "password": "admin-password"}, nil); code != 200 {
		t.Fatalf("admin login: %d", code)
	}

	// Members cannot invite.
	if code := newClient(t, ts.URL).do("POST", "/admin/invites", map[string]string{"email": "x@example.com"}, nil); code != 401 {
		t.Fatalf("anonymous invite: %d", code)
	}
	// Existing accounts cannot be invited.
	var e apiErr
	if code := admin.do("POST", "/admin/invites", map[string]string{"email": "invite-admin@example.com"}, &e); code != 409 {
		t.Fatalf("invite existing: %d %v", code, e)
	}

	var created struct {
		Invite store.Invite `json:"invite"`
		URL    string       `json:"url"`
	}
	invite := func() string {
		t.Helper()
		if code := admin.do("POST", "/admin/invites", map[string]string{"email": " New.Member@Example.com "}, &created); code != 201 {
			t.Fatalf("create invite: %d", code)
		}
		prefix := "https://practice.test/invite#"
		if !strings.HasPrefix(created.URL, prefix) || created.Invite.Status != store.InvitePending || created.Invite.Email != "new.member@example.com" {
			t.Fatalf("unexpected invite: %+v", created)
		}
		return strings.TrimPrefix(created.URL, prefix)
	}
	oldToken := invite()
	oldID := created.Invite.ID
	token := invite() // re-inviting revokes the first link

	guest := newClient(t, ts.URL)
	if code := guest.do("POST", "/auth/invite", map[string]string{"token": oldToken}, &e); code != 410 || e.Error.Code != "invite_expired" {
		t.Fatalf("revoked link: %d %+v", code, e)
	}
	if code := guest.do("POST", "/auth/invite", map[string]string{"token": "nope"}, &e); code != 404 || e.Error.Code != "invite_invalid" {
		t.Fatalf("bad link: %d %+v", code, e)
	}

	var status map[string]string
	if code := guest.do("POST", "/auth/invite/status", map[string]string{"token": token}, &status); code != 200 ||
		status["status"] != store.InvitePending || status["email"] != "new.member@example.com" {
		t.Fatalf("status before accepting: %d %v", code, status)
	}

	var accepted struct {
		User     store.User `json:"user"`
		Password string     `json:"password"`
	}
	if code := guest.do("POST", "/auth/invite", map[string]string{"token": token}, &accepted); code != 201 {
		t.Fatalf("accept: %d", code)
	}
	if accepted.User.Email != "new.member@example.com" || accepted.User.Role != store.RoleMember || len(accepted.Password) != 16 {
		t.Fatalf("accepted: %+v", accepted)
	}
	// The link is single-use.
	if code := newClient(t, ts.URL).do("POST", "/auth/invite", map[string]string{"token": token}, &e); code != 410 || e.Error.Code != "invite_used" {
		t.Fatalf("second use: %d %+v", code, e)
	}
	if code := guest.do("POST", "/auth/invite/status", map[string]string{"token": token}, &status); code != 200 || status["status"] != store.InviteUsed {
		t.Fatalf("status after accepting: %d %v", code, status)
	}
	// The guest is signed in.
	var me struct{ User store.User }
	if code := guest.do("GET", "/me", nil, &me); code != 200 || me.User.ID != accepted.User.ID {
		t.Fatalf("me: %d %+v", code, me)
	}

	// Change email and password with the generated password.
	if code := guest.do("PATCH", "/me", map[string]any{"current_password": "wrong-password", "email": "a@example.com"}, nil); code != 400 {
		t.Fatalf("wrong current password: %d", code)
	}
	if code := guest.do("PATCH", "/me", map[string]any{"current_password": accepted.Password, "email": "invite-admin@example.com"}, &e); code != 409 {
		t.Fatalf("taken email: %d", code)
	}
	if code := guest.do("PATCH", "/me", map[string]any{"current_password": accepted.Password, "new_password": "short"}, &e); code != 400 || e.Error.Code != "weak_password" {
		t.Fatalf("weak password: %d %+v", code, e)
	}
	if code := guest.do("PATCH", "/me", map[string]any{
		"current_password": accepted.Password, "email": "Chosen@Example.com", "new_password": "my-own-password",
	}, &me); code != 200 || me.User.Email != "chosen@example.com" {
		t.Fatalf("update me: %d %+v", code, me)
	}
	if code := newClient(t, ts.URL).do("POST", "/auth/login", map[string]string{"email": "chosen@example.com", "password": "my-own-password"}, nil); code != 200 {
		t.Fatalf("login with new credentials: %d", code)
	}

	var list struct{ Items []store.Invite }
	if code := admin.do("GET", "/admin/invites", nil, &list); code != 200 {
		t.Fatalf("list: %d", code)
	}
	statuses := map[int64]string{}
	for _, i := range list.Items {
		statuses[i.ID] = i.Status
		if i.ID == created.Invite.ID && (i.UserEmail == nil || *i.UserEmail != "chosen@example.com") {
			t.Fatalf("used invite should point to the account: %+v", i)
		}
	}
	if statuses[oldID] != store.InviteRevoked || statuses[created.Invite.ID] != store.InviteUsed {
		t.Fatalf("statuses: %v", statuses)
	}
	if code := admin.do("DELETE", "/admin/invites/"+itoa(created.Invite.ID), nil, nil); code != 404 {
		t.Fatalf("revoking a used invite: %d", code)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
