package jiratest

import (
	"encoding/json"
	"time"
)

func adf(nodes ...any) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"type": "doc", "version": 1, "content": nodes})
	return b
}

func text(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

func para(s string) map[string]any {
	return map[string]any{"type": "paragraph", "content": []any{text(s)}}
}

func codeText(s string) map[string]any {
	return map[string]any{"type": "text", "text": s, "marks": []any{map[string]any{"type": "code"}}}
}

func strongText(s string) map[string]any {
	return map[string]any{"type": "text", "text": s, "marks": []any{map[string]any{"type": "strong"}}}
}

func paraOf(inl ...any) map[string]any {
	return map[string]any{"type": "paragraph", "content": inl}
}

func panel(kind string, blocks ...any) map[string]any {
	return map[string]any{"type": "panel", "attrs": map[string]any{"panelType": kind}, "content": blocks}
}

func heading(s string) map[string]any {
	return map[string]any{"type": "heading", "attrs": map[string]any{"level": 2}, "content": []any{text(s)}}
}

func bullets(items ...string) map[string]any {
	var li []any
	for _, s := range items {
		li = append(li, map[string]any{"type": "listItem", "content": []any{para(s)}})
	}
	return map[string]any{"type": "bulletList", "content": li}
}

func cell(kind, s string) map[string]any {
	return map[string]any{"type": kind, "content": []any{para(s)}}
}

func table(rows ...[]string) map[string]any {
	var trs []any
	for n, r := range rows {
		kind := "tableCell"
		if n == 0 {
			kind = "tableHeader"
		}
		var cells []any
		for _, c := range r {
			cells = append(cells, cell(kind, c))
		}
		trs = append(trs, map[string]any{"type": "tableRow", "content": cells})
	}
	return map[string]any{"type": "table", "content": trs}
}

// template builds a description following the Context / Ask / Acceptance criteria template.
func template(context, ask string, criteria ...string) json.RawMessage {
	return adf(heading("Context"), para(context), heading("Ask"), para(ask),
		heading("Acceptance criteria"), bullets(criteria...))
}

// Seed loads demo data: board 1 "PAY board" over project PAY, three open
// epics and twelve children of mixed quality.
func (f *Fake) Seed() {
	f.Lock()
	defer f.Unlock()
	f.Boards = append(f.Boards, FakeBoard{ID: 1, Name: "PAY board", Type: "kanban"})
	f.BoardProjects[1] = []string{"PAY"}

	now := time.Now().UTC().Truncate(time.Second)
	add := func(i FakeIssue) {
		i.ProjectKey = "PAY"
		i.Rank = len(f.Issues)
		if i.StatusCategory == "" {
			i.StatusCategory, i.Status = "new", "To Do"
		}
		if i.Created.IsZero() {
			i.Created = now.Add(-45 * 24 * time.Hour)
		}
		f.Issues[i.Key] = &i
	}
	epic := func(key, summary string) {
		add(FakeIssue{
			Key: key, Summary: summary, IssueType: "Epic", Status: "In Progress", StatusCategory: "indeterminate",
			Priority: "High", Updated: now.Add(-72 * time.Hour),
		})
	}
	epic("PAY-1", "Card payments revamp")
	epic("PAY-2", "Refund automation")
	epic("PAY-3", "Payout reporting")

	type c struct {
		key, parent, typ, summary, prio, size, assignee string
		desc                                            json.RawMessage
	}
	children := []c{
		{
			"PAY-4", "PAY-1", "Story", "Support 3DS2 challenge flow", "High", "L", "Alice Tran",
			template("Issuers now require 3DS2 for EU cards.", "Add the challenge redirect and result handling.", "Challenge shown for flagged cards", "Frictionless path unchanged"),
		},
		{
			"PAY-5", "PAY-1", "Task", "Migrate card tokens to new vault", "Medium", "XL", "Bo Kerr",
			template("Legacy vault is being retired in Q2.", "Re-tokenise stored cards in batches.", "No failed charges during migration", "Rollback script documented"),
		},
		{
			"PAY-6", "PAY-1", "Bug", "Duplicate charge on double click", "Highest", "S", "",
			template("Users double-submit the pay button.", "Make charge creation idempotent.", "Second request returns first result"),
		},
		{"PAY-7", "PAY-1", "Story", "Show saved cards in checkout", "", "M", "Alice Tran", template("Returning customers retype cards.", "List saved cards with last four digits.", "Cards listed newest first")},
		{"PAY-8", "PAY-1", "Task", "Update PSP SDK", "Low", "", "", nil},
		{
			"PAY-9", "PAY-2", "Story", "Auto-refund cancelled orders", "High", "M", "Bo Kerr",
			template("Support manually refunds cancelled orders.", "Trigger refunds on order cancellation events.", "Refund issued within 5 minutes", "Customer notified by email"),
		},
		{"PAY-10", "PAY-2", "Task", "Refund reason codes", "Medium", "", "", adf(para("Need reason codes."))},
		{
			"PAY-11", "PAY-2", "Bug", "Partial refund rounds wrongly", "High", "XS", "Chen Wu",
			template("Partial refunds lose a cent on JPY.", "Fix currency minor-unit rounding.", "JPY and EUR refunds exact"),
		},
		{"PAY-12", "PAY-3", "Story", "Daily payout CSV export", "Medium", "S", "Chen Wu", template("Finance reconciles by hand.", "Generate a CSV per payout.", "CSV contains fees and net amount")},
		{"PAY-13", "PAY-3", "Task", "Payout dashboard tiles", "", "", "", nil},
		{
			"PAY-14", "PAY-3", "Story", "Explain payout delays", "Low", "M", "Alice Tran",
			adf(para("Customers ask why payouts are late. <script>alert(1)</script>"),
				table([]string{"Region", "Delay"}, []string{"EU", "1 day"}, []string{"US", "2 days"})),
		},
		{"PAY-15", "PAY-3", "Bug", "Payout total off by fees", "High", "L", "", template("Totals ignore fees.", "Subtract fees from totals.", "Totals match bank statement")},
	}
	for n, ch := range children {
		is := FakeIssue{
			Key: ch.key, ParentKey: ch.parent, IssueType: ch.typ, Summary: ch.summary, Priority: ch.prio,
			Size: ch.size, Assignee: ch.assignee, Description: ch.desc, Updated: now.Add(-time.Duration(n+1) * 6 * time.Hour),
		}
		if n%3 == 1 {
			is.Status, is.StatusCategory = "In Progress", "indeterminate"
		}
		add(is)
	}

	// PAY-15 demonstrates panels and brace-laden inline code; its rendered HTML
	// mimics JIRA's legacy wiki renderer (flat panels, broken {id} macros) so
	// the ADF-versus-fallback difference is visible.
	li := func(inl ...any) map[string]any {
		return map[string]any{"type": "listItem", "content": []any{paraOf(inl...)}}
	}
	f.Issues["PAY-15"].Description = adf(
		panel("info", heading("Context"),
			paraOf(text("Totals on "), codeText("GET /api/payouts/{id}/summary"), text(" ignore processing fees, so "), strongText("net"), text(" never matches the bank statement."))),
		panel("success", heading("Acceptance criteria"),
			map[string]any{"type": "bulletList", "content": []any{
				li(text("Totals are net of fees"), text(" for "), codeText("{currency}"), text(" payouts")),
				li(text("Reconciliation passes for the last 30 days")),
			}}),
		panel("note", heading("Notes"),
			paraOf(text("Draft the migration for "), codeText("PATCH /api/payouts/{id}"), text(" separately."))),
	)
	jp := func(bg, inner string) string {
		return `<div class="panel" style="background-color: ` + bg + `;border-width: 1px;"><div class="panelContent" style="background-color: ` + bg + `;">` + inner + `</div></div>`
	}
	f.Issues["PAY-15"].RenderedHTML = jp("#deebff", `<h2><a name="Context"></a>Context</h2><p>Totals on {{GET /api/payouts/<div class="error"><span class="error">Unknown macro: {id}</span></div>/summary}} ignore processing fees, so <b>net</b> never matches the bank statement.</p>`) +
		jp("#e3fcef", `<h2>Acceptance criteria</h2><ul><li>Totals are net of fees for {{<div class="error"><span class="error">Unknown macro: {currency}</span></div>}} payouts</li><li>Reconciliation passes for the last 30 days</li></ul>`) +
		jp("#eae6ff", `<h2>Notes</h2><p>Draft the migration for {{PATCH /api/payouts/<div class="error"><span class="error">Unknown macro: {id}</span></div>}} separately.</p>`)

	// Status histories relative to now: stuck, fresh, done and re-entered tickets.
	ago := func(days float64) time.Time { return now.Add(-time.Duration(days * 24 * float64(time.Hour))) }
	inProgress := func(key string, days float64) {
		is := f.Issues[key]
		is.Status, is.StatusCategory = "In Progress", "indeterminate"
		is.History = append(is.History, FakeStatusChange{At: ago(days), From: "To Do", To: "In Progress"})
	}
	done := func(key string, startDays, endDays float64) {
		is := f.Issues[key]
		is.Status, is.StatusCategory = "Done", "done"
		is.Updated = ago(endDays)
		is.History = append(is.History,
			FakeStatusChange{At: ago(startDays), From: "To Do", To: "In Progress"},
			FakeStatusChange{At: ago(endDays), From: "In Progress", To: "Done"})
	}
	inProgress("PAY-5", 23)  // stuck
	inProgress("PAY-8", 14)  // stuck
	inProgress("PAY-11", 9)  // stuck
	inProgress("PAY-14", 1)  // fresh
	inProgress("PAY-7", 0.5) // fresh
	done("PAY-6", 20, 15)
	done("PAY-9", 12, 4)
	done("PAY-13", 30, 22)
	// PAY-15 left In Progress and came back to it.
	inProgress("PAY-15", 12)
	f.Issues["PAY-15"].History = append(f.Issues["PAY-15"].History,
		FakeStatusChange{At: ago(10), From: "In Progress", To: "To Do"},
		FakeStatusChange{At: ago(3), From: "To Do", To: "In Progress"})

	t := now.Add(-time.Hour)
	f.Issues["PAY-14"].RenderedHTML = "<p>Customers ask why payouts are late. <script>alert(1)</script></p><table><tr><th>Region</th><th>Delay</th></tr><tr><td>EU</td><td>1 day</td></tr></table>"
	f.Issues["PAY-14"].Comments = []FakeComment{{Author: "Bo Kerr", Created: t, HTML: "<p>see <img src=x onerror=alert(1)></p>"}}
	f.Issues["PAY-4"].Comments = []FakeComment{{Author: "Alice Tran", Created: t, HTML: "<p>Needs design review</p>"}}
	f.Issues["PAY-4"].Links = []FakeLink{{Type: "Blocks", Direction: "outward", Key: "PAY-5"}}
	f.Issues["PAY-5"].Links = []FakeLink{{Type: "Blocks", Direction: "inward", Key: "PAY-4"}}
	f.Issues["PAY-16"] = &FakeIssue{
		Key: "PAY-16", Summary: "Write 3DS2 test cases", IssueType: "Subtask", Status: "To Do",
		StatusCategory: "new", Priority: "Low", ParentKey: "PAY-4", ProjectKey: "PAY", Updated: now, Rank: len(f.Issues),
	}
	// Tickets with no epic, newest first by Created: PAY-22 down to PAY-17.
	noEpic := []struct {
		key, summary, typ, desc string
		labels                  []string
	}{
		{"PAY-17", "Login page rejects valid passwords", "Bug", "Users with a + in their password cannot sign in.", []string{"auth", "security"}},
		{"PAY-18", "Add SSO login for enterprise accounts", "Story", "Support SAML sign-in so enterprise admins can enforce auth policy.", []string{"auth", "security"}},
		{"PAY-19", "Lock accounts after repeated failed logins", "Story", "Throttle and lock after five failed attempts.", []string{"auth", "security"}},
		{"PAY-20", "Export payouts to CSV", "Task", "Add a CSV download to the payouts list.", []string{"export"}},
		{"PAY-21", "Include refunds in the CSV export", "Task", "Refund rows are missing from the CSV export.", []string{"export"}},
		{"PAY-22", "Improve the dashboard", "Story", "", nil},
	}
	for n, t := range noEpic {
		is := &FakeIssue{
			Key: t.key, Summary: t.summary, IssueType: t.typ, Status: "To Do", StatusCategory: "new",
			Priority: "Medium", ProjectKey: "PAY", Labels: t.labels, Updated: now, Rank: len(f.Issues),
			Created: now.Add(-time.Duration(30-n) * 24 * time.Hour),
		}
		if t.desc != "" {
			is.Description = adf(para(t.desc))
		}
		f.Issues[t.key] = is
	}
	f.Issues["PAY-23"] = &FakeIssue{
		Key: "PAY-23", Summary: "Remove legacy payout report", IssueType: "Task", Status: "Done", StatusCategory: "done",
		Priority: "Low", ProjectKey: "PAY", Updated: now, Created: now.Add(-40 * 24 * time.Hour), Rank: len(f.Issues),
	}
}
