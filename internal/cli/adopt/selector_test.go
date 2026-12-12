package adopt

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/require"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
	"github.com/yaklabco/dot/internal/adapters"
)

func TestNewArrowSelector(t *testing.T) {
	input := strings.NewReader("")
	output := &bytes.Buffer{}
	fs := adapters.NewMemFS()

	selector := NewArrowSelector(input, output, fs, "/tmp/test-config")

	assert.NotNil(t, selector)
	assert.Equal(t, input, selector.input)
	assert.Equal(t, output, selector.output)
}

func TestArrowSelector_EmptyItems(t *testing.T) {
	input := strings.NewReader("")
	output := &bytes.Buffer{}
	fs := adapters.NewMemFS()
	selector := NewArrowSelector(input, output, fs, "/tmp/test-config")

	indices, err := selector.SelectMultiple([]string{}, []DotfileCandidate{})

	assert.NoError(t, err)
	assert.Empty(t, indices)
}

// Test the Bubble Tea model directly
func TestBubbleModel_Init(t *testing.T) {
	m := bubbleModel{
		items:    []string{"item1", "item2"},
		selected: make(map[int]bool),
	}

	cmd := m.Init()
	assert.NotNil(t, cmd) // Request initial terminal dimensions
}

func TestBubbleModel_Update_Navigation(t *testing.T) {
	m := bubbleModel{
		items:    []string{"item1", "item2", "item3"},
		selected: make(map[int]bool),
		cursor:   0,
		height:   24,
	}

	// Test down arrow
	newModel, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'↓'}})
	m = newModel.(bubbleModel)
	assert.Equal(t, 0, m.cursor) // Rune doesn't match, stays at 0

	// Use string-based key
	newModel, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = newModel.(bubbleModel)
	assert.Equal(t, 1, m.cursor)

	// Test up arrow
	newModel, _ = m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = newModel.(bubbleModel)
	assert.Equal(t, 0, m.cursor)

	// Test down at boundary
	m.cursor = 2
	newModel, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = newModel.(bubbleModel)
	assert.Equal(t, 2, m.cursor) // Should stay at 2
}

func TestBubbleModel_Update_Selection(t *testing.T) {
	m := bubbleModel{
		items:    []string{"item1", "item2", "item3"},
		selected: make(map[int]bool),
		cursor:   0,
		height:   24,
	}

	// Test space to select
	newModel, _ := m.Update(tea.KeyMsg{Type: tea.KeySpace})
	m = newModel.(bubbleModel)
	assert.True(t, m.selected[0])

	// Test space to deselect
	newModel, _ = m.Update(tea.KeyMsg{Type: tea.KeySpace})
	m = newModel.(bubbleModel)
	assert.False(t, m.selected[0])

	// Test select all
	newModel, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	m = newModel.(bubbleModel)
	assert.True(t, m.selected[0])
	assert.True(t, m.selected[1])
	assert.True(t, m.selected[2])

	// Test select none
	newModel, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	m = newModel.(bubbleModel)
	assert.False(t, m.selected[0])
	assert.False(t, m.selected[1])
	assert.False(t, m.selected[2])
}

func TestBubbleModel_Update_Quit(t *testing.T) {
	m := bubbleModel{
		items:    []string{"item1", "item2"},
		selected: make(map[int]bool),
		height:   24,
	}

	// Test quit with 'q'
	newModel, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	m = newModel.(bubbleModel)
	assert.True(t, m.quitting)
	assert.False(t, m.confirmed)
	assert.NotNil(t, cmd) // Should return tea.Quit

	// Test confirm with Enter
	m = bubbleModel{
		items:    []string{"item1", "item2"},
		selected: make(map[int]bool),
		height:   24,
	}
	newModel, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = newModel.(bubbleModel)
	assert.True(t, m.quitting)
	assert.True(t, m.confirmed)
	assert.NotNil(t, cmd)
}

func TestBubbleModel_View(t *testing.T) {
	m := bubbleModel{
		items:    []string{"item1", "item2", "item3"},
		selected: map[int]bool{1: true},
		cursor:   1,
		height:   24,
		width:    80,
	}

	view := m.View()

	// Should contain the title
	assert.Contains(t, view, "Select Dotfiles")
	assert.Contains(t, view, "1/3 selected")

	// Should contain items
	assert.Contains(t, view, "item1")
	assert.Contains(t, view, "item2")
	assert.Contains(t, view, "item3")

	// Should contain instructions
	assert.Contains(t, view, "navigate")
	assert.Contains(t, view, "toggle")
}

func TestBubbleModel_View_Quitting(t *testing.T) {
	m := bubbleModel{
		items:    []string{"item1", "item2"},
		selected: make(map[int]bool),
		quitting: true,
	}

	view := m.View()
	assert.Empty(t, view) // View should be empty when quitting
}

func TestBubbleModel_UpdateViewport(t *testing.T) {
	m := bubbleModel{
		items:       []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"},
		selected:    make(map[int]bool),
		cursor:      0,
		viewportTop: 0,
		height:      10, // Small height to test scrolling
	}

	// Scroll down beyond viewport
	m.cursor = 5
	m.updateViewport()
	assert.True(t, m.viewportTop > 0) // Should have scrolled

	// Scroll up
	m.cursor = 0
	m.updateViewport()
	assert.Equal(t, 0, m.viewportTop) // Should be at top
}

