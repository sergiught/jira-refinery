# Credentials are never stored here. Run "bin/refinery auth login" once to save
# them in the system keyring, or export them (env vars override the keyring):
#   JIRA_EMAIL     Atlassian account email
#   JIRA_API_TOKEN API token; falls back to JIRA_TOKEN
# DIR is the code folder Claude may read (default: this repo). PORT 0 = random.
DIR  ?= $(CURDIR)
PORT ?= 0
BIN  := $(CURDIR)/bin/refinery

.PHONY: build run test

build:
	go build -o $(BIN) ./cmd/refinery

run: build
	@cd "$(DIR)" && JIRA_API_TOKEN="$${JIRA_API_TOKEN:-$$JIRA_TOKEN}" "$(BIN)" --port $(PORT)

test:
	go test ./...
