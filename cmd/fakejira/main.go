// Command fakejira serves a seeded in-memory fake of the JIRA Cloud API for local development.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"

	"github.com/sergiught/jira-refinery/internal/jira/jiratest"
)

func main() {
	port := flag.Int("port", 7799, "port to listen on (127.0.0.1)")
	flag.Parse()

	fake := jiratest.New()
	fake.Seed()

	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	fmt.Printf("fakejira listening on http://%s (any basic auth is accepted)\n\nSample config:\n\n", addr)
	fmt.Printf("jira_url: http://%s\njira_email: me@example.com\njira_token: fake-token\nsize_field: \"T-Shirt Size\"\ndefault_board: 1\n\n", addr)
	log.Fatal(http.ListenAndServe(addr, fake))
}
