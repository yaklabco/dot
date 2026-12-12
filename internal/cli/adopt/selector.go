// Package adopt provides interactive file adoption.
//
// This file contains Bubble Tea UI code which is excluded from coverage
// requirements as interactive terminal UI cannot be reliably unit tested.
package adopt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/alecthomas/chroma/v2/quick"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaklabco/dot/internal/domain"
)

var errSelectionCancelled = errors.New("adoption cancelled")

// ArrowSelector provides an arrow-key based multi-select interface.
type ArrowSelector struct {
	input     io.Reader
	output    io.Writer
	fs        domain.FS
	configDir string
	dryRun    bool
}

// NewArrowSelector creates a new arrow-key selector.
func NewArrowSelector(input io.Reader, output io.Writer, fs domain.FS, configDir string) *ArrowSelector {
	return &ArrowSelector{
		input:     input,
		output:    output,
		fs:        fs,
		configDir: configDir,
	}
}

// bubbleModel represents the Bubble Tea model for the selector.
type bubbleModel struct {
	items       []string
	cursor      int
	selected    map[int]bool
	viewportTop int
	height      int
	width       int
	quitting    bool
	confirmed   bool
	original    []int // Candidate indices before filtering
	ignoreErr   error
	ignored     []string
	dryRun      bool
	viewRows    []string
	viewTop     int
	viewModal   bool               // Whether view modal is open
	viewContent string             // Content to show in modal
	candidates  []DotfileCandidate // Original candidates
	fs          domain.FS          // Filesystem for operations
	configDir   string             // Config directory
}

type viewContentMsg struct {
	content string
}

// Init initializes the Bubble Tea model.
func (m bubbleModel) Init() tea.Cmd {
	return tea.WindowSize()
}

// Update handles messages and updates the model state.
func (m bubbleModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		return m.handleKeyMsg(msg)
	case tea.MouseMsg:
		return m.handleMouseMsg(msg)
	case tea.WindowSizeMsg:
		return m.handleWindowSizeMsg(msg)
	case viewContentMsg:
		return m.handleViewContentMsg(msg)
	}
	return m, nil
}

// handleKeyMsg processes keyboard input.
func (m bubbleModel) handleKeyMsg(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Handle modal ESC first
	if m.viewModal && (msg.String() == "esc" || msg.String() == "q") {
		m.viewModal = false
		return m, nil
	}

	// Check for quit keys
	if cmd := m.handleQuitKeys(msg); cmd != nil {
		return m, cmd
	}

	if m.viewModal {
		page := m.previewHeight()
		switch msg.String() {
		case "down", "j":
			m.scrollPreview(1)
		case "up", "k":
			m.scrollPreview(-1)
		case "pgdown", " ":
			m.scrollPreview(page)
		case "pgup":
			m.scrollPreview(-page)
		case "home":
			m.viewTop = 0
		case "end":
			m.scrollPreview(len(m.viewRows))
		}
		return m, nil
	}
	m.handleNavigationKeys(msg)
	cmd := m.handleActionKeys(msg)
	return m, cmd
}

// handleQuitKeys processes quit and confirm keys.
func (m *bubbleModel) handleQuitKeys(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "ctrl+c":
		m.quitting = true
		return tea.Quit
	case "q", "esc":
		if !m.viewModal {
			m.quitting = true
			return tea.Quit
		}
	case "enter":
		if !m.viewModal {
			m.quitting = true
			m.confirmed = true
			return tea.Quit
		}
	}
	return nil
}

// handleNavigationKeys processes arrow keys for cursor movement.
func (m *bubbleModel) handleNavigationKeys(msg tea.KeyMsg) {
	switch msg.String() {
	case "up":
		m.moveToPreviousRow()
		m.updateViewport()
	case "down":
		m.moveToNextRow()
		m.updateViewport()
	case "left":
		m.moveToPreviousColumn()
		m.updateViewport()
	case "right":
		m.moveToNextColumn()
		m.updateViewport()
	}
}

