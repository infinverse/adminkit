package adminkit_test

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/infinverse/adminkit"
)

// 第二版的契約（PLAN.md §19.3）：表格的操作、新的輸入類型、數據分析與遠端控制。

func minimal() adminkit.Manifest {
	T := adminkit.T
	return adminkit.Manifest{
		Contract: adminkit.Contract,
		App:      adminkit.AppInfo{Key: "x", Name: T("X", "X")},
		Permissions: []adminkit.Permission{
			{Key: adminkit.PermUsersView, Name: T("查看用戶", "View users")},
			{Key: adminkit.PermRestrictionsManage, Name: T("設定限制", "Manage restrictions")},
			{Key: adminkit.PermAnalyticsView, Name: T("查看數據分析", "View analytics")},
			{Key: adminkit.PermAnnouncementsManage, Name: T("管理公告", "Manage announcements")},
			{Key: adminkit.PermControlManage, Name: T("遠端控制", "Remote control")},
			{Key: "groups.manage", Name: T("管理群組", "Manage groups")},
		},
		User: adminkit.UserPage{
			ListColumns: []adminkit.Field{{Key: "name", Name: T("名稱", "Name"), Type: adminkit.TypeText}},
			Fields:      []adminkit.Field{{Key: "name", Name: T("名稱", "Name"), Type: adminkit.TypeText}},
			Actions: []adminkit.Action{{Key: "message", Name: T("發送 App 內訊息", "Send in-app message"), Permission: adminkit.PermAnnouncementsManage,
				Scope: adminkit.ScopeBoth, Form: adminkit.MessageForm()}},
		},
		Resources: []adminkit.Resource{
			adminkit.AnnouncementsResource(&adminkit.Nav{Order: 90}),
			{
				Key: "groups", Name: T("群組", "Groups"), Permission: "groups.manage",
				List: adminkit.ListView{Columns: []adminkit.Field{{Key: "name", Name: T("名稱", "Name"), Type: adminkit.TypeText}}},
				Detail: &adminkit.Detail{Sections: []adminkit.Section{{
					Type: adminkit.SectionTable, Key: "members", Name: adminkit.TP("成員", "Members"), RowKey: "member_id",
					Columns: []adminkit.Field{{Key: "name", Name: T("名稱", "Name"), Type: adminkit.TypeText}},
					Actions: []adminkit.Action{
						{Key: "remove", Name: T("移除成員", "Remove member"), Permission: "groups.manage", Scope: adminkit.ScopeRow, Tone: adminkit.ToneDanger,
							Confirm: adminkit.TP("成員會被移除。", "The member will be removed."), When: map[string][]string{"role": {"member"}}},
						{Key: "add", Name: T("加入成員", "Add member"), Permission: "groups.manage", Scope: adminkit.ScopeSection,
							Form: []adminkit.Input{{Key: "user", Name: T("用戶", "User"), Type: adminkit.InputUser, Required: true}}},
						{Key: "split", Name: T("分攤", "Split"), Permission: "groups.manage", Scope: adminkit.ScopeRow,
							Form: []adminkit.Input{{Key: "shares", Name: T("分攤", "Shares"), Type: adminkit.InputNumberMap, OptionsFrom: "members", DefaultFrom: "shares"}}},
					},
				}}},
			},
		},
		Restrictions: []adminkit.Restriction{{Key: adminkit.RestrictionApp, Name: T("禁止使用", "Blocked")}},
		Settings:     adminkit.ControlSettings([]adminkit.Feature{{Key: "create_group", Name: T("建立群組", "Create groups")}}),
		Analytics: &adminkit.Analytics{Active: true, Metrics: []adminkit.Metric{
			{Key: "groups_created", Name: T("新建群組", "Groups created"), Chart: "bar"},
		}},
	}
}

func TestV2ManifestIsValid(t *testing.T) {
	m := minimal()
	if ps := m.Validate(); len(ps) > 0 {
		t.Fatalf("problems: %v", ps)
	}
	if m.Metric(adminkit.MetricActiveUsers) == nil || m.Metric("groups_created") == nil || m.Metric("nope") != nil {
		t.Fatal("Metric lookup")
	}
	sec := adminkit.FindSection(m.Resources[1].Detail.Sections, "members")
	if sec == nil || sec.Action("add") == nil {
		t.Fatal("FindSection / Action")
	}
}

