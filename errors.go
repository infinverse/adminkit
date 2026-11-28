package adminkit

import (
	"encoding/json"
	"net/http"
)

// Error 是 Admin API 的錯誤回應（RFC 9457 Problem Details，PLAN.md §4.1）。
type Error struct {
	Status int    `json:"status"`
	Code   string `json:"code"`
	Title  string `json:"title"`
	// Detail 是給管理員看的說明。
	Detail *Text `json:"detail,omitempty"`
	// Fields：validation-failed 時各欄位的錯誤。
	Fields map[string]Text `json:"fields,omitempty"`
	// Permission：permission-required 時缺少的權限。
	Permission string `json:"permission,omitempty"`
	// Reason 是給開發者看的英文原因（例如 Token 為何無效）。
	Reason string `json:"reason,omitempty"`
}

func (e *Error) Error() string {
	if e.Reason != "" {
		return e.Code + ": " + e.Reason
	}
	return e.Code
}

// 常用的錯誤。
func NotFound() *Error {
	return &Error{Status: http.StatusNotFound, Code: "not-found", Title: "Not found"}
}

func PermissionRequired(perm string) *Error {
	return &Error{Status: http.StatusForbidden, Code: "permission-required", Title: "Permission required", Permission: perm}
}

// Conflict：目前的狀態不允許此操作，例如批准一個已刪除的模板。
func Conflict(detail Text) *Error {
	return &Error{Status: http.StatusConflict, Code: "conflict", Title: "Conflict", Detail: &detail}
}

// VersionMismatch：if_version 與目前的版本不同。
func VersionMismatch() *Error {
	return &Error{Status: http.StatusPreconditionFailed, Code: "version-mismatch", Title: "Version mismatch",
		Detail: TP("此項目已被其他管理員修改，請重新載入。", "This item has been changed by another administrator. Reload the page and try again.")}
}

// Validation：欄位錯誤，key 為欄位（操作的表單欄位、reason、until 等）。
func Validation(fields map[string]Text) *Error {
	return &Error{Status: http.StatusUnprocessableEntity, Code: "validation-failed", Title: "Validation failed", Fields: fields}
}

// BadRequest：要求的格式錯誤（不是管理員能修正的欄位錯誤）。
func BadRequest(reason string) *Error {
	return &Error{Status: http.StatusBadRequest, Code: "bad-request", Title: "Bad request", Reason: reason}
}

func RateLimited() *Error {
	return &Error{Status: http.StatusTooManyRequests, Code: "rate-limited", Title: "Too many requests"}
}

// WriteError 寫出錯誤回應。
func WriteError(w http.ResponseWriter, e *Error) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(e.Status)
	_ = json.NewEncoder(w).Encode(struct {
		Type string `json:"type"`
		*Error
	}{"about:blank", e})
}

// WriteJSON 寫出 JSON 回應。
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
