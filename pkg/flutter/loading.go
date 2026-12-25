package flutter

import (
	"fmt"
	"html"
	"strings"
)

// LoadingStyle defines the visual style for the pre-Flutter HTML/CSS loading screen.
type LoadingStyle string

const (
	// LoadingStyleSpinner shows a modern circular gradient ring spinner with subtle pulse.
	LoadingStyleSpinner LoadingStyle = "spinner"

	// LoadingStylePulse shows an app icon / logo with a smooth glowing pulse effect.
	LoadingStylePulse LoadingStyle = "pulse"

	// LoadingStyleBar shows a sleek top indeterminate progress / shimmer bar with brand title.
	LoadingStyleBar LoadingStyle = "bar"

	// LoadingStyleDots shows 3 bouncing dots with brand caption.
	LoadingStyleDots LoadingStyle = "dots"

	// LoadingStyleMinimal shows a subtle, unobtrusive centered spinner.
	LoadingStyleMinimal LoadingStyle = "minimal"

	// LoadingStyleCustom allows injecting custom HTML/CSS directly.
	LoadingStyleCustom LoadingStyle = "custom"
)

// LoadingConfig configures the pre-Flutter loading screen.
type LoadingConfig struct {
	// Enabled determines whether a pre-Flutter loading screen is injected. Default true.
	Enabled bool

	// Style is the loading animation style (Spinner, Pulse, Bar, Dots, Minimal, Custom).
	Style LoadingStyle

	// BrandName is the title text shown on the loading screen (e.g., "Benzat Admin").
	BrandName string

	// Subtitle is an optional secondary text (e.g., "Loading workspace...").
	Subtitle string

	// LogoURL is an optional URL/path to a brand logo or icon.
	LogoURL string

	// BackgroundColor is the CSS background color (e.g. "#0f172a" or "#ffffff").
	BackgroundColor string

	// PrimaryColor is the accent color for spinners/bars (e.g. "#f59e0b" or "#3b82f6").
	PrimaryColor string

	// TextColor is the text color for titles/subtitles (e.g. "#f8fafc").
	TextColor string

	// CustomHTML replaces the entire loader markup if Style is LoadingStyleCustom.
	CustomHTML string
}

// DefaultLoadingConfig returns a polished, dark-theme default loading screen.
func DefaultLoadingConfig() LoadingConfig {
	return LoadingConfig{
		Enabled:         true,
		Style:           LoadingStyleSpinner,
		BrandName:       "",
		Subtitle:        "Loading workspace...",
		LogoURL:         "",
		BackgroundColor: "#0f172a",
		PrimaryColor:    "#f59e0b",
		TextColor:       "#f8fafc",
	}
}

