// Package jiratest provides a stateful in-memory fake of the JIRA Cloud REST
// API for tests and the dev server. Exported state is guarded by the Fake's
// mutex: change it from tests with Mutate (or Lock/Unlock).
package jiratest

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const TimeLayout = "2006-01-02T15:04:05.000-0700"

type FakeBoard struct {
	ID         int
	Name, Type string
	FilterID   int // board configuration filter id; 0 means none
}

type FakeIssue struct {
	ID                              string // defaults to a number derived from Key
	Key, Summary, IssueType, Status string
	StatusCategory                  string // category key: "new", "indeterminate" or "done"
	Assignee, Priority, Size        string
	ParentKey, ProjectKey           string
	Labels                          []string
	Updated                         time.Time
	Created                         time.Time
	History                         []FakeStatusChange
	Description                     json.RawMessage // ADF; nil renders as null
	Rank                            int             // ORDER BY rank
	Comments                        []FakeComment
	Links                           []FakeLink
	RenderedHTML                    string // returned verbatim as renderedFields.description; crude ADF render when empty
}

// FakeStatusChange is one status transition in an issue's changelog.
type FakeStatusChange struct {
	At       time.Time
	From, To string
}

// FakeComment is a comment; HTML is the rendered body, returned unsanitized.
type FakeComment struct {
	Author  string
	Created time.Time
	HTML    string
	Body    json.RawMessage // ADF body; nil omits the body so clients fall back to HTML
}

// FakeLink is an issue link. Direction is "outward" or "inward"; Key is the other issue.
type FakeLink struct {
	Type, Direction, Key string
}

type FakeIssueType struct {
	ID, Name string
	Subtask  bool
}

// FakeSizeField is the size custom field. Kind is "select", "text" or "number".
type FakeSizeField struct {
	ID, Name, Kind string
}

// FakeField is an additional field returned by GET /rest/api/3/field.
type FakeField struct {
	ID, Name   string
	SchemaType string // e.g. "string", "option", "number"
}

// RecordedRequest is one request the fake received.
type RecordedRequest struct {
	Method, Path, Query string
	Auth                string // raw Authorization header
	Body                []byte
}

type Fake struct {
	mu sync.Mutex

	Boards        []FakeBoard
	BoardProjects map[int][]string
	// FailBoards, when > 0, makes GET /rest/agile/1.0/board answer with that status.
	FailBoards  int
	Issues      map[string]*FakeIssue
	SizeField   FakeSizeField
	ExtraFields []FakeField
	Sizes       []string
	Priorities  []string
	IssueTypes  []FakeIssueType
	// CreateGate, when non-nil, blocks POST /rest/api/3/issue until it is closed or receives.
	CreateGate chan struct{}
	// NoEpicGate and EpicsGate, when non-nil, block no-epic and epics searches
	// until closed or the request context ends.
	NoEpicGate chan struct{}
	EpicsGate  chan struct{}
	// DoneGate, when non-nil, blocks finished-children searches the same way.
	DoneGate chan struct{}
	// TimingsGate, when non-nil, blocks changelog requests the same way.
	TimingsGate chan struct{}
	// FilterGate, when non-nil, blocks board configuration requests the same way.
	FilterGate chan struct{}
	// FailFilterJQL makes every "filter = N" no-epic search answer 400, as if the filter were not visible.
	FailFilterJQL bool
	MetaPageSize  int // page size for createmeta endpoints (default 2)
	// BulkPageSize caps the status changes per bulkfetch page (0 = unlimited).
	BulkPageSize int
	// BulkEpochMillis makes bulkfetch return "created" as epoch milliseconds.
	BulkEpochMillis bool
	// ChangelogPageSize caps values per per-issue changelog page (0 = request's maxResults).
	ChangelogPageSize int
	// FailJQL makes searches whose JQL contains a key fail with that HTTP status.
	FailJQL map[string]int
	// UpdateGate, when non-nil, blocks issue update requests the same way.
	UpdateGate chan struct{}
	// FailUpdate makes PUT /rest/api/3/issue/{key} for a key fail with that HTTP status.
	FailUpdate map[string]int
	// FailGet makes GET /rest/api/3/issue/{key} for a key fail with that HTTP status.
	FailGet map[string]int

	requests   []RecordedRequest
	failAll    int
	failNext   int
	failNextSt int
	failNextRA int
	failBulk   int
	mux        *http.ServeMux
}

