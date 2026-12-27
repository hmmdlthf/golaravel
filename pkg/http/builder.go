package glhttp

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/goccy/go-json"
)

type fileAttachment struct {
	fieldName   string
	filename    string
	content     []byte
	contentType string
}

// RetryCondition defines a predicate determining whether a failed request should be retried.
type RetryCondition func(resp *Response, err error) bool

// PendingRequest represents a chainable, fluent outbound HTTP request builder.
type PendingRequest struct {
	httpClient *http.Client
	faker      *Faker
	baseURL    string
	headers    http.Header
	cookies    []*http.Cookie
	query      url.Values
	timeout    time.Duration
	retries    int
	retrySleep time.Duration
	retryWhen  RetryCondition
	body       io.Reader
	bodyBytes  []byte
	form       url.Values
	files      []fileAttachment
	ctx        context.Context
	maxResp    int64
	sink       func(io.Reader) error // set by Stream
}

// DefaultMaxResponseSize caps how much of a response body is read into
// memory unless MaxResponseSize changes it.
const DefaultMaxResponseSize int64 = 64 << 20

// ErrResponseTooLarge is returned when a response body exceeds the limit.
var ErrResponseTooLarge = errors.New("http: response body exceeds the size limit")

// MaxResponseSize sets the largest response body read into memory; a
// bigger one fails with ErrResponseTooLarge instead of exhausting memory.
// n <= 0 removes the limit.
func (r *PendingRequest) MaxResponseSize(n int64) *PendingRequest {
	r.maxResp = n
	return r
}

// NewPendingRequest initializes a new PendingRequest.
func NewPendingRequest(client *http.Client, faker *Faker) *PendingRequest {
	if client == nil {
		client = &http.Client{
			Timeout: 30 * time.Second,
		}
	}
	return &PendingRequest{
		httpClient: client,
		faker:      faker,
		headers:    make(http.Header),
		query:      make(url.Values),
		ctx:        context.Background(),
	}
}

// WithToken adds a Bearer (or custom prefix) Authorization header.
func (r *PendingRequest) WithToken(token string, prefix ...string) *PendingRequest {
	p := "Bearer"
	if len(prefix) > 0 && prefix[0] != "" {
		p = prefix[0]
	}
	return r.WithHeader("Authorization", fmt.Sprintf("%s %s", p, token))
}

// WithBasicAuth sets standard Basic HTTP authentication credentials.
func (r *PendingRequest) WithBasicAuth(username, password string) *PendingRequest {
	auth := username + ":" + password
	encoded := base64.StdEncoding.EncodeToString([]byte(auth))
	return r.WithHeader("Authorization", "Basic "+encoded)
}

// WithHeader sets an HTTP header key-value pair.
func (r *PendingRequest) WithHeader(key, value string) *PendingRequest {
	r.headers.Set(key, value)
	return r
}

// WithHeaders sets multiple HTTP headers.
func (r *PendingRequest) WithHeaders(headers map[string]string) *PendingRequest {
	for k, v := range headers {
		r.headers.Set(k, v)
	}
	return r
}

// WithCookie attaches a cookie to the request.
func (r *PendingRequest) WithCookie(name, value string) *PendingRequest {
	r.cookies = append(r.cookies, &http.Cookie{
		Name:  name,
		Value: value,
	})
	return r
}

// WithCookies attaches multiple cookies to the request.
func (r *PendingRequest) WithCookies(cookies []*http.Cookie) *PendingRequest {
	r.cookies = append(r.cookies, cookies...)
	return r
}

// WithQuery adds multiple URL query parameters.
func (r *PendingRequest) WithQuery(params map[string]string) *PendingRequest {
	for k, v := range params {
		r.query.Set(k, v)
	}
	return r
}

// WithQueryParam adds a single URL query parameter.
func (r *PendingRequest) WithQueryParam(key, value string) *PendingRequest {
	r.query.Set(key, value)
	return r
}

// WithContext assigns a context to the request.
func (r *PendingRequest) WithContext(ctx context.Context) *PendingRequest {
	r.ctx = ctx
	return r
}

// Timeout overrides the request timeout duration.
func (r *PendingRequest) Timeout(d time.Duration) *PendingRequest {
	r.timeout = d
	return r
}

