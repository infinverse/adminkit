package adminkit

// Text 是要顯示給管理員看的文字：繁體中文與英文都必須提供（PLAN.md §4.1）。
type Text struct {
	ZH string `json:"zh-HK"`
	EN string `json:"en"`
}

// T 建立 Text。
func T(zh, en string) Text { return Text{ZH: zh, EN: en} }

// TP 建立 *Text（選填欄位用）。
func TP(zh, en string) *Text { t := T(zh, en); return &t }

// Manifest 是 App 對自己的管理頁面的描述（PLAN.md §5）。
type Manifest struct {
	Contract     int           `json:"contract"`
	App          AppInfo       `json:"app"`
	Permissions  []Permission  `json:"permissions"`
	User         UserPage      `json:"user"`
	Resources    []Resource    `json:"resources,omitempty"`
	Restrictions []Restriction `json:"restrictions"`
	Roles        []Role        `json:"roles,omitempty"`
	Settings     []Setting     `json:"settings,omitempty"`
	Summary      []SummaryItem `json:"summary,omitempty"`
	Analytics    *Analytics    `json:"analytics,omitempty"`
}

type AppInfo struct {
	Key         string `json:"key"`
	Name        Text   `json:"name"`
	Icon        string `json:"icon,omitempty"` // https 網址
	SSOClientID string `json:"sso_client_id,omitempty"`
}

// 標準權限與限制：每個 App 都必須宣告（PLAN.md §4.3、§5.8）。
const (
	PermUsersView          = "users.view"
	PermRestrictionsManage = "restrictions.manage"
	PermRolesManage        = "roles.manage"
	RestrictionApp         = "app"
)

// 第二版的標準權限（PLAN.md §19.3）：有對應功能時才需要宣告。
const (
	PermUsersEdit           = "users.edit"           // 修改 App 自己的用戶資料
	PermAnalyticsView       = "analytics.view"       // 數據分析（宣告 analytics 時必須有）
	PermAnnouncementsManage = "announcements.manage" // 公告
	PermControlManage       = "control.manage"       // 功能開關、版本要求、維護模式
)

type Permission struct {
	Key         string `json:"key"`
	Name        Text   `json:"name"`
	Description *Text  `json:"description,omitempty"`
	Group       *Text  `json:"group,omitempty"`
	// Private：保護用戶的私人內容；要明確授予，每次查看都寫入審計紀錄（PLAN.md §5.2）。
	Private bool `json:"private,omitempty"`
}

// 欄位類型（PLAN.md §5.3）：只增不減、不改語意。
const (
	TypeText     = "text"
	TypeLongtext = "longtext"
	TypeNumber   = "number"
	TypeMoney    = "money"
	TypeBoolean  = "boolean"
	TypeDatetime = "datetime"
	TypeDate     = "date"
	TypeEnum     = "enum"
	TypeTags     = "tags"
	TypeUser     = "user"
	TypeRef      = "ref"
	TypeImage    = "image"
	TypeURL      = "url"
	TypeCode     = "code"
	TypeJSON     = "json"
)

// FieldTypes 是所有欄位類型。
var FieldTypes = []string{TypeText, TypeLongtext, TypeNumber, TypeMoney, TypeBoolean, TypeDatetime, TypeDate, TypeEnum, TypeTags, TypeUser, TypeRef, TypeImage, TypeURL, TypeCode, TypeJSON}

// Tones 是 enum 選項與摘要項目的色調。
var Tones = []string{"neutral", "info", "success", "warning", "danger"}

type Field struct {
	Key     string   `json:"key"`
	Name    Text     `json:"name"`
	Type    string   `json:"type"`
	Options []Option `json:"options,omitempty"` // enum
	Unit    *Text    `json:"unit,omitempty"`    // number
	Width   string   `json:"width,omitempty"`   // s | m | l
}

type Option struct {
	Value string `json:"value"`
	Name  Text   `json:"name"`
	Tone  string `json:"tone,omitempty"`
}

// 篩選類型（PLAN.md §5.4）。date_range 的參數為 {key}_from、{key}_to（YYYY-MM-DD）。
const (
	FilterEnum      = "enum"
	FilterBoolean   = "boolean"
	FilterText      = "text"
	FilterDateRange = "date_range"
	FilterUser      = "user"
)

