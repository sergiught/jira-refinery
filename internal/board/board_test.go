package board

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/sergiught/jira-refinery/internal/jira"
	"github.com/sergiught/jira-refinery/internal/store"
)

func TestLocalFlags(t *testing.T) {
	got := LocalFlags(jira.Issue{})
	want := []string{"no_size", "no_priority", "empty_description"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	i := jira.Issue{Size: "M", Priority: "High", DescriptionADF: json.RawMessage(`{"type":"doc","content":[]}`)}
	if got := LocalFlags(i); !reflect.DeepEqual(got, []string{"empty_description"}) {
		t.Fatalf("empty doc: %v", got)
	}
	i.DescriptionADF = json.RawMessage(`null`)
	if got := LocalFlags(i); len(got) != 1 {
		t.Fatalf("null: %v", got)
	}
	i.DescriptionADF = json.RawMessage(`{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"  "}]}]}`)
	if got := LocalFlags(i); len(got) != 1 {
		t.Fatalf("whitespace: %v", got)
	}
	i.DescriptionADF = json.RawMessage(`{"type":"doc","content":[{"type":"paragraph","content":[{"type":"mention","attrs":{"id":"x"}}]}]}`)
	if got := LocalFlags(i); len(got) != 0 {
		t.Fatalf("mention: %v", got)
	}
	i.DescriptionADF = json.RawMessage(`{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"hi"}]}]}`)
	if got := LocalFlags(i); len(got) != 0 {
		t.Fatalf("text: %v", got)
	}
}

func prow(p string) Row { return Row{Issue: jira.Issue{Key: p, Priority: p}} }

func names(gs []Group) []string {
	var n []string
	for _, g := range gs {
		n = append(n, g.Name)
	}
	return n
}

func TestGroupByPriorityOrder(t *testing.T) {
	rows := []Row{prow("Low"), prow("High"), prow(""), prow("Medium")}
	gs := GroupRows(rows, "priority", []string{"Highest", "High", "Medium", "Low"}, false)
	want := []string{"High", "Medium", "Low", "No priority"}
	if !reflect.DeepEqual(names(gs), want) {
		t.Fatalf("got %v", names(gs))
	}
}

func TestGroupUnknownValueAfterOrder(t *testing.T) {
	rows := []Row{prow(""), prow("Zed"), prow("Low"), prow("Alpha")}
	gs := GroupRows(rows, "priority", []string{"High", "Low"}, false)
	want := []string{"Low", "Alpha", "Zed", "No priority"}
	if !reflect.DeepEqual(names(gs), want) {
		t.Fatalf("got %v", names(gs))
	}
	gs = GroupRows([]Row{{Issue: jira.Issue{Size: ""}}}, "size", nil, false)
	if names(gs)[0] != "No size" {
		t.Fatalf("got %v", names(gs))
	}
	gs = GroupRows(rows, "bogus", nil, false)
	if len(gs) != 1 || gs[0].Name != "All" || len(gs[0].Rows) != 4 {
		t.Fatalf("got %v", gs)
	}
}

func TestGroupWeakOnlyKeepsDrafts(t *testing.T) {
	weak := prow("High")
	weak.Flags = []string{"no_size"}
	ok := prow("High")
	draft := Row{Issue: jira.Issue{Priority: "Low"}, DraftID: 3}
	gs := GroupRows([]Row{ok, weak, draft}, "priority", []string{"High", "Low"}, true)
	if len(gs) != 2 || len(gs[0].Rows) != 1 || gs[0].Rows[0].Flags == nil || gs[1].Rows[0].DraftID != 3 {
		t.Fatalf("got %+v", gs)
	}
	nr := prow("Medium")
	nr.Assessment = &store.Assessment{Verdict: "not_ready"}
	if !nr.Weak() || prow("x").Weak() {
		t.Fatal("Weak wrong")
	}
}

func TestGroupNoneIsOneFlatGroup(t *testing.T) {
	gs := GroupRows([]Row{prow("High"), prow(""), prow("Low")}, "none", []string{"High", "Low"}, false)
	if len(gs) != 1 || gs[0].Name != "All" || len(gs[0].Rows) != 3 || gs[0].Rows[1].Issue.Priority != "" {
		t.Fatalf("got %+v", gs)
	}
}

func TestEpicHealth(t *testing.T) {
	nr := Row{Assessment: &store.Assessment{Verdict: "not_ready"}}
	rd := Row{Assessment: &store.Assessment{Verdict: "ready"}, Stale: true}
	fl := Row{Flags: []string{"no_size"}}
	dr := Row{DraftID: 1, Flags: []string{"x"}, Stale: true, Assessment: &store.Assessment{Verdict: "not_ready"}}
	h := EpicHealth([]Row{nr, rd, fl, dr})
	want := Health{Total: 3, NotReady: 1, Flagged: 1, Assessed: 2, Stale: true}
	if h != want {
		t.Fatalf("got %+v", h)
	}
	if EpicHealth([]Row{dr}).Stale {
		t.Fatal("draft stale counted")
	}
	_ = time.Now
}

func TestDiffLines(t *testing.T) {
	got := DiffLines("a\nb\nc", "a\nx\nc")
	want := []DiffLine{{"=", "a"}, {"-", "b"}, {"+", "x"}, {"=", "c"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	if got := DiffLines("", "a"); !reflect.DeepEqual(got, []DiffLine{{"+", "a"}}) {
		t.Fatalf("got %v", got)
	}
}

func TestNeedsAttention(t *testing.T) {
	blocked := prow("High")
	blocked.Issue.BlockedBy = []string{"PAY-1"}
	stuck := prow("High")
	stuck.Stuck = true
	nr := prow("High")
	nr.Assessment = &store.Assessment{Verdict: "not_ready"}
	stale := prow("High")
	stale.Assessment = &store.Assessment{Verdict: "ready"}
	stale.Stale = true
	flagsOnly := prow("High")
	flagsOnly.Flags = []string{"no_size", "empty_description"}
	draft := Row{Issue: jira.Issue{Priority: "Low"}, DraftID: 3, Stuck: true}
	done := prow("High")
	done.Issue.StatusCategory = "done"
	done.Stale = true
	done.Assessment = &store.Assessment{Verdict: "not_ready"}
	for _, c := range []struct {
		r    Row
		want bool
		rank int
	}{
		{blocked, true, 0}, {stuck, true, 1}, {nr, true, 2}, {stale, true, 3}, {flagsOnly, false, 4}, {prow("x"), false, 4}, {draft, false, 4}, {done, false, 4},
	} {
		if c.r.NeedsAttention() != c.want || c.r.AttentionRank() != c.rank {
			t.Fatalf("%+v: got %v/%d", c.r, c.r.NeedsAttention(), c.r.AttentionRank())
		}
	}
}
