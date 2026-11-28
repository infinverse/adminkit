package adminkit

import (
	"net/http"
	"strings"
	"sync"
	"time"
)

// 數據分析（PLAN.md §19.3）：日期一律為香港時間，週由星期一開始；from、to 含當日，最長 2 年。

const (
	IntervalDay   = "day"
	IntervalWeek  = "week"
	IntervalMonth = "month"

	DimensionPlatform   = "platform"
	DimensionAppVersion = "app_version"

	// MaxAnalyticsDays 是一次查詢的最長期間。
	MaxAnalyticsDays = 731
	// RetentionPeriods 是留存表最多的期數（retained[0] 為加入的那一期）。
	RetentionPeriods = 12
)

// AnalyticsParams 是數據分析的參數。From 為第一日 00:00、To 為最後一日翌日 00:00（香港時間）。
type AnalyticsParams struct {
	Keys      []string
	From, To  time.Time
	Interval  string
	Dimension string
}

// ParseAnalytics 讀取 keys、from、to、interval、dimension；from、to 必填（YYYY-MM-DD）。
func ParseAnalytics(r *http.Request) (AnalyticsParams, error) {
	q := r.URL.Query()
	p := AnalyticsParams{Interval: q.Get("interval"), Dimension: q.Get("dimension")}
	if p.Interval == "" {
		p.Interval = IntervalDay
	}
	switch p.Interval {
	case IntervalDay, IntervalWeek, IntervalMonth:
	default:
		return p, BadRequest("interval must be day, week or month")
	}
	from, err1 := time.ParseInLocation(time.DateOnly, q.Get("from"), HongKong)
	to, err2 := time.ParseInLocation(time.DateOnly, q.Get("to"), HongKong)
	if err1 != nil || err2 != nil || !validCalendarYear(from.Year()) || !validCalendarYear(to.Year()) {
		return p, BadRequest("from and to must be dates (YYYY-MM-DD)")
	}
	if to.Before(from) {
		return p, BadRequest("to must not be before from")
	}
	if to.Sub(from) > (MaxAnalyticsDays-1)*24*time.Hour {
		return p, BadRequest("the period must be at most 2 years")
	}
	p.From, p.To = from, to.AddDate(0, 0, 1)
	for _, k := range strings.Split(q.Get("keys"), ",") {
		if k = strings.TrimSpace(k); k != "" {
			p.Keys = append(p.Keys, k)
		}
	}
	return p, nil
}

// BucketStart 回傳 t 所在期間的第一日（香港時間 00:00）。
func BucketStart(t time.Time, interval string) time.Time {
	t = t.In(HongKong)
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, HongKong)
	switch interval {
	case IntervalWeek:
		wd := (int(d.Weekday()) + 6) % 7 // 星期一為 0
		return d.AddDate(0, 0, -wd)
	case IntervalMonth:
		return time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, HongKong)
	}
	return d
}

// NextBucket 回傳下一期的第一日。
func NextBucket(t time.Time, interval string) time.Time {
	switch interval {
	case IntervalWeek:
		return t.AddDate(0, 0, 7)
	case IntervalMonth:
		return t.AddDate(0, 1, 0)
	}
	return t.AddDate(0, 0, 1)
}

// Buckets 回傳期間內每一期的第一日（第一期可能早於 From，例如 from 是星期三的週）。
func (p AnalyticsParams) Buckets() []time.Time {
	var out []time.Time
	for t := BucketStart(p.From, p.Interval); t.Before(p.To); t = NextBucket(t, p.Interval) {
		out = append(out, t)
	}
	return out
}

// Point 是數列的一點。
type Point struct {
	Date  string `json:"date"`
	Value int64  `json:"value"`
}

// SeriesResponse 是 GET /analytics/series 的回應。
type SeriesResponse struct {
	Series map[string][]Point `json:"series"`
}

// Fill 把「期間第一日 → 數值」轉為完整的數列（沒有資料的期間為 0）。
func (p AnalyticsParams) Fill(values map[string]int64) []Point {
	bs := p.Buckets()
	out := make([]Point, 0, len(bs))
	for _, b := range bs {
		d := Date(b)
		out = append(out, Point{Date: d, Value: values[d]})
	}
	return out
}

// Cohort 是留存表的一列：在 Date 那一期首次活躍（或註冊）的 Size 位用戶，之後每一期仍活躍的人數。
type Cohort struct {
	Date     string  `json:"date"`
	Size     int64   `json:"size"`
	Retained []int64 `json:"retained"`
}

// RetentionResponse 是 GET /analytics/retention 的回應。
type RetentionResponse struct {
	Cohorts []Cohort `json:"cohorts"`
}

// BreakdownItem 是分佈的一項。
type BreakdownItem struct {
	Value string `json:"value"`
	Users int64  `json:"users"`
}

// BreakdownResponse 是 GET /analytics/breakdown 的回應。
type BreakdownResponse struct {
	Items []BreakdownItem `json:"items"`
}

const (
	maxTrackedActiveUsers = 100000
	maxDailyUserUpdates   = 3
)

// ActiveTracker 記住今日已記錄過活躍的用戶，令每人每日只寫入一次資料庫（PLAN.md §19.5）。
type ActiveTracker struct {
	mu     sync.Mutex
	day    string
	seen   map[string]string // 用戶 → 已記錄的「平台/版本」
	writes map[string]uint8
}

// First 回傳此用戶今日（香港時間）以此平台與版本是否第一次出現；換日時清空，並限制單日重複變更次數與記憶體上限。
func (t *ActiveTracker) First(user string, c Client, now time.Time) bool {
	day := Date(now)
	key := c.Platform + "/" + c.Version
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.day != day || t.seen == nil {
		t.day, t.seen, t.writes = day, map[string]string{}, map[string]uint8{}
	}
	if prev, ok := t.seen[user]; ok {
		if prev == key || t.writes[user] >= maxDailyUserUpdates {
			return false
		}
	} else if len(t.seen) >= maxTrackedActiveUsers {
		return false
	}
	t.seen[user] = key
	t.writes[user]++
	return true
}
