package buckets

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The admin password. Unlike the S3 secrets it is not derived: it has to be
// changeable without invalidating every bucket key, so it is generated once and
// kept beside the master key.
//
// It is stored in the clear, deliberately. The file sits next to master.key,
// from which every S3 credential in the installation can be derived — anyone
// who can read one can read the other, so hashing this would protect nothing
// while making `--show-password` impossible and a forgotten password
// unrecoverable.

const passwordFile = "admin-password"

// passwordAlphabet omits the characters that are misread off a terminal: l, o,
// 0 and 1.
const passwordAlphabet = "abcdefghijkmnpqrstuvwxyz23456789"

// GeneratePassword mints a password with 100 bits of entropy, grouped for
// reading aloud.
func GeneratePassword() (string, error) {
	buf := make([]byte, 20)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	var b strings.Builder
	for i, c := range buf {
		if i > 0 && i%5 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(passwordAlphabet[int(c)%len(passwordAlphabet)])
	}
	return b.String(), nil
}

// AdminPassword resolves the password the dashboard accepts.
//
// A configured password (flag or environment) always wins and is never written
// to disk, so a declarative deployment stays declarative. Otherwise the stored
// password is reused, or generated and stored on first run. generated reports
// whether this call created it, which is the only time it is worth printing.
func (r *Registry) AdminPassword(configured string) (password string, generated bool, err error) {
	if configured != "" {
		return configured, false, nil
	}
	path := filepath.Join(r.ConfigDirPath(), passwordFile)
	switch data, readErr := os.ReadFile(path); {
	case readErr == nil:
		stored := strings.TrimSpace(string(data))
		if stored == "" {
			return "", false, fmt.Errorf("%s is empty; delete it to have a new password generated", path)
		}
		return stored, false, nil
	case !errors.Is(readErr, fs.ErrNotExist):
		return "", false, readErr
	}

	fresh, err := GeneratePassword()
	if err != nil {
		return "", false, err
	}
	// O_EXCL so two processes racing on a fresh directory cannot each believe
	// they own the password they printed.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return r.AdminPassword(configured)
	}
	if err != nil {
		return "", false, err
	}
	if _, err := f.WriteString(fresh + "\n"); err != nil {
		f.Close()
		return "", false, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return "", false, err
	}
	if err := f.Close(); err != nil {
		return "", false, err
	}
	syncDir(filepath.Dir(path))
	return fresh, true, nil
}

// SetAdminPassword replaces the stored password, so it can be changed from the
// dashboard. Callers must have established that the password is not supplied
// by configuration; see server.AdminConfig.Fixed.
func (r *Registry) SetAdminPassword(next string) error {
	if len(next) < 8 {
		return errors.New("choose a password of at least 8 characters")
	}
	path := filepath.Join(r.ConfigDirPath(), passwordFile)
	tmp, err := os.CreateTemp(r.ConfigDirPath(), ".admin-password-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(next + "\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	syncDir(r.ConfigDirPath())
	return nil
}
