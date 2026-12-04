package adminkit

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	keyRe    = regexp.MustCompile(`^[a-z][a-z0-9_.]{0,63}$`)
	appKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
)

// 上限（PLAN.md §4.5）：避免一份 Manifest 拖慢 Console。
const (
	maxPermissions = 100
	maxResources   = 50
	maxFields      = 30
	maxActions     = 20
	maxOptions     = 100
	maxSections    = 20
	maxInputs      = 20
	maxListSummary = 8
	maxItems       = 50 // 限制、角色、設定、摘要
	maxNameLen     = 100
	maxLongTextLen = 1000
)

// ValidKey 回傳 key 是否符合 [a-z][a-z0-9_.]{0,63}。
func ValidKey(k string) bool { return keyRe.MatchString(k) }

// ValidAppKey 回傳 App key 是否符合 [a-z][a-z0-9_]{0,31}。
func ValidAppKey(k string) bool { return appKeyRe.MatchString(k) }

// Validate 檢查 Manifest 的內容是否符合契約；回傳所有問題（沒有問題時為空）。
// Console 以此拒絕無效的 Manifest；App 應在自己的測試中呼叫，確保部署前就發現問題。
func (m *Manifest) Validate() []string {
	v := &validator{}
	v.manifest(m)
	return v.problems
}

type validator struct {
	problems []string
}

func (v *validator) add(path, format string, args ...any) {
	v.problems = append(v.problems, path+": "+fmt.Sprintf(format, args...))
}

func hasForbiddenRunes(s string, singleLine bool) bool {
	for _, r := range s {
		if singleLine && (r == '\n' || r == '\r') {
			return true
		}
		if isInvisibleOrControl(r) {
			return true
		}
	}
	return false
}

func (v *validator) text(path string, t Text, max int) {
	singleLine := max <= maxNameLen
	for lang, s := range map[string]string{"zh-HK": t.ZH, "en": t.EN} {
		if hasForbiddenRunes(s, singleLine) {
			v.add(path, "%s contains control or formatting characters", lang)
			continue
		}
		switch n := utf8.RuneCountInString(strings.TrimSpace(s)); {
		case n == 0:
			v.add(path, "%s is required", lang)
		case n > max:
			v.add(path, "%s must be at most %d characters", lang, max)
		}
	}
}

func (v *validator) optText(path string, t *Text, max int) {
	if t != nil {
		v.text(path, *t, max)
	}
}

func (v *validator) key(path, k string) {
	if !ValidKey(k) {
		v.add(path, "key %q must match [a-z][a-z0-9_.]{0,63}", k)
	}
}

func (v *validator) unique(path string, keys []string) {
	seen := map[string]bool{}
	for _, k := range keys {
		if seen[k] {
			v.add(path, "duplicate key %q", k)
		}
		seen[k] = true
	}
}

func (v *validator) count(path string, n, max int) {
	if n > max {
		v.add(path, "at most %d items", max)
	}
}