func TestSelectorReturnsOriginalCandidate(t *testing.T) {
	candidates := []DotfileCandidate{
		{Path: "/home/.bashrc", SuggestedPkg: "bash"},
		{Path: "/home/.vimrc", SuggestedPkg: "vim"},
	}
	fs := adapters.NewMemFS()
	var out bytes.Buffer
	selector := NewArrowSelector(strings.NewReader("i \r"), &out, fs, "/config")
	indices, err := selector.SelectMultiple([]string{".bashrc", ".vimrc"}, candidates)
	assert.NoError(t, err)
	assert.Equal(t, []int{1}, indices)
	assert.Equal(t, map[string][]DotfileCandidate{"vim": {candidates[1]}}, GroupByCategory(candidates, indices))
}

func TestSelectorCancellationAndLastIgnore(t *testing.T) {
	for _, tc := range []struct{ keys, message string }{
		{"i \r", "Saved ignore rule"},
		{" q", "Adoption cancelled"},
		{"\x1b", "Adoption cancelled"},
		{"\x03", "Adoption cancelled"},
		{"\r", "No files selected"},
	} {
		t.Run(tc.keys, func(t *testing.T) {
			out := &bytes.Buffer{}
			fs := adapters.NewMemFS()
			adopter := NewInteractiveAdopter(strings.NewReader(tc.keys), out, false, fs, "/config")
			groups, err := adopter.Run(t.Context(), []DotfileCandidate{{Path: "/home/.bashrc", RelPath: ".bashrc"}})
			assert.NoError(t, err)
			assert.Empty(t, groups)
			assert.Contains(t, out.String(), tc.message)
			assert.NotContains(t, out.String(), "Package Organization")
		})
	}
}

func TestClickRenderedRows(t *testing.T) {
	m := bubbleModel{height: 10, width: 128, selected: make(map[int]bool), fs: adapters.NewMemFS()}
	for i := 0; i < 27; i++ {
		name := fmt.Sprintf(".file-%02d", i)
		m.items = append(m.items, fmt.Sprintf("%-45s", name))
		m.candidates = append(m.candidates, DotfileCandidate{Path: "/home/" + name})
	}
	send := func(msg tea.Msg) {
		model, cmd := m.Update(msg)
		if cmd != nil {
			model, _ = model.Update(cmd())
		}
		m = model.(bubbleModel)
	}
	for _, step := range []struct {
		width int
		wheel bool
	}{{128, false}, {128, true}, {42, true}, {128, false}} {
		send(tea.WindowSizeMsg{Width: step.width, Height: 10})
		if step.wheel {
			send(tea.MouseMsg{Type: tea.MouseWheelDown})
		}
		lines := strings.Split(m.View(), "\n")
		for _, row := range []int{2, len(lines) - 4} {
			line := lines[row]
			col := strings.LastIndex(line, ".file-")
			require.NotEqual(t, -1, col, "expected a clickable row, got %q", line)
			name := line[col : col+8]
			x := lipgloss.Width(line[:col])
			send(tea.MouseMsg{Type: tea.MouseLeft, Action: tea.MouseActionPress, X: x, Y: row})
			assert.Contains(t, m.View(), "[✓] "+name)
			send(tea.MouseMsg{Type: tea.MouseRight, Action: tea.MouseActionPress, X: x, Y: row})
			assert.Contains(t, m.View(), name)
			send(tea.KeyMsg{Type: tea.KeyEsc})
			send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
		}
	}
}

func TestNarrowSelector(t *testing.T) {
	var m tea.Model = bubbleModel{selected: map[int]bool{0: true}, items: []string{".vimrc" + strings.Repeat(" ", 40) + "[editor] 100B"}}
	for _, width := range []int{42, 80, 128} {
		m, _ = m.Update(tea.WindowSizeMsg{Width: width, Height: 12})
		lines := strings.Split(m.View(), "\n")
		for _, key := range []string{"1/1 selected", "Enter", "cancel"} {
			assert.Contains(t, lines[0], key)
		}
		for _, line := range lines {
			assert.LessOrEqual(t, lipgloss.Width(line), width)
		}
		assert.Contains(t, m.View(), "[✓] .vimrc")
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
		assert.Contains(t, m.View(), "ignore")
		assert.Contains(t, m.View(), "preview")
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	}
}

func TestScrollablePreview(t *testing.T) {
	fs := adapters.NewMemFS()
	require.NoError(t, fs.MkdirAll(t.Context(), "/home", 0755))
	text := strings.Repeat("abcdef\n", 75) + strings.Repeat("界", 55) + "TAIL"
	require.NoError(t, fs.WriteFile(t.Context(), "/home/.vimrc", []byte(text), 0644))
	var model tea.Model = bubbleModel{selected: map[int]bool{0: true}, items: []string{".vimrc"}, width: 58, height: 15, fs: fs, candidates: []DotfileCandidate{{Path: "/home/.vimrc", Category: "editor"}}}
	var cmd tea.Cmd
	model, cmd = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'v'}})
	model, _ = model.Update(cmd())
	initial := model.View()
	assert.Contains(t, initial, "editor")
	assert.Contains(t, initial, "1-")
	for _, msg := range []tea.Msg{tea.KeyMsg{Type: tea.KeyDown}, tea.MouseMsg{Type: tea.MouseWheelDown}, tea.KeyMsg{Type: tea.KeyPgDown}} {
		before := model.View()
		model, _ = model.Update(msg)
		assert.NotEqual(t, before, model.View())
	}
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyEnd})
	assert.Contains(t, model.View(), "TAIL")
	assert.LessOrEqual(t, lipgloss.Width(model.View()), 58)
	assert.LessOrEqual(t, lipgloss.Height(model.View()), 15)
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	assert.Contains(t, model.View(), "[✓] .vimrc")
}
