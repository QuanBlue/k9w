package kube

// Ported from k8s.io/kubectl/pkg/describe (genericDescriber), Copyright The
// Kubernetes Authors, Apache License 2.0, and github.com/fatih/camelcase
// (MIT), which kubectl uses for the labels.

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// generic is kubectl's describer for any object without its own: metadata
// labels and annotations, then every field with Title Case labels.
func (d *describer) generic() {
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.unstructured(level0, d.obj, "",
		".metadata.managedFields", ".metadata.name", ".metadata.namespace", ".metadata.labels", ".metadata.annotations")
}

// unstructured is printUnstructuredContent.
func (d *describer) unstructured(level int, content map[string]any, skipPrefix string, skip ...string) {
	for _, field := range sortedKeys(content) {
		skipExpr := skipPrefix + "." + field
		if slices.Contains(skip, skipExpr) {
			continue
		}
		switch v := content[field].(type) {
		case map[string]any:
			d.w(level, "%s:\n", smartLabelFor(field))
			d.unstructured(level+1, v, skipExpr, skip...)
		case []any:
			d.w(level, "%s:\n", smartLabelFor(field))
			for _, child := range v {
				if m, ok := child.(map[string]any); ok {
					d.unstructured(level+1, m, skipExpr, skip...)
				} else {
					d.w(level+1, "%s\n", scalar(child))
				}
			}
		default:
			d.w(level, "%s:\t%s\n", smartLabelFor(field), scalar(v))
		}
		if d.truncated {
			return
		}
	}
}

var commonAcronyms = []string{"API", "URL", "UID", "GUID"}

// smartLabelFor turns a camelCase field name into Title Case words.
func smartLabelFor(field string) string {
	// Only names of letters and '-' are relabelled.
	if strings.IndexFunc(field, func(r rune) bool { return !unicode.IsLetter(r) && r != '-' }) != -1 {
		return field
	}
	parts := camelSplit(field)
	merged := make([]string, 0, len(parts))
	for i := 0; i < len(parts); i++ {
		part := parts[i]
		if i < len(parts)-1 {
			next := parts[i+1]
			// "CID" + "Rs" -> "CIDRs".
			allUpper := true
			for _, r := range part {
				if unicode.IsLetter(r) && !unicode.IsUpper(r) {
					allUpper = false
					break
				}
			}
			if len(part) >= 2 && allUpper && next != "" && unicode.IsUpper(rune(next[0])) {
				merged = append(merged, part+next)
				i++
				continue
			}
		}
		merged = append(merged, part)
	}
	result := make([]string, 0, len(merged))
	for _, part := range merged {
		if part == "_" {
			continue
		}
		if slices.Contains(commonAcronyms, strings.ToUpper(part)) {
			part = strings.ToUpper(part)
		} else if strings.ToLower(part) == part {
			part = titleWord(part)
		}
		result = append(result, part)
	}
	return strings.Join(result, " ")
}

// titleWord upper-cases the first letter, like cases.Title on one
// lower-case word.
func titleWord(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError {
		return s
	}
	return string(unicode.ToTitle(r)) + s[n:]
}

// camelSplit is camelcase.Split: runs of lower, upper, digit and other
// characters, with "PDFL"+"oader" fixed to "PDF"+"Loader".
func camelSplit(src string) []string {
	if !utf8.ValidString(src) {
		return []string{src}
	}
	var runs [][]rune
	last := 0
	for _, r := range src {
		class := 4
		switch {
		case unicode.IsLower(r):
			class = 1
		case unicode.IsUpper(r):
			class = 2
		case unicode.IsDigit(r):
			class = 3
		}
		if class == last && len(runs) > 0 {
			runs[len(runs)-1] = append(runs[len(runs)-1], r)
		} else {
			runs = append(runs, []rune{r})
		}
		last = class
	}
	for i := 0; i < len(runs)-1; i++ {
		if unicode.IsUpper(runs[i][0]) && unicode.IsLower(runs[i+1][0]) {
			runs[i+1] = append([]rune{runs[i][len(runs[i])-1]}, runs[i+1]...)
			runs[i] = runs[i][:len(runs[i])-1]
		}
	}
	out := make([]string, 0, len(runs))
	for _, r := range runs {
		if len(r) > 0 {
			out = append(out, string(r))
		}
	}
	return out
}