func (v *validator) manifest(m *Manifest) {
	if m.Contract != Contract {
		v.add("contract", "must be %d", Contract)
	}
	if !ValidAppKey(m.App.Key) {
		v.add("app.key", "must match [a-z][a-z0-9_]{0,31}")
	}
	v.text("app.name", m.App.Name, maxNameLen)
	if m.App.Icon != "" {
		if !validHTTPSURL(m.App.Icon) {
			v.add("app.icon", "must be an https URL")
		}
	}

	perms := map[string]bool{}
	v.count("permissions", len(m.Permissions), maxPermissions)
	keys := make([]string, 0, len(m.Permissions))
	for i, p := range m.Permissions {
		path := fmt.Sprintf("permissions[%d]", i)
		v.key(path, p.Key)
		v.text(path+".name", p.Name, maxNameLen)
		v.optText(path+".description", p.Description, maxLongTextLen)
		v.optText(path+".group", p.Group, maxNameLen)
		perms[p.Key] = true
		keys = append(keys, p.Key)
	}
	v.unique("permissions", keys)
	for _, req := range []string{PermUsersView, PermRestrictionsManage} {
		if !perms[req] {
			v.add("permissions", "standard permission %q is required", req)
		}
	}
	if len(m.Roles) > 0 && !perms[PermRolesManage] {
		v.add("permissions", "standard permission %q is required when roles are declared", PermRolesManage)
	}
	for _, nonPriv := range []string{PermUsersView, PermAnalyticsView} {
		if p := m.Permission(nonPriv); p != nil && p.Private {
			v.add("permissions", "%q cannot be private", nonPriv)
		}
	}
	perm := func(path, k string) {
		switch {
		case k == "":
			v.add(path, "permission is required")
		case !perms[k]:
			v.add(path, "unknown permission %q", k)
		}
	}

	// 資源：先收集 key，供 list 區塊與摘要連結檢查
	resources := map[string]*Resource{}
	keys = keys[:0]
	v.count("resources", len(m.Resources), maxResources)
	for i := range m.Resources {
		resources[m.Resources[i].Key] = &m.Resources[i]
		keys = append(keys, m.Resources[i].Key)
	}
	v.unique("resources", keys)
	for i := range m.Resources {
		v.resource(fmt.Sprintf("resources[%d]", i), &m.Resources[i], m, resources, perm)
	}

	// 用戶頁
	v.fields("user.list_columns", m.User.ListColumns, true)
	v.fields("user.fields", m.User.Fields, false)
	v.sections("user.sections", m.User.Sections, m, resources, perm, nil)
	userFields := fieldKeys(m.User.Fields)
	for _, s := range m.User.Sections {
		if s.Type == SectionFields {
			userFields = append(userFields, fieldKeys(s.Fields)...)
		}
	}
	v.actions("user.actions", m.User.Actions, perm, userFields, map[string]bool{ScopeItem: true, ScopeBulk: true, ScopeBoth: true})

	// 限制、角色
	keys = keys[:0]
	v.count("restrictions", len(m.Restrictions), maxItems)
	for i, r := range m.Restrictions {
		path := fmt.Sprintf("restrictions[%d]", i)
		v.key(path, r.Key)
		v.text(path+".name", r.Name, maxNameLen)
		v.optText(path+".description", r.Description, maxLongTextLen)
		keys = append(keys, r.Key)
	}
	v.unique("restrictions", keys)
	if !m.HasRestriction(RestrictionApp) {
		v.add("restrictions", "standard restriction %q is required", RestrictionApp)
	}
	keys = keys[:0]
	v.count("roles", len(m.Roles), maxItems)
	for i, r := range m.Roles {
		path := fmt.Sprintf("roles[%d]", i)
		v.key(path, r.Key)
		v.text(path+".name", r.Name, maxNameLen)
		v.optText(path+".description", r.Description, maxLongTextLen)
		keys = append(keys, r.Key)
	}
	v.unique("roles", keys)

	// 設定
	keys = keys[:0]
	v.count("settings", len(m.Settings), maxItems)
	for i, s := range m.Settings {
		path := fmt.Sprintf("settings[%d]", i)
		v.key(path, s.Key)
		v.text(path+".name", s.Name, maxNameLen)
		v.optText(path+".description", s.Description, maxLongTextLen)
		perm(path+".permission", s.Permission)
		if len(s.Fields) == 0 {
			v.add(path+".fields", "at least one field is required")
		}
		v.inputs(path+".fields", s.Fields, true, nil)
		keys = append(keys, s.Key)
	}
	v.unique("settings", keys)

	// 摘要
	keys = keys[:0]
	v.count("summary", len(m.Summary), maxItems)
	for i, s := range m.Summary {
		path := fmt.Sprintf("summary[%d]", i)
		v.key(path, s.Key)
		v.text(path+".name", s.Name, maxNameLen)
		perm(path+".permission", s.Permission)
		if m.IsPrivate(s.Permission) {
			v.add(path+".permission", "summary items cannot use private permissions")
		}
		if s.Tone != "" && !slices.Contains(Tones, s.Tone) {
			v.add(path+".tone", "unknown tone %q", s.Tone)
		}
		if s.Link != nil {
			r := resources[s.Link.Resource]
			if r == nil {
				v.add(path+".link.resource", "unknown resource %q", s.Link.Resource)
			} else {
				for k := range s.Link.Filters {
					if r.Filter(k) == nil {
						v.add(path+".link.filters", "resource %q has no filter %q", r.Key, k)
					}
				}
			}
		}
		keys = append(keys, s.Key)
	}
	v.unique("summary", keys)

	// 數據分析
	if a := m.Analytics; a != nil {
		if !perms[PermAnalyticsView] {
			v.add("permissions", "standard permission %q is required when analytics is declared", PermAnalyticsView)
		}
		if !a.Active && len(a.Metrics) == 0 {
			v.add("analytics", "declare active or at least one metric")
		}
		keys = keys[:0]
		v.count("analytics.metrics", len(a.Metrics), maxItems)
		for i, x := range a.Metrics {
			path := fmt.Sprintf("analytics.metrics[%d]", i)
			v.key(path, x.Key)
			if x.Key == MetricActiveUsers || x.Key == MetricNewUsers {
				v.add(path, "key %q is reserved", x.Key)
			}
			v.text(path+".name", x.Name, maxNameLen)
			v.optText(path+".description", x.Description, maxLongTextLen)
			v.optText(path+".group", x.Group, maxNameLen)
			if x.Permission != "" {
				perm(path+".permission", x.Permission)
			}
			if x.Chart != "" && x.Chart != "line" && x.Chart != "bar" {
				v.add(path+".chart", "must be line or bar")
			}
			keys = append(keys, x.Key)
		}
		v.unique("analytics.metrics", keys)
	}
}

