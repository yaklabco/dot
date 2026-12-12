package pretty

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	"github.com/yaklabco/dot/internal/cli/terminal"
)

// Pager handles paginated output for long content.
type Pager struct {
	width    int
	output   io.Writer
	pageSize int
}

// PagerConfig holds configuration for the pager.
type PagerConfig struct {
	// Width limits each rendered line in terminal cells. Zero detects the terminal.
	Width int
	// PageSize is the number of lines per page (0 = auto-detect from terminal height)
	PageSize int
	// Output is where paginated content is written
	Output io.Writer
}

// DefaultPagerConfig returns sensible defaults for pagination.
func DefaultPagerConfig() PagerConfig {
	return PagerConfig{
		PageSize: GetTerminalHeight() - 2, // Leave room for prompt
		Output:   os.Stdout,
	}
}

// NewPager creates a new pager with the given configuration.
func NewPager(config PagerConfig) *Pager {
	pageSize := config.PageSize
	if pageSize <= 0 {
		pageSize = GetTerminalHeight() - 2
	}

	if config.PageSize > 0 {
		pageSize = max(5, pageSize)
	}
	pageSize = max(1, min(GetTerminalHeight()-2, pageSize))
	width := config.Width
	if width <= 0 || width > GetTerminalWidth() {
		width = GetTerminalWidth()
	}
	return &Pager{
		width:    width,
		output:   config.Output,
		pageSize: pageSize,
	}
}

// Page displays content with pagination if in an interactive terminal.
// If not interactive (piped or redirected), content is displayed without pagination.
// Supports spacebar/Enter for next page, up/down arrows for line scrolling, and 'q' to quit.
func (p *Pager) Page(content string) error {
	// If not interactive (piped output or not a terminal), just print everything
	if !terminal.IsInteractive() {
		_, err := fmt.Fprint(p.output, content)
		return err
	}

	lines := p.rows(content)
	// Account for soft wraps before deciding whether the page fits.
	if len(lines) <= p.pageSize {
		_, err := fmt.Fprint(p.output, content)
		return err
	}

	// Interactive pagination with keyboard controls
	return p.pageInteractive(lines)
}

func (p *Pager) rows(content string) []string {
	content = strings.TrimSuffix(strings.ReplaceAll(content, "\t", "    "), "\n")
	return strings.Split(ansi.Hardwrap(content, p.width, true), "\n")
}

// pageInteractive handles interactive pagination with keyboard controls.
func (p *Pager) pageInteractive(lines []string) error {
	position := 0
	maxPos := len(lines)

	for position < maxPos {
		// Calculate end position for current view
		end := position + p.pageSize
		if end > maxPos {
			end = maxPos
		}

		// Display current page
		pageContent := strings.Join(lines[position:end], "\n")
		fmt.Fprint(p.output, pageContent)

		// Show status line
		remaining := maxPos - end
		if remaining > 0 {
			p.showStatusLine(position, end, maxPos)

			// Get next action from user
			action := p.getKeyPress()

			// Clear status line completely (moves cursor back and erases the 2 lines of status)
			p.clearStatusLine()

			switch action {
			case actionQuit:
				return nil
			case actionPageDown:
				position = end
			case actionLineDown:
				if position < maxPos-p.pageSize {
					position++
				} else {
					// Can't scroll down further, treat as page down
					position = end
				}
			case actionLineUp:
				if position > 0 {
					position--
				}
				// If can't scroll up, just stay at current position
			}
		} else {
			// Last page, just display and exit
			fmt.Fprintln(p.output)
			break
		}
	}

	return nil
}

// Action represents user input action
type pagerAction int

const (
	actionQuit pagerAction = iota
	actionPageDown
	actionLineUp
	actionLineDown
)

// clearStatusLine clears the status line without leaving blank lines.
func (p *Pager) clearStatusLine() {
	// Clear the blank line and prompt without erasing the last content row.
	fmt.Fprint(p.output, "\r\033[1A\033[J")
}

func (p *Pager) showStatusLine(start, end, total int) {
	label := fmt.Sprintf("[%d-%d/%d %d%%]", start+1, end, total, (end*100)/total)
	status := label + " Space/Enter: page down | ↑↓: scroll | q: quit"
	if ansi.StringWidth(status) > p.width {
		status = label + " Space: next | q: quit"
	}
	if ansi.StringWidth(status) > p.width {
		status = "q: quit | Space: next"
	}
	fmt.Fprint(p.output, "\n\n", Dim(ansi.Truncate(status, p.width, "")))
}

// getKeyPress reads a single keypress from stdin in raw mode.
func (p *Pager) getKeyPress() pagerAction {
	// Get file descriptor for stdin
	fd := terminal.FdInt(os.Stdin.Fd())

	// Save current terminal state
	oldState, err := term.MakeRaw(fd)
	if err != nil {
		// Fallback to Enter-only mode if raw mode fails
		return actionPageDown
	}
	defer term.Restore(fd, oldState)

	// Read single key
	buf := make([]byte, 3)
	n, err := os.Stdin.Read(buf)
	if err != nil || n == 0 {
		return actionPageDown
	}

	// Truncate buffer to actual bytes read for safe indexing
	input := buf[:n]

	return keyAction(input)
}

func keyAction(input []byte) pagerAction {
	switch input[0] {
	case 'q', 'Q', 3, 4:
		return actionQuit
	}
	// Handle arrow key escape sequences: ESC [ [A-D]
	if len(input) >= 3 && input[0] == 27 && input[1] == 91 {
		switch input[2] {
		case 65: // Up arrow
			return actionLineUp
		case 66: // Down arrow
			return actionLineDown
		}
	}

	return actionPageDown
}

// PageLines is a convenience method for paging a slice of strings.
func (p *Pager) PageLines(lines []string) error {
	return p.Page(strings.Join(lines, "\n"))
}
