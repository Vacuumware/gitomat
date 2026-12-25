# Releasing Gitomat

A release needs HC's explicit approval. Do not merge to `main` or push a tag without it.

1. Confirm the working branch has everything meant for this version, and that no run in the project is still `waiting`, `working`, `validating`, or `merging`.
2. Run `go test ./...`, `go vet ./...`, and `gofmt -l .`. The format check must print nothing.
3. If a pull request is open for a change that gm already merged onto the working branch, close it without merging.
4. Fast-forward `main` to the working branch and push `main`.
5. Create an annotated tag, such as `v0.2.0`, on that commit and push the tag.
6. Check that `origin/main` and the tag point at the same commit.
