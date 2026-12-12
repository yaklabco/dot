package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"
)

// Manifest tracks installed package state
type Manifest struct {
	Version    string                 `json:"version"`
	UpdatedAt  time.Time              `json:"updated_at"`
	Packages   map[string]PackageInfo `json:"packages"`
	Hashes     map[string]string      `json:"hashes"`
	Repository *RepositoryInfo        `json:"repository,omitempty"`
	Doctor     *DoctorState           `json:"doctor,omitempty"`
}

// PackageSource indicates how a package was installed
type PackageSource string

const (
	// SourceManaged indicates package was installed via manage command
	SourceManaged PackageSource = "managed"
	// SourceAdopted indicates package was created via adopt command
	SourceAdopted PackageSource = "adopted"
)

// Member records the exact package-relative destination for a target link.
// A linked directory may refer to the package root itself (".").
type Member struct {
	Path      string `json:"path"`
	Directory bool   `json:"directory,omitempty"`
	Symlink   bool   `json:"symlink,omitempty"`
	Adopted   bool   `json:"adopted,omitempty"`
}

// PackageInfo contains installation metadata for a package
type PackageInfo struct {
	Members      map[string]Member   `json:"members,omitempty"`
	Recovered    bool                `json:"recovered,omitempty"`
	Name         string              `json:"name"`
	InstalledAt  time.Time           `json:"installed_at"`
	LinkCount    int                 `json:"link_count"`
	Links        []string            `json:"links"`
	Backups      map[string]string   `json:"backups,omitempty"`       // target path -> backup path
	PriorBackups map[string][]string `json:"prior_backups,omitempty"` // target path -> older copies
	Source       PackageSource       `json:"source,omitempty"`        // How package was installed (adopted vs managed)
	TargetDir    string              `json:"target_dir,omitempty"`    // Target directory where symlinks are created
	PackageDir   string              `json:"package_dir,omitempty"`   // Package directory containing source files
}

// RepositoryInfo contains metadata about the cloned repository.
type RepositoryInfo struct {
	// URL is the git repository URL.
	URL string `json:"url"`

	// Branch is the cloned branch name.
	Branch string `json:"branch"`

	// ClonedAt is the timestamp when the repository was cloned.
	ClonedAt time.Time `json:"cloned_at"`

	// CommitSHA is the commit hash at clone time (optional).
	CommitSHA string `json:"commit_sha,omitempty"`

	// Profile is the bootstrap profile selected at clone time (optional).
	// Manifests written before this field existed simply omit it.
	Profile string `json:"profile,omitempty"`
}

// DoctorState tracks ignored symlinks and patterns for doctor diagnostics.
type DoctorState struct {
	IgnoredTargetPatterns []string               `json:"ignored_target_patterns,omitempty"`
	IgnoredLinks          map[string]IgnoredLink `json:"ignored_links,omitempty"`
	IgnoredPatterns       []string               `json:"ignored_patterns,omitempty"`
}

// IgnoredLink represents a symlink that user has acknowledged and wants to ignore.
type IgnoredLink struct {
	Target         string    `json:"target"`
	TargetHash     string    `json:"target_hash"` // SHA256 of target path for change detection
	AcknowledgedAt time.Time `json:"acknowledged_at"`
	Reason         string    `json:"reason,omitempty"`
}

// New creates a new empty manifest
func New() Manifest {
	return Manifest{
		Version:   "1.0",
		UpdatedAt: time.Now(),
		Packages:  make(map[string]PackageInfo),
		Hashes:    make(map[string]string),
	}
}

// AddPackage adds or updates package information
func (m *Manifest) AddPackage(pkg PackageInfo) {
	m.Packages[pkg.Name] = pkg
	m.UpdatedAt = time.Now()
}

// RemovePackage removes package from manifest
func (m *Manifest) RemovePackage(name string) bool {
	if _, exists := m.Packages[name]; !exists {
		return false
	}
	delete(m.Packages, name)
	delete(m.Hashes, name)
	m.UpdatedAt = time.Now()
	return true
}

// GetPackage retrieves package information
func (m *Manifest) GetPackage(name string) (PackageInfo, bool) {
	pkg, exists := m.Packages[name]
	return pkg, exists
}

// SetHash updates content hash for package
func (m *Manifest) SetHash(name, hash string) {
	m.Hashes[name] = hash
	m.UpdatedAt = time.Now()
}

