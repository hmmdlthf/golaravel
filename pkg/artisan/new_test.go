package artisan

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFrameworkRequirement(t *testing.T) {
	for version, want := range map[string]string{
		"v1.45.0":      "\tgithub.com/hmmdlthf/golaravel v1.45.0\n",
		"v1.45.0-rc.1": "\tgithub.com/hmmdlthf/golaravel v1.45.0-rc.1\n",
		// Builds from a checkout have no published version to require, so
		// `go mod tidy` picks the latest release.
		"":                                      "",
		"(devel)":                               "",
		"v1.45.0+dirty":                         "",
		"v1.45.1-0.20261222125722-fed3539aaaaa": "",
		"v1.45.1-0.20261222125722-fed3539aaaaa+dirty": "",
	} {
		if got := frameworkRequirement(version); got != want {
			t.Errorf("frameworkRequirement(%q) = %q, want %q", version, got, want)
		}
	}
}

// A new project must build outside a checkout of the framework.
func TestScaffoldedProjectBuilds(t *testing.T) {
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if err := scaffoldProject(&ProjectConfig{Name: "myapp", Stack: "templ", Database: "sqlite"}); err != nil {
		t.Fatal(err)
	}

	gomod, err := os.ReadFile("myapp/go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(gomod), "replace") {
		t.Fatalf("go.mod must not point at a local checkout:\n%s", gomod)
	}

	// Stand in for `templ generate`, and build against this checkout rather
	// than a published release.
	view := `package views

import "github.com/a-h/templ"

func InvoiceView(invoiceNum string, customerName string, amount float64, isPaid bool) templ.Component {
	return templ.NopComponent
}
`
	if err := os.WriteFile("myapp/app/views/invoice_templ.go", []byte(view), 0o644); err != nil {
		t.Fatal(err)
	}
	gosum, err := os.ReadFile(filepath.Join(repo, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("myapp/go.sum", gosum, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"mod", "edit", "-require=github.com/hmmdlthf/golaravel@v0.0.0", "-replace=github.com/hmmdlthf/golaravel=" + repo},
		{"build", "-mod=mod", "-o", os.DevNull, "."},
	} {
		cmd := exec.Command("go", args...)
		cmd.Dir = "myapp"
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
}
