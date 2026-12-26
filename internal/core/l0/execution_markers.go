package l0

import (
	"errors"
	"slices"
	"strings"
)

// Top-level names that Git reads as parts of a bare repository.
const (
	bareMarkerHead      = "HEAD"
	bareMarkerObjects   = "objects"
	bareMarkerRefs      = "refs"
	bareMarkerConfig    = "config"
	bareMarkerCommonDir = "commondir"
)

var errBareRepositoryMarker = errors.New("tree has a bare-repository marker")

// CheckBaseMarkers refuses a base tree that Git can open as a bare repository.
// Git needs HEAD, and it needs objects and refs either beside HEAD or in the directory that commondir names.
// A base may have any other set of markers.
func CheckBaseMarkers(base TreeManifest) error {
	markers := bareMarkers(base)
	if !slices.Contains(markers, bareMarkerHead) {
		return nil
	}
	if slices.Contains(markers, bareMarkerCommonDir) ||
		slices.Contains(markers, bareMarkerObjects) && slices.Contains(markers, bareMarkerRefs) {
		return errBareRepositoryMarker
	}
	return nil
}

// CheckCandidateMarkers refuses a candidate tree with a top-level marker name that the base does not have.
// The candidate must be the full work tree, because an ignored path can also be a marker.
func CheckCandidateMarkers(base, candidate TreeManifest) error {
	known := bareMarkers(base)
	for _, marker := range bareMarkers(candidate) {
		if !slices.Contains(known, marker) {
			return errBareRepositoryMarker
		}
	}
	return nil
}

// bareMarkers lists the marker names at the top level of tree, each of them once and of any entry kind.
func bareMarkers(tree TreeManifest) []string {
	var found []string
	for _, entry := range tree.Entries {
		first, _, _ := strings.Cut(entry.Path, "/")
		switch first {
		case bareMarkerHead, bareMarkerObjects, bareMarkerRefs, bareMarkerConfig, bareMarkerCommonDir:
			if !slices.Contains(found, first) {
				found = append(found, first)
			}
		}
	}
	return found
}
