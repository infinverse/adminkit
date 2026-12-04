package adminkit

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ── 列表 ──────────────────────────────────────────────────────────────────────

const (
	DefaultLimit = 50
	MaxLimit     = 100
	MaxBulk      = 100
	MaxReason    = 500
)

// ListParams 是列表的參數：cursor、limit、q、sort 與 Manifest 宣告的篩選條件。
type ListParams struct {
	Cursor  string
	Limit   int
	Q       string
	Sort    string
	Filters url.Values
}

func validCalendarYear(y int) bool { return y >= 1970 && y <= 9999 }

func isInvisibleOrControl(r rune) bool {
	if r == '\n' || r == '\r' || r == '\t' {
		return false
	}
	if r < 0x20 || r == 0x7f {
		return true
	}
	switch r {
	case '\u00ad', '\u034f', '\u061c', '\u115f', '\u1160', '\u17b4', '\u17b5',
		'\u180b', '\u180c', '\u180d', '\u180e',
		'\u200b', '\u200c', '\u200d', '\u200e', '\u200f',
		'\u202a', '\u202b', '\u202c', '\u202d', '\u202e',
		'\u2060', '\u2061', '\u2062', '\u2063', '\u2064',
		'\u2066', '\u2067', '\u2068', '\u2069', '\u2800', '\u3164', '\ufeff', '\uffa0':
		return true
	}
	return false
}

func cleanInputText(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if !isInvisibleOrControl(r) {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// ParseList 讀取列表參數；limit 預設 50、最多 100。
func ParseList(r *http.Request) ListParams {
	q := r.URL.Query()
	cur := strings.ReplaceAll(q.Get("cursor"), "\x00", "")
	if len(cur) > 8000 {
		cur = cur[:8000]
	}
	search := cleanInputText(q.Get("q"))
	if utf8.RuneCountInString(search) > 500 {
		search = string([]rune(search)[:500])
	}
	sortKey := cleanInputText(q.Get("sort"))
	if utf8.RuneCountInString(sortKey) > 64 {
		sortKey = string([]rune(sortKey)[:64])
	}
	p := ListParams{Cursor: cur, Limit: DefaultLimit, Q: search, Sort: sortKey, Filters: url.Values{}}
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n >= 1 {
		p.Limit = min(n, MaxLimit)
	}
	for k, v := range q {
		switch k {
		case "cursor", "limit", "q", "sort":
		default:
			if strings.ContainsRune(k, 0) || len(k) > 64 {
				continue
			}
			vals := make([]string, 0, len(v))
			for _, item := range v {
				c := cleanInputText(item)
				if utf8.RuneCountInString(c) > 500 {
					c = string([]rune(c)[:500])
				}
				vals = append(vals, c)
			}
			p.Filters[k] = vals
		}
	}
	return p
}

// Get 回傳篩選條件的值（沒有時為空字串）。
func (p ListParams) Get(key string) string { return cleanInputText(p.Filters.Get(key)) }

// Bool 回傳布林篩選條件：true / false；沒有或無法解讀時 ok 為 false。
func (p ListParams) Bool(key string) (value, ok bool) {
	switch p.Get(key) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}

// DateRange 回傳 date_range 篩選條件（{key}_from、{key}_to，香港時間的日期，含當日）；沒有的一端為零值。
func (p ListParams) DateRange(key string) (from, to time.Time) {
	if t, err := time.ParseInLocation(time.DateOnly, p.Get(key+"_from"), HongKong); err == nil && validCalendarYear(t.Year()) {
		from = t
	}
	if t, err := time.ParseInLocation(time.DateOnly, p.Get(key+"_to"), HongKong); err == nil && validCalendarYear(t.Year()) {
		to = t.AddDate(0, 0, 1)
	}
	return from, to
}

// HongKong 是日期篩選條件使用的時區。
var HongKong = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Hong_Kong"); err == nil {
		return l
	}
	return time.FixedZone("HKT", 8*3600)
}()

