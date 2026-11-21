# Go style

The project follows these references:

- [Effective Go](https://go.dev/doc/effective_go)
- [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments)
- [Go Doc Comments](https://go.dev/doc/comment)
- [Google Go Style Guide](https://google.github.io/styleguide/go/)

## Local additions

- Every exported identifier has a doc comment that starts with its name.
- Errors are wrapped with `%w` when the caller must inspect them.
- Keep functions below cyclomatic and cognitive complexity 15.
- Keep functions to 100 lines, parameter lists to 7 and result lists to 3.
- Keep lines to 120 columns. `gofumpt` and `goimports` fix the rest of the layout.
- Check every type assertion with the two-value form.
- Write a `//nolint:<linter> // <reason>` directive for each accepted finding. Never leave a bare one.
- Print only from `tools/` and `cmd/`. Library code writes to an injected writer or to `log/slog`.
- Name constants instead of leaving unexplained literals.
- Use `gofmt` and `goimports`. `make fmt` checks both.
- Write comments as sentences. Avoid a comment that only repeats the code.
- Put package documentation in `doc.go` for a package with no obvious home file.
- Prefer the standard library. Add a dependency only with a recorded decision.
- Use `log/slog` from the pinned Go distribution.
