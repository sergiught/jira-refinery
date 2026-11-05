// Command fakejira serves a seeded in-memory fake of the JIRA Cloud API for local development.
package main

import (
	"flag"
	"fmt"
	"net/http"

	"github.com/charmbracelet/log"

	"github.com/sergiught/jira-refinery/internal/jira/jiratest"
)

func main() {
	port := flag.Int("port", 7799, "port to listen on (127.0.0.1)")
	flag.Parse()

	fake := jiratest.New()
	fake.Seed()

	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	fmt.Printf("fakejira listening on http://%s (any basic auth is accepted)\n\nSample config:\n\n", addr)
	fmt.Printf("jira_url: http://%s\nsize_field: \"T-Shirt Size\"\ndefault_board: 1\n\nThen:\n\nexport JIRA_EMAIL=me@example.com JIRA_API_TOKEN=fake-token\n\n", addr)
	log.Fatal("fakejira stopped", "err", http.ListenAndServe(addr, fake))
}
