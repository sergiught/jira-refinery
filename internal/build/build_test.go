package build

import "testing"

func setVars(t *testing.T, v, c, d string) {
	t.Helper()
	ov, oc, od := Version, Commit, Date
	t.Cleanup(func() { Version, Commit, Date = ov, oc, od })
	Version, Commit, Date = v, c, d
}

func TestInfoUsesLdflags(t *testing.T) {
	setVars(t, "v1.2.3", "abc1234", "2026-11-07T00:00:00Z")
	v, c, d := Info()
	if v != "v1.2.3" || c != "abc1234" || d != "2026-11-07T00:00:00Z" {
		t.Fatalf("got %q %q %q", v, c, d)
	}
}

func TestInfoFallsBackToBuildInfo(t *testing.T) {
	setVars(t, "dev", "", "")
	if v, _, _ := Info(); v == "" {
		t.Fatal("empty version")
	}
}

func TestStringFormat(t *testing.T) {
	setVars(t, "v1.2.3", "abc1234", "2026-11-07T00:00:00Z")
	want := "v1.2.3 (commit abc1234, built 2026-11-07T00:00:00Z)"
	if got := String(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
