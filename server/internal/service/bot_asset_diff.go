package service

import (
	"fmt"
	"strings"
)

// computeBotAssetDiff returns a compact line-based unified diff between the
// previous and next content. Identical content produces an empty string.
func computeBotAssetDiff(oldContent, newContent string) string {
	if oldContent == newContent {
		return ""
	}
	oldLines := splitDiffLines(oldContent)
	newLines := splitDiffLines(newContent)
	ops := lcsDiffOps(oldLines, newLines)

	var sb strings.Builder
	sb.WriteString("--- a\n+++ b\n")
	for _, op := range ops {
		switch op.kind {
		case ' ':
			sb.WriteString(" ")
			sb.WriteString(op.line)
			sb.WriteString("\n")
		case '-':
			sb.WriteString("-")
			sb.WriteString(op.line)
			sb.WriteString("\n")
		case '+':
			sb.WriteString("+")
			sb.WriteString(op.line)
			sb.WriteString("\n")
		}
	}
	return sb.String()
}

func splitDiffLines(s string) []string {
	if s == "" {
		return nil
	}
	trimmed := strings.TrimSuffix(s, "\n")
	return strings.Split(trimmed, "\n")
}

type diffOp struct {
	kind byte
	line string
}

// lcsDiffOps computes a minimal-ish line diff via LCS dynamic programming.
// Asset contents are bounded (<= 64KB) so O(n*m) is acceptable here; when the
// line count is very large fall back to a prefix/suffix summary to bound
// memory.
func lcsDiffOps(a, b []string) []diffOp {
	const maxCells = 4_000_000
	if len(a)*len(b) > maxCells {
		return simpleDiffOps(a, b)
	}
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	out := make([]diffOp, 0, n+m)
	i, j := 0, 0
	for i < n && j < m {
		if a[i] == b[j] {
			out = append(out, diffOp{' ', a[i]})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			out = append(out, diffOp{'-', a[i]})
			i++
		} else {
			out = append(out, diffOp{'+', b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, diffOp{'-', a[i]})
	}
	for ; j < m; j++ {
		out = append(out, diffOp{'+', b[j]})
	}
	return out
}

func simpleDiffOps(a, b []string) []diffOp {
	out := make([]diffOp, 0, len(a)+len(b))
	for _, line := range a {
		out = append(out, diffOp{'-', line})
	}
	for _, line := range b {
		out = append(out, diffOp{'+', line})
	}
	return out
}

// UnifiedDiffSnippet returns a diff string suitable for API responses. It is
// the same output as computeBotAssetDiff; exposed for tests and callers that
// only need the diff between two stored versions.
func UnifiedDiffSnippet(oldContent, newContent string) string {
	if oldContent == newContent {
		return ""
	}
	return fmt.Sprintf("%s", computeBotAssetDiff(oldContent, newContent))
}
