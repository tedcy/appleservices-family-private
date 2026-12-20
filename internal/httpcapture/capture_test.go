package httpcapture

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func setupCapture(t *testing.T) (string, string) {
	t.Helper()
	account := t.TempDir()
	directory := filepath.Join(t.TempDir(), "traces")
	if err := Enable(account, directory, "TR"); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvKey, filepath.Join(account, markerName))
	return account, directory
}

func readEvents(t *testing.T, directory string) ([]map[string]any, string) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(directory, "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var events []map[string]any
	var all strings.Builder
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		all.Write(data)
		decoder := json.NewDecoder(bytes.NewReader(data))
		for {
			var event map[string]any
			err := decoder.Decode(&event)
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			events = append(events, event)
		}
	}
	return events, all.String()
}

func TestHTTPSExchangeKeepsWireDataAndRedactsBeforeWriting(t *testing.T) {
	account, directory := setupCapture(t)
	const requestBody = `{"Request":{"cpd":{"cou":"TR","loc":"tr_TR","timezone":"Europe/Istanbul"},"password":"secret-password","email":"person@example.test"}}`
	const responseBody = `{"country":"United States","storefront":"143441-1,34","token":"secret-token"}`
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		if string(data) != requestBody || r.Header.Get("Authorization") != "Bearer secret-auth" {
			t.Error("capture changed request")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "session=secret-cookie; Path=/")
		_, _ = io.WriteString(w, responseBody)
	}))
	defer server.Close()
	jar, _ := cookiejar.New(nil)
	client := server.Client()
	client.Jar = jar
	client.Transport = Wrap(client.Transport, "login")
	req, _ := http.NewRequest("POST", server.URL+"/login?password=secret-query", strings.NewReader(requestBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer secret-auth")
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if string(body) != responseBody {
		t.Fatal("capture changed response")
	}
	u, _ := url.Parse(server.URL)
	if len(jar.Cookies(u)) != 1 {
		t.Fatal("cookies no longer reach the caller")
	}
	events, text := readEvents(t, directory)
	if len(events) < 4 || !strings.Contains(text, `"cou":"TR"`) || !strings.Contains(text, `"country":"United States"`) || !strings.Contains(text, "143441-1,34") {
		t.Fatal("missing request/response region evidence")
	}
	for _, secret := range []string{"secret-password", "person@example.test", "secret-token", "secret-auth", "secret-cookie", "secret-query"} {
		if strings.Contains(text, secret) {
			t.Fatalf("capture leaked test secret %q", secret)
		}
	}
	if err := Stop(account); err != nil {
		t.Fatal(err)
	}
	_, before := readEvents(t, directory)
	fresh, _ := http.NewRequest("POST", server.URL+"/login", strings.NewReader(requestBody))
	fresh.Header = req.Header.Clone()
	response, err = client.Do(fresh)
	if err == nil {
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
	}
	_, after := readEvents(t, directory)
	if before != after {
		t.Fatal("capture continued after completion")
	}
}

func TestRedactionFormatsAndUnknownFields(t *testing.T) {
	for name, input := range map[string][]byte{
		"json":  []byte(`{"cou":"TR","password":"secret-value","secret-dynamic-key":"secret-value","ec":-900007}`),
		"plist": []byte(`<?xml version="1.0"?><plist version="1.0"><dict><key>cou</key><string>TR</string><key>password</key><string>secret-value</string></dict></plist>`),
		"form":  []byte(`cou=TR&password=secret-value`),
	} {
		t.Run(name, func(t *testing.T) {
			h := make(http.Header)
			if name == "form" {
				h.Set("Content-Type", "application/x-www-form-urlencoded")
			}
			raw, _ := json.Marshal(redactBody(input, h))
			if !bytes.Contains(raw, []byte("TR")) || bytes.Contains(raw, []byte("secret-")) {
				t.Fatal("format redaction lost region or leaked a secret")
			}
		})
	}
	for _, input := range []string{`<html>secret-value</html>`, `{"country":"TR"}secret-value`, `secret-value`} {
		raw, _ := json.Marshal(redactBody([]byte(input), http.Header{}))
		if bytes.Contains(raw, []byte("secret-value")) || !bytes.Contains(raw, []byte("omitted")) {
			t.Fatal("unknown body was persisted")
		}
	}
	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	_, _ = zw.Write([]byte(`{"country":"TR","token":"secret-value"}`))
	_ = zw.Close()
	h := http.Header{"Content-Encoding": []string{"gzip"}}
	raw, _ := json.Marshal(redactBody(compressed.Bytes(), h))
	if !bytes.Contains(raw, []byte("TR")) || bytes.Contains(raw, []byte("secret-value")) {
		t.Fatal("gzip body redaction failed")
	}
}

type errorCloser struct {
	io.Reader
	closed bool
}

var closeFailure = errors.New("private-close-error")

func (c *errorCloser) Close() error { c.closed = true; return closeFailure }

func TestPartialBodiesLimitsAndCloseSemantics(t *testing.T) {
	var result map[string]any
	base := &errorCloser{Reader: strings.NewReader("secret-body")}
	body := captureBody(base, http.Header{}, -1, func(v map[string]any) { result = v })
	p := make([]byte, 2)
	_, _ = body.Read(p)
	if err := body.Close(); err != closeFailure || !base.closed {
		t.Fatal("close behavior changed")
	}
	if result["omitted"] != "not_fully_read" {
		t.Fatal("partial body not marked")
	}
	body = captureBody(io.NopCloser(strings.NewReader(strings.Repeat("x", MaxBodyBytes+1))), http.Header{}, -1, func(v map[string]any) { result = v })
	_, _ = io.Copy(io.Discard, body)
	_ = body.Close()
	if result["omitted"] != "body_limit" {
		t.Fatal("body cap not enforced")
	}
	_, directory := setupCapture(t)
	path := os.Getenv(EnvKey)
	cfg, _ := load(path)
	r := getRecorder(path, cfg)
	r.bytes = MaxFileBytes - 1024
	r.write(map[string]any{"event": "test"})
	r.write(map[string]any{"event": "must_not_write"})
	_, text := readEvents(t, directory)
	if !strings.Contains(text, "file_limit") || strings.Contains(text, "must_not_write") {
		t.Fatal("file limit not enforced")
	}
}

func TestDisabledAccountsAndEnvironmentIsolation(t *testing.T) {
	t.Setenv(EnvKey, "")
	base := http.DefaultTransport
	if Wrap(base, "login") != base {
		t.Fatal("disabled capture changed concrete transport")
	}
	account, _ := setupCapture(t)
	env := Environment([]string{EnvKey + "=other-account", "UNCHANGED=yes"}, account)
	if len(env) != 2 || env[0] != "UNCHANGED=yes" || !strings.Contains(env[1], account) {
		t.Fatal("capture context not isolated")
	}
	if len(Environment(env, "")) != 1 {
		t.Fatal("legacy helper inherited a capture context")
	}
	old := t.TempDir()
	env = Environment(env, old)
	_, ok := load(strings.TrimPrefix(env[1], EnvKey+"="))
	if ok {
		t.Fatal("old account was enrolled")
	}
}

func TestCaptureSubprocess(t *testing.T) {
	if os.Getenv("HTTP_CAPTURE_TEST_CHILD") == "1" {
		client := &http.Client{Transport: Wrap(roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"country":"US","token":"child-secret"}`)), ContentLength: -1}, nil
		}), "storeauth")}
		response, err := client.Get("https://buy.itunes.apple.com/login")
		if err != nil {
			os.Exit(3)
		}
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
		return
	}
	account, directory := setupCapture(t)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(executable, "-test.run=^TestCaptureSubprocess$")
	command.Env = append(Environment(os.Environ(), account), "HTTP_CAPTURE_TEST_CHILD=1")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("test helper failed: %v", err)
	}
	_, text := readEvents(t, directory)
	if !strings.Contains(text, `"component":"storeauth"`) || strings.Contains(text, "child-secret") || strings.Contains(string(output), "child-secret") {
		t.Fatal("subprocess capture missing or leaked credentials")
	}
}

func TestCaptureWriteFailureDoesNotChangeHTTP(t *testing.T) {
	_, directory := setupCapture(t)
	if err := os.Remove(directory); err != nil {
		t.Fatal(err)
	}
	called := false
	base := roundTripFunc(func(*http.Request) (*http.Response, error) {
		called = true
		return &http.Response{StatusCode: 204, Body: http.NoBody}, nil
	})
	r, _ := http.NewRequest("GET", "https://gsa.apple.com/login", nil)
	response, err := Wrap(base, "login").RoundTrip(r)
	if err != nil || !called || response.StatusCode != 204 {
		t.Fatal("capture failure blocked business HTTP")
	}
}