// EncodeCursor 把任何可以 JSON 化的值編碼為不透明的 cursor。
func EncodeCursor(v any) string {
	b, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(b)
}

// DecodeCursor 解讀 cursor；格式錯誤時回傳 bad-request。
func DecodeCursor(s string, v any) error {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err == nil {
		err = json.Unmarshal(b, v)
	}
	if err != nil {
		return BadRequest("invalid cursor")
	}
	return nil
}

// Page 是列表的回應；Next 為 nil 表示沒有下一頁。
type Page[T any] struct {
	Items   []T            `json:"items"`
	Next    *string        `json:"next"`
	Total   *int64         `json:"total,omitempty"`
	Summary map[string]any `json:"summary,omitempty"`
}

// NewPage 建立列表回應：items 比 limit 多一項時表示還有下一頁，cursor 由 next(最後一項) 產生。
func NewPage[T any](items []T, limit int, next func(last T) any) Page[T] {
	p := Page[T]{Items: items}
	if len(items) > limit {
		p.Items = items[:limit]
		c := EncodeCursor(next(p.Items[limit-1]))
		p.Next = &c
	}
	if p.Items == nil {
		p.Items = []T{}
	}
	return p
}

// ── 操作 ──────────────────────────────────────────────────────────────────────

// ActionRequest 是操作的要求內容（PLAN.md §4.4）。
type ActionRequest struct {
	Reason    string                     `json:"reason"`
	Input     map[string]json.RawMessage `json:"input"`
	IfVersion string                     `json:"if_version"`
}

// BulkRequest 是批次操作的要求內容。
type BulkRequest struct {
	IDs []string `json:"ids"`
	ActionRequest
}

// SectionActionRequest 是表格區塊操作的要求內容（PLAN.md §19.3）：row 為該列的 row_key 值，區塊操作沒有 row。
type SectionActionRequest struct {
	Row string `json:"row"`
	ActionRequest
}

// DecodeJSON 讀取 JSON 要求內容（不接受未知欄位與多餘資料）；空的要求內容視為 {}。
func DecodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return err
		}
		return BadRequest("invalid JSON body")
	}
	if dec.More() {
		return BadRequest("unexpected data after JSON body")
	}
	return nil
}

// DecodeAction 讀取操作的要求內容；原因超過 500 字時回傳欄位錯誤。
func DecodeAction(r *http.Request) (ActionRequest, error) {
	var a ActionRequest
	if err := DecodeJSON(r, &a); err != nil {
		return a, err
	}
	a.Reason = cleanInputText(a.Reason)
	if utf8.RuneCountInString(a.Reason) > MaxReason {
		return a, Validation(map[string]Text{"reason": T("原因最多 500 字。", "The reason must be at most 500 characters.")})
	}
	return a, nil
}

// DecodeSectionAction 讀取表格區塊操作的要求內容；needRow 時 row 必填。
func DecodeSectionAction(r *http.Request, needRow bool) (SectionActionRequest, error) {
	var a SectionActionRequest
	if err := DecodeJSON(r, &a); err != nil {
		return a, err
	}
	a.Row = cleanInputText(a.Row)
	if needRow && (a.Row == "" || utf8.RuneCountInString(a.Row) > 200) {
		return a, BadRequest("row is required")
	}
	a.Reason = cleanInputText(a.Reason)
	if utf8.RuneCountInString(a.Reason) > MaxReason {
		return a, Validation(map[string]Text{"reason": T("原因最多 500 字。", "The reason must be at most 500 characters.")})
	}
	return a, nil
}

