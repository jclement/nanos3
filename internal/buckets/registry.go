package buckets

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jclement/nanos3/internal/store"
)

// Errors the admin surface turns into user-facing messages.
var (
	ErrNoSuchBucket = errors.New("no such bucket")
	ErrBucketExists = errors.New("bucket already exists")
	ErrNoSuchKey    = errors.New("no such access key")
	ErrReserved     = errors.New("reserved name")
	ErrNotEmpty     = errors.New("bucket is not empty")
)

// reserved names would shadow an unauthenticated endpoint under path-style
// addressing, so they cannot be bucket names.
var reserved = map[string]bool{
	"admin": true, "stats": true, "metrics": true, "healthz": true,
}

// ValidBucketName applies the S3 naming rules nanos3 enforces, plus the
// reserved-path check. Leading dots are already excluded, which is what keeps
// the .nanos3 configuration directory from ever colliding with a bucket.
func ValidBucketName(name string) bool {
	if len(name) < 3 || len(name) > 63 || strings.Contains(name, "..") {
		return false
	}
	if reserved[name] {
		return false
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return false
	}
	for i, r := range name {
		ok := r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.'
		if !ok || ((i == 0 || i == len(name)-1) && (r == '-' || r == '.')) {
			return false
		}
	}
	return true
}

// Reserved reports whether a name is refused because nanos3 serves something
// else at that path — worth distinguishing from a merely malformed name.
func Reserved(name string) bool { return reserved[name] }

// Defaults are the storage settings a newly created bucket starts with,
// supplied by the process flags.
type Defaults struct {
	AppendOnly bool
	MaxSize    int64
	Retain     time.Duration
}

// Registry is the live multi-bucket state: the configuration file, the master
// key, and one open store.Store per bucket. Every method is safe for
// concurrent use.
type Registry struct {
	root     string
	confPath string
	master   []byte
	defaults Defaults

	mu     sync.RWMutex
	cfg    *config
	stores map[string]*store.Store
	byKey  map[string]string // access key ID -> bucket name
}

// Open loads (or initializes) the registry rooted at a storage directory.
func Open(root string, defaults Defaults) (*Registry, error) {
	confDir := filepath.Join(root, ConfigDir)
	if err := os.MkdirAll(confDir, 0o700); err != nil {
		return nil, err
	}
	master, err := loadOrCreateMaster(filepath.Join(confDir, masterFile))
	if err != nil {
		return nil, fmt.Errorf("master key: %w", err)
	}
	confPath := filepath.Join(confDir, configFile)
	cfg, err := loadConfig(confPath)
	if err != nil {
		return nil, err
	}
	r := &Registry{
		root: root, confPath: confPath, master: master, defaults: defaults,
		cfg: cfg, stores: map[string]*store.Store{}, byKey: map[string]string{},
	}
	for _, b := range cfg.Buckets {
		st, err := store.Open(r.bucketDir(b.Name), store.Options{
			AppendOnly: b.AppendOnly, MaxSize: b.MaxSize, Retain: b.Retain(),
		})
		if err != nil {
			return nil, fmt.Errorf("opening bucket %q: %w", b.Name, err)
		}
		r.stores[b.Name] = st
	}
	r.reindexKeys()
	return r, nil
}

func (r *Registry) bucketDir(name string) string { return filepath.Join(r.root, name) }

// ConfigDirPath is where nanos3 keeps its own state — ACME caches included, so
// they land outside the bucket namespace.
func (r *Registry) ConfigDirPath() string { return filepath.Join(r.root, ConfigDir) }

// Defaults returns the settings prefilled into the create-bucket form.
func (r *Registry) Defaults() Defaults { return r.defaults }

// reindexKeys rebuilds the access-key lookup table. Callers hold r.mu for
// writing, or are still inside Open.
func (r *Registry) reindexKeys() {
	r.byKey = make(map[string]string, len(r.cfg.Buckets))
	for _, b := range r.cfg.Buckets {
		for _, k := range b.Keys {
			r.byKey[k.ID] = b.Name
		}
	}
}

// find locates a bucket in the config. Callers hold r.mu.
func (r *Registry) find(name string) *Bucket {
	for _, b := range r.cfg.Buckets {
		if b.Name == name {
			return b
		}
	}
	return nil
}

// Store returns the live store for a bucket, or nil if there is no such bucket.
func (r *Registry) Store(name string) *store.Store {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.stores[name]
}

// Names returns every bucket name, sorted.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.cfg.Buckets))
	for _, b := range r.cfg.Buckets {
		names = append(names, b.Name)
	}
	sort.Strings(names)
	return names
}

// Has reports whether a bucket exists. Used on the hot path by virtual-host
// address parsing, so it stays a plain map probe.
func (r *Registry) Has(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.stores[name]
	return ok
}

// Bucket returns a copy of one bucket's configuration.
func (r *Registry) Bucket(name string) (*Bucket, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	b := r.find(name)
	if b == nil {
		return nil, false
	}
	return cloneBucket(b), true
}

