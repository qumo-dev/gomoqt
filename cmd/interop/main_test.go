package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestComputeCertHash(t *testing.T) {
	// A PEM file whose CERTIFICATE block holds an arbitrary payload.
	payload := []byte{0x01, 0x02, 0x03, 0x04}
	pem := "-----BEGIN CERTIFICATE-----\n" + base64.StdEncoding.EncodeToString(payload) + "\n-----END CERTIFICATE-----\n"
	path := filepath.Join(t.TempDir(), "cert.pem")
	require.NoError(t, os.WriteFile(path, []byte(pem), 0600))

	hash, err := computeCertHash(path)

	require.NoError(t, err)
	expected := sha256.Sum256(payload)
	assert.Equal(t, base64.StdEncoding.EncodeToString(expected[:]), hash)
}

func TestBuildTSClientCmd_missingMoqWeb(t *testing.T) {
	// A project root (it holds go.mod) with no moq-web directory.
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example"), 0600))
	t.Chdir(root)

	_, err := buildTSClientCmd(context.Background(), "localhost:1234", "websocket")

	assert.Error(t, err)
}

func TestBuildTSClientCmd_success(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example"), 0600))
	require.NoError(t, os.Mkdir(filepath.Join(root, "moq-web"), 0755))
	t.Chdir(root)

	cmd, err := buildTSClientCmd(context.Background(), "localhost:1234", "websocket")

	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "moq-web"), cmd.Dir)
	flag := slices.Index(cmd.Args, "--transport")
	require.NotEqual(t, -1, flag, "the transport is passed on: %v", cmd.Args)
	require.Less(t, flag+1, len(cmd.Args))
	assert.Equal(t, "websocket", cmd.Args[flag+1])
}