// DecodeBulk 讀取批次操作的要求內容（1–100 個 ID）。
func DecodeBulk(r *http.Request) (BulkRequest, error) {
	var b BulkRequest
	if err := DecodeJSON(r, &b); err != nil {
		return b, err
	}
	if len(b.IDs) == 0 || len(b.IDs) > MaxBulk {
		return b, BadRequest("ids must have 1–100 items")
	}
	for i, id := range b.IDs {
		id = cleanInputText(id)
		if id == "" || len(id) > 200 {
			return b, BadRequest("invalid id in ids")
		}
		b.IDs[i] = id
	}
	b.Reason = cleanInputText(b.Reason)
	if utf8.RuneCountInString(b.Reason) > MaxReason {
		return b, Validation(map[string]Text{"reason": T("原因最多 500 字。", "The reason must be at most 500 characters.")})
	}
	return b, nil
}

// RequireReason 在原因為空時回傳欄位錯誤（Console 已先檢查，App 再檢查一次）。
func (a ActionRequest) RequireReason() error {
	if a.Reason == "" {
		return Validation(map[string]Text{"reason": T("請填寫原因。", "Enter a reason.")})
	}
	return nil
}

// Has 回傳表單欄位是否有值。Console 一律轉送所有宣告的欄位，留空的欄位為 null；
// 只有設定的 secret 欄位在留空時不轉送（代表不變），可用 Sent 分辨。
func (a ActionRequest) Has(key string) bool {
	_, ok := a.value(key)
	return ok
}

// Sent 回傳要求是否包含此欄位（值可以是 null）。
func (a ActionRequest) Sent(key string) bool {
	_, ok := a.Input[key]
	return ok
}

func (a ActionRequest) value(key string) (json.RawMessage, bool) {
	raw, ok := a.Input[key]
	if !ok || string(raw) == "null" {
		return nil, false
	}
	return raw, true
}

// String 回傳表單欄位的字串值（去除不可見控制字元與前後空白）；沒有值時為空字串。
func (a ActionRequest) String(key string) string {
	var s string
	if raw, ok := a.value(key); ok {
		if json.Unmarshal(raw, &s) != nil {
			return ""
		}
	}
	return cleanInputText(s)
}

// Bool 回傳表單欄位的布林值；沒有值時為 def。
func (a ActionRequest) Bool(key string, def bool) bool {
	var b bool
	if raw, ok := a.value(key); ok && json.Unmarshal(raw, &b) == nil {
		return b
	}
	return def
}

// Number 回傳表單欄位的數值（number、duration）；沒有值時 ok 為 false。
func (a ActionRequest) Number(key string) (float64, bool) {
	var f float64
	if raw, ok := a.value(key); ok && json.Unmarshal(raw, &f) == nil {
		return f, true
	}
	return 0, false
}

