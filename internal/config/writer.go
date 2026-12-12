package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Writer handles writing configuration to files.
type Writer struct {
	path string
}

// NewWriter creates a configuration writer.
func NewWriter(path string) *Writer {
	return &Writer{
		path: path,
	}
}

// Write writes configuration to file.
func (w *Writer) Write(cfg *ExtendedConfig, opts WriteOptions) error {
	// Marshal config based on format
	data, err := w.marshal(cfg, opts)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	return w.replace(data)
}

// WriteDefault writes default configuration with comments.
func (w *Writer) WriteDefault(opts WriteOptions) error {
	cfg := DefaultExtended()
	opts.IncludeComments = opts.IncludeComments || opts.Format == "yaml"
	return w.Write(cfg, opts)
}

// Update updates specific value in configuration file.
func (w *Writer) Update(key string, value interface{}) error {
	data, err := w.edit(key, value)
	if err != nil {
		return err
	}
	return w.replace(data)
}

// WriteOptions controls configuration file output.
type WriteOptions struct {
	Format          string // yaml, json, toml
	IncludeComments bool
	Indent          int
}

// marshal converts config to bytes in specified format using strategy pattern.
func (w *Writer) marshal(cfg *ExtendedConfig, opts WriteOptions) ([]byte, error) {
	format := opts.Format
	if format == "" {
		format = w.DetectFormat()
	}

	strategy, err := GetStrategy(format)
	if err != nil {
		return nil, err
	}

	marshalOpts := MarshalOptions{
		IncludeComments: opts.IncludeComments,
		Indent:          opts.Indent,
	}

	return strategy.Marshal(cfg, marshalOpts)
}

// DetectFormat detects format from file extension.
func (w *Writer) DetectFormat() string {
	ext := filepath.Ext(w.path)
	switch ext {
	case ".yaml", ".yml":
		return "yaml"
	case ".json":
		return "json"
	case ".toml":
		return "toml"
	default:
		return "yaml"
	}
}

// WriteConfigWithHeader writes configuration with a custom header comment.
func WriteConfigWithHeader(path string, cfg *ExtendedConfig, header string) error {
	writer := NewWriter(path)

	// Marshal config
	opts := WriteOptions{
		Format:          writer.DetectFormat(),
		IncludeComments: false,
		Indent:          2,
	}

	data, err := writer.marshal(cfg, opts)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}

	if opts.Format != "json" {
		data = append([]byte(header), data...)
	}
	return writer.replace(data)
}

// toBool converts a value to bool, accepting both bool and string "true"/"false".
func toBool(value interface{}, fieldName string) (bool, error) {
	switch v := value.(type) {
	case bool:
		return v, nil
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		default:
			return false, fmt.Errorf("%s: value must be true or false, got %q", fieldName, v)
		}
	default:
		return false, fmt.Errorf("%s: value must be bool", fieldName)
	}
}

// toInt converts a value to int, accepting int, float64, and decimal strings.
func toInt(value interface{}, fieldName string) (int, error) {
	switch v := value.(type) {
	case int:
		return v, nil
	case float64:
		return int(v), nil
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return 0, fmt.Errorf("%s: value must be an integer, got %q", fieldName, v)
		}
		return i, nil
	default:
		return 0, fmt.Errorf("%s: value must be int", fieldName)
	}
}

// fileExists checks if a file exists.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// ValidateUpdate prepares a single-key edit without creating any files.
func (w *Writer) ValidateUpdate(key string, value any) error {
	_, err := w.edit(key, value)
	return err
}