func fieldKeys(fs []Field) []string {
	out := make([]string, 0, len(fs))
	for _, f := range fs {
		out = append(out, f.Key)
	}
	return out
}

func (v *validator) resource(path string, r *Resource, m *Manifest, resources map[string]*Resource, perm func(string, string)) {
	v.key(path, r.Key)
	v.text(path+".name", r.Name, maxNameLen)
	perm(path+".permission", r.Permission)
	if r.Nav != nil {
		v.optText(path+".nav.group", r.Nav.Group, maxNameLen)
		v.optText(path+".nav.tab", r.Nav.Tab, maxNameLen)
		if p := r.Nav.Parent; p != "" {
			switch {
			case r.Hidden:
				v.add(path+".nav.parent", "hidden resources cannot have nav.parent")
			case p == r.Key:
				v.add(path+".nav.parent", "cannot reference itself")
			case resources[p] == nil:
				v.add(path+".nav.parent", "unknown resource %q", p)
			case resources[p].Hidden:
				v.add(path+".nav.parent", "parent resource %q cannot be hidden", p)
			case resources[p].Nav != nil && resources[p].Nav.Parent != "":
				v.add(path+".nav.parent", "parent resource %q cannot itself have a parent", p)
			}
		}
	}
	v.fields(path+".list.columns", r.List.Columns, true)
	if len(r.List.Summary) > 0 {
		v.count(path+".list.summary", len(r.List.Summary), maxListSummary)
		v.fields(path+".list.summary", r.List.Summary, false)
	}
	if r.TitleField != "" && r.Column(r.TitleField) == nil && !r.detailHasField(r.TitleField) {
		v.add(path+".title_field", "unknown field %q", r.TitleField)
	}
	keys := []string{}
	for i, f := range r.List.Filters {
		fp := fmt.Sprintf("%s.list.filters[%d]", path, i)
		v.key(fp, f.Key)
		if f.Key == "q" || f.Key == "cursor" || f.Key == "limit" || f.Key == "sort" {
			v.add(fp, "key %q is reserved", f.Key)
		}
		if !slices.Contains(FilterTypes, f.Type) {
			v.add(fp+".type", "unknown filter type %q", f.Type)
		}
		switch {
		case f.OptionsFrom != "":
			c := r.Column(f.OptionsFrom)
			if c == nil || c.Type != TypeEnum {
				v.add(fp+".options_from", "must be an enum column")
			}
			if f.Type != FilterEnum {
				v.add(fp+".options_from", "only for enum filters")
			}
		case f.Type == FilterEnum:
			v.options(fp+".options", f.Options)
		}
		if f.Name == nil && f.OptionsFrom == "" {
			v.add(fp+".name", "name is required")
		}
		v.optText(fp+".name", f.Name, maxNameLen)
		keys = append(keys, f.Key)
	}
	v.unique(path+".list.filters", keys)
	keys = keys[:0]
	for i, s := range r.List.Sorts {
		sp := fmt.Sprintf("%s.list.sorts[%d]", path, i)
		v.key(sp, s.Key)
		v.text(sp+".name", s.Name, maxNameLen)
		keys = append(keys, s.Key)
	}
	v.unique(path+".list.sorts", keys)
	for k := range r.List.Defaults {
		if r.Filter(k) == nil {
			v.add(path+".list.defaults", "unknown filter %q", k)
		}
	}
	fieldsForWhen := fieldKeys(r.List.Columns)
	if r.Detail != nil {
		if len(r.Detail.Sections) == 0 {
			v.add(path+".detail.sections", "at least one section is required")
		}
		v.sections(path+".detail.sections", r.Detail.Sections, m, resources, perm, r)
		for _, s := range r.Detail.Sections {
			switch s.Type {
			case SectionFields:
				fieldsForWhen = append(fieldsForWhen, fieldKeys(s.Fields)...)
			case SectionText:
				fieldsForWhen = append(fieldsForWhen, s.Field)
			}
		}
	}
	v.actions(path+".actions", r.Actions, perm, fieldsForWhen, map[string]bool{ScopeItem: true, ScopeBulk: true, ScopeBoth: true, ScopeCollection: true})
	for i, a := range r.Actions {
		sc := a.ScopeOrDefault()
		if (sc == ScopeItem || sc == ScopeBoth) && r.Detail == nil {
			v.add(fmt.Sprintf("%s.actions[%d].scope", path, i), "item actions need a detail page")
		}
		if sc == ScopeCollection && len(a.When) > 0 {
			v.add(fmt.Sprintf("%s.actions[%d].when", path, i), "collection actions cannot have when")
		}
	}
	if r.List.ReorderAction != "" {
		rp := path + ".list.reorder_action"
		act := r.Action(r.List.ReorderAction)
		switch {
		case act == nil:
			v.add(rp, "unknown action %q", r.List.ReorderAction)
		case act.ScopeOrDefault() != ScopeCollection:
			v.add(rp, "action %q must have scope %q", act.Key, ScopeCollection)
		case act.StepUp:
			v.add(rp, "action %q cannot require step_up", act.Key)
		case act.ReasonOrDefault() != ReasonNone:
			v.add(rp, "action %q cannot require a reason", act.Key)
		case act.Confirm != nil:
			v.add(rp, "action %q cannot require confirmation", act.Key)
		case len(act.Form) != 1 || act.Form[0].Key != "ids" || act.Form[0].Type != InputTags || !act.Form[0].Required:
			v.add(rp, "action %q must have a single required tags input named \"ids\"", act.Key)
		}
	}
}

