# Package layout and layers

The reserved trees are:

| Tree                   | Rule                                                                                       |
| ---------------------- | ------------------------------------------------------------------------------------------ |
| `internal/leaf`        | Imports no internal package. Standard library only.                                        |
| `internal/schemas`     | Imports only `internal/leaf` from this module.                                             |
| `internal/core/l0`     | May import lower internal packages except `internal/core/l1`. Imports no `os`, `net`, `os/exec` or `syscall`. |
| `internal/core/l1`     | May use the lower layers. It is the boundary that may read platform state.                  |
| `cmd/exaix_native`     | The only package tree that may contain `import "C"`.                                        |

`depguard` enforces the three import layers. `tools/layercheck` enforces the
`import "C"` boundary and the Layer 0 I/O ban that `depguard` cannot express per layer.

## Layer checker

`make layercheck` runs `go run ./tools/layercheck`. The checker walks the root module and
the nested `editionstub` module. It parses imports directly, so build tags, platform
suffixes and cgo files are visible even when they are not active on the host. It evaluates
the four supported target contexts: `linux/amd64`, `linux/arm64`, `darwin/arm64` and
`windows/amd64`. It skips `vendor`, VCS directories and `testdata`.

Each diagnostic names the file, the rule and the offending import. The rules are `leaf`,
`schemas`, `l0-layer`, `l0-io`, `cgo`, `parse` and `walk`.

## Fixtures

Passive fixtures live under `tools/layercheck/testdata`. Go tools ignore that directory, so
no forbidden package joins a clean build. The parent tests copy one fixture at a time into
the matching production path of a disposable checkout, then run `make check` and require
the expected file and rule from the diagnostic. The allowed fixtures prove that leaf,
schema, Layer 0 and `cmd/exaix_native` edges pass.

## Adding a package

Place the package in its reserved tree, keep its imports inside the table above, and run
`make check`. A new layer or a new external boundary needs a matching rule in
`tools/layercheck` and a depguard rule before the first package lands.