func TestV2ValidateFindsProblems(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(m *adminkit.Manifest)
		want   string
	}{
		{"row action without row_key", func(m *adminkit.Manifest) { m.Resources[1].Detail.Sections[0].RowKey = "" }, "row actions need row_key"},
		{"item scope in a section", func(m *adminkit.Manifest) { m.Resources[1].Detail.Sections[0].Actions[1].Scope = adminkit.ScopeItem }, "must be one of row, section"},
		{"section action with when", func(m *adminkit.Manifest) {
			m.Resources[1].Detail.Sections[0].Actions[1].When = map[string][]string{"x": {"y"}}
		}, "section actions cannot have when"},
		{"actions outside tables", func(m *adminkit.Manifest) { m.Resources[1].Detail.Sections[0].Type = adminkit.SectionTimeline }, "only for table sections"},
		{"number_map without options", func(m *adminkit.Manifest) {
			m.Resources[1].Detail.Sections[0].Actions[2].Form[0].OptionsFrom = ""
		}, "at least one option"},
		{"options_from on text", func(m *adminkit.Manifest) {
			m.Resources[1].Detail.Sections[0].Actions[2].Form[0].Type = adminkit.InputText
		}, "only for enum and number_map"},
		{"analytics permission", func(m *adminkit.Manifest) { m.Permissions = append(m.Permissions[:2], m.Permissions[3:]...) }, `"analytics.view" is required`},
		{"reserved metric", func(m *adminkit.Manifest) { m.Analytics.Metrics[0].Key = adminkit.MetricActiveUsers }, "is reserved"},
		{"chart", func(m *adminkit.Manifest) { m.Analytics.Metrics[0].Chart = "pie" }, "must be line or bar"},
		{"collection with when", func(m *adminkit.Manifest) {
			m.Resources[0].Actions[0].When = map[string][]string{"status": {"active"}}
		}, "collection actions cannot have when"},
		{"user collection scope", func(m *adminkit.Manifest) { m.User.Actions[0].Scope = adminkit.ScopeCollection }, "must be one of item, bulk, both"},
	}
	for _, tc := range cases {
		m := minimal()
		tc.mutate(&m)
		ps := strings.Join(m.Validate(), "\n")
		if !strings.Contains(ps, tc.want) {
			t.Errorf("%s: want %q in\n%s", tc.name, tc.want, ps)
		}
	}
}

func TestParseAnalytics(t *testing.T) {
	r := httptest.NewRequest("GET", "/admin/v1/analytics/series?keys=active_users,%20new_users&from=2026-10-29&to=2026-11-04&interval=week", nil)
	p, err := adminkit.ParseAnalytics(r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(p.Keys, ",") != "active_users,new_users" {
		t.Fatalf("keys %v", p.Keys)
	}
	// 2026-10-29 是星期四：第一週由星期一 10-26 開始；11-02 是星期一
	var got []string
	for _, b := range p.Buckets() {
		got = append(got, adminkit.Date(b))
	}
	if strings.Join(got, ",") != "2026-10-26,2026-11-02" {
		t.Fatalf("buckets %v", got)
	}
	pts := p.Fill(map[string]int64{"2026-11-02": 5})
	if len(pts) != 2 || pts[0].Value != 0 || pts[1].Value != 5 {
		t.Fatalf("fill %v", pts)
	}
	for _, q := range []string{"from=2026-01-01&to=2025-01-01", "from=2023-01-01&to=2026-01-01", "from=x&to=2026-01-01", "from=2026-01-01&to=2026-01-02&interval=year"} {
		if _, err := adminkit.ParseAnalytics(httptest.NewRequest("GET", "/x?"+q, nil)); err == nil {
			t.Errorf("%s: want an error", q)
		}
	}
	m, _ := adminkit.ParseAnalytics(httptest.NewRequest("GET", "/x?from=2026-01-15&to=2026-03-02&interval=month", nil))
	if n := len(m.Buckets()); n != 3 {
		t.Fatalf("months %d", n)
	}
}

func TestVersionsAndClient(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"2.1.0", "2.10", -1}, {"2.1", "2.1.0", 0}, {"3", "2.9.9", 1}} {
		if got := adminkit.CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("%s vs %s = %d", c.a, c.b, got)
		}
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set(adminkit.HeaderPlatform, "iOS")
	r.Header.Set(adminkit.HeaderVersion, "2.1.0")
	r.Header.Set(adminkit.HeaderDevice, "not a device id!")
	cl := adminkit.ClientOf(r)
	if cl.Platform != "ios" || cl.Version != "2.1.0" || cl.Device != "" {
		t.Fatalf("client %+v", cl)
	}
	var tr adminkit.ActiveTracker
	now := time.Date(2026, 11, 4, 10, 0, 0, 0, adminkit.HongKong)
	if !tr.First("u1", cl, now) || tr.First("u1", cl, now.Add(time.Hour)) || !tr.First("u1", adminkit.Client{Platform: "ios", Version: "2.2.0"}, now) {
		t.Fatal("tracker within a day")
	}
	if !tr.First("u1", adminkit.Client{Platform: "ios", Version: "2.2.0"}, now.Add(24*time.Hour)) {
		t.Fatal("tracker resets the next day")
	}
}

