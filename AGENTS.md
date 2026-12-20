# Instructions for coding agents

This repository is **muster** (see DESIGN.md, which is the specification).

- Go 1.27, standard library only. Never add third-party modules; `go.mod` has no
  `require` lines. Code must build with `CGO_ENABLED=0` for windows, darwin, linux
  and freebsd on amd64 and arm64.
- OS-specific code goes into files with build constraints (`_windows.go`,
  `_unix.go` with `//go:build !windows`, `_darwin.go`, ...).
- Keep packages small and focused; follow the package APIs in DESIGN.md. If the
  spec is unclear, choose the simplest behaviour consistent with it and say so in
  your report.
- Tests: table-driven, no network, no real user config or secret store, no sleeps
  longer than 100 ms; use `t.TempDir()`, fake clocks and fake environments.
- Never print, log or put secret values into errors.
- Before finishing, run `sh scripts/test.sh` (or, if it does not exist yet,
  `gofmt -l .`, `go vet ./...`, `go test ./...`) and report the results.
- Never commit, push, stash, reset or checkout. Do not install anything.
