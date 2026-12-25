package tool

import (
	"fmt"
	"strings"
)

// unifiedDiff returns a compact unified diff (3 lines of context, capped) for
// edit/write tool replies, so the model can see what changed without re-reading.
func unifiedDiff(name, before, after string) string {
	if before == after {
		return ""
	}
	a := splitDiffLines(before)
	b := splitDiffLines(after)
	if len(a)+len(b) > 4000 {
		return fmt.Sprintf("--- %s\n+++ %s\n(file changed: %d → %d lines; diff too large to show)\n", name, name, len(a), len(b))
	}
	// LCS table (lines are typically small; capped above).
	m, n := len(a), len(b)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	type op struct {
		kind byte
		text string
	}
	var ops []op
	i, j := 0, 0
	for i < m && j < n {
		if a[i] == b[j] {
			ops = append(ops, op{' ', a[i]})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			ops = append(ops, op{'-', a[i]})
			i++
		} else {
			ops = append(ops, op{'+', b[j]})
			j++
		}
	}
	for i < m {
		ops = append(ops, op{'-', a[i]})
		i++
	}
	for j < n {
		ops = append(ops, op{'+', b[j]})
		j++
	}
	// Build hunks with 3 lines of context.
	const ctxLines = 3
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- %s\n+++ %s\n", name, name)
	oldLine, newLine := 1, 1
	oldNums := make([]int, len(ops))
	newNums := make([]int, len(ops))
	for k, o := range ops {
		oldNums[k], newNums[k] = oldLine, newLine
		switch o.kind {
		case ' ':
			oldLine++
			newLine++
		case '-':
			oldLine++
		case '+':
			newLine++
		}
	}
	shown := 0
	for k := 0; k < len(ops); {
		if ops[k].kind == ' ' {
			k++
			continue
		}
		start := k - ctxLines
		if start < 0 {
			start = 0
		}
		// extend hunk over changes within 2*ctx of each other
		end := k
		for end < len(ops) {
			if ops[end].kind != ' ' {
				end++
				continue
			}
			look := end
			for look < len(ops) && ops[look].kind == ' ' && look-end <= 2*ctxLines {
				look++
			}
			if look < len(ops) && look-end <= 2*ctxLines && ops[look].kind != ' ' {
				end = look
				continue
			}
			break
		}
		hunkEnd := end + ctxLines
		if hunkEnd > len(ops) {
			hunkEnd = len(ops)
		}
		oldCount, newCount := 0, 0
		for x := start; x < hunkEnd; x++ {
			switch ops[x].kind {
			case ' ':
				oldCount++
				newCount++
			case '-':
				oldCount++
			case '+':
				newCount++
			}
		}
		fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", oldNums[start], oldCount, newNums[start], newCount)
		for x := start; x < hunkEnd; x++ {
			if shown >= 80 {
				sb.WriteString("... [diff truncated]\n")
				return sb.String()
			}
			sb.WriteByte(ops[x].kind)
			sb.WriteString(ops[x].text)
			sb.WriteByte('\n')
			shown++
		}
		k = hunkEnd
	}
	return sb.String()
}

func splitDiffLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}
