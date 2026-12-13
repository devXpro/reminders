package main

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"
)

// The binary says the version of hub-module.yaml: a release changes it in one place.
func TestTheVersionIsTheManifests(t *testing.T) {
	data, err := os.ReadFile("../../" + contract.ManifestFile)
	require.NoError(t, err)
	m, err := contract.Parse(data)
	require.NoError(t, err)
	assert.Equal(t, m.Version, moduleVersion())
	assert.Regexp(t, `^\d+\.\d+\.\d+$`, moduleVersion())
}