// handleActionKeys processes action keys (select, ignore, view).
func (m *bubbleModel) handleActionKeys(msg tea.KeyMsg) tea.Cmd {
	if len(m.items) == 0 {
		return nil
	}
	switch msg.String() {
	case " ":
		if m.selected[m.cursor] {
			delete(m.selected, m.cursor)
		} else {
			m.selected[m.cursor] = true
		}
	case "a", "A":
		for i := range m.items {
			m.selected[i] = true
		}
	case "n", "N":
		m.selected = make(map[int]bool)
	case "i", "I":
		return m.ignoreItem(m.cursor)
	case "?":
		m.showPreview("Arrows or wheel   navigate\nSpace or click    toggle selection\na / n             select all / none\nv or right-click  preview and metadata\ni                 ignore this path\nEnter             review selection\nq or Esc          cancel")
	case "v", "V":
		return m.viewItem(m.cursor)
	}
	return nil
}

// handleMouseMsg processes mouse input.
func (m bubbleModel) handleMouseMsg(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.viewModal {
		switch msg.Type {
		case tea.MouseWheelUp:
			m.scrollPreview(-3)
		case tea.MouseWheelDown:
			m.scrollPreview(3)
		}
		return m, nil
	}

	switch msg.Type {
	case tea.MouseLeft:
		return m.handleLeftClick(msg)
	case tea.MouseRight:
		return m.handleRightClick(msg)
	case tea.MouseWheelUp:
		m.scrollRows(-3)
	case tea.MouseWheelDown:
		m.scrollRows(3)
	}

	return m, nil
}

// handleLeftClick processes left mouse button clicks.
func (m bubbleModel) handleLeftClick(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	// ONLY handle the actual button press, not motion with button held
	if msg.Action != tea.MouseActionPress {
		return m, nil
	}

	// Left click: move cursor and toggle selection
	if idx := m.getItemIndexFromMouse(msg.X, msg.Y); idx >= 0 {
		m.cursor = idx
		m.updateViewport()
		// Toggle selection
		if m.selected[m.cursor] {
			delete(m.selected, m.cursor)
		} else {
			m.selected[m.cursor] = true
		}
	}

	return m, nil
}

// handleRightClick processes right mouse button clicks.
func (m bubbleModel) handleRightClick(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	// ONLY handle the actual button press, not motion with button held
	if msg.Action != tea.MouseActionPress {
		return m, nil
	}

	// Right click: move cursor and open view modal
	if idx := m.getItemIndexFromMouse(msg.X, msg.Y); idx >= 0 {
		m.cursor = idx
		m.updateViewport()
		return m, m.viewItem(m.cursor)
	}

	return m, nil
}

func (m *bubbleModel) scrollRows(delta int) {
	cols, rows := m.getGridLayout()
	top := min(max(0, m.viewportTop/cols+delta), max(0, rows-m.visibleRows()))
	m.viewportTop = top * cols
	last := min(len(m.items), m.viewportTop+m.visibleRows()*cols)
	m.cursor = max(m.viewportTop, min(m.cursor, last-1))
}

// handleWindowSizeMsg processes terminal resize events.
func (m bubbleModel) handleWindowSizeMsg(msg tea.WindowSizeMsg) (tea.Model, tea.Cmd) {
	m.height = msg.Height
	m.width = msg.Width
	if m.viewModal {
		m.wrapPreview()
	}
	m.updateViewport()
	return m, nil
}

// handleViewContentMsg displays the view modal with content.
func (m bubbleModel) handleViewContentMsg(msg viewContentMsg) (tea.Model, tea.Cmd) {
	m.showPreview(msg.content)
	return m, nil
}

