package metadata

import "strings"

// minPrintableRun 是可打印片段的长度下限。
const minPrintableRun = 4

// extractPrintable 从原始字节中提取连续可打印 ASCII 片段，用 "\n" 连接。
// 结果最多 maxChars 个字符；没有片段时返回空串。
func extractPrintable(b []byte, maxChars int) string {
	if maxChars <= 0 {
		maxChars = defaultPrintableLimit
	}
	var runs []string
	start := -1
	flush := func(end int) {
		if start < 0 {
			return
		}
		if end-start >= minPrintableRun {
			runs = append(runs, string(b[start:end]))
		}
		start = -1
	}
	for i, c := range b {
		if c >= 0x20 && c <= 0x7E {
			if start < 0 {
				start = i
			}
			continue
		}
		flush(i)
	}
	flush(len(b))

	if len(runs) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, run := range runs {
		if sb.Len() > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(run)
		if sb.Len() >= maxChars {
			break
		}
	}
	out := sb.String()
	if len(out) > maxChars {
		out = out[:maxChars]
	}
	return out
}