// New returns an empty fake with the default field, sizes, priorities and issue types.
func New() *Fake {
	f := &Fake{
		BoardProjects: map[int][]string{},
		Issues:        map[string]*FakeIssue{},
		SizeField:     FakeSizeField{ID: "customfield_10050", Name: "T-Shirt Size", Kind: "select"},
		Sizes:         []string{"XS", "S", "M", "L", "XL"},
		Priorities:    []string{"Highest", "High", "Medium", "Low", "Lowest"},
		IssueTypes: []FakeIssueType{
			{"10000", "Epic", false},
			{"10001", "Story", false},
			{"10002", "Task", false},
			{"10003", "Bug", false},
			{"10004", "Subtask", true},
		},
		MetaPageSize: 2,
		mux:          http.NewServeMux(),
	}
	f.routes()
	return f
}

// NewServer returns an empty fake served by an httptest server closed on test cleanup.
func NewServer(t testing.TB) (*Fake, *httptest.Server) {
	f := New()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *Fake) Lock()   { f.mu.Lock() }
func (f *Fake) Unlock() { f.mu.Unlock() }

// Mutate runs fn with the state lock held.
func (f *Fake) Mutate(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

// Requests returns a copy of every request received so far.
func (f *Fake) Requests() []RecordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]RecordedRequest(nil), f.requests...)
}

// ResetRequests clears the request log.
func (f *Fake) ResetRequests() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = nil
}

// FailAll makes every request return the given status (e.g. 401). 0 clears it.
func (f *Fake) FailAll(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failAll = status
}

// FailNext makes the next n requests return status, with a Retry-After header
// of retryAfterSecs when it is > 0. Requests after that succeed.
func (f *Fake) FailNext(n, status, retryAfterSecs int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failNext, f.failNextSt, f.failNextRA = n, status, retryAfterSecs
}

// FailBulkChangelog makes POST /rest/api/3/changelog/bulkfetch reply with
// status while it is non-zero. 0 clears it.
func (f *Fake) FailBulkChangelog(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failBulk = status
}

// issueID returns the issue's numeric id, derived from its key when unset.
func issueID(i *FakeIssue) string {
	if i.ID != "" {
		return i.ID
	}
	if _, num, ok := strings.Cut(i.Key, "-"); ok {
		if n, err := strconv.Atoi(num); err == nil {
			return strconv.Itoa(10000 + n)
		}
	}
	return i.Key
}

// ServeHTTP records the request, applies failure modes and auth, then routes it.
func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))

	f.mu.Lock()
	f.requests = append(f.requests, RecordedRequest{
		Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery,
		Auth: r.Header.Get("Authorization"), Body: body,
	})
	status, retryAfter := 0, 0
	switch {
	case f.failAll != 0:
		status = f.failAll
	case f.failNext > 0:
		f.failNext--
		status, retryAfter = f.failNextSt, f.failNextRA
	}
	f.mu.Unlock()

	if status != 0 {
		if retryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		}
		writeJSON(w, status, map[string]any{"errorMessages": []string{"injected failure"}})
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/_dev/") {
		if _, _, ok := r.BasicAuth(); !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"errorMessages": []string{"basic auth required"}})
			return
		}
	}
	f.mux.ServeHTTP(w, r)
}

