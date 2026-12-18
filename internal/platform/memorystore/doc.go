// Package memorystore owns the derived SQLite FTS5 index of the canonical Memory files.
//
// Boundary: platform. The package admits the Memory tree through os.Root, reads the canonical
// Markdown and JSON files, and rebuilds or searches the derived memory.db index.
package memorystore
