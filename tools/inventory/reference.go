package main

import (
	"errors"
	"flag"
	"fmt"
	"html"
	"os"
	"strings"
)

const (
	docsCheck  = "docs-check"
	docsUpdate = "docs-update"
	guidePath  = "docs/tooling.md"
	beginFlags = "<!-- BEGIN inventory flags -->"
	endFlags   = "<!-- END inventory flags -->"
)

func flagTable(flags *flag.FlagSet) string {
	var table strings.Builder
	table.WriteString("| Flag | Default | Purpose |\n| --- | --- | --- |\n")
	flags.VisitAll(func(f *flag.Flag) {
		fmt.Fprintf(&table, "| %s | %s | %s |\n", codeCell("-"+f.Name), defaultCell(f.DefValue), textCell(f.Usage))
	})
	return table.String()
}

func textCell(s string) string {
	return strings.NewReplacer("|", "\\|", "\r\n", "<br>", "\n", "<br>", "\r", "<br>").Replace(html.EscapeString(s))
}

// defaultCell links a repository-relative path default, so a renamed file fails the link check.
func defaultCell(s string) string {
	if isRepositoryPath(s) {
		return "[" + s + "](../" + s + ")"
	}
	return codeCell(s)
}

func isRepositoryPath(s string) bool {
	return strings.Contains(s, "/") && !strings.HasPrefix(s, "/") && !strings.Contains(s, "..") &&
		!strings.ContainsAny(s, " \t\r\n|`()[]<>")
}

func codeCell(s string) string {
	if s == "" || strings.ContainsAny(s, "`\r\n") {
		return "<code>" + textCell(s) + "</code>"
	}
	return "`" + strings.ReplaceAll(s, "|", "\\|") + "`"
}

func syncReference(flags *flag.FlagSet, mode string) error {
	data, err := os.ReadFile(guidePath)
	if err != nil {
		return err
	}
	guide := string(data)
	begin, end, err := referenceBounds(guide)
	if err != nil {
		return fmt.Errorf("%s: %w", guidePath, err)
	}
	table := flagTable(flags)
	old := guide[begin:end]
	if strings.HasSuffix(guide[:begin], "\r\n") {
		table = strings.ReplaceAll(table, "\n", "\r\n")
	}
	if old == table {
		return nil
	}
	if mode == docsCheck {
		return fmt.Errorf("%s: stale inventory flags; run make docs-update\n%s\n%s", guidePath,
			prefixLines(old, "-"), prefixLines(table, "+"))
	}
	return writeGuide(guide[:begin] + table + guide[end:])
}

func referenceBounds(guide string) (begin, end int, err error) {
	begin, end, offset := -1, -1, 0
	for line := range strings.SplitAfterSeq(guide, "\n") {
		switch strings.TrimRight(line, "\r\n") {
		case beginFlags:
			if begin >= 0 {
				return 0, 0, errors.New("duplicate opening inventory marker")
			}
			begin = offset + len(line)
		case endFlags:
			if end >= 0 {
				return 0, 0, errors.New("duplicate closing inventory marker")
			}
			end = offset
		}
		offset += len(line)
	}
	if begin < 0 || end < begin {
		return 0, 0, errors.New("expected one ordered pair of inventory flag markers")
	}
	return begin, end, nil
}

func prefixLines(s, prefix string) string {
	return prefix + strings.ReplaceAll(strings.TrimSuffix(s, "\n"), "\n", "\n"+prefix)
}

func writeGuide(contents string) error {
	info, err := os.Stat(guidePath)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("docs", ".inventory-reference-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err = f.WriteString(contents); err == nil {
		err = f.Chmod(info.Mode().Perm())
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), guidePath)
}