// RenderHTML generates the HTML and CSS snippet to inject into index.html.
// The loading screen stays until the app has drawn its first frame or, when the
// app holds it (AppLoading in the golaravel Flutter package), until the app says
// it is ready. If that takes very long, or the app's code cannot be downloaded,
// it adds a message and a Reload link. Custom HTML removes itself: it can listen
// for the same window events, flutter-first-frame and gfl-app-ready.
func (c LoadingConfig) RenderHTML() string {
	if !c.Enabled {
		return ""
	}

	// they may be a customer's own words and colours
	c.BrandName, c.LogoURL, c.Subtitle = html.EscapeString(c.BrandName), html.EscapeString(c.LogoURL), html.EscapeString(c.Subtitle)
	c.BackgroundColor, c.PrimaryColor, c.TextColor = cssColor(c.BackgroundColor), cssColor(c.PrimaryColor), cssColor(c.TextColor)

	bg := c.BackgroundColor
	if bg == "" {
		bg = "#0f172a"
	}
	accent := c.PrimaryColor
	if accent == "" {
		accent = "#f59e0b"
	}
	textColor := c.TextColor
	if textColor == "" {
		textColor = "#f8fafc"
	}
	subtitle := c.Subtitle
	if subtitle == "" {
		subtitle = "Loading workspace..."
	}

	if c.Style == LoadingStyleCustom && c.CustomHTML != "" {
		return c.CustomHTML
	}

	var innerContent string
	var extraCSS string

	logoTag := ""
	if c.LogoURL != "" {
		logoTag = fmt.Sprintf(`<img src="%s" class="gfl-logo" alt="%s" />`, c.LogoURL, c.BrandName)
	}

	brandTag := ""
	if c.BrandName != "" {
		brandTag = fmt.Sprintf(`<div class="gfl-brand">%s</div>`, c.BrandName)
	}

	subTag := fmt.Sprintf(`<div class="gfl-sub">%s</div>`, subtitle)

	switch c.Style {
	case LoadingStylePulse:
		extraCSS = `
      .gfl-pulse-ring {
        width: 72px; height: 72px; border-radius: 50%;
        background: ` + accent + `22; border: 2px solid ` + accent + `;
        display: flex; align-items: center; justify-content: center;
        animation: gfl-pulse 1.6s ease-in-out infinite;
        margin-bottom: 20px;
      }
      .gfl-pulse-core {
        width: 36px; height: 36px; border-radius: 50%;
        background: ` + accent + `;
        box-shadow: 0 0 20px ` + accent + `aa;
      }
      @keyframes gfl-pulse {
        0%, 100% { transform: scale(0.92); opacity: 0.7; }
        50% { transform: scale(1.08); opacity: 1; }
      }
    `
		if logoTag != "" {
			innerContent = `<div class="gfl-pulse-ring">` + logoTag + `</div>` + brandTag + subTag
		} else {
			innerContent = `<div class="gfl-pulse-ring"><div class="gfl-pulse-core"></div></div>` + brandTag + subTag
		}

	case LoadingStyleBar:
		extraCSS = `
      .gfl-bar-track {
        width: 180px; height: 4px; background: rgba(255,255,255,0.1);
        border-radius: 4px; overflow: hidden; position: relative; margin-top: 16px;
      }
      .gfl-bar-fill {
        width: 60px; height: 100%; background: ` + accent + `;
        border-radius: 4px; position: absolute;
        animation: gfl-shimmer 1.4s cubic-bezier(0.65, 0, 0.35, 1) infinite;
      }
      @keyframes gfl-shimmer {
        0% { left: -60px; }
        100% { left: 180px; }
      }
    `
		innerContent = logoTag + brandTag + `<div class="gfl-bar-track"><div class="gfl-bar-fill"></div></div>` + subTag

	case LoadingStyleDots:
		extraCSS = `
      .gfl-dots { display: flex; gap: 8px; margin: 16px 0; }
      .gfl-dot {
        width: 10px; height: 10px; border-radius: 50%; background: ` + accent + `;
        animation: gfl-bounce 1.4s ease-in-out infinite both;
      }
      .gfl-dot:nth-child(1) { animation-delay: -0.32s; }
      .gfl-dot:nth-child(2) { animation-delay: -0.16s; }
      @keyframes gfl-bounce {
        0%, 80%, 100% { transform: scale(0); opacity: 0.3; }
        40% { transform: scale(1); opacity: 1; }
      }
    `
		innerContent = logoTag + brandTag + `<div class="gfl-dots"><div class="gfl-dot"></div><div class="gfl-dot"></div><div class="gfl-dot"></div></div>` + subTag

	case LoadingStyleMinimal:
		extraCSS = `
      .gfl-min-spin {
        width: 32px; height: 32px; border: 3px solid rgba(255,255,255,0.1);
        border-top-color: ` + accent + `; border-radius: 50%;
        animation: gfl-spin 0.8s linear infinite;
      }
      @keyframes gfl-spin { to { transform: rotate(360deg); } }
    `
		innerContent = `<div class="gfl-min-spin"></div>`

	default: // LoadingStyleSpinner
		extraCSS = `
      .gfl-spinner-wrap { position: relative; width: 64px; height: 64px; margin-bottom: 20px; }
      .gfl-spinner-ring {
        width: 100%; height: 100%; border-radius: 50%;
        border: 3px solid transparent;
        border-top-color: ` + accent + `;
        border-right-color: ` + accent + `88;
        animation: gfl-spin 0.9s cubic-bezier(0.55, 0.15, 0.45, 0.85) infinite;
      }
      .gfl-spinner-glow {
        position: absolute; inset: 6px; border-radius: 50%;
        background: radial-gradient(circle, ` + accent + `22 0%, transparent 70%);
      }
      @keyframes gfl-spin { to { transform: rotate(360deg); } }
    `
		innerContent = `<div class="gfl-spinner-wrap"><div class="gfl-spinner-glow"></div><div class="gfl-spinner-ring"></div></div>` + logoTag + brandTag + subTag
	}

	return fmt.Sprintf(`<!-- GoLaravel / GoFilament Pre-Engine Loader -->
<div id="gfl-preloader" style="position:fixed;inset:0;z-index:999999;display:flex;flex-direction:column;align-items:center;justify-content:center;background:%s;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;transition:opacity 0.35s ease,visibility 0.35s ease;">
  <style>
    #gfl-preloader .gfl-logo { max-width: 56px; max-height: 56px; margin-bottom: 14px; border-radius: 12px; }
    #gfl-preloader .gfl-brand { font-size: 19px; font-weight: 700; color: %s; letter-spacing: -0.2px; margin-bottom: 4px; }
    #gfl-preloader .gfl-sub { font-size: 12px; color: %s; opacity: 0.7; letter-spacing: 0.3px; margin-top: 6px; }
    #gfl-preloader .gfl-slow { visibility: hidden; margin-top: 18px; font-size: 13px; text-align: center; color: %s; }
    #gfl-preloader .gfl-slow a { display: inline-block; margin-top: 8px; color: inherit; font-weight: 600; }
    %s
  </style>
  %s
  <div class="gfl-slow" role="status"><div>&nbsp;</div><a href="" onclick="location.reload();return false">Reload</a></div>
</div>
<script>
  (function() {
    var screen = document.getElementById('gfl-preloader');
    var slow = screen.querySelector('.gfl-slow');
    var held = false, slowTimer;
    function help(text) {
      slow.firstElementChild.textContent = text;
      slow.style.visibility = 'visible';
    }
    function hide() {
      if (!screen) return;
      var s = screen;
      screen = null;
      clearTimeout(slowTimer);
      window.removeEventListener('error', failed, true);
      s.style.opacity = '0';
      s.style.pointerEvents = 'none';
      setTimeout(function() { s.remove(); }, 400);
    }
    function failed(e) {
      if (e.target && e.target.tagName === 'SCRIPT') help('The app could not be loaded. Check your connection.');
    }
    // Stay until the app has something to show: its first frame, or, when it
    // asked for more time (AppLoading.hold in the golaravel Flutter package),
    // until it says it is ready. Never leave on a timer: that shows an empty page.
    window.addEventListener('gfl-app-loading', function() { held = true; });
    window.addEventListener('gfl-app-ready', hide);
    window.addEventListener('flutter-first-frame', function() { if (!held) hide(); });
    window.addEventListener('error', failed, true);
    slowTimer = setTimeout(function() { help('This is taking longer than usual.'); }, 45000);
  })();
</script>`, bg, textColor, textColor, textColor, extraCSS, innerContent)
}

// cssColor drops what could end the declaration a colour is written in.
func cssColor(v string) string {
	if strings.ContainsAny(v, ";{}<>\"'\\") {
		return ""
	}
	return v
}

// InjectLoadingScreen inserts the loading HTML snippet into an index.html content bytes.
func InjectLoadingScreen(page []byte, config LoadingConfig) []byte {
	if !config.Enabled {
		return page
	}
	snippet := config.RenderHTML()
	if snippet == "" {
		return page
	}

	str := string(page)
	if strings.Contains(str, `<body`) {
		idx := strings.Index(str, "<body")
		endIdx := strings.Index(str[idx:], ">")
		if endIdx != -1 {
			insertPos := idx + endIdx + 1
			return []byte(str[:insertPos] + "\n" + snippet + "\n" + str[insertPos:])
		}
	}
	return append(page, []byte("\n"+snippet)...)
}
