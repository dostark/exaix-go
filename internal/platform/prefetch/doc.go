// Package prefetch resolves trusted host toolchain binaries and writes dependency caches below /deps.
//
// Boundary: platform. It runs lifecycle-script-disabled host fetches that write only inside a rooted cache.
package prefetch