// Remove rows synchronously so a key press cannot act on a pending removal.
// Keep the original candidate index for the caller's grouping step.
func (m *bubbleModel) ignoreItem(idx int) tea.Cmd {
	if idx < 0 || idx >= len(m.candidates) {
		return nil
	}
	pattern := m.candidates[idx].RelPath
	if pattern == "" {
		pattern = filepath.Base(m.candidates[idx].Path)
	}
	if !m.dryRun {
		if err := AppendToGlobalDotignore(context.Background(), m.fs, m.configDir, pattern); err != nil {
			m.ignoreErr = err
			m.quitting = true
			return tea.Quit
		}
	}
	m.ignored = append(m.ignored, pattern)
	m.items = slices.Delete(m.items, idx, idx+1)
	m.candidates = slices.Delete(m.candidates, idx, idx+1)
	m.original = slices.Delete(m.original, idx, idx+1)
	for i := idx; i < len(m.items); i++ {
		if m.selected[i+1] {
			m.selected[i] = true
		} else {
			delete(m.selected, i)
		}
	}
	delete(m.selected, len(m.items))
	m.cursor = max(0, min(m.cursor, len(m.items)-1))
	if len(m.items) == 0 {
		m.quitting = true
		m.confirmed = true
		return tea.Quit
	}
	m.updateViewport()
	return nil
}

// viewItem loads and displays the item's details in a modal.
func (m bubbleModel) viewItem(idx int) tea.Cmd {
	if idx < 0 || idx >= len(m.candidates) {
		return nil
	}

	candidate := m.candidates[idx]

	return func() tea.Msg {
		ctx := context.Background()
		content := m.buildViewContent(ctx, candidate)
		return viewContentMsg{content: content}
	}
}

// buildViewContent creates the content string for the view modal.
func (m bubbleModel) buildViewContent(ctx context.Context, candidate DotfileCandidate) string {
	var b strings.Builder

	// Header with file info
	b.WriteString(fmt.Sprintf("Path: %s\n", candidate.Path))
	b.WriteString(fmt.Sprintf("Type: %s\n", map[bool]string{true: "Directory", false: "File"}[candidate.IsDir]))
	b.WriteString(fmt.Sprintf("Size: %s\n", formatSize(candidate.Size)))
	b.WriteString(fmt.Sprintf("Category: %s\n", candidate.Category))
	b.WriteString(fmt.Sprintf("Modified: %s\n", candidate.ModTime.Format("2006-01-02 15:04:05")))
	b.WriteString("\n")

	// Content
	if candidate.IsDir {
		// List directory contents
		entries, err := m.fs.ReadDir(ctx, candidate.Path)
		if err != nil {
			b.WriteString(fmt.Sprintf("Error reading directory: %v\n", err))
		} else {
			b.WriteString(fmt.Sprintf("Contents (%d items):\n", len(entries)))
			b.WriteString("\n")

			// Limit to first 50 entries
			maxEntries := len(entries)
			if maxEntries > 50 {
				maxEntries = 50
			}

			for i := 0; i < maxEntries; i++ {
				entry := entries[i]
				info, err := m.fs.Stat(ctx, filepath.Join(candidate.Path, entry.Name()))
				if err != nil {
					continue
				}

				typeIndicator := ""
				if entry.IsDir() {
					typeIndicator = "/"
				}

				b.WriteString(fmt.Sprintf("  %-40s %10s\n",
					entry.Name()+typeIndicator,
					formatSize(info.Size()),
				))
			}

			if len(entries) > 50 {
				b.WriteString(fmt.Sprintf("\n  ... and %d more items\n", len(entries)-50))
			}
		}
	} else {
		// Show file preview
		content, err := m.fs.ReadFile(ctx, candidate.Path)
		if err != nil {
			b.WriteString(fmt.Sprintf("Error reading file: %v\n", err))
		} else {
			// Check if file is binary
			if isBinaryContent(content) {
				b.WriteString("Binary file (cannot preview)\n")
				b.WriteString("\n")
				b.WriteString("File appears to be binary and cannot be displayed as text.\n")
				b.WriteString("Common binary file types include:\n")
				b.WriteString("  - Executables (.exe, .dll, .so)\n")
				b.WriteString("  - Images (.png, .jpg, .gif)\n")
				b.WriteString("  - Archives (.zip, .tar, .gz)\n")
				b.WriteString("  - Compiled code (.pyc, .o, .a)\n")
			} else {
				// Bound the cost of highlighting and wrapping large files.
				const maxPreviewBytes = 256 << 10
				if len(content) > maxPreviewBytes {
					b.WriteString("Preview limited to the first 256 KiB.\n")
					content = content[:maxPreviewBytes]
				}
				highlighted := m.highlightContent(candidate.Path, content)
				lines := strings.Split(strings.TrimSuffix(highlighted, "\n"), "\n")
				for i, line := range lines {
					fmt.Fprintf(&b, "%4d | %s\n", i+1, line)
				}
			}
		}
	}

	return b.String()
}

