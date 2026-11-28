package adminkit

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestReverifyControlCacheGenAndApplySettingPreservation(t *testing.T) {
	// 1. ApplySetting：未傳入的欄位與新部署尚未進快取 Manifest 的功能開關必須保留，明確傳入 null / 空字串才清除
	ctrl := Control{
		Features: map[string]bool{"f_old": false, "f_newly_deployed": false},
		Versions: Versions{
			IOS:     PlatformVersion{Min: "2.0.0", Latest: "2.3.0", URL: "https://apps.apple.com/app/id1"},
			Android: PlatformVersion{Min: "1.9.0", Latest: "2.1.0", URL: "https://play.google.com/store/apps/details?id=x"},
			Message: T("請更新", "Please update"),
		},
		Maintenance: Maintenance{Enabled: true, Message: T("維護中", "Under maintenance")},
	}
	ok, err := ctrl.ApplySetting(SettingFeatures, map[string]json.RawMessage{}, []Feature{{Key: "f_old", Name: T("舊功能", "Old")}})
	if !ok || err != nil {
		t.Fatalf("ApplySetting features failed: ok=%v err=%v", ok, err)
	}
	if ctrl.Features["f_old"] != false || ctrl.Features["f_newly_deployed"] != false {
		t.Fatalf("omitted or newly deployed features were reset to true: %+v", ctrl.Features)
	}
	if ok, err := ctrl.ApplySetting(SettingVersions, map[string]json.RawMessage{
		"ios_min": json.RawMessage(`"2.1.0"`),
	}, nil); !ok || err != nil {
		t.Fatalf("ApplySetting partial versions failed: ok=%v err=%v", ok, err)
	}
	if ctrl.Versions.IOS.Min != "2.1.0" || ctrl.Versions.IOS.Latest != "2.3.0" || ctrl.Versions.Android.Min != "1.9.0" || ctrl.Versions.Message.ZH != "請更新" {
		t.Fatalf("partial SettingVersions wiped unsent fields: %+v", ctrl.Versions)
	}
	// 明確傳入 null 則清除欄位
	if ok, err := ctrl.ApplySetting(SettingVersions, map[string]json.RawMessage{
		"message_zh": json.RawMessage(`null`),
		"message_en": json.RawMessage(`null`),
	}, nil); !ok || err != nil {
		t.Fatalf("ApplySetting explicit null failed: ok=%v err=%v", ok, err)
	}
	if ctrl.Versions.Message.ZH != "" || ctrl.Versions.Message.EN != "" {
		t.Fatalf("explicit null did not clear version message: %+v", ctrl.Versions.Message)
	}

	// 2. ClientOf 重複 X-App-Version 標頭、ParseList 多位元組 sort 截斷、NumberMap 錯誤清理與韓文填充碼剝除
	req := httptest.NewRequest(http.MethodGet, "/?sort="+strings.Repeat("中", 70)+"&q=\u3164\u180b", nil)
	req.Header.Add(HeaderPlatform, "ios")
	req.Header.Add(HeaderVersion, "99.0.0")
	req.Header.Add(HeaderVersion, "1.0.0")
	cl := ClientOf(req)
	if !cl.InvalidVersion || cl.Version != "" {
		t.Fatalf("duplicate X-App-Version header must set InvalidVersion: %+v", cl)
	}
	lp := ParseList(req)
	if lp.Q != "" || len([]rune(lp.Sort)) != 64 || !strings.HasSuffix(lp.Sort, "中") {
		t.Fatalf("ParseList Hangul filler strip or rune-safe sort truncation failed: Q=%q Sort=%q", lp.Q, lp.Sort)
	}
	ar := ActionRequest{Input: map[string]json.RawMessage{"m": json.RawMessage(`{"ok":1,"bad":"str"}`)}}
	if got := ar.NumberMap("m"); len(got) != 0 {
		t.Fatalf("NumberMap partial unmarshal error must return empty map, got %+v", got)
	}

	// 3. Ops.loadControl 在並發讀取與 putSetting 失效期間絕不回傳提交前舊快取
	e := newOps(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 15 {
				_ = e.ops.Gate(e.ctx, Client{Platform: "ios", Version: "1.0.0"})
			}
		}()
	}
	var out SettingsResponse
	if cerr := e.call(e.ops.putSetting(SettingMaintenance), "PUT", "/x", nil, map[string]any{
		"values": map[string]any{"enabled": true}, "if_version": "0",
	}, &out); cerr != nil {
		t.Fatalf("putSetting failed: %v", cerr)
	}
	if out.Values["enabled"] != true || e.ops.Gate(e.ctx, Client{}).Status != http.StatusServiceUnavailable {
		t.Fatalf("putSetting returned stale cache under concurrent loadControl: out=%+v", out)
	}
	wg.Wait()
}