var FilterTypes = []string{FilterEnum, FilterBoolean, FilterText, FilterDateRange, FilterUser}

type Filter struct {
	Key  string `json:"key"`
	Name *Text  `json:"name,omitempty"` // 有 options_from 時可省略（沿用該欄的名稱）
	Type string `json:"type"`
	// Options：enum 的選項；OptionsFrom：沿用列表某個 enum 欄位的名稱與選項。
	Options     []Option `json:"options,omitempty"`
	OptionsFrom string   `json:"options_from,omitempty"`
	// Hidden：不在工具列顯示，只供 list 區塊與摘要連結使用（例如「屬於某模板」）。
	Hidden bool `json:"hidden,omitempty"`
}

type Sort struct {
	Key  string `json:"key"`
	Name Text   `json:"name"`
}

type ListView struct {
	Columns       []Field           `json:"columns"`
	Summary       []Field           `json:"summary,omitempty"`
	Filters       []Filter          `json:"filters,omitempty"`
	Search        bool              `json:"search,omitempty"`
	Sorts         []Sort            `json:"sorts,omitempty"` // 第一個是預設
	Defaults      map[string]string `json:"defaults,omitempty"`
	ReorderAction string            `json:"reorder_action,omitempty"`
}

// 詳情區塊類型（PLAN.md §5.5）。
const (
	SectionFields   = "fields"
	SectionText     = "text"
	SectionTable    = "table"
	SectionList     = "list"
	SectionTimeline = "timeline"
)

var SectionTypes = []string{SectionFields, SectionText, SectionTable, SectionList, SectionTimeline}

type Section struct {
	Type    string  `json:"type"`
	Key     string  `json:"key"`
	Name    *Text   `json:"name,omitempty"`
	Fields  []Field `json:"fields,omitempty"`  // fields
	Field   string  `json:"field,omitempty"`   // text：values 裏的欄位
	Columns []Field `json:"columns,omitempty"` // table
	// list：內嵌另一個資源的列表；Filter 的值可用 {id}（目前詳情的 ID）或 {ref}（用戶頁的 ref）。
	Resource string            `json:"resource,omitempty"`
	Filter   map[string]string `json:"filter,omitempty"`
	// Permission：區塊需要額外權限才顯示；App 不得回傳管理員沒有權限的區塊內容。
	Permission string `json:"permission,omitempty"`
	// table 的操作（PLAN.md §19.3）：scope row 為每列的操作（RowKey 為每列的識別欄位，可以不在 Columns 內），
	// scope section 為區塊的操作（例如「加入成員」）。
	RowKey  string   `json:"row_key,omitempty"`
	Actions []Action `json:"actions,omitempty"`
}

type Detail struct {
	Sections []Section `json:"sections"`
}

// 輸入類型（操作的表單與設定）。
const (
	InputText     = "text"
	InputLongtext = "longtext"
	InputNumber   = "number"
	InputBoolean  = "boolean"
	InputEnum     = "enum"
	InputTags     = "tags"
	InputDate     = "date"
	InputDatetime = "datetime"
	InputDuration = "duration" // 秒數
	// 第二版（PLAN.md §19.3）
	InputUser      = "user"       // 選擇此 App 的用戶；值為 ref
	InputNumberMap = "number_map" // 每個選項一個數字；值為 {選項: 數字}
)

var InputTypes = []string{InputText, InputLongtext, InputNumber, InputBoolean, InputEnum, InputTags, InputDate, InputDatetime, InputDuration, InputUser, InputNumberMap}

type Input struct {
	Key         string   `json:"key"`
	Name        Text     `json:"name"`
	Type        string   `json:"type"`
	Required    bool     `json:"required,omitempty"`
	Options     []Option `json:"options,omitempty"`
	MaxLength   int      `json:"max_length,omitempty"`
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	Default     any      `json:"default,omitempty"`
	DefaultFrom string   `json:"default_from,omitempty"` // 以目前詳情（列操作為該列）的欄位值預填
	// OptionsFrom：enum、number_map 的選項取自目前詳情（列操作先找該列）的值，格式 [{value, name}]。
	OptionsFrom string `json:"options_from,omitempty"`
	Help        *Text  `json:"help,omitempty"`
	// Secret：只限設定；GET 只回 {"set": true|false}，PUT 留空代表不變（PLAN.md §5.10）。
	Secret bool `json:"secret,omitempty"`
}