// BaseURL sets the base URL prefix for subsequent relative paths.
func (r *PendingRequest) BaseURL(baseURL string) *PendingRequest {
	r.baseURL = strings.TrimRight(baseURL, "/")
	return r
}

// Accept sets the Accept header.
func (r *PendingRequest) Accept(mimeType string) *PendingRequest {
	return r.WithHeader("Accept", mimeType)
}

// AcceptJson sets Accept: application/json.
func (r *PendingRequest) AcceptJson() *PendingRequest {
	return r.Accept("application/json")
}

// ContentType sets the Content-Type header.
func (r *PendingRequest) ContentType(mimeType string) *PendingRequest {
	return r.WithHeader("Content-Type", mimeType)
}

// AsJson sets Content-Type & Accept to application/json.
func (r *PendingRequest) AsJson() *PendingRequest {
	r.ContentType("application/json")
	return r.AcceptJson()
}

// AsForm sets Content-Type to application/x-www-form-urlencoded.
func (r *PendingRequest) AsForm() *PendingRequest {
	return r.ContentType("application/x-www-form-urlencoded")
}

// AsMultipart sets Content-Type to multipart/form-data.
func (r *PendingRequest) AsMultipart() *PendingRequest {
	return r
}

// Attach adds a file upload attachment.
func (r *PendingRequest) Attach(fieldName string, content []byte, filename string, contentType ...string) *PendingRequest {
	ct := "application/octet-stream"
	if len(contentType) > 0 && contentType[0] != "" {
		ct = contentType[0]
	}
	r.files = append(r.files, fileAttachment{
		fieldName:   fieldName,
		filename:    filename,
		content:     content,
		contentType: ct,
	})
	return r
}

// Retry configures retry attempts with backoff on failure.
func (r *PendingRequest) Retry(times int, sleep time.Duration, when ...RetryCondition) *PendingRequest {
	r.retries = times
	r.retrySleep = sleep
	if len(when) > 0 {
		r.retryWhen = when[0]
	} else {
		// Default retry condition: network error or 5xx server error
		r.retryWhen = func(resp *Response, err error) bool {
			return err != nil || (resp != nil && resp.ServerError())
		}
	}
	return r
}

// --- HTTP Verbs ---

// Get performs a GET request.
func (r *PendingRequest) Get(targetURL string, query ...map[string]string) (*Response, error) {
	if len(query) > 0 {
		r.WithQuery(query[0])
	}
	return r.Send(http.MethodGet, targetURL)
}

// Post performs a POST request.
func (r *PendingRequest) Post(targetURL string, body ...any) (*Response, error) {
	return r.Send(http.MethodPost, targetURL, body...)
}

// Put performs a PUT request.
func (r *PendingRequest) Put(targetURL string, body ...any) (*Response, error) {
	return r.Send(http.MethodPut, targetURL, body...)
}

// Patch performs a PATCH request.
func (r *PendingRequest) Patch(targetURL string, body ...any) (*Response, error) {
	return r.Send(http.MethodPatch, targetURL, body...)
}

// Delete performs a DELETE request.
func (r *PendingRequest) Delete(targetURL string, body ...any) (*Response, error) {
	return r.Send(http.MethodDelete, targetURL, body...)
}

// Head performs a HEAD request.
func (r *PendingRequest) Head(targetURL string, query ...map[string]string) (*Response, error) {
	if len(query) > 0 {
		r.WithQuery(query[0])
	}
	return r.Send(http.MethodHead, targetURL)
}

// ErrStreamIdle is the cause of a Stream that got no data for its timeout.
var ErrStreamIdle = errors.New("http: the stream went silent")

// Stream sends a request and hands the body of a successful (2xx) answer to
// read while it arrives, for server-sent events and other long answers. The
// returned Response has no body then; an answer that is not successful is read
// whole, as Send does, and read is not called. Timeout is the longest silence
// rather than the length of the whole call, and MaxResponseSize does not apply.
// Retry covers only what fails before read is called.
func (r *PendingRequest) Stream(method, targetURL string, read func(io.Reader) error, body ...any) (*Response, error) {
	r.sink = read
	return r.Send(method, targetURL, body...)
}

