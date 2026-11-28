package adminkit

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// 公告、功能開關、版本要求與維護模式（PLAN.md §19.7）。資料存於各 App 自己的資料庫；
// 這裏是共用的 Manifest 片段、表單檢查與行動 App 讀取的公開設定（§19.5）。

// ── 公開設定 ──────────────────────────────────────────────────────────────────

// RemoteConfig 是行動 App 讀取的公開設定。
type RemoteConfig struct {
	Maintenance   Maintenance          `json:"maintenance"`
	Versions      Versions             `json:"versions"`
	Features      map[string]bool      `json:"features"`
	Announcements []PublicAnnouncement `json:"announcements"`
}

// Maintenance 是維護模式；Message 留空時用預設訊息。
type Maintenance struct {
	Enabled bool `json:"enabled"`
	Message Text `json:"message"`
}

// Versions 是各平台的版本要求。
type Versions struct {
	IOS     PlatformVersion `json:"ios"`
	Android PlatformVersion `json:"android"`
	Message Text            `json:"message"`
}

// PlatformVersion：低於 Min 必須更新；低於 Latest 提示更新；URL 為商店網址。
type PlatformVersion struct {
	Min    string `json:"min,omitempty"`
	Latest string `json:"latest,omitempty"`
	URL    string `json:"url,omitempty"`
}

// For 回傳平台的版本要求（不是 iOS 或 Android 時為空）。
func (v Versions) For(platform string) PlatformVersion {
	switch platform {
	case "ios":
		return v.IOS
	case "android":
		return v.Android
	}
	return PlatformVersion{}
}

// PublicAnnouncement 是行動 App 看到的公告。
type PublicAnnouncement struct {
	ID          string            `json:"id"`
	Title       Text              `json:"title"`
	Body        Text              `json:"body"`
	Style       string            `json:"style"`
	Link        *AnnouncementLink `json:"link,omitempty"`
	Dismissible bool              `json:"dismissible"`
	StartsAt    *time.Time        `json:"starts_at,omitempty"`
	EndsAt      *time.Time        `json:"ends_at,omitempty"`
}

type AnnouncementLink struct {
	URL   string `json:"url"`
	Label Text   `json:"label"`
}

// 預設訊息（管理員沒有填寫時）。
var (
	DefaultMaintenanceMessage = T("系統正在維護，請稍後再試。", "The service is under maintenance. Try again later.")
	DefaultUpgradeMessage     = T("請更新至最新版本以繼續使用。", "Update to the latest version to continue.")
	FeatureDisabledMessage    = T("此功能暫時無法使用。", "This feature is temporarily unavailable.")
)

// Gate 是維護模式與版本要求對一個要求的結果：Status 為 0 表示放行；
// 503 MAINTENANCE（維護中）、426 UPGRADE_REQUIRED（附上的版本低於最低版本）。
type Gate struct {
	Status  int
	Code    string
	Message Text
}

// Check 回傳要求是否被維護模式或版本要求擋下。沒有附上版本的要求（舊版 App）不受版本要求影響；附上無效版本格式時視為過舊。
func (c RemoteConfig) Check(cl Client) Gate {
	if c.Maintenance.Enabled {
		return Gate{Status: 503, Code: "MAINTENANCE", Message: orText(c.Maintenance.Message, DefaultMaintenanceMessage)}
	}
	if pv := c.Versions.For(cl.Platform); pv.Min != "" {
		if cl.InvalidVersion || (cl.Version != "" && CompareVersions(cl.Version, pv.Min) < 0) {
			return Gate{Status: 426, Code: "UPGRADE_REQUIRED", Message: orText(c.Versions.Message, DefaultUpgradeMessage)}
		}
	}
	return Gate{}
}

func validHTTPSURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.Hostname() != "" && u.User == nil
}

