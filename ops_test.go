package adminkit

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"crypto/rand"
	"encoding/hex"

	_ "github.com/lib/pq"
)

// Ops 的測試需要 PostgreSQL（CONSOLE_TEST_DATABASE_URL，與 Console 的整合測試相同）；每個測試建立自己的資料庫。

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	base := os.Getenv("CONSOLE_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("CONSOLE_TEST_DATABASE_URL is not set")
	}
	admin, err := sql.Open("postgres", base)
	if err != nil {
		t.Fatal(err)
	}
	var rb [4]byte
	_, _ = rand.Read(rb[:])
	name := "ops_test_" + hex.EncodeToString(rb[:])
	if _, err := admin.Exec("CREATE DATABASE " + name); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(base)
	u.Path = "/" + name
	db, err := sql.Open("postgres", u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		_, _ = admin.Exec("DROP DATABASE " + name + " WITH (FORCE)")
		admin.Close()
	})
	return db
}

func hk(y int, m time.Month, d, h int) time.Time { return time.Date(y, m, d, h, 0, 0, 0, HongKong) }

type opsEnv struct {
	t     *testing.T
	ctx   context.Context
	ops   *Ops
	clock time.Time
	out   []string // SignOutDevice 的呼叫
}

func newOps(t *testing.T) *opsEnv {
	db := testDB(t)
	e := &opsEnv{t: t, ctx: context.Background(), clock: hk(2026, 11, 2, 10)} // 星期一
	m := Manifest{
		Resources: []Resource{{Key: "groups", Name: T("群組", "Groups"), Permission: "groups.view"}},
		Analytics: &Analytics{Active: true, Metrics: []Metric{{Key: "events", Name: T("事件", "Events")}}},
	}
	e.ops = &Ops{DB: db, Manifest: &m,
		UsersSQL: "SELECT id, created_at FROM test_users",
		Metrics:  map[string]string{"events": "SELECT at FROM test_events"},
		Features: []Feature{{Key: "create_group", Name: T("建立群組", "Creating groups")}},
		ResolveUser: func(_ context.Context, ref string) (string, bool, error) {
			id, ok := strings.CutPrefix(ref, "local:")
			return id, ok, nil
		},
		SignOutDevice: func(_ context.Context, user, device string) error { e.out = append(e.out, user+"/"+device); return nil },
		Now:           func() time.Time { return e.clock },
	}
	for _, q := range []string{
		"CREATE TABLE test_users (id text PRIMARY KEY, created_at timestamptz NOT NULL)",
		"CREATE TABLE test_events (at timestamptz NOT NULL)",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.ops.Migrate(e.ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.ops.Migrate(e.ctx); err != nil {
		t.Fatalf("migrate twice: %v", err)
	}
	return e
}

func (e *opsEnv) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.ops.DB.Exec(q, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *opsEnv) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.ops.DB.QueryRow(q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// call 呼叫 Ops 的 Admin API 處理函式（不經 Token 驗證）。
func (e *opsEnv) call(h HandlerFunc, method, path string, pathValues map[string]string, body any, out any, perms ...string) *Error {
	e.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	r := httptest.NewRequest(method, path, &buf)
	r.Header.Set("Content-Type", "application/json")
	for k, v := range pathValues {
		r.SetPathValue(k, v)
	}
	w := httptest.NewRecorder()
	if err := h(w, r, &Actor{Sub: "00000000-0000-4000-8000-000000000001", Name: "Ada", Perms: perms}); err != nil {
		if ae, ok := err.(*Error); ok {
			return ae
		}
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	if w.Code != http.StatusOK {
		e.t.Fatalf("%s %s: status %d %s", method, path, w.Code, w.Body)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			e.t.Fatal(err)
		}
	}
	return nil
}

func params(from, to, interval string) AnalyticsParams {
	r := httptest.NewRequest("GET", "/?from="+from+"&to="+to+"&interval="+interval, nil)
	p, err := ParseAnalytics(r)
	if err != nil {
		panic(err)
	}
	return p
}

func TestOpsUsageAndAnalytics(t *testing.T) {
	e := newOps(t)
	ios := Client{Platform: "ios", Version: "2.1.0", Device: "device-ios-1"}
	android := Client{Platform: "android", Version: "2.0.0", Device: "device-and-1"}
	e.exec(`INSERT INTO test_users VALUES ('1', $1), ('2', $1), ('3', $2)`, hk(2026, 11, 2, 9).UTC(), hk(2026, 11, 3, 9).UTC())
	e.exec(`INSERT INTO test_events VALUES ($1), ($1), ($2)`, hk(2026, 11, 2, 12).UTC(), hk(2026, 11, 4, 12).UTC())

	// 11 月 2 日：用戶 1（iOS）、用戶 2（Android）；同一日重複的要求只有一列
	e.ops.Touch(e.ctx, "1", ios, "203.0.113.1")
	e.ops.Touch(e.ctx, "1", ios, "203.0.113.1")
	e.ops.Touch(e.ctx, "2", android, "")
	// 舊版應用程式沒有附上平台與版本：保留已記錄的值
	e.ops.Touch(e.ctx, "1", Client{}, "")
	if n := e.count("SELECT count(*) FROM ops_daily_active WHERE platform = 'ios' AND version = '2.1.0'"); n != 1 {
		t.Fatalf("daily active rows for user 1 = %d", n)
	}
	// 11 月 3 日：用戶 1 與用戶 3
	e.clock = hk(2026, 11, 3, 10)
	e.ops.Touch(e.ctx, "1", ios, "203.0.113.2")
	e.ops.Touch(e.ctx, "3", ios, "")
	// 11 月 10 日（下一週）：用戶 1
	e.clock = hk(2026, 11, 10, 10)
	e.ops.Touch(e.ctx, "1", ios, "203.0.113.2")

	day, err := e.ops.Series(e.ctx, params("2026-11-01", "2026-11-04", "day"), MetricActiveUsers)
	if err != nil {
		t.Fatal(err)
	}
	if day["2026-11-02"] != 2 || day["2026-11-03"] != 2 || day["2026-11-04"] != 0 {
		t.Fatalf("daily active = %v", day)
	}
	week, _ := e.ops.Series(e.ctx, params("2026-11-02", "2026-11-15", "week"), MetricActiveUsers)
	if week["2026-11-02"] != 3 || week["2026-11-09"] != 1 {
		t.Fatalf("weekly active = %v", week)
	}
	nu, _ := e.ops.Series(e.ctx, params("2026-11-01", "2026-11-04", "day"), MetricNewUsers)
	if nu["2026-11-02"] != 2 || nu["2026-11-03"] != 1 {
		t.Fatalf("new users = %v", nu)
	}
	ev, _ := e.ops.Series(e.ctx, params("2026-11-01", "2026-11-30", "month"), "events")
	if ev["2026-11-01"] != 3 {
		t.Fatalf("events = %v", ev)
	}
	if _, err := e.ops.Series(e.ctx, params("2026-11-01", "2026-11-30", "month"), "nope"); err == nil {
		t.Fatal("unknown metric accepted")
	}

	// 留存：11 月 2 日的 2 位新用戶，11 月 3 日只有用戶 1 仍有使用
	ret, err := e.ops.Retention(e.ctx, params("2026-11-01", "2026-11-03", "day"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ret.Cohorts) != 2 || ret.Cohorts[0].Date != "2026-11-02" || ret.Cohorts[0].Size != 2 ||
		ret.Cohorts[0].Retained[0] != 2 || ret.Cohorts[0].Retained[1] != 1 || ret.Cohorts[0].Retained[2] != 0 {
		t.Fatalf("retention = %+v", ret)
	}
	if _, err := e.ops.Retention(e.ctx, params("2026-11-01", "2026-11-03", "month")); err == nil {
		t.Fatal("monthly retention accepted")
	}
	bd, _ := e.ops.Breakdown(e.ctx, AnalyticsParams{From: hk(2026, 11, 1, 0), To: hk(2026, 11, 11, 0), Dimension: DimensionPlatform})
	if len(bd.Items) != 2 || bd.Items[0] != (BreakdownItem{"ios", 2}) || bd.Items[1] != (BreakdownItem{"android", 1}) {
		t.Fatalf("breakdown = %+v", bd)
	}

	// Admin API：沒有數字的權限時拒絕
	var series SeriesResponse
	if err := e.call(e.ops.analytics, "GET", "/admin/v1/analytics/series?keys=active_users,events&from=2026-11-01&to=2026-11-03", map[string]string{"kind": "series"}, nil, &series, PermAnalyticsView); err != nil {
		t.Fatal(err)
	}
	if len(series.Series["events"]) != 3 || series.Series["active_users"][1].Value != 2 {
		t.Fatalf("series = %+v", series)
	}

	// 用戶頁：使用統計
	v := map[string]any{}
	if err := e.ops.UserValues(e.ctx, "1", v); err != nil {
		t.Fatal(err)
	}
	if v["last_active"] != "2026-11-10" || v["active_days"] != int64(3) {
		t.Fatalf("user values = %v", v)
	}

	// 統計與清理：完結的期間另存為統計數字；超過 2 年的每日活躍刪除後仍可查詢每日的數字
	e.exec(`INSERT INTO ops_daily_active (day, user_id) VALUES ('2024-10-01', '9'), ('2024-10-01', '8')`)
	e.exec(`INSERT INTO ops_activity (user_id, at, kind) VALUES ('9', '2024-10-01T00:00:00Z', 'old')`)
	if err := e.ops.Maintain(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.count("SELECT count(*) FROM ops_daily_active WHERE day < '2025-01-01'"); n != 0 {
		t.Fatalf("old daily active rows = %d", n)
	}
	if n := e.count("SELECT count(*) FROM ops_activity"); n != 0 {
		t.Fatalf("old activity rows = %d", n)
	}
	old, _ := e.ops.Series(e.ctx, params("2024-10-01", "2024-10-02", "day"), MetricActiveUsers)
	if old["2024-10-01"] != 2 {
		t.Fatalf("saved daily count = %v", old)
	}
	if n := e.count("SELECT users FROM ops_active_counts WHERE period = 'week' AND start = '2026-11-02'"); n != 3 {
		t.Fatalf("saved weekly count = %d", n)
	}
	if err := e.ops.Maintain(e.ctx); err != nil {
		t.Fatalf("maintain twice: %v", err)
	}
}

func TestOpsDevicesAndActivity(t *testing.T) {
	e := newOps(t)
	c := Client{Platform: "ios", Version: "2.1.0", Device: "device-ios-1"}
	e.ops.Touch(e.ctx, "1", c, "203.0.113.1")
	e.ops.Touch(e.ctx, "1", Client{Platform: "android", Device: "device-and-1"}, "203.0.113.9")
	rows, err := e.ops.DeviceRows(e.ctx, "1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0]["status"] != "active" {
		t.Fatalf("devices = %v", rows)
	}
	if err := e.ops.SignOut(e.ctx, "1", "device-ios-1"); err != nil {
		t.Fatal(err)
	}
	if err := e.ops.SignOut(e.ctx, "1", "device-ios-1"); err == nil {
		t.Fatal("signed out twice")
	}
	if len(e.out) != 1 || e.out[0] != "1/device-ios-1" {
		t.Fatalf("SignOutDevice calls = %v", e.out)
	}
	at, err := e.ops.SignedOutAt(e.ctx, "1", "device-ios-1")
	if err != nil || at == nil || !at.Equal(e.clock.UTC()) {
		t.Fatalf("signed out at = %v %v", at, err)
	}
	if at, _ := e.ops.SignedOutAt(e.ctx, "1", "device-and-1"); at != nil {
		t.Fatal("other device signed out")
	}
	rows, _ = e.ops.DeviceRows(e.ctx, "1")
	for _, r := range rows {
		if r["id"] == "device-ios-1" && r["status"] != "signed_out" {
			t.Fatalf("device status = %v", r)
		}
	}
	// 重新登入後再使用：狀態回到使用中
	e.clock = e.clock.Add(time.Minute)
	e.ops.Touch(e.ctx, "1", c, "203.0.113.1")
	rows, _ = e.ops.DeviceRows(e.ctx, "1")
	if rows[0]["id"] != "device-ios-1" || rows[0]["status"] != "active" {
		t.Fatalf("device after new sign-in = %v", rows[0])
	}

	// 操作紀錄
	e.ops.Log(e.ctx, "1", "group_create", &RefValue{Resource: "groups", ID: "5", Title: "旅行"})
	e.clock = e.clock.Add(time.Second)
	e.ops.Log(e.ctx, "1", "sign_in", nil)
	e.ops.Log(e.ctx, "2", "sign_in", nil)
	var page Page[Item]
	if err := e.call(e.ops.listActivity, "GET", "/admin/v1/resources/activity?user=local:1&limit=1", nil, nil, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Values["kind"] != "sign_in" || page.Next == nil {
		t.Fatalf("activity page 1 = %+v", page)
	}
	if err := e.call(e.ops.listActivity, "GET", "/admin/v1/resources/activity?user=local:1&cursor="+*page.Next, nil, nil, &page, "groups.view"); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Next != nil {
		t.Fatalf("activity page 2 = %+v", page)
	}
	if target, _ := page.Items[0].Values["target"].(map[string]any); target["title"] != "旅行" {
		t.Fatalf("activity target = %v", page.Items[0].Values)
	}
	// 缺少 groups.view 權限時不外洩資源標題
	var unauthPage Page[Item]
	if err := e.call(e.ops.listActivity, "GET", "/admin/v1/resources/activity?user=local:1&kind=group_create", nil, nil, &unauthPage); err != nil {
		t.Fatal(err)
	}
	if len(unauthPage.Items) != 1 || unauthPage.Items[0].Values["target"] != nil {
		t.Fatalf("unauthorized activity leaked target: %+v", unauthPage.Items)
	}
	if err := e.call(e.ops.listActivity, "GET", "/admin/v1/resources/activity?user=00000000-0000-4000-8000-000000000009", nil, nil, &page); err != nil || len(page.Items) != 0 {
		t.Fatalf("unknown user activity = %+v %v", page, err)
	}

	if err := e.ops.DeleteUser(e.ctx, "1"); err != nil {
		t.Fatal(err)
	}
	if n := e.count("SELECT (SELECT count(*) FROM ops_devices) + (SELECT count(*) FROM ops_activity WHERE user_id = '1') + (SELECT count(*) FROM ops_daily_active WHERE user_id = '1')"); n != 0 {
		t.Fatalf("rows left after DeleteUser = %d", n)
	}
}

func TestOpsAnnouncementsAndControl(t *testing.T) {
	e := newOps(t)
	ios := Client{Platform: "ios", Version: "2.1.0"}
	var res struct {
		Item    DetailResponse `json:"item"`
		Deleted bool           `json:"deleted"`
	}
	create := map[string]any{"input": map[string]any{"title_zh": "維護通知", "title_en": "Maintenance", "body_zh": "今晚維護。", "body_en": "Tonight.",
		"style": "banner", "platform": "ios"}}
	if err := e.call(e.ops.createAnnouncement, "POST", "/x", map[string]string{"action": "create"}, create, &res); err != nil {
		t.Fatal(err)
	}
	id, ver := res.Item.ID, res.Item.Version
	if res.Item.Values["created_by"] != "Ada" || ver != "1" {
		t.Fatalf("created = %+v", res.Item)
	}
	if err := e.call(e.ops.createAnnouncement, "POST", "/x", map[string]string{"action": "create"}, map[string]any{"input": map[string]any{}}, nil); err == nil || err.Code != "validation-failed" {
		t.Fatalf("empty announcement: %v", err)
	}
	msg, err := ParseMessage(ActionRequest{Input: map[string]json.RawMessage{"title_zh": json.RawMessage(`"提示"`), "title_en": json.RawMessage(`"Notice"`),
		"body_zh": json.RawMessage(`"內容"`), "body_en": json.RawMessage(`"Body"`)}}, "local:7", e.clock.UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.ops.AddAnnouncement(e.ctx, msg, &Actor{Sub: "s", Name: "Bea"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := e.ops.Public(e.ctx, ios, "local:7")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Announcements) != 2 || !cfg.Features["create_group"] {
		t.Fatalf("public = %+v", cfg)
	}
	if cfg, _ := e.ops.Public(e.ctx, Client{Platform: "android"}, ""); len(cfg.Announcements) != 0 {
		t.Fatalf("android public = %+v", cfg.Announcements)
	}

	// 修改要附上目前的版本；立即結束後不再顯示
	edit := map[string]any{"if_version": "9", "input": create["input"]}
	if err := e.call(e.ops.announcementAction, "POST", "/x", map[string]string{"id": id, "action": "edit"}, edit, nil); err == nil || err.Code != "version-mismatch" {
		t.Fatalf("stale edit: %v", err)
	}
	if err := e.call(e.ops.announcementAction, "POST", "/x", map[string]string{"id": id, "action": "end"}, map[string]any{"if_version": ver}, &res); err != nil {
		t.Fatal(err)
	}
	if res.Item.Values["status"] != AnnouncementEnded || res.Item.Version != "2" {
		t.Fatalf("ended = %+v", res.Item)
	}
	if cfg, _ := e.ops.Public(e.ctx, ios, ""); len(cfg.Announcements) != 0 {
		t.Fatalf("ended announcement still public: %+v", cfg.Announcements)
	}
	var page Page[Item]
	if err := e.call(e.ops.listAnnouncements, "GET", "/x?status=ended", nil, nil, &page); err != nil || len(page.Items) != 1 {
		t.Fatalf("ended list = %+v %v", page, err)
	}
	if err := e.call(e.ops.announcementAction, "POST", "/x", map[string]string{"id": id, "action": "delete"}, map[string]any{"if_version": "2"}, &res); err != nil || !res.Deleted {
		t.Fatalf("delete: %v", err)
	}
	if err := e.call(e.ops.getAnnouncement, "GET", "/x", map[string]string{"id": id}, nil, nil); err == nil || err.Code != "not-found" {
		t.Fatalf("deleted announcement: %v", err)
	}

	// 功能開關、版本要求、維護模式
	var s SettingsResponse
	if err := e.call(e.ops.getSetting(SettingFeatures), "GET", "/x", nil, nil, &s); err != nil {
		t.Fatal(err)
	}
	if s.Version != "0" || s.Values["create_group"] != true {
		t.Fatalf("features = %+v", s)
	}
	put := func(key string, values map[string]any, ifVersion string) (*Error, SettingsResponse) {
		var out SettingsResponse
		err := e.call(e.ops.putSetting(key), "PUT", "/x", nil, map[string]any{"values": values, "if_version": ifVersion}, &out)
		return err, out
	}
	if err, s := put(SettingFeatures, map[string]any{"create_group": false}, "0"); err != nil || s.Version != "1" {
		t.Fatalf("put features: %v %+v", err, s)
	}
	if err, _ := put(SettingFeatures, map[string]any{"create_group": true}, "0"); err == nil || err.Code != "version-mismatch" {
		t.Fatalf("stale put: %v", err)
	}
	if e.ops.FeatureOn(e.ctx, "create_group") || !e.ops.FeatureOn(e.ctx, "unknown") {
		t.Fatal("feature switch not applied")
	}
	if err, _ := put(SettingVersions, map[string]any{"ios_min": "2.2", "ios_url": "http://x"}, "0"); err == nil || err.Fields["ios_url"].EN == "" {
		t.Fatalf("invalid versions: %v", err)
	}
	if err, _ := put(SettingVersions, map[string]any{"ios_min": "2.2"}, "0"); err != nil {
		t.Fatal(err)
	}
	if g := e.ops.Gate(e.ctx, ios); g.Status != 426 {
		t.Fatalf("gate for old version = %+v", g)
	}
	if g := e.ops.Gate(e.ctx, Client{Platform: "ios"}); g.Status != 0 {
		t.Fatalf("gate without version = %+v", g)
	}
	if err, _ := put(SettingMaintenance, map[string]any{"enabled": true}, "0"); err != nil {
		t.Fatal(err)
	}
	if g := e.ops.Gate(e.ctx, Client{}); g.Status != 503 || g.Message.ZH == "" {
		t.Fatalf("gate in maintenance = %+v", g)
	}
	// 其他副本在快取到期後才讀到新的設定
	other := &Ops{DB: e.ops.DB, UsersSQL: e.ops.UsersSQL, Features: e.ops.Features, Now: e.ops.Now}
	if g := other.Gate(e.ctx, Client{}); g.Status != 503 {
		t.Fatalf("other replica gate = %+v", g)
	}
}