// GetHash retrieves content hash for package
func (m *Manifest) GetHash(name string) (string, bool) {
	hash, exists := m.Hashes[name]
	return hash, exists
}

// PackageList returns all packages as slice
func (m *Manifest) PackageList() []PackageInfo {
	packages := make([]PackageInfo, 0, len(m.Packages))
	for _, pkg := range m.Packages {
		packages = append(packages, pkg)
	}
	return packages
}

// SetRepository sets the repository information for the manifest.
func (m *Manifest) SetRepository(info RepositoryInfo) {
	m.Repository = &info
	m.UpdatedAt = time.Now()
}

// GetRepository retrieves the repository information.
// Returns the repository info and true if set, or empty info and false if not set.
func (m *Manifest) GetRepository() (RepositoryInfo, bool) {
	if m.Repository == nil {
		return RepositoryInfo{}, false
	}
	return *m.Repository, true
}

// ClearRepository removes the repository information from the manifest.
func (m *Manifest) ClearRepository() {
	m.Repository = nil
	m.UpdatedAt = time.Now()
}

// EnsureDoctorState initializes the doctor state if it doesn't exist.
// It also initializes nil sub-fields on a partially populated state, which
// occurs when a manifest is loaded from JSON that omitted one of them.
func (m *Manifest) EnsureDoctorState() {
	if m.Doctor == nil {
		m.Doctor = &DoctorState{}
	}
	if m.Doctor.IgnoredLinks == nil {
		m.Doctor.IgnoredLinks = make(map[string]IgnoredLink)
	}
	if m.Doctor.IgnoredPatterns == nil {
		m.Doctor.IgnoredPatterns = []string{}
	}
}

// AddIgnoredLink adds a symlink to the ignore list.
func (m *Manifest) AddIgnoredLink(path, target, reason string) {
	m.EnsureDoctorState()
	m.Doctor.IgnoredLinks[path] = IgnoredLink{
		Target:         target,
		TargetHash:     hashString(target),
		AcknowledgedAt: time.Now(),
		Reason:         reason,
	}
	m.UpdatedAt = time.Now()
}

// RemoveIgnoredLink removes a symlink from the ignore list.
// Returns true if the link was found and removed, false otherwise.
func (m *Manifest) RemoveIgnoredLink(path string) bool {
	if m.Doctor == nil || m.Doctor.IgnoredLinks == nil {
		return false
	}
	_, exists := m.Doctor.IgnoredLinks[path]
	if exists {
		delete(m.Doctor.IgnoredLinks, path)
		m.UpdatedAt = time.Now()
	}
	return exists
}

// AddIgnoredPattern adds a glob pattern to the ignore list.
// Adding a pattern that is already present is a no-op.
func (m *Manifest) AddIgnoredPattern(pattern string) {
	m.EnsureDoctorState()
	if target, ok := strings.CutPrefix(pattern, "target:"); ok {
		if !slices.Contains(m.Doctor.IgnoredTargetPatterns, target) {
			m.Doctor.IgnoredTargetPatterns = append(m.Doctor.IgnoredTargetPatterns, target)
			m.UpdatedAt = time.Now()
		}
		return
	}
	if slices.Contains(m.Doctor.IgnoredPatterns, pattern) {
		return
	}
	m.Doctor.IgnoredPatterns = append(m.Doctor.IgnoredPatterns, pattern)
	m.UpdatedAt = time.Now()
}

// RemoveIgnoredPattern removes a glob pattern from the ignore list.
// Returns true if the pattern was found and removed, false otherwise.
func (m *Manifest) RemoveIgnoredPattern(pattern string) bool {
	if m.Doctor == nil {
		return false
	}
	if target, ok := strings.CutPrefix(pattern, "target:"); ok {
		idx := slices.Index(m.Doctor.IgnoredTargetPatterns, target)
		if idx < 0 {
			return false
		}
		m.Doctor.IgnoredTargetPatterns = slices.Delete(m.Doctor.IgnoredTargetPatterns, idx, idx+1)
		m.UpdatedAt = time.Now()
		return true
	}
	for i, existing := range m.Doctor.IgnoredPatterns {
		if existing == pattern {
			m.Doctor.IgnoredPatterns = append(m.Doctor.IgnoredPatterns[:i], m.Doctor.IgnoredPatterns[i+1:]...)
			m.UpdatedAt = time.Now()
			return true
		}
	}
	return false
}

// hashString computes SHA256 hash of a string.
func hashString(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
