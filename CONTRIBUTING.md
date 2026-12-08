# Contributing

Use Go 1.26.11+ and a C compiler on Linux or macOS. Run `gofmt`, `go vet ./...`, `go test ./...`, and `go test -race ./...`. Add an end-to-end reproduction for a recovery or concurrency change. Explain how the change behaves when a target write succeeds but recording its outcome fails. Write tests against disposable targets only. Please keep PRs focused, keep public behavior documented, and keep network integrations out of the core state machine.