// isBinaryContent checks if the content appears to be binary.
// Returns true if the content contains null bytes or has high ratio of non-printable characters.
func isBinaryContent(content []byte) bool {
	// Check first 8KB (or entire file if smaller)
	sampleSize := 8192
	if len(content) < sampleSize {
		sampleSize = len(content)
	}

	if sampleSize == 0 {
		return false
	}

	sample := content[:sampleSize]

	// Check for null bytes (very strong indicator of binary content)
	for _, b := range sample {
		if b == 0 {
			return true
		}
	}

	// Count non-printable characters
	nonPrintable := 0
	for _, b := range sample {
		// Allow common text characters: printable ASCII, tabs, newlines, carriage returns
		if b < 32 && b != '\t' && b != '\n' && b != '\r' {
			nonPrintable++
		} else if b > 126 && b < 128 {
			// DEL and other control characters
			nonPrintable++
		}
	}

	// If more than 30% non-printable, consider it binary
	ratio := float64(nonPrintable) / float64(sampleSize)
	return ratio > 0.30
}

// highlightContent applies syntax highlighting to file content based on file extension.
func (m bubbleModel) highlightContent(filePath string, content []byte) string {
	var highlighted strings.Builder

	// Use chroma to highlight with terminal256 formatter
	err := quick.Highlight(&highlighted, string(content), filepath.Ext(filePath), "terminal256", "monokai")
	if err != nil {
		// If highlighting fails, return plain content
		return string(content)
	}

	return highlighted.String()
}

const (
	selectorHeaderRows = 2
	selectorFooterRows = 3
)

func (m bubbleModel) visibleRows() int { return max(1, m.height-selectorHeaderRows-selectorFooterRows) }

func (m bubbleModel) columnWidth() int {
	width := 0
	for _, item := range m.items {
		width = max(width, lipgloss.Width(item))
	}
	// Cursor, checkbox and gaps occupy nine cells.
	return max(1, min(m.width, width+9))
}

func (m bubbleModel) getGridLayout() (cols, rows int) {
	cols = max(1, min(4, m.width/m.columnWidth()))
	return cols, (len(m.items) + cols - 1) / cols
}

func (m bubbleModel) getItemIndexFromMouse(x, y int) int {
	row := y - selectorHeaderRows
	col := x / m.columnWidth()
	cols, _ := m.getGridLayout()
	idx := m.viewportTop + row*cols + col
	if x < 0 || x >= m.width || row < 0 || row >= m.visibleRows() || col >= cols || idx >= len(m.items) {
		return -1
	}
	return idx
}

func (m *bubbleModel) moveToPreviousColumn() {
	cols, _ := m.getGridLayout()
	if m.cursor%cols > 0 {
		m.cursor--
	}
}

func (m *bubbleModel) moveToNextColumn() {
	cols, _ := m.getGridLayout()
	if m.cursor%cols < cols-1 && m.cursor+1 < len(m.items) {
		m.cursor++
	}
}

func (m *bubbleModel) moveToPreviousRow() {
	cols, _ := m.getGridLayout()
	if m.cursor >= cols {
		m.cursor -= cols
	}
}

func (m *bubbleModel) moveToNextRow() {
	cols, _ := m.getGridLayout()
	if m.cursor+cols < len(m.items) {
		m.cursor += cols
	}
}

