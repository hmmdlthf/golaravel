package appupdate

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/context"
	"github.com/hmmdlthf/golaravel/pkg/golaravel"
)

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		v1, v2   string
		expected int
	}{
		{"1.0.0", "1.0.0", 0},
		{"v1.0.0", "1.0.0", 0},
		{"1.2.0", "1.3.0", -1},
		{"1.3.0", "1.2.0", 1},
		{"1.2.1", "1.2.10", -1},
		{"1.10.0", "1.2.0", 1},
		{"1.4", "1.4.0", 0},
		{"1.4.0+5", "1.4.0+10", 0}, // semver metadata stripped
		{"1.3.5-beta.1", "1.3.5", 0},
		{"1.3.1", "1.4.0", -1},
	}

	for _, tt := range tests {
		actual := CompareVersions(tt.v1, tt.v2)
		if actual != tt.expected {
			t.Errorf("CompareVersions(%q, %q) = %d; want %d", tt.v1, tt.v2, actual, tt.expected)
		}
	}
}

func TestWebRuleCheck(t *testing.T) {
	mgr := New()
	mgr.SetWeb(WebRule{
		BuildID:       "build-20261107",
		Version:       "1.4.0",
		ForceReload:   true,
		CheckInterval: 2 * time.Minute,
		Title:         "System Upgrade",
		Message:       "Please reload immediately.",
	})

	// Same build ID -> no update
	res := mgr.Check(CheckQuery{
		Platform: "web",
		Version:  "build-20261107",
	})
	if res.UpdateAvailable {
		t.Errorf("Expected no update for identical build ID, got %+v", res)
	}

	// Different build ID -> update available and forced reload
	res = mgr.Check(CheckQuery{
		Platform: "web",
		Version:  "build-old",
	})
	if !res.UpdateAvailable {
		t.Errorf("Expected update available for different build ID, got %+v", res)
	}
	if !res.ForceUpdate {
		t.Errorf("Expected ForceUpdate=true because ForceReload=true, got %+v", res)
	}
	if res.CheckIntervalSeconds != 120 {
		t.Errorf("Expected CheckIntervalSeconds=120, got %d", res.CheckIntervalSeconds)
	}
}

func TestMobileRuleCheck(t *testing.T) {
	mgr := New()
	mgr.SetMobile("user_app", AppRule{
		LatestVersion:  "1.4.0",
		LatestBuild:    14,
		MinimumVersion: "1.2.0",
		MinimumBuild:   10,
		ForceUpdate:    false, // Only force if below minimum
		UpdateURL:      "https://example.com/download",
		Message:        "Enjoy the new features!",
	})

	// 1. Client up-to-date
	res := mgr.Check(CheckQuery{
		App:     "user_app",
		Version: "1.4.0",
		Build:   14,
	})
	if res.UpdateAvailable {
		t.Errorf("Expected no update, got %+v", res)
	}

	// 2. Client is between minimum and latest -> Optional update (ForceUpdate = false)
	res = mgr.Check(CheckQuery{
		App:     "user_app",
		Version: "1.3.0",
		Build:   12,
	})
	if !res.UpdateAvailable {
		t.Errorf("Expected UpdateAvailable=true, got %+v", res)
	}
	if res.ForceUpdate {
		t.Errorf("Expected ForceUpdate=false for version >= minimum, got %+v", res)
	}
	if res.UpdateURL != "https://example.com/download" {
		t.Errorf("Expected update URL, got %s", res.UpdateURL)
	}

	// 3. Client is below minimum -> Mandatory / Force Update (ForceUpdate = true)
	res = mgr.Check(CheckQuery{
		App:     "user_app",
		Version: "1.1.0",
		Build:   8,
	})
	if !res.UpdateAvailable {
		t.Errorf("Expected UpdateAvailable=true, got %+v", res)
	}
	if !res.ForceUpdate {
		t.Errorf("Expected ForceUpdate=true for version < minimum, got %+v", res)
	}

	// 4. Test explicit ForceUpdate=true rule
	mgr.SetMobile("critical_app", AppRule{
		LatestVersion: "2.0.0",
		ForceUpdate:   true,
	})
	res = mgr.Check(CheckQuery{
		App:     "critical_app",
		Version: "1.9.9",
	})
	if !res.ForceUpdate {
		t.Errorf("Expected ForceUpdate=true when rule specifies ForceUpdate=true")
	}
}

