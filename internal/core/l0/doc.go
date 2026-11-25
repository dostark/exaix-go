// Package l0 holds the pure rules of the core: the kept data types, the helpers that prompts and requests need,
// cost arithmetic, and the Factory rules over runs, decisions, grants, effects, evidence and escalations.
//
// A function takes its facts as arguments and returns data or an error. The caller supplies the journal events,
// the identifiers, the clock value and the random values, so a result is a function of its arguments.
//
// Boundary: layer 0. It may import lower internal packages but never layer 1, and it performs no operating system I/O.
package l0