// Pick 回傳 Text 中與 lang 相符的語言（zh 開頭為繁體中文，其餘為英文）。
func (t Text) Pick(lang string) string {
	if strings.HasPrefix(strings.ToLower(lang), "zh") {
		return t.ZH
	}
	return t.EN
}

func orText(t, def Text) Text {
	if strings.TrimSpace(t.ZH) == "" || strings.TrimSpace(t.EN) == "" {
		return def
	}
	return t
}

// ── 公告 ──────────────────────────────────────────────────────────────────────

const (
	AnnouncementBanner = "banner"
	AnnouncementDialog = "dialog"

	AnnouncementScheduled = "scheduled"
	AnnouncementActive    = "active"
	AnnouncementEnded     = "ended"
)

// Announcement 是 App 保存的公告。Platforms 為空表示所有平台；Users 為空表示所有用戶，否則只限這些 ref。
type Announcement struct {
	ID          string            `json:"id"`
	Title       Text              `json:"title"`
	Body        Text              `json:"body"`
	Style       string            `json:"style"`
	Link        *AnnouncementLink `json:"link,omitempty"`
	Dismissible bool              `json:"dismissible"`
	StartsAt    *time.Time        `json:"starts_at,omitempty"`
	EndsAt      *time.Time        `json:"ends_at,omitempty"`
	Platforms   []string          `json:"platforms,omitempty"`
	MinVersion  string            `json:"min_version,omitempty"`
	MaxVersion  string            `json:"max_version,omitempty"`
	Users       []string          `json:"users,omitempty"`
	CreatedBy   ActorValue        `json:"created_by"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// Status 回傳公告在 now 的狀態。
func (a Announcement) Status(now time.Time) string {
	switch {
	case a.EndsAt != nil && !now.Before(*a.EndsAt):
		return AnnouncementEnded
	case a.StartsAt != nil && now.Before(*a.StartsAt):
		return AnnouncementScheduled
	}
	return AnnouncementActive
}

// Matches 回傳公告在 now 是否應顯示給此用戶（ref 未登入時為空字串）與裝置。
func (a Announcement) Matches(cl Client, ref string, now time.Time) bool {
	if a.Status(now) != AnnouncementActive {
		return false
	}
	if len(a.Platforms) > 0 && !slices.Contains(a.Platforms, cl.Platform) {
		return false
	}
	if a.MinVersion != "" && (cl.Version == "" || CompareVersions(cl.Version, a.MinVersion) < 0) {
		return false
	}
	if a.MaxVersion != "" && (cl.Version == "" || CompareVersions(cl.Version, a.MaxVersion) > 0) {
		return false
	}
	if len(a.Users) > 0 && (ref == "" || !slices.Contains(a.Users, ref)) {
		return false
	}
	return true
}

// Public 回傳行動 App 看到的內容。
func (a Announcement) Public() PublicAnnouncement {
	return PublicAnnouncement{ID: a.ID, Title: a.Title, Body: a.Body, Style: a.Style, Link: a.Link, Dismissible: a.Dismissible, StartsAt: a.StartsAt, EndsAt: a.EndsAt}
}

var announcementStatusOptions = []Option{
	{Value: AnnouncementScheduled, Name: T("已排程", "Scheduled"), Tone: "info"},
	{Value: AnnouncementActive, Name: T("顯示中", "Showing"), Tone: "success"},
	{Value: AnnouncementEnded, Name: T("已結束", "Ended"), Tone: "neutral"},
}

var announcementStyleOptions = []Option{
	{Value: AnnouncementBanner, Name: T("橫額", "Banner")},
	{Value: AnnouncementDialog, Name: T("彈出視窗", "Pop-up")},
}

var announcementPlatformOptions = []Option{
	{Value: "all", Name: T("所有平台", "All platforms")},
	{Value: "ios", Name: T("只限 iOS", "iOS only")},
	{Value: "android", Name: T("只限 Android", "Android only")},
}

// AnnouncementForm 是新增與修改公告的表單；withDefaults 時以目前的值預填（修改）。
func AnnouncementForm(withDefaults bool) []Input {
	df := func(k string) string {
		if withDefaults {
			return k
		}
		return ""
	}
	return []Input{
		{Key: "title_zh", Name: T("繁體中文標題", "Title in Traditional Chinese"), Type: InputText, Required: true, MaxLength: 60, DefaultFrom: df("title_zh")},
		{Key: "title_en", Name: T("英文標題", "Title in English"), Type: InputText, Required: true, MaxLength: 60, DefaultFrom: df("title_en")},
		{Key: "body_zh", Name: T("繁體中文內容", "Content in Traditional Chinese"), Type: InputLongtext, Required: true, MaxLength: 1000, DefaultFrom: df("body_zh")},
		{Key: "body_en", Name: T("英文內容", "Content in English"), Type: InputLongtext, Required: true, MaxLength: 1000, DefaultFrom: df("body_en")},
		{Key: "style", Name: T("樣式", "Style"), Type: InputEnum, Required: true, Options: announcementStyleOptions, Default: AnnouncementBanner, DefaultFrom: df("style"),
			Help: TP("橫額顯示在主畫面頂部；彈出視窗在打開應用程式時顯示一次。", "A banner appears at the top of the home screen. A pop-up appears once when the app opens.")},
		{Key: "dismissible", Name: T("用戶可以關閉", "Users can close it"), Type: InputBoolean, Default: true, DefaultFrom: df("dismissible")},
		{Key: "link_url", Name: T("連結網址", "Link URL"), Type: InputText, MaxLength: 500, DefaultFrom: df("link_url"),
			Help: TP("必須以 https:// 開頭。", "Must start with https://.")},
		{Key: "link_label_zh", Name: T("繁體中文連結文字", "Link text in Traditional Chinese"), Type: InputText, MaxLength: 30, DefaultFrom: df("link_label_zh")},
		{Key: "link_label_en", Name: T("英文連結文字", "Link text in English"), Type: InputText, MaxLength: 30, DefaultFrom: df("link_label_en")},
		{Key: "starts_at", Name: T("開始時間", "Starts"), Type: InputDatetime, DefaultFrom: df("starts_at"), Help: TP("留空表示立即開始。", "Leave empty to start now.")},
		{Key: "ends_at", Name: T("結束時間", "Ends"), Type: InputDatetime, DefaultFrom: df("ends_at"), Help: TP("留空表示不會自動結束。", "Leave empty to keep showing it.")},
		{Key: "platform", Name: T("平台", "Platform"), Type: InputEnum, Required: true, Options: announcementPlatformOptions, Default: "all", DefaultFrom: df("platform")},
		{Key: "min_version", Name: T("最低版本", "Minimum version"), Type: InputText, MaxLength: 20, DefaultFrom: df("min_version"),
			Help: TP("例如 2.1.0。只顯示給此版本或以上的應用程式。", "For example 2.1.0. Shown only to this version or later.")},
		{Key: "max_version", Name: T("最高版本", "Maximum version"), Type: InputText, MaxLength: 20, DefaultFrom: df("max_version"),
			Help: TP("只顯示給此版本或以下的應用程式，例如提醒舊版本的用戶更新。", "Shown only to this version or earlier, for example to remind users of old versions to update.")},
	}
}

// MessageForm 是向一位用戶發送 App 內訊息的表單（以只限此用戶的公告實作）。
func MessageForm() []Input {
	return []Input{
		{Key: "title_zh", Name: T("繁體中文標題", "Title in Traditional Chinese"), Type: InputText, Required: true, MaxLength: 60},
		{Key: "title_en", Name: T("英文標題", "Title in English"), Type: InputText, Required: true, MaxLength: 60},
		{Key: "body_zh", Name: T("繁體中文內容", "Content in Traditional Chinese"), Type: InputLongtext, Required: true, MaxLength: 1000},
		{Key: "body_en", Name: T("英文內容", "Content in English"), Type: InputLongtext, Required: true, MaxLength: 1000},
		{Key: "ends_at", Name: T("結束時間", "Ends"), Type: InputDatetime, Help: TP("留空表示 30 日後結束。", "Leave empty to end it after 30 days.")},
	}
}

// AnnouncementsResource 是公告的資源（列表、詳情、新增、修改、立即結束、刪除），權限 announcements.manage。
func AnnouncementsResource(nav *Nav) Resource {
	p := PermAnnouncementsManage
	return Resource{
		Key: "announcements", Name: T("公告", "Announcements"), Nav: nav, Permission: p, TitleField: "title_zh",
		List: ListView{
			Columns: []Field{
				{Key: "title_zh", Name: T("標題", "Title"), Type: TypeText, Width: "l"},
				{Key: "status", Name: T("狀態", "Status"), Type: TypeEnum, Options: announcementStatusOptions},
				{Key: "style", Name: T("樣式", "Style"), Type: TypeEnum, Options: announcementStyleOptions},
				{Key: "platform", Name: T("平台", "Platform"), Type: TypeEnum, Options: announcementPlatformOptions},
				{Key: "users", Name: T("指定用戶", "Specific users"), Type: TypeNumber, Width: "s"},
				{Key: "starts_at", Name: T("開始時間", "Starts"), Type: TypeDatetime},
				{Key: "ends_at", Name: T("結束時間", "Ends"), Type: TypeDatetime},
			},
			Filters: []Filter{{Key: "status", Type: FilterEnum, OptionsFrom: "status"}},
			Sorts:   []Sort{{Key: "newest", Name: T("最新", "Newest")}},
		},
		Detail: &Detail{Sections: []Section{
			{Type: SectionFields, Key: "info", Fields: []Field{
				{Key: "title_en", Name: T("英文標題", "Title in English"), Type: TypeText},
				{Key: "dismissible", Name: T("用戶可以關閉", "Users can close it"), Type: TypeBoolean},
				{Key: "link_url", Name: T("連結網址", "Link URL"), Type: TypeURL},
				{Key: "link_label_zh", Name: T("繁體中文連結文字", "Link text in Traditional Chinese"), Type: TypeText},
				{Key: "link_label_en", Name: T("英文連結文字", "Link text in English"), Type: TypeText},
				{Key: "min_version", Name: T("最低版本", "Minimum version"), Type: TypeText},
				{Key: "max_version", Name: T("最高版本", "Maximum version"), Type: TypeText},
				{Key: "created_by", Name: T("建立者", "Created by"), Type: TypeText},
				{Key: "updated_at", Name: T("更新時間", "Updated"), Type: TypeDatetime},
			}},
			{Type: SectionText, Key: "body_zh", Name: TP("繁體中文內容", "Content in Traditional Chinese"), Field: "body_zh"},
			{Type: SectionText, Key: "body_en", Name: TP("英文內容", "Content in English"), Field: "body_en"},
		}},
		Actions: []Action{
			{Key: "create", Name: T("新增公告", "New announcement"), Permission: p, Scope: ScopeCollection, Tone: TonePrimary, Form: AnnouncementForm(false)},
			{Key: "edit", Name: T("修改", "Edit"), Permission: p, Form: AnnouncementForm(true)},
			{Key: "end", Name: T("立即結束", "End now"), Permission: p, When: map[string][]string{"status": {AnnouncementScheduled, AnnouncementActive}},
				Confirm: TP("公告會立即從應用程式移除。", "The announcement will be removed from the app now.")},
			{Key: "delete", Name: T("刪除", "Delete"), Permission: p, Tone: ToneDanger,
				Confirm: TP("公告會從應用程式與此列表移除，此操作無法還原。", "The announcement will be removed from the app and from this list. This cannot be undone.")},
		},
	}
}

// AnnouncementValues 是公告在列表與詳情的值。
func AnnouncementValues(a Announcement, now time.Time) map[string]any {
	v := map[string]any{
		"title_zh": a.Title.ZH, "title_en": a.Title.EN, "body_zh": a.Body.ZH, "body_en": a.Body.EN,
		"style": a.Style, "dismissible": a.Dismissible, "status": a.Status(now),
		"starts_at": a.StartsAt, "ends_at": a.EndsAt, "platform": "all",
		"min_version": nilIfBlank(a.MinVersion), "max_version": nilIfBlank(a.MaxVersion),
		"users": len(a.Users), "created_by": a.CreatedBy.Name, "updated_at": a.UpdatedAt,
		"link_url": nil, "link_label_zh": nil, "link_label_en": nil,
	}
	if len(a.Platforms) == 1 {
		v["platform"] = a.Platforms[0]
	}
	if a.Link != nil {
		v["link_url"], v["link_label_zh"], v["link_label_en"] = a.Link.URL, a.Link.Label.ZH, a.Link.Label.EN
	}
	return v
}

func nilIfBlank(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

// ParseAnnouncement 讀取並檢查公告表單；cur 為修改前的公告（新增時為 nil，保留指定用戶與建立者）。
func ParseAnnouncement(in ActionRequest, cur *Announcement, now time.Time) (Announcement, error) {
	a := Announcement{}
	if cur != nil {
		a = *cur
	}
	fe := map[string]Text{}
	need := func(key string, max int) string {
		s := in.String(key)
		switch n := utf8.RuneCountInString(s); {
		case n == 0:
			fe[key] = T("請填寫此欄。", "This field is required.")
		case n > max:
			fe[key] = T("內容太長。", "This is too long.")
		}
		return s
	}
	a.Title = T(need("title_zh", 60), need("title_en", 60))
	a.Body = T(need("body_zh", 1000), need("body_en", 1000))
	a.Style = in.String("style")
	if a.Style != AnnouncementDialog {
		a.Style = AnnouncementBanner
	}
	a.Dismissible = in.Bool("dismissible", true)
	a.Link = nil
	if u := in.String("link_url"); u != "" {
		if !validHTTPSURL(u) {
			fe["link_url"] = T("網址必須以 https:// 開頭。", "The URL must start with https://.")
		}
		label := T(in.String("link_label_zh"), in.String("link_label_en"))
		if label.ZH == "" {
			fe["link_label_zh"] = T("有連結時請填寫連結文字。", "Enter the link text.")
		}
		if label.EN == "" {
			fe["link_label_en"] = T("有連結時請填寫連結文字。", "Enter the link text.")
		}
		a.Link = &AnnouncementLink{URL: u, Label: label}
	}
	a.StartsAt, a.EndsAt = nil, nil
	if raw := in.String("starts_at"); raw != "" {
		if t, ok := in.Time("starts_at"); ok {
			a.StartsAt = &t
		} else {
			fe["starts_at"] = T("請輸入有效的日期與時間。", "Enter a valid date and time.")
		}
	}
	if raw := in.String("ends_at"); raw != "" {
		if t, ok := in.Time("ends_at"); ok {
			if a.StartsAt != nil && !t.After(*a.StartsAt) {
				fe["ends_at"] = T("結束時間必須在開始時間之後。", "The end must be after the start.")
			} else if cur == nil && !t.After(now) {
				fe["ends_at"] = T("結束時間必須在未來。", "The end must be in the future.")
			}
			a.EndsAt = &t
		} else {
			fe["ends_at"] = T("請輸入有效的日期與時間。", "Enter a valid date and time.")
		}
	}
	if cur != nil && len(cur.Users) > 0 {
		a.Style = AnnouncementDialog
		a.Dismissible = true
		maxEnd := now.AddDate(0, 0, 30)
		if a.EndsAt == nil {
			a.EndsAt = &maxEnd
		} else if a.EndsAt.After(maxEnd) {
			fe["ends_at"] = T("應用程式內訊息最多顯示 30 日。", "In-app messages can be shown for at most 30 days.")
		}
	}
	a.Platforms = nil
	if p := in.String("platform"); p == "ios" || p == "android" {
		a.Platforms = []string{p}
	}
	a.MinVersion, a.MaxVersion = in.String("min_version"), in.String("max_version")
	for _, k := range []string{"min_version", "max_version"} {
		if v := in.String(k); v != "" && !ValidVersion(v) {
			fe[k] = T("版本格式例如 2.1.0。", "Use a version such as 2.1.0.")
		}
	}
	if a.MinVersion != "" && a.MaxVersion != "" && ValidVersion(a.MinVersion) && ValidVersion(a.MaxVersion) && CompareVersions(a.MinVersion, a.MaxVersion) > 0 {
		fe["max_version"] = T("最高版本不能低於最低版本。", "The maximum version cannot be lower than the minimum.")
	}
	if len(fe) > 0 {
		return a, Validation(fe)
	}
	a.UpdatedAt = now
	if cur == nil {
		a.CreatedAt = now
	}
	return a, nil
}

// ParseMessage 讀取 App 內訊息的表單（只限一位用戶的公告；預設 30 日後結束）。
func ParseMessage(in ActionRequest, ref string, now time.Time) (Announcement, error) {
	if in.Input == nil {
		in.Input = map[string]json.RawMessage{}
	}
	in.Input["style"] = json.RawMessage(`"dialog"`)
	in.Input["dismissible"] = json.RawMessage(`true`)
	in.Input["platform"] = json.RawMessage(`"all"`)
	a, err := ParseAnnouncement(in, nil, now)
	if err != nil {
		return a, err
	}
	maxEnd := now.AddDate(0, 0, 30)
	if a.EndsAt == nil {
		a.EndsAt = &maxEnd
	} else if a.EndsAt.After(maxEnd) {
		return a, Validation(map[string]Text{"ends_at": T("應用程式內訊息最多顯示 30 日。", "In-app messages can be shown for at most 30 days.")})
	}
	a.Users = []string{ref}
	return a, nil
}

// ── 功能開關、版本要求、維護模式（設定）────────────────────────────────────────

// Feature 是一項可關閉的功能。
type Feature struct {
	Key         string
	Name        Text
	Description *Text
}

// 設定的 key。
const (
	SettingFeatures    = "features"
	SettingVersions    = "versions"
	SettingMaintenance = "maintenance"
)

// ControlSettings 回傳功能開關、版本要求與維護模式三項設定（權限 control.manage；維護模式需要重新驗證身分）。
func ControlSettings(features []Feature) []Setting {
	p := PermControlManage
	ff := make([]Input, 0, len(features))
	for _, f := range features {
		ff = append(ff, Input{Key: f.Key, Name: f.Name, Type: InputBoolean, Help: f.Description})
	}
	out := []Setting{}
	if len(ff) > 0 {
		out = append(out, Setting{Key: SettingFeatures, Name: T("功能開關", "Features"), Permission: p,
			Description: TP("關閉的功能會在應用程式內隱藏或停用，伺服器也會拒絕相關的要求。修改後一分鐘內生效。",
				"Turned-off features are hidden or disabled in the app, and the server rejects related requests. Changes take effect within a minute."),
			Fields: ff})
	}
	out = append(out,
		Setting{Key: SettingVersions, Name: T("版本要求", "Version requirements"), Permission: p,
			Description: TP("低於最低版本的應用程式必須更新才能使用；低於最新版本時提示更新。沒有附上版本的舊版應用程式不受影響。",
				"Apps below the minimum version must update before use. Apps below the latest version are prompted to update. Old apps that do not report a version are not affected."),
			Fields: []Input{
				{Key: "ios_min", Name: T("iOS 最低版本", "iOS minimum version"), Type: InputText, MaxLength: 20},
				{Key: "ios_latest", Name: T("iOS 最新版本", "iOS latest version"), Type: InputText, MaxLength: 20},
				{Key: "ios_url", Name: T("App Store 網址", "App Store URL"), Type: InputText, MaxLength: 500},
				{Key: "android_min", Name: T("Android 最低版本", "Android minimum version"), Type: InputText, MaxLength: 20},
				{Key: "android_latest", Name: T("Android 最新版本", "Android latest version"), Type: InputText, MaxLength: 20},
				{Key: "android_url", Name: T("Google Play 網址", "Google Play URL"), Type: InputText, MaxLength: 500},
				{Key: "message_zh", Name: T("繁體中文更新訊息", "Update message in Traditional Chinese"), Type: InputLongtext, MaxLength: 300,
					Help: TP("留空時顯示「請更新至最新版本以繼續使用。」", "If empty, “Update to the latest version to continue.” is shown.")},
				{Key: "message_en", Name: T("英文更新訊息", "Update message in English"), Type: InputLongtext, MaxLength: 300},
			}},
		Setting{Key: SettingMaintenance, Name: T("維護模式", "Maintenance mode"), Permission: p, StepUp: true,
			Description: TP("開啟後，應用程式顯示維護訊息，用戶不能使用；營運後台不受影響。",
				"When on, the app shows the maintenance message and cannot be used. The Console is not affected."),
			Fields: []Input{
				{Key: "enabled", Name: T("開啟維護模式", "Maintenance mode on"), Type: InputBoolean},
				{Key: "message_zh", Name: T("繁體中文維護訊息", "Maintenance message in Traditional Chinese"), Type: InputLongtext, MaxLength: 300,
					Help: TP("留空時顯示「系統正在維護，請稍後再試。」", "If empty, “The service is under maintenance. Try again later.” is shown.")},
				{Key: "message_en", Name: T("英文維護訊息", "Maintenance message in English"), Type: InputLongtext, MaxLength: 300},
			}},
	)
	return out
}

// Control 是 App 保存的功能開關、版本要求與維護模式。
type Control struct {
	Features    map[string]bool `json:"features"`
	Versions    Versions        `json:"versions"`
	Maintenance Maintenance     `json:"maintenance"`
}

// FeatureOn 回傳功能是否開啟（沒有設定過的功能為開啟）。
func (c Control) FeatureOn(key string) bool {
	on, ok := c.Features[key]
	return !ok || on
}

// SettingValues 回傳一項設定的目前值（GET /settings/{key}）；不是這三項時 ok 為 false。
func (c Control) SettingValues(key string, features []Feature) (map[string]any, bool) {
	switch key {
	case SettingFeatures:
		v := map[string]any{}
		for _, f := range features {
			v[f.Key] = c.FeatureOn(f.Key)
		}
		return v, true
	case SettingVersions:
		x := c.Versions
		return map[string]any{
			"ios_min": nilIfBlank(x.IOS.Min), "ios_latest": nilIfBlank(x.IOS.Latest), "ios_url": nilIfBlank(x.IOS.URL),
			"android_min": nilIfBlank(x.Android.Min), "android_latest": nilIfBlank(x.Android.Latest), "android_url": nilIfBlank(x.Android.URL),
			"message_zh": nilIfBlank(x.Message.ZH), "message_en": nilIfBlank(x.Message.EN),
		}, true
	case SettingMaintenance:
		m := c.Maintenance
		return map[string]any{"enabled": m.Enabled, "message_zh": nilIfBlank(m.Message.ZH), "message_en": nilIfBlank(m.Message.EN)}, true
	}
	return nil, false
}

// ApplySetting 檢查並套用一項設定的新值（PUT /settings/{key}）；不是這三項時 ok 為 false。
func (c *Control) ApplySetting(key string, values map[string]json.RawMessage, features []Feature) (ok bool, err error) {
	in := ActionRequest{Input: values}
	strOr := func(k, cur string) string {
		if in.Sent(k) {
			return in.String(k)
		}
		return cur
	}
	fe := map[string]Text{}
	switch key {
	case SettingFeatures:
		next := map[string]bool{}
		for k, v := range c.Features {
			next[k] = v
		}
		for _, f := range features {
			if in.Sent(f.Key) {
				next[f.Key] = in.Bool(f.Key, true)
			} else {
				next[f.Key] = c.FeatureOn(f.Key)
			}
		}
		c.Features = next
	case SettingVersions:
		pv := func(p string, cur PlatformVersion) PlatformVersion {
			x := PlatformVersion{
				Min:    strOr(p+"_min", cur.Min),
				Latest: strOr(p+"_latest", cur.Latest),
				URL:    strOr(p+"_url", cur.URL),
			}
			for k, v := range map[string]string{p + "_min": x.Min, p + "_latest": x.Latest} {
				if v != "" && !ValidVersion(v) {
					fe[k] = T("版本格式例如 2.1.0。", "Use a version such as 2.1.0.")
				}
			}
			if x.Min != "" && x.Latest != "" && ValidVersion(x.Min) && ValidVersion(x.Latest) && CompareVersions(x.Min, x.Latest) > 0 {
				fe[p+"_latest"] = T("最新版本不能低於最低版本。", "The latest version cannot be lower than the minimum.")
			}
			if x.URL != "" {
				if !validHTTPSURL(x.URL) {
					fe[p+"_url"] = T("網址必須以 https:// 開頭。", "The URL must start with https://.")
				}
			}
			return x
		}
		nextVer := Versions{
			IOS:     pv("ios", c.Versions.IOS),
			Android: pv("android", c.Versions.Android),
			Message: T(strOr("message_zh", c.Versions.Message.ZH), strOr("message_en", c.Versions.Message.EN)),
		}
		if (nextVer.Message.ZH == "") != (nextVer.Message.EN == "") {
			fe["message_en"] = T("請同時填寫兩種語言，或兩者都留空。", "Fill in both languages, or leave both empty.")
		}
		if len(fe) > 0 {
			return true, Validation(fe)
		}
		c.Versions = nextVer
	case SettingMaintenance:
		enabled := c.Maintenance.Enabled
		if in.Sent("enabled") {
			enabled = in.Bool("enabled", false)
		}
		nextMaint := Maintenance{
			Enabled: enabled,
			Message: T(strOr("message_zh", c.Maintenance.Message.ZH), strOr("message_en", c.Maintenance.Message.EN)),
		}
		if (nextMaint.Message.ZH == "") != (nextMaint.Message.EN == "") {
			fe["message_en"] = T("請同時填寫兩種語言，或兩者都留空。", "Fill in both languages, or leave both empty.")
		}
		if len(fe) > 0 {
			return true, Validation(fe)
		}
		c.Maintenance = nextMaint
	default:
		return false, nil
	}
	return true, nil
}

// Public 回傳行動 App 看到的設定：anns 為所有公告，cl 與 ref 決定顯示哪些。
func (c Control) Public(anns []Announcement, cl Client, ref string, features []Feature, now time.Time) RemoteConfig {
	out := RemoteConfig{Maintenance: c.Maintenance, Versions: c.Versions, Features: map[string]bool{}, Announcements: []PublicAnnouncement{}}
	out.Maintenance.Message = orText(c.Maintenance.Message, DefaultMaintenanceMessage)
	out.Versions.Message = orText(c.Versions.Message, DefaultUpgradeMessage)
	for _, f := range features {
		out.Features[f.Key] = c.FeatureOn(f.Key)
	}
	for _, a := range anns {
		if a.Matches(cl, ref, now) {
			out.Announcements = append(out.Announcements, a.Public())
		}
	}
	return out
}
