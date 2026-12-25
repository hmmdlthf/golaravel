// Package appupdate tells apps that a newer version of them is out.
//
// A web app compares the build it was served with (the page's app-build-id)
// with the server's, and offers to reload. An installed app (Android, iOS,
// Windows, macOS, Linux) compares its version with the rule for it: a newer
// one is offered, and below the minimum it has to be installed first.
//
// The Flutter client (AppUpdateController and AppUpdateGate) shows both.
package appupdate

import (
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/context"
	"github.com/hmmdlthf/golaravel/pkg/router"
)

// Platform defines target client environments.
type Platform string

const (
	PlatformWeb     Platform = "web"
	PlatformAndroid Platform = "android"
	PlatformIOS     Platform = "ios"
	PlatformWindows Platform = "windows"
	PlatformMacOS   Platform = "macos"
	PlatformLinux   Platform = "linux"
	PlatformAll     Platform = "all"
)

// AppRule defines the version requirements and upgrade policies for a mobile or client app.
type AppRule struct {
	LatestVersion  string    `json:"latest_version"`            // e.g. "1.4.0"
	LatestBuild    int       `json:"latest_build,omitempty"`    // e.g. 14 (numeric build number)
	MinimumVersion string    `json:"minimum_version,omitempty"` // e.g. "1.2.0". If client < MinimumVersion => ForceUpdate = true
	MinimumBuild   int       `json:"minimum_build,omitempty"`   // e.g. 10. If client < MinimumBuild => ForceUpdate = true
	ForceUpdate    bool      `json:"force_update,omitempty"`    // If true, any version < Latest is forced
	Title          string    `json:"title,omitempty"`           // Custom notification title (e.g. "Update Required")
	Message        string    `json:"message,omitempty"`         // Custom notification body
	UpdateURL      string    `json:"update_url,omitempty"`      // Play Store, App Store, or direct APK download URL
	ReleaseNotes   string    `json:"release_notes,omitempty"`   // Changelog or description
	ReleasedAt     time.Time `json:"released_at,omitempty"`
}

// WebRule defines the versioning and reload prompt rules for Web / Admin applications.
type WebRule struct {
	BuildID       string        `json:"build_id"`                 // Unique build identifier (commit hash, timestamp, or release ID)
	Version       string        `json:"version"`                  // e.g. "1.4.0"
	ForceReload   bool          `json:"force_reload,omitempty"`   // If true, clients must reload immediately (blocking overlay)
	CheckInterval time.Duration `json:"check_interval,omitempty"` // Polling interval for web clients (default 5m)
	Title         string        `json:"title,omitempty"`          // e.g. "System Update Available"
	Message       string        `json:"message,omitempty"`        // e.g. "Reload to start using it."
}

// CheckQuery represents a client version check request.
type CheckQuery struct {
	Platform string `json:"platform"`           // "web", "android", "ios"
	App      string `json:"app"`                // e.g. "user_app", "partner_worker", "admin"
	Version  string `json:"version"`            // Client's current semantic version (e.g. "1.3.1")
	Build    int    `json:"build,omitempty"`    // Client's current build number (e.g. 12)
	BuildID  string `json:"build_id,omitempty"` // Client's current web build ID
}

// CheckResult is returned by the update check API.
type CheckResult struct {
	UpdateAvailable      bool   `json:"update_available"`
	ForceUpdate          bool   `json:"force_update"` // If true, client cannot proceed without updating / reloading
	LatestVersion        string `json:"latest_version"`
	LatestBuild          int    `json:"latest_build,omitempty"`
	MinimumVersion       string `json:"minimum_version,omitempty"`
	MinimumBuild         int    `json:"minimum_build,omitempty"`
	CurrentVersion       string `json:"current_version,omitempty"`
	CurrentBuild         int    `json:"current_build,omitempty"`
	BuildID              string `json:"build_id,omitempty"` // Returned for web applications
	Title                string `json:"title,omitempty"`
	Message              string `json:"message,omitempty"`
	UpdateURL            string `json:"update_url,omitempty"`
	ReleaseNotes         string `json:"release_notes,omitempty"`
	CheckIntervalSeconds int    `json:"check_interval_seconds,omitempty"`
}

// The words used when a rule has none of its own.
const (
	DefaultWebTitle        = "A new version is ready"
	DefaultWebMessage      = "Reload to start using it."
	DefaultAppTitle        = "A new version is ready"
	DefaultAppMessage      = "Update the app to get the latest improvements."
	DefaultRequiredTitle   = "Update to continue"
	DefaultRequiredMessage = "This version of the app no longer works. Install the new one to continue."
)

// Manager manages system update policies for web and mobile clients.
type Manager struct {
	mu     sync.RWMutex
	web    WebRule
	mobile map[string]AppRule
}

// New creates an initialized Manager.
func New() *Manager {
	return &Manager{
		web: WebRule{
			CheckInterval: 5 * time.Minute,
			Title:         DefaultWebTitle,
			Message:       DefaultWebMessage,
		},
		mobile: make(map[string]AppRule),
	}
}