func (r *Resource) detailHasField(k string) bool {
	if r.Detail == nil {
		return false
	}
	for _, s := range r.Detail.Sections {
		for _, f := range s.Fields {
			if f.Key == k {
				return true
			}
		}
	}
	return false
}

func (v *validator) options(path string, opts []Option) {
	if len(opts) == 0 {
		v.add(path, "at least one option is required")
	}
	v.count(path, len(opts), maxOptions)
	vals := make([]string, 0, len(opts))
	for i, o := range opts {
		op := fmt.Sprintf("%s[%d]", path, i)
		if o.Value == "" || utf8.RuneCountInString(o.Value) > 64 || hasForbiddenRunes(o.Value, true) {
			v.add(op+".value", "must be 1–64 characters")
		}
		v.text(op+".name", o.Name, maxNameLen)
		if o.Tone != "" && !slices.Contains(Tones, o.Tone) {
			v.add(op+".tone", "unknown tone %q", o.Tone)
		}
		vals = append(vals, o.Value)
	}
	v.unique(path, vals)
}

func (v *validator) fields(path string, fs []Field, required bool) {
	if required && len(fs) == 0 {
		v.add(path, "at least one field is required")
	}
	v.count(path, len(fs), maxFields)
	keys := make([]string, 0, len(fs))
	for i, f := range fs {
		fp := fmt.Sprintf("%s[%d]", path, i)
		v.key(fp, f.Key)
		v.text(fp+".name", f.Name, maxNameLen)
		if !slices.Contains(FieldTypes, f.Type) {
			v.add(fp+".type", "unknown field type %q", f.Type)
		}
		if f.Type == TypeEnum {
			v.options(fp+".options", f.Options)
		} else if len(f.Options) > 0 {
			v.add(fp+".options", "only for enum fields")
		}
		if f.Width != "" && !slices.Contains([]string{"s", "m", "l"}, f.Width) {
			v.add(fp+".width", "must be s, m or l")
		}
		v.optText(fp+".unit", f.Unit, 20)
		keys = append(keys, f.Key)
	}
	v.unique(path, keys)
}

