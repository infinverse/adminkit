package adminkit

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	pathpkg "path"
	"strings"
	"sync"
	"time"
)

// Console 對 App 的 Token（PLAN.md §4.2）：Ed25519 簽章、60 秒內有效、只用一次、綁定方法與路徑。
const (
	TokenType     = "console-admin+jwt"
	DefaultIssuer = "https://console.infinverse.dev"
	// SystemSubject 是 Console 背景工作（取得 Manifest、摘要）的身分。
	SystemSubject = "system:console"
	// TokenLifetime 是 Console 簽發的有效時間；App 接受最多 maxLifetime（容許時鐘誤差）。
	TokenLifetime  = 60 * time.Second
	maxLifetime    = 120 * time.Second
	clockSkew      = 30 * time.Second
	jwksCacheTTL   = 10 * time.Minute
	jwksMinRefresh = 5 * time.Second
	jwksMinRetry   = 30 * time.Second
	maxSeenJTI     = 65536
)

// Claims 是 Token 的內容。
type Claims struct {
	Issuer    string   `json:"iss"`
	Audience  string   `json:"aud"`
	Subject   string   `json:"sub"`
	Name      string   `json:"name,omitempty"`
	Perms     []string `json:"perms"`
	Method    string   `json:"htm"`
	Path      string   `json:"htu"`
	RequestID string   `json:"req,omitempty"`
	IssuedAt  int64    `json:"iat"`
	Expires   int64    `json:"exp"`
	ID        string   `json:"jti"`
}

type header struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

var b64 = base64.RawURLEncoding

// SignToken 簽發 Token（Console 使用；App 的測試也可以用來產生 Token）。
func SignToken(key ed25519.PrivateKey, kid string, c Claims) (string, error) {
	h, err := json.Marshal(header{Alg: "EdDSA", Kid: kid, Typ: TokenType})
	if err != nil {
		return "", err
	}
	if c.Perms == nil {
		c.Perms = []string{}
	}
	p, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	input := b64.EncodeToString(h) + "." + b64.EncodeToString(p)
	sig := ed25519.Sign(key, []byte(input))
	return input + "." + b64.EncodeToString(sig), nil
}

// JWK 是一把 Ed25519 公鑰（RFC 8037）。
type JWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Kid string `json:"kid"`
	Use string `json:"use,omitempty"`
	Alg string `json:"alg,omitempty"`
}

type JWKS struct {
	Keys []JWK `json:"keys"`
}

// PublicJWK 把公鑰轉為 JWK。
func PublicJWK(kid string, pub ed25519.PublicKey) JWK {
	return JWK{Kty: "OKP", Crv: "Ed25519", X: b64.EncodeToString(pub), Kid: kid, Use: "sig", Alg: "EdDSA"}
}

func parseJWKS(s JWKS) map[string]ed25519.PublicKey {
	out := map[string]ed25519.PublicKey{}
	for _, k := range s.Keys {
		if k.Kty != "OKP" || k.Crv != "Ed25519" || k.Kid == "" {
			continue
		}
		x, err := b64.DecodeString(k.X)
		if err != nil || len(x) != ed25519.PublicKeySize {
			continue
		}
		out[k.Kid] = ed25519.PublicKey(x)
	}
	return out
}

// VerifierConfig 設定 Token 的驗證。
type VerifierConfig struct {
	// AppKey 是自己的 App key（Token 的 aud 必須相同）。
	AppKey string
	// JWKSURL 是 Console 公鑰的網址（內部網址，例如 http://console:8080/.well-known/jwks.json）。
	JWKSURL string
	// Keys：固定的公鑰（測試用）；設定時不取用 JWKSURL。
	Keys *JWKS
	// Issuer 預設為 DefaultIssuer。
	Issuer string
	Client *http.Client
	Now    func() time.Time
}