// SetWeb configures update and reload policies for web applications.
func (m *Manager) SetWeb(rule WebRule) *Manager {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rule.CheckInterval <= 0 {
		rule.CheckInterval = 5 * time.Minute
	}
	if rule.Title == "" {
		rule.Title = DefaultWebTitle
	}
	if rule.Message == "" {
		rule.Message = DefaultWebMessage
	}
	m.web = rule
	return m
}

// GetWeb returns the current WebRule.
func (m *Manager) GetWeb() WebRule {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.web
}

// SetMobile sets the rule of an installed app. key is an app identifier
// ("till"), a platform ("android", "ios", "windows", "macos", "linux"), both
// ("till:android", for an app with a download address per platform), or
// "default". The most exact one is used.
func (m *Manager) SetMobile(key string, rule AppRule) *Manager {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mobile[normalKey(key)] = rule
	return m
}

func normalKey(key string) string { return strings.ToLower(strings.TrimSpace(key)) }

// LoadEnv sets the rules of installed apps from environment variables, per
// platform: <prefix>ANDROID_LATEST, _MINIMUM (below it the update is
// required), _URL (where to get it) and _NOTES; likewise IOS, WINDOWS, MACOS,
// LINUX and DEFAULT. A platform without LATEST or MINIMUM gets no rule.
func (m *Manager) LoadEnv(prefix string) *Manager {
	for _, key := range []string{"default", string(PlatformAndroid), string(PlatformIOS), string(PlatformWindows), string(PlatformMacOS), string(PlatformLinux)} {
		get := func(name string) string {
			return strings.TrimSpace(os.Getenv(prefix + strings.ToUpper(key) + "_" + name))
		}
		rule := AppRule{LatestVersion: get("LATEST"), MinimumVersion: get("MINIMUM"), UpdateURL: get("URL"), ReleaseNotes: get("NOTES")}
		if rule.LatestVersion != "" || rule.MinimumVersion != "" {
			m.SetMobile(key, rule)
		}
	}
	return m
}

// rule finds the rule for an app on a platform, the most exact first.
func (m *Manager) rule(app, platform string) (AppRule, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	app, platform = normalKey(app), normalKey(platform)
	for _, key := range []string{app + ":" + platform, app, platform, "default", "all"} {
		if rule, ok := m.mobile[key]; ok && key != "" {
			return rule, true
		}
	}
	return AppRule{}, false
}

// GetMobile retrieves the update rule for the given app key or platform.
func (m *Manager) GetMobile(key string) (AppRule, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	norm := strings.ToLower(strings.TrimSpace(key))
	if rule, ok := m.mobile[norm]; ok {
		return rule, true
	}
	// Fallback to "default" or "all"
	if rule, ok := m.mobile["default"]; ok {
		return rule, true
	}
	if rule, ok := m.mobile["all"]; ok {
		return rule, true
	}
	return AppRule{}, false
}

// Check evaluates client version against current policies.
func (m *Manager) Check(q CheckQuery) CheckResult {
	platform := strings.ToLower(strings.TrimSpace(q.Platform))

	// 1. Web client check
	if platform == "web" {
		m.mu.RLock()
		web := m.web
		m.mu.RUnlock()

		intervalSecs := int(web.CheckInterval.Seconds())
		if intervalSecs <= 0 {
			intervalSecs = 300
		}

		// If client provided a BuildID or Version, compare
		updateAvailable := false
		if q.BuildID != "" && web.BuildID != "" {
			updateAvailable = (q.BuildID != web.BuildID)
		} else if q.Version != "" {
			if web.BuildID != "" && q.Version == web.BuildID {
				updateAvailable = false
			} else if web.BuildID != "" && !strings.Contains(q.Version, ".") {
				updateAvailable = (q.Version != web.BuildID)
			} else if web.Version != "" {
				updateAvailable = (CompareVersions(q.Version, web.Version) < 0)
			}
		}

		return CheckResult{
			UpdateAvailable:      updateAvailable,
			ForceUpdate:          updateAvailable && web.ForceReload,
			LatestVersion:        web.Version,
			BuildID:              web.BuildID,
			CurrentVersion:       q.Version,
			Title:                web.Title,
			Message:              web.Message,
			CheckIntervalSeconds: intervalSecs,
		}
	}

	// 2. Installed app
	rule, found := m.rule(q.App, platform)
	if !found {
		return CheckResult{CurrentVersion: q.Version, CurrentBuild: q.Build}
	}

	older := func(version string, build int) bool {
		if q.Build > 0 && build > 0 {
			return q.Build < build
		}
		return q.Version != "" && version != "" && CompareVersions(q.Version, version) < 0
	}
	belowMinimum := older(rule.MinimumVersion, rule.MinimumBuild)
	updateAvailable := belowMinimum || older(rule.LatestVersion, rule.LatestBuild)
	forceUpdate := belowMinimum || (updateAvailable && rule.ForceUpdate)

	title, message := rule.Title, rule.Message
	if title == "" {
		title = DefaultAppTitle
		if forceUpdate {
			title = DefaultRequiredTitle
		}
	}
	if message == "" {
		message = DefaultAppMessage
		if forceUpdate {
			message = DefaultRequiredMessage
		}
	}
	// a rule may only say the minimum
	latest := rule.LatestVersion
	if latest == "" {
		latest = rule.MinimumVersion
	}

	return CheckResult{
		UpdateAvailable: updateAvailable,
		ForceUpdate:     forceUpdate,
		LatestVersion:   latest,
		LatestBuild:     rule.LatestBuild,
		MinimumVersion:  rule.MinimumVersion,
		MinimumBuild:    rule.MinimumBuild,
		CurrentVersion:  q.Version,
		CurrentBuild:    q.Build,
		Title:           title,
		Message:         message,
		UpdateURL:       rule.UpdateURL,
		ReleaseNotes:    rule.ReleaseNotes,
	}
}

