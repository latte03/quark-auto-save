package notify

import (
	"fmt"
	"strings"
	"time"
)

// TitlePrefix is the common prefix of every built-in push title. MergeBatch
// strips it to build the combined title of a merged message.
const TitlePrefix = "【夸克自动转存】"

// Default message-merging windows. A push that arrives within Quiet of the
// previous one waits and leaves together; MaxWait caps how long the first
// buffered push can be held when new pushes keep arriving.
const (
	DefaultBatchQuiet   = 5 * time.Second
	DefaultBatchMaxWait = 30 * time.Second
)

// BatchItem is one pushable message queued for merging: the title it would
// have been pushed with and its body.
type BatchItem struct {
	Title   string
	Content string
}

// MergeBatch renders queued pushes as one message. One item is returned
// unchanged; several items with the same title keep that title and their
// bodies joined; mixed titles become a combined title such as
// "【夸克自动转存】下载完成×2、任务失败" and every titled block gets a
// "—— 标签 ——" heading, while summary items (bare TitlePrefix) appear without
// a heading, in arrival order.
func MergeBatch(items []BatchItem) (title, body string) {
	if len(items) == 0 {
		return "", ""
	}
	if len(items) == 1 {
		return items[0].Title, strings.TrimSpace(items[0].Content)
	}

	var b strings.Builder
	sameTitle := true
	for _, item := range items[1:] {
		if item.Title != items[0].Title {
			sameTitle = false
			break
		}
	}
	if sameTitle {
		title = items[0].Title
		if strings.TrimSpace(title) == "" {
			title = fmt.Sprintf("%s%d 条通知", TitlePrefix, len(items))
		}
		for index, item := range items {
			if index > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString(strings.TrimSpace(item.Content))
		}
		return title, b.String()
	}

	labels := make([]string, len(items))
	counts := map[string]int{}
	var order []string
	for index, item := range items {
		label := batchLabel(item.Title)
		labels[index] = label
		if label == "" {
			continue
		}
		if _, seen := counts[label]; !seen {
			order = append(order, label)
		}
		counts[label]++
	}
	parts := make([]string, 0, len(order))
	for _, label := range order {
		if counts[label] > 1 {
			parts = append(parts, fmt.Sprintf("%s×%d", label, counts[label]))
		} else {
			parts = append(parts, label)
		}
	}
	switch {
	case len(parts) > 0:
		title = TitlePrefix + strings.Join(parts, "、")
	case strings.TrimSpace(items[0].Title) != "":
		title = items[0].Title
	default:
		title = fmt.Sprintf("%s%d 条通知", TitlePrefix, len(items))
	}
	for index, item := range items {
		if index > 0 {
			b.WriteString("\n\n")
		}
		if labels[index] != "" {
			b.WriteString("—— " + labels[index] + " ——\n")
		}
		b.WriteString(strings.TrimSpace(item.Content))
	}
	return title, b.String()
}

// batchLabel extracts the event label of a push title: the part after
// TitlePrefix, or the whole title when it uses another prefix. The bare
// TitlePrefix (run summary) has no label.
func batchLabel(title string) string {
	title = strings.TrimSpace(title)
	if title == "" || title == TitlePrefix {
		return ""
	}
	if rest := strings.TrimPrefix(title, TitlePrefix); rest != title {
		return strings.TrimSpace(rest)
	}
	return title
}
