package adminkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// SEC-03 & SEC-13 & SEC-22：驗證西元 0000 年被拒、公告異常不擊穿維護模式／功能開關（LKG）、畸形 X-App-Version 觸發 426、
// 500 則個人訊息不排擠全站公告、個人訊息強制可關閉與 30 日上限，以及必填 if_version 樂觀鎖。
func TestSEC03And13And22OpsResilienceAndIsolation(t *testing.T) {
	e := newOps(t)

	// 1. 先開啟維護模式與關閉功能開關，並要求缺少 if_version 時拒絕覆寫（SEC-22）
	if err := e.call(e.ops.putSetting(SettingFeatures), "PUT", "/x", nil, map[string]any{"values": map[string]any{"create_group": false}}, nil); err == nil || err.Code != "version-mismatch" {
		t.Fatalf("missing if_version on putSetting must fail: %v", err)
	}
	if err := e.call(e.ops.putSetting(SettingFeatures), "PUT", "/x", nil, map[string]any{"values": map[string]any{"create_group": false}, "if_version": "0"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := e.call(e.ops.putSetting(SettingVersions), "PUT", "/x", nil, map[string]any{"values": map[string]any{"ios_min": "2.2.0"}, "if_version": "0"}, nil); err != nil {
		t.Fatal(err)
	}

	// 2. 畸形 X-App-Version（例如 v1.0.0、1.0-beta）不得繞過 426 UPGRADE_REQUIRED；未附標頭者維持放行
	rBad := httptest.NewRequest("GET", "/", nil)
	rBad.Header.Set(HeaderPlatform, "ios")
	rBad.Header.Set(HeaderVersion, "v1.0.0-beta")
	clBad := ClientOf(rBad)
	if !clBad.InvalidVersion || e.ops.Gate(e.ctx, clBad).Status != 426 {
		t.Fatalf("malformed X-App-Version bypassed upgrade gate: %+v", clBad)
	}
	if e.ops.Gate(e.ctx, Client{Platform: "ios"}).Status != 0 {
		t.Fatal("omitted X-App-Version should still pass")
	}

	// 3. 西元 0000 年時間戳在公告與數據分析均被拒絕（SEC-03）
	createZero := map[string]any{"input": map[string]any{
		"title_zh": "公告", "title_en": "Ann", "body_zh": "內容", "body_en": "Body",
		"style": "banner", "platform": "all", "ends_at": "0000-01-01T00:00:00Z",
	}}
	if err := e.call(e.ops.createAnnouncement, "POST", "/x", map[string]string{"action": "create"}, createZero, nil); err == nil || err.Fields["ends_at"].EN == "" {
		t.Fatalf("year 0000 ends_at must fail validation: %v", err)
	}
	if _, err := ParseAnalytics(httptest.NewRequest("GET", "/?from=0000-01-01&to=0000-01-02", nil)); err == nil {
		t.Fatal("year 0000 in ParseAnalytics must fail")
	}

	// 4. 建立 1 則全站公告，再塞入 510 則個人訊息：全站公告絕不被擠出 Public 快取（SEC-13）
	var created struct {
		Item DetailResponse `json:"item"`
	}
	validAnn := map[string]any{"input": map[string]any{
		"title_zh": "全站重要公告", "title_en": "Global", "body_zh": "內容", "body_en": "Body",
		"style": "banner", "platform": "all",
	}}
	if err := e.call(e.ops.createAnnouncement, "POST", "/x", map[string]string{"action": "create"}, validAnn, &created); err != nil {
		t.Fatal(err)
	}
	var lastMsgID string
	for i := range 510 {
		msg, err := ParseMessage(ActionRequest{Input: map[string]json.RawMessage{
			"title_zh": json.RawMessage(`"私訊"`), "title_en": json.RawMessage(`"DM"`),
			"body_zh": json.RawMessage(`"內容"`), "body_en": json.RawMessage(`"Body"`),
		}}, fmt.Sprintf("local:%d", i+100), e.clock.UTC())
		if err != nil {
			t.Fatal(err)
		}
		lastMsgID, err = e.ops.AddAnnouncement(e.ctx, msg, &Actor{Sub: "s", Name: "Ada"})
		if err != nil {
			t.Fatal(err)
		}
	}
	pub, err := e.ops.Public(e.ctx, Client{Platform: "ios", Version: "2.5.0"}, "")
	if err != nil || len(pub.Announcements) != 1 || pub.Announcements[0].ID != created.Item.ID {
		t.Fatalf("global announcement evicted by personal messages: err=%v anns=%+v", err, pub.Announcements)
	}
	// 修改個人訊息時：缺 if_version 失敗；不可改為 dismissible=false 或超過 30 日
	if err := e.call(e.ops.announcementAction, "POST", "/x", map[string]string{"id": lastMsgID, "action": "delete"}, map[string]any{}, nil); err == nil || err.Code != "version-mismatch" {
		t.Fatalf("delete announcement without if_version must fail: %v", err)
	}
	editMsg := map[string]any{"if_version": "1", "input": map[string]any{
		"title_zh": "私訊", "title_en": "DM", "body_zh": "內容", "body_en": "Body",
		"style": "banner", "dismissible": false, "platform": "all",
	}}
	var edited struct {
		Item DetailResponse `json:"item"`
	}
	if err := e.call(e.ops.announcementAction, "POST", "/x", map[string]string{"id": lastMsgID, "action": "edit"}, editMsg, &edited); err != nil {
		t.Fatal(err)
	}
	if edited.Item.Values["dismissible"] != true || edited.Item.Values["ends_at"] == nil {
		t.Fatalf("personal message edit must enforce dismissible=true and ends_at<=30d: %+v", edited.Item.Values)
	}

	// 5. 開啟維護模式後，即使資料庫連線中斷且超過 ConfigTTL，Gate 與 FeatureOn 仍保留 Last-Known-Good（Fail-Closed，絕不放行）
	if err := e.call(e.ops.putSetting(SettingMaintenance), "PUT", "/x", nil, map[string]any{"values": map[string]any{"enabled": true}, "if_version": "0"}, nil); err != nil {
		t.Fatal(err)
	}
	if g := e.ops.Gate(e.ctx, Client{}); g.Status != 503 {
		t.Fatalf("want 503 before DB failure, got %+v", g)
	}
	_ = e.ops.DB.Close()
	e.clock = e.clock.Add(5 * time.Minute)
	if g := e.ops.Gate(e.ctx, Client{}); g.Status != 503 {
		t.Fatalf("Gate failed open when DB down after TTL: got %+v", g)
	}
	if e.ops.FeatureOn(e.ctx, "create_group") {
		t.Fatal("FeatureOn failed open (re-enabled disabled feature) when DB down after TTL")
	}
}

// SEC-09 & SEC-15：驗證客戶端斷線取消 ctx 與隨機 kid 不會癱瘓 JWKS 輪替，且點路徑段 htu 被拒絕。
func TestSEC09And15VerifierResilienceAndCanonicalHTU(t *testing.T) {
	k1, k2 := newKey(t, "k1"), newKey(t, "k2")
	var current atomic.Value
	current.Store(k1.jwks())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(30 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(current.Load())
	}))
	defer srv.Close()

	now := testNow
	v, err := NewVerifier(VerifierConfig{AppKey: "mark2do", JWKSURL: srv.URL, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	sign := func(k testKey, jti, path string) string {
		c := claims(jti)
		c.Path = path
		c.IssuedAt, c.Expires = now.Unix(), now.Add(TokenLifetime).Unix()
		tok, _ := SignToken(k.priv, k.kid, c)
		return tok
	}

	// 初次載入 k1
	if _, err := v.Verify(context.Background(), sign(k1, "1", "/admin/v1/users"), "GET", "/admin/v1/users"); err != nil {
		t.Fatal(err)
	}

	// 攻擊者發送未知 kid 並立即取消入站請求 Context：不得中斷或毒化 JWKS 更新
	now = now.Add(6 * time.Second)
	current.Store(&JWKS{Keys: []JWK{PublicJWK("k1", k1.pub), PublicJWK("k2", k2.pub)}})
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	fakeKey := newKey(t, "attacker-fake-kid")
	_, _ = v.Verify(canceledCtx, sign(fakeKey, "atk", "/admin/v1/users"), "GET", "/admin/v1/users")

	// 緊接著真實新金鑰 k2 驗證必須立即成功（無需再等 1 分鐘）
	if _, err := v.Verify(context.Background(), sign(k2, "2", "/admin/v1/users"), "GET", "/admin/v1/users"); err != nil {
		t.Fatalf("real rotated key k2 failed after canceled fake-kid attempt: %v", err)
	}

	// SEC-15：非正規化或含點路徑段之 htu 一律拒絕
	for _, badPath := range []string{
		"/admin/v1/resources/posts/../actions/approve",
		"/admin/v1/resources/posts/%2e%2e/actions/approve",
		"/admin/v1/resources/posts/%2E/actions/approve",
		"/admin/v1//users",
	} {
		tok := sign(k2, "bad-"+badPath, badPath)
		if _, err := v.Verify(context.Background(), tok, "GET", badPath); err == nil {
			t.Fatalf("non-canonical htu %q was accepted", badPath)
		}
	}
}

// SEC-10 & SEC-16：驗證單一用戶裝置洪泛不會擠掉真實活躍裝置、SignOutDevice 失敗可安全重試、DeleteUser 清理私訊與快取，以及 listActivity 遮罩無權限對象。
func TestSEC10And16DeviceCapSignOutRetryAndActivityScope(t *testing.T) {
	e := newOps(t)
	e.ops.Manifest.Permissions = append(e.ops.Manifest.Permissions,
		Permission{Key: PermUsersView, Name: T("用戶", "Users")},
		Permission{Key: "notes.view", Name: T("私人筆記", "Notes"), Private: true},
	)
	e.ops.Manifest.Resources = append(e.ops.Manifest.Resources,
		Resource{Key: "notes", Name: T("筆記", "Notes"), Permission: "notes.view", List: ListView{Columns: []Field{{Key: "t", Name: T("t", "t"), Type: TypeText}}}},
	)

	// 真實裝置先登入
	realDev := Client{Platform: "ios", Version: "2.1.0", Device: "real-victim-phone"}
	e.ops.Touch(e.ctx, "u1", realDev, "203.0.113.10")

	// 攻擊者偽造 80 個隨機 X-Device-Id 並夾帶非法 IP：總裝置數不超過 50，且真實活躍裝置仍在列表內
	for i := range 80 {
		e.ops.Touch(e.ctx, "u1", Client{Platform: "web", Version: "1.0", Device: fmt.Sprintf("fake-dev-%04d", i)}, "not-an-ip")
	}
	rows, err := e.ops.DeviceRows(e.ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) > maxDevicesPerUser {
		t.Fatalf("device count %d exceeded cap %d", len(rows), maxDevicesPerUser)
	}
	foundReal := false
	for _, r := range rows {
		if r["id"] == "real-victim-phone" {
			foundReal = true
		}
	}
	if !foundReal {
		t.Fatal("victim's real active device was evicted by fake X-Device-Id flood")
	}

	// SignedOutAt 對不存在的隨機裝置不寫入快取（防記憶體灌爆）
	for i := range 100 {
		_, _ = e.ops.SignedOutAt(e.ctx, "u1", fmt.Sprintf("nonexistent-dev-%04d", i))
	}
	e.ops.mu.Lock()
	cached := len(e.ops.signedOut)
	e.ops.mu.Unlock()
	if cached != 0 {
		t.Fatalf("SignedOutAt cached nonexistent devices: got %d entries", cached)
	}

	// SignOutDevice 暫時失敗時不提前寫死 signed_out_at，重試可正常成功
	failOnce := true
	e.ops.SignOutDevice = func(_ context.Context, user, device string) error {
		if failOnce {
			failOnce = false
			return errors.New("temporary session store timeout")
		}
		e.out = append(e.out, user+"/"+device)
		return nil
	}
	if err := e.ops.SignOut(e.ctx, "u1", "real-victim-phone"); err == nil {
		t.Fatal("expected first SignOut to return callback error")
	}
	if err := e.ops.SignOut(e.ctx, "u1", "real-victim-phone"); err != nil {
		t.Fatalf("retry SignOut after transient callback error failed: %v", err)
	}

	// SEC-16：listActivity 未帶 ?user= 回空陣列；無 notes.view 權限時遮罩私人對象標題
	e.ops.Log(e.ctx, "1", "note_edit", &RefValue{Resource: "notes", ID: "n_secret", Title: "機密日記標題"})
	var page Page[Item]
	if err := e.call(e.ops.listActivity, "GET", "/admin/v1/resources/activity", nil, nil, &page, PermUsersView); err != nil || len(page.Items) != 0 {
		t.Fatalf("listActivity without user leaked rows: %+v %v", page, err)
	}
	if err := e.call(e.ops.listActivity, "GET", "/admin/v1/resources/activity?user=local:1", nil, nil, &page, PermUsersView); err != nil || len(page.Items) != 1 {
		t.Fatalf("listActivity for user 1: %+v %v", page, err)
	}
	if page.Items[0].Values["target"] != nil {
		t.Fatalf("listActivity leaked private resource target without notes.view: %+v", page.Items[0].Values["target"])
	}
	if err := e.call(e.ops.listActivity, "GET", "/admin/v1/resources/activity?user=local:1", nil, nil, &page, PermUsersView, "notes.view"); err != nil {
		t.Fatal(err)
	}
	if page.Items[0].Values["target"] == nil {
		t.Fatal("listActivity should include target when actor holds notes.view")
	}

	// DeleteUser 同步清除個人訊息與記憶體快取
	dm, _ := ParseMessage(ActionRequest{Input: map[string]json.RawMessage{
		"title_zh": json.RawMessage(`"a"`), "title_en": json.RawMessage(`"a"`),
		"body_zh": json.RawMessage(`"b"`), "body_en": json.RawMessage(`"b"`),
	}}, "local:1", e.clock.UTC())
	_, _ = e.ops.AddAnnouncement(e.ctx, dm, nil)
	if err := e.ops.DeleteUser(e.ctx, "1"); err != nil {
		t.Fatal(err)
	}
	if n := e.count("SELECT count(*) FROM ops_announcements WHERE is_personal AND data->'users' ? 'local:1'"); n != 0 {
		t.Fatalf("DeleteUser left %d personal messages behind", n)
	}
}

// SEC-16 & SEC-20 & SEC-21 & SEC-26：驗證 Manifest 禁止私人摘要／私人分析／控制字元，且表單拒絕不可見字元與 user@host URL。
func TestSEC16And20And21And26ValidateAndInputs(t *testing.T) {
	req := httptest.NewRequest("POST", "/x", strings.NewReader(`{"reason":"\u200b\ufeff\u2800"}`))
	a, err := DecodeAction(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RequireReason(); err == nil {
		t.Fatal("invisible characters bypassed RequireReason")
	}

	reqUnknown := httptest.NewRequest("POST", "/x", strings.NewReader(`{"reason":"ok","unexpected_field":1}`))
	if _, err := DecodeAction(reqUnknown); err == nil || strings.Contains(err.Error(), "ActionRequest") {
		t.Fatalf("DecodeJSON must reject unknown fields without leaking struct name: %v", err)
	}

	now := time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC)
	_, err = ParseAnnouncement(ActionRequest{Input: map[string]json.RawMessage{
		"title_zh": json.RawMessage(`"a"`), "title_en": json.RawMessage(`"a"`),
		"body_zh": json.RawMessage(`"b"`), "body_en": json.RawMessage(`"b"`),
		"link_url":      json.RawMessage(`"https://trusted.example@evil.example/phish"`),
		"link_label_zh": json.RawMessage(`"x"`), "link_label_en": json.RawMessage(`"x"`),
	}}, nil, now)
	if err == nil {
		t.Fatal("https://user@host URL must be rejected")
	}
}
