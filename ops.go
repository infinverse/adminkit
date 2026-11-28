package adminkit

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 營運資料（PLAN.md §19.5、§19.7）。Ops 把每日活躍、登入裝置、操作紀錄、公告與遠端控制保存在 App 自己的
// PostgreSQL（只用 database/sql，資料表以 ops_ 開頭），並提供數據分析、操作紀錄、公告與遠端控制的 Admin API，
// 以及行動 App 讀取的公開設定與維護模式、版本要求的檢查。

const (
	// Retention 是每日活躍、操作紀錄與登入裝置的保留期（【C20】2 年）；活躍用戶數另存為統計數字，不會刪除。
	Retention = 730 * 24 * time.Hour
	// ConfigTTL 是公開設定的快取時間：Console 修改後，其他副本最遲在此時間後生效（同一副本立即生效）。
	ConfigTTL = 30 * time.Second

	deviceWriteEvery   = 10 * time.Minute
	maxAnnouncements   = 500
	maxDevicesPerUser  = 50
	maxDeviceCacheSize = 50000
	maxSignedOutCache  = 50000
)

// Ops 是 App 的營運資料。DB、UsersSQL 必填；其餘選填。
type Ops struct {
	DB *sql.DB
	// Manifest 用於檢查 App 自己的數字的權限。
	Manifest *Manifest
	// UsersSQL 是 App 現有用戶的子查詢，欄位為 id（text，與 Touch 的 user 相同）與 created_at（timestamptz），
	// 用於新用戶與留存，例如 SELECT uid::text AS id, to_timestamp(regtime) AS created_at FROM member WHERE deleted = 0。
	UsersSQL string
	// Metrics 是 App 自己的數字（key → 子查詢，每件事一列，欄位為 at timestamptz）。
	Metrics map[string]string
	// Features 是可關閉的功能（功能開關）。
	Features []Feature
	// ResolveUser 把 Console 的 ref 轉為 App 的用戶 ID（操作紀錄的篩選）；找不到時 ok 為 false。
	ResolveUser func(ctx context.Context, ref string) (id string, ok bool, err error)
	// SignOutDevice 結束用戶在一部裝置的登入狀態（例如刪除該裝置的 session）；Ops 已記錄登出時間。
	SignOutDevice func(ctx context.Context, user, device string) error
	Logger        *slog.Logger
	Now           func() time.Time

	tracker   ActiveTracker
	mu        sync.Mutex
	devices   map[string]deviceSeen
	signedOut map[string]signedOutEntry
	ctrl      *opsControlCache
	ctrlGen   uint64
	ctrlFetch chan struct{}
	anns      *opsAnnsCache
	annsFetch chan struct{}
}

type deviceSeen struct {
	at                    time.Time
	platform, version, ip string
	changes               uint8
}

type signedOutEntry struct {
	at      *time.Time
	checked time.Time
}

type opsControlCache struct {
	control  Control
	versions map[string]int
	at       time.Time
}

type opsAnnsCache struct {
	list []Announcement
	at   time.Time
}

func (o *Ops) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o *Ops) logger() *slog.Logger {
	if o.Logger != nil {
		return o.Logger
	}
	return slog.Default()
}

// background 回傳不受要求結束影響、有時限的 context（記錄不應因用戶中斷連線而失敗）。
func background(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
}

const opsSchema = `
CREATE TABLE IF NOT EXISTS ops_daily_active (
	day date NOT NULL,
	user_id text NOT NULL,
	platform text NOT NULL DEFAULT '',
	version text NOT NULL DEFAULT '',
	PRIMARY KEY (day, user_id)
);
CREATE INDEX IF NOT EXISTS ops_daily_active_user_idx ON ops_daily_active (user_id, day);
CREATE TABLE IF NOT EXISTS ops_active_counts (
	period text NOT NULL,
	start date NOT NULL,
	users integer NOT NULL,
	PRIMARY KEY (period, start)
);
CREATE TABLE IF NOT EXISTS ops_devices (
	user_id text NOT NULL,
	device_id text NOT NULL,
	platform text NOT NULL DEFAULT '',
	version text NOT NULL DEFAULT '',
	ip text NOT NULL DEFAULT '',
	first_seen timestamptz NOT NULL,
	last_seen timestamptz NOT NULL,
	signed_out_at timestamptz,
	PRIMARY KEY (user_id, device_id)
);
CREATE INDEX IF NOT EXISTS ops_devices_seen_idx ON ops_devices (last_seen);
CREATE TABLE IF NOT EXISTS ops_activity (
	id bigserial PRIMARY KEY,
	user_id text NOT NULL,
	at timestamptz NOT NULL,
	kind text NOT NULL,
	target jsonb
);
CREATE INDEX IF NOT EXISTS ops_activity_user_idx ON ops_activity (user_id, at DESC, id DESC);
CREATE INDEX IF NOT EXISTS ops_activity_at_idx ON ops_activity (at);
CREATE TABLE IF NOT EXISTS ops_announcements (
	id text PRIMARY KEY,
	data jsonb NOT NULL,
	version integer NOT NULL DEFAULT 1,
	created_at timestamptz NOT NULL,
	starts_at timestamptz,
	ends_at timestamptz,
	is_personal boolean NOT NULL DEFAULT false
);
ALTER TABLE ops_announcements ADD COLUMN IF NOT EXISTS starts_at timestamptz;
ALTER TABLE ops_announcements ADD COLUMN IF NOT EXISTS ends_at timestamptz;
ALTER TABLE ops_announcements ADD COLUMN IF NOT EXISTS is_personal boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS ops_announcements_open_idx ON ops_announcements (is_personal, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS ops_announcements_users_idx ON ops_announcements USING gin ((data->'users')) WHERE is_personal;
DO $$
DECLARE r RECORD;
BEGIN
	FOR r IN SELECT id, data FROM ops_announcements WHERE ends_at IS NULL AND data ? 'ends_at' AND data->>'ends_at' IS NOT NULL LOOP
		BEGIN
			UPDATE ops_announcements SET
				starts_at = CASE WHEN r.data->>'starts_at' IS NOT NULL THEN (r.data->>'starts_at')::timestamptz ELSE starts_at END,
				ends_at = (r.data->>'ends_at')::timestamptz,
				is_personal = jsonb_typeof(r.data->'users') = 'array' AND jsonb_array_length(r.data->'users') > 0
			WHERE id = r.id;
		EXCEPTION WHEN OTHERS THEN
			UPDATE ops_announcements SET ends_at = to_timestamp(0),
				is_personal = jsonb_typeof(r.data->'users') = 'array' AND jsonb_array_length(r.data->'users') > 0
			WHERE id = r.id;
		END;
	END LOOP;
	UPDATE ops_announcements SET is_personal = true
	WHERE NOT is_personal AND jsonb_typeof(data->'users') = 'array' AND jsonb_array_length(data->'users') > 0;
END $$;
CREATE TABLE IF NOT EXISTS ops_settings (
	key text PRIMARY KEY,
	data jsonb NOT NULL,
	version integer NOT NULL DEFAULT 1
);`