func (v *validator) sections(path string, ss []Section, m *Manifest, resources map[string]*Resource, perm func(string, string), self *Resource) {
	v.count(path, len(ss), maxSections)
	keys := make([]string, 0, len(ss))
	for i, s := range ss {
		sp := fmt.Sprintf("%s[%d]", path, i)
		v.key(sp, s.Key)
		v.optText(sp+".name", s.Name, maxNameLen)
		if s.Permission != "" {
			perm(sp+".permission", s.Permission)
		}
		switch s.Type {
		case SectionFields:
			v.fields(sp+".fields", s.Fields, true)
		case SectionText:
			if s.Field == "" {
				v.add(sp+".field", "field is required")
			}
		case SectionTable:
			v.fields(sp+".columns", s.Columns, true)
		case SectionList:
			r := resources[s.Resource]
			if r == nil {
				v.add(sp+".resource", "unknown resource %q", s.Resource)
				break
			}
			if self != nil && r.Key == self.Key {
				v.add(sp+".resource", "cannot embed the resource itself")
			}
			if (m.IsPrivate(s.Permission) || m.IsPrivate(r.Permission)) && s.Permission != r.Permission {
				v.add(sp+".permission", "list section permission %q must match private resource permission %q", s.Permission, r.Permission)
			}
			for k, val := range s.Filter {
				if r.Filter(k) == nil {
					v.add(sp+".filter", "resource %q has no filter %q", r.Key, k)
				}
				if strings.Contains(val, "{") && val != "{id}" && val != "{ref}" {
					v.add(sp+".filter", "value %q: only {id} and {ref} can be substituted", val)
				}
			}
		case SectionTimeline:
		default:
			v.add(sp+".type", "unknown section type %q", s.Type)
		}
		if s.Type != SectionFields && len(s.Fields) > 0 {
			v.add(sp+".fields", "only for fields sections")
		}
		if s.Type != SectionTable && len(s.Columns) > 0 {
			v.add(sp+".columns", "only for table sections")
		}
		if s.Type != SectionTable && (len(s.Actions) > 0 || s.RowKey != "") {
			v.add(sp+".actions", "only for table sections")
		}
		if len(s.Actions) > 0 {
			// 列操作的 when 與 default_from 以該列的值判斷：列可以有不在 columns 內的值，不檢查欄位名稱
			v.actions(sp+".actions", s.Actions, perm, nil, map[string]bool{ScopeRow: true, ScopeSection: true})
			for j, a := range s.Actions {
				if a.ScopeOrDefault() == ScopeRow && s.RowKey == "" {
					v.add(fmt.Sprintf("%s.actions[%d]", sp, j), "row actions need row_key")
				}
				if a.ScopeOrDefault() == ScopeSection && len(a.When) > 0 {
					v.add(fmt.Sprintf("%s.actions[%d].when", sp, j), "section actions cannot have when")
				}
			}
		}
		if s.Name == nil && s.Type != SectionFields {
			v.add(sp+".name", "name is required")
		}
		keys = append(keys, s.Key)
	}
	v.unique(path, keys)
}

