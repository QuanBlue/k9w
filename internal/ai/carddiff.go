package ai

import (
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/QuanBlue/k9w/internal/kube"
)

// maxDiffCells bounds the comparison of two documents.
const maxDiffCells = 4 << 20

// ShortDiff is the change of an apply card for a message: the lines that differ,
// "-" and "+" first, with the parent keys that locate them, and credentials
// replaced. more is how many lines did not fit in limit. hidden: credentials
// differ, which the lines cannot show.
func (c Card) ShortDiff(limit int) (lines []string, more int, hidden bool) {
	before, ok1 := diffLines(c.Before)
	after, ok2 := diffLines(c.After)
	if !ok1 || !ok2 {
		return nil, 0, c.Before != c.After
	}
	ops := diffOps(before, after)
	var shown []string // parents already printed, by document
	for _, op := range ops {
		doc := after
		if op.sign == '-' {
			doc = before
		}
		parents := parentsOf(doc, op.line)
		same := 0
		for same < len(parents) && same < len(shown) && parents[same] == shown[same] {
			same++
		}
		for _, p := range parents[same:] {
			lines = append(lines, "  "+p)
		}
		lines = append(lines, string(op.sign)+" "+doc[op.line])
		shown = parents
	}
	if len(ops) == 0 {
		return nil, 0, c.Before != c.After
	}
	if len(lines) > limit {
		more = len(lines) - limit
		lines = lines[:limit]
	}
	return lines, more, false
}

// diffLines is the document without what k9w adds for its own checks and with
// credentials replaced.
func diffLines(doc string) ([]string, bool) {
	var o kube.Object
	if doc == "" || yaml.Unmarshal([]byte(doc), &o) != nil || o == nil {
		return nil, false
	}
	if meta, _ := o["metadata"].(map[string]any); meta != nil {
		delete(meta, "generation")
		delete(meta, "resourceVersion")
	}
	RedactObject(map[string]any(o))
	out, err := kube.ToYAML(o)
	if err != nil {
		return nil, false
	}
	return strings.Split(strings.TrimRight(Redact(out), "\n"), "\n"), true
}

type diffOp struct {
	sign byte
	line int // in the document of the sign
}

// diffOps lists the removed and added lines, in order (longest common
// subsequence between the common start and end).
func diffOps(a, b []string) []diffOp {
	lo := 0
	for lo < len(a) && lo < len(b) && a[lo] == b[lo] {
		lo++
	}
	ea, eb := len(a), len(b)
	for ea > lo && eb > lo && a[ea-1] == b[eb-1] {
		ea--
		eb--
	}
	var out []diffOp
	n, m := ea-lo, eb-lo
	if (n+1)*(m+1) > maxDiffCells {
		for i := lo; i < ea; i++ {
			out = append(out, diffOp{'-', i})
		}
		for j := lo; j < eb; j++ {
			out = append(out, diffOp{'+', j})
		}
		return out
	}
	lcs := make([]int32, (n+1)*(m+1))
	at := func(i, j int) int { return i*(m+1) + j }
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[lo+i] == b[lo+j] {
				lcs[at(i, j)] = lcs[at(i+1, j+1)] + 1
			} else {
				lcs[at(i, j)] = max(lcs[at(i+1, j)], lcs[at(i, j+1)])
			}
		}
	}
	for i, j := 0, 0; i < n || j < m; {
		switch {
		case i < n && j < m && a[lo+i] == b[lo+j]:
			i++
			j++
		case j == m || (i < n && lcs[at(i+1, j)] >= lcs[at(i, j+1)]):
			out = append(out, diffOp{'-', lo + i})
			i++
		default:
			out = append(out, diffOp{'+', lo + j})
			j++
		}
	}
	return out
}

func indentOf(s string) int { return len(s) - len(strings.TrimLeft(s, " ")) }

// parentsOf are the lines above line that hold it. An item of a list that is not
// led by its name gets the name as a comment.
func parentsOf(doc []string, line int) []string {
	var out []string
	depth := indentOf(doc[line])
	listItem := strings.HasPrefix(strings.TrimLeft(doc[line], " "), "- ")
	for i := line - 1; i >= 0 && (depth > 0 || listItem); i-- {
		if doc[i] == "" {
			continue
		}
		in := indentOf(doc[i])
		text := strings.TrimLeft(doc[i], " ")
		item := strings.HasPrefix(text, "- ")
		// "key:" and the "- " of its list may stand in the same column.
		if in > depth || (in == depth && (!listItem || item)) {
			continue
		}
		out = append(out, doc[i]+itemName(doc, i, item))
		depth, listItem = in, item
	}
	for l, r := 0, len(out)-1; l < r; l, r = l+1, r-1 {
		out[l], out[r] = out[r], out[l]
	}
	return out
}

func itemName(doc []string, i int, item bool) string {
	if !item || strings.HasPrefix(strings.TrimLeft(doc[i], " "), "- name:") {
		return ""
	}
	in := indentOf(doc[i]) + 2
	for _, l := range doc[i+1:] {
		d := indentOf(l)
		if l != "" && d < in {
			break
		}
		if name, ok := strings.CutPrefix(strings.TrimLeft(l, " "), "name: "); ok && d == in {
			return "  # " + name
		}
	}
	return ""
}
