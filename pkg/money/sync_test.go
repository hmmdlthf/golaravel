package money

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
	_ "github.com/mattn/go-sqlite3"
)

const goodBody = `{"result":"success","base_code":"USD","time_last_update_unix":1765584000,
"rates":{"USD":1,"LKR":300.5,"EUR":0.91,"GBP":0.79,"INR":84.1,"AED":3.6725,"SAR":3.75,"JPY":151.2,"KWD":0.307,"BHD":0.376,"OMR":0.385}}`

func newStore(t *testing.T) *SQLStore {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := NewSQLStore(db, database.SQLite, "exchange_rates")
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestSyncSavesAndServesRates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, goodBody) }))
	defer srv.Close()
	ctx := context.Background()
	store := newStore(t)
	s := NewSyncer(NewOpenERAPI(srv.URL, nil), store, quiet())
	if len(s.Current().PerUSD) != 0 {
		t.Fatal("snapshot must start empty")
	}
	if err := s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	cur := s.Current()
	if cur.PerUSD["LKR"] != 300.5 || !cur.FetchedAt.Equal(time.Unix(1765584000, 0)) {
		t.Fatalf("%+v", cur)
	}
	saved, err := store.Load(ctx)
	if err != nil || saved.PerUSD["LKR"] != 300.5 || !saved.FetchedAt.Equal(cur.FetchedAt) {
		t.Fatalf("store: %+v %v", saved, err)
	}
	// A fresh syncer serves the stored snapshot without the network.
	s2 := NewSyncer(NewOpenERAPI("http://127.0.0.1:1", nil), store, quiet())
	if err := s2.Load(ctx); err != nil || s2.Current().PerUSD["EUR"] != 0.91 {
		t.Fatal(err, s2.Current())
	}
}

func TestSyncKeepsOldRatesOnBadResponse(t *testing.T) {
	var step atomic.Int32
	bad := []func(w http.ResponseWriter){
		func(w http.ResponseWriter) { w.WriteHeader(500) },
		func(w http.ResponseWriter) { io.WriteString(w, `{"result":"error","error-type":"unsupported-code"}`) },
		func(w http.ResponseWriter) {
			io.WriteString(w, `{"result":"success","base_code":"USD","time_last_update_unix":1765590000,"rates":{"USD":0,"LKR":0,"EUR":0,"GBP":0,"INR":0,"AED":0,"SAR":0,"JPY":0,"KWD":0,"BHD":0,"OMR":0}}`)
		},
		func(w http.ResponseWriter) { io.WriteString(w, `{"result":"success","base_code":"EUR",`) },
		func(w http.ResponseWriter) { // one broken rate in an otherwise good answer
			io.WriteString(w, `{"result":"success","base_code":"USD","time_last_update_unix":1765590000,"rates":{"USD":1,"LKR":0,"EUR":0.9,"GBP":0.8,"INR":92,"AED":4,"SAR":4.1,"JPY":160,"KWD":0.33,"BHD":0.41,"OMR":0.42}}`)
		},
		func(w http.ResponseWriter) { // no USD
			io.WriteString(w, `{"result":"success","base_code":"USD","time_last_update_unix":1765590000,"rates":{"LKR":301,"EUR":0.9,"GBP":0.8,"INR":92,"AED":4,"SAR":4.1,"JPY":160,"KWD":0.33,"BHD":0.41,"OMR":0.42}}`)
		},
		func(w http.ResponseWriter) {
			io.WriteString(w, `{"result":"success","base_code":"EUR","time_last_update_unix":1765590000,"rates":{"USD":1.1,"LKR":330,"GBP":0.8,"INR":92,"AED":4,"SAR":4.1,"JPY":160,"KWD":0.33,"BHD":0.41,"OMR":0.42}}`)
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := step.Load()
		if n == 0 {
			io.WriteString(w, goodBody)
			return
		}
		bad[n-1](w)
	}))
	defer srv.Close()
	ctx := context.Background()
	store := newStore(t)
	s := NewSyncer(NewOpenERAPI(srv.URL, nil), store, quiet())
	if err := s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	before := s.Current()
	for i := range bad {
		step.Store(int32(i + 1))
		if err := s.Sync(ctx); err == nil {
			t.Fatalf("bad response %d accepted", i+1)
		}
		if now := s.Current(); now.PerUSD["LKR"] != 300.5 || !now.FetchedAt.Equal(before.FetchedAt) {
			t.Fatalf("bad response %d changed rates: %+v", i+1, now)
		}
	}
	if saved, _ := store.Load(ctx); saved.PerUSD["LKR"] != 300.5 {
		t.Fatal("store overwritten", saved)
	}
}

