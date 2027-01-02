// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package store_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/internal/agentkey"
	"github.com/dagucloud/dagu/v3/internal/cmn/crypto"
	"github.com/dagucloud/dagu/v3/internal/persis/file"
	"github.com/dagucloud/dagu/v3/internal/persis/store"
)

func TestAgentKeyStore(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := store.NewAgentKeyStore(file.NewCollection(dir), newTestEncryptor(t))
	_, err := s.Get(t.Context(), "droid")
	require.ErrorIs(t, err, agentkey.ErrNotFound)

	droid := agentkey.Key{Agent: "droid", CLI: "droid", Value: "first-value", UpdatedAt: time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)}
	amp := agentkey.Key{Agent: "amp", CLI: "amp", Value: "amp-value", UpdatedAt: droid.UpdatedAt}
	require.NoError(t, s.Set(t.Context(), droid))
	require.NoError(t, s.Set(t.Context(), amp))
	droid.Value = "second-value"
	require.NoError(t, s.Set(t.Context(), droid))

	got, err := s.Get(t.Context(), "droid")
	require.NoError(t, err)
	assert.Equal(t, &droid, got)

	// A list leaves out the values, and no file holds one in plain text.
	listed, err := s.List(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []agentkey.Key{
		{Agent: "amp", CLI: "amp", UpdatedAt: amp.UpdatedAt}, {Agent: "droid", CLI: "droid", UpdatedAt: droid.UpdatedAt},
	}, listed)
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	require.NoError(t, err)
	require.Len(t, files, 2)
	for _, f := range files {
		data, err := os.ReadFile(f)
		require.NoError(t, err)
		assert.NotContains(t, string(data), "-value")
	}

	require.NoError(t, s.Delete(t.Context(), "droid"))
	assert.ErrorIs(t, s.Delete(t.Context(), "droid"), agentkey.ErrNotFound)
}

// A key that the server cannot decrypt is an error, not an agent without a
// key, since the agent would run on another login.
func TestAgentKeyStoreOtherEncryption(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	key := agentkey.Key{Agent: "droid", CLI: "droid", Value: "made-up", UpdatedAt: time.Now()}
	require.NoError(t, store.NewAgentKeyStore(file.NewCollection(dir), newTestEncryptor(t)).Set(t.Context(), key))

	other, err := crypto.NewEncryptor("another-key")
	require.NoError(t, err)
	for _, enc := range []*crypto.Encryptor{other, nil} {
		_, err := store.NewAgentKeyStore(file.NewCollection(dir), enc).Get(t.Context(), "droid")
		require.Error(t, err)
		assert.NotErrorIs(t, err, agentkey.ErrNotFound)
	}
	require.Error(t, store.NewAgentKeyStore(file.NewCollection(dir), nil).Set(t.Context(), key))
}