// List returns a copy of every bucket's configuration, sorted by name.
func (r *Registry) List() []*Bucket {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Bucket, 0, len(r.cfg.Buckets))
	for _, b := range r.cfg.Buckets {
		out = append(out, cloneBucket(b))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func cloneBucket(b *Bucket) *Bucket {
	c := *b
	c.Keys = append([]Key(nil), b.Keys...)
	return &c
}

// Lookup resolves an access key ID to its bucket, secret, and role. It is
// called on every authenticated request.
func (r *Registry) Lookup(accessKeyID string) (bucket string, secret string, role Role, ok bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	name, ok := r.byKey[accessKeyID]
	if !ok {
		return "", "", "", false
	}
	b := r.find(name)
	if b == nil {
		return "", "", "", false
	}
	for _, k := range b.Keys {
		if k.ID == accessKeyID {
			return name, deriveSecret(r.master, accessKeyID), k.Role, true
		}
	}
	return "", "", "", false
}

// touchInterval is how coarsely last-used is recorded. Fine enough to answer
// "is anything still using this key", coarse enough that the common path is a
// read lock and a map lookup.
const touchInterval = time.Hour

// TouchKey records that a key was just used, so the admin UI can show which
// credentials are still live before one is revoked. Called on every
// authenticated request, so the staleness check happens under the read lock
// and the write lock is taken at most once an hour per key.
func (r *Registry) TouchKey(accessKeyID string) {
	now := time.Now().UTC()
	r.mu.RLock()
	stale := false
	if name, ok := r.byKey[accessKeyID]; ok {
		if b := r.find(name); b != nil {
			for _, k := range b.Keys {
				if k.ID == accessKeyID {
					stale = now.Sub(k.LastUsed) >= touchInterval
					break
				}
			}
		}
	}
	r.mu.RUnlock()
	if !stale {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	name, ok := r.byKey[accessKeyID]
	if !ok {
		return
	}
	b := r.find(name)
	if b == nil {
		return
	}
	for i := range b.Keys {
		if b.Keys[i].ID != accessKeyID {
			continue
		}
		if now.Sub(b.Keys[i].LastUsed) < touchInterval { // another request won the race
			return
		}
		b.Keys[i].LastUsed = now
		saveConfig(r.confPath, r.cfg) // best effort: last-used is not load-bearing
		return
	}
}

// Secret re-derives the secret for a key that belongs to a bucket.
func (r *Registry) Secret(bucket, keyID string) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	b := r.find(bucket)
	if b == nil {
		return "", ErrNoSuchBucket
	}
	for _, k := range b.Keys {
		if k.ID == keyID {
			return deriveSecret(r.master, keyID), nil
		}
	}
	return "", ErrNoSuchKey
}

// SignSession returns the HMAC used to authenticate admin session cookies.
// Domain-separated from S3 secret derivation.
func (r *Registry) SignSession(payload string) []byte {
	return sign(r.master, sessionContext, payload)
}

// NewKey is a freshly minted credential, returned once with its secret so the
// admin UI can display it.
type NewKey struct {
	Key
	Secret string
}

// CreateBucket creates a bucket with the given settings, its directory tree,
// and an initial read-write plus read-only key pair.
func (r *Registry) CreateBucket(name string, appendOnly bool, maxSize int64, retain time.Duration) (*Bucket, []NewKey, error) {
	if !ValidBucketName(name) {
		if Reserved(name) {
			return nil, nil, ErrReserved
		}
		return nil, nil, fmt.Errorf("%q is not a valid bucket name", name)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.find(name) != nil {
		return nil, nil, ErrBucketExists
	}
	now := time.Now().UTC()
	b := &Bucket{Name: name, Created: now, AppendOnly: appendOnly, MaxSize: maxSize, RetainSecs: int64(retain / time.Second)}
	var fresh []NewKey
	for _, spec := range []struct {
		role  Role
		label string
	}{{RoleRW, "read-write"}, {RoleRO, "read-only"}} {
		k, err := r.mintKey(spec.role, spec.label, now)
		if err != nil {
			return nil, nil, err
		}
		b.Keys = append(b.Keys, k.Key)
		fresh = append(fresh, k)
	}

	st, err := store.Open(r.bucketDir(name), store.Options{AppendOnly: appendOnly, MaxSize: maxSize, Retain: retain})
	if err != nil {
		return nil, nil, fmt.Errorf("creating bucket directory: %w", err)
	}
	r.cfg.Buckets = append(r.cfg.Buckets, b)
	if err := saveConfig(r.confPath, r.cfg); err != nil {
		r.cfg.Buckets = r.cfg.Buckets[:len(r.cfg.Buckets)-1]
		return nil, nil, err
	}
	r.stores[name] = st
	r.reindexKeys()
	return cloneBucket(b), fresh, nil
}

// mintKey generates a unique access key ID and its derived secret. Callers
// hold r.mu for writing.
func (r *Registry) mintKey(role Role, label string, now time.Time) (NewKey, error) {
	for attempt := 0; attempt < 8; attempt++ {
		id, err := newAccessKeyID()
		if err != nil {
			return NewKey{}, err
		}
		if _, clash := r.byKey[id]; clash {
			continue
		}
		k := Key{ID: id, Role: role, Label: label, Created: now}
		return NewKey{Key: k, Secret: deriveSecret(r.master, id)}, nil
	}
	return NewKey{}, errors.New("could not generate a unique access key ID")
}

// CreateKey adds another credential to an existing bucket — the first half of
// a key rotation.
func (r *Registry) CreateKey(bucket string, role Role, label string) (NewKey, error) {
	if !role.Valid() {
		return NewKey{}, fmt.Errorf("unknown role %q", role)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.find(bucket)
	if b == nil {
		return NewKey{}, ErrNoSuchBucket
	}
	k, err := r.mintKey(role, label, time.Now().UTC())
	if err != nil {
		return NewKey{}, err
	}
	b.Keys = append(b.Keys, k.Key)
	if err := saveConfig(r.confPath, r.cfg); err != nil {
		b.Keys = b.Keys[:len(b.Keys)-1]
		return NewKey{}, err
	}
	r.byKey[k.ID] = bucket
	return k, nil
}

// RevokeKey removes a credential. Because secrets are derived rather than
// stored, dropping the ID is what makes the secret unusable — there is no
// residue to clean up.
func (r *Registry) RevokeKey(bucket, keyID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.find(bucket)
	if b == nil {
		return ErrNoSuchBucket
	}
	idx := -1
	for i, k := range b.Keys {
		if k.ID == keyID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ErrNoSuchKey
	}
	removed := b.Keys[idx]
	b.Keys = append(b.Keys[:idx:idx], b.Keys[idx+1:]...)
	if err := saveConfig(r.confPath, r.cfg); err != nil {
		b.Keys = append(b.Keys, removed) // order is cosmetic; the set is what matters
		return err
	}
	delete(r.byKey, keyID)
	return nil
}

// UpdateBucket changes a bucket's storage policy, applying it to the live
// store immediately.
func (r *Registry) UpdateBucket(name string, appendOnly bool, maxSize int64, retain time.Duration) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.find(name)
	if b == nil {
		return ErrNoSuchBucket
	}
	prev := *b
	b.AppendOnly, b.MaxSize, b.RetainSecs = appendOnly, maxSize, int64(retain/time.Second)
	if err := saveConfig(r.confPath, r.cfg); err != nil {
		b.AppendOnly, b.MaxSize, b.RetainSecs = prev.AppendOnly, prev.MaxSize, prev.RetainSecs
		return err
	}
	r.stores[name].SetOptions(store.Options{AppendOnly: appendOnly, MaxSize: maxSize, Retain: retain})
	return nil
}

// DeleteBucket removes a bucket, its keys, and everything stored under it.
// Unless force is set it refuses a bucket that still holds objects, so the
// destructive case has to be asked for explicitly.
func (r *Registry) DeleteBucket(name string, force bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.find(name)
	if b == nil {
		return ErrNoSuchBucket
	}
	st := r.stores[name]
	if !force && st != nil && st.Stats().LiveObjects > 0 {
		return ErrNotEmpty
	}
	idx := -1
	for i, x := range r.cfg.Buckets {
		if x.Name == name {
			idx = i
			break
		}
	}
	removed := r.cfg.Buckets[idx]
	r.cfg.Buckets = append(r.cfg.Buckets[:idx:idx], r.cfg.Buckets[idx+1:]...)
	if err := saveConfig(r.confPath, r.cfg); err != nil {
		r.cfg.Buckets = append(r.cfg.Buckets, removed)
		return err
	}
	delete(r.stores, name)
	r.reindexKeys()

	// The config is already durable, so the bucket is gone as far as clients
	// are concerned. Removing the tree can fail without corrupting anything;
	// a leftover directory is just disk to reclaim by hand.
	dir := r.bucketDir(name)
	if !withinRoot(r.root, dir) {
		return fmt.Errorf("refusing to remove %q: outside the storage root", dir)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("bucket removed from configuration, but its directory could not be deleted: %w", err)
	}
	return nil
}

// withinRoot is belt-and-braces before a recursive delete: the name was
// validated on the way in, but this is the call that cannot be taken back.
func withinRoot(root, path string) bool {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Each runs fn for every bucket — housekeeping loops iterate this way.
func (r *Registry) Each(fn func(name string, st *store.Store)) {
	r.mu.RLock()
	pairs := make([][2]any, 0, len(r.stores))
	for name, st := range r.stores {
		pairs = append(pairs, [2]any{name, st})
	}
	r.mu.RUnlock()
	sort.Slice(pairs, func(i, j int) bool { return pairs[i][0].(string) < pairs[j][0].(string) })
	for _, p := range pairs {
		fn(p[0].(string), p[1].(*store.Store))
	}
}