// routes registers the read endpoints. Handlers take f.mu themselves.
func (f *Fake) routes() {
	f.mux.HandleFunc("GET /rest/api/3/myself", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"accountId": "fake-account", "displayName": "Fake User"})
	})
	f.mux.HandleFunc("GET /rest/agile/1.0/board", f.handleBoards)
	f.mux.HandleFunc("GET /rest/agile/1.0/board/{id}/project", f.handleBoardProjects)
	f.mux.HandleFunc("GET /rest/agile/1.0/board/{id}/configuration", f.handleBoardConfiguration)
	f.mux.HandleFunc("GET /rest/api/3/issue/{key}", f.handleIssue)
	f.mux.HandleFunc("POST /rest/api/3/issue", f.handleCreate)
	f.mux.HandleFunc("PUT /rest/api/3/issue/{key}", f.handleUpdate)
	f.mux.HandleFunc("GET /rest/api/3/field", f.handleFields)
	f.mux.HandleFunc("POST /rest/api/3/search/jql", f.handleSearch)
	f.mux.HandleFunc("GET /rest/api/3/issue/createmeta/{project}/issuetypes", f.handleIssueTypes)
	f.mux.HandleFunc("GET /rest/api/3/issue/createmeta/{project}/issuetypes/{id}", f.handleIssueTypeFields)
	f.mux.HandleFunc("POST /rest/api/3/changelog/bulkfetch", f.handleBulkChangelog)
	f.mux.HandleFunc("GET /rest/api/3/issue/{key}/changelog", f.handleChangelog)
	f.mux.HandleFunc("POST /_dev/touch/{key}", f.handleTouch)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func intParam(r *http.Request, name string, def int) int {
	if n, err := strconv.Atoi(r.URL.Query().Get(name)); err == nil && n >= 0 {
		return n
	}
	return def
}

// window returns the [lo,hi) slice bounds for a startAt/maxResults page of total items.
func window(startAt, size, total int) (int, int) {
	lo := min(startAt, total)
	return lo, min(lo+size, total)
}

func (f *Fake) handleBoards(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FailBoards > 0 {
		writeJSON(w, f.FailBoards, map[string]any{"errorMessages": []string{"forced failure"}})
		return
	}
	startAt, max := intParam(r, "startAt", 0), intParam(r, "maxResults", 50)
	lo, hi := window(startAt, max, len(f.Boards))
	vals := []map[string]any{}
	for _, b := range f.Boards[lo:hi] {
		vals = append(vals, map[string]any{"id": b.ID, "name": b.Name, "type": b.Type})
	}
	writeJSON(w, 200, map[string]any{"values": vals, "startAt": startAt, "maxResults": max, "isLast": hi >= len(f.Boards)})
}

func (f *Fake) handleBoardProjects(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	f.mu.Lock()
	defer f.mu.Unlock()
	keys, ok := f.BoardProjects[id]
	if err != nil || !ok {
		writeJSON(w, 404, map[string]any{"errorMessages": []string{"board not found"}})
		return
	}
	vals := []map[string]any{}
	for _, k := range keys {
		vals = append(vals, map[string]any{"key": k, "name": k + " project"})
	}
	writeJSON(w, 200, map[string]any{"values": vals, "startAt": 0, "maxResults": 50, "isLast": true})
}

func (f *Fake) handleBoardConfiguration(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	gate := f.FilterGate
	f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
	}
	id, err := strconv.Atoi(r.PathValue("id"))
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.BoardProjects[id]; err != nil || !ok {
		writeJSON(w, 404, map[string]any{"errorMessages": []string{"board not found"}})
		return
	}
	resp := map[string]any{"id": id}
	for _, b := range f.Boards {
		if b.ID == id {
			resp["type"] = b.Type
			if b.FilterID != 0 {
				resp["filter"] = map[string]any{"id": strconv.Itoa(b.FilterID), "self": ""}
			}
		}
	}
	writeJSON(w, 200, resp)
}

func schemaFor(kind string) map[string]any {
	switch kind {
	case "select", "option":
		return map[string]any{"type": "option", "custom": "com.atlassian.jira.plugin.system.customfieldtypes:select"}
	case "number":
		return map[string]any{"type": "number", "custom": "com.atlassian.jira.plugin.system.customfieldtypes:float"}
	default:
		return map[string]any{"type": "string", "custom": "com.atlassian.jira.plugin.system.customfieldtypes:textfield"}
	}
}

func (f *Fake) handleFields(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []map[string]any{
		{"id": "summary", "name": "Summary", "custom": false, "schema": map[string]any{"type": "string"}},
		{"id": f.SizeField.ID, "name": f.SizeField.Name, "custom": true, "schema": schemaFor(f.SizeField.Kind)},
	}
	for _, x := range f.ExtraFields {
		out = append(out, map[string]any{"id": x.ID, "name": x.Name, "custom": strings.HasPrefix(x.ID, "customfield_"), "schema": schemaFor(x.SchemaType)})
	}
	writeJSON(w, 200, out)
}

