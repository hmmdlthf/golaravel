package github

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/requests"
)

// TestLive runs against the real GitHub API. It creates one issue in the
// repository named by GOLARAVEL_TEST_GITHUB_REPO and closes it again. It is
// skipped unless GOLARAVEL_TEST_GITHUB_LIVE=1, the repository and GITHUB_TOKEN
// are set.
func TestLive(t *testing.T) {
	repo, token := os.Getenv("GOLARAVEL_TEST_GITHUB_REPO"), os.Getenv("GITHUB_TOKEN")
	if os.Getenv("GOLARAVEL_TEST_GITHUB_LIVE") != "1" || repo == "" || token == "" {
		t.Skip("set GOLARAVEL_TEST_GITHUB_LIVE=1, GOLARAVEL_TEST_GITHUB_REPO and GITHUB_TOKEN to run against GitHub")
	}
	tr, err := New(Config{Repo: repo, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	start := time.Now().Add(-time.Minute)
	marker := requests.Marker(fmt.Sprintf("LIVE-%d", time.Now().UnixNano()))

	created, err := tr.Create(ctx, requests.NewIssue{Title: "golaravel live test", Body: "created by TestLive\n\n" + marker})
	if err != nil {
		t.Fatal(err)
	}
	var found *requests.Issue
	for i := 0; i < 10 && found == nil; i++ { // the search index can lag
		if found, err = tr.Find(ctx, marker, start); err != nil {
			t.Fatal(err)
		}
		if found == nil {
			time.Sleep(2 * time.Second)
		}
	}
	if found == nil || found.Number != created.Number {
		t.Fatalf("Find = %+v, created %d", found, created.Number)
	}
	if err := tr.Comment(ctx, created.Number, "/quote 5"); err != nil {
		t.Fatal(err)
	}
	if err := tr.AddLabel(ctx, created.Number, "golaravel-live-test"); err != nil {
		t.Fatal(err)
	}
	got, err := tr.Get(ctx, created.Number)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Open || !strings.Contains(strings.Join(got.Labels, ","), "golaravel-live-test") {
		t.Errorf("Get = %+v", got)
	}
	if err := tr.Close(ctx, created.Number, "not_planned"); err != nil {
		t.Fatal(err)
	}
	got, err = tr.Get(ctx, created.Number)
	if err != nil {
		t.Fatal(err)
	}
	if got.Open || got.CloseReason != "not_planned" {
		t.Errorf("after close: %+v", got)
	}
}
