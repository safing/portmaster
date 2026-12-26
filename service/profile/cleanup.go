package profile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/safing/portmaster/base/database"
	"github.com/safing/portmaster/base/database/query"
	"github.com/safing/portmaster/base/log"
)

// InUseCheck returns whether a running process uses the given profile or was
// started from any of the given paths.
type InUseCheck func(scopedID string, paths []string) bool

// newInUseCheck returns an InUseCheck based on the currently running processes.
var newInUseCheck = func() (InUseCheck, error) {
	return func(string, []string) bool { return false }, nil
}

// SetInUseCheck sets the function used to create checks for whether profiles are
// used by running processes. It must be set by the process package during
// initialization, as the profile package cannot import it.
func SetInUseCheck(newCheck func() (InUseCheck, error)) {
	newInUseCheck = newCheck
}

type pathStatus uint8

const (
	pathExists pathStatus = iota
	pathMissing
	pathUnknown
)

type pathChecker func(path string) pathStatus

// DeadProfile describes a local profile whose matched executable path(s)
// no longer exist on disk.
type DeadProfile struct {
	ID                string     `json:"id"`
	Source            string     `json:"source"`
	ScopedID          string     `json:"scopedID"`
	Name              string     `json:"name"`
	PresentationPath  string     `json:"presentationPath"`
	MissingPaths      []string   `json:"missingPaths"`
	HasCustomSettings bool       `json:"hasCustomSettings"`
	Created           int64      `json:"created"`
	LastEdited        int64      `json:"lastEdited"`
	LastSeen          *time.Time `json:"lastSeen,omitempty"`
	// Revision identifies the content of the profile, see DeadProfileRef.
	Revision string `json:"revision"`
}

// DeadProfileRef references a dead profile that should be deleted.
type DeadProfileRef struct {
	ScopedID string `json:"scopedID"`
	// Revision is the revision of the listed profile. The profile is only deleted
	// if it has not changed since, as it may have gained custom settings.
	Revision string `json:"revision"`
}

// CleanupDeadProfilesResult reports the outcome of deleting requested dead profiles.
type CleanupDeadProfilesResult struct {
	Deleted []string `json:"deleted"`
	Skipped []string `json:"skipped"`
	Failed  []string `json:"failed"`
}

// FindDeadProfiles scans local profiles and returns those that are provably
// tied exclusively to missing executable paths on mounted storage and are not in
// use by a running process.
func FindDeadProfiles() ([]DeadProfile, error) {
	return findDeadProfiles(defaultCheckPath)
}

func findDeadProfiles(checkPath pathChecker) ([]DeadProfile, error) {
	it, err := profileDB.Query(query.New(ProfilesDBPath + MakeScopedID(SourceLocal, "")))
	if err != nil {
		return nil, fmt.Errorf("failed to query profiles: %w", err)
	}

	// Collect all profiles before checking any paths. Queries time out and block
	// other database access when records are not consumed quickly, but accessing
	// the disk may be slow.
	profiles := make([]*Profile, 0)
	for r := range it.Next {
		p, err := EnsureProfile(r)
		if err != nil {
			log.Debugf("profile: failed to parse profile %s during dead profile scan: %s", r.Key(), err)
			continue
		}
		profiles = append(profiles, p)
	}
	if err := it.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate over profiles: %w", err)
	}

	profiles, err = filterDeadProfiles(profiles, checkPath)
	if err != nil {
		return nil, err
	}

	deadProfiles := make([]DeadProfile, 0, len(profiles))
	for _, p := range profiles {
		deadProfiles = append(deadProfiles, describeDeadProfile(p))
	}

	sort.Slice(deadProfiles, func(i, j int) bool {
		aName := strings.ToLower(deadProfiles[i].Name)
		bName := strings.ToLower(deadProfiles[j].Name)
		if aName != bName {
			return aName < bName
		}
		return deadProfiles[i].PresentationPath < deadProfiles[j].PresentationPath
	})

	return deadProfiles, nil
}

// CleanupDeadProfiles deletes the requested local profiles after re-verifying
// that each profile is still dead and has not changed since it was listed.
func CleanupDeadProfiles(refs []DeadProfileRef) *CleanupDeadProfilesResult {
	return cleanupDeadProfiles(refs, defaultCheckPath)
}