var (
	epicsJQL    = regexp.MustCompile(`^project in \(([^)]*)\) AND issuetype = Epic AND statusCategory != Done ORDER BY rank$`)
	noEpicJQL   = regexp.MustCompile(`^(?:project in \(([^)]*)\)|filter = (\d+)) AND parent is EMPTY AND issuetype != Epic AND issuetype not in subTaskIssueTypes\(\) AND statusCategory != Done ORDER BY created DESC$`)
	childrenJQL = regexp.MustCompile(`^parent in \(([^)]*)\) AND issuetype not in subTaskIssueTypes\(\)(?: AND statusCategory (!=|=) Done)? ORDER BY rank$`)
)

func keySet(csv string) map[string]bool {
	set := map[string]bool{}
	for _, k := range strings.Split(csv, ",") {
		set[strings.TrimSpace(k)] = true
	}
	return set
}

type matchResult int

const (
	matchNone      matchResult = iota // unsupported JQL
	matchOK                           // supported JQL
	matchBadFilter                    // filter = N names no known board filter
)

// matchJQL returns the issues matching one of the supported JQL shapes, ordered by rank.
// The caller must hold f.mu.
func (f *Fake) matchJQL(jql string) ([]*FakeIssue, matchResult) {
	var keep func(*FakeIssue) bool
	if m := epicsJQL.FindStringSubmatch(jql); m != nil {
		projects := keySet(m[1])
		keep = func(i *FakeIssue) bool {
			return projects[i.ProjectKey] && i.IssueType == "Epic" && i.StatusCategory != "done"
		}
	} else if m := childrenJQL.FindStringSubmatch(jql); m != nil {
		parents := keySet(m[1])
		subtasks := map[string]bool{}
		for _, t := range f.IssueTypes {
			if t.Subtask {
				subtasks[t.Name] = true
			}
		}
		op := m[2]
		keep = func(i *FakeIssue) bool {
			if !parents[i.ParentKey] || subtasks[i.IssueType] {
				return false
			}
			return op == "" || (op == "=") == (i.StatusCategory == "done")
		}
	} else if m := noEpicJQL.FindStringSubmatch(jql); m != nil {
		projects := keySet(m[1])
		if m[2] != "" {
			filterID, _ := strconv.Atoi(m[2])
			if filterID == 0 {
				return nil, matchBadFilter
			}
			found := false
			for _, b := range f.Boards {
				if b.FilterID == filterID {
					projects, found = keySet(strings.Join(f.BoardProjects[b.ID], ",")), true
					break
				}
			}
			if !found {
				return nil, matchBadFilter
			}
		}
		keep = func(i *FakeIssue) bool {
			return projects[i.ProjectKey] && i.ParentKey == "" && i.IssueType != "Epic" && !f.isSubtask(i.IssueType) && i.StatusCategory != "done"
		}
		var out []*FakeIssue
		for _, i := range f.Issues {
			if keep(i) {
				out = append(out, i)
			}
		}
		sort.Slice(out, func(a, b int) bool {
			if !out[a].Created.Equal(out[b].Created) {
				return out[a].Created.After(out[b].Created)
			}
			return out[a].Key > out[b].Key
		})
		return out, matchOK
	} else {
		return nil, matchNone
	}
	var out []*FakeIssue
	for _, i := range f.Issues {
		if keep(i) {
			out = append(out, i)
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Rank != out[b].Rank {
			return out[a].Rank < out[b].Rank
		}
		return out[a].Key < out[b].Key
	})
	return out, matchOK
}

