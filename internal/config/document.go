package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
	"gopkg.in/yaml.v3"

	"github.com/yaklabco/dot/internal/domain"
)

// edit changes the requested leaf in the original document. Never marshal the
// loaded ExtendedConfig here, since it includes machine-specific defaults.
func (w *Writer) edit(key string, value any) ([]byte, error) {
	cfg := DefaultExtended()
	raw, err := os.ReadFile(w.path)
	if err == nil {
		cfg, err = loadExtendedFromFileVerbatim(w.path)
		if err != nil {
			return nil, fmt.Errorf("load existing config: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := cfg.setValue(key, value); err != nil {
		return nil, fmt.Errorf("set value: %w", err)
	}
	typed, err := cfg.Value(key)
	if err != nil {
		return nil, err
	}
	if err := cfg.ExpandPaths(); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	section, field, _ := strings.Cut(key, ".")
	switch w.DetectFormat() {
	case "yaml":
		return editYAML(raw, section, field, typed)
	case "json":
		doc := map[string]any{}
		if len(raw) != 0 {
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if err := decoder.Decode(&doc); err != nil {
				return nil, err
			}
		}
		if doc == nil {
			return nil, fmt.Errorf("expected a JSON object")
		}
		values, _ := doc[section].(map[string]any)
		if values == nil {
			values = make(map[string]any)
			doc[section] = values
		}
		values[field] = typed
		return json.MarshalIndent(doc, "", "  ")
	case "toml":
		return editTOML(raw, section, field, typed)
	default:
		return nil, fmt.Errorf("unsupported configuration file: %s", w.path)
	}
}

func editYAML(raw []byte, section, field string, value any) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	node := &doc
	if doc.Kind == yaml.DocumentNode {
		node = doc.Content[0]
	}
	for _, key := range []string{section, field} {
		if node.Kind == 0 || node.Tag == "!!null" {
			node.Kind, node.Tag = yaml.MappingNode, "!!map"
		}
		if node.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("expected a mapping containing %q", key)
		}
		var child *yaml.Node
		for i := 0; i < len(node.Content); i += 2 {
			if strings.EqualFold(node.Content[i].Value, key) {
				child = node.Content[i+1]
				break
			}
		}
		if child == nil {
			child = &yaml.Node{}
			node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, child)
		}
		node = child
	}
	var replacement yaml.Node
	if err := replacement.Encode(value); err != nil {
		return nil, err
	}
	replacement.HeadComment, replacement.LineComment, replacement.FootComment = node.HeadComment, node.LineComment, node.FootComment
	*node = replacement
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), enc.Close()
}

// The TOML parser exposes byte ranges, so scalar edits and insertion leave
// unrelated keys, comments and whitespace exactly as written.
func editTOML(raw []byte, section, field string, value any) ([]byte, error) {
	line, err := toml.Marshal(map[string]any{field: value})
	if err != nil {
		return nil, err
	}
	var parser unstable.Parser
	parser.Reset(raw)
	table, insert := "", -1
	for parser.NextExpression() {
		expr := parser.Expression()
		var keys []string
		var end int
		for key := expr.Key(); key.Next(); {
			k := key.Node()
			keys = append(keys, string(k.Data))
			end = int(k.Raw.Offset + k.Raw.Length)
		}
		path := strings.Join(keys, ".")
		if expr.Kind != unstable.KeyValue {
			table = path
			if strings.EqualFold(table, section) {
				insert = len(raw)
				if i := bytes.IndexByte(raw[end:], '\n'); i >= 0 {
					insert = end + i + 1
				}
			}
			continue
		}
		if table != "" {
			path = table + "." + path
		}
		if !strings.EqualFold(path, section+"."+field) {
			continue
		}
		start, stop := tomlRange(raw, &parser, expr.Value(), end)
		if stop <= start {
			return nil, fmt.Errorf("cannot safely edit %s in this TOML document", path)
		}
		_, rhs, _ := bytes.Cut(line, []byte("="))
		return bytes.Join([][]byte{raw[:start], bytes.TrimSpace(rhs), raw[stop:]}, nil), nil
	}
	if err := parser.Error(); err != nil {
		return nil, err
	}
	if insert < 0 {
		return append(append(raw, []byte("\n["+section+"]\n")...), line...), nil
	}
	if insert == len(raw) && raw[insert-1] != '\n' {
		line = append([]byte("\n"), line...)
	}
	return bytes.Join([][]byte{raw[:insert], line, raw[insert:]}, nil), nil
}

func tomlRange(raw []byte, parser *unstable.Parser, value *unstable.Node, end int) (int, int) {
	r := value.Raw
	switch value.Kind {
	case unstable.Bool:
		r = parser.Range(value.Data)
	case unstable.Array:
		// The only list settings contain strings. Locate the closing
		// bracket after the last parsed string, including multiline lists.
		start := end + bytes.IndexByte(raw[end:], '[')
		last := start + 1
		for it := value.Children(); it.Next(); {
			item := it.Node()
			last = int(item.Raw.Offset + item.Raw.Length)
		}
		stop := bytes.IndexByte(raw[last:], ']')
		if stop < 0 {
			return 0, 0
		}
		return start, last + stop + 1
	}
	start, stop := int(r.Offset), int(r.Offset+r.Length)
	if start < end || stop > len(raw) {
		return 0, 0
	}
	return start, stop
}

// replace validates the candidate using the production reader before the
// atomic rename. A managed config symlink must keep pointing at its source.
func (w *Writer) replace(data []byte) error {
	path := w.path
	if _, err := os.Lstat(path); err == nil {
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, domain.PermUserRWX); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	f, err := os.CreateTemp(dir, ".dot-config-*"+filepath.Ext(w.path))
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if _, err := LoadExtendedFromFile(f.Name()); err != nil {
		return fmt.Errorf("validate new configuration: %w", err)
	}
	return os.Rename(f.Name(), path)
}