func input(kv map[string]any) adminkit.ActionRequest {
	in := adminkit.ActionRequest{Input: map[string]json.RawMessage{}}
	for k, v := range kv {
		b, _ := json.Marshal(v)
		in.Input[k] = b
	}
	return in
}

func TestAnnouncements(t *testing.T) {
	now := time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC)
	base := map[string]any{"title_zh": "維護通知", "title_en": "Maintenance", "body_zh": "內容", "body_en": "Body", "style": "dialog", "platform": "ios", "min_version": "2.0"}
	a, err := adminkit.ParseAnnouncement(input(base), nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if a.Style != "dialog" || len(a.Platforms) != 1 || a.Status(now) != adminkit.AnnouncementActive {
		t.Fatalf("parsed %+v", a)
	}
	ios := adminkit.Client{Platform: "ios", Version: "2.1"}
	if !a.Matches(ios, "", now) || a.Matches(adminkit.Client{Platform: "android", Version: "2.1"}, "", now) || a.Matches(adminkit.Client{Platform: "ios", Version: "1.9"}, "", now) {
		t.Fatal("matches")
	}
	bad := map[string]any{"title_zh": "", "title_en": "x", "body_zh": "x", "body_en": "x", "link_url": "http://x", "min_version": "abc",
		"starts_at": "2026-11-05T00:00:00Z", "ends_at": "2026-11-04T00:00:00Z"}
	_, err = adminkit.ParseAnnouncement(input(bad), nil, now)
	e, ok := err.(*adminkit.Error)
	if !ok || len(e.Fields) < 5 {
		t.Fatalf("want field errors, got %v", err)
	}
	for _, k := range []string{"title_zh", "link_url", "link_label_zh", "min_version", "ends_at"} {
		if _, ok := e.Fields[k]; !ok {
			t.Errorf("missing field error %q in %v", k, e.Fields)
		}
	}
	msg, err := adminkit.ParseMessage(input(map[string]any{"title_zh": "a", "title_en": "a", "body_zh": "b", "body_en": "b"}), "ref1", now)
	if err != nil || msg.EndsAt == nil || !msg.Matches(ios, "ref1", now) || msg.Matches(ios, "ref2", now) || msg.Matches(ios, "", now) {
		t.Fatalf("message %+v %v", msg, err)
	}
	if msg.Matches(ios, "ref1", now.AddDate(0, 0, 31)) {
		t.Fatal("message ends after 30 days")
	}
}

func TestControl(t *testing.T) {
	features := []adminkit.Feature{{Key: "create_group", Name: adminkit.T("建立群組", "Create groups")}}
	var c adminkit.Control
	if !c.FeatureOn("create_group") {
		t.Fatal("features default to on")
	}
	raw := func(kv map[string]any) map[string]json.RawMessage { return input(kv).Input }
	if ok, err := c.ApplySetting(adminkit.SettingFeatures, raw(map[string]any{"create_group": false}), features); !ok || err != nil || c.FeatureOn("create_group") {
		t.Fatalf("features %v %v", ok, err)
	}
	if _, err := c.ApplySetting(adminkit.SettingVersions, raw(map[string]any{"ios_min": "2.1", "ios_latest": "2.0", "ios_url": "http://x", "message_zh": "只有中文"}), features); err == nil {
		t.Fatal("want validation errors")
	}
	if _, err := c.ApplySetting(adminkit.SettingVersions, raw(map[string]any{"ios_min": "2.1", "ios_latest": "2.2", "ios_url": "https://apps.apple.com/app/x"}), features); err != nil {
		t.Fatal(err)
	}
	if g := c.Public(nil, adminkit.Client{}, "", features, time.Now()).Check(adminkit.Client{Platform: "ios", Version: "2.0"}); g.Status != 426 || g.Message.ZH == "" {
		t.Fatalf("version gate %+v", g)
	}
	if g := (adminkit.RemoteConfig{}).Check(adminkit.Client{Platform: "ios"}); g.Status != 0 {
		t.Fatal("old apps without a version pass")
	}
	if _, err := c.ApplySetting(adminkit.SettingMaintenance, raw(map[string]any{"enabled": true}), features); err != nil {
		t.Fatal(err)
	}
	pub := c.Public(nil, adminkit.Client{}, "", features, time.Now())
	if g := pub.Check(adminkit.Client{}); g.Status != 503 || g.Message != adminkit.DefaultMaintenanceMessage {
		t.Fatalf("maintenance gate %+v", g)
	}
	if v, ok := c.SettingValues(adminkit.SettingVersions, features); !ok || v["ios_min"] != "2.1" || v["android_min"] != nil {
		t.Fatalf("values %v", v)
	}
	if ok, _ := c.ApplySetting("ai", nil, features); ok {
		t.Fatal("other settings are not handled")
	}
}