// Migrate 建立 Ops 的資料表（可重複執行）。
func (o *Ops) Migrate(ctx context.Context) error {
	tx, err := o.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext('ops_migrate'))"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, opsSchema); err != nil {
		return err
	}
	return tx.Commit()
}

// ── 每日活躍與登入裝置 ────────────────────────────────────────────────────────

func cleanIP(raw string) string {
	a, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return a.Unmap().String()
}

// Touch 記錄已登入用戶的一個要求：每人每日一列每日活躍（平台、版本），以及裝置的最後使用時間（最多每 10 分鐘寫入一次，每用戶最多保留 50 部裝置）。
// 寫入失敗只記錄，不影響要求。
func (o *Ops) Touch(ctx context.Context, user string, c Client, ip string) {
	if user == "" {
		return
	}
	ip = cleanIP(ip)
	now := o.now()
	first := o.tracker.First(user, c, now)
	device := c.Device != "" && o.deviceDue(user, c, ip, now)
	if !first && !device {
		return
	}
	ctx, cancel := background(ctx)
	defer cancel()
	if first {
		if _, err := o.DB.ExecContext(ctx, `
			INSERT INTO ops_daily_active (day, user_id, platform, version) VALUES ($1::text::date, $2, $3, $4)
			ON CONFLICT (day, user_id) DO UPDATE SET
				platform = CASE WHEN EXCLUDED.platform <> '' THEN EXCLUDED.platform ELSE ops_daily_active.platform END,
				version = CASE WHEN EXCLUDED.version <> '' THEN EXCLUDED.version ELSE ops_daily_active.version END`,
			Date(now), user, c.Platform, c.Version); err != nil {
			o.logger().WarnContext(ctx, "record daily active failed", "err", err)
		}
	}
	if device {
		o.upsertDevice(ctx, user, c, ip, now.UTC())
	}
}

func (o *Ops) upsertDevice(ctx context.Context, user string, c Client, ip string, nowUTC time.Time) {
	// 已存在的裝置直接更新；新裝置在用戶已達 50 部上限時先淘汰已登出或超過 24 小時未活動的舊裝置，仍滿 50 部活躍裝置則拒絕新增。
	res, err := o.DB.ExecContext(ctx, `
		UPDATE ops_devices SET
			platform = CASE WHEN $3 <> '' THEN $3 ELSE platform END,
			version = CASE WHEN $4 <> '' THEN $4 ELSE version END,
			ip = CASE WHEN $5 <> '' THEN $5 ELSE ip END,
			last_seen = $6
		WHERE user_id = $1 AND device_id = $2`,
		user, c.Device, c.Platform, c.Version, ip, nowUTC)
	if err != nil {
		o.logger().WarnContext(ctx, "record device failed", "err", err)
		return
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return
	}
	var count int
	if err := o.DB.QueryRowContext(ctx, "SELECT count(*) FROM ops_devices WHERE user_id = $1", user).Scan(&count); err != nil {
		o.logger().WarnContext(ctx, "count devices failed", "err", err)
		return
	}
	if count >= maxDevicesPerUser {
		_, _ = o.DB.ExecContext(ctx, `
			DELETE FROM ops_devices WHERE user_id = $1 AND device_id IN (
				SELECT device_id FROM ops_devices
				WHERE user_id = $1 AND ((signed_out_at IS NOT NULL AND signed_out_at >= last_seen) OR last_seen < $2)
				ORDER BY (signed_out_at IS NOT NULL AND signed_out_at >= last_seen) DESC, last_seen ASC
				LIMIT $3
			)`, user, nowUTC.Add(-24*time.Hour), count-maxDevicesPerUser+1)
		if err := o.DB.QueryRowContext(ctx, "SELECT count(*) FROM ops_devices WHERE user_id = $1", user).Scan(&count); err != nil || count >= maxDevicesPerUser {
			return
		}
	}
	if _, err := o.DB.ExecContext(ctx, `
		INSERT INTO ops_devices (user_id, device_id, platform, version, ip, first_seen, last_seen) VALUES ($1, $2, $3, $4, $5, $6, $6)
		ON CONFLICT (user_id, device_id) DO UPDATE SET
			platform = CASE WHEN EXCLUDED.platform <> '' THEN EXCLUDED.platform ELSE ops_devices.platform END,
			version = CASE WHEN EXCLUDED.version <> '' THEN EXCLUDED.version ELSE ops_devices.version END,
			ip = CASE WHEN EXCLUDED.ip <> '' THEN EXCLUDED.ip ELSE ops_devices.ip END,
			last_seen = EXCLUDED.last_seen`,
		user, c.Device, c.Platform, c.Version, ip, nowUTC); err != nil {
		o.logger().WarnContext(ctx, "record device failed", "err", err)
	}
}

// deviceDue 回傳是否需要寫入裝置：此程序第一次看到、超過 10 分鐘，或視窗內有限次數的平台／版本／IP 改變。
func (o *Ops) deviceDue(user string, c Client, ip string, now time.Time) bool {
	key := user + "\x00" + c.Device
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.devices == nil {
		o.devices = map[string]deviceSeen{}
	}
	last, ok := o.devices[key]
	if ok && now.Sub(last.at) < deviceWriteEvery {
		if last.platform == c.Platform && last.version == c.Version && last.ip == ip {
			return false
		}
		if last.changes >= 2 {
			return false
		}
		last.platform, last.version, last.ip = c.Platform, c.Version, ip
		last.changes++
		o.devices[key] = last
		return true
	}
	if !ok && len(o.devices) >= maxDeviceCacheSize {
		for k, d := range o.devices {
			if now.Sub(d.at) >= deviceWriteEvery {
				delete(o.devices, k)
			}
		}
		if len(o.devices) >= maxDeviceCacheSize {
			return false
		}
	}
	o.devices[key] = deviceSeen{at: now, platform: c.Platform, version: c.Version, ip: ip}
	return true
}

var deviceStatusOptions = []Option{
	{Value: "active", Name: T("使用中", "In use"), Tone: "success"},
	{Value: "signed_out", Name: T("已登出", "Signed out"), Tone: "neutral"},
}

var platformOptions = []Option{
	{Value: "ios", Name: T("iOS", "iOS")},
	{Value: "android", Name: T("Android", "Android")},
	{Value: "web", Name: T("網頁", "Web")},
	{Value: "macos", Name: T("macOS", "macOS")},
	{Value: "windows", Name: T("Windows", "Windows")},
	{Value: "linux", Name: T("Linux", "Linux")},
}