func cleanupDeadProfiles(refs []DeadProfileRef, checkPath pathChecker) *CleanupDeadProfilesResult {
	result := &CleanupDeadProfilesResult{
		Deleted: make([]string, 0),
		Skipped: make([]string, 0),
		Failed:  make([]string, 0),
	}

	localPrefix := string(SourceLocal) + "/"
	seen := make(map[string]struct{}, len(refs))

	for _, ref := range refs {
		scopedID := strings.TrimSpace(ref.ScopedID)
		if scopedID == "" {
			continue
		}
		if _, dup := seen[scopedID]; dup {
			continue
		}
		seen[scopedID] = struct{}{}

		if !strings.HasPrefix(scopedID, localPrefix) {
			result.Skipped = append(result.Skipped, scopedID)
			continue
		}

		r, err := profileDB.Get(ProfilesDBPath + scopedID)
		if err != nil {
			if errors.Is(err, database.ErrNotFound) {
				result.Skipped = append(result.Skipped, scopedID)
			} else {
				log.Warningf("profile: failed to load %s for dead profile cleanup: %s", scopedID, err)
				result.Failed = append(result.Failed, scopedID)
			}
			continue
		}

		p, err := EnsureProfile(r)
		if err != nil {
			log.Warningf("profile: failed to parse %s for dead profile cleanup: %s", scopedID, err)
			result.Failed = append(result.Failed, scopedID)
			continue
		}

		// Check every profile right before deleting it, as apps may be installed or
		// started while other profiles are being processed.
		dead, err := filterDeadProfiles([]*Profile{p}, checkPath)
		deleted := false
		if err == nil && len(dead) == 1 {
			deleted, err = deleteDeadProfile(p, ref.Revision)
		}
		switch {
		case err != nil:
			log.Warningf("profile: failed to delete dead profile %s: %s", scopedID, err)
			result.Failed = append(result.Failed, scopedID)
		case deleted:
			result.Deleted = append(result.Deleted, scopedID)
		default:
			result.Skipped = append(result.Skipped, scopedID)
		}
	}

	if len(result.Deleted) > 0 {
		log.Infof("profile: cleaned up %d dead profile(s)", len(result.Deleted))
	}

	return result
}

