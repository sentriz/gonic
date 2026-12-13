package main

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.senan.xyz/flagconf"
	"go.senan.xyz/gonic/scanner"
)

func newTagMappingFlagSet() (*flag.FlagSet, *tagMappingList) {
	fs := flag.NewFlagSet("gonic", flag.ContinueOnError)
	tml := &tagMappingList{}
	fs.Var(tml, "tag-map", "")
	return fs, tml
}

func TestTagMappingListSetAccumulates(t *testing.T) {
	t.Parallel()
	var tml tagMappingList

	require.NoError(t, tml.Set("version=albumversion"))
	require.NoError(t, tml.Set("version=second"))

	assert.Equal(t, []scanner.TagMapping{
		{Field: "version", Raws: []string{"albumversion"}},
		{Field: "version", Raws: []string{"second"}},
	}, tml.mappings)
	assert.Equal(t, "version=albumversion,version=second", tml.String())
	assert.Error(t, tml.Set("not-a-mapping"))
}

func TestTagMappingListViaCommandLine(t *testing.T) {
	t.Parallel()
	fs, tml := newTagMappingFlagSet()

	require.NoError(t, fs.Parse([]string{"-tag-map", "version=albumversion", "-tag-map", "version=second"}))
	assert.Equal(t, []scanner.TagMapping{
		{Field: "version", Raws: []string{"albumversion"}},
		{Field: "version", Raws: []string{"second"}},
	}, tml.mappings)
}

func TestTagMappingListViaEnv(t *testing.T) {
	t.Parallel()
	fs, tml := newTagMappingFlagSet()

	require.NoError(t, flagconf.ParseEnvSet(fs, []string{"GONIC_TAG_MAP=version=albumversion"}))
	assert.Equal(t, []scanner.TagMapping{
		{Field: "version", Raws: []string{"albumversion"}},
	}, tml.mappings)
}

func TestTagMappingListViaConfigFile(t *testing.T) {
	t.Parallel()
	fs, tml := newTagMappingFlagSet()

	path := filepath.Join(t.TempDir(), "gonic.conf")
	require.NoError(t, os.WriteFile(path, []byte("tag-map version=albumversion\n"), 0o600))
	require.NoError(t, flagconf.ParseConfigSet(fs, nil, path))
	assert.Equal(t, []scanner.TagMapping{
		{Field: "version", Raws: []string{"albumversion"}},
	}, tml.mappings)
}
