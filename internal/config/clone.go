package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/viper"
)

// CloneLayout is the subset of settings that a checkout can apply during
// installation. The caller supplies the destination and conflict privileges.
type CloneLayout struct {
	Mapping   *bool  `mapstructure:"package_name_mapping"`
	Translate *bool  `mapstructure:"translate"`
	Prefix    string `mapstructure:"prefix"`
	Mode      string `mapstructure:"-"`
}

// ReadCloneLayout decodes one repository document from the client's filesystem.
// Environment overrides already applied on the client retain precedence.
func ReadCloneLayout(path string, data []byte) (CloneLayout, error) {
	var layout CloneLayout
	v := viper.New()
	v.SetConfigType(strings.TrimPrefix(filepath.Ext(path), "."))
	if err := v.ReadConfig(bytes.NewReader(data)); err != nil {
		return layout, err
	}
	if err := v.UnmarshalKey("dotfile", &layout); err != nil {
		return layout, err
	}
	layout.Mode = v.GetString("symlinks.mode")
	if _, ok := os.LookupEnv("DOT_DOTFILE_PACKAGE_NAME_MAPPING"); ok {
		layout.Mapping = nil
	}
	if _, ok := os.LookupEnv("DOT_DOTFILE_TRANSLATE"); ok {
		layout.Translate = nil
	}
	if _, ok := os.LookupEnv("DOT_DOTFILE_PREFIX"); ok {
		layout.Prefix = ""
	}
	if _, ok := os.LookupEnv("DOT_SYMLINKS_MODE"); ok {
		layout.Mode = ""
	}
	if layout.Mode != "" && layout.Mode != "relative" && layout.Mode != "absolute" {
		return CloneLayout{}, fmt.Errorf("invalid symlinks.mode %q, use relative or absolute", layout.Mode)
	}
	return layout, nil
}
