package registry

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

const identifier = `[A-Za-z_$][\w$]*`

var (
	declarations = regexp.MustCompile(`(?m)(?:^|[;}]\s*)[\t ]*export\s+(?:(?:default|declare|async|abstract)\s+)*(?:const|let|var|function\s*\*?|class|type|interface|enum|namespace)\s+(` + identifier + `)\b`)
	exportLists  = regexp.MustCompile(`(?m)(?:^|[;}]\s*)[\t ]*export\s+(?:type\s+)?\{([^}]*)\}`)
	exportEntry  = regexp.MustCompile(`^(?:type\s+)?(` + identifier + `)(?:\s+as\s+(` + identifier + `))?$`)
	defaultName  = regexp.MustCompile(`(?m)^\s*export\s+default\s+(` + identifier + `)[\t ]*(?:;|$)`)
	namespaceOut = regexp.MustCompile(`(?m)^\s*export\s+(?:type\s+)?\*\s+as\s+(` + identifier + `)\s+from\b`)
	// Mask literals and comments so embedded snippets cannot look like exports.
	literalsAndComments = regexp.MustCompile("(?s)\"(?:\\\\.|[^\"\\\\])*\"|'(?:\\\\.|[^'\\\\])*'|`(?:\\\\.|[^`\\\\])*`|//[^\r\n]*|/\\*.*?\\*/")
)

func Exports(files []File) []string {
	symbols := make(map[string]bool)
	for _, file := range files {
		switch strings.ToLower(path.Ext(file.Path)) {
		case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".mts", ".cjs", ".cts":
		default:
			continue
		}
		source := literalsAndComments.ReplaceAllStringFunc(file.Content, func(s string) string {
			return strings.Map(func(r rune) rune {
				if r == '\n' || r == '\r' {
					return r
				}
				return ' '
			}, s)
		})
		for _, pattern := range []*regexp.Regexp{declarations, defaultName, namespaceOut} {
			for _, match := range pattern.FindAllStringSubmatch(source, -1) {
				switch match[1] {
				case "async", "class", "false", "function", "null", "true":
				default:
					symbols[match[1]] = true
				}
			}
		}
		for _, list := range exportLists.FindAllStringSubmatch(source, -1) {
			for entry := range strings.SplitSeq(list[1], ",") {
				match := exportEntry.FindStringSubmatch(strings.TrimSpace(entry))
				if match == nil {
					continue
				}
				name := match[1]
				if match[2] != "" && match[2] != "default" {
					name = match[2]
				}
				symbols[name] = true
			}
		}
	}
	names := make([]string, 0, len(symbols))
	for name := range symbols {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