// CompareVersions compares two semantic version strings (e.g. "1.3.1" and "1.4.0").
// Returns -1 if v1 < v2, 0 if v1 == v2, 1 if v1 > v2.
func CompareVersions(v1, v2 string) int {
	clean1 := cleanVersionString(v1)
	clean2 := cleanVersionString(v2)

	parts1 := strings.Split(clean1, ".")
	parts2 := strings.Split(clean2, ".")

	maxLen := len(parts1)
	if len(parts2) > maxLen {
		maxLen = len(parts2)
	}

	for i := 0; i < maxLen; i++ {
		var n1, n2 int
		if i < len(parts1) {
			n1, _ = strconv.Atoi(parts1[i])
		}
		if i < len(parts2) {
			n2, _ = strconv.Atoi(parts2[i])
		}

		if n1 < n2 {
			return -1
		}
		if n1 > n2 {
			return 1
		}
	}

	return 0
}

func cleanVersionString(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	// Strip build metadata after '+' (e.g. "1.4.1+7" -> "1.4.1")
	if idx := strings.Index(v, "+"); idx != -1 {
		v = v[:idx]
	}
	// Strip pre-release tag after '-' (e.g. "1.4.0-beta.1" -> "1.4.0")
	if idx := strings.Index(v, "-"); idx != -1 {
		v = v[:idx]
	}
	return v
}

// RegisterRoutes registers the version and update check routes on the router.
func (m *Manager) RegisterRoutes(r *router.Router, pathPrefix ...string) {
	prefix := "/api/app-update"
	if len(pathPrefix) > 0 && pathPrefix[0] != "" {
		prefix = strings.TrimSuffix(pathPrefix[0], "/")
	}

	handler := func(c *context.Context) error {
		result := m.Check(QueryFrom(c))

		// Set informational headers
		if result.UpdateAvailable {
			c.SetHeader("X-App-Update-Available", "true")
			if result.ForceUpdate {
				c.SetHeader("X-App-Force-Update", "true")
			} else {
				c.SetHeader("X-App-Force-Update", "false")
			}
			if result.LatestVersion != "" {
				c.SetHeader("X-App-Latest-Version", result.LatestVersion)
			}
		} else {
			c.SetHeader("X-App-Update-Available", "false")
		}

		return c.JSON(http.StatusOK, result)
	}

	r.GET(prefix+"/check", handler)
	r.GET(prefix, handler)
}

// Middleware returns a GoLaravel middleware that evaluates version headers and informs clients of updates.
func (m *Manager) Middleware() context.HandlerFunc {
	return func(c *context.Context) error {
		platform := c.Header("X-App-Platform")
		version := c.Header("X-App-Version")

		if platform != "" && (version != "" || c.Header("X-App-Build-ID") != "") {
			app := c.Header("X-App-ID")
			build, _ := strconv.Atoi(c.Header("X-App-Build"))
			buildID := c.Header("X-App-Build-ID")

			res := m.Check(CheckQuery{
				Platform: platform,
				App:      app,
				Version:  version,
				Build:    build,
				BuildID:  buildID,
			})

			if res.UpdateAvailable {
				c.SetHeader("X-App-Update-Available", "true")
				if res.ForceUpdate {
					c.SetHeader("X-App-Force-Update", "true")
				}
				if res.LatestVersion != "" {
					c.SetHeader("X-App-Latest-Version", res.LatestVersion)
				}
			}
		}

		return c.Next()
	}
}

// QueryFrom reads what a client says about itself: the query parameters
// platform, app, version, build and build_id, else the X-App-* headers.
func QueryFrom(c *context.Context) CheckQuery {
	value := func(name, header string) string {
		if v := c.Query(name); v != "" {
			return v
		}
		return c.Header(header)
	}
	build, _ := strconv.Atoi(value("build", "X-App-Build"))
	return CheckQuery{
		Platform: value("platform", "X-App-Platform"),
		App:      value("app", "X-App-ID"),
		Version:  value("version", "X-App-Version"),
		Build:    build,
		BuildID:  value("build_id", "X-App-Build-ID"),
	}
}