func successful(status int) bool { return status >= 200 && status < 300 }

// idleReader pushes the end of a stream's patience back on every read.
type idleReader struct {
	io.Reader
	timer *time.Timer
	idle  time.Duration
}

func (r idleReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.timer.Reset(r.idle)
	}
	return n, err
}

// stream runs one attempt of Stream. handled is false when the answer is not
// successful: the caller reads its body as usual, then calls stop.
func (r *PendingRequest) stream(req *http.Request) (resp *http.Response, handled bool, stop func(), err error) {
	idle := r.timeout
	if idle <= 0 {
		idle = r.httpClient.Timeout
	}
	client := *r.httpClient
	client.Timeout = 0 // it would cut a long answer that is still arriving
	ctx, cancel := context.WithCancelCause(req.Context())
	stop = func() { cancel(nil) }
	var timer *time.Timer
	if idle > 0 {
		timer = time.AfterFunc(idle, func() { cancel(ErrStreamIdle) })
		stop = func() { timer.Stop(); cancel(nil) }
	}
	cause := func(err error) error {
		if err != nil && errors.Is(context.Cause(ctx), ErrStreamIdle) {
			return ErrStreamIdle
		}
		return err
	}
	resp, err = client.Do(req.WithContext(ctx))
	if err != nil {
		stop()
		return nil, false, func() {}, cause(err)
	}
	if !successful(resp.StatusCode) {
		return resp, false, stop, nil
	}
	defer stop()
	defer resp.Body.Close()
	var body io.Reader = resp.Body
	if timer != nil {
		body = idleReader{resp.Body, timer, idle}
	}
	return resp, true, func() {}, cause(r.sink(body))
}