func (f *Fake) handleSearch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		JQL           string   `json:"jql"`
		Fields        []string `json:"fields"`
		MaxResults    int      `json:"maxResults"`
		NextPageToken string   `json:"nextPageToken"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]any{"errorMessages": []string{"bad body"}})
		return
	}
	f.mu.Lock()
	var gate chan struct{}
	if epicsJQL.MatchString(req.JQL) {
		gate = f.EpicsGate
	} else if m := childrenJQL.FindStringSubmatch(req.JQL); m != nil && m[2] == "=" {
		gate = f.DoneGate
	} else if m := noEpicJQL.FindStringSubmatch(req.JQL); m != nil {
		gate = f.NoEpicGate
		if m[2] != "" && f.FailFilterJQL {
			f.mu.Unlock()
			writeJSON(w, 400, map[string]any{"errorMessages": []string{"filter does not exist or you do not have permission"}})
			return
		}
	}
	f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for sub, status := range f.FailJQL {
		if strings.Contains(req.JQL, sub) {
			writeJSON(w, status, map[string]any{"errorMessages": []string{"forced failure"}})
			return
		}
	}
	matched, res := f.matchJQL(req.JQL)
	switch res {
	case matchNone:
		writeJSON(w, 400, map[string]any{"errorMessages": []string{"unsupported JQL: " + req.JQL}})
		return
	case matchBadFilter:
		writeJSON(w, 400, map[string]any{"errorMessages": []string{"filter does not exist or you do not have permission"}})
		return
	}
	size := req.MaxResults
	if size <= 0 || size > 100 {
		size = 100
	}
	offset, _ := strconv.Atoi(req.NextPageToken)
	lo, hi := window(offset, size, len(matched))
	want := map[string]bool{}
	for _, n := range req.Fields {
		want[n] = true
	}
	issues := []map[string]any{}
	for _, i := range matched[lo:hi] {
		issues = append(issues, map[string]any{"key": i.Key, "id": issueID(i), "fields": f.fieldsJSON(i, want)})
	}
	resp := map[string]any{"issues": issues, "isLast": hi >= len(matched)}
	if hi < len(matched) {
		resp["nextPageToken"] = strconv.Itoa(hi)
	}
	writeJSON(w, 200, resp)
}

var categoryNames = map[string]string{"new": "To Do", "indeterminate": "In Progress", "done": "Done"}

// fieldsJSON renders an issue's fields in Cloud shape, limited to want (all if empty).
// The caller must hold f.mu.
func (f *Fake) fieldsJSON(i *FakeIssue, want map[string]bool) map[string]any {
	named := func(n string) any {
		if n == "" {
			return nil
		}
		return map[string]any{"name": n}
	}
	var assignee, parent, size, desc any
	if i.Assignee != "" {
		assignee = map[string]any{"displayName": i.Assignee}
	}
	if i.ParentKey != "" {
		parent = map[string]any{"key": i.ParentKey}
	}
	if i.Size != "" {
		switch f.SizeField.Kind {
		case "select":
			size = map[string]any{"value": i.Size}
		case "number":
			if n, err := strconv.ParseFloat(i.Size, 64); err == nil {
				size = n
			}
		default:
			size = i.Size
		}
	}
	if len(i.Description) > 0 {
		desc = i.Description
	}
	labels := i.Labels
	if labels == nil {
		labels = []string{}
	}
	subtask := false
	for _, t := range f.IssueTypes {
		if t.Name == i.IssueType {
			subtask = t.Subtask
		}
	}
	all := map[string]any{
		"summary":   i.Summary,
		"issuetype": map[string]any{"name": i.IssueType, "subtask": subtask},
		"status": map[string]any{"name": i.Status, "statusCategory": map[string]any{
			"key": i.StatusCategory, "name": categoryNames[i.StatusCategory],
		}},
		"assignee":     assignee,
		"priority":     named(i.Priority),
		"parent":       parent,
		"project":      map[string]any{"key": i.ProjectKey},
		"updated":      i.Updated.Format(TimeLayout),
		"created":      i.Created.Format(TimeLayout),
		"issuelinks":   f.linksJSON(i),
		"description":  desc,
		"labels":       labels,
		f.SizeField.ID: size,
	}
	if len(want) == 0 {
		return all
	}
	out := map[string]any{}
	for k, v := range all {
		if want[k] {
			out[k] = v
		}
	}
	return out
}

// linksJSON renders an issue's links with the linked issue's summary and
// status. The caller must hold f.mu.
func (f *Fake) linksJSON(i *FakeIssue) []map[string]any {
	links := []map[string]any{}
	for _, l := range i.Links {
		fields := map[string]any{"summary": ""}
		if o, ok := f.Issues[l.Key]; ok {
			fields = map[string]any{"summary": o.Summary, "status": map[string]any{
				"name":           o.Status,
				"statusCategory": map[string]any{"key": o.StatusCategory, "name": categoryNames[o.StatusCategory]},
			}}
		}
		links = append(links, map[string]any{
			"type":                map[string]any{"name": l.Type, "inward": "is " + l.Type + " by", "outward": l.Type},
			l.Direction + "Issue": map[string]any{"key": l.Key, "fields": fields},
		})
	}
	return links
}

// waitTimingsGate blocks while TimingsGate is set; it reports false when the
// request context ended first.
func (f *Fake) waitTimingsGate(r *http.Request) bool {
	f.mu.Lock()
	gate := f.TimingsGate
	f.mu.Unlock()
	if gate == nil {
		return true
	}
	select {
	case <-gate:
		return true
	case <-r.Context().Done():
		return false
	}
}

func (f *Fake) handleBulkChangelog(w http.ResponseWriter, r *http.Request) {
	if !f.waitTimingsGate(r) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failBulk != 0 {
		writeJSON(w, f.failBulk, map[string]any{"errorMessages": []string{"bulk changelog unavailable"}})
		return
	}
	var req struct {
		IDs           []string `json:"issueIdsOrKeys"`
		FieldIDs      []string `json:"fieldIds"`
		NextPageToken string   `json:"nextPageToken"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]any{"errorMessages": []string{"bad body"}})
		return
	}
	type pair struct {
		issue *FakeIssue
		ch    FakeStatusChange
	}
	var pairs []pair
	for _, id := range req.IDs {
		for _, i := range f.Issues {
			if i.Key == id || issueID(i) == id {
				for _, ch := range i.History {
					pairs = append(pairs, pair{i, ch})
				}
			}
		}
	}
	sort.SliceStable(pairs, func(a, b int) bool { return pairs[a].issue.Key < pairs[b].issue.Key })
	lo, _ := strconv.Atoi(req.NextPageToken)
	hi := len(pairs)
	if f.BulkPageSize > 0 {
		hi = min(lo+f.BulkPageSize, len(pairs))
	}
	lo = min(lo, hi)
	logs, idx := []map[string]any{}, map[string]int{}
	for _, p := range pairs[lo:hi] {
		var created any = p.ch.At.Format(TimeLayout)
		if f.BulkEpochMillis {
			created = p.ch.At.UnixMilli()
		}
		h := map[string]any{"created": created, "items": []map[string]any{{"field": "status", "fieldId": "status", "fromString": p.ch.From, "toString": p.ch.To}}}
		id := issueID(p.issue)
		n, ok := idx[id]
		if !ok {
			n = len(logs)
			idx[id] = n
			logs = append(logs, map[string]any{"issueId": id, "changeHistories": []map[string]any{}})
		}
		logs[n]["changeHistories"] = append(logs[n]["changeHistories"].([]map[string]any), h)
	}
	resp := map[string]any{"issueChangeLogs": logs}
	if hi < len(pairs) {
		resp["nextPageToken"] = strconv.Itoa(hi)
	}
	writeJSON(w, 200, resp)
}

