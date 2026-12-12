package gitsync

import "strings"

// lineDiff is a unified-style diff of two texts with two lines of context.
// It is for people to read, not to apply.
func lineDiff(a, b string) string {
	x, y := splitLines(a), splitLines(b)
	// Longest common subsequence table.
	lcs := make([][]int, len(x)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(y)+1)
	}
	for i := len(x) - 1; i >= 0; i-- {
		for j := len(y) - 1; j >= 0; j-- {
			if x[i] == y[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	type line struct {
		op   byte
		text string
	}
	var ls []line
	i, j := 0, 0
	for i < len(x) && j < len(y) {
		switch {
		case x[i] == y[j]:
			ls = append(ls, line{' ', x[i]})
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			ls = append(ls, line{'-', x[i]})
			i++
		default:
			ls = append(ls, line{'+', y[j]})
			j++
		}
	}
	for ; i < len(x); i++ {
		ls = append(ls, line{'-', x[i]})
	}
	for ; j < len(y); j++ {
		ls = append(ls, line{'+', y[j]})
	}
	const context = 2
	keep := make([]bool, len(ls))
	for k, l := range ls {
		if l.op == ' ' {
			continue
		}
		for d := -context; d <= context; d++ {
			if k+d >= 0 && k+d < len(ls) {
				keep[k+d] = true
			}
		}
	}
	var out strings.Builder
	skipping := false
	for k, l := range ls {
		if !keep[k] {
			skipping = true
			continue
		}
		if skipping {
			out.WriteString("  …\n")
			skipping = false
		}
		out.WriteString(string(l.op) + " " + l.text + "\n")
	}
	return strings.TrimRight(out.String(), "\n")
}

func splitLines(s string) []string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
