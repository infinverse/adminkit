package adminkit

import "time"

// 回應的格式（PLAN.md §4.3–§5）。

// Item 是列表的一項。
type Item struct {
	ID      string         `json:"id"`
	Version string         `json:"version,omitempty"`
	Values  map[string]any `json:"values"`
}

// Row 是表格或時間軸的一列。
type Row = map[string]any

// DetailResponse 是資源的詳情。Tables 以區塊 key 為索引（table、timeline 區塊的列，最多 200 列）。
type DetailResponse struct {
	ID      string           `json:"id"`
	Version string           `json:"version,omitempty"`
	Title   string           `json:"title"`
	Values  map[string]any   `json:"values"`
	Tables  map[string][]Row `json:"tables,omitempty"`
}

// UserItem 是用戶搜尋結果的一項。
type UserItem struct {
	Ref    string         `json:"ref"`
	Sub    string         `json:"sub,omitempty"`
	Values map[string]any `json:"values"`
	// CreatedAt：用戶在此 App 註冊的時間；Console 以此合併各 App 的用戶列表（最新的在前）。
	CreatedAt *time.Time `json:"created_at,omitempty"`
}

// UserResponse 是用戶在此 App 的資料（GET /users/{ref}）。
type UserResponse struct {
	Ref          string            `json:"ref"`
	Sub          string            `json:"sub,omitempty"`
	Title        string            `json:"title"`
	Values       map[string]any    `json:"values"`
	Tables       map[string][]Row  `json:"tables,omitempty"`
	Restrictions []RestrictionInfo `json:"restrictions"`
	Roles        []RoleInfo        `json:"roles"`
}

// ActorValue 是操作者（Console 的管理員或 App 內的審核員）。
type ActorValue struct {
	Sub  string `json:"sub"`
	Name string `json:"name"`
}

// RestrictionInfo 是一項 App 內限制；Until 為 nil 表示沒有期限。
type RestrictionInfo struct {
	Key       string     `json:"key"`
	Until     *time.Time `json:"until"`
	Reason    string     `json:"reason"`
	CreatedBy ActorValue `json:"created_by"`
	CreatedAt time.Time  `json:"created_at"`
}

// RestrictedUser 是受限制用戶列表（GET /restrictions）的一項。
type RestrictedUser struct {
	User UserValue `json:"user"`
	RestrictionInfo
}

// RoleInfo 是用戶的一個 App 內角色。
type RoleInfo struct {
	Key       string     `json:"key"`
	GrantedBy ActorValue `json:"granted_by"`
	GrantedAt time.Time  `json:"granted_at"`
}

// RoleMember 是角色成員列表的一項。
type RoleMember struct {
	User      UserValue  `json:"user"`
	GrantedBy ActorValue `json:"granted_by"`
	GrantedAt time.Time  `json:"granted_at"`
}

// SettingsResponse 是設定的目前值；secret 欄位只回 Secret(…)。
type SettingsResponse struct {
	Values  map[string]any `json:"values"`
	Version string         `json:"version"`
}

// SummaryResponse 是摘要（GET /summary）。
// Markers（選填）：notify 項目中最新一項「成為待處理」的時間（RFC 3339）。Console 記住看過最新的時間，
// 出現更新的時間就表示有新項目；項目被處理後時間變早不會觸發通知。沒有 marker 時以數量增加判斷。
type SummaryResponse struct {
	Values  map[string]int64  `json:"values"`
	Markers map[string]string `json:"markers,omitempty"`
}

// ActionResult 是操作的回應。
type ActionResult struct {
	Item    *DetailResponse `json:"item,omitempty"`
	Deleted bool            `json:"deleted,omitempty"`
	Message *Text           `json:"message,omitempty"`
}

// BulkResult 是批次操作的回應：各項各自成功或失敗。
type BulkResult struct {
	Results []BulkItemResult `json:"results"`
}

type BulkItemResult struct {
	ID    string `json:"id"`
	OK    bool   `json:"ok"`
	Error *Error `json:"error,omitempty"`
}

// ── 欄位的值 ──────────────────────────────────────────────────────────────────

// UserValue 是 user 欄位的值。
type UserValue struct {
	Ref  string `json:"ref"`
	Name string `json:"name"`
}

// RefValue 是 ref 欄位的值（連到另一個資源的詳情）。
type RefValue struct {
	Resource string `json:"resource"`
	ID       string `json:"id"`
	Title    string `json:"title"`
}

// Money 是 money 欄位的值；Amount 為十進位字串（例如 "12.50"）。
type Money struct {
	Amount   string `json:"amount"`
	Currency string `json:"currency"`
}

// Secret 是設定中 secret 欄位的值：只表示是否已設定。
func Secret(set bool) map[string]bool { return map[string]bool{"set": set} }

// Date 是 date 欄位的值（香港時間的日期）。
func Date(t time.Time) string { return t.In(HongKong).Format(time.DateOnly) }

// Unix 把 Unix 秒數轉為 datetime 欄位的值；0 或負數為 nil（顯示「—」）。
func Unix(sec int64) any {
	if sec <= 0 {
		return nil
	}
	return time.Unix(sec, 0).UTC()
}
