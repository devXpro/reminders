package vault

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWrapAndBox(t *testing.T) {
	kek := NewDataKey()
	dk := NewDataKey()
	w, err := Wrap(kek, dk, "acc_a")
	require.NoError(t, err)
	assert.False(t, bytes.Contains(w, dk))

	got, err := Unwrap(kek, w, "acc_a")
	require.NoError(t, err)
	assert.Equal(t, dk, got)
	_, err = Unwrap(kek, w, "acc_b")
	require.ErrorIs(t, err, ErrOpen, "a key wrapped for one account does not open for another")
	_, err = Unwrap(NewDataKey(), w, "acc_a")
	require.ErrorIs(t, err, ErrOpen)

	box, err := NewBox(dk, "acc_a")
	require.NoError(t, err)
	s := box.SealString("Pick up Alice", "reminder.title/rem_1")
	assert.NotContains(t, string(s), "Alice")
	p, err := box.OpenString(s, "reminder.title/rem_1")
	require.NoError(t, err)
	assert.Equal(t, "Pick up Alice", p)

	_, err = box.OpenString(s, "reminder.text/rem_1")
	require.ErrorIs(t, err, ErrOpen, "another field")
	_, err = box.OpenString(s, "reminder.title/rem_2")
	require.ErrorIs(t, err, ErrOpen, "another record")
	other, err := NewBox(dk, "acc_b")
	require.NoError(t, err)
	_, err = other.OpenString(s, "reminder.title/rem_1")
	require.ErrorIs(t, err, ErrOpen, "another account")
	s[len(s)-1] ^= 1
	_, err = box.OpenString(s, "reminder.title/rem_1")
	require.ErrorIs(t, err, ErrOpen, "tampered")

	assert.Nil(t, box.SealString("", "x"))
	e, err := box.OpenString(nil, "x")
	require.NoError(t, err)
	assert.Empty(t, e)
}

func TestLoadKEK(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "kek")
	require.NoError(t, os.WriteFile(good, []byte(base64.StdEncoding.EncodeToString(NewDataKey())+"\n"), 0o600))
	k, err := LoadKEK(good)
	require.NoError(t, err)
	assert.Len(t, k, KeySize)

	bad := filepath.Join(dir, "bad")
	require.NoError(t, os.WriteFile(bad, []byte("c2hvcnQ="), 0o600))
	_, err = LoadKEK(bad)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "c2hvcnQ")
	_, err = LoadKEK(filepath.Join(dir, "missing"))
	require.Error(t, err)
}