// deleteDeadProfile deletes the given profile, unless it was deleted or does not
// match the given revision anymore. Paths must be checked before, as doing that
// while holding the lock could block looking up profiles for new connections.
func deleteDeadProfile(p *Profile, revision string) (deleted bool, err error) {
	getProfileLock.Lock()
	defer getProfileLock.Unlock()

	r, err := profileDB.Get(ProfilesDBPath + p.ScopedID())
	switch {
	case errors.Is(err, database.ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	current, err := EnsureProfile(r)
	if err != nil {
		return false, err
	}

	currentRevision := profileRevision(current)
	if currentRevision == "" || currentRevision != revision {
		return false, nil
	}

	if !current.KeyIsSet() {
		current.makeKey()
	}
	if err := current.delete(); err != nil {
		return false, err
	}
	return true, nil
}

// profileRevision returns an identifier for the content of the profile, or an
// empty string on failure. The modified time of the record cannot be used, as it
// only has a resolution of one second.
func profileRevision(p *Profile) string {
	data, err := json.Marshal(p)
	if err != nil {
		log.Warningf("profile: failed to get revision of %s: %s", p.ScopedID(), err)
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// filterDeadProfiles returns the profiles that are dead.
func filterDeadProfiles(profiles []*Profile, checkPath pathChecker) ([]*Profile, error) {
	missing := make([]*Profile, 0, len(profiles))
	for _, p := range profiles {
		paths, eligible := extractExactPathFingerprints(p)
		if eligible && !slices.ContainsFunc(paths, func(exePath string) bool {
			return checkPath(exePath) != pathMissing
		}) {
			missing = append(missing, p)
		}
	}
	if len(missing) == 0 {
		return missing, nil
	}

	// Files of running processes may be missing, eg. when they were replaced by an
	// update or when the process runs in a container. Check this last, as checking
	// the paths may be slow and processes may be started in the meantime.
	inUse, err := newInUseCheck()
	if err != nil {
		return nil, fmt.Errorf("failed to check running processes: %w", err)
	}
	return slices.DeleteFunc(missing, func(p *Profile) bool {
		paths, _ := extractExactPathFingerprints(p)
		return inUse(p.ScopedID(), paths)
	}), nil
}

func describeDeadProfile(p *Profile) DeadProfile {
	paths, _ := extractExactPathFingerprints(p)
	scopedID := p.ScopedID()

	var lastSeen *time.Time
	if ls := meta.GetLastSeen(scopedID); ls != nil {
		copied := *ls
		lastSeen = &copied
	}

	presentationPath := p.PresentationPath
	if presentationPath == "" {
		presentationPath = paths[0]
	}

	return DeadProfile{
		ID:                p.ID,
		Source:            string(p.Source),
		ScopedID:          scopedID,
		Name:              p.Name,
		PresentationPath:  presentationPath,
		MissingPaths:      paths,
		HasCustomSettings: hasCustomSettings(p),
		Created:           p.Created,
		LastEdited:        p.LastEdited,
		LastSeen:          lastSeen,
		Revision:          profileRevision(p),
	}
}

// extractExactPathFingerprints returns the unique exact-path fingerprints of a
// local user profile. It returns eligible=false for special/internal profiles,
// profiles without path fingerprints, or profiles containing any non-exact-path
// fingerprint (such as tag, cmdline, env, prefix, or regex).
func extractExactPathFingerprints(p *Profile) ([]string, bool) {
	if p == nil || p.Source != SourceLocal || p.Internal || isSpecialProfileID(p.ID) || strings.HasPrefix(p.ID, "_") {
		return nil, false
	}

	if len(p.Fingerprints) == 0 {
		if strings.TrimSpace(p.LinkedPath) == "" {
			return nil, false
		}
		return []string{p.LinkedPath}, true
	}

	paths := make([]string, 0, len(p.Fingerprints))
	seen := make(map[string]struct{}, len(p.Fingerprints))
	for _, fp := range p.Fingerprints {
		if fp.Type != FingerprintTypePathID || fp.Operation != FingerprintOperationEqualsID {
			return nil, false
		}
		if strings.TrimSpace(fp.Value) == "" {
			return nil, false
		}
		if _, dup := seen[fp.Value]; dup {
			continue
		}
		seen[fp.Value] = struct{}{}
		paths = append(paths, fp.Value)
	}

	if len(paths) == 0 {
		return nil, false
	}

	return paths, true
}

func hasCustomSettings(p *Profile) bool {
	if p.LastEdited > 0 {
		return true
	}
	return hasConfigValues(p.Config)
}

func hasConfigValues(cfg map[string]any) bool {
	for _, v := range cfg {
		if hasAnyConfigValue(v) {
			return true
		}
	}
	return false
}

func hasAnyConfigValue(v any) bool {
	if v == nil {
		return false
	}
	switch m := v.(type) {
	case map[string]any:
		for _, sub := range m {
			if hasAnyConfigValue(sub) {
				return true
			}
		}
		return false
	case map[any]any:
		for _, sub := range m {
			if hasAnyConfigValue(sub) {
				return true
			}
		}
		return false
	default:
		return true
	}
}

func defaultCheckPath(p string) pathStatus {
	return checkPathForOS(p, runtime.GOOS, os.Stat, os.Lstat, isAvailableDir)
}

func checkPathForOS(
	p, goos string,
	statFn, lstatFn func(string) (fs.FileInfo, error),
	isAvailableDirFn func(string) bool,
) pathStatus {
	// Check this first, as accessing unavailable network shares or mounts can
	// block for a long time.
	root := volumeRoot(p, goos)
	if root == "" || (goos != "windows" && isOnMountableStorage(p)) {
		return pathUnknown
	}

	_, err := statFn(p)
	if err == nil {
		return pathExists
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return pathUnknown
	}

	// Check the nearest existing directory. Do not judge symlinks with a missing
	// target, as the target may be on storage that is not available.
	for current := p; ; current = parentDir(current, root) {
		_, err := statFn(current)
		switch {
		case err == nil:
			if goos == "windows" || isAvailableDirFn(current) {
				return pathMissing
			}
			return pathUnknown
		case !errors.Is(err, fs.ErrNotExist) || current == root:
			return pathUnknown
		}
		if _, err := lstatFn(current); !errors.Is(err, fs.ErrNotExist) {
			return pathUnknown
		}
	}
}

// parentDir returns the parent directory of an absolute path on any OS.
func parentDir(p, root string) string {
	p = strings.TrimRight(p, `/\`)
	if i := strings.LastIndexAny(p, `/\`); i >= len(root) {
		return p[:i]
	}
	return root
}

// isAvailableDir returns whether an app that is missing from the given existing
// directory was really removed.
func isAvailableDir(dir string) bool {
	// Paths of processes never contain symlinks, so this path was entered by hand.
	// The symlink may lead to storage that is not available.
	if resolved, err := filepath.EvalSymlinks(dir); err != nil || resolved != dir {
		return false
	}

	// Storage may be mounted anywhere. The directory it is mounted on usually is
	// empty while the storage is not mounted.
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close() //nolint:errcheck // Only used for reading.
	_, err = f.Readdirnames(1)
	return err == nil
}

// isOnMountableStorage returns whether a Unix path is below one of the standard
// mount points for removable, network or user storage. Mount point directories often remain when
// the storage is not mounted, so a missing file there does not prove anything.
func isOnMountableStorage(p string) bool {
	p = path.Clean(p)
	for _, prefix := range []string{"/media/", "/run/media/", "/mnt/", "/var/mnt/", "/run/user/"} {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

// volumeRoot returns the filesystem root for an absolute path on the target OS,
// or an empty string if the path is not recognized as an absolute local path.
// Network shares (UNC paths) are not local.
func volumeRoot(p, goos string) string {
	if goos != "windows" {
		if strings.HasPrefix(p, "/") {
			return "/"
		}
		return ""
	}

	// Drive-letter paths: C:\... or C:/..., optionally in the extended-length form \\?\C:\...
	prefix := ""
	if strings.HasPrefix(p, `\\?\`) {
		prefix, p = p[:4], p[4:]
	}
	if len(p) >= 3 && isASCIILetter(p[0]) && p[1] == ':' && isWindowsSep(p[2]) {
		return prefix + p[:2] + `\`
	}

	return ""
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isWindowsSep(b byte) bool {
	return b == '\\' || b == '/'
}