// updateViewport adjusts the viewport to keep the cursor visible.
func (m *bubbleModel) updateViewport() {
	if len(m.items) == 0 {
		return
	}

	cols, rows := m.getGridLayout()
	top := m.viewportTop / cols
	cursor := m.cursor / cols
	top = max(cursor-m.visibleRows()+1, min(cursor, top))
	m.viewportTop = min(top, max(0, rows-m.visibleRows())) * cols
}

// View renders the UI.
func (m bubbleModel) View() string {
	if m.quitting {
		return ""
	}

	var b strings.Builder
	styles := m.getStyles()
	separatorWidth := m.getSeparatorWidth()

	// Header
	m.renderHeader(&b, styles, separatorWidth)

	// Items
	m.renderItems(&b, styles)

	// Footer
	m.renderFooter(&b, styles, separatorWidth)

	// Overlay view modal if active
	if m.viewModal {
		return m.renderViewModal(styles)
	}

	return b.String()
}

// viewStyles holds the lipgloss styles for rendering.
type viewStyles struct {
	header      lipgloss.Style
	cursor      lipgloss.Style
	selected    lipgloss.Style
	dim         lipgloss.Style
	instruction lipgloss.Style
	highlight   lipgloss.Style
}

// getStyles returns the lipgloss styles for rendering.
func (m bubbleModel) getStyles() viewStyles {
	return viewStyles{
		header:      lipgloss.NewStyle().Foreground(lipgloss.Color("110")).Bold(true),
		cursor:      lipgloss.NewStyle().Foreground(lipgloss.Color("109")).Bold(true),
		selected:    lipgloss.NewStyle().Foreground(lipgloss.Color("42")),
		dim:         lipgloss.NewStyle().Foreground(lipgloss.Color("240")),
		instruction: lipgloss.NewStyle().Foreground(lipgloss.Color("245")),
		highlight:   lipgloss.NewStyle().Background(lipgloss.Color("235")),
	}
}

// getSeparatorWidth returns the width for separators.
func (m bubbleModel) getSeparatorWidth() int {
	return max(1, m.width)
}

// renderHeader renders the header section.
func (m bubbleModel) renderHeader(b *strings.Builder, styles viewStyles, separatorWidth int) {
	title := fmt.Sprintf("%d/%d selected  Enter review  q cancel", len(m.selected), len(m.items))
	if len(title)+18 <= m.width {
		title = "Select Dotfiles   " + title
	}
	b.WriteString(styles.header.Render(ansi.Truncate(title, separatorWidth, "")))
	b.WriteString("\n")
	b.WriteString(styles.dim.Render(strings.Repeat("─", separatorWidth)))
	b.WriteString("\n")
}

// renderFooter renders the footer section.
func (m bubbleModel) renderFooter(b *strings.Builder, styles viewStyles, separatorWidth int) {
	b.WriteString("\n")
	b.WriteString(styles.dim.Render(strings.Repeat("─", separatorWidth)))
	b.WriteString("\n")
	keys := "↑↓←→ navigate  Space toggle  ? help"
	if separatorWidth >= 64 {
		keys += "  v preview  i ignore"
	}
	b.WriteString(styles.instruction.Render(ansi.Truncate(keys, separatorWidth, "")))
}

// renderItems uses the same geometry as keyboard and mouse navigation.
func (m bubbleModel) renderItems(b *strings.Builder, styles viewStyles) {
	cols, _ := m.getGridLayout()
	width := m.columnWidth()
	end := min(len(m.items), m.viewportTop+m.visibleRows()*cols)
	for idx := m.viewportTop; idx < end; idx++ {
		if idx > m.viewportTop && idx%cols == 0 {
			b.WriteByte('\n')
		}
		prefix, checkbox := "   ", "[ ] "
		if idx == m.cursor {
			prefix = styles.cursor.Render("❯  ")
		}
		if m.selected[idx] {
			checkbox = styles.selected.Render("[✓] ")
		}
		text := ansi.Truncate(m.items[idx], max(0, width-7), "…")
		cell := prefix + checkbox + text
		if (idx+1)%cols != 0 && idx+1 < end {
			cell += strings.Repeat(" ", max(0, width-lipgloss.Width(cell)))
		}
		if idx == m.cursor {
			cell = styles.highlight.Render(cell)
		}
		b.WriteString(cell)
	}
	b.WriteByte('\n')
}