func TestHTTPRoutes(t *testing.T) {
	mgr := New()
	mgr.SetMobile("user_app", AppRule{
		LatestVersion:  "1.4.0",
		LatestBuild:    14,
		MinimumVersion: "1.2.0",
		MinimumBuild:   10,
		UpdateURL:      "https://benzat.com/app",
	})

	app := golaravel.New()
	mgr.RegisterRoutes(app.Router)

	// Make request
	req := httptest.NewRequest("GET", "/api/app-update/check?app=user_app&version=1.1.0&build=8", nil)
	w := httptest.NewRecorder()

	app.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("Expected status 200, got %d", w.Code)
	}

	if w.Header().Get("X-App-Update-Available") != "true" {
		t.Errorf("Expected header X-App-Update-Available=true, got %s", w.Header().Get("X-App-Update-Available"))
	}
	if w.Header().Get("X-App-Force-Update") != "true" {
		t.Errorf("Expected header X-App-Force-Update=true, got %s", w.Header().Get("X-App-Force-Update"))
	}

	var result CheckResult
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("Failed to parse JSON: %v", err)
	}

	if !result.UpdateAvailable || !result.ForceUpdate {
		t.Errorf("Unexpected result: %+v", result)
	}
}

func TestMiddleware(t *testing.T) {
	mgr := New()
	mgr.SetMobile("android", AppRule{
		LatestVersion: "1.5.0",
		ForceUpdate:   false,
	})

	app := golaravel.New()
	app.Use(mgr.Middleware())
	app.GET("/api/test", func(c *context.Context) error {
		return c.String(http.StatusOK, "ok")
	})

	req := httptest.NewRequest("GET", "/api/test", nil)
	req.Header.Set("X-App-Platform", "android")
	req.Header.Set("X-App-Version", "1.4.0")
	w := httptest.NewRecorder()

	app.ServeHTTP(w, req)

	if w.Header().Get("X-App-Update-Available") != "true" {
		t.Errorf("Expected X-App-Update-Available header in middleware, got %s", w.Header().Get("X-App-Update-Available"))
	}
	if w.Header().Get("X-App-Latest-Version") != "1.5.0" {
		t.Errorf("Expected X-App-Latest-Version header, got %s", w.Header().Get("X-App-Latest-Version"))
	}
}

func TestWebForceNeedsAnUpdate(t *testing.T) {
	m := New().SetWeb(WebRule{BuildID: "b2", ForceReload: true})
	if res := m.Check(CheckQuery{Platform: "web", BuildID: "b2"}); res.UpdateAvailable || res.ForceUpdate {
		t.Errorf("the current build must not be forced to reload: %+v", res)
	}
}

func TestMostExactRule(t *testing.T) {
	m := New().
		SetMobile("default", AppRule{LatestVersion: "9.0.0"}).
		SetMobile("windows", AppRule{LatestVersion: "2.0.0"}).
		SetMobile("till", AppRule{LatestVersion: "3.0.0"}).
		SetMobile("till:android", AppRule{LatestVersion: "4.0.0"})
	for _, c := range []struct{ app, platform, want string }{
		{"till", "android", "4.0.0"},
		{"till", "ios", "3.0.0"},
		{"other", "windows", "2.0.0"},
		{"", "windows", "2.0.0"},
		{"other", "linux", "9.0.0"},
	} {
		if got := m.Check(CheckQuery{App: c.app, Platform: c.platform, Version: "1.0.0"}).LatestVersion; got != c.want {
			t.Errorf("%s on %s: got the rule for %s, want %s", c.app, c.platform, got, c.want)
		}
	}
}

func TestMinimumAloneAndWithBuilds(t *testing.T) {
	m := New().SetMobile("android", AppRule{MinimumVersion: "2.0.0"})
	res := m.Check(CheckQuery{Platform: "android", Version: "1.9.0"})
	if !res.ForceUpdate || !res.UpdateAvailable || res.LatestVersion != "2.0.0" || res.Title != DefaultRequiredTitle {
		t.Errorf("below the minimum: %+v", res)
	}
	if res := m.Check(CheckQuery{Platform: "android", Version: "2.0.0"}); res.UpdateAvailable || res.ForceUpdate {
		t.Errorf("at the minimum: %+v", res)
	}
	// a build number the rule can't compare must not hide the minimum version
	m.SetMobile("android", AppRule{LatestBuild: 12, MinimumVersion: "2.0.0"})
	if res := m.Check(CheckQuery{Platform: "android", Version: "1.0.0", Build: 5}); !res.ForceUpdate {
		t.Errorf("minimum version with a build number: %+v", res)
	}
}

func TestLoadEnv(t *testing.T) {
	t.Setenv("T_UPDATE_WINDOWS_LATEST", "2.1.0")
	t.Setenv("T_UPDATE_WINDOWS_MINIMUM", "2.0.0")
	t.Setenv("T_UPDATE_WINDOWS_URL", "https://example.com/app.exe")
	t.Setenv("T_UPDATE_IOS_URL", "https://example.com/ignored")
	m := New().LoadEnv("T_UPDATE_")
	res := m.Check(CheckQuery{Platform: "windows", Version: "1.0.0"})
	if !res.ForceUpdate || res.LatestVersion != "2.1.0" || res.UpdateURL != "https://example.com/app.exe" {
		t.Errorf("windows: %+v", res)
	}
	if res := m.Check(CheckQuery{Platform: "ios", Version: "1.0.0"}); res.UpdateAvailable {
		t.Errorf("ios has no version set: %+v", res)
	}
}
