// Package httpcapture records opt-in, redacted HTTP exchanges at the client
// boundary. It never changes the process-wide default transport.
package httpcapture

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	EnvKey       = "APPLESERVICES_HTTP_TRACE_CONFIG"
	markerName   = "onboarding-http-trace.json"
	MaxBodyBytes = 1 << 20
	MaxFileBytes = 32 << 20
)

type config struct {
	Directory     string `json:"directory"`
	TargetCountry string `json:"target_country"`
	CaptureID     string `json:"capture_id,omitempty"`
}

// Enable is idempotent while a marker exists. A new marker starts a fresh
// capture so a previous file limit or write failure cannot disable it.
func Enable(accountDir, directory, country string) error {
	if country != "" && country != "US" && country != "TR" {
		return errors.New("invalid capture country")
	}
	directory, err := filepath.Abs(directory)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	path := filepath.Join(accountDir, markerName)
	if current, ok := load(path); ok && current.Directory == directory {
		return nil
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return err
	}
	data, _ := json.Marshal(config{Directory: directory, TargetCountry: country, CaptureID: hex.EncodeToString(id[:])})
	file, err := os.CreateTemp(accountDir, ".http-trace-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err = file.Chmod(0600); err == nil {
		_, err = file.Write(data)
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

// Environment explicitly removes another account's inherited capture context.
func Environment(base []string, accountDir string) []string {
	env := make([]string, 0, len(base)+1)
	for _, item := range base {
		key, _, _ := strings.Cut(item, "=")
		if !strings.EqualFold(key, EnvKey) {
			env = append(env, item)
		}
	}
	if accountDir == "" {
		return env
	}
	path, err := filepath.Abs(filepath.Join(accountDir, markerName))
	if err == nil {
		env = append(env, EnvKey+"="+path)
	}
	return env
}

func Stop(accountDir string) error {
	path := filepath.Join(accountDir, markerName)
	if c, ok := load(path); ok {
		getRecorder(path, c).write(map[string]any{"event": "capture_disabled"})
	}
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func load(path string) (config, bool) {
	var c config
	if !filepath.IsAbs(path) {
		return c, false
	}
	f, err := os.Open(path)
	if err != nil {
		return c, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &c) != nil {
		return c, false
	}
	if c.CaptureID != "" {
		id, err := hex.DecodeString(c.CaptureID)
		if err != nil || len(id) != 16 {
			return c, false
		}
	}
	return c, filepath.IsAbs(c.Directory) && (c.TargetCountry == "" || c.TargetCountry == "US" || c.TargetCountry == "TR")
}

type recorder struct {
	mu      sync.Mutex
	path    string
	cfg     config
	file    string
	bytes   int
	stopped bool
	warned  bool
	next    atomic.Uint64
}

var recorders sync.Map

type recorderKey struct {
	path string
	cfg  config
}

func getRecorder(path string, cfg config) *recorder {
	r := &recorder{path: path, cfg: cfg}
	actual, _ := recorders.LoadOrStore(recorderKey{path, cfg}, r)
	return actual.(*recorder)
}

func (r *recorder) write(event map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return
	}
	if current, ok := load(r.path); !ok || current != r.cfg {
		return
	}
	event["timestamp"] = time.Now().UTC().Format(time.RFC3339Nano)
	event["pid"] = os.Getpid()
	process := strings.ToLower(filepath.Base(os.Args[0]))
	switch process {
	case "trusted-device-gui.exe", "trusted-device.exe", "accountsetupcheck.exe", "nacexchange.exe", "storeauth.exe":
		event["process"] = process
	default:
		event["process"] = "client"
	}
	event["target_country"] = r.cfg.TargetCountry
	event["capture_id"] = r.cfg.CaptureID
	event["schema_version"] = 1
	data, err := json.Marshal(event)
	if err != nil {
		r.fail("encode_failed")
		return
	}
	data = append(data, '\n')
	if r.bytes+len(data) > MaxFileBytes-1024 {
		data = []byte("{\"event\":\"capture_incomplete\",\"reason\":\"file_limit\"}\n")
		r.stopped = true
	}
	if r.file == "" {
		f, e := os.OpenFile(filepath.Join(r.cfg.Directory, time.Now().UTC().Format("20060102T150405.000000000")+"-"+pid()+".jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			r.fail("open_failed")
			return
		}
		r.file = f.Name()
		if e = f.Close(); e != nil {
			r.fail("close_failed")
			return
		}
	}
	f, err := os.OpenFile(r.file, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		r.fail("open_failed")
		return
	}
	n, err := f.Write(data)
	closeErr := f.Close()
	r.bytes += n
	if err != nil || closeErr != nil || n != len(data) {
		r.fail("write_failed")
	}
}

func pid() string           { return strconv.Itoa(os.Getpid()) }
func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func (r *recorder) fail(reason string) {
	r.stopped = true
	if !r.warned {
		log.Printf("HTTP 脱敏抓包不完整：%s", reason)
		r.warned = true
	}
}

// Observe records only the already-parsed region result, never a new probe.
func Observe(component, event, country string) {
	path := os.Getenv(EnvKey)
	if c, ok := load(path); ok {
		getRecorder(path, c).write(map[string]any{"event": "region_observed", "component": safeComponent(component), "stage": safeComponent(event), "response_country": safeValue("country", country)})
	}
}

type transport struct {
	base      http.RoundTripper
	component string
}

func (t *transport) Unwrap() http.RoundTripper                       { return t.base }
func (t *transport) Rewrap(base http.RoundTripper) http.RoundTripper { return Wrap(base, t.component) }

func Wrap(base http.RoundTripper, component string) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	// The path is passed even while disabled. Keep the wrapper installed so
	// an already-running client's next request observes a newly created marker.
	if !filepath.IsAbs(os.Getenv(EnvKey)) {
		return base
	}
	return &transport{base, safeComponent(component)}
}

func (t *transport) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func (t *transport) RoundTrip(request *http.Request) (*http.Response, error) {
	path := os.Getenv(EnvKey)
	c, enabled := load(path)
	if !enabled {
		return t.base.RoundTrip(request)
	}
	r := getRecorder(path, c)
	id := r.next.Add(1)
	write := func(event string, fields map[string]any) {
		if fields == nil {
			fields = make(map[string]any)
		}
		fields["event"], fields["request_id"], fields["component"] = event, id, t.component
		fields["stage"] = requestStage(request, t.component)
		r.write(fields)
	}
	write("request", map[string]any{"method": safeMethod(request.Method), "url": safeURL(request.URL), "headers": safeHeaders(request.Header)})
	copy := request.Clone(request.Context())
	if request.Body != nil && request.Body != http.NoBody {
		expected := request.ContentLength
		if expected == 0 {
			expected = -1
		}
		copy.Body = captureBody(request.Body, request.Header, expected, func(body map[string]any) { write("request_body", body) })
	}
	response, err := t.base.RoundTrip(copy)
	if err != nil {
		reason := "transport_error"
		if request.Context().Err() != nil {
			reason = "context_done"
		}
		write("failure", map[string]any{"reason": reason})
	}
	if response != nil {
		write("response", map[string]any{"status": response.StatusCode, "headers": safeHeaders(response.Header)})
		if response.Body != nil && response.Body != http.NoBody {
			response.Body = captureBody(response.Body, response.Header, response.ContentLength, func(body map[string]any) { write("response_body", body) })
		}
	}
	return response, err
}

type bodyReader struct {
	base     io.ReadCloser
	header   http.Header
	finish   func(map[string]any)
	mu       sync.Mutex
	buf      bytes.Buffer
	size     int64
	expected int64
	eof      bool
	once     sync.Once
}

func captureBody(base io.ReadCloser, header http.Header, expected int64, finish func(map[string]any)) io.ReadCloser {
	return &bodyReader{base: base, header: header.Clone(), expected: expected, finish: finish}
}

func (b *bodyReader) Read(p []byte) (int, error) {
	n, err := b.base.Read(p)
	b.mu.Lock()
	b.size += int64(n)
	keep := min(n, MaxBodyBytes-b.buf.Len())
	if keep > 0 {
		b.buf.Write(p[:keep])
	}
	if err == io.EOF {
		b.eof = true
	}
	b.mu.Unlock()
	if err != nil {
		b.complete()
	}
	return n, err
}

func (b *bodyReader) Close() error { err := b.base.Close(); b.complete(); return err }

func (b *bodyReader) complete() {
	b.once.Do(func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		result := map[string]any{"bytes_observed": b.size, "content_type": safeContentType(b.header.Get("Content-Type"))}
		switch {
		case b.size > MaxBodyBytes:
			result["omitted"] = "body_limit"
			result["incomplete"] = true
		case !b.eof && (b.expected < 0 || b.size != b.expected):
			result["omitted"] = "not_fully_read"
			result["incomplete"] = true
		default:
			result["body"] = redactBody(b.buf.Bytes(), b.header)
		}
		b.finish(result)
	})
}