func (m *bubbleModel) showPreview(content string) {
	m.viewContent = content
	m.viewTop = 0
	m.viewModal = true
	m.wrapPreview()
}

func (m *bubbleModel) wrapPreview() {
	content := strings.ReplaceAll(strings.TrimSuffix(m.viewContent, "\n"), "\t", "    ")
	m.viewRows = strings.Split(ansi.Hardwrap(content, max(1, m.width), true), "\n")
	m.scrollPreview(0)
}

func (m bubbleModel) previewHeight() int { return max(1, m.height-1) }

func (m *bubbleModel) scrollPreview(delta int) {
	m.viewTop = max(0, min(m.viewTop+delta, len(m.viewRows)-m.previewHeight()))
}

func (m bubbleModel) renderViewModal(styles viewStyles) string {
	end := min(len(m.viewRows), m.viewTop+m.previewHeight())
	footer := fmt.Sprintf("%d-%d/%d  Esc close  ↑↓ PgUp/PgDn scroll", m.viewTop+1, end, len(m.viewRows))
	return strings.Join(m.viewRows[m.viewTop:end], "\n") + "\n" + styles.instruction.Render(ansi.Truncate(footer, max(1, m.width), ""))
}

// SelectMultiple displays items and allows arrow key navigation with spacebar to toggle selection.
// Returns indices of selected items.
func (s *ArrowSelector) SelectMultiple(items []string, candidates []DotfileCandidate) ([]int, error) {
	return s.selectMultiple(context.Background(), items, candidates)
}

func (s *ArrowSelector) selectMultiple(ctx context.Context, items []string, candidates []DotfileCandidate) ([]int, error) {
	if len(items) == 0 {
		return []int{}, nil
	}

	m := bubbleModel{
		items:      slices.Clone(items),
		candidates: slices.Clone(candidates),
		original:   make([]int, len(items)),
		selected:   make(map[int]bool),
		height:     24, // Default, will be updated by WindowSizeMsg
		width:      80, // Default, will be updated by WindowSizeMsg
		fs:         s.fs,
		configDir:  s.configDir,
		dryRun:     s.dryRun,
	}

	for i := range m.original {
		m.original[i] = i
	}

	// Use tea.WithAltScreen() for proper alternate screen buffer handling
	// Use tea.WithInput() to use custom input reader
	// Use tea.WithMouseCellMotion() for mouse support
	opts := []tea.ProgramOption{
		tea.WithAltScreen(),
		tea.WithContext(ctx),
		tea.WithMouseCellMotion(),
		tea.WithOutput(s.output),
	}

	// Only set custom input if it's not stdin (for testing)
	if s.input != nil {
		opts = append(opts, tea.WithInput(s.input))
	}

	p := tea.NewProgram(m, opts...)

	finalModel, err := p.Run()
	if err != nil {
		return nil, fmt.Errorf("error running selector: %w", err)
	}

	// Extract selected indices
	final := finalModel.(bubbleModel)

	for _, rule := range final.ignored {
		if s.dryRun {
			fmt.Fprintf(s.output, "[DRY RUN] Would ignore %s in %s\n", rule, filepath.Join(s.configDir, ".dotignore"))
			continue
		}
		fmt.Fprintf(s.output, "Saved ignore rule %s in %s\n", rule, filepath.Join(s.configDir, ".dotignore"))
	}
	if final.ignoreErr != nil {
		return nil, final.ignoreErr
	}

	if !final.confirmed {
		return nil, errSelectionCancelled
	}

	indices := make([]int, 0, len(final.selected))
	for idx := range final.selected {
		indices = append(indices, final.original[idx])
	}
	sort.Ints(indices)

	return indices, nil
}
