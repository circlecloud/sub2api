package lmdetector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var defaultSources = []string{
	"https://lm.ikale.io/data/",
	"https://cdn.jsdmirror.com/npm/lmfpd-data@latest/",
}

type Option func(*Manager) error

type Manager struct {
	root    string
	client  *http.Client
	sources []*url.URL
	limits  Limits
	update  sync.Mutex
	mu      sync.RWMutex
	active  *Snapshot
}

func WithHTTPClient(client *http.Client) Option {
	return func(m *Manager) error {
		if client == nil {
			return errors.New("nil HTTP client")
		}
		copy := *client
		m.client = &copy
		return nil
	}
}

// WithSources explicitly configures trusted publication roots. Production roots
// require HTTPS. Plain HTTP is allowed only for explicitly injected loopback
// sources, for local mirrors and deterministic tests.
func WithSources(sources ...string) Option {
	return func(m *Manager) error {
		if len(sources) == 0 || len(sources) > 8 {
			return errors.New("one to eight reference sources are required")
		}
		parsed := make([]*url.URL, 0, len(sources))
		for _, source := range sources {
			u, err := parseSource(source)
			if err != nil {
				return err
			}
			parsed = append(parsed, u)
		}
		m.sources = parsed
		return nil
	}
}

func WithLimits(limits Limits) Option {
	return func(m *Manager) error {
		defaults := defaultLimits()
		if limits.ManifestBytes != 0 {
			defaults.ManifestBytes = limits.ManifestBytes
		}
		if limits.CompressedBytes != 0 {
			defaults.CompressedBytes = limits.CompressedBytes
		}
		if limits.DetectorBytes != 0 {
			defaults.DetectorBytes = limits.DetectorBytes
		}
		if limits.ArchiveBytes != 0 {
			defaults.ArchiveBytes = limits.ArchiveBytes
		}
		if limits.MaxParts != 0 {
			defaults.MaxParts = limits.MaxParts
		}
		if limits.MaxModels != 0 {
			defaults.MaxModels = limits.MaxModels
		}
		if defaults.ManifestBytes < 1 || defaults.ManifestBytes > 8<<20 || defaults.CompressedBytes < 1 || defaults.CompressedBytes > 512<<20 || defaults.DetectorBytes < 1 || defaults.DetectorBytes > 512<<20 || defaults.ArchiveBytes < 1 || defaults.ArchiveBytes > 1<<30 || defaults.MaxParts < 1 || defaults.MaxParts > 256 || defaults.MaxModels < 1 || defaults.MaxModels > 8192 {
			return errors.New("invalid reference bundle limits")
		}
		m.limits = defaults
		return nil
	}
}

