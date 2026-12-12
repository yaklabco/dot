package shellquote_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/yaklabco/dot/internal/cli/shellquote"
)

func TestJoinPreservesPackageArguments(t *testing.T) {
	assert.Equal(t, `dot remanage dot-vim 'dev box' 'A'\''s' '$(date)' ''`, shellquote.Join("dot", "remanage", "dot-vim", "dev box", "A's", "$(date)", ""))
}