func (f *Fake) handleChangelog(w http.ResponseWriter, r *http.Request) {
	if !f.waitTimingsGate(r) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	i, ok := f.Issues[r.PathValue("key")]
	if !ok {
		notFound(w)
		return
	}
	startAt, max := intParam(r, "startAt", 0), intParam(r, "maxResults", 100)
	if f.ChangelogPageSize > 0 {
		max = min(max, f.ChangelogPageSize)
	}
	lo, hi := window(startAt, max, len(i.History))
	vals := []map[string]any{}
	for _, ch := range i.History[lo:hi] {
		vals = append(vals, map[string]any{
			"created": ch.At.Format(TimeLayout),
			"items":   []map[string]any{{"field": "status", "fromString": ch.From, "toString": ch.To}},
		})
	}
	writeJSON(w, 200, map[string]any{"values": vals, "startAt": startAt, "maxResults": max, "total": len(i.History), "isLast": hi >= len(i.History)})
}

func (f *Fake) handleIssueTypes(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	startAt, max := intParam(r, "startAt", 0), intParam(r, "maxResults", f.MetaPageSize)
	max = min(max, f.MetaPageSize)
	lo, hi := window(startAt, max, len(f.IssueTypes))
	types := []map[string]any{}
	for _, t := range f.IssueTypes[lo:hi] {
		types = append(types, map[string]any{"id": t.ID, "name": t.Name, "subtask": t.Subtask})
	}
	writeJSON(w, 200, map[string]any{"issueTypes": types, "startAt": startAt, "maxResults": max, "total": len(f.IssueTypes)})
}

