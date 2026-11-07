package jiratest

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDevTouch(t *testing.T) {
	f := New()
	f.Seed()
	srv := httptest.NewServer(f)
	defer srv.Close()
	f.Lock()
	before := f.Issues["PAY-4"].Updated
	f.Unlock()
	post := func(key string) int {
		resp, err := http.Post(srv.URL+"/_dev/touch/"+key, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if c := post("PAY-4"); c != 204 {
		t.Fatalf("status %d", c)
	}
	f.Lock()
	after := f.Issues["PAY-4"].Updated
	f.Unlock()
	if !after.After(before) {
		t.Fatalf("updated not bumped: %v -> %v", before, after)
	}
	if c := post("NOPE-1"); c != 404 {
		t.Fatalf("unknown key status %d", c)
	}
}