// Verifier 驗證 Console 簽發的 Token；可以在多個 goroutine 同時使用。
type Verifier struct {
	cfg VerifierConfig

	mu        sync.Mutex
	keys      map[string]ed25519.PublicKey
	fetchedAt time.Time
	lastFail  time.Time
	fetching  chan struct{}
	seen      map[string]time.Time // jti → 可以忘記的時間
	lastPrune time.Time
	prunes    int
}

// NewVerifier 建立 Verifier。
func NewVerifier(cfg VerifierConfig) (*Verifier, error) {
	if !ValidAppKey(cfg.AppKey) {
		return nil, fmt.Errorf("adminkit: invalid app key %q", cfg.AppKey)
	}
	if cfg.Keys == nil && cfg.JWKSURL == "" {
		return nil, errors.New("adminkit: JWKSURL is required")
	}
	if cfg.Issuer == "" {
		cfg.Issuer = DefaultIssuer
	}
	if cfg.Client == nil {
		cfg.Client = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	v := &Verifier{cfg: cfg, seen: map[string]time.Time{}}
	if cfg.Keys != nil {
		v.keys = parseJWKS(*cfg.Keys)
	}
	return v, nil
}

// Actor 是發出要求的管理員（或 Console 的背景工作）。
type Actor struct {
	Sub       string
	Name      string
	Perms     []string
	RequestID string
}

// System 回傳是否為 Console 的背景工作（取得 Manifest、摘要）。
func (a *Actor) System() bool { return a.Sub == SystemSubject }

// Has 回傳是否有某權限。
func (a *Actor) Has(perm string) bool {
	for _, p := range a.Perms {
		if p == perm {
			return true
		}
	}
	return false
}

func invalidToken(detail string) *Error {
	return &Error{Status: http.StatusUnauthorized, Code: "invalid-token", Title: "Invalid token", Reason: detail}
}

// Verify 驗證 Token；method、path 是實際要求的方法與路徑（r.Method、r.URL.EscapedPath()）。
func (v *Verifier) Verify(ctx context.Context, token, method, path string) (*Actor, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, invalidToken("malformed token")
	}
	var h header
	if err := decodePart(parts[0], &h); err != nil {
		return nil, invalidToken("malformed header")
	}
	if h.Alg != "EdDSA" || h.Typ != TokenType || h.Kid == "" {
		return nil, invalidToken("unexpected alg, typ or kid")
	}
	sig, err := b64.DecodeString(parts[2])
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, invalidToken("malformed signature")
	}
	pub, err := v.key(ctx, h.Kid)
	if err != nil {
		return nil, err
	}
	if !ed25519.Verify(pub, []byte(parts[0]+"."+parts[1]), sig) {
		return nil, invalidToken("bad signature")
	}
	var c Claims
	if err := decodePart(parts[1], &c); err != nil {
		return nil, invalidToken("malformed claims")
	}
	now := v.cfg.Now()
	exp, iat := time.Unix(c.Expires, 0), time.Unix(c.IssuedAt, 0)
	switch {
	case c.Issuer != v.cfg.Issuer:
		return nil, invalidToken("unexpected iss")
	case c.Audience != v.cfg.AppKey:
		return nil, invalidToken("unexpected aud")
	case c.Subject == "":
		return nil, invalidToken("missing sub")
	case c.ID == "" || len(c.ID) > 128:
		return nil, invalidToken("missing jti")
	case !now.Before(exp.Add(clockSkew)):
		return nil, invalidToken("token expired")
	case iat.After(now.Add(clockSkew)):
		return nil, invalidToken("token issued in the future")
	case exp.Sub(iat) > maxLifetime || exp.Before(iat):
		return nil, invalidToken("token lifetime too long")
	case c.Method != method:
		return nil, invalidToken("htm does not match the request method")
	case !canonicalHTU(c.Path) || c.Path != path:
		return nil, invalidToken("htu does not match the request path")
	}
	if !v.markSeen(c.ID, exp.Add(clockSkew), now) {
		return nil, invalidToken("token already used")
	}
	return &Actor{Sub: c.Subject, Name: c.Name, Perms: c.Perms, RequestID: c.RequestID}, nil
}