func (f *Fake) handleIssueTypeFields(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	found := false
	for _, t := range f.IssueTypes {
		found = found || t.ID == r.PathValue("id")
	}
	if !found {
		writeJSON(w, 404, map[string]any{"errorMessages": []string{"issue type not found"}})
		return
	}
	sizes, prios := []map[string]any{}, []map[string]any{}
	for n, s := range f.Sizes {
		sizes = append(sizes, map[string]any{"id": strconv.Itoa(20000 + n), "value": s})
	}
	for n, p := range f.Priorities {
		prios = append(prios, map[string]any{"id": strconv.Itoa(n + 1), "name": p})
	}
	fields := []map[string]any{
		{"fieldId": "priority", "name": "Priority", "required": false, "allowedValues": prios},
		{"fieldId": f.SizeField.ID, "name": f.SizeField.Name, "required": false, "allowedValues": sizes},
	}
	startAt, max := intParam(r, "startAt", 0), intParam(r, "maxResults", f.MetaPageSize)
	max = min(max, f.MetaPageSize)
	lo, hi := window(startAt, max, len(fields))
	writeJSON(w, 200, map[string]any{"fields": fields[lo:hi], "startAt": startAt, "maxResults": max, "total": len(fields)})
}

func escapeText(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// adfToHTML crudely renders paragraphs and headings with escaped text.
func adfToHTML(raw json.RawMessage) string {
	var doc struct {
		Content []struct {
			Type  string `json:"type"`
			Attrs struct {
				Level int `json:"level"`
			} `json:"attrs"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return ""
	}
	var b strings.Builder
	for _, n := range doc.Content {
		var txt strings.Builder
		for _, c := range n.Content {
			txt.WriteString(escapeText(c.Text))
		}
		switch n.Type {
		case "paragraph":
			b.WriteString("<p>" + txt.String() + "</p>")
		case "heading":
			lvl := max(n.Attrs.Level, 1)
			b.WriteString("<h" + strconv.Itoa(lvl) + ">" + txt.String() + "</h" + strconv.Itoa(lvl) + ">")
		}
	}
	return b.String()
}

func notFound(w http.ResponseWriter) {
	writeJSON(w, 404, map[string]any{"errorMessages": []string{"Issue does not exist or you do not have permission to see it."}})
}

func (f *Fake) isSubtask(typeName string) bool {
	for _, t := range f.IssueTypes {
		if t.Name == typeName {
			return t.Subtask
		}
	}
	return false
}

func (f *Fake) handleIssue(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if st := f.FailGet[r.PathValue("key")]; st != 0 {
		writeJSON(w, st, map[string]any{"errorMessages": []string{"get failed"}})
		return
	}
	i, ok := f.Issues[r.PathValue("key")]
	if !ok {
		notFound(w)
		return
	}
	want := map[string]bool{}
	for _, n := range strings.Split(r.URL.Query().Get("fields"), ",") {
		if n != "" {
			want[n] = true
		}
	}
	fields := f.fieldsJSON(i, want)
	comments, rendered := []map[string]any{}, []map[string]any{}
	for _, c := range i.Comments {
		comments = append(comments, map[string]any{
			"author":  map[string]any{"displayName": c.Author},
			"created": c.Created.Format(TimeLayout), "body": c.Body,
		})
		rendered = append(rendered, map[string]any{"body": c.HTML})
	}
	fields["comment"] = map[string]any{"comments": comments}
	fields["issuelinks"] = f.linksJSON(i)
	subs := []map[string]any{}
	for _, c := range f.Issues {
		if c.ParentKey == i.Key && f.isSubtask(c.IssueType) {
			subs = append(subs, map[string]any{"key": c.Key, "fields": f.fieldsJSON(c, nil)})
		}
	}
	sort.Slice(subs, func(a, b int) bool { return subs[a]["key"].(string) < subs[b]["key"].(string) })
	fields["subtasks"] = subs
	html := i.RenderedHTML
	if html == "" {
		html = adfToHTML(i.Description)
	}
	writeJSON(w, 200, map[string]any{
		"key": i.Key, "id": issueID(i), "fields": fields,
		"renderedFields": map[string]any{"description": html, "comment": map[string]any{"comments": rendered}},
	})
}

type writeBody struct {
	Fields map[string]json.RawMessage `json:"fields"`
}

// applyFields applies a JIRA write body to an issue. The caller must hold f.mu.
func (f *Fake) applyFields(i *FakeIssue, fields map[string]json.RawMessage) {
	name := func(raw json.RawMessage) string {
		var o struct{ Name, Value, Key, ID string }
		_ = json.Unmarshal(raw, &o)
		return o.Name
	}
	for k, raw := range fields {
		switch k {
		case "summary":
			_ = json.Unmarshal(raw, &i.Summary)
		case "priority":
			i.Priority = name(raw)
		case "description":
			i.Description = raw
			i.RenderedHTML = ""
		case "parent":
			var o struct{ Key string }
			_ = json.Unmarshal(raw, &o)
			i.ParentKey = o.Key
		case "issuetype":
			var o struct{ ID string }
			_ = json.Unmarshal(raw, &o)
			for _, t := range f.IssueTypes {
				if t.ID == o.ID {
					i.IssueType = t.Name
				}
			}
		case "project":
			var o struct{ Key string }
			_ = json.Unmarshal(raw, &o)
			i.ProjectKey = o.Key
		case f.SizeField.ID:
			var o struct{ Value string }
			var str string
			var num float64
			switch {
			case json.Unmarshal(raw, &o) == nil && o.Value != "":
				i.Size = o.Value
			case json.Unmarshal(raw, &str) == nil:
				i.Size = str
			case json.Unmarshal(raw, &num) == nil:
				i.Size = strconv.FormatFloat(num, 'f', -1, 64)
			}
		}
	}
	i.Updated = time.Now().UTC().Truncate(time.Millisecond)
}

func (f *Fake) handleCreate(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	gate := f.CreateGate
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	var b writeBody
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil || b.Fields == nil {
		writeJSON(w, 400, map[string]any{"errorMessages": []string{"bad body"}})
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var proj struct{ Key string }
	_ = json.Unmarshal(b.Fields["project"], &proj)
	if proj.Key == "" {
		writeJSON(w, 400, map[string]any{"errors": map[string]string{"project": "project is required"}})
		return
	}
	n := 0
	for k := range f.Issues {
		if p, num, ok := strings.Cut(k, "-"); ok && p == proj.Key {
			if v, err := strconv.Atoi(num); err == nil && v > n {
				n = v
			}
		}
	}
	key := proj.Key + "-" + strconv.Itoa(n+1)
	i := &FakeIssue{Key: key, Status: "To Do", StatusCategory: "new", Rank: len(f.Issues)}
	f.applyFields(i, b.Fields)
	i.Created = i.Updated
	f.Issues[key] = i
	writeJSON(w, 201, map[string]any{"id": strconv.Itoa(10000 + len(f.Issues)), "key": key, "self": "/rest/api/3/issue/" + key})
}

func (f *Fake) handleUpdate(w http.ResponseWriter, r *http.Request) {
	var b writeBody
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
		writeJSON(w, 400, map[string]any{"errorMessages": []string{"bad body"}})
		return
	}
	f.mu.Lock()
	gate := f.UpdateGate
	f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if st := f.FailUpdate[r.PathValue("key")]; st != 0 {
		writeJSON(w, st, map[string]any{"errorMessages": []string{"parent not allowed"}})
		return
	}
	i, ok := f.Issues[r.PathValue("key")]
	if !ok {
		notFound(w)
		return
	}
	f.applyFields(i, b.Fields)
	w.WriteHeader(204)
}

// handleTouch is a dev-only endpoint (no auth) that bumps an issue's updated time to now.
func (f *Fake) handleTouch(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i, ok := f.Issues[r.PathValue("key")]
	if !ok {
		notFound(w)
		return
	}
	i.Updated = time.Now().UTC().Truncate(time.Millisecond)
	w.WriteHeader(204)
}
