package reader

import (
	"strconv"

	"github.com/abiriadev/ggpdf"
)

// node is an entry of the outline as the sidebar's tree shows it: keyed by
// where it is in the outline, as titles repeat.
type node struct {
	key    string
	title  string
	target ggpdf.Target
	uri    string
	kids   []node
}

// nodes are the outline's items under the key of their parent, "" for the
// top.
func nodes(items []ggpdf.OutlineItem, parent string) []node {
	if len(items) == 0 {
		return nil
	}
	out := make([]node, len(items))
	for i, item := range items {
		key := strconv.Itoa(i)
		if parent != "" {
			key = parent + "." + key
		}
		out[i] = node{key: key, title: item.Title, target: item.Target, uri: item.URI, kids: nodes(item.Children, key)}
	}
	return out
}
