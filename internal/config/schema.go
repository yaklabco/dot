package config

import (
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Derive the supported keys and their types from the same tags the file loader
// reads. Config edits and environment overrides share one strict parser.
var fields = func() map[string][]int {
	index := make(map[string][]int)
	root := reflect.TypeFor[ExtendedConfig]()
	for i := range root.NumField() {
		section := root.Field(i)
		name := section.Tag.Get("mapstructure")
		if name == "" || section.Type.Kind() != reflect.Struct {
			continue
		}
		for j := range section.Type.NumField() {
			field := section.Type.Field(j).Tag.Get("mapstructure")
			if field != "" {
				index[name+"."+field] = []int{i, j}
			}
		}
	}
	return index
}()

// Keys returns all supported dotted setting names in stable order.
func Keys() []string {
	return slices.Sorted(maps.Keys(fields))
}

// Value retrieves a typed setting by its dotted name.
func (c *ExtendedConfig) Value(key string) (any, error) {
	idx, ok := fields[key]
	if !ok {
		return nil, fmt.Errorf("unknown config key: %s", key)
	}
	return reflect.ValueOf(c).Elem().FieldByIndex(idx).Interface(), nil
}

func (c *ExtendedConfig) setValue(key string, value any) error {
	idx, ok := fields[key]
	if !ok {
		if !strings.Contains(key, ".") {
			return fmt.Errorf("invalid key: %s (must be section.field)", key)
		}
		return fmt.Errorf("unknown field: %s", key)
	}
	dst := reflect.ValueOf(c).Elem().FieldByIndex(idx)
	if reflect.TypeOf(value) == dst.Type() {
		dst.Set(reflect.ValueOf(value))
		return nil
	}
	switch dst.Kind() {
	case reflect.Bool:
		b, err := toBool(value, key)
		if err != nil {
			return err
		}
		dst.SetBool(b)
	case reflect.Int:
		n, err := toInt(value, key)
		if err != nil {
			return err
		}
		dst.SetInt(int64(n))
	case reflect.Int64:
		n, err := strconv.ParseInt(strings.TrimSpace(fmt.Sprint(value)), 10, 64)
		if err != nil {
			return fmt.Errorf("%s: value must be an integer, got %v", key, value)
		}
		dst.SetInt(n)
	case reflect.Slice:
		v, ok := value.(string)
		if !ok {
			return fmt.Errorf("%s: value must be []string or string", key)
		}
		dst.Set(reflect.ValueOf(splitEnvList(v)))
	default:
		return fmt.Errorf("%s: value must be %s", key, dst.Type())
	}
	return nil
}

func (l *Loader) applyEnvOverrides(cfg *ExtendedConfig, sources map[string]string) error {
	for _, key := range Keys() {
		name := strings.ToUpper(l.appName + "_" + strings.ReplaceAll(key, ".", "_"))
		raw := os.Getenv(name)
		if raw == "" {
			continue
		}
		if err := cfg.setValue(key, raw); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		for _, path := range cfg.pathFields() {
			if path.key == key {
				expanded, err := expandPath(raw)
				if err != nil {
					return fmt.Errorf("%s (%s): %w", name, key, err)
				}
				*path.value = expanded
			}
		}
		if sources != nil {
			sources[key] = name
		}
	}
	return nil
}

// Choices returns the finite set of valid inputs for completion and validation.
func Choices(key string) []string {
	switch key {
	case "logging.level":
		return []string{"DEBUG", "INFO", "WARN", "ERROR"}
	case "logging.format":
		return []string{"text", "json"}
	case "logging.destination":
		return []string{"stderr", "stdout", "file"}
	case "symlinks.mode":
		return []string{"relative", "absolute"}
	case "output.format":
		return []string{"text", "json", "yaml", "table"}
	case "output.color":
		return []string{"auto", "always", "never"}
	case "output.table_style":
		return []string{"default", "simple"}
	case "packages.sort_by":
		return []string{"name", "links", "date"}
	case "update.package_manager":
		return []string{"auto", "brew", "apt", "yum", "pacman", "dnf", "zypper", "manual"}
	}
	if idx, ok := fields[key]; ok && reflect.TypeFor[ExtendedConfig]().FieldByIndex(idx).Type.Kind() == reflect.Bool {
		return []string{"true", "false"}
	}
	return nil
}

// SettingNote describes deprecated or unsupported configuration fields.
func SettingNote(key string) string {
	switch key {
	case "symlinks.folding":
		return "deprecated and unsupported"
	case "ignore.overrides":
		return "deprecated, use !pattern in ignore.patterns"
	case "output.progress", "doctor.auto_fix", "doctor.check_permissions", "experimental.parallel",
		"experimental.profiling", "packages.auto_discover", "packages.validate_names",
		"operations.atomic", "operations.max_parallel", "symlinks.backup_suffix",
		"logging.destination", "logging.file", "logging.level", "network.no_proxy":
		return "unsupported, stored for compatibility"
	}
	return ""
}