func (v *validator) actions(path string, as []Action, perm func(string, string), fieldKeys []string, onlyScopes map[string]bool) {
	v.count(path, len(as), maxActions)
	keys := make([]string, 0, len(as))
	for i, a := range as {
		ap := fmt.Sprintf("%s[%d]", path, i)
		v.key(ap, a.Key)
		v.text(ap+".name", a.Name, maxNameLen)
		perm(ap+".permission", a.Permission)
		if !onlyScopes[a.ScopeOrDefault()] {
			allowed := make([]string, 0, len(onlyScopes))
			for _, sc := range []string{ScopeItem, ScopeBulk, ScopeBoth, ScopeCollection, ScopeRow, ScopeSection} {
				if onlyScopes[sc] {
					allowed = append(allowed, sc)
				}
			}
			v.add(ap+".scope", "must be one of %s", strings.Join(allowed, ", "))
		}
		if a.Tone != "" && !slices.Contains([]string{ToneDefault, TonePrimary, ToneDanger}, a.Tone) {
			v.add(ap+".tone", "must be default, primary or danger")
		}
		if a.Tone == ToneDanger && a.Confirm == nil {
			v.add(ap+".confirm", "danger actions need a confirmation message")
		}
		v.optText(ap+".confirm", a.Confirm, maxLongTextLen)
		if !slices.Contains([]string{ReasonNone, ReasonOptional, ReasonRequired}, a.ReasonOrDefault()) {
			v.add(ap+".reason", "must be none, optional or required")
		}
		for k := range a.When {
			if fieldKeys != nil && !slices.Contains(fieldKeys, k) {
				v.add(ap+".when", "unknown field %q", k)
			}
		}
		v.inputs(ap+".form", a.Form, false, fieldKeys)
		keys = append(keys, a.Key)
	}
	v.unique(path, keys)
}

func (v *validator) inputs(path string, in []Input, settings bool, fieldKeys []string) {
	v.count(path, len(in), maxInputs)
	keys := make([]string, 0, len(in))
	for i, f := range in {
		ip := fmt.Sprintf("%s[%d]", path, i)
		v.key(ip, f.Key)
		v.text(ip+".name", f.Name, maxNameLen)
		v.optText(ip+".help", f.Help, maxLongTextLen)
		if !slices.Contains(InputTypes, f.Type) {
			v.add(ip+".type", "unknown input type %q", f.Type)
		}
		switch {
		case f.OptionsFrom != "":
			if f.Type != InputEnum && f.Type != InputNumberMap {
				v.add(ip+".options_from", "only for enum and number_map inputs")
			}
			if settings {
				v.add(ip+".options_from", "not for settings")
			}
			if len(f.Options) > 0 {
				v.add(ip+".options", "use either options or options_from")
			}
		case f.Type == InputEnum || f.Type == InputNumberMap:
			v.options(ip+".options", f.Options)
		}
		if f.Type == InputUser && settings {
			v.add(ip+".type", "user inputs are not for settings")
		}
		if f.Secret && (!settings || f.Type != InputText) {
			v.add(ip+".secret", "only for text fields in settings")
		}
		if f.DefaultFrom != "" && (settings || (fieldKeys != nil && !slices.Contains(fieldKeys, f.DefaultFrom))) {
			v.add(ip+".default_from", "unknown field %q", f.DefaultFrom)
		}
		if f.MaxLength < 0 || f.MaxLength > 100000 {
			v.add(ip+".max_length", "must be 0–100000")
		}
		if f.Min != nil && f.Max != nil && *f.Min > *f.Max {
			v.add(ip+".min", "must not be greater than max")
		}
		keys = append(keys, f.Key)
	}
	v.unique(path, keys)
}