// DevicesSection 是用戶頁的「登入裝置」表格（DeviceRows 的列），每列可「登出此裝置」（權限 perm）。
func DevicesSection(perm string) Section {
	return Section{Type: SectionTable, Key: "devices", Name: TP("登入裝置", "Devices"), RowKey: "id",
		Columns: []Field{
			{Key: "platform", Name: T("平台", "Platform"), Type: TypeEnum, Options: platformOptions},
			{Key: "version", Name: T("應用程式版本", "App version"), Type: TypeText},
			{Key: "status", Name: T("狀態", "Status"), Type: TypeEnum, Options: deviceStatusOptions},
			{Key: "ip", Name: T("IP 位址", "IP address"), Type: TypeCode},
			{Key: "first_seen", Name: T("首次使用", "First used"), Type: TypeDatetime},
			{Key: "last_seen", Name: T("最後使用", "Last used"), Type: TypeDatetime},
		},
		Actions: []Action{{Key: "sign_out", Name: T("登出此裝置", "Sign out of this device"), Permission: perm, Scope: ScopeRow, Reason: ReasonOptional,
			When:    map[string][]string{"status": {"active"}},
			Confirm: TP("用戶在此裝置會被登出，需要重新登入。", "The user will be signed out on this device and will need to sign in again.")}},
	}
}

// DeviceRows 回傳用戶的登入裝置（最近使用的在前，最多 200 部）。只記錄附上裝置 ID 的應用程式版本。
func (o *Ops) DeviceRows(ctx context.Context, user string) ([]Row, error) {
	rows, err := o.DB.QueryContext(ctx, `
		SELECT device_id, platform, version, ip, first_seen, last_seen, signed_out_at FROM ops_devices
		WHERE user_id = $1 ORDER BY last_seen DESC, device_id LIMIT 200`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Row{}
	for rows.Next() {
		var id, platform, version, ip string
		var first, last time.Time
		var signedOut sql.NullTime
		if err := rows.Scan(&id, &platform, &version, &ip, &first, &last, &signedOut); err != nil {
			return nil, err
		}
		status := "active"
		if signedOut.Valid && !signedOut.Time.Before(last) {
			status = "signed_out"
		}
		out = append(out, Row{"id": id, "platform": nilIfBlank(platform), "version": nilIfBlank(version), "status": status,
			"ip": nilIfBlank(ip), "first_seen": first.UTC(), "last_seen": last.UTC()})
	}
	return out, rows.Err()
}

// SignOut 登出用戶的一部裝置：先呼叫 SignOutDevice 成功後再記錄登出時間（避免回呼失敗時永久卡在 409）。裝置不存在或已登出時回傳 conflict。
func (o *Ops) SignOut(ctx context.Context, user, device string) error {
	var lastSeen time.Time
	var signedOut sql.NullTime
	err := o.DB.QueryRowContext(ctx, "SELECT last_seen, signed_out_at FROM ops_devices WHERE user_id = $1 AND device_id = $2", user, device).Scan(&lastSeen, &signedOut)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && signedOut.Valid && !signedOut.Time.Before(lastSeen)) {
		return Conflict(T("此裝置已登出。", "This device is already signed out."))
	}
	if err != nil {
		return err
	}
	if o.SignOutDevice != nil {
		if err := o.SignOutDevice(ctx, user, device); err != nil {
			return err
		}
	}
	now := o.now().UTC()
	var recorded time.Time
	err = o.DB.QueryRowContext(ctx, `UPDATE ops_devices SET signed_out_at = GREATEST($3, last_seen)
		WHERE user_id = $1 AND device_id = $2 AND (signed_out_at IS NULL OR signed_out_at < last_seen)
		RETURNING signed_out_at`, user, device, now).Scan(&recorded)
	if errors.Is(err, sql.ErrNoRows) {
		return Conflict(T("此裝置已登出。", "This device is already signed out."))
	}
	if err != nil {
		return err
	}
	recorded = recorded.UTC()
	key := user + "\x00" + device
	o.mu.Lock()
	if o.signedOut == nil {
		o.signedOut = map[string]signedOutEntry{}
	}
	if len(o.signedOut) < maxSignedOutCache {
		o.signedOut[key] = signedOutEntry{at: &recorded, checked: o.now()}
	}
	delete(o.devices, key)
	o.mu.Unlock()
	return nil
}

// SignedOutAt 回傳裝置最近一次被登出的時間（沒有時為 nil），對已登記裝置快取 ConfigTTL（不快取未知裝置避免記憶體灌爆）。
// 以 Token 識別裝置的 App 拒絕在此時間之前簽發的 Token。
func (o *Ops) SignedOutAt(ctx context.Context, user, device string) (*time.Time, error) {
	if user == "" || device == "" {
		return nil, nil
	}
	key := user + "\x00" + device
	now := o.now()
	o.mu.Lock()
	e, ok := o.signedOut[key]
	o.mu.Unlock()
	if ok && now.Sub(e.checked) < ConfigTTL {
		return e.at, nil
	}
	var t sql.NullTime
	err := o.DB.QueryRowContext(ctx, "SELECT signed_out_at FROM ops_devices WHERE user_id = $1 AND device_id = $2", user, device).Scan(&t)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e = signedOutEntry{checked: now}
	if t.Valid {
		v := t.Time.UTC()
		e.at = &v
	}
	o.mu.Lock()
	if o.signedOut == nil {
		o.signedOut = map[string]signedOutEntry{}
	}
	if len(o.signedOut) >= maxSignedOutCache {
		for k, v := range o.signedOut {
			if now.Sub(v.checked) >= ConfigTTL {
				delete(o.signedOut, k)
			}
		}
	}
	if len(o.signedOut) < maxSignedOutCache {
		o.signedOut[key] = e
	}
	o.mu.Unlock()
	return e.at, nil
}

// UsageFields 是用戶頁的使用統計欄位（UserValues 的值）。
func UsageFields() []Field {
	return []Field{
		{Key: "last_active", Name: T("最後使用日期", "Last active"), Type: TypeDate},
		{Key: "active_days", Name: T("過去 30 日的使用日數", "Days active in the last 30 days"), Type: TypeNumber},
	}
}

// UserValues 把用戶的使用統計加入 v（last_active、active_days）。
func (o *Ops) UserValues(ctx context.Context, user string, v map[string]any) error {
	since := Date(o.now().AddDate(0, 0, -29))
	var last sql.NullTime
	var days int64
	if err := o.DB.QueryRowContext(ctx, `SELECT max(day), count(*) FILTER (WHERE day >= $2::text::date) FROM ops_daily_active WHERE user_id = $1`,
		user, since).Scan(&last, &days); err != nil {
		return err
	}
	v["last_active"], v["active_days"] = nil, days
	if last.Valid {
		v["last_active"] = last.Time.UTC().Format(time.DateOnly)
	}
	return nil
}