// 操作的範圍、色調與原因（PLAN.md §5.6）。
const (
	ScopeItem = "item"
	ScopeBulk = "bulk"
	ScopeBoth = "both"
	// 第二版（PLAN.md §19.3）
	ScopeCollection = "collection" // 資源列表的新增類操作，沒有選擇項目
	ScopeRow        = "row"        // 表格每列的操作
	ScopeSection    = "section"    // 表格區塊的操作

	ToneDefault = "default"
	TonePrimary = "primary"
	ToneDanger  = "danger"

	ReasonNone     = "none"
	ReasonOptional = "optional"
	ReasonRequired = "required"
)

type Action struct {
	Key        string              `json:"key"`
	Name       Text                `json:"name"`
	Permission string              `json:"permission"`
	Scope      string              `json:"scope,omitempty"` // 預設 item
	When       map[string][]string `json:"when,omitempty"`  // 欄位值符合時才顯示
	Tone       string              `json:"tone,omitempty"`
	Confirm    *Text               `json:"confirm,omitempty"`
	Reason     string              `json:"reason,omitempty"` // 預設 none
	Form       []Input             `json:"form,omitempty"`
	StepUp     bool                `json:"step_up,omitempty"`
}

// ScopeOrDefault 回傳操作的範圍（省略時為 item）。
func (a Action) ScopeOrDefault() string {
	if a.Scope == "" {
		return ScopeItem
	}
	return a.Scope
}

// ReasonOrDefault 回傳原因的要求（省略時為 none）。
func (a Action) ReasonOrDefault() string {
	if a.Reason == "" {
		return ReasonNone
	}
	return a.Reason
}

type Nav struct {
	Group  *Text  `json:"group,omitempty"`
	Order  int    `json:"order,omitempty"`
	Parent string `json:"parent,omitempty"`
	Tab    *Text  `json:"tab,omitempty"`
}

type Resource struct {
	Key        string   `json:"key"`
	Name       Text     `json:"name"`
	Nav        *Nav     `json:"nav,omitempty"`
	Permission string   `json:"permission"`
	TitleField string   `json:"title_field,omitempty"`
	Hidden     bool     `json:"hidden,omitempty"`
	List       ListView `json:"list"`
	Detail     *Detail  `json:"detail,omitempty"` // nil：沒有詳情頁
	Actions    []Action `json:"actions,omitempty"`
}

type UserPage struct {
	ListColumns []Field   `json:"list_columns"`
	Fields      []Field   `json:"fields"`
	Sections    []Section `json:"sections,omitempty"`
	Actions     []Action  `json:"actions,omitempty"`
}

type Restriction struct {
	Key         string `json:"key"`
	Name        Text   `json:"name"`
	Description *Text  `json:"description,omitempty"`
}

type Role struct {
	Key         string `json:"key"`
	Name        Text   `json:"name"`
	Description *Text  `json:"description,omitempty"`
}

type Setting struct {
	Key         string  `json:"key"`
	Name        Text    `json:"name"`
	Description *Text   `json:"description,omitempty"`
	Permission  string  `json:"permission"`
	StepUp      bool    `json:"step_up,omitempty"`
	Fields      []Input `json:"fields"`
}

type SummaryItem struct {
	Key        string       `json:"key"`
	Name       Text         `json:"name"`
	Permission string       `json:"permission"`
	Tone       string       `json:"tone,omitempty"`
	Notify     bool         `json:"notify,omitempty"`
	Link       *SummaryLink `json:"link,omitempty"`
}

type SummaryLink struct {
	Resource string            `json:"resource"`
	Filters  map[string]string `json:"filters,omitempty"`
}

// Analytics 是數據分析（PLAN.md §19.3）。Active：App 記錄每日活躍用戶（平台與版本），
// 提供內建的 active_users、new_users、留存與分佈；Metrics：App 自己的每日數字。
type Analytics struct {
	Active  bool     `json:"active,omitempty"`
	Metrics []Metric `json:"metrics,omitempty"`
}

