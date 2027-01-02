// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package harness

import (
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A driver adds to the config file that the model adapter of its attempt
// wrote, and the check for the secrets of the run sees both parts.
func TestAttemptFilesPrivate(t *testing.T) {
	t.Parallel()
	files := newAttemptFiles(cliConfig(t, "claude"))
	t.Cleanup(func() { files.close(io.Discard) })

	first, err := files.Private("config/settings", []byte("route\n"))
	require.NoError(t, err)
	second, err := files.Private("config/settings", []byte("tools\n"))
	require.NoError(t, err)
	assert.Equal(t, first, second)
	content, err := os.ReadFile(first) //nolint:gosec // a file of the test
	require.NoError(t, err)
	assert.Equal(t, "route\ntools\n", string(content))
	assert.Len(t, files.written, 2)

	_, err = files.Private("../outside", nil)
	assert.Error(t, err)
}
