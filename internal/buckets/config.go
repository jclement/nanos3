// Package buckets holds the multi-bucket registry: the on-disk configuration
// describing every bucket and access key, and the live store.Store for each.
//
// Secrets are never stored. Each access key's secret is derived on demand from
// a per-installation master key, so config.json holds no sensitive material
// and can be backed up or diffed freely. Losing master.key invalidates every
// key at once, which is the intended blast radius.
package buckets

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ConfigDir is the reserved directory at the storage root. Bucket names can
// never start with a dot, so it cannot collide with a bucket.
const ConfigDir = ".nanos3"

const (
	configFile = "config.json"
	masterFile = "master.key"

	// secretContext domain-separates key derivation from any other use of
	// the master key (session cookies, for one).
	secretContext = "nanos3-s3-secret\x00"
	// sessionContext signs admin session cookies.
	sessionContext = "nanos3-admin-session\x00"
)

// Role is what a key is allowed to do.
type Role string

const (
	RoleRW     Role = "rw"     // full access to its bucket
	RoleRO     Role = "ro"     // GET and HEAD only
	RoleAppend Role = "append" // may create new objects, never replace or delete one
)

// Valid reports whether r is a role this build understands.
func (r Role) Valid() bool { return r == RoleRW || r == RoleRO || r == RoleAppend }

// CanWrite reports whether the role may create objects at all.
func (r Role) CanWrite() bool { return r == RoleRW || r == RoleAppend }

// CanReplace reports whether the role may overwrite or delete an existing
// object. This is the authorization half of immutability; a bucket's
// AppendOnly flag is the other half, and the two are deliberately independent:
// the bucket setting protects the data from every credential including a
// stolen read-write one, while the role scopes a single credential.
func (r Role) CanReplace() bool { return r == RoleRW }

// Label is the role in the words the dashboard uses.
func (r Role) Label() string {
	switch r {
	case RoleRW:
		return "read-write"
	case RoleRO:
		return "read-only"
	case RoleAppend:
		return "append-only"
	}
	return string(r)
}

// Key is one S3 credential, scoped to exactly one bucket.
type Key struct {
	ID       string    `json:"id"`
	Role     Role      `json:"role"`
	Label    string    `json:"label,omitempty"`
	Created  time.Time `json:"created"`
	LastUsed time.Time `json:"lastUsed"` // zero until the key is first used
}

// Bucket is one bucket's configuration. Storage settings are per bucket: the
// process flags only supply the defaults used when a bucket is created.
type Bucket struct {
	Name       string    `json:"name"`
	Created    time.Time `json:"created"`
	AppendOnly bool      `json:"appendOnly"`
	MaxSize    int64     `json:"maxSize"` // bytes; 0 = unlimited
	RetainSecs int64     `json:"retainSecs"`
	Keys       []Key     `json:"keys"`
}

// Retain is the soft-delete window as a duration.
func (b *Bucket) Retain() time.Duration { return time.Duration(b.RetainSecs) * time.Second }

// config is the whole on-disk file. Settings is a pointer so a config written
// by an older nanos3 — which had no settings block — is read as "use the
// defaults" rather than as an all-zero Settings.
type config struct {
	Version  int       `json:"version"`
	Settings *Settings `json:"settings,omitempty"`
	Buckets  []*Bucket `json:"buckets"`
}

// loadConfig reads config.json, tolerating a missing file as "no buckets yet".
func loadConfig(path string) (*config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &config{Version: 1}, nil
	}
	if err != nil {
		return nil, err
	}
	var c config
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("%s is not valid nanos3 configuration: %w", path, err)
	}
	if c.Version != 1 {
		return nil, fmt.Errorf("%s has version %d; this nanos3 understands version 1", path, c.Version)
	}
	if c.Settings != nil {
		if err := c.Settings.Validate(); err != nil {
			return nil, fmt.Errorf("%s: settings: %w", path, err)
		}
	}
	for _, b := range c.Buckets {
		if !ValidBucketName(b.Name) {
			return nil, fmt.Errorf("%s: %q is not a valid bucket name", path, b.Name)
		}
		for _, k := range b.Keys {
			if !k.Role.Valid() {
				return nil, fmt.Errorf("%s: key %s on bucket %s has unknown role %q", path, k.ID, b.Name, k.Role)
			}
		}
	}
	return &c, nil
}

// save rewrites config.json atomically. A half-written config would lock the
// admin out of every bucket, so this is rename-over with both file and
// directory synced before it is visible.
func saveConfig(path string, c *config) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once the rename succeeds
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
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
	syncDir(dir)
	return nil
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}

// MasterKeyEnv lets a deployment supply the master key directly instead of
// letting nanos3 keep it on disk — for a container with a read-only filesystem,
// or a systemd unit whose secret comes from a credential store. The value is
// hex or base64 and must carry at least 32 bytes.
const MasterKeyEnv = "NANOS3_MASTER_KEY"

// parseMasterKey decodes the environment-supplied master key.
func parseMasterKey(v string) ([]byte, error) {
	v = strings.TrimSpace(v)
	for _, decode := range []func(string) ([]byte, error){
		hex.DecodeString,
		base64.StdEncoding.DecodeString,
		base64.RawURLEncoding.DecodeString,
	} {
		if b, err := decode(v); err == nil && len(b) >= 32 {
			return b, nil
		}
	}
	return nil, fmt.Errorf("%s must be at least 32 bytes of hex or base64 (try: openssl rand -hex 32)", MasterKeyEnv)
}

// loadOrCreateMaster resolves the master key: the environment wins, otherwise
// master.key is read, and generated on first run. It is the only sensitive
// material in the installation — everything else derives from it.
func loadOrCreateMaster(path string) ([]byte, error) {
	if v := os.Getenv(MasterKeyEnv); v != "" {
		return parseMasterKey(v)
	}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if len(data) < 32 {
			return nil, fmt.Errorf("%s is too short to be a master key (%d bytes); refusing to weaken every derived credential", path, len(data))
		}
		return data, nil
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	// O_EXCL: if another process raced us here, use whatever it wrote rather
	// than clobbering a key that may already have credentials derived from it.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return loadOrCreateMaster(path)
	}
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(key); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	syncDir(filepath.Dir(path))
	return key, nil
}

// deriveSecret produces the S3 secret access key for an access key ID. It is a
// pure function of the master key and the ID, so a secret is never stored and
// can always be shown again in the admin UI.
func deriveSecret(master []byte, keyID string) string {
	mac := hmac.New(sha256.New, master)
	mac.Write([]byte(secretContext))
	mac.Write([]byte(keyID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))[:40]
}

// newAccessKeyID mints an ID in the shape S3 clients expect: 20 uppercase
// alphanumerics. The "NANO" prefix makes them recognizable in logs.
func newAccessKeyID() (string, error) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	id := make([]byte, 20)
	copy(id, "NANO")
	for i, b := range buf {
		id[4+i] = alphabet[int(b)%len(alphabet)]
	}
	return string(id), nil
}
