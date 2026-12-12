# Tile library

baum's built-in custom tile types, which a review generation offers to the
analysis and fills for the pull requests they apply to: `schema_change` and
`api_change`. See "Tile library" in [ARCHITECTURE.md](../../ARCHITECTURE.md).

Each type is a directory in the layout [the guide](../kit/GUIDE.md)
describes. Each tile summarises the affected endpoints or tables. Readers
can open individual records or expand them all to inspect fields, risks,
dependencies and sources.

Changing a type changes its digest. Preserve its old digest in
`PastDigests` in `library.go` and update `digests` in `library_test.go` in
the same commit. The review page can offer the new layout for compatible
saved data alongside the original. Check both with synthetic samples in a
fake repository. Never put real code in samples.

Go tests: `go test ./tiles/library/`. Pictures of every sample:
`just local_app::tile-type-screens`.
