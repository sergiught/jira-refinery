package main

import (
	"reflect"
	"testing"
)

func TestDenyReadPaths(t *testing.T) {
	tests := []struct {
		name             string
		cfg, store, home string
		want             []string
	}{
		{"xdg under home", "/home/u/.config/tl-jira-view/config.yaml", "/home/u/.local/share/tl-jira-view/state.db", "/home/u",
			[]string{"//home/u/.config/tl-jira-view/**", "~/.config/tl-jira-view/**", "//home/u/.local/share/tl-jira-view/**", "~/.local/share/tl-jira-view/**"}},
		{"outside home", "/etc/tljv/config.yaml", "/var/lib/tljv/state.db", "/home/u",
			[]string{"//etc/tljv/**", "//var/lib/tljv/**"}},
		{"same dir", "/home/u/x/config.yaml", "/home/u/x/state.db", "/home/u",
			[]string{"//home/u/x/**", "~/x/**"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := denyReadPaths(tc.cfg, tc.store, tc.home)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}
