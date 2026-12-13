package money

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
)

// DefaultOpenERAPIURL is ExchangeRate-API's free, keyless feed of US dollar
// rates, updated daily. Its terms require showing the credit
// "Rates by ExchangeRate-API" linking to https://www.exchangerate-api.com.
const DefaultOpenERAPIURL = "https://open.er-api.com/v6/latest/USD"

// Provider fetches a fresh Rates snapshot from somewhere.
type Provider interface {
	Fetch(ctx context.Context) (Rates, error)
}

// minRates is how many rates a response must carry to be believed.
const minRates = 10

type openERAPI struct {
	url string
	c   *http.Client
}

// NewOpenERAPI returns a Provider for ExchangeRate-API's open feed. An empty
// url means DefaultOpenERAPIURL; a nil client gets a 15 second timeout.
func NewOpenERAPI(url string, c *http.Client) Provider {
	if url == "" {
		url = DefaultOpenERAPIURL
	}
	if c == nil {
		c = &http.Client{Timeout: 15 * time.Second}
	}
	return openERAPI{url: url, c: c}
}

func (p openERAPI) Fetch(ctx context.Context) (Rates, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url, nil)
	if err != nil {
		return Rates{}, err
	}
	res, err := p.c.Do(req)
	if err != nil {
		return Rates{}, fmt.Errorf("money: fetch rates: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Rates{}, fmt.Errorf("money: fetch rates: HTTP %d", res.StatusCode)
	}
	var body struct {
		Result  string             `json:"result"`
		Base    string             `json:"base_code"`
		Updated int64              `json:"time_last_update_unix"`
		Rates   map[string]float64 `json:"rates"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&body); err != nil {
		return Rates{}, fmt.Errorf("money: decode rates: %w", err)
	}
	if body.Result != "success" {
		return Rates{}, fmt.Errorf("money: rates result %q", body.Result)
	}
	if body.Base != "USD" {
		return Rates{}, fmt.Errorf("money: rates base %q, want USD", body.Base)
	}
	if body.Updated <= 0 {
		return Rates{}, errors.New("money: rates without a publish time")
	}
	out := Rates{PerUSD: make(map[string]float64, len(body.Rates)), FetchedAt: time.Unix(body.Updated, 0)}
	// One broken rate means the answer can't be trusted: refuse all of it,
	// so the stored rates (which age out on their own) stay.
	for code, v := range body.Rates {
		if !(v > 0) || math.IsInf(v, 0) {
			return Rates{}, fmt.Errorf("money: bad rate %v for %s", v, code)
		}
		out.PerUSD[strings.ToUpper(code)] = v
	}
	if usd, ok := out.PerUSD["USD"]; !ok || math.Abs(usd-1) > 1e-6 {
		return Rates{}, errors.New("money: rates without USD = 1")
	}
	if len(out.PerUSD) < minRates {
		return Rates{}, fmt.Errorf("money: only %d rates", len(out.PerUSD))
	}
	return out, nil
}
