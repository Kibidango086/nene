package shell

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

type diffLine struct {
	kind byte // ' ', '-', '+'
	text string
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

func myersDiff(a, b []string) []diffLine {
	n, m := len(a), len(b)
	max := n + m
	if max == 0 {
		return nil
	}
	offset := max
	v := make([]int, 2*max+2)
	var trace [][]int
	foundD := -1
	for d := 0; d <= max; d++ {
		snap := make([]int, len(v))
		copy(snap, v)
		trace = append(trace, snap)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[offset+k] = x
			if x >= n && y >= m {
				foundD = d
				break
			}
		}
		if foundD >= 0 {
			break
		}
	}
	var rev []diffLine
	x, y := n, m
	for d := foundD; d > 0; d-- {
		vprev := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && vprev[offset+k-1] < vprev[offset+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := vprev[offset+prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			x--
			y--
			rev = append(rev, diffLine{' ', a[x]})
		}
		if x == prevX {
			y--
			rev = append(rev, diffLine{'+', b[y]})
		} else {
			x--
			rev = append(rev, diffLine{'-', a[x]})
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		rev = append(rev, diffLine{' ', a[x]})
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

func unifiedDiff(nameA, nameB, aText, bText string, context int) (string, bool) {
	a := splitDiffLines(aText)
	b := splitDiffLines(bText)
	ops := myersDiff(a, b)
	changed := false
	for _, op := range ops {
		if op.kind != ' ' {
			changed = true
			break
		}
	}
	if !changed {
		return "", false
	}
	if context < 0 {
		context = 3
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- %s\n+++ %s\n", nameA, nameB)
	// Track old/new line numbers for each op (1-based next line).
	oldLine := make([]int, len(ops))
	newLine := make([]int, len(ops))
	oi, ni := 1, 1
	for i, op := range ops {
		oldLine[i], newLine[i] = oi, ni
		switch op.kind {
		case ' ':
			oi++
			ni++
		case '-':
			oi++
		case '+':
			ni++
		}
	}
	// Find hunk ranges.
	var hunks [][2]int
	for i := 0; i < len(ops); i++ {
		if ops[i].kind == ' ' {
			continue
		}
		start := i - context
		if start < 0 {
			start = 0
		}
		end := i + 1
		for end < len(ops) && end <= i+context {
			end++
		}
		// Expand end to cover context after last change in this hunk.
		lastChange := i
		j := i + 1
		for j < len(ops) {
			if ops[j].kind != ' ' {
				if j-lastChange <= 2*context+1 {
					lastChange = j
					j++
					continue
				}
				break
			}
			j++
		}
		end = lastChange + 1 + context
		if end > len(ops) {
			end = len(ops)
		}
		if len(hunks) > 0 && start <= hunks[len(hunks)-1][1] {
			if end > hunks[len(hunks)-1][1] {
				hunks[len(hunks)-1][1] = end
			}
		} else {
			hunks = append(hunks, [2]int{start, end})
		}
		i = lastChange
	}
	for _, h := range hunks {
		start, end := h[0], h[1]
		oldCount, newCount := 0, 0
		for i := start; i < end; i++ {
			switch ops[i].kind {
			case ' ':
				oldCount++
				newCount++
			case '-':
				oldCount++
			case '+':
				newCount++
			}
		}
		oldStart := 1
		newStart := 1
		if start < len(ops) {
			oldStart, newStart = oldLine[start], newLine[start]
		}
		if oldCount == 0 {
			oldStart--
		}
		if newCount == 0 {
			newStart--
		}
		fmt.Fprintf(&sb, "@@ -%s +%s @@\n", hunkRange(oldStart, oldCount), hunkRange(newStart, newCount))
		for i := start; i < end; i++ {
			sb.WriteByte(ops[i].kind)
			sb.WriteString(ops[i].text)
			sb.WriteByte('\n')
		}
	}
	return sb.String(), true
}

func hunkRange(start, count int) string {
	if count == 1 {
		return strconv.Itoa(start)
	}
	return fmt.Sprintf("%d,%d", start, count)
}

func (s *Shell) cmdDiff(_ context.Context, args []string, _ string) (string, string, int) {
	context := 3
	var files []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-u" || a == "--unified" {
			continue
		}
		if strings.HasPrefix(a, "-U") {
			if a == "-U" && i+1 < len(args) {
				i++
				context, _ = strconv.Atoi(args[i])
			} else if len(a) > 2 {
				context, _ = strconv.Atoi(a[2:])
			}
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		files = append(files, a)
	}
	if len(files) != 2 {
		return "", "usage: diff [-u] [-U N] FILE1 FILE2\n", 2
	}
	a, err := s.fs.ReadString(s.resolve(files[0]))
	if err != nil {
		return "", "diff: " + files[0] + ": " + err.Error() + "\n", 2
	}
	b, err := s.fs.ReadString(s.resolve(files[1]))
	if err != nil {
		return "", "diff: " + files[1] + ": " + err.Error() + "\n", 2
	}
	out, changed := unifiedDiff(files[0], files[1], a, b, context)
	if !changed {
		return "", "", 0
	}
	return out, "", 1
}