func NewManager(root string, options ...Option) (*Manager, error) {
	if root == "" {
		return nil, errors.New("reference data root is required")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	m := &Manager{root: absolute, client: &http.Client{Timeout: 90 * time.Second}, limits: defaultLimits()}
	if err := WithSources(defaultSources...)(m); err != nil {
		return nil, err
	}
	for _, option := range options {
		if option == nil {
			return nil, errors.New("nil manager option")
		}
		if err := option(m); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(m.root, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(m.root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("reference data root must be a real directory")
	}
	return m, nil
}

func (m *Manager) Active() (*Snapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.active == nil {
		return nil, ErrNotReady
	}
	return m.active, nil
}

func (m *Manager) Metadata() (Metadata, error) {
	snapshot, err := m.Active()
	if err != nil {
		return Metadata{}, err
	}
	return snapshot.Metadata(), nil
}

func (m *Manager) activate(snapshot *Snapshot) *Snapshot {
	m.mu.Lock()
	m.active = snapshot
	m.mu.Unlock()
	return snapshot
}

// Load restores exactly the content-addressed version persisted by the caller.
// Failure never changes the current usable snapshot.
func (m *Manager) Load(ctx context.Context, version string) (*Snapshot, error) {
	m.update.Lock()
	defer m.update.Unlock()
	if !validHash(version) {
		return nil, errors.New("invalid reference bundle version")
	}
	snapshot, err := m.readVersion(ctx, filepath.Join(m.root, version), version)
	if err != nil {
		return nil, err
	}
	return m.activate(snapshot), nil
}

func readRegular(file string, limit int64) ([]byte, error) {
	info, err := os.Lstat(file)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("reference file is not regular or exceeds size limit")
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readBounded(f, limit)
}

func (m *Manager) readVersion(ctx context.Context, dir, version string) (*Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("reference version directory is unavailable")
	}
	manifest, err := readRegular(filepath.Join(dir, manifestFile), m.limits.ManifestBytes)
	if err != nil {
		return nil, err
	}
	if hashBytes(manifest) != version {
		return nil, errors.New("manifest version hash mismatch")
	}
	bundle, err := parseBundle(manifest, m.limits)
	if err != nil {
		return nil, err
	}
	binary, err := readRegular(filepath.Join(dir, detectorFile), m.limits.DetectorBytes)
	if err != nil {
		return nil, err
	}
	if hashBytes(binary) != bundle.Files[detectorFile].SHA256 {
		return nil, errors.New("detector SHA256 mismatch")
	}
	bank, err := readRegular(filepath.Join(dir, bankFile), m.limits.ManifestBytes)
	if err != nil {
		return nil, err
	}
	if err := validateBank(bank, bundle); err != nil {
		return nil, err
	}
	sourceData, err := readRegular(filepath.Join(dir, sourceFile), m.limits.ManifestBytes)
	if err != nil {
		return nil, err
	}
	var recorded Metadata
	if err := rejectDuplicateKeys(sourceData); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(sourceData, &recorded); err != nil {
		return nil, err
	}
	metadata := metadataFor(bundle, manifest, recorded.Source)
	if recorded.Version != metadata.Version || recorded.SHA256 != metadata.SHA256 || recorded.ManifestSHA256 != metadata.ManifestSHA256 {
		return nil, errors.New("reference source metadata does not match manifest")
	}
	detector, err := loadSDK(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("load local detector: %w", err)
	}
	if detector.BuiltAt() != metadata.BuiltAt {
		return nil, errors.New("detector build does not match manifest")
	}
	tau, valid := readProbabilityTemperature(binary, metadata.Models)
	return &Snapshot{detector: detector, metadata: metadata, probabilityTau: tau, probabilityTauValid: valid}, nil
}

func validateBank(data []byte, bundle *Bundle) error {
	if err := rejectDuplicateKeys(data); err != nil {
		return err
	}
	var bank struct {
		BuiltAt string  `json:"built_at"`
		Models  []Model `json:"models"`
	}
	if err := json.Unmarshal(data, &bank); err != nil {
		return err
	}
	if bank.BuiltAt != bundle.BuiltAt || len(bank.Models) != len(bundle.Models) {
		return errors.New("bank metadata does not match bundle")
	}
	for index, model := range bank.Models {
		if model != bundle.Models[index] {
			return errors.New("bank model metadata does not match bundle")
		}
	}
	return nil
}

func (m *Manager) install(ctx context.Context, stage string, bundle *Bundle, manifest []byte, source string) (*Snapshot, error) {
	metadata := metadataFor(bundle, manifest, source)
	bank, err := json.Marshal(struct {
		BuiltAt string  `json:"built_at"`
		Models  []Model `json:"models"`
	}{BuiltAt: bundle.BuiltAt, Models: bundle.Models})
	if err != nil {
		return nil, err
	}
	sourceData, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	for name, data := range map[string][]byte{manifestFile: manifest, bankFile: bank, sourceFile: sourceData} {
		if err := os.WriteFile(filepath.Join(stage, name), data, 0600); err != nil {
			return nil, err
		}
	}
	snapshot, err := m.readVersion(ctx, stage, metadata.Version)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	destination := filepath.Join(m.root, metadata.Version)
	if _, err := os.Lstat(destination); err == nil {
		// Reference content is immutable; the publication source records this
		// activation. Reuse the verified content and atomically replace only
		// its source record, leaving every existing snapshot unchanged.
		reused, err := m.readVersion(ctx, destination, metadata.Version)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := os.Rename(filepath.Join(stage, sourceFile), filepath.Join(destination, sourceFile)); err != nil {
			return nil, err
		}
		snapshot = &Snapshot{detector: reused.detector, metadata: metadata,
			probabilityTau: reused.probabilityTau, probabilityTauValid: reused.probabilityTauValid}
	} else if !os.IsNotExist(err) {
		return nil, err
	} else if err := os.Rename(stage, destination); err != nil {
		return nil, err
	}
	return m.activate(snapshot), nil
}
