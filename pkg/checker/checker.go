package checker

import (
	"context"
	"strconv"
	"strings"
	"sync"

	"github.com/chimanjain/gomajor/internal/modpath"
	"github.com/chimanjain/gomajor/pkg/model"
	"golang.org/x/mod/semver"
	"golang.org/x/sync/errgroup"
)

// ModChecker is the interface satisfied by *Client and accepted by config.Config.
// It allows callers to substitute a test double without constructing a real HTTP
// client.
type ModChecker interface {
	// Check analyses a single module and returns update information.
	Check(ctx context.Context, modPath, modVersion string, maxProbe int) ModuleInfo
	// Close releases any idle HTTP connections held by the implementation.
	Close()
}

// ModuleInfo holds information about a module and any discovered major update.
type ModuleInfo = model.DependencyInfo

type candResult struct {
	major int
	path  string
	ver   string
	ok    bool
}

// ProbeWaveSize is the number of consecutive candidate major versions probed
// per wave in FindLatestMajor. Probing stops early when an entire wave misses.
const ProbeWaveSize = 2

// FindLatestMajor probes the Go proxy for higher major versions beyond currentMajor,
// up to a configurable ceiling. It probes in small concurrent waves and stops early
// after ProbeWaveSize consecutive misses, returning the highest major version found.
func (c *Client) FindLatestMajor(ctx context.Context, basePath string, currentMajor int, maxProbe int, sep string) (latestMajor int, latestPath string, latestVer string) {
	latestMajor = currentMajor
	latestPath = modpath.NextMajorPath(basePath, currentMajor, sep)
	if maxProbe <= 0 {
		return latestMajor, latestPath, latestVer
	}

	probeBase := currentMajor
	if probeBase == 0 && sep == "/" {
		probeBase = 1
	}

	consecutiveMisses := 0
	for offset := 0; offset < maxProbe; offset += ProbeWaveSize {
		waveLen := min(ProbeWaveSize, maxProbe-offset)
		var waveResults [ProbeWaveSize]candResult
		var waveUncached [ProbeWaveSize]int
		uncachedCount := 0

		for j := range waveResults {
			if j >= waveLen {
				break
			}
			cand := probeBase + 1 + offset + j
			candPath := modpath.NextMajorPath(basePath, cand, sep)
			if verVal, ok := c.latestCache.Load(candPath); ok {
				vStr, _ := verVal.(string)
				waveResults[j] = candResult{major: cand, path: candPath, ver: vStr, ok: vStr != ""}
			} else {
				waveResults[j] = candResult{major: cand, path: candPath}
				waveUncached[uncachedCount] = j
				uncachedCount++
			}
		}

		if uncachedCount == 1 {
			idx := waveUncached[0]
			ver, ok := c.latestVersion(ctx, waveResults[idx].path)
			waveResults[idx].ver = ver
			waveResults[idx].ok = ok
		} else if uncachedCount > 1 {
			g, gCtx := errgroup.WithContext(ctx)
			for k := range uncachedCount {
				idx := waveUncached[k]
				g.Go(func() error {
					if gCtx.Err() != nil {
						return gCtx.Err()
					}
					ver, ok := c.latestVersion(gCtx, waveResults[idx].path)
					waveResults[idx].ver = ver
					waveResults[idx].ok = ok
					return nil
				})
			}
			_ = g.Wait()
		}

		for j, res := range waveResults {
			if j >= waveLen {
				break
			}
			if res.ok {
				latestMajor, latestPath, latestVer = res.major, res.path, res.ver
				consecutiveMisses = 0
			} else {
				consecutiveMisses++
			}
		}

		if consecutiveMisses >= ProbeWaveSize {
			break
		}
	}

	return latestMajor, latestPath, latestVer
}

// Check analyses a single module (path + version from go.mod) and returns a ModuleInfo.
func (c *Client) Check(ctx context.Context, modPath, modVersion string, maxProbe int) ModuleInfo {
	basePath, currentMajor, sep := modpath.ParseModulePath(modPath)
	if semver.IsValid(modVersion) {
		if mv, err := strconv.Atoi(strings.TrimPrefix(semver.Major(modVersion), "v")); err == nil {
			if mv == 0 && currentMajor == 1 && sep == "/" {
				currentMajor = 0
			} else if mv > currentMajor {
				currentMajor = mv
			}
		}
	}

	info := ModuleInfo{
		Module:          modPath,
		CurrentVersion:  modVersion,
		LatestMajorPath: modPath,
		CalculationMetadata: model.CalculationMetadata{
			Current:      modPath,
			BasePath:     basePath,
			CurrentMajor: currentMajor,
			LatestMajor:  currentMajor,
			Separator:    sep,
		},
	}

	if c.privateMatcher.isPrivate(modPath) || c.privateMatcher.isPrivate(basePath) {
		return info
	}

	checkMinor := func() {
		if lm, ok := c.latestVersion(ctx, modPath); ok && lm != "" && semver.Compare(lm, modVersion) > 0 {
			// For v0 modules using slash paths, a v1.x release on the same path is a major semver transition, not a minor update.
			if currentMajor == 0 && sep == "/" && semver.Major(lm) != "v0" {
				return
			}
			info.LatestMinorVersion, info.HasMinorUpdate = lm, true
		}
	}
	checkMajor := func() {
		maj, path, ver := c.FindLatestMajor(ctx, basePath, currentMajor, maxProbe, sep)
		if maj > currentMajor {
			info.LatestMajor, info.LatestMajorPath, info.LatestMajorVersion = maj, path, ver
			info.HasUpdate = true
			return
		}
		// v0 -> v1 remains on the un-suffixed module path when sep == "/"; check @latest for a v1 release.
		if currentMajor == 0 && sep == "/" {
			if lm, ok := c.latestVersion(ctx, modPath); ok && lm != "" && semver.Major(lm) == "v1" {
				info.LatestMajor = 1
				info.LatestMajorPath = modPath
				info.LatestMajorVersion = lm
				info.HasUpdate = true
			}
		}
	}

	var wg sync.WaitGroup
	if !c.DisableMinor {
		wg.Go(checkMinor)
	}
	if !c.DisableMajor {
		checkMajor()
	}
	wg.Wait()

	return info
}