// ── 操作紀錄 ──────────────────────────────────────────────────────────────────

// ActivityResource 是用戶頁「操作紀錄」的隱藏資源；kinds 為操作的類型。
func ActivityResource(kinds []Option) Resource {
	return Resource{
		Key: "activity", Name: T("操作紀錄", "Activity"), Permission: PermUsersView, Hidden: true,
		List: ListView{
			Columns: []Field{
				{Key: "kind", Name: T("操作", "Activity"), Type: TypeEnum, Options: kinds, Width: "l"},
				{Key: "target", Name: T("對象", "Item"), Type: TypeRef},
				{Key: "at", Name: T("時間", "Time"), Type: TypeDatetime},
			},
			Filters: []Filter{
				{Key: "user", Name: TP("用戶", "User"), Type: FilterUser, Hidden: true},
				{Key: "kind", Type: FilterEnum, OptionsFrom: "kind"},
			},
		},
	}
}

// ActivitySection 是用戶頁的「操作紀錄」區塊。
func ActivitySection() Section {
	return Section{Type: SectionList, Key: "activity", Name: TP("操作紀錄", "Activity"), Resource: "activity",
		Filter: map[string]string{"user": "{ref}"}}
}

// Log 記錄用戶的一項操作（不記錄私人內容本身）；target 為操作的對象（可為 nil）。寫入失敗只記錄。
func (o *Ops) Log(ctx context.Context, user, kind string, target *RefValue) {
	if user == "" {
		return
	}
	ctx, cancel := background(ctx)
	defer cancel()
	var t any
	if target != nil {
		b, _ := json.Marshal(target)
		t = string(b)
	}
	if _, err := o.DB.ExecContext(ctx, "INSERT INTO ops_activity (user_id, at, kind, target) VALUES ($1, $2, $3, $4::text::jsonb)",
		user, o.now().UTC(), kind, t); err != nil {
		o.logger().WarnContext(ctx, "record activity failed", "kind", kind, "err", err)
	}
}

// DeleteUser 在同一交易內刪除用戶的每日活躍、登入裝置、操作紀錄與個人訊息，並清除記憶體快取。統計數字不受影響。
func (o *Ops) DeleteUser(ctx context.Context, user string) error {
	tx, err := o.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		"DELETE FROM ops_daily_active WHERE user_id = $1",
		"DELETE FROM ops_devices WHERE user_id = $1",
		"DELETE FROM ops_activity WHERE user_id = $1",
		"DELETE FROM ops_announcements WHERE is_personal AND (data->'users' ? $1 OR data->'users' ? ('local:' || $1))",
	} {
		if _, err := tx.ExecContext(ctx, q, user); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	prefix := user + "\x00"
	o.mu.Lock()
	for k := range o.devices {
		if strings.HasPrefix(k, prefix) {
			delete(o.devices, k)
		}
	}
	for k := range o.signedOut {
		if strings.HasPrefix(k, prefix) {
			delete(o.signedOut, k)
		}
	}
	o.mu.Unlock()
	o.tracker.mu.Lock()
	delete(o.tracker.seen, user)
	delete(o.tracker.writes, user)
	o.tracker.mu.Unlock()
	return nil
}

type activityCursor struct {
	At time.Time `json:"a"`
	ID int64     `json:"i"`
}

