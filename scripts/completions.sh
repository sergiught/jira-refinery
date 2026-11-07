#!/bin/sh
set -e
rm -rf completions && mkdir completions
for sh in bash zsh fish; do
	go run ./cmd/refinery completion "$sh" > "completions/refinery.$sh"
done