// 內建的數字（Analytics.Active 時提供）。
const (
	MetricActiveUsers = "active_users"
	MetricNewUsers    = "new_users"
)

type Metric struct {
	Key         string `json:"key"`
	Name        Text   `json:"name"`
	Description *Text  `json:"description,omitempty"`
	Group       *Text  `json:"group,omitempty"`
	// Permission：預設 analytics.view。
	Permission string `json:"permission,omitempty"`
	// Chart：line（預設）或 bar。
	Chart string `json:"chart,omitempty"`
}

// ── 查找 ──────────────────────────────────────────────────────────────────────

// Section 依 key 找區塊（詳情或用戶頁）。
func FindSection(ss []Section, key string) *Section {
	for i := range ss {
		if ss[i].Key == key {
			return &ss[i]
		}
	}
	return nil
}

// Action 依 key 找區塊的操作。
func (s *Section) Action(key string) *Action {
	for i := range s.Actions {
		if s.Actions[i].Key == key {
			return &s.Actions[i]
		}
	}
	return nil
}

// Metric 依 key 找數字（包括內建的 active_users、new_users）。
func (m *Manifest) Metric(key string) *Metric {
	if m.Analytics == nil {
		return nil
	}
	if m.Analytics.Active && (key == MetricActiveUsers || key == MetricNewUsers) {
		return &Metric{Key: key, Permission: PermAnalyticsView}
	}
	for i := range m.Analytics.Metrics {
		if m.Analytics.Metrics[i].Key == key {
			return &m.Analytics.Metrics[i]
		}
	}
	return nil
}

// MetricPermission 回傳數字的權限（預設 analytics.view）。
func (x *Metric) MetricPermission() string {
	if x.Permission == "" {
		return PermAnalyticsView
	}
	return x.Permission
}

// Resource 依 key 找資源。
func (m *Manifest) Resource(key string) *Resource {
	for i := range m.Resources {
		if m.Resources[i].Key == key {
			return &m.Resources[i]
		}
	}
	return nil
}

// Permission 依 key 找權限。
func (m *Manifest) Permission(key string) *Permission {
	for i := range m.Permissions {
		if m.Permissions[i].Key == key {
			return &m.Permissions[i]
		}
	}
	return nil
}

// IsPrivate 回傳權限是否保護私人內容。
func (m *Manifest) IsPrivate(perm string) bool {
	p := m.Permission(perm)
	return p != nil && p.Private
}

// Setting 依 key 找設定。
func (m *Manifest) Setting(key string) *Setting {
	for i := range m.Settings {
		if m.Settings[i].Key == key {
			return &m.Settings[i]
		}
	}
	return nil
}

// HasRestriction 回傳是否宣告了該限制。
func (m *Manifest) HasRestriction(key string) bool {
	for _, r := range m.Restrictions {
		if r.Key == key {
			return true
		}
	}
	return false
}

// HasRole 回傳是否宣告了該角色。
func (m *Manifest) HasRole(key string) bool {
	for _, r := range m.Roles {
		if r.Key == key {
			return true
		}
	}
	return false
}

// UserAction 依 key 找用戶頁的操作。
func (m *Manifest) UserAction(key string) *Action {
	for i := range m.User.Actions {
		if m.User.Actions[i].Key == key {
			return &m.User.Actions[i]
		}
	}
	return nil
}

// Action 依 key 找資源的操作。
func (r *Resource) Action(key string) *Action {
	for i := range r.Actions {
		if r.Actions[i].Key == key {
			return &r.Actions[i]
		}
	}
	return nil
}

// Filter 依 key 找篩選條件。
func (r *Resource) Filter(key string) *Filter {
	for i := range r.List.Filters {
		if r.List.Filters[i].Key == key {
			return &r.List.Filters[i]
		}
	}
	return nil
}

// Column 依 key 找列表欄位。
func (r *Resource) Column(key string) *Field {
	for i := range r.List.Columns {
		if r.List.Columns[i].Key == key {
			return &r.List.Columns[i]
		}
	}
	return nil
}

// HasSort 回傳是否宣告了該排序。
func (r *Resource) HasSort(key string) bool {
	for _, s := range r.List.Sorts {
		if s.Key == key {
			return true
		}
	}
	return false
}