func (o *Ops) listActivity(w http.ResponseWriter, r *http.Request, a *Actor) error {
	ctx := r.Context()
	p := ParseList(r)
	ref := p.Get("user")
	if ref == "" {
		// 操作紀錄只限指定用戶查詢；未帶 user 時回傳空頁（避免外洩全站紀錄，同時維持契約測試探測相容）。
		WriteJSON(w, http.StatusOK, Page[Item]{Items: []Item{}})
		return nil
	}
	if o.ResolveUser == nil {
		return NotFound()
	}
	user, ok, err := o.ResolveUser(ctx, ref)
	if err != nil {
		return err
	}
	if !ok {
		WriteJSON(w, http.StatusOK, Page[Item]{Items: []Item{}})
		return nil
	}
	var after *activityCursor
	if p.Cursor != "" {
		after = &activityCursor{}
		if err := DecodeCursor(p.Cursor, after); err != nil {
			return err
		}
	}
	var afterAt *time.Time
	var afterID int64
	if after != nil {
		afterAt, afterID = &after.At, after.ID
	}
	rows, err := o.DB.QueryContext(ctx, `
		SELECT id, at, kind, COALESCE(target::text, '') FROM ops_activity
		WHERE user_id = $1::text AND ($2::text = '' OR kind = $2::text)
		  AND ($3::timestamptz IS NULL OR (at, id) < ($3::timestamptz, $4::bigint))
		ORDER BY at DESC, id DESC LIMIT $5`, user, p.Get("kind"), afterAt, afterID, p.Limit+1)
	if err != nil {
		return err
	}
	defer rows.Close()
	type entry struct {
		id int64
		at time.Time
	}
	items := []Item{}
	keys := []entry{}
	for rows.Next() {
		var id int64
		var at time.Time
		var kind, target string
		if err := rows.Scan(&id, &at, &kind, &target); err != nil {
			return err
		}
		v := map[string]any{"kind": kind, "target": nil, "at": at.UTC()}
		if target != "" {
			var rv RefValue
			if json.Unmarshal([]byte(target), &rv) == nil && rv.Resource != "" {
				allowed := false
				if o.Manifest != nil && a != nil {
					if res := o.Manifest.Resource(rv.Resource); res != nil && a.Has(res.Permission) {
						allowed = true
					}
				}
				if allowed {
					v["target"] = rv
				}
			}
		}
		items = append(items, Item{ID: strconv.FormatInt(id, 10), Values: v})
		keys = append(keys, entry{id, at})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	page := Page[Item]{Items: items}
	if len(items) > p.Limit {
		page.Items = items[:p.Limit]
		c := EncodeCursor(activityCursor{At: keys[p.Limit-1].at, ID: keys[p.Limit-1].id})
		page.Next = &c
	}
	WriteJSON(w, http.StatusOK, page)
	return nil
}

// ── 保留與統計 ────────────────────────────────────────────────────────────────

// Run 每小時統計已完結期間的活躍用戶數，並刪除超過保留期的每日活躍、操作紀錄與登入裝置；ctx 結束時停止。
func (o *Ops) Run(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if err := o.Maintain(ctx); err != nil && ctx.Err() == nil {
			o.logger().WarnContext(ctx, "ops maintenance failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Maintain 執行一次統計與清理（Run 每小時呼叫）。
func (o *Ops) Maintain(ctx context.Context) error {
	now := o.now()
	today := Date(now)
	for _, period := range []string{IntervalDay, IntervalWeek, IntervalMonth} {
		if _, err := o.DB.ExecContext(ctx, `
			INSERT INTO ops_active_counts (period, start, users)
			SELECT $1::text, date_trunc($1::text, day::timestamp)::date AS s, count(DISTINCT user_id) FROM ops_daily_active
			WHERE date_trunc($1::text, day::timestamp)::date < date_trunc($1::text, $2::text::date::timestamp)::date
			  AND date_trunc($1::text, day::timestamp)::date > COALESCE((SELECT max(start) FROM ops_active_counts WHERE period = $1::text), '1900-01-01'::date)
			GROUP BY 2 ON CONFLICT DO NOTHING`, period, today); err != nil {
			return err
		}
	}
	cutoff := now.Add(-Retention)
	if _, err := o.DB.ExecContext(ctx, "DELETE FROM ops_daily_active WHERE day < $1::text::date", Date(cutoff)); err != nil {
		return err
	}
	if _, err := o.DB.ExecContext(ctx, "DELETE FROM ops_activity WHERE at < $1", cutoff.UTC()); err != nil {
		return err
	}
	if _, err := o.DB.ExecContext(ctx, "DELETE FROM ops_devices WHERE last_seen < $1", cutoff.UTC()); err != nil {
		return err
	}
	if _, err := o.DB.ExecContext(ctx, "DELETE FROM ops_announcements WHERE ends_at IS NOT NULL AND ((is_personal AND ends_at < $1) OR ends_at < $2)",
		now.Add(-90*24*time.Hour).UTC(), cutoff.UTC()); err != nil {
		return err
	}
	o.mu.Lock()
	for k, d := range o.devices {
		if now.Sub(d.at) > time.Hour {
			delete(o.devices, k)
		}
	}
	for k, e := range o.signedOut {
		if now.Sub(e.checked) > time.Hour {
			delete(o.signedOut, k)
		}
	}
	o.mu.Unlock()
	return nil
}

// ── 數據分析 ──────────────────────────────────────────────────────────────────

// counts 執行「期間第一日、數目」的查詢。
func (o *Ops) counts(ctx context.Context, q string, args ...any) (map[string]int64, error) {
	rows, err := o.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var d time.Time
		var n int64
		if err := rows.Scan(&d, &n); err != nil {
			return nil, err
		}
		out[d.UTC().Format(time.DateOnly)] = n
	}
	return out, rows.Err()
}

// Series 回傳一個數字在每一期的值（active_users、new_users 或 Metrics 的 key）。
func (o *Ops) Series(ctx context.Context, p AnalyticsParams, key string) (map[string]int64, error) {
	from, to := Date(p.From), Date(p.To)
	switch key {
	case MetricActiveUsers:
		v, err := o.counts(ctx, `SELECT date_trunc($3::text, day::timestamp)::date, count(DISTINCT user_id) FROM ops_daily_active
			WHERE day >= $1::text::date AND day < $2::text::date GROUP BY 1`, from, to, p.Interval)
		if err != nil {
			return nil, err
		}
		// 超過保留期的期間以統計數字補上
		saved, err := o.counts(ctx, `SELECT start, users FROM ops_active_counts
			WHERE period = $3::text AND start >= date_trunc($3::text, $1::text::date::timestamp)::date AND start < $2::text::date`, from, to, p.Interval)
		if err != nil {
			return nil, err
		}
		for d, n := range saved {
			if _, ok := v[d]; !ok {
				v[d] = n
			}
		}
		return v, nil
	case MetricNewUsers:
		return o.counts(ctx, `SELECT (date_trunc($3::text, created_at AT TIME ZONE 'Asia/Hong_Kong'))::date, count(*) FROM (`+o.UsersSQL+`) u
			WHERE created_at >= $1 AND created_at < $2 GROUP BY 1`, p.From.UTC(), p.To.UTC(), p.Interval)
	}
	q, ok := o.Metrics[key]
	if !ok {
		return nil, BadRequest("unknown metric " + key)
	}
	return o.counts(ctx, `SELECT (date_trunc($3::text, at AT TIME ZONE 'Asia/Hong_Kong'))::date, count(*) FROM (`+q+`) m
		WHERE at >= $1 AND at < $2 GROUP BY 1`, p.From.UTC(), p.To.UTC(), p.Interval)
}

// Retention 回傳在每一期註冊的用戶之後每一期仍有使用的人數（interval 為 day 或 week，最多 12 期）。
func (o *Ops) Retention(ctx context.Context, p AnalyticsParams) (RetentionResponse, error) {
	out := RetentionResponse{Cohorts: []Cohort{}}
	if p.Interval != IntervalDay && p.Interval != IntervalWeek {
		return out, BadRequest("interval must be day or week")
	}
	rows, err := o.DB.QueryContext(ctx, `
		WITH u AS (
			SELECT id, (date_trunc($3::text, created_at AT TIME ZONE 'Asia/Hong_Kong'))::date AS c FROM (`+o.UsersSQL+`) x
			WHERE created_at >= $1 AND created_at < $2)
		SELECT c, NULL::date, count(*) FROM u GROUP BY c
		UNION ALL
		SELECT u.c, date_trunc($3::text, a.day::timestamp)::date AS b, count(DISTINCT u.id) FROM u
		JOIN ops_daily_active a ON a.user_id = u.id AND a.day >= u.c
		GROUP BY u.c, b`, p.From.UTC(), p.To.UTC(), p.Interval)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	size := map[string]int64{}
	active := map[[2]string]int64{}
	for rows.Next() {
		var c time.Time
		var b sql.NullTime
		var n int64
		if err := rows.Scan(&c, &b, &n); err != nil {
			return out, err
		}
		cd := c.UTC().Format(time.DateOnly)
		if !b.Valid {
			size[cd] = n
		} else {
			active[[2]string{cd, b.Time.UTC().Format(time.DateOnly)}] = n
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	now := o.now()
	for _, b := range p.Buckets() {
		cd := Date(b)
		n, ok := size[cd]
		if !ok || n == 0 {
			continue
		}
		c := Cohort{Date: cd, Size: n, Retained: []int64{n}}
		for k, t := 1, NextBucket(b, p.Interval); k < RetentionPeriods && !t.After(now); k, t = k+1, NextBucket(t, p.Interval) {
			c.Retained = append(c.Retained, active[[2]string{cd, Date(t)}])
		}
		out.Cohorts = append(out.Cohorts, c)
	}
	return out, nil
}

// Breakdown 回傳期間內使用過的用戶按平台或版本的分佈（最多 20 項，人數最多的在前；沒有附上的為空字串）。
func (o *Ops) Breakdown(ctx context.Context, p AnalyticsParams) (BreakdownResponse, error) {
	out := BreakdownResponse{Items: []BreakdownItem{}}
	col := ""
	switch p.Dimension {
	case DimensionPlatform:
		col = "platform"
	case DimensionAppVersion:
		col = "version"
	default:
		return out, BadRequest("dimension must be platform or app_version")
	}
	rows, err := o.DB.QueryContext(ctx, `SELECT `+col+`, count(DISTINCT user_id) AS n FROM ops_daily_active
		WHERE day >= $1::text::date AND day < $2::text::date GROUP BY 1 ORDER BY n DESC, 1 LIMIT 20`, Date(p.From), Date(p.To))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var it BreakdownItem
		if err := rows.Scan(&it.Value, &it.Users); err != nil {
			return out, err
		}
		out.Items = append(out.Items, it)
	}
	return out, rows.Err()
}

func (o *Ops) analytics(w http.ResponseWriter, r *http.Request, a *Actor) error {
	ctx := r.Context()
	p, err := ParseAnalytics(r)
	if err != nil {
		return err
	}
	switch r.PathValue("kind") {
	case "series":
		out := SeriesResponse{Series: map[string][]Point{}}
		for _, k := range p.Keys {
			if o.Manifest != nil {
				m := o.Manifest.Metric(k)
				if m == nil {
					return BadRequest("unknown metric " + k)
				}
				if perm := m.MetricPermission(); !a.Has(perm) {
					return PermissionRequired(perm)
				}
			}
			v, err := o.Series(ctx, p, k)
			if err != nil {
				return err
			}
			out.Series[k] = p.Fill(v)
		}
		WriteJSON(w, http.StatusOK, out)
	case "retention":
		out, err := o.Retention(ctx, p)
		if err != nil {
			return err
		}
		WriteJSON(w, http.StatusOK, out)
	case "breakdown":
		out, err := o.Breakdown(ctx, p)
		if err != nil {
			return err
		}
		WriteJSON(w, http.StatusOK, out)
	default:
		return NotFound()
	}
	return nil
}

// ── 公告與遠端控制 ────────────────────────────────────────────────────────────

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// loadControl 獨立讀取遠端控制設定（ops_settings），與公告解耦；短暫失敗時保留上一份有效設定（Last-Known-Good）防止安全閘門 Fail-Open。
func (o *Ops) loadControl(ctx context.Context, force bool) (*opsControlCache, error) {
	for {
		now := o.now()
		o.mu.Lock()
		prev := o.ctrl
		if !force && prev != nil && now.Sub(prev.at) < ConfigTTL {
			o.mu.Unlock()
			return prev, nil
		}
		if wait := o.ctrlFetch; wait != nil {
			o.mu.Unlock()
			select {
			case <-wait:
				o.mu.Lock()
				cached := o.ctrl
				o.mu.Unlock()
				if !force && cached != nil {
					return cached, nil
				}
				continue
			case <-ctx.Done():
				if !force && prev != nil {
					return prev, nil
				}
				return nil, ctx.Err()
			}
		}
		gen := o.ctrlGen
		done := make(chan struct{})
		o.ctrlFetch = done
		o.mu.Unlock()

		fctx, cancel := background(ctx)
		c, err := o.queryControl(fctx, o.now())
		cancel()

		o.mu.Lock()
		fresh := o.ctrlGen == gen
		if err == nil && fresh {
			o.ctrl = c
		} else if prev == nil {
			prev = o.ctrl
		}
		o.ctrlFetch = nil
		close(done)
		o.mu.Unlock()

		if err != nil {
			if !force && prev != nil {
				o.logger().WarnContext(ctx, "load remote control failed; keeping last-known-good settings", "err", err)
				return prev, nil
			}
			return nil, err
		}
		if !fresh {
			continue
		}
		return c, nil
	}
}

func (o *Ops) queryControl(ctx context.Context, now time.Time) (*opsControlCache, error) {
	c := &opsControlCache{versions: map[string]int{}, at: now}
	rows, err := o.DB.QueryContext(ctx, "SELECT key, data::text, version FROM ops_settings")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key, data string
		var v int
		if err := rows.Scan(&key, &data, &v); err != nil {
			return nil, err
		}
		c.versions[key] = v
		switch key {
		case SettingFeatures:
			err = json.Unmarshal([]byte(data), &c.control.Features)
		case SettingVersions:
			err = json.Unmarshal([]byte(data), &c.control.Versions)
		case SettingMaintenance:
			err = json.Unmarshal([]byte(data), &c.control.Maintenance)
		}
		if err != nil {
			return nil, err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return c, nil
}

// loadAnns 獨立讀取全站有效公告（不含個人訊息），使用原生 ends_at 欄位避免 JSON 字串轉型崩潰。
func (o *Ops) loadAnns(ctx context.Context) ([]Announcement, error) {
	for {
		now := o.now()
		o.mu.Lock()
		prev := o.anns
		if prev != nil && now.Sub(prev.at) < ConfigTTL {
			o.mu.Unlock()
			return prev.list, nil
		}
		if wait := o.annsFetch; wait != nil {
			o.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				if prev != nil {
					return prev.list, nil
				}
				return nil, ctx.Err()
			}
		}
		done := make(chan struct{})
		o.annsFetch = done
		o.mu.Unlock()

		fctx, cancel := background(ctx)
		stored, err := o.announcements(fctx, true)
		cancel()

		var list []Announcement
		if err == nil {
			list = make([]Announcement, 0, len(stored))
			for _, x := range stored {
				list = append(list, x.Announcement)
			}
		}
		o.mu.Lock()
		if err == nil {
			o.anns = &opsAnnsCache{list: list, at: o.now()}
		} else if prev == nil {
			prev = o.anns
		}
		o.annsFetch = nil
		close(done)
		o.mu.Unlock()

		if err != nil {
			if prev != nil {
				o.logger().WarnContext(ctx, "load announcements failed; keeping cached announcements", "err", err)
				return prev.list, nil
			}
			return nil, err
		}
		return list, nil
	}
}

func (o *Ops) invalidateAnns() {
	o.mu.Lock()
	o.anns = nil
	o.mu.Unlock()
}

func (o *Ops) invalidateControl() {
	o.mu.Lock()
	o.ctrlGen++
	o.ctrl = nil
	o.mu.Unlock()
}

// Public 回傳行動 App 讀取的公開設定；ref 為已登入用戶在 Console 的 ref（未登入時為空字串，只看到給所有用戶的公告）。
func (o *Ops) Public(ctx context.Context, c Client, ref string) (RemoteConfig, error) {
	ctrl, err := o.loadControl(ctx, false)
	if err != nil {
		return RemoteConfig{}, err
	}
	anns, err := o.loadAnns(ctx)
	if err != nil {
		return RemoteConfig{}, err
	}
	if ref != "" {
		personal, err := o.personalAnnouncements(ctx, ref)
		if err != nil {
			return RemoteConfig{}, err
		}
		if len(personal) > 0 {
			merged := make([]Announcement, 0, len(personal)+len(anns))
			merged = append(merged, personal...)
			merged = append(merged, anns...)
			slices.SortStableFunc(merged, func(a, b Announcement) int { return b.CreatedAt.Compare(a.CreatedAt) })
			anns = merged
		}
	}
	return ctrl.control.Public(anns, c, ref, o.Features, o.now()), nil
}

// Gate 回傳要求是否被維護模式或版本要求擋下（僅依賴 ops_settings 並保留 Last-Known-Good，不受公告異常影響）。
func (o *Ops) Gate(ctx context.Context, c Client) Gate {
	ctrl, err := o.loadControl(ctx, false)
	if err != nil {
		o.logger().WarnContext(ctx, "load remote config failed", "err", err)
		return Gate{}
	}
	return ctrl.control.Public(nil, c, "", o.Features, o.now()).Check(c)
}

// FeatureOn 回傳功能是否開啟（僅依賴 ops_settings 並保留 Last-Known-Good）。
func (o *Ops) FeatureOn(ctx context.Context, key string) bool {
	ctrl, err := o.loadControl(ctx, false)
	if err != nil {
		o.logger().WarnContext(ctx, "load remote config failed", "err", err)
		return true
	}
	return ctrl.control.FeatureOn(key)
}

type storedAnnouncement struct {
	Announcement
	version int
}

// announcements 讀取公告（新的在前）；open 時只讀取未結束的全站公告（不含個人訊息）。
func (o *Ops) announcements(ctx context.Context, open bool) ([]storedAnnouncement, error) {
	var rows *sql.Rows
	var err error
	if open {
		rows, err = o.DB.QueryContext(ctx, `SELECT data::text, version FROM ops_announcements
			WHERE NOT is_personal AND (ends_at IS NULL OR ends_at > $1)
			ORDER BY created_at DESC, id DESC LIMIT $2`, o.now().UTC(), maxAnnouncements)
	} else {
		rows, err = o.DB.QueryContext(ctx, `SELECT data::text, version FROM ops_announcements
			ORDER BY is_personal ASC, created_at DESC, id DESC LIMIT $1`, maxAnnouncements)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []storedAnnouncement{}
	for rows.Next() {
		var data string
		var x storedAnnouncement
		if err := rows.Scan(&data, &x.version); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(data), &x.Announcement); err != nil {
			o.logger().WarnContext(ctx, "skip malformed announcement row", "err", err)
			continue
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (o *Ops) personalAnnouncements(ctx context.Context, ref string) ([]Announcement, error) {
	rows, err := o.DB.QueryContext(ctx, `SELECT data::text FROM ops_announcements
		WHERE is_personal AND (ends_at IS NULL OR ends_at > $1) AND data->'users' ? $2
		ORDER BY created_at DESC, id DESC LIMIT 20`, o.now().UTC(), ref)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Announcement
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var a Announcement
		if err := json.Unmarshal([]byte(data), &a); err == nil {
			out = append(out, a)
		}
	}
	return out, rows.Err()
}

func (o *Ops) announcement(ctx context.Context, id string) (*storedAnnouncement, error) {
	var data string
	var x storedAnnouncement
	err := o.DB.QueryRowContext(ctx, "SELECT data::text, version FROM ops_announcements WHERE id = $1", id).Scan(&data, &x.version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, NotFound()
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(data), &x.Announcement); err != nil {
		return nil, err
	}
	return &x, nil
}

// AddAnnouncement 保存新的公告（例如 ParseMessage 的應用程式內訊息），回傳 ID。
func (o *Ops) AddAnnouncement(ctx context.Context, a Announcement, by *Actor) (string, error) {
	a.ID = newID()
	if by != nil {
		a.CreatedBy = ActorValue{Sub: by.Sub, Name: by.Name}
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = o.now().UTC()
	}
	if a.StartsAt != nil && !validCalendarYear(a.StartsAt.UTC().Year()) {
		return "", BadRequest("invalid starts_at")
	}
	if a.EndsAt != nil && !validCalendarYear(a.EndsAt.UTC().Year()) {
		return "", BadRequest("invalid ends_at")
	}
	isPersonal := len(a.Users) > 0
	b, _ := json.Marshal(a)
	if _, err := o.DB.ExecContext(ctx, `INSERT INTO ops_announcements (id, data, version, created_at, starts_at, ends_at, is_personal)
		VALUES ($1, $2::text::jsonb, 1, $3, $4, $5, $6)`,
		a.ID, string(b), a.CreatedAt.UTC(), a.StartsAt, a.EndsAt, isPersonal); err != nil {
		return "", err
	}
	if !isPersonal {
		o.invalidateAnns()
	}
	return a.ID, nil
}

func (o *Ops) announcementDetail(x *storedAnnouncement) *DetailResponse {
	return &DetailResponse{ID: x.ID, Version: strconv.Itoa(x.version), Title: x.Title.ZH, Values: AnnouncementValues(x.Announcement, o.now())}
}

func (o *Ops) listAnnouncements(w http.ResponseWriter, r *http.Request, _ *Actor) error {
	p := ParseList(r)
	list, err := o.announcements(r.Context(), false)
	if err != nil {
		return err
	}
	now := o.now()
	status := p.Get("status")
	items := []Item{}
	for i := range list {
		x := &list[i]
		if status != "" && x.Status(now) != status {
			continue
		}
		items = append(items, Item{ID: x.ID, Version: strconv.Itoa(x.version), Values: AnnouncementValues(x.Announcement, now)})
	}
	offset := 0
	if p.Cursor != "" {
		if err := DecodeCursor(p.Cursor, &offset); err != nil || offset < 0 {
			return BadRequest("invalid cursor")
		}
	}
	page := Page[Item]{Items: []Item{}}
	if offset < len(items) {
		end := min(offset+p.Limit, len(items))
		page.Items = items[offset:end]
		if end < len(items) {
			c := EncodeCursor(end)
			page.Next = &c
		}
	}
	WriteJSON(w, http.StatusOK, page)
	return nil
}

func (o *Ops) getAnnouncement(w http.ResponseWriter, r *http.Request, _ *Actor) error {
	x, err := o.announcement(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	WriteJSON(w, http.StatusOK, o.announcementDetail(x))
	return nil
}

func (o *Ops) createAnnouncement(w http.ResponseWriter, r *http.Request, a *Actor) error {
	if r.PathValue("action") != "create" {
		return NotFound()
	}
	in, err := DecodeAction(r)
	if err != nil {
		return err
	}
	ann, err := ParseAnnouncement(in, nil, o.now().UTC())
	if err != nil {
		return err
	}
	id, err := o.AddAnnouncement(r.Context(), ann, a)
	if err != nil {
		return err
	}
	x, err := o.announcement(r.Context(), id)
	if err != nil {
		return err
	}
	WriteJSON(w, http.StatusOK, ActionResult{Item: o.announcementDetail(x), Message: TP("公告已新增。", "The announcement has been added.")})
	return nil
}

func (o *Ops) announcementAction(w http.ResponseWriter, r *http.Request, _ *Actor) error {
	ctx := r.Context()
	in, err := DecodeAction(r)
	if err != nil {
		return err
	}
	x, err := o.announcement(ctx, r.PathValue("id"))
	if err != nil {
		return err
	}
	if in.IfVersion != strconv.Itoa(x.version) {
		return VersionMismatch()
	}
	now := o.now().UTC()
	var msg *Text
	switch r.PathValue("action") {
	case "edit":
		ann, err := ParseAnnouncement(in, &x.Announcement, now)
		if err != nil {
			return err
		}
		x.Announcement = ann
		msg = TP("公告已更新。", "The announcement has been updated.")
	case "end":
		if x.Status(now) == AnnouncementEnded {
			return Conflict(T("公告已經結束。", "The announcement has already ended."))
		}
		x.EndsAt, x.UpdatedAt = &now, now
		msg = TP("公告已結束。", "The announcement has ended.")
	case "delete":
		res, err := o.DB.ExecContext(ctx, "DELETE FROM ops_announcements WHERE id = $1 AND version = $2", x.ID, x.version)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return VersionMismatch()
		}
		o.invalidateAnns()
		WriteJSON(w, http.StatusOK, ActionResult{Deleted: true, Message: TP("公告已刪除。", "The announcement has been deleted.")})
		return nil
	default:
		return NotFound()
	}
	b, _ := json.Marshal(x.Announcement)
	res, err := o.DB.ExecContext(ctx, `UPDATE ops_announcements
		SET data = $2::text::jsonb, starts_at = $3, ends_at = $4, is_personal = $5, version = version + 1
		WHERE id = $1 AND version = $6`,
		x.ID, string(b), x.StartsAt, x.EndsAt, len(x.Users) > 0, x.version)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return VersionMismatch()
	}
	o.invalidateAnns()
	x.version++
	WriteJSON(w, http.StatusOK, ActionResult{Item: o.announcementDetail(x), Message: msg})
	return nil
}

func (o *Ops) settingResponse(c *opsControlCache, key string) SettingsResponse {
	v, _ := c.control.SettingValues(key, o.Features)
	return SettingsResponse{Values: v, Version: strconv.Itoa(c.versions[key])}
}

func (o *Ops) getSetting(key string) HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, _ *Actor) error {
		c, err := o.loadControl(r.Context(), true)
		if err != nil {
			return err
		}
		WriteJSON(w, http.StatusOK, o.settingResponse(c, key))
		return nil
	}
}

func (o *Ops) putSetting(key string) HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, _ *Actor) error {
		ctx := r.Context()
		var in SettingsRequest
		if err := DecodeJSON(r, &in); err != nil {
			return err
		}
		c, err := o.loadControl(ctx, true)
		if err != nil {
			return err
		}
		cur := c.versions[key]
		next := c.control
		if _, err := next.ApplySetting(key, in.Values, o.Features); err != nil {
			return err
		}
		if in.IfVersion != strconv.Itoa(cur) {
			return VersionMismatch()
		}
		var data any
		switch key {
		case SettingFeatures:
			data = next.Features
		case SettingVersions:
			data = next.Versions
		case SettingMaintenance:
			data = next.Maintenance
		}
		b, _ := json.Marshal(data)
		res, err := o.DB.ExecContext(ctx, `
			INSERT INTO ops_settings (key, data, version) VALUES ($1, $2::text::jsonb, 1)
			ON CONFLICT (key) DO UPDATE SET data = EXCLUDED.data, version = ops_settings.version + 1 WHERE ops_settings.version = $3`,
			key, string(b), cur)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return VersionMismatch()
		}
		o.invalidateControl()
		c, err = o.loadControl(ctx, true)
		if err != nil {
			return err
		}
		WriteJSON(w, http.StatusOK, o.settingResponse(c, key))
		return nil
	}
}

