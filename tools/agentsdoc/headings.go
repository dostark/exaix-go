package main

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var (
	headingLine   = regexp.MustCompile(`^ {0,3}#{1,6}[ \t]+(.*)$`)
	closingHashes = regexp.MustCompile(`[ \t]+#+$`)
	overrideID    = regexp.MustCompile(`\s*\{#([A-Za-z0-9_-]+)\}$`)
	htmlAnchor    = regexp.MustCompile(`(?i)<a\s+[^>]*(?:\bid|\bname)\s*=\s*["']([^"']+)["'][^>]*>`)
	inlineLink    = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]+\)`)
	htmlTag       = regexp.MustCompile(`<[^>]+>`)
	codeFence     = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)$")
)

func hasAnchor(markdown, fragment string) bool {
	id, err := url.PathUnescape(fragment)
	if err != nil {
		return false
	}
	used := make(map[string]bool)
	var fence string
	for line := range strings.SplitSeq(markdown, "\n") {
		if fenceLine(line, &fence) || fence != "" {
			continue
		}
		for _, tag := range htmlAnchor.FindAllStringSubmatch(line, -1) {
			if tag[1] == id {
				return true
			}
		}
		match := headingLine.FindStringSubmatch(line)
		if len(match) > 1 && headingID(match[1], used) == id {
			return true
		}
	}
	return false
}

func fenceLine(line string, fence *string) bool {
	match := codeFence.FindStringSubmatch(line)
	if match == nil {
		return false
	}
	if *fence == "" {
		*fence = match[1]
	} else if strings.HasPrefix(match[1], *fence) && strings.TrimSpace(match[2]) == "" {
		*fence = ""
	}
	return true
}

func headingID(raw string, used map[string]bool) string {
	raw = closingHashes.ReplaceAllString(strings.TrimSpace(raw), "")
	if match := overrideID.FindStringSubmatch(raw); match != nil {
		used[match[1]] = true
		return match[1]
	}
	label := inlineLink.ReplaceAllString(raw, "${1}")
	label = htmlTag.ReplaceAllString(label, "")
	base := strings.Map(slugRune, strings.ToLower(label))
	id := base
	for n := 1; used[id]; n++ {
		id = base + "-" + strconv.Itoa(n)
	}
	used[id] = true
	return id
}

func slugRune(r rune) rune {
	switch {
	case unicode.IsLetter(r), unicode.IsNumber(r), unicode.IsMark(r), r == '-', r == '_':
		return r
	case unicode.IsSpace(r):
		return '-'
	default:
		return -1
	}
}
