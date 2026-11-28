package adminkit

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"
)

// HandlerFunc 處理一個 Admin API 要求；回傳 *Error 時寫出該錯誤，其他錯誤記錄後回 500。
type HandlerFunc func(w http.ResponseWriter, r *http.Request, a *Actor) error

// Server 是管理埠的路由：每個端點先驗證 Token，再檢查權限。
type Server struct {
	v      *Verifier
	mux    *http.ServeMux
	Logger *slog.Logger
}

// NewServer 建立管理埠的路由。
func NewServer(v *Verifier) *Server {
	return &Server{v: v, mux: http.NewServeMux(), Logger: slog.Default()}
}

// Handle 登記端點。pattern 為 http.ServeMux 的格式（例如 "GET /admin/v1/resources/templates/{id}"）；
// perm 為空字串時任何有效的 Token 都可以呼叫（Manifest、摘要）。
func (s *Server) Handle(pattern, perm string, h HandlerFunc) {
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if p := recover(); p != nil {
				s.Logger.ErrorContext(r.Context(), "admin api panic", "panic", p, "path", r.URL.Path, "stack", string(debug.Stack()))
				WriteError(w, &Error{Status: http.StatusInternalServerError, Code: "internal", Title: "Internal error"})
			}
		}()
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || token == "" {
			WriteError(w, invalidToken("missing bearer token"))
			return
		}
		a, err := s.v.Verify(r.Context(), token, r.Method, r.URL.EscapedPath())
		if err != nil {
			var e *Error
			if errors.As(err, &e) {
				s.Logger.WarnContext(r.Context(), "admin api rejected token", "reason", e.Reason, "path", r.URL.Path)
				WriteError(w, e)
				return
			}
			WriteError(w, invalidToken(err.Error()))
			return
		}
		if a.RequestID != "" {
			w.Header().Set("X-Request-Id", a.RequestID)
		}
		if perm != "" && !a.Has(perm) {
			WriteError(w, PermissionRequired(perm))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := h(w, r, a); err != nil {
			var e *Error
			if errors.As(err, &e) {
				WriteError(w, e)
				return
			}
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				WriteError(w, &Error{Status: http.StatusRequestEntityTooLarge, Code: "payload-too-large", Title: "Payload too large"})
				return
			}
			s.Logger.ErrorContext(r.Context(), "admin api error", "err", err, "path", r.URL.Path, "actor", a.Sub, "request_id", a.RequestID)
			WriteError(w, &Error{Status: http.StatusInternalServerError, Code: "internal", Title: "Internal error"})
		}
	})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// 未登記的路徑也以 Problem Details 回應
	if _, pattern := s.mux.Handler(r); pattern == "" {
		WriteError(w, NotFound())
		return
	}
	s.mux.ServeHTTP(w, r)
}

// ListenAndServe 在 addr 啟動管理埠，ctx 結束時優雅關閉。管理埠只應在內部網絡開放（不設網域、不經 Cloudflare）。
func ListenAndServe(ctx context.Context, addr string, h http.Handler) error {
	srv := &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(sctx)
	}
}