// OpsPermissions 是數據分析、公告與遠端控制的標準權限（group 為權限的分組）。
func OpsPermissions(group *Text) []Permission {
	return []Permission{
		{Key: PermAnalyticsView, Name: T("查看數據分析", "View analytics"), Group: group},
		{Key: PermAnnouncementsManage, Name: T("管理公告與應用程式內訊息", "Manage announcements and in-app messages"), Group: group},
		{Key: PermControlManage, Name: T("管理功能開關、版本要求與維護模式", "Manage features, version requirements and maintenance mode"), Group: group,
			Description: TP("開啟維護模式需要重新驗證身分。", "Turning on maintenance mode requires verifying your identity again.")},
	}
}

// Register 登記 Ops 的 Admin API：數據分析、操作紀錄、公告，以及功能開關、版本要求與維護模式的設定。
func (o *Ops) Register(s *Server) {
	s.Handle("GET /admin/v1/analytics/{kind}", PermAnalyticsView, o.analytics)
	s.Handle("GET /admin/v1/resources/activity", PermUsersView, o.listActivity)
	s.Handle("GET /admin/v1/resources/announcements", PermAnnouncementsManage, o.listAnnouncements)
	s.Handle("GET /admin/v1/resources/announcements/{id}", PermAnnouncementsManage, o.getAnnouncement)
	s.Handle("POST /admin/v1/resources/announcements/actions/{action}", PermAnnouncementsManage, o.createAnnouncement)
	s.Handle("POST /admin/v1/resources/announcements/{id}/actions/{action}", PermAnnouncementsManage, o.announcementAction)
	keys := []string{SettingVersions, SettingMaintenance}
	if len(o.Features) > 0 {
		keys = slices.Insert(keys, 0, SettingFeatures)
	}
	for _, key := range keys {
		s.Handle("GET /admin/v1/settings/"+key, PermControlManage, o.getSetting(key))
		s.Handle("PUT /admin/v1/settings/"+key, PermControlManage, o.putSetting(key))
	}
}