// Send executes the HTTP request with configured retry and fake handling.
func (r *PendingRequest) Send(method, targetURL string, body ...any) (*Response, error) {
	fullURL := targetURL
	if r.baseURL != "" && !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
		cleanRel := strings.TrimLeft(targetURL, "/")
		fullURL = fmt.Sprintf("%s/%s", r.baseURL, cleanRel)
	}

	// Prepare payload body
	if len(body) > 0 && body[0] != nil {
		r.applyBody(body[0])
	}

	// Append query parameters
	if len(r.query) > 0 {
		parsedURL, err := url.Parse(fullURL)
		if err != nil {
			return nil, fmt.Errorf("http: invalid URL '%s': %w", fullURL, err)
		}
		q := parsedURL.Query()
		for k, vals := range r.query {
			for _, v := range vals {
				q.Add(k, v)
			}
		}
		parsedURL.RawQuery = q.Encode()
		fullURL = parsedURL.String()
	}

	// Build request payload reader
	var reqBody io.Reader
	var reqBodyBytes []byte

	if len(r.files) > 0 {
		var buf bytes.Buffer
		writer := multipart.NewWriter(&buf)

		if r.form != nil {
			for k, values := range r.form {
				for _, v := range values {
					_ = writer.WriteField(k, v)
				}
			}
		}

		for _, f := range r.files {
			part, err := writer.CreateFormFile(f.fieldName, f.filename)
			if err != nil {
				return nil, fmt.Errorf("http: failed to create multipart file part: %w", err)
			}
			if _, err := part.Write(f.content); err != nil {
				return nil, fmt.Errorf("http: failed to write multipart content: %w", err)
			}
		}
		_ = writer.Close()

		reqBodyBytes = buf.Bytes()
		reqBody = bytes.NewReader(reqBodyBytes)
		r.headers.Set("Content-Type", writer.FormDataContentType())

	} else if r.form != nil {
		formData := r.form.Encode()
		reqBodyBytes = []byte(formData)
		reqBody = strings.NewReader(formData)
		r.headers.Set("Content-Type", "application/x-www-form-urlencoded")

	} else if r.bodyBytes != nil {
		reqBodyBytes = r.bodyBytes
		reqBody = bytes.NewReader(reqBodyBytes)
	}

	// Create request wrapper for inspection / fakes
	stdReq, err := http.NewRequestWithContext(r.ctx, strings.ToUpper(method), fullURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("http: failed to create request: %w", err)
	}

	for k, vals := range r.headers {
		for _, v := range vals {
			stdReq.Header.Add(k, v)
		}
	}
	for _, cookie := range r.cookies {
		stdReq.AddCookie(cookie)
	}

	wrappedReq := NewRequest(stdReq, reqBodyBytes)

	// Check if Mocking Faker is active
	if r.faker != nil {
		if mockResp, mockErr, ok := r.faker.Intercept(wrappedReq); ok {
			if mockResp != nil {
				mockResp.request = wrappedReq
			}
			r.faker.Record(wrappedReq, mockResp, mockErr)
			if r.sink != nil && mockErr == nil && mockResp != nil && successful(mockResp.StatusCode()) {
				return mockResp, r.sink(bytes.NewReader(mockResp.Body()))
			}
			return mockResp, mockErr
		}
	}

	// Execution with retries
	attempts := 1 + r.retries
	var lastResp *Response
	var lastErr error

	for i := 0; i < attempts; i++ {
		if i > 0 && r.retrySleep > 0 {
			time.Sleep(r.retrySleep)
		}

		// Rewind body reader for retry attempts
		if reqBodyBytes != nil {
			stdReq.Body = io.NopCloser(bytes.NewReader(reqBodyBytes))
		}

		client := r.httpClient
		if r.timeout > 0 && r.timeout != client.Timeout {
			customClient := *client
			customClient.Timeout = r.timeout
			client = &customClient
		}

		start := time.Now()
		var httpResp *http.Response
		var execErr error
		stop := func() {}
		if r.sink != nil {
			var handled bool
			httpResp, handled, stop, execErr = r.stream(stdReq)
			if handled {
				// What arrived was already used: never try again.
				lastResp, lastErr = NewResponse(httpResp, nil, time.Since(start), wrappedReq), execErr
				break
			}
		} else {
			httpResp, execErr = client.Do(stdReq)
		}
		duration := time.Since(start)

		if execErr != nil {
			lastErr = execErr
			lastResp = nil
			if r.retryWhen != nil && r.retryWhen(nil, execErr) {
				continue
			}
			break
		}

		limit := r.maxResp
		if limit == 0 {
			limit = DefaultMaxResponseSize
		}
		var respBody []byte
		var readErr error
		if limit > 0 {
			respBody, readErr = io.ReadAll(io.LimitReader(httpResp.Body, limit+1))
			if readErr == nil && int64(len(respBody)) > limit {
				respBody, readErr = nil, ErrResponseTooLarge
			}
		} else {
			respBody, readErr = io.ReadAll(httpResp.Body)
		}
		httpResp.Body.Close()
		stop()

		if readErr != nil {
			lastErr = readErr
			lastResp = nil
			break
		}

		lastResp = NewResponse(httpResp, respBody, duration, wrappedReq)
		lastErr = nil

		if r.retryWhen != nil && r.retryWhen(lastResp, nil) {
			continue
		}

		break
	}

	if r.faker != nil {
		r.faker.Record(wrappedReq, lastResp, lastErr)
	}

	return lastResp, lastErr
}

func (r *PendingRequest) applyBody(body any) {
	switch v := body.(type) {
	case string:
		r.bodyBytes = []byte(v)
		if r.headers.Get("Content-Type") == "" {
			r.headers.Set("Content-Type", "text/plain; charset=utf-8")
		}
	case []byte:
		r.bodyBytes = v
		if r.headers.Get("Content-Type") == "" {
			r.headers.Set("Content-Type", "application/octet-stream")
		}
	case url.Values:
		r.form = v
	case map[string]string:
		if r.headers.Get("Content-Type") == "application/x-www-form-urlencoded" {
			r.form = make(url.Values)
			for fk, fv := range v {
				r.form.Set(fk, fv)
			}
		} else {
			r.serializeJSON(v)
		}
	default:
		r.serializeJSON(v)
	}
}

func (r *PendingRequest) serializeJSON(v any) {
	b, err := json.Marshal(v)
	if err == nil {
		r.bodyBytes = b
		r.headers.Set("Content-Type", "application/json; charset=utf-8")
		if r.headers.Get("Accept") == "" {
			r.headers.Set("Accept", "application/json")
		}
	}
}
