package adminkit

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type testKey struct {
	kid  string
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
}

func newKey(t *testing.T, kid string) testKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return testKey{kid, priv, pub}
}

func (k testKey) jwks() *JWKS { return &JWKS{Keys: []JWK{PublicJWK(k.kid, k.pub)}} }

var testNow = time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)

func claims(jti string) Claims {
	return Claims{
		Issuer: DefaultIssuer, Audience: "mark2do", Subject: "8f3c0000-0000-4000-8000-000000000001", Name: "Ada",
		Perms: []string{"users.view"}, Method: "GET", Path: "/admin/v1/users",
		IssuedAt: testNow.Unix(), Expires: testNow.Add(TokenLifetime).Unix(), ID: jti,
	}
}

func verifier(t *testing.T, keys *JWKS) *Verifier {
	t.Helper()
	v, err := NewVerifier(VerifierConfig{AppKey: "mark2do", Keys: keys, Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestVerifyAccepts(t *testing.T) {
	k := newKey(t, "k1")
	tok, err := SignToken(k.priv, k.kid, claims("a"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := verifier(t, k.jwks()).Verify(context.Background(), tok, "GET", "/admin/v1/users")
	if err != nil {
		t.Fatal(err)
	}
	if a.Sub != "8f3c0000-0000-4000-8000-000000000001" || a.Name != "Ada" || !a.Has("users.view") || a.Has("x") || a.System() {
		t.Fatalf("unexpected actor %+v", a)
	}
}

func TestVerifyRejects(t *testing.T) {
	k := newKey(t, "k1")
	other := newKey(t, "k1")
	cases := []struct {
		name   string
		mutate func(*Claims)
		key    testKey
		method string
		path   string
		reason string
	}{
		{name: "wrong signature", key: other, reason: "bad signature"},
		{name: "wrong audience", mutate: func(c *Claims) { c.Audience = "biubiu" }, reason: "unexpected aud"},
		{name: "wrong issuer", mutate: func(c *Claims) { c.Issuer = "https://evil.example" }, reason: "unexpected iss"},
		{name: "expired", mutate: func(c *Claims) {
			c.IssuedAt = testNow.Add(-2 * time.Minute).Unix()
			c.Expires = testNow.Add(-time.Minute).Unix()
		}, reason: "token expired"},
		{name: "future", mutate: func(c *Claims) {
			c.IssuedAt = testNow.Add(time.Minute).Unix()
			c.Expires = testNow.Add(2 * time.Minute).Unix()
		}, reason: "issued in the future"},
		{name: "too long", mutate: func(c *Claims) { c.Expires = testNow.Add(time.Hour).Unix() }, reason: "lifetime too long"},
		{name: "method", method: "POST", reason: "htm"},
		{name: "path", path: "/admin/v1/users/x", reason: "htu"},
		{name: "no jti", mutate: func(c *Claims) { c.ID = "" }, reason: "missing jti"},
		{name: "no sub", mutate: func(c *Claims) { c.Subject = "" }, reason: "missing sub"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := claims("j-" + tc.name)
			if tc.mutate != nil {
				tc.mutate(&c)
			}
			key := k
			if tc.key.priv != nil {
				key = tc.key
			}
			tok, err := SignToken(key.priv, key.kid, c)
			if err != nil {
				t.Fatal(err)
			}
			method, path := "GET", "/admin/v1/users"
			if tc.method != "" {
				method = tc.method
			}
			if tc.path != "" {
				path = tc.path
			}
			_, err = verifier(t, k.jwks()).Verify(context.Background(), tok, method, path)
			var e *Error
			if !errors.As(err, &e) || e.Code != "invalid-token" || !strings.Contains(e.Reason, tc.reason) {
				t.Fatalf("want invalid-token %q, got %v", tc.reason, err)
			}
		})
	}
}

func TestVerifyRejectsReplayAndWrongType(t *testing.T) {
	k := newKey(t, "k1")
	v := verifier(t, k.jwks())
	tok, _ := SignToken(k.priv, k.kid, claims("once"))
	if _, err := v.Verify(context.Background(), tok, "GET", "/admin/v1/users"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(context.Background(), tok, "GET", "/admin/v1/users"); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Fatalf("replay accepted: %v", err)
	}
	// typ 不同（例如 OIDC 的 ID Token）
	h := b64.EncodeToString([]byte(`{"alg":"EdDSA","kid":"k1","typ":"JWT"}`))
	p, _ := json.Marshal(claims("typ"))
	input := h + "." + b64.EncodeToString(p)
	bad := input + "." + b64.EncodeToString(ed25519.Sign(k.priv, []byte(input)))
	if _, err := v.Verify(context.Background(), bad, "GET", "/admin/v1/users"); err == nil {
		t.Fatal("wrong typ accepted")
	}
	if _, err := v.Verify(context.Background(), "a.b", "GET", "/"); err == nil {
		t.Fatal("malformed accepted")
	}
}

func TestVerifierFetchesJWKSAndRefetchesOnUnknownKid(t *testing.T) {
	k1, k2 := newKey(t, "k1"), newKey(t, "k2")
	var current atomic.Value
	current.Store(k1.jwks())
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(current.Load())
	}))
	defer srv.Close()
	now := testNow
	v, err := NewVerifier(VerifierConfig{AppKey: "mark2do", JWKSURL: srv.URL, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	sign := func(k testKey, jti string) string {
		c := claims(jti)
		c.IssuedAt, c.Expires = now.Unix(), now.Add(TokenLifetime).Unix()
		tok, _ := SignToken(k.priv, k.kid, c)
		return tok
	}
	if _, err := v.Verify(context.Background(), sign(k1, "1"), "GET", "/admin/v1/users"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(context.Background(), sign(k1, "2"), "GET", "/admin/v1/users"); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Fatalf("JWKS fetched %d times, want 1 (cached)", hits.Load())
	}
	// Console 輪替金鑰：遇到未知的 kid 時重新取得（每分鐘最多一次）
	current.Store(&JWKS{Keys: []JWK{PublicJWK("k1", k1.pub), PublicJWK("k2", k2.pub)}})
	now = now.Add(2 * time.Minute)
	if _, err := v.Verify(context.Background(), sign(k2, "3"), "GET", "/admin/v1/users"); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 2 {
		t.Fatalf("JWKS fetched %d times, want 2", hits.Load())
	}
}

func TestServerChecksTokenAndPermission(t *testing.T) {
	k := newKey(t, "k1")
	s := NewServer(verifier(t, k.jwks()))
	s.Handle("GET /admin/v1/users", PermUsersView, func(w http.ResponseWriter, r *http.Request, a *Actor) error {
		WriteJSON(w, 200, map[string]string{"sub": a.Sub})
		return nil
	})
	s.Handle("GET /admin/v1/fail", "", func(w http.ResponseWriter, r *http.Request, a *Actor) error {
		return Conflict(T("不可以。", "Not allowed."))
	})
	do := func(path string, c *Claims) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		if c != nil {
			tok, _ := SignToken(k.priv, k.kid, *c)
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec
	}
	if rec := do("/admin/v1/users", nil); rec.Code != 401 {
		t.Fatalf("no token: %d", rec.Code)
	}
	c := claims("p1")
	if rec := do("/admin/v1/users", &c); rec.Code != 200 {
		t.Fatalf("ok: %d %s", rec.Code, rec.Body)
	}
	c = claims("p2")
	c.Perms = nil
	rec := do("/admin/v1/users", &c)
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), `"permission":"users.view"`) {
		t.Fatalf("no permission: %d %s", rec.Code, rec.Body)
	}
	c = claims("p3")
	c.Path = "/admin/v1/fail"
	rec = do("/admin/v1/fail", &c)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), `"zh-HK":"不可以。"`) || rec.Header().Get("Content-Type") != "application/problem+json" {
		t.Fatalf("conflict: %d %s", rec.Code, rec.Body)
	}
	if rec := do("/admin/v1/nope", nil); rec.Code != 404 {
		t.Fatalf("unknown path: %d", rec.Code)
	}
}

