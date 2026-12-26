package profile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/safing/portmaster/base/database"
	"github.com/safing/portmaster/base/database/query"
	"github.com/safing/portmaster/base/log"
)

// inUseCheck returns whether the profile is used by a running process.
var inUseCheck = func(scopedID string) bool { return false }

// SetInUseCheck sets the function used to check whether a profile is used by a
// running process. It must be set by the process package during initialization,
// as the profile package cannot import it.
func SetInUseCheck(check func(scopedID string) bool) {
	inUseCheck = check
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

	deadProfiles := make([]DeadProfile, 0)
	for _, p := range profiles {
		if dead, ok := evaluateDeadProfile(p, checkPath); ok {
			deadProfiles = append(deadProfiles, *dead)
		}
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
// that each profile is still dead.
func CleanupDeadProfiles(scopedIDs []string) *CleanupDeadProfilesResult {
	return cleanupDeadProfiles(scopedIDs, defaultCheckPath)
}

func cleanupDeadProfiles(scopedIDs []string, checkPath pathChecker) *CleanupDeadProfilesResult {
	result := &CleanupDeadProfilesResult{
		Deleted: make([]string, 0),
		Skipped: make([]string, 0),
		Failed:  make([]string, 0),
	}

	localPrefix := string(SourceLocal) + "/"
	seen := make(map[string]struct{}, len(scopedIDs))

	for _, rawID := range scopedIDs {
		scopedID := strings.TrimSpace(rawID)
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

		if _, dead := evaluateDeadProfile(p, checkPath); !dead {
			result.Skipped = append(result.Skipped, scopedID)
			continue
		}

		deleted, err := deleteDeadProfile(p)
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

// deleteDeadProfile deletes the given profile, unless it was changed or deleted
// since it was loaded. Paths must be checked before, as doing that while
// holding the lock could block looking up profiles for new connections.
func deleteDeadProfile(p *Profile) (deleted bool, err error) {
	getProfileLock.Lock()
	defer getProfileLock.Unlock()

	current, err := profileDB.Get(ProfilesDBPath + p.ScopedID())
	switch {
	case errors.Is(err, database.ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	case current.Meta().Modified != p.Meta().Modified:
		return false, nil
	}

	if !p.KeyIsSet() {
		p.makeKey()
	}

	if err := p.delete(); err != nil {
		return false, err
	}
	return true, nil
}

func evaluateDeadProfile(p *Profile, checkPath pathChecker) (*DeadProfile, bool) {
	paths, eligible := extractExactPathFingerprints(p)
	if !eligible {
		return nil, false
	}

	scopedID := p.ScopedID()
	for _, exePath := range paths {
		if checkPath(exePath) != pathMissing {
			return nil, false
		}
	}

	// Files of running processes may be missing, eg. when they were replaced by an
	// update or when the process runs in a container.
	if inUseCheck(scopedID) {
		return nil, false
	}

	var lastSeen *time.Time
	if ls := meta.GetLastSeen(scopedID); ls != nil {
		copied := *ls
		lastSeen = &copied
	}

	presentationPath := p.PresentationPath
	if presentationPath == "" {
		presentationPath = paths[0]
	}

	return &DeadProfile{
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
	}, true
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
	return checkPathForOS(p, runtime.GOOS, os.Stat)
}

func checkPathForOS(p, goos string, statFn func(string) (fs.FileInfo, error)) pathStatus {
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

	if goos == "windows" {
		if _, rootErr := statFn(root); rootErr != nil {
			return pathUnknown
		}
	}

	return pathMissing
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
