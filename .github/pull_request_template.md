## Summary
<!-- Describe what changed for users or maintainers and why. Keep the PR title in Conventional Commits format (e.g. fix(cli): ..., perf(ui): ..., feat(rpc): ...). -->

## Related Issue
<!-- Link the tracking issue created before opening this PR. -->
Closes #

## Upstream / Reference Provenance
<!-- Cite exact commit SHA(s), PR link(s), and repo paths when porting or optimizing from stablyai/orca, herdrdev/herdr-app, herdrdev/herdr-core, or stencil-hq/tern (write N/A for standalone changes). -->

## Verification
- [ ] `CGO_ENABLED=0 go test -count=1 -tags=mygo_nowebview ...` (list exact packages/tests run)
- [ ] `CGO_ENABLED=0 go build` for affected binaries (`./cmd/gorca`, `./cmd/gorcad`, `./cmd/gorca-desktop`)
- [ ] `golangci-lint run` / `gofumpt` clean on modified files
- [ ] Cross-platform impact checked (`darwin/arm64` and `windows/amd64`)

## Notes / Risks
<!-- Compatibility, migration, edge cases, or follow-up notes (remove if none). -->
