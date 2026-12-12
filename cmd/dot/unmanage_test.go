package main

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/yaklabco/dot/internal/cli/render"
)

func TestIsTerminal(t *testing.T) {
	// Create a mock command with a bytes.Buffer as input
	cmd := &cobra.Command{}
	buf := &bytes.Buffer{}
	cmd.SetIn(buf)

	result := isTerminal(cmd)

	// bytes.Buffer is not a terminal
	assert.False(t, result, "bytes.Buffer should not be a terminal")
}

func TestRenderColorizer(t *testing.T) {
	// Test that colorizer functions work correctly
	c := render.NewColorizer(false)

	tests := []struct {
		name string
		fn   func(string) string
		text string
	}{
		{"Bold", c.Bold, "test"},
		{"Dim", c.Dim, "test"},
		{"Accent", c.Accent, "test"},
		{"Error", c.Error, "test"},
		{"Success", c.Success, "test"},
		{"Info", c.Info, "test"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.fn(tt.text)
			assert.NotEmpty(t, result, "colorizer function should return non-empty string")
		})
	}
}