func TestStartSyncsOnlyWhenStale(t *testing.T) {
	var hits atomic.Int32
	served := make(chan struct{}) // the server answers after the stored rates were read
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-served
		io.WriteString(w, goodBody)
	}))
	defer srv.Close()
	store := newStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Stored rates are fresh (just now): Start must not fetch.
	if err := store.Save(ctx, Rates{PerUSD: map[string]float64{"LKR": 299}, FetchedAt: time.Now()}, "test"); err != nil {
		t.Fatal(err)
	}
	s := NewSyncer(NewOpenERAPI(srv.URL, nil), store, quiet())
	s.Start(ctx, time.Hour, 24*time.Hour)
	if hits.Load() != 0 || s.Current().PerUSD["LKR"] != 299 {
		t.Fatal("fresh rates must not be refetched", hits.Load(), s.Current())
	}
	// Stale stored rates: Start fetches once before returning.
	if err := store.Save(ctx, Rates{PerUSD: map[string]float64{"LKR": 299}, FetchedAt: time.Now().Add(-48 * time.Hour)}, "test"); err != nil {
		t.Fatal(err)
	}
	s2 := NewSyncer(NewOpenERAPI(srv.URL, nil), store, quiet())
	s2.Start(ctx, time.Hour, 24*time.Hour)
	stored := s2.Current()
	close(served)
	if stored.PerUSD["LKR"] != 299 {
		t.Fatal("stored rates must be served at once", stored)
	}
	waitFor(t, func() bool { return s2.Current().PerUSD["LKR"] == 300.5 })
	if hits.Load() != 1 {
		t.Fatal("stale rates must be refetched", hits.Load(), s2.Current())
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out")
}

func TestStartBlocksOnlyWithoutStoredRates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, goodBody) }))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := NewSyncer(NewOpenERAPI(srv.URL, nil), newStore(t), quiet())
	s.Start(ctx, time.Hour, 24*time.Hour)
	if s.Current().PerUSD["LKR"] != 300.5 {
		t.Fatal("empty store: Start must sync before returning", s.Current())
	}
}

func TestSyncRetriesSoonAfterFailure(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) <= 2 {
			w.WriteHeader(500)
			return
		}
		io.WriteString(w, goodBody)
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := NewSyncer(NewOpenERAPI(srv.URL, nil), newStore(t), quiet())
	s.retry = 10 * time.Millisecond
	s.Start(ctx, time.Hour, 24*time.Hour) // first sync fails; daily tick is an hour away
	waitFor(t, func() bool { return s.Current().PerUSD["LKR"] == 300.5 })
}

type failingStore struct{ Store }

func (failingStore) Save(context.Context, Rates, string) error { return errors.New("no table") }

func TestSyncServesRatesWhenSaveFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, goodBody) }))
	defer srv.Close()
	s := NewSyncer(NewOpenERAPI(srv.URL, nil), failingStore{newStore(t)}, quiet())
	if err := s.Sync(context.Background()); err == nil {
		t.Fatal("save error must be reported")
	}
	if s.Current().PerUSD["LKR"] != 300.5 {
		t.Fatal("fetched rates must be served even when saving fails", s.Current())
	}
}

func TestSaveTwiceKeepsOneRowPerCurrency(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	at := time.Unix(1765584000, 0)
	_ = st.Save(ctx, Rates{PerUSD: map[string]float64{"LKR": 300, "EUR": 0.9}, FetchedAt: at}, "t")
	if err := st.Save(ctx, Rates{PerUSD: map[string]float64{"LKR": 301}, FetchedAt: at.Add(time.Hour)}, "t"); err != nil {
		t.Fatal(err)
	}
	r, _ := st.Load(ctx)
	if len(r.PerUSD) != 1 || r.PerUSD["LKR"] != 301 || !r.FetchedAt.Equal(at.Add(time.Hour)) {
		t.Fatal(r)
	}
}