func canonicalHTU(p string) bool {
	if p == "" || p[0] != '/' || strings.Contains(p, "//") || strings.ContainsRune(p, 0) || pathpkg.Clean(p) != p {
		return false
	}
	for _, seg := range strings.Split(p[1:], "/") {
		low := strings.ToLower(seg)
		if low == "." || low == ".." || low == "%2e" || low == "%2e%2e" || low == ".%2e" || low == "%2e." {
			return false
		}
	}
	return true
}

func decodePart(s string, v any) error {
	b, err := b64.DecodeString(s)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// markSeen 記錄 jti；已用過或快取達上限時回傳 false。
func (v *Verifier) markSeen(jti string, forgetAt, now time.Time) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if now.Sub(v.lastPrune) > time.Minute || len(v.seen) >= maxSeenJTI {
		for k, t := range v.seen {
			if now.After(t) {
				delete(v.seen, k)
			}
		}
		v.prunes++
		if v.prunes >= 10 || len(v.seen) == 0 {
			next := make(map[string]time.Time, len(v.seen))
			for k, t := range v.seen {
				next[k] = t
			}
			v.seen = next
			v.prunes = 0
		}
		v.lastPrune = now
	}
	if _, ok := v.seen[jti]; ok {
		return false
	}
	if len(v.seen) >= maxSeenJTI {
		return false
	}
	v.seen[jti] = forgetAt
	return true
}

func (v *Verifier) key(ctx context.Context, kid string) (ed25519.PublicKey, error) {
	for {
		v.mu.Lock()
		now := v.cfg.Now()
		k, ok := v.keys[kid]
		if v.cfg.Keys != nil {
			v.mu.Unlock()
			if !ok {
				return nil, invalidToken("unknown kid")
			}
			return k, nil
		}
		fresh := v.keys != nil && now.Sub(v.fetchedAt) < jwksCacheTTL
		need := !fresh || !ok
		if need && v.keys != nil {
			if !v.lastFail.IsZero() && now.Sub(v.lastFail) < jwksMinRetry {
				need = false
			} else if v.lastFail.IsZero() && now.Sub(v.fetchedAt) < jwksMinRefresh {
				need = false
			}
		}
		if !need {
			v.mu.Unlock()
			if !ok {
				return nil, invalidToken("unknown kid")
			}
			return k, nil
		}
		if wait := v.fetching; wait != nil {
			v.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil, &Error{Status: http.StatusServiceUnavailable, Code: "jwks-unavailable", Title: "Console keys unavailable", Reason: ctx.Err().Error()}
			}
		}
		done := make(chan struct{})
		v.fetching = done
		v.mu.Unlock()

		keys, err := v.fetch(ctx)
		v.mu.Lock()
		fetchNow := v.cfg.Now()
		if err == nil {
			v.keys, v.fetchedAt, v.lastFail = keys, fetchNow, time.Time{}
		} else {
			v.lastFail = fetchNow
		}
		k, ok = v.keys[kid]
		v.fetching = nil
		close(done)
		v.mu.Unlock()

		if err != nil && !ok {
			return nil, &Error{Status: http.StatusServiceUnavailable, Code: "jwks-unavailable", Title: "Console keys unavailable", Reason: err.Error()}
		}
		if !ok {
			return nil, invalidToken("unknown kid")
		}
		return k, nil
	}
}

func (v *Verifier) fetch(ctx context.Context) (map[string]ed25519.PublicKey, error) {
	// 與入站要求斷開取消信號，防止攻擊者送出未知 kid 後立即斷線取消 JWKS 更新。
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(fctx, http.MethodGet, v.cfg.JWKSURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := v.cfg.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch JWKS: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch JWKS: HTTP %d", resp.StatusCode)
	}
	var s JWKS
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&s); err != nil {
		return nil, fmt.Errorf("decode JWKS: %w", err)
	}
	keys := parseJWKS(s)
	if len(keys) == 0 {
		return nil, errors.New("JWKS has no Ed25519 keys")
	}
	return keys, nil
}
