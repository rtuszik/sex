package rex

const (
	horizontal = "horizontal"
	vertical   = "vertical"
)

type blockOptions struct {
	Cwd          string `json:"cwd,omitempty"`
	InitialInput string `json:"initial_input,omitempty"`
}

type block struct {
	Flavor  string       `json:"flavor"`
	Options blockOptions `json:"options"`
}

type split struct {
	Direction string  `json:"direction"`
	Ratio     float64 `json:"ratio"`
	Before    node    `json:"before"`
	After     node    `json:"after"`
}

type node struct {
	Block *block `json:"block,omitempty"`
	Split *split `json:"split,omitempty"`
}

// ValidLayout reports whether name is a tmux layout that sex can build.
func ValidLayout(name string) bool {
	switch name {
	case "", "even-horizontal", "even-vertical", "main-horizontal", "main-vertical", "tiled":
		return true
	}
	return false
}

// arrange keeps the panes in order, so block IDs come back in pane order.
func arrange(panes []node, layout string) node {
	switch layout {
	case "even-vertical":
		return chain(panes, vertical)
	case "main-vertical":
		return mainAnd(panes, horizontal, vertical)
	case "main-horizontal":
		return mainAnd(panes, vertical, horizontal)
	case "tiled":
		return tiled(panes)
	}
	return chain(panes, horizontal)
}

// chain gives each pane the same share of the space.
func chain(panes []node, direction string) node {
	if len(panes) == 1 {
		return panes[0]
	}
	return node{Split: &split{
		Direction: direction,
		Ratio:     1 / float64(len(panes)),
		Before:    panes[0],
		After:     chain(panes[1:], direction),
	}}
}

func mainAnd(panes []node, direction, rest string) node {
	if len(panes) == 1 {
		return panes[0]
	}
	return node{Split: &split{Direction: direction, Ratio: 0.5, Before: panes[0], After: chain(panes[1:], rest)}}
}

// tiled uses tmux's grid: rows grow first, then columns.
func tiled(panes []node) node {
	rows, cols := 1, 1
	for rows*cols < len(panes) {
		rows++
		if rows*cols < len(panes) {
			cols++
		}
	}
	var grid []node
	for i := 0; i < len(panes); i += cols {
		grid = append(grid, chain(panes[i:min(i+cols, len(panes))], horizontal))
	}
	return chain(grid, vertical)
}