func TestRequestHelpers(t *testing.T) {
	r := httptest.NewRequest("GET", "/x?limit=500&q=+ada+&status=pending&created_from=2026-11-01&created_to=2026-11-02&flag=true", nil)
	p := ParseList(r)
	if p.Limit != MaxLimit || p.Q != "ada" || p.Get("status") != "pending" || p.Filters.Has("q") {
		t.Fatalf("unexpected params %+v", p)
	}
	if b, ok := p.Bool("flag"); !b || !ok {
		t.Fatal("bool filter")
	}
	from, to := p.DateRange("created")
	if from.Format(time.RFC3339) != "2026-11-01T00:00:00+08:00" || to.Format(time.RFC3339) != "2026-11-03T00:00:00+08:00" {
		t.Fatalf("date range %v %v", from, to)
	}
	type cur struct{ ID string }
	var c cur
	if err := DecodeCursor(EncodeCursor(cur{"t_9"}), &c); err != nil || c.ID != "t_9" {
		t.Fatal("cursor round trip")
	}
	if err := DecodeCursor("!!", &c); err == nil {
		t.Fatal("bad cursor accepted")
	}
	page := NewPage([]int{1, 2, 3}, 2, func(last int) any { return last })
	if len(page.Items) != 2 || page.Next == nil {
		t.Fatalf("page %+v", page)
	}
	if empty := NewPage[int](nil, 2, nil); empty.Items == nil || empty.Next != nil {
		t.Fatal("empty page")
	}

	body := strings.NewReader(`{"until":"2026-01-01T00:00:00Z","reason":""}`)
	req := httptest.NewRequest("PUT", "/x", body)
	_, err := DecodeRestriction(req, testNow)
	var e *Error
	if !errors.As(err, &e) || e.Fields["reason"].ZH == "" || e.Fields["until"].ZH == "" {
		t.Fatalf("restriction validation: %v", err)
	}
	req = httptest.NewRequest("POST", "/x", strings.NewReader(`{"reason":" spam ","input":{"tags":["a"," a ","b",""],"notify":false,"n":3}}`))
	a, err := DecodeAction(req)
	if err != nil || a.Reason != "spam" || len(a.Strings("tags")) != 2 || a.Bool("notify", true) || a.Bool("missing", true) != true {
		t.Fatalf("action %+v %v", a, err)
	}
	if n, ok := a.Number("n"); !ok || n != 3 {
		t.Fatal("number")
	}
	if !IsSub("8f3c0000-0000-4000-8000-000000000001") || IsSub("local:1") {
		t.Fatal("IsSub")
	}
	if id, ok := ParseLocalRef(LocalRef("42")); !ok || id != "42" {
		t.Fatal("local ref")
	}
}