// Strings 回傳 tags 欄位的值（去除空白與重複）；沒有值時為空陣列。
func (a ActionRequest) Strings(key string) []string {
	var in []string
	if raw, ok := a.value(key); ok {
		_ = json.Unmarshal(raw, &in)
	}
	out := []string{}
	seen := map[string]bool{}
	for _, s := range in {
		s = cleanInputText(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// NumberMap 回傳 number_map 欄位的值（選項 → 數字）；沒有值時為空 map。
func (a ActionRequest) NumberMap(key string) map[string]float64 {
	out := map[string]float64{}
	if raw, ok := a.value(key); ok {
		if json.Unmarshal(raw, &out) != nil || out == nil {
			return map[string]float64{}
		}
	}
	return out
}

// Time 回傳 datetime 欄位的值（轉為 UTC，並限制西元 1970–9999 年避免 PostgreSQL timestamptz 溢位）。
func (a ActionRequest) Time(key string) (time.Time, bool) {
	s := a.String(key)
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, false
	}
	t = t.UTC()
	if !validCalendarYear(t.Year()) {
		return time.Time{}, false
	}
	return t, true
}

// RestrictionRequest 是設定 App 內限制的要求內容（PLAN.md §5.8）。
type RestrictionRequest struct {
	Until  *time.Time `json:"until"`
	Reason string     `json:"reason"`
}

// DecodeRestriction 讀取並檢查設定限制的要求：原因必填、期限必須在未來。
func DecodeRestriction(r *http.Request, now time.Time) (RestrictionRequest, error) {
	var in RestrictionRequest
	if err := DecodeJSON(r, &in); err != nil {
		return in, err
	}
	in.Reason = cleanInputText(in.Reason)
	fields := map[string]Text{}
	switch n := utf8.RuneCountInString(in.Reason); {
	case n == 0:
		fields["reason"] = T("請填寫原因。", "Enter a reason.")
	case n > MaxReason:
		fields["reason"] = T("原因最多 500 字。", "The reason must be at most 500 characters.")
	}
	if in.Until != nil {
		u := in.Until.UTC()
		in.Until = &u
		if !u.After(now) || !validCalendarYear(u.Year()) {
			fields["until"] = T("期限必須在未來。", "The end date must be in the future.")
		}
	}
	if len(fields) > 0 {
		return in, Validation(fields)
	}
	return in, nil
}

// SettingsRequest 是修改設定的要求內容。
type SettingsRequest struct {
	Values    map[string]json.RawMessage `json:"values"`
	IfVersion string                     `json:"if_version"`
}

// ── 用戶識別 ──────────────────────────────────────────────────────────────────

var subRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// IsSub 回傳 ref 是否為 SSO sub（小寫 UUID）。
func IsSub(ref string) bool { return subRe.MatchString(ref) }

// LocalRef 是沒有 sub 的用戶的 ref。
func LocalRef(id string) string { return "local:" + id }

// ParseLocalRef 解讀 local:{id}。
func ParseLocalRef(ref string) (string, bool) {
	id, ok := strings.CutPrefix(ref, "local:")
	return id, ok && id != ""
}

// ── 行動 App 的裝置資料（PLAN.md §19.5）────────────────────────────────────────

// 行動 App 每個要求附上的標頭。
const (
	HeaderPlatform = "X-App-Platform" // ios、android、web
	HeaderVersion  = "X-App-Version"  // 例如 2.1.0
	HeaderDevice   = "X-Device-Id"    // 安裝時產生的隨機 ID
)

// Client 是要求附上的平台、版本與裝置 ID；沒有附上或格式不對的欄位為空字串。
// InvalidVersion 表示要求附上了非空的 X-App-Version 但不符合數字版本號格式。
type Client struct {
	Platform       string
	Version        string
	Device         string
	InvalidVersion bool
}

var (
	versionRe = regexp.MustCompile(`^\d{1,4}(\.\d{1,4}){0,3}$`)
	deviceRe  = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
)

// ClientOf 讀取要求的平台、版本與裝置 ID。
func ClientOf(r *http.Request) Client {
	c := Client{}
	switch p := strings.ToLower(strings.TrimSpace(r.Header.Get(HeaderPlatform))); p {
	case "ios", "android", "web", "macos", "windows", "linux":
		c.Platform = p
	}
	if vals := r.Header.Values(HeaderVersion); len(vals) > 1 {
		c.InvalidVersion = true
	} else if v := strings.TrimSpace(r.Header.Get(HeaderVersion)); v != "" {
		if versionRe.MatchString(v) {
			c.Version = v
		} else {
			c.InvalidVersion = true
		}
	}
	if d := strings.TrimSpace(r.Header.Get(HeaderDevice)); deviceRe.MatchString(d) {
		c.Device = d
	}
	return c
}

// CompareVersions 比較兩個版本號（例如 2.1.0 與 2.10）：a < b 回 -1、相同回 0、a > b 回 1；無法解讀的部分當作 0。
func CompareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(pa), len(pb)); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		switch {
		case x < y:
			return -1
		case x > y:
			return 1
		}
	}
	return 0
}

// ValidVersion 回傳是否為版本號格式（1–4 段數字）。
func ValidVersion(v string) bool { return versionRe.MatchString(v) }
